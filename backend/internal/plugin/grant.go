package plugin

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/manifest"
)

// grant.go binds a short-lived caller authorization to one plugin and user.
// The signing key is derived from the host's persistent JWT secret using a
// plugin-specific purpose label. Reconstructing the signer after a host restart
// therefore preserves still-valid grants without exposing the JWT signing key
// or permitting a grant for one plugin to authorize another plugin's request.
//
// Tokens contain the plugin identity, user identity, expiration time, and the
// caller-only usage permission accepted when the grant was issued.
// Verification authenticates the exact encoded JSON bytes before inspecting the
// claims, then checks both identities and expiry. Financial idempotency records
// exclude this temporary token so retrying with a refreshed grant can recover
// the original result. The same derived key produces deterministic redeem codes
// from the accepted plugin identity and its immutable operation key.

// Grants issues and verifies plugin-scoped authorization using a persistent derived key.
type Grants struct {
	// key is derived once and remains private. now supplies the verification clock;
	// callers coordinate injected clock state when one signer is used across goroutines.
	key []byte           // immutable derived authentication key
	now func() time.Time // host expiration observation clock
}

// callerGrant contains the only claims accepted by the plugin authorization protocol.
type callerGrant struct {
	PluginID  string `json:"p"`           // authorized plugin identity
	UserID    int64  `json:"u"`           // authorized account identifier
	Expiry    int64  `json:"e"`           // expiration in Unix seconds
	UsageSelf bool   `json:"s,omitempty"` // caller-only usage permitted at issuance
}

// NewGrants derives a dedicated key from an already initialized persistent JWT secret.
// Empty secrets fail construction. A nil clock uses wall time; callers keep the
// resulting signer for both HTTP issuance and host capability authorization checks.
func NewGrants(jwtSecret string, now func() time.Time) (*Grants, error) {
	if jwtSecret == "" {
		return nil, fmt.Errorf("plugin grants require the persistent JWT secret")
	}
	if now == nil {
		now = time.Now
	}
	mac := hmac.New(sha256.New, []byte(jwtSecret))
	_, _ = mac.Write([]byte("tokenrouter-plugin-caller-grant-v1"))
	return &Grants{key: mac.Sum(nil), now: now}, nil
}

// Issue signs one authenticated user's authorization for the selected plugin.
// The caller obtains user identity from existing panel authentication. Grants last
// five minutes and cannot be issued for anonymous users or malformed plugin IDs.
// This generic ticket does not authorize caller-only usage reports.
func (g *Grants) Issue(pluginID string, userID int64) (string, error) {
	return g.IssueForPermissions(pluginID, userID, nil)
}

// IssueForPermissions signs the user and the caller-only usage scope accepted by
// the host for this request. The caller supplies the installation's admitted
// permissions after applying the host assurance policy; declaring usage.self in
// an untrusted manifest is insufficient. The scope travels inside the signed
// claims so a later permission upgrade cannot promote an earlier generic ticket.
// Tickets keep the existing five-minute lifetime, and omitted usage scope retains
// the generic token representation used by other host capabilities.
func (g *Grants) IssueForPermissions(pluginID string, userID int64, permissions []string) (string, error) {
	if !manifest.ValidID(pluginID) || userID <= 0 {
		return "", ErrGrantInvalid
	}
	claims := callerGrant{PluginID: pluginID, UserID: userID, Expiry: g.now().Add(300 * time.Second).Unix(), UsageSelf: slices.Contains(permissions, "usage.self")}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, g.key)
	_, _ = mac.Write(payload)
	return "v1." + base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// Verify requires a valid plugin-scoped grant belonging to the requested target user.
// Missing and mismatched identities return the same grant-invalid error as expired
// signatures. Capability permission checks remain separate from this caller authorization.
func (g *Grants) Verify(pluginID string, userID int64, value string) error {
	subject, err := g.Subject(pluginID, value)
	if err != nil || userID <= 0 || subject != userID {
		return ErrGrantInvalid
	}
	return nil
}

// VerifyUsageSelf requires both caller identity and permission at issuance.
// Previously issued generic tickets remain valid for ordinary grant verification
// but cannot authorize caller-only usage after a permission upgrade.
func (g *Grants) VerifyUsageSelf(pluginID string, userID int64, value string) error {
	claims, err := g.verifiedClaims(pluginID, value)
	if err != nil || userID <= 0 || claims.UserID != userID || !claims.UsageSelf {
		return ErrGrantInvalid
	}
	return nil
}

// Subject authenticates the plugin-scoped ticket and returns its user identity.
// Its result carries no capability permission; host methods still check their own
// permission and target-user rules before reading or changing data.
func (g *Grants) Subject(pluginID string, value string) (int64, error) {
	claims, err := g.verifiedClaims(pluginID, value)
	if err != nil {
		return 0, err
	}
	return claims.UserID, nil
}

// verifiedClaims authenticates one bounded ticket before returning its claims.
// Signature comparison covers the exact encoded payload before JSON fields can
// affect authorization. Strict decoding refuses unknown fields and trailing
// values, while absent usage scope remains false for generic tickets. Plugin
// identity, positive user identity, and the original expiry must all be valid
// under the same signer clock. Callers apply their capability and target-user
// rules to this result; successful verification alone never grants usage access.
func (g *Grants) verifiedClaims(pluginID string, value string) (callerGrant, error) {
	if len(value) > 512 || strings.ContainsAny(value, "\r\n") {
		return callerGrant{}, ErrGrantInvalid
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 || parts[0] != "v1" {
		return callerGrant{}, ErrGrantInvalid
	}
	payload, err := base64.RawURLEncoding.Strict().DecodeString(parts[1])
	if err != nil {
		return callerGrant{}, ErrGrantInvalid
	}
	signature, err := base64.RawURLEncoding.Strict().DecodeString(parts[2])
	if err != nil || len(signature) != sha256.Size {
		return callerGrant{}, ErrGrantInvalid
	}
	mac := hmac.New(sha256.New, g.key)
	_, _ = mac.Write(payload)
	if !hmac.Equal(mac.Sum(nil), signature) {
		return callerGrant{}, ErrGrantInvalid
	}
	var claims callerGrant
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&claims); err != nil {
		return callerGrant{}, ErrGrantInvalid
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return callerGrant{}, ErrGrantInvalid
	}
	if claims.PluginID != pluginID || claims.UserID <= 0 || claims.Expiry <= g.now().Unix() {
		return callerGrant{}, ErrGrantInvalid
	}
	return claims, nil
}

// RedeemCode derives a stable single-use code for a validated financial operation key.
// Callers validate the plugin ID and replay key before using this method. The
// returned code remains identical across retries and restarts with the same host secret.
func (g *Grants) RedeemCode(pluginID, idempotencyKey string) string {
	mac := hmac.New(sha256.New, g.key)
	_, _ = mac.Write([]byte(pluginID + ":" + idempotencyKey))
	encoded := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(mac.Sum(nil))
	// Twenty-four base32 characters retain 120 bits while the PL prefix keeps the code inside the existing 32-character redemption limit.
	return "PL" + encoded[:24]
}
