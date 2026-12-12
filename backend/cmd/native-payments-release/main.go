package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"

	_ "github.com/TokenFlux/TokenRouter/ent/runtime"
	"github.com/TokenFlux/TokenRouter/internal/app/bootstrap"
	"github.com/TokenFlux/TokenRouter/internal/config"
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
	ctx := context.Background()
	client, db, err := bootstrap.InitEnt(ctx, cfg)
	if err != nil {
		return fmt.Errorf("initialize database: %v", err)
	}
	defer func() { _ = client.Close() }()
	previous, err := paymentpostgres.ReleaseNativeOneTime(ctx, db, *purchase, *operator, *reason)
	if err != nil {
		return fmt.Errorf("release native purchase: %w", err)
	}
	fmt.Printf("released native purchase %s (previous state %s)\n", *purchase, previous)
	return nil
}
