//go:build integration

package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/apikey"
	keypostgres "github.com/TokenFlux/TokenRouter/internal/apikey/postgres"
	"github.com/TokenFlux/TokenRouter/internal/billing"
	billingpostgres "github.com/TokenFlux/TokenRouter/internal/billing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/config"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	identitypostgres "github.com/TokenFlux/TokenRouter/internal/identity/postgres"
	"github.com/TokenFlux/TokenRouter/internal/pkg/timezone"
	routingpostgres "github.com/TokenFlux/TokenRouter/internal/routing/postgres"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
)

// native_gateway_integration_test.go sends a real managed-key Chat request
// through the production gateway authorization chain against migrated
// PostgreSQL. The native authority, recipient key and subscription reader are
// the real owners; only the purchase and its paid grant are seeded rows, because
// payment collection belongs to the joined browser journey.
//
// The request must stop before any handler with the exhausted-allowance
// contract Desktop reads: HTTP 402, the stable code, the plan, the reset time
// and the cabinet upgrade link. No admission may be retained for the refusal.

// TestNativeExhaustedAllowanceHTTPContract exhausts a native paid period and then
// posts a Chat request with its managed key. The response must carry the
// documented 402 upgrade contract, and neither the upstream handler nor the
// native admission table may observe the refused request.
func TestNativeExhaustedAllowanceHTTPContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db := postgrescontainer.New(t)
	client := ent.NewClient(ent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var user, group, plan int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO users(email,password_hash,balance) VALUES('native-exhausted@example.invalid','synthetic',100) RETURNING id`).Scan(&user))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO groups(name) VALUES('Native exhausted') RETURNING id`).Scan(&group))
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO subscription_plans(name,price) VALUES('Lite',6) RETURNING id`).Scan(&plan))
	origin, epoch := "https://native-exhausted.example.invalid", strings.Repeat("e", 32)
	calendar := timezone.NewCalendar(time.UTC)
	subscriptions := billingpostgres.NewUserSubscriptionRepository(client)
	users := identitypostgres.NewUserStore(client, db)
	keys := apikey.NewAPIKeyService(keypostgres.NewKeyStore(client, db, nil), users, routingpostgres.NewGroupStore(client, db, routingpostgres.GroupStoreOptions{}), subscriptions, nil, nil, nil)
	authority, err := identitypostgres.NewNativeClientStore(db, origin, epoch)
	require.NoError(t, err)
	resources := nativeClientResources{db: db, subscriptions: subscriptions, keys: keys, calendar: calendar, origin: origin}
	service, err := identity.NewNativeClientService(origin, authority, users, nativeRecipientKeys{keys: keys}, resources, nil)
	require.NoError(t, err)
	verifier := strings.Repeat("v", 43)
	challenge := sha256.Sum256([]byte(verifier))
	attempt, _, err := service.Begin(ctx, identity.NativeAuthorizeRequest{ClientID: identity.NativeClientID, Resource: origin, InstallationID: strings.Repeat("i", 32), State: strings.Repeat("s", 32), CodeChallenge: base64.RawURLEncoding.EncodeToString(challenge[:]), RedirectURI: "http://127.0.0.1:49152/gettok/callback"})
	require.NoError(t, err)
	_, err = service.Review(ctx, attempt.ID, user, "native-exhausted-browser")
	require.NoError(t, err)
	callback, err := service.Approve(ctx, attempt.ID, user, "native-exhausted-browser", true)
	require.NoError(t, err)
	redirect, err := url.Parse(callback)
	require.NoError(t, err)
	tokens, err := service.Token(ctx, identity.NativeTokenRequest{GrantType: "authorization_code", ClientID: identity.NativeClientID, Resource: origin, Code: redirect.Query().Get("code"), CodeVerifier: verifier, RedirectURI: attempt.RedirectURI})
	require.NoError(t, err)

	// Seed one current paid period whose whole USD 6 allowance is already used.
	terms := billing.NativePaidTerms{PlanName: "Lite", OfferID: "gettok-lite", OfferVersion: "1", PolicyVersion: "1", GroupIDs: []int64{group}, GroupRates: map[int64]float64{group: 1}, Models: []string{"synthetic-text"}, MaxInputBytes: 4096, MaxOutputTokens: 128, MaxAccepted: 2, MaxRequestCostUSD: 1}
	raw, err := json.Marshal(terms)
	require.NoError(t, err)
	var start, end time.Time
	require.NoError(t, db.QueryRowContext(ctx, `SELECT date_trunc('second',clock_timestamp()-INTERVAL '1 day'),date_trunc('second',clock_timestamp()+INTERVAL '29 days')`).Scan(&start, &end))
	var order, grant int64
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO payment_orders(user_id,amount,pay_amount,expires_at,out_trade_no,payment_type,order_type,plan_id,status) VALUES($1,6,6,$2,'native-exhausted','paddle_native','subscription',$3,'COMPLETED') RETURNING id`, user, end, plan).Scan(&order))
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_purchases(id,user_id,order_id,plan_id,request_key,financial_scope,scope,offer,terms,expected_minor_units,allowance_usd,state) VALUES('native-exhausted',$1,$2,$3,'native-exhausted','synthetic','{}','{}',$4,'600',6,'active')`, user, order, plan, string(raw))
	require.NoError(t, err)
	require.NoError(t, db.QueryRowContext(ctx, `INSERT INTO user_subscriptions(user_id,plan_id,starts_at,expires_at,status,native_paid_cycle_id,funding_policy,paid_terms,monthly_window_start,monthly_limit_usd,source_order_id) VALUES($1,$2,$3,$4,'active','native-exhausted',$5,$6,$3,6,$7) RETURNING id`, user, plan, start, end, billing.NativeSubscriptionOnlyV1, string(raw), order).Scan(&grant))
	_, err = db.ExecContext(ctx, `INSERT INTO gettok_native_paid_cycles(id,purchase_id,order_id,financial_scope,provider_subscription_ref,transaction_ref,starts_at,ends_at,grant_id,minor_units) VALUES('native-exhausted','native-exhausted',$1,'synthetic','native-exhausted-subscription','native-exhausted',$2,$3,$4,'600')`, order, start, end, grant)
	require.NoError(t, err)
	recipient, err := service.EnsureRecipient(ctx, tokens.Connection, strings.Repeat("b", 32), identity.NativeRecipientRequest{OperationID: strings.Repeat("o", 32), SubscriptionID: strconv.FormatInt(grant, 10), GroupID: strconv.FormatInt(group, 10), ModelID: "synthetic-text", RuntimeID: "opencode"})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE user_subscriptions SET monthly_usage_usd=6 WHERE id=$1`, grant)
	require.NoError(t, err)

	// Compose the production authorization chain with the real native policy.
	// The handler only records that a refused request never reached execution.
	policy := &nativeGatewayPolicy{
		client:     &nativeClientRuntime{Service: service, Store: authority},
		funds:      billingpostgres.NewSettlementStore(db, calendar, nil),
		keys:       keys,
		epoch:      epoch,
		calendar:   calendar,
		upgradeURL: origin + nativeUpgradePath,
	}
	reader := billing.NewSubscriptionService(nil, subscriptions, billingpostgres.NewSubscriptionMutations(client), billing.DateRuntime{Calendar: &calendar})
	reached := false
	router := gin.New()
	router.POST("/v1/chat/completions", newGatewayAuthorization(keys, reader, &config.Config{}, false, policy), func(c *gin.Context) {
		reached = true
		c.Status(http.StatusOK)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"synthetic-text","messages":[{"role":"user","content":"hi"}],"max_completion_tokens":16}`))
	request.Header.Set("Authorization", "Bearer "+recipient.Credential)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)

	require.False(t, reached, "an exhausted allowance must stop before execution")
	require.Equal(t, http.StatusPaymentRequired, recorder.Code, recorder.Body.String())
	require.Equal(t, "native_subscription_allowance_exhausted", recorder.Header().Get("X-GetTok-Error-Code"))
	require.Empty(t, recorder.Header().Get("Retry-After"))
	var body struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
			GetTok  struct {
				Reason       string `json:"reason"`
				ResetsAt     string `json:"resets_at"`
				PeriodEndsAt string `json:"period_ends_at"`
				Plan         struct {
					ID      string `json:"id"`
					Name    string `json:"name"`
					OfferID string `json:"offer_id"`
				} `json:"plan"`
				UpgradeURL string `json:"upgrade_url"`
			} `json:"gettok"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &body))
	t.Logf("native exhausted refusal: %s", recorder.Body.String())
	require.Equal(t, "insufficient_quota", body.Error.Type)
	require.Equal(t, "native_subscription_allowance_exhausted", body.Error.Code)
	require.Contains(t, body.Error.Message, "monthly usage limit exceeded")
	require.Contains(t, body.Error.Message, origin+"/subscriptions?intent=upgrade")
	require.Equal(t, "monthly", body.Error.GetTok.Reason)
	require.Equal(t, end.UTC().Format(time.RFC3339), body.Error.GetTok.ResetsAt)
	require.Equal(t, end.UTC().Format(time.RFC3339), body.Error.GetTok.PeriodEndsAt)
	require.Equal(t, strconv.FormatInt(plan, 10), body.Error.GetTok.Plan.ID)
	require.Equal(t, "Lite", body.Error.GetTok.Plan.Name)
	require.Equal(t, "gettok-lite", body.Error.GetTok.Plan.OfferID)
	require.Equal(t, origin+"/subscriptions?intent=upgrade", body.Error.GetTok.UpgradeURL)
	var admissions int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT COUNT(*) FROM gettok_native_admissions WHERE user_id=$1`, user).Scan(&admissions))
	require.Zero(t, admissions, "a refused request must not retain paid capacity")
}
