package app

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/app/lifecycle"
	"github.com/TokenFlux/TokenRouter/internal/config"

	sharedbilling "github.com/get-tok/get-tok/backend/shared-billing"
)

// runtime_shared_billing_test.go verifies independent lifecycle opt-ins and the
// immutable provider routing scope without acquiring a database or network.
// The sink fixture counts only admitted calls, so a changed tenant, environment,
// or connection reference cannot silently deliver accepted usage elsewhere.

// sharedBillingSinkFixture observes accepted adapter calls without external I/O.
type sharedBillingSinkFixture struct {
	calls int // admitted observation count
}

// IngestUsage returns publisher acceptance for the exact fixture event identity.
func (s *sharedBillingSinkFixture) IngestUsage(_ context.Context, event sharedbilling.UsageEvent) (*sharedbilling.IngestResult, error) {
	s.calls++
	return &sharedbilling.IngestResult{Accepted: true, EventID: event.EventID}, nil
}

// TestSharedBillingSinkPinsAcceptedRoutingScope rejects all routing drift before
// invoking its provider adapter. A complete matching snapshot passes unchanged.
func TestSharedBillingSinkPinsAcceptedRoutingScope(t *testing.T) {
	client := &sharedBillingSinkFixture{}
	sink := sharedBillingSink{connectionRef: "connection", tenantRef: "tenant", environmentID: "environment", client: client}
	for _, field := range []string{"provider_connection_ref", "provider_tenant_ref", "provider_environment_id"} {
		event := sharedbilling.UsageEvent{EventID: "event", Properties: map[string]any{"provider_connection_ref": "connection", "provider_tenant_ref": "tenant", "provider_environment_id": "environment"}}
		event.Properties[field] = "changed"
		_, err := sink.IngestUsage(t.Context(), event)
		require.ErrorContains(t, err, "connection mismatch")
	}
	require.Zero(t, client.calls)
	event := sharedbilling.UsageEvent{EventID: "event", Properties: map[string]any{"provider_connection_ref": "connection", "provider_tenant_ref": "tenant", "provider_environment_id": "environment"}}
	result, err := sink.IngestUsage(t.Context(), event)
	require.NoError(t, err)
	require.Equal(t, "event", result.EventID)
	require.Equal(t, 1, client.calls)
}

// TestSharedBillingRuntimeDisabledAndJoined checks default-off construction and
// the existing manager's ownership of an enabled record-only worker. Shutdown
// must cancel and join its loop without waiting for the next polling interval.
func TestSharedBillingRuntimeDisabledAndJoined(t *testing.T) {
	_, err := provideSharedBillingRuntime(&config.Config{}, nil, nil, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	cfg := &config.Config{}
	cfg.Billing.SharedUsageShadow.Enabled = true
	manager := lifecycle.New()
	_, err = provideSharedBillingRuntime(cfg, nil, nil, nil, nil, nil, nil, manager)
	require.NoError(t, err)
	require.NoError(t, manager.Start(t.Context()))
	stop, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, manager.Stop(stop))
}

// TestSharedBillingAggregationWithoutScheduler preserves an absent concrete
// timing wheel across interface assembly. Start and joined shutdown must not
// invoke scheduler methods on a typed-nil receiver in record-only fixtures.
func TestSharedBillingAggregationWithoutScheduler(t *testing.T) {
	aggregation := provideUsageAggregation(nil, nil, nil, nil, nil, nil)
	aggregation.Start()
	stop, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, aggregation.StopContext(stop))
}
