package app

import (
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// native_client_resources_test.go checks allowance formatting at the native
// presentation boundary. Unlimited limits retain their distinct representation,
// UTC anchors remain explicit, and malformed observations cannot become a
// successful zero balance or a misleading percentage in the Desktop card.

// TestNativeAllowanceRejectsInvalidAmounts supplies unlimited and malformed display amounts.
// Unlimited stays distinct from unknown, while invalid numeric observations remain errors.
func TestNativeAllowanceRejectsInvalidAmounts(t *testing.T) {
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.FixedZone("fixture", 10800))
	window, err := nativeAllowanceWindow("paid_period", start, start.AddDate(0, 1, 0), nil, 3)
	require.NoError(t, err)
	require.True(t, window.Unlimited)
	require.Nil(t, window.Limit)
	require.Nil(t, window.Remaining)
	require.Equal(t, time.UTC, window.StartsAt.Location())
	for _, invalid := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, err = nativeAllowanceWindow("paid_period", start, start.AddDate(0, 1, 0), &invalid, 0)
		require.Error(t, err)
	}
	_, err = nativeAllowanceWindow("paid_period", start, start.AddDate(0, 1, 0), nil, -1)
	require.Error(t, err)
}
