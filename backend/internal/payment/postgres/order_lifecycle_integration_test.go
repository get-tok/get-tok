//go:build integration

package postgres

import (
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"

	dbent "github.com/TokenFlux/TokenRouter/ent"
	"github.com/TokenFlux/TokenRouter/internal/payment"
)

// order_lifecycle_integration_test.go checks the legacy order maintenance
// queries against orders written by the production native purchase store on the
// fully migrated PostgreSQL schema.

// TestNativePaymentsPendingOrderSkipsLegacyExpiry keeps an abandoned native
// checkout out of provider-registry expiry. The native store writes its order
// as the native order type; once that pending order is past its expiry, the
// legacy expiry query must still return only ordinary pending orders.
func TestNativePaymentsPendingOrderSkipsLegacyExpiry(t *testing.T) {
	f := newNativeFinancialFixture(t)
	var orderType, status string
	if err := f.db.QueryRowContext(f.ctx, `SELECT order_type,status FROM payment_orders WHERE id=$1`, f.purchase.OrderID).Scan(&orderType, &status); err != nil {
		t.Fatal(err)
	}
	if orderType != payment.OrderTypeNativeRecurring || status != payment.OrderStatusPending {
		t.Fatalf("native order type/status = %q/%q", orderType, status)
	}
	var legacyID int64
	if err := f.db.QueryRowContext(f.ctx, `INSERT INTO payment_orders
(user_id,user_email,user_name,amount,pay_amount,recharge_code,out_trade_no,payment_type,payment_trade_no,order_type,status,expires_at,client_ip,src_host)
SELECT id,email,username,10,10,'EXPIRY-LEGACY',$2,'alipay','',$3,$4,clock_timestamp()+interval '1 hour','127.0.0.1','api.example.com'
FROM users WHERE id=$1 RETURNING id`, f.purchase.UserID, "native_expiry_legacy_"+f.purchase.ID, payment.OrderTypeBalance, payment.OrderStatusPending).Scan(&legacyID); err != nil {
		t.Fatal(err)
	}
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, f.db)))
	// Both orders expire within the next day; one day later covers either deadline.
	orders, err := NewOrderStore(client).ExpiredPending(f.ctx, time.Now().Add(25*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	foundLegacy := false
	for _, order := range orders {
		if order.ID == f.purchase.OrderID {
			t.Fatalf("legacy expiry selected native order %d", order.ID)
		}
		foundLegacy = foundLegacy || order.ID == legacyID
	}
	if !foundLegacy {
		t.Fatalf("legacy expiry omitted ordinary pending order %d", legacyID)
	}
}
