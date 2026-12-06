//go:build integration

package apikey_test

import (
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/apikey"
	keypostgres "github.com/TokenFlux/TokenRouter/internal/apikey/postgres"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	routingpostgres "github.com/TokenFlux/TokenRouter/internal/routing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
)

// native_client_scenario_integration_test.go verifies native_client.go and its
// PostgreSQL key, user, group and subscription adapters through recipient creation.
// It calls
// the actual native key service and its production PostgreSQL adapters. An early
// synthetic subscription fixture isolates credential ownership from payment
// evidence processing, which has its own joined qualification. The real migrated
// managed_by column and its owner-category constraint participate in every write.
//
// Creation, uncertain-response recovery and retirement must agree on the bounded
// marker for the original grant and recipient. A different recipient cannot
// adopt that credential, and a known retired key cannot be recreated. Existing
// Creative Studio and ordinary NULL ownership stay accepted while unknown
// categories remain rejected. No test-only endpoint or bypass enters the service.

// TestNativeRecipientUsesActualKeyOwner verifies durable marker and recovery parity.
// It constructs only the production account, group, subscription and key adapters
// over one migrated disposable database. Reconstructing the key service after
// creation removes any possibility that process memory supplies idempotency.
// Retained key identity must survive exactly until explicit retirement, after
// which a completed binding cannot silently mint another key with the same
// source identity. The final constraint checks preserve existing owner behavior.
func TestNativeRecipientUsesActualKeyOwner(t *testing.T) {
	db := postgrescontainer.New(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	var userID, groupID, planID, subscriptionID int64
	require.NoError(t, db.QueryRow(`INSERT INTO users(email,password_hash) VALUES('native-key-owner@example.invalid','synthetic') RETURNING id`).Scan(&userID))
	require.NoError(t, db.QueryRow(`INSERT INTO groups(name) VALUES('Native key synthetic') RETURNING id`).Scan(&groupID))
	require.NoError(t, db.QueryRow(`INSERT INTO subscription_plans(name,price) VALUES('Native key fixture',1) RETURNING id`).Scan(&planID))
	require.NoError(t, db.QueryRow(`INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,native_paid_cycle_id,funding_policy,monthly_limit_usd) VALUES($1,$2,NOW(),NOW()+INTERVAL '31 days','synthetic-key-cycle',$3,10) RETURNING id`, userID, planID, billing.NativeSubscriptionOnlyV1).Scan(&subscriptionID))
	keys := keypostgres.NewKeyStore(client, db, nil)
	makeService := func() *apikey.APIKeyService {
		return apikey.NewAPIKeyService(keys, identitypostgres.NewUserStore(client, db), routingpostgres.NewGroupStore(client, db, routingpostgres.GroupStoreOptions{}), billingpostgres.NewUserSubscriptionRepository(client), nil, nil, nil)
	}
	spec := apikey.NativeRecipientKeySpec{UserID: userID, GroupID: groupID, SubscriptionID: subscriptionID, GrantID: strings.Repeat("g", 43), BindingID: strings.Repeat("b", 64), Credential: "sk-gtkn-" + strings.Repeat("k", 43)}
	created, err := makeService().EnsureNativeRecipient(t.Context(), spec)
	require.NoError(t, err)
	require.NotNil(t, created.ManagedBy)
	require.Len(t, *created.ManagedBy, 32)
	require.True(t, strings.HasPrefix(*created.ManagedBy, "gtkn:"))
	recovered, err := makeService().EnsureNativeRecipient(t.Context(), spec)
	require.NoError(t, err)
	require.Equal(t, created.ID, recovered.ID)
	foreign := spec
	foreign.BindingID = strings.Repeat("x", 64)
	_, err = makeService().EnsureNativeRecipient(t.Context(), foreign)
	require.ErrorIs(t, err, apikey.ErrInsufficientPerms)
	require.ErrorIs(t, makeService().RevokeNativeRecipient(t.Context(), foreign), apikey.ErrInsufficientPerms)
	require.NoError(t, makeService().RevokeNativeRecipient(t.Context(), spec))
	require.NoError(t, makeService().RevokeNativeRecipient(t.Context(), spec))
	spec.KeyID = created.ID
	_, err = makeService().EnsureNativeRecipient(t.Context(), spec)
	require.ErrorIs(t, err, apikey.ErrAPIKeyNotFound)
	_, err = db.Exec(`INSERT INTO api_keys(user_id,key,name,managed_by) VALUES($1,'synthetic-creative-key','fixture','creative_studio'),($1,'synthetic-ordinary-key','fixture',NULL)`, userID)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO api_keys(user_id,key,name,managed_by) VALUES($1,'synthetic-unknown-key','fixture','unknown_owner')`, userID)
	require.ErrorContains(t, err, "api_keys_managed_by_check")
}
