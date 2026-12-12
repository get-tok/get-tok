//go:build integration

package postgres

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TokenFlux/TokenRouter/internal/payment"
	"github.com/TokenFlux/TokenRouter/internal/payment/nativehost"
)

// native_service_scenario_integration_test.go connects the actual Go command client and
// native SQL evidence owner to the installed TypeScript service qualification.
// It covers both recurring Paddle and one-time NOWPayments synthetic scopes without
// moving payment or grant authority into the bridge. The bridge is compiled only
// into a test binary and runs inside the disposable PostgreSQL launcher's process tree.
// Every paid effect still enters through NativeStore.Receive.
//
// The fixture intentionally loses the first committed paid acknowledgment and
// does not save the checkout response into the native order. This tests durable
// detached request correlation after a lost response, followed by the SDK's
// normal retry. Owner restores use complete disposable database archives while
// normal command and evidence admission is externally fenced and drained.

const (
	// Independent synthetic credentials belong only to the isolated test processes and never authorize a real deployment or provider account.
	nativeBridgeSecret               = "synthetic-native-bridge-secret-000000000000"
	nativeBridgeCallbackSecret       = "synthetic-native-callback-secret-000000000"
	nativeBridgeServiceSecret        = "synthetic-native-service-secret-0000000000"
	nativeBridgeManualCallbackSecret = "synthetic-native-manual-callback-secret-0000000000"
	nativeBridgeManualServiceSecret  = "synthetic-native-manual-service-secret-0000000000"
)

// nativeServiceBridge retains fixture authority and observations across fenced owner restores.
type nativeServiceBridge struct {
	fixture           *nativeFinancialFixture // Actual native financial owner fixture.
	fenced            atomic.Bool             // Externally controlled qualification admission fence.
	lost              atomic.Bool             // First committed paid acknowledgment loss marker.
	deliveries        atomic.Int64            // Actual authenticated callback delivery attempts.
	appliedDeliveries atomic.Int64            // Repeated completed paid receipt responses.
	stop              chan struct{}           // Test process shutdown completion signal.
}

// serviceSecret selects the isolated host bearer for the fixture's provider scope.
// It keeps the manual one-time credential distinct from the recurring Paddle credential used by the same bridge.
func (b *nativeServiceBridge) serviceSecret() string {
	if b.fixture.scope.Provider == "nowpayments" {
		return nativeBridgeManualServiceSecret
	}
	return nativeBridgeServiceSecret
}

// callbackSecret selects the separate evidence bearer for the fixture's provider scope.
// The manual NOWPayments lane must never accept the Paddle callback credential or vice versa.
func (b *nativeServiceBridge) callbackSecret() string {
	if b.fixture.scope.Provider == "nowpayments" {
		return nativeBridgeManualCallbackSecret
	}
	return nativeBridgeCallbackSecret
}

// TestNativePaymentsServiceBridge serves an isolated native owner for the installed
// service qualification. The requested fixture profile selects recurring Paddle or
// one-time NOWPayments; ordinary SQL runs skip this opt-in bridge process.
func TestNativePaymentsServiceBridge(t *testing.T) {
	if os.Getenv("GETTOK_NATIVE_SERVICE_BRIDGE") != "true" {
		t.Skip("installed service qualification owns this bridge")
	}
	profile := strings.TrimSpace(os.Getenv("GETTOK_NATIVE_SERVICE_BRIDGE_PROFILE"))
	if profile == "" {
		profile = "monthly"
	}
	if profile != "monthly" && profile != "one_time" {
		t.Fatalf("unsupported native service bridge profile %q", profile)
	}
	f := newNativeFinancialProfileFixture(t, profile)
	if os.Getenv("GETTOK_NATIVE_SERVICE_BRIDGE_SIMULATED_COLLECTION") == "true" {
		// The live NOWPayments sandbox finishes payments without crypto; opt in as a sandbox evaluation deployment would.
		store, err := NewNativeStore(f.db, f.scope, f.producer, WithTransferPolicy(payment.NativeTransferSandboxTron), WithSimulatedSandboxCollection())
		if err != nil {
			t.Fatal(err)
		}
		f.store = store
	}
	bridge := &nativeServiceBridge{fixture: f, stop: make(chan struct{})}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: bridge, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second}
	defer func() {
		// Shutdown lets the /shutdown handler flush its response before the connection closes;
		// Close could cut it off, so the parent saw an error and signalled a process already exiting.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			t.Errorf("close native service bridge: %v", err)
		}
	}()
	go func() { _ = server.Serve(listener) }()
	info := map[string]any{
		"url": "http://" + listener.Addr().String(), "scope": f.scope, "producerNamespace": f.producer,
		"offer": f.purchase.Catalog.Offer, "buyerId": strconv.FormatInt(f.purchase.UserID, 10), "requestKey": f.purchase.RequestKey,
	}
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("NATIVE_BRIDGE %s\n", raw)
	select {
	case <-bridge.stop:
	case <-time.After(6 * time.Minute):
		t.Fatal("installed service qualification exceeded its deadline")
	}
}

// ServeHTTP exposes bounded test controls without bypassing the production command client or SQL owner.
// Its caller must provide the isolated bridge credential. The callback accepts
// its separate evidence credential and refuses admission while restore is fenced.
func (b *nativeServiceBridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Payments-Contract", "1")
	r.Body = http.MaxBytesReader(w, r.Body, 2*1024*1024)
	// The manual scope uses the provider-specific application route; the monthly Paddle fixture keeps its original path.
	if r.URL.Path == "/internal/payments/evidence" || r.URL.Path == "/internal/payments/evidence/nowpayments" {
		b.evidence(w, r)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+nativeBridgeSecret {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	switch r.URL.Path {
	case "/purchase":
		b.purchase(w, r)
	case "/state":
		b.state(w, r)
	case "/exports":
		receipts, err := b.fixture.store.ExportReceipts(r.Context(), "", 100)
		b.respond(w, receipts, err)
	case "/fence":
		b.fenced.Store(true)
		b.respond(w, map[string]bool{"fenced": true}, nil)
	case "/unfence":
		b.fenced.Store(false)
		b.respond(w, map[string]bool{"fenced": false}, nil)
	case "/shutdown":
		b.respond(w, map[string]bool{"stopped": true}, nil)
		close(b.stop)
	default:
		http.NotFound(w, r)
	}
}

// respond retains actual fixture failures without fabricating a successful protocol result.
func (b *nativeServiceBridge) respond(w http.ResponseWriter, value any, err error) {
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_ = json.NewEncoder(w).Encode(value)
}

// purchase uses the native Go facade against the installed service's real SDK.
// The native order already exists; withholding SaveCheckout deliberately models
// loss of the initial response before GetTok learns the generated intent. A
// command with save retains the response as the production host adapter does,
// including the provider transaction the checkout names.
func (b *nativeServiceBridge) purchase(w http.ResponseWriter, r *http.Request) {
	if b.fenced.Load() {
		http.Error(w, "restore fenced", http.StatusServiceUnavailable)
		return
	}
	var request struct {
		HostURL string `json:"hostUrl"`
		Save    bool   `json:"save"`
	} // Private loopback host selected by the parent fixture.
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		http.Error(w, "invalid fixture command", http.StatusBadRequest)
		return
	}
	f := b.fixture
	serviceSecret := b.serviceSecret()
	client, err := nativehost.New(nativehost.Config{
		BaseURL: request.HostURL, ServiceSecret: serviceSecret,
		ApplicationID: f.scope.ApplicationID, PaymentAccountID: f.scope.PaymentAccountID, Environment: f.scope.Environment,
	})
	if err != nil {
		b.respond(w, nil, err)
		return
	}
	offer, err := json.Marshal(f.purchase.Catalog.Offer)
	if err != nil {
		b.respond(w, nil, err)
		return
	}
	result, err := client.StartPurchase(r.Context(), nativehost.Purchase{
		BuyerID: strconv.FormatInt(f.purchase.UserID, 10),
		OfferID: f.purchase.Catalog.Offer.OfferID, RequestKey: f.purchase.RequestKey, ExpectedOffer: offer,
	})
	if err == nil && request.Save && result.Kind == "succeeded" && result.Value != nil {
		checkout := payment.NativeCheckout{State: result.Kind, IntentID: result.Value.IntentID, TransactionRef: result.Value.TransactionRef}
		if transfer := result.Value.Checkout.Transfer; transfer != nil {
			checkout.Transfer = &payment.NativeTransfer{Address: transfer.Address, Asset: transfer.Asset, Amount: transfer.Amount}
		}
		err = f.store.SaveCheckout(r.Context(), *f.purchase, checkout)
	}
	b.respond(w, result, err)
}

// evidence commits original SDK bytes through the actual native financial owner.
// The first successful paid commit closes its connection before acknowledgment;
// all subsequent attempts return the original committed message and digest.
func (b *nativeServiceBridge) evidence(w http.ResponseWriter, r *http.Request) {
	callbackSecret := b.callbackSecret()
	if r.Header.Get("Authorization") != "Bearer "+callbackSecret {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if b.fenced.Load() {
		http.Error(w, "restore fenced", http.StatusServiceUnavailable)
		return
	}
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "invalid evidence", http.StatusBadRequest)
		return
	}
	key, err := base64.RawURLEncoding.Strict().DecodeString(r.Header.Get("X-GetTok-Purchase-Key"))
	if err != nil {
		http.Error(w, "invalid correlation", http.StatusBadRequest)
		return
	}
	b.deliveries.Add(1)
	receipt, err := b.fixture.store.Receive(r.Context(), raw, r.Header.Get("X-Payments-Body-Digest"), string(key))
	if err != nil {
		b.respond(w, nil, err)
		return
	}
	if receipt.Disposition == "applied" {
		b.appliedDeliveries.Add(1)
	}
	if receipt.Disposition == "applied" && b.lost.CompareAndSwap(false, true) {
		// The durable receipt and grant survive this intentional transport loss;
		// only the acknowledgment is discarded before normal SDK retry resumes.
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			b.lost.Store(false)
			http.Error(w, "lost-response fixture requires HTTP hijacking", http.StatusInternalServerError)
			return
		}
		connection, _, err := hijacker.Hijack()
		if err != nil {
			b.lost.Store(false)
			b.respond(w, nil, err)
			return
		}
		_ = connection.Close()
		return
	}
	b.respond(w, receipt, nil)
}

// state exports persisted native outcomes for independent service assertions.
// Counts, financial holds and exact paid intervals come from the real owner
// database; no fixture command changes grants, usage, receipts or payment state.
func (b *nativeServiceBridge) state(w http.ResponseWriter, r *http.Request) {
	f := b.fixture
	purchase, err := f.store.FindRequest(r.Context(), f.purchase.UserID, f.purchase.RequestKey)
	if err != nil {
		b.respond(w, nil, err)
		return
	}
	var grants, heldGrants, orders, receipts int
	err = f.db.QueryRowContext(r.Context(), `SELECT
	(SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1),
	(SELECT COUNT(*) FROM user_subscriptions WHERE user_id=$1 AND refund_hold_operation_id IS NOT NULL),
	(SELECT COUNT(*) FROM payment_orders WHERE user_id=$1),
	(SELECT COUNT(*) FROM gettok_native_payment_receipts WHERE producer_namespace=$2)`, f.purchase.UserID, f.producer).Scan(&grants, &heldGrants, &orders, &receipts)
	if err != nil {
		b.respond(w, nil, err)
		return
	}
	rows, err := f.db.QueryContext(r.Context(), `SELECT id,starts_at,ends_at FROM gettok_native_paid_cycles WHERE purchase_id=$1 ORDER BY starts_at`, f.purchase.ID)
	if err != nil {
		b.respond(w, nil, err)
		return
	}
	defer func() { _ = rows.Close() }()
	cycles := make([]map[string]any, 0)
	for rows.Next() {
		var id string
		var start, end time.Time
		if err := rows.Scan(&id, &start, &end); err != nil {
			b.respond(w, nil, err)
			return
		}
		cycles = append(cycles, map[string]any{"id": id, "startsAt": start.UTC(), "endsAt": end.UTC()})
	}
	b.respond(w, map[string]any{
		"grants": grants, "heldGrants": heldGrants, "orders": orders, "receipts": receipts, "cycles": cycles,
		"sdkIntentId": purchase.SDKIntentID, "bindingId": purchase.SDKBindingID, "state": purchase.State,
		"deliveries": b.deliveries.Load(), "appliedDeliveries": b.appliedDeliveries.Load(), "lostAck": b.lost.Load(),
	}, rows.Err())
}
