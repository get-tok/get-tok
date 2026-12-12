package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/config"
	postgresinfra "github.com/TokenFlux/TokenRouter/internal/infra/postgres"
	paymentpostgres "github.com/TokenFlux/TokenRouter/internal/payment/postgres"
)

// main.go releases one native one-time purchase whose crypto payment can no longer complete,
// for example a short payment an operator has refunded. The purchase becomes expired so its
// payer can buy again; receipts, transaction holds and the payment audit trail stay.

// main runs the release and exits with status one on any failure.
func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}

// run validates the flags, opens the configured database and releases the purchase. The
// operator and reason are required and are stored in payment_audit_logs with the release.
// The command never applies migrations or bootstrap secrets: it only opens the database and
// refuses one whose schema predates the release semantics this binary was built with.
func run() error {
	purchase := flag.String("purchase", "", "required native purchase id")
	operator := flag.String("operator", "", "required operator name for the payment audit log")
	reason := flag.String("reason", "", "required reason for the payment audit log")
	flag.Parse()
	if *purchase == "" || *operator == "" || *reason == "" {
		return fmt.Errorf("--purchase, --operator and --reason are required")
	}
	cfg, err := config.LoadForBootstrap()
	if err != nil {
		return fmt.Errorf("load config: %v", err)
	}
	// One release waits for the payer lock that payment callbacks also take. A minute covers a callback
	// in flight; anything longer is a stuck lock the operator should see as an error, not a silent wait.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	db, err := postgresinfra.Open(cfg.Database.DSNWithTimezone(cfg.Timezone), false)
	if err != nil {
		return fmt.Errorf("open database: %v", err)
	}
	defer func() { _ = db.Close() }()
	// The command runs one schema check and one release transaction in sequence, so one connection is
	// enough and it never adds pressure to the pool the running server shares.
	db.SetMaxOpenConns(1)
	if err := paymentpostgres.RequireNativeReleaseSchema(ctx, db); err != nil {
		return fmt.Errorf("check database schema: %w", err)
	}
	previous, err := paymentpostgres.ReleaseNativeOneTime(ctx, db, *purchase, *operator, *reason)
	if err != nil {
		return fmt.Errorf("release native purchase: %w", err)
	}
	fmt.Printf("released native purchase %s (previous state %s)\n", *purchase, previous)
	return nil
}
