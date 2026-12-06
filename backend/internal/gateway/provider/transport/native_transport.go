package transport

import (
	"net/http"

	"github.com/TokenFlux/TokenRouter/internal/gateway/requeststate"
)

// native_transport.go binds the optional native admission fence at HTTP exchange.
// The native first-launch profile permits one paid request attempt. Its wrapper
// qualifies the final request and marks durable custody immediately before the
// ordinary transport is invoked. It stops redirects and application fallback
// from creating another chargeable call.
// Ordinary requests retain their existing client and platform compatibility policy.
//
// The normal destination and pooled-transport checks still run before exchange.
// Only the native request's shallow client copy gains this fence and redirect
// rule, so unrelated callers cannot inherit its mutable state. The underlying
// transport receives no replayable request body. A failed marker leaves the
// financial owner to resolve retained custody and never becomes permission to
// send first or retry against a different paid provider.

// nativeTransport marks the bounded profile before its one underlying exchange.
type nativeTransport struct {
	base  http.RoundTripper            // existing pooled connection transport
	fence *requeststate.NativeDispatch // original paid admission fence
}

// nativeHTTPClient wraps the existing transport without platform replay behavior.
// The shallow client copy owns redirect policy while its pooled transport stays
// shared. A missing base transport retains the standard HTTP transport explicitly.
func nativeHTTPClient(client *http.Client, fence *requeststate.NativeDispatch) *http.Client {
	copy := *client
	base := copy.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	copy.Transport = &nativeTransport{base: base, fence: fence}
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &copy
}

// RoundTrip durably claims one upstream exchange before sending request bytes.
// Disabling body replay prevents transport retries from replaying a paid POST.
// The caller owns response closure and retains uncertain outcomes for recovery.
//
// Final request qualification and its marker complete before the underlying
// transport can send request bytes.
// A concurrent or subsequent forwarding attempt encounters the already claimed
// request fence and fails locally. The cloned request retains its original
// cancellation context while removing replay construction, keeping a connection
// recovery mechanism from multiplying this profile's admitted upstream work.
func (t *nativeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	if err := t.fence.Before(copy); err != nil {
		if copy.Body != nil {
			_ = copy.Body.Close()
		}
		return nil, err
	}
	copy.GetBody = nil
	return t.base.RoundTrip(copy)
}
