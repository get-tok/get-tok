package usage

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// service_test.go verifies that personal resource restrictions survive missing
// optional repository capabilities. The service receives no usable broader
// repository, so a fallback that discards the restriction cannot hide behind
// plausible fixture data or an unchanged HTTP response shape.

// TestPersonalDashboardRejectsMissingScopeCapability supplies no personal
// dashboard reader. The service must return its scope error before attempting
// a broader query that cannot represent persisted team exclusion.
func TestPersonalDashboardRejectsMissingScopeCapability(t *testing.T) {
	service := NewUsageService(nil)
	_, err := service.GetPersonalDashboardStats(context.Background(), 42)
	require.ErrorIs(t, err, ErrUsageScopeUnsupported)
}
