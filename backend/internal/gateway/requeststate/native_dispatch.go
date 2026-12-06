package requeststate

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
)

// native_dispatch.go carries the bounded native profile's single-dispatch fence.
// Admission retains a paid operation before routing, while the HTTP transport
// marks possible upstream work immediately before its first network exchange.
// A request that never reaches that boundary can release its unused capacity;
// an uncertain mark or exchange retains custody for settlement or reconciliation.
//
// Context propagation keeps the fence across the existing routing and forwarding
// stack without introducing a separate runtime. The callback belongs to the
// application billing owner, qualifies the final request and durably records the
// boundary. Atomic claiming prevents retries and provider fallback from multiplying
// an admitted request's exposure. Ordinary requests carry no fence and preserve their existing retry
// behavior. The fence retains no credential, payload or provider URL; the final
// request is passed directly to its callback only at the transport boundary.

// nativeDispatchKey privately identifies the request's optional native dispatch fence.
type nativeDispatchKey struct{}

// NativeDispatch retains one request's shared, conservative upstream-work observation.
type NativeDispatch struct {
	claimed atomic.Bool               // possible upstream work observed
	mark    func(*http.Request) error // final request qualifier and durable dispatch marker
}

// WithNativeDispatch installs one fence and its final request qualification callback.
// Context descendants share this request's observation across forwarding attempts.
// The callback validates the final wire request before durably marking dispatch;
// the financial owner releases capacity only through its conditional primary-store check.
func WithNativeDispatch(ctx context.Context, mark func(*http.Request) error) context.Context {
	state := &NativeDispatch{mark: mark}
	return context.WithValue(ctx, nativeDispatchKey{}, state)
}

// NativeDispatchFromContext returns this request's optional native transport fence.
// A missing fence preserves ordinary transport behavior. Context descendants share
// the same atomic observation across retries and forwarding adapter boundaries.
func NativeDispatchFromContext(ctx context.Context) *NativeDispatch {
	value, _ := ctx.Value(nativeDispatchKey{}).(*NativeDispatch)
	return value
}

// Before claims and qualifies the request's only permitted network exchange.
// A second attempt fails before network work. Marker failure also prevents the
// exchange but retains uncertainty because its database commit may have succeeded.
//
// Claiming precedes the durable callback, so concurrent forwarding paths cannot
// both reach the underlying transport. The callback receives the actual final
// request and validates its profile before marking custody. A validation or marker
// error does not reset this local claim or authorize another attempt. The billing
// owner can subsequently resolve an unused slot only through authoritative absence
// of dispatch evidence, after all request execution has joined.
func (d *NativeDispatch) Before(request *http.Request) error {
	if d == nil {
		return nil
	}
	if d.mark == nil || !d.claimed.CompareAndSwap(false, true) {
		return errors.New("native request already dispatched or missing custody")
	}
	return d.mark(request)
}
