package postgres

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"hash/fnv"
	"time"
)

// advisory_lock.go coordinates database-wide work through PostgreSQL session
// advisory locks. Acquiring a lock reserves one SQL connection until protected
// work finishes, so callers need separate pool capacity for queries performed
// through the shared database handle. A busy lock supplies no cleanup function;
// successful acquisition transfers responsibility for one release call to the
// caller without transferring ownership of the database pool itself.
//
// Release attempts unlock with an independent bounded context even when the
// protected operation was canceled. A successful unlock permits ordinary pool
// reuse. An acquisition or unlock error marks the reserved driver connection
// bad through the standard database/sql contract, preventing a possibly locked
// session from returning as an idle connection. Callers can select boolean
// admission or the error-returning acquisition API while retaining the same
// cleanup behavior.

// HashAdvisoryLockID derives a stable signed FNV-1a identifier from key.
func HashAdvisoryLockID(key string) int64 {
	h := fnv.New64a()
	// FNV Write consumes every supplied byte and returns a nil error, so
	// discarding its result still hashes the complete caller-supplied maintenance identity.
	_, _ = h.Write([]byte(key))
	return int64(h.Sum64())
}

// TryAcquireDBAdvisoryLock attempts a session advisory lock, treating
// database errors as failure to acquire. A successful caller invokes release
// once after its work; callers needing diagnostics use
// TryAcquireDBAdvisoryLockWithError.
func TryAcquireDBAdvisoryLock(ctx context.Context, db *sql.DB, lockID int64) (func(), bool) {
	// This convenience API exposes admission as a boolean. Discard acquisition
	// diagnostics here; maintenance callers needing the failure reason use the
	// error-returning variant.
	release, acquired, _ := TryAcquireDBAdvisoryLockWithError(ctx, db, lockID)
	return release, acquired
}

// TryAcquireDBAdvisoryLockWithError reserves a SQL connection and attempts
// lockID on that session. Nil db or a busy lock returns no acquisition; nil
// ctx selects a background context. Acquisition errors return diagnostics.
//
// On success, call release once after the protected work. Cleanup uses an
// independent two-second budget and returns a successfully unlocked connection
// to its pool. An acquisition or unlock error discards the driver session
// instead of permitting reuse while its PostgreSQL lock outcome remains uncertain.
func TryAcquireDBAdvisoryLockWithError(ctx context.Context, db *sql.DB, lockID int64) (func(), bool, error) {
	if db == nil {
		return nil, false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Keep the reserved session until release: PostgreSQL session locks follow
	// that connection, so returning it before protected work ends permits reuse.
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("open advisory-lock connection: %w", err)
	}

	acquired := false
	if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", lockID).Scan(&acquired); err != nil {
		// A query failure can leave the session lock acquired despite no result.
		// Discard even recoverable driver errors before returning this uncertain session.
		_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		_ = conn.Close()
		return nil, false, fmt.Errorf("query advisory lock: %w", err)
	}
	if !acquired {
		_ = conn.Close()
		return nil, false, nil
	}

	release := func() {
		// Work cancellation must not skip the unlock attempt. Its separate budget
		// bounds cleanup before reusing or discarding the reserved session.
		unlockCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", lockID); err != nil {
			// Recoverable SQL errors do not automatically discard driver connections.
			// Mark this reserved session bad before it can return to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
		_ = conn.Close()
	}
	return release, true, nil
}
