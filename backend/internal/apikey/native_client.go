package apikey

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
)

// native_client.go provisions hidden Desktop recipient credentials through the
// existing native key repository and subscription permission rules. The identity
// owner supplies a durably claimed secret and recipient manager identity before
// calling this service. Recovery reads that exact secret, so a lost creation
// response cannot produce several live keys for one pending binding.
//
// Native account, group and paid-subscription validation remains here beside
// ordinary key creation. The managed marker preserves existing console secrecy;
// explicit application retirement verifies the original owner before tombstone
// deletion. Gateway admission separately checks the current native application
// grant and bounded paid profile, including the interval before a new binding
// is committed or while retained cleanup has not yet finished.

// NativeRecipientKeySpec captures the immutable key owner and selected funding
// supplied by an approved application binding, never by a generic console caller.
type NativeRecipientKeySpec struct {
	KeyID          int64  // known completed credential identity
	UserID         int64  // authorized native account identifier
	GrantID        string // owning application grant identifier
	BindingID      string // opaque application recipient reference
	Credential     string // durable pending inference secret
	SubscriptionID int64  // selected externally paid native grant
	GroupID        int64  // permitted native routing group
}

// EnsureNativeRecipient validates an owned paid profile and creates or recovers
// its exact hidden credential. Storage uniqueness and the original saved secret
// resolve competing workers; display names never establish ownership. A changed
// payer, group, subscription or managed marker rejects recovery before the
// secret can be returned, preserving the original source attributed to earlier
// usage and preventing adoption of a manually managed customer key.
func (s *APIKeyService) EnsureNativeRecipient(ctx context.Context, spec NativeRecipientKeySpec) (*APIKey, error) {
	if spec.UserID <= 0 || spec.SubscriptionID <= 0 || spec.GroupID <= 0 || spec.GrantID == "" || spec.BindingID == "" || !strings.HasPrefix(spec.Credential, "sk-gtkn-") {
		return nil, ErrInsufficientPerms
	}
	if err := s.ValidateCustomKey(spec.Credential); err != nil {
		return nil, err
	}
	manager := nativeRecipientManager(spec.GrantID, spec.BindingID)
	existing, err := s.apiKeyRepo.GetByKey(ctx, spec.Credential)
	if err == nil && existing != nil {
		return matchNativeRecipient(existing, spec, manager)
	}
	if spec.KeyID > 0 {
		return nil, ErrAPIKeyNotFound
	}
	if err != nil && !errors.Is(err, ErrAPIKeyNotFound) {
		return nil, err
	}
	user, err := s.userRepo.GetByID(ctx, spec.UserID)
	if err != nil {
		return nil, err
	}
	if user == nil || user.Status != "active" {
		return nil, ErrInsufficientPerms
	}
	group, err := s.groupRepo.GetByID(ctx, spec.GroupID)
	if err != nil {
		return nil, err
	}
	if !s.KeyCanUserBindGroup(ctx, user, group) {
		return nil, ErrGroupNotAllowed
	}
	_, _, subscription, err := s.KeyResolveAPIKeyBillingConfiguration(ctx, spec.UserID, APIKeyBillingModeSubscription, &spec.SubscriptionID)
	if err != nil {
		return nil, err
	}
	if subscription == nil || !subscription.HasNativePaidPeriod() {
		return nil, ErrPreferredSubscriptionInvalid
	}
	if err := KeyValidatePreferredSubscriptionGroups(subscription, group, nil); err != nil {
		return nil, err
	}
	key := &APIKey{
		UserID: spec.UserID, Key: spec.Credential, Name: "Agent Teams recipient", GroupID: &spec.GroupID,
		Status: StatusActive, BillingMode: APIKeyBillingModeSubscription, PreferredSubscriptionID: &spec.SubscriptionID,
		ManagedBy: &manager, FastModePolicy: "follow_request", FallbackWhenGroupUnavailable: false,
		ConcurrencyLimit: 1,
	}
	if err := s.apiKeyRepo.Create(ctx, key); err != nil {
		// The competing creator may have committed the same durable credential.
		// Recover only its exact native owner and payload, retaining other failures.
		recovered, recoveryErr := s.apiKeyRepo.GetByKey(ctx, spec.Credential)
		if recoveryErr == nil && recovered != nil {
			return matchNativeRecipient(recovered, spec, manager)
		}
		return nil, err
	}
	s.InvalidateAuthCacheByKey(ctx, key.Key)
	return key, nil
}

// RevokeNativeRecipient tombstones only the exact credential owned by this
// application binding. Already deleted secrets are a successful replay because
// the identity owner has already committed denial before cleanup starts.
func (s *APIKeyService) RevokeNativeRecipient(ctx context.Context, spec NativeRecipientKeySpec) error {
	key, err := s.apiKeyRepo.GetByKey(ctx, spec.Credential)
	if errors.Is(err, ErrAPIKeyNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if key == nil {
		return nil
	}
	manager := nativeRecipientManager(spec.GrantID, spec.BindingID)
	if key.UserID != spec.UserID || key.ManagedBy == nil || *key.ManagedBy != manager || key.Key != spec.Credential {
		return ErrInsufficientPerms
	}
	// Tombstone persistence precedes cache invalidation; historical key IDs remain
	// available to settle already admitted work under its original funding facts.
	if err := s.apiKeyRepo.DeleteWithAudit(ctx, key.ID); err != nil {
		return err
	}
	s.InvalidateAuthCacheByKey(ctx, key.Key)
	s.lastUsedTouchL1.Delete(key.ID)
	return nil
}

// matchNativeRecipient rejects any recovered secret whose persisted owner differs.
// Subscription pointers can advance through the server's verified successor
// handoff, so callers must reconcile the current binding before requesting it.
func matchNativeRecipient(key *APIKey, spec NativeRecipientKeySpec, manager string) (*APIKey, error) {
	if (spec.KeyID > 0 && key.ID != spec.KeyID) || key.UserID != spec.UserID || key.TeamID != nil || key.ManagedBy == nil || *key.ManagedBy != manager || key.GroupID == nil || *key.GroupID != spec.GroupID || key.BillingMode != APIKeyBillingModeSubscription || key.PreferredSubscriptionID == nil || *key.PreferredSubscriptionID != spec.SubscriptionID || key.Status != StatusActive {
		return nil, fmt.Errorf("%w: native recipient binding", ErrInsufficientPerms)
	}
	return key, nil
}

// nativeRecipientManager produces a bounded opaque tag for the existing column.
// Length-prefixed input preserves the exact grant and binding pair without
// ambiguous concatenation. The truncated digest fits managed_by's existing
// thirty-two-byte limit; it is only a hidden-key ownership marker, while the
// current recipient and grant joins remain the actual inference authority.
// Creation, interrupted-write recovery and retirement all use this same tag,
// preventing representation drift from orphaning an already owned credential.
func nativeRecipientManager(grantID, bindingID string) string {
	canonical := fmt.Sprintf("%d:%s%d:%s", len(grantID), grantID, len(bindingID), bindingID)
	digest := sha256.Sum256([]byte(canonical))
	return "gtkn:" + base64.RawURLEncoding.EncodeToString(digest[:20])
}
