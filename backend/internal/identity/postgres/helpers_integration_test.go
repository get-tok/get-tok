//go:build integration

package postgres

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/stretchr/testify/require"

	dbent "github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/identity"
	"github.com/TokenFlux/TokenRouter/internal/testutil/postgrescontainer"
)

// helpers_integration_test.go supplies the shared migrated PostgreSQL
// fixture and explicit authority facts for central session and lifecycle tests.
// Each test owns its database; helpers observe real lock boundaries without
// turning elapsed time into evidence that a transaction reached a barrier.

// centralStoreFixture builds matching real database participants for one test.
func centralStoreFixture(t *testing.T) (*CentralSessionStore, *sql.DB, time.Time) {
	t.Helper()
	db := postgrescontainer.New(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	users := NewUserStore(client, db)
	now := time.Now().UTC().Truncate(time.Microsecond)
	state := NewAuthState(client, &identity.AuthDependencies{Users: users})
	return NewCentralSessionStore(db, client, state, func() time.Time { return now }), db, now
}

// centralCompletion creates independently issued evidence for one authority account.
func centralCompletion(now time.Time, account, email, secret string) identity.CentralLoginCompletion {
	policy := identity.CentralConsumerPolicy{ConsumerID: "gettok", AuthorityIncarnation: "authority-test", OrdinaryPolicyID: "gettok-ordinary-login", OrdinaryPolicyVersion: 1}
	status := identity.CentralStatusEvidence{Account: identity.CentralAccountReference{AccountID: account, AuthorityIncarnation: policy.AuthorityIncarnation}, ConsumerID: policy.ConsumerID, Eligibility: identity.CentralEligibilityActive, Revision: 1, SecurityEpoch: 1, AttachmentGeneration: 1, ObservedAt: now, ValidUntil: now.Add(identity.CentralSourceLease)}
	return identity.CentralLoginCompletion{
		Intent: identity.CentralLoginIntent{Intent: identity.CentralIntentRegister}, Issuer: "https://identity.test/realms/test", Subject: "subject-" + account,
		Status: status, Policy: policy, RequestStartedAt: now,
		NewUser: &identity.User{Email: email, PasswordHash: "unusable-fixture-hash", CentralManaged: true, Role: "user", Status: "active", Balance: 17, Concurrency: 2},
		Session: identity.CentralSession{Digest: identity.CentralSecretDigest(secret), CSRFSecret: strings.Repeat("c", 64), Account: status.Account, SecurityEpoch: 1, AttachmentGeneration: 1, CreatedAt: now, ExpiresAt: now.Add(4 * time.Minute), Admission: identity.CentralSessionAdmission{AuthoritySessionID: "qualified-session-" + account, Profile: identity.CentralProfileProviderSession, PolicyID: policy.OrdinaryPolicyID, PolicyVersion: 1, AuthenticatedAt: now.Add(-time.Minute), ValidUntil: now.Add(4 * time.Minute)}},
	}
}

// waitCentralStoreLock observes a specific PostgreSQL blocking relationship.
// Query text identifies the store boundary, so elapsed time cannot substitute
// for evidence that the competing operation actually reached its intended lock.
func waitCentralStoreLock(t *testing.T, ctx context.Context, db *sql.DB, blocker int, statement string) int {
	t.Helper()
	var waiter int
	require.Eventually(t, func() bool {
		err := db.QueryRowContext(ctx, `SELECT pid FROM pg_stat_activity
 WHERE datname=current_database() AND wait_event_type='Lock'
 AND $1::int=ANY(pg_blocking_pids(pid)) AND strpos(query,$2)>0 LIMIT 1`, blocker, statement).Scan(&waiter)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond, "no store query %q blocked behind backend %d", statement, blocker)
	return waiter
}

// receiveCentralStoreResult waits for one asynchronous persistence outcome.
// Buffered result channels let cancelled writers release their transaction even
// when a failed assertion has already stopped the test from receiving results.
func receiveCentralStoreResult(ctx context.Context, result <-chan error) error {
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
