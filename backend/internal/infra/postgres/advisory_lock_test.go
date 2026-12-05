package postgres

import (
	"context"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
)

// advisory_lock_test.go models maintenance admission and release through the
// existing SQLMock driver and a real database/sql pool. Busy locks return no
// cleanup function; an acquired lock produces an unlock statement carrying the
// same hashed identity. The successful release case keeps the underlying driver
// connection available for ordinary pool reuse after protected work finishes.
//
// Failure cases supply recoverable SQL errors rather than driver.ErrBadConn,
// then require physical driver closure before closing the fixture database.
// Pool statistics independently show that the uncertain session was removed.
// Canceling the original work context before release also verifies that cleanup
// still reaches the driver. These tests cover pool lifecycle, while PostgreSQL
// integration tests establish cross-session lock exclusion.

// TestDatabaseHeavyMaintenanceLockRejectsConcurrentTask supplies a busy
// maintenance advisory lock through SQLMock. It requires false admission and
// no release function, then checks the expected lock query was used.
func TestDatabaseHeavyMaintenanceLockRejectsConcurrentTask(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	mock.ExpectQuery("SELECT pg_try_advisory_lock").
		WithArgs(HashAdvisoryLockID("maintenance:database-heavy")).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(false))

	release, acquired, err := TryAcquireDBAdvisoryLockWithError(context.Background(), db, HashAdvisoryLockID("maintenance:database-heavy"))
	if err != nil {
		t.Fatalf("acquire lock: %v", err)
	}
	if acquired || release != nil {
		t.Fatalf("acquired = %v release = %v, want busy", acquired, release != nil)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

// TestDatabaseHeavyMaintenanceLockReleasesSession models successful
// maintenance lock admission followed by release. It requires a release
// function and checks the unlock statement uses the same hashed identifier as
// acquisition.
func TestDatabaseHeavyMaintenanceLockReleasesSession(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer func() { _ = db.Close() }()

	mock.ExpectQuery("SELECT pg_try_advisory_lock").
		WithArgs(HashAdvisoryLockID("maintenance:database-heavy")).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
	mock.ExpectExec("SELECT pg_advisory_unlock").
		WithArgs(HashAdvisoryLockID("maintenance:database-heavy")).
		WillReturnResult(sqlmock.NewResult(0, 1))

	release, acquired, err := TryAcquireDBAdvisoryLockWithError(context.Background(), db, HashAdvisoryLockID("maintenance:database-heavy"))
	if err != nil {
		t.Fatalf("acquire lock: %v", err)
	}
	if !acquired || release == nil {
		t.Fatalf("acquired = %v release = %v, want acquired", acquired, release != nil)
	}
	release()
	if connections := db.Stats().OpenConnections; connections != 1 {
		t.Fatalf("open connections after successful unlock = %d, want reusable session", connections)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations: %v", err)
	}
}

// TestDatabaseHeavyMaintenanceFailedAcquireDiscardsSession makes acquisition fail
// without proving that PostgreSQL left the session unlocked. It requires physical
// driver closure before fixture shutdown and preserves the original query error.
func TestDatabaseHeavyMaintenanceFailedAcquireDiscardsSession(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer func() { _ = db.Close() }()
	lockID := HashAdvisoryLockID("dashboard:aggregation:leader")
	queryErr := errors.New("recoverable acquisition failure")
	mock.ExpectQuery("SELECT pg_try_advisory_lock").
		WithArgs(lockID).
		WillReturnError(queryErr)
	mock.ExpectClose()

	release, acquired, err := TryAcquireDBAdvisoryLockWithError(context.Background(), db, lockID)
	if !errors.Is(err, queryErr) || acquired || release != nil {
		t.Fatalf("acquire lock: acquired=%v release=%v err=%v, want original query error", acquired, release != nil, err)
	}
	if connections := db.Stats().OpenConnections; connections != 0 {
		t.Fatalf("open connections after failed acquisition = %d, want uncertain session discarded", connections)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations before database shutdown: %v", err)
	}
}

// TestDatabaseHeavyMaintenanceFailedUnlockDiscardsSession leaves unlock uncertain
// after protected work was canceled. It requires driver closure before database
// shutdown, so returning the locked connection to the idle pool fails this test.
func TestDatabaseHeavyMaintenanceFailedUnlockDiscardsSession(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("create sql mock: %v", err)
	}
	defer func() { _ = db.Close() }()
	lockID := HashAdvisoryLockID("dashboard:aggregation:leader")
	mock.ExpectQuery("SELECT pg_try_advisory_lock").
		WithArgs(lockID).
		WillReturnRows(sqlmock.NewRows([]string{"pg_try_advisory_lock"}).AddRow(true))
	mock.ExpectExec("SELECT pg_advisory_unlock").
		WithArgs(lockID).
		WillReturnError(errors.New("recoverable unlock failure"))
	mock.ExpectClose()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	release, acquired, err := TryAcquireDBAdvisoryLockWithError(ctx, db, lockID)
	if err != nil || !acquired || release == nil {
		t.Fatalf("acquire lock: acquired=%v release=%v err=%v", acquired, release != nil, err)
	}
	cancel()
	release()
	if connections := db.Stats().OpenConnections; connections != 0 {
		t.Fatalf("open connections after failed unlock = %d, want uncertain session discarded", connections)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sql expectations before database shutdown: %v", err)
	}
}
