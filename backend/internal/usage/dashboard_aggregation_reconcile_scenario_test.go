package usage

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// dashboard_aggregation_reconcile_scenario_test.go exercises admission around synchronous
// committed-usage repair. Controlled callbacks represent the entire raw-row and
// rollup transaction, including its final commit or rollback. Two independently
// constructed services share a deterministic lease fixture so a competing
// scheduled round, legacy repair, or backfill cannot begin reading while that
// transaction remains in progress. The fixture models exclusion rather than
// database query behavior; PostgreSQL integration tests own persistence evidence.
//
// Shutdown cases separate cancellation from callback completion. They require
// the lease and runtime admission to remain owned until the callback actually
// returns, even after a shutdown caller's waiting context has expired. Error
// and incomplete results remain retryable without retaining a stale local slot.

// TestCommittedUsageRepairExcludesAggregationWriters holds a repair before its
// simulated transaction completion. Both local and independently constructed
// service writers must refuse work until that callback returns and releases.
func TestCommittedUsageRepairExcludesAggregationWriters(t *testing.T) {
	var held atomic.Bool
	locker := func(context.Context, string, string, time.Duration) (func(), bool) {
		if !held.CompareAndSwap(false, true) {
			return nil, false
		}
		return func() { held.Store(false) }, true
	}
	firstRepo := &dashboardAggregationRepoTestStub{}
	secondRepo := &dashboardAggregationRepoTestStub{}
	options := &Options{DashboardAgg: DashboardAggregationConfig{Enabled: true}}
	first := NewDashboardAggregationService(firstRepo, nil, options)
	second := NewDashboardAggregationService(secondRepo, nil, options)
	first.SetSingletonLocker(locker)
	second.SetSingletonLocker(locker)
	first.Start()
	second.Start()
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(func() { cancel(); first.Stop(); second.Stop() })
	entered := make(chan struct{})
	finish := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		complete, err := first.ReconcileCommittedUsage(ctx, func(work context.Context) (bool, error) {
			close(entered)
			select {
			case <-finish:
				return true, nil
			case <-work.Done():
				return false, work.Err()
			}
		})
		if err == nil && !complete {
			err = errors.New("repair completion was lost")
		}
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("repair did not acquire exclusion")
	}
	for _, service := range []*DashboardAggregationService{first, second} {
		service.runScheduledAggregation()
		start := time.Now().Add(-time.Hour)
		require.ErrorIs(t, service.recomputeRange(ctx, start, start.Add(time.Minute)), errDashboardAggregationRunning)
		require.ErrorIs(t, service.backfillRange(ctx, start, start.Add(time.Minute)), errDashboardAggregationRunning)
		called := false
		complete, err := service.ReconcileCommittedUsage(ctx, func(context.Context) (bool, error) {
			called = true
			return true, nil
		})
		require.ErrorIs(t, err, errDashboardAggregationRunning)
		require.False(t, complete)
		require.False(t, called)
	}
	require.Zero(t, firstRepo.aggregateCalls)
	require.Zero(t, secondRepo.aggregateCalls)
	require.True(t, held.Load())
	close(finish)
	require.NoError(t, <-result)
	require.False(t, held.Load())
	complete, err := second.ReconcileCommittedUsage(ctx, func(context.Context) (bool, error) { return true, nil })
	require.NoError(t, err)
	require.True(t, complete)
	require.False(t, held.Load())
}

// TestCommittedUsageRepairJoinsShutdown distinguishes cancellation from actual
// transaction completion. An expired shutdown wait must not release exclusion
// before the canceled repair has finished its simulated rollback.
func TestCommittedUsageRepairJoinsShutdown(t *testing.T) {
	service := NewDashboardAggregationService(&dashboardAggregationRepoTestStub{}, nil, nil)
	var held atomic.Bool
	service.SetSingletonLocker(func(context.Context, string, string, time.Duration) (func(), bool) {
		held.Store(true)
		return func() { held.Store(false) }, true
	})
	service.Start()
	entered := make(chan struct{})
	canceled := make(chan struct{})
	finish := make(chan struct{})
	result := make(chan error, 1)
	t.Cleanup(func() {
		// Release a blocked simulated rollback even when an earlier assertion fails.
		// Stop then joins the registered repair before the fixture can be discarded.
		select {
		case <-finish:
		default:
			close(finish)
		}
		service.Stop()
	})
	go func() {
		_, err := service.ReconcileCommittedUsage(t.Context(), func(work context.Context) (bool, error) {
			close(entered)
			<-work.Done()
			close(canceled)
			<-finish
			return false, work.Err()
		})
		result <- err
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("repair did not start")
	}
	stop, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, service.StopContext(stop), context.Canceled)
	select {
	case <-canceled:
	case <-time.After(5 * time.Second):
		t.Fatal("runtime cancellation did not reach repair")
	}
	require.True(t, held.Load())
	close(finish)
	require.ErrorIs(t, <-result, context.Canceled)
	require.NoError(t, service.StopContext(t.Context()))
	require.False(t, held.Load())
}

// TestCommittedUsageRepairPreservesRetryOutcomes checks lifecycle refusal and
// callback results without introducing background work. Failed or incomplete
// repairs release admission so the next receipt attempt can execute.
func TestCommittedUsageRepairPreservesRetryOutcomes(t *testing.T) {
	service := NewDashboardAggregationService(&dashboardAggregationRepoTestStub{}, nil, nil)
	t.Cleanup(service.Stop)
	called := false
	repair := func(context.Context) (bool, error) { called = true; return true, nil }
	_, err := service.ReconcileCommittedUsage(t.Context(), repair)
	require.Error(t, err)
	require.False(t, called)
	service.Start()
	_, err = service.ReconcileCommittedUsage(t.Context(), nil)
	require.Error(t, err)
	failure := errors.New("transaction rolled back")
	complete, err := service.ReconcileCommittedUsage(t.Context(), func(work context.Context) (bool, error) {
		deadline, bounded := work.Deadline()
		require.True(t, bounded)
		require.LessOrEqual(t, time.Until(deadline), defaultDashboardAggregationTimeout)
		return false, failure
	})
	require.ErrorIs(t, err, failure)
	require.False(t, complete)
	complete, err = service.ReconcileCommittedUsage(t.Context(), func(context.Context) (bool, error) { return false, nil })
	require.NoError(t, err)
	require.False(t, complete)
	complete, err = service.ReconcileCommittedUsage(t.Context(), repair)
	require.NoError(t, err)
	require.True(t, complete)
	require.True(t, called)
}
