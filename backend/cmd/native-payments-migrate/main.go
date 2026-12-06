//go:build integration

package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	"github.com/TokenFlux/TokenRouter/migrations"
)

// main.go applies the complete native migration history to an explicitly named
// disposable loopback test database. Qualification uses the application's real
// migration owner and checksum rules rather than constructing an approximate
// schema that could hide incompatibility with existing payment and grant tables.

// main migrates only a disposable test database and closes its connection pool.
// The required environment reference identifies loopback and a database name ending
// in _test. Errors remain failures without printing credentials or connection strings.
func main() {
	if err := migrate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// migrate applies the original embedded files under the existing reserved migration lock.
// Its bounded context covers acquisition and all SQL operations. The connection
// pool remains available until the migration owner finishes or returns failure.
func migrate() error {
	dsn := os.Getenv("GETTOK_NATIVE_DATABASE_URL")
	u, err := url.Parse(dsn)
	if err != nil || (u.Hostname() != "127.0.0.1" && u.Hostname() != "localhost") || !strings.HasSuffix(u.Path, "_test") {
		return fmt.Errorf("GETTOK_NATIVE_DATABASE_URL must identify a disposable loopback _test database")
	}
	db, err := postgresinfra.Open(dsn, false)
	if err != nil {
		return fmt.Errorf("open native qualification database")
	}
	defer func() { _ = db.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if err := postgresinfra.ApplyMigrations(ctx, db, migrations.FS); err != nil {
		return fmt.Errorf("native migration failed: %w", err)
	}
	fmt.Println("Native payment qualification migrations applied")
	return nil
}
