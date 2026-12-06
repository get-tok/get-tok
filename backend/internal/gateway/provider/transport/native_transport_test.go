package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/gateway/requeststate"
)

// native_transport_test.go sends real loopback HTTP through the native wrapper.
// One durable marker precedes the only permitted exchange. Redirects and a
// second provider attempt cannot multiply paid work, while a failed marker
// prevents all network traffic and retains conservative recovery custody.

// TestNativeTransportOnePhysicalAttempt verifies real HTTP cannot replay a native request.
// The first endpoint redirects, but only that endpoint receives a call; a second
// attempted request fails before transport and the marker runs exactly once.
func TestNativeTransportOnePhysicalAttempt(t *testing.T) {
	var calls, marks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Redirect(w, r, "/other", http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	ctx := requeststate.WithNativeDispatch(context.Background(), func(*http.Request) error { marks.Add(1); return nil })
	fence := requeststate.NativeDispatchFromContext(ctx)
	client := nativeHTTPClient(server.Client(), fence)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{"text":"synthetic"}`))
	require.NoError(t, err)
	response, err := client.Do(request)
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, response.Body)
	require.NoError(t, err)
	require.NoError(t, response.Body.Close())
	require.Equal(t, http.StatusTemporaryRedirect, response.StatusCode)
	request, err = http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{}`))
	require.NoError(t, err)
	_, err = client.Do(request)
	require.Error(t, err)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, int32(1), marks.Load())
}

// TestNativeTransportFailedMarkerRetainsUncertainty verifies an unavailable custody
// write stops network dispatch. Its conservative marker prevents request cleanup
// from treating a possibly committed database write as proof of unused capacity.
func TestNativeTransportFailedMarkerRetainsUncertainty(t *testing.T) {
	var calls, marks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(200) }))
	defer server.Close()
	ctx := requeststate.WithNativeDispatch(context.Background(), func(*http.Request) error {
		marks.Add(1)
		return errors.New("synthetic unknown database commit")
	})
	fence := requeststate.NativeDispatchFromContext(ctx)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{}`))
	require.NoError(t, err)
	_, err = nativeHTTPClient(server.Client(), fence).Do(request)
	require.Error(t, err)
	request, err = http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(`{}`))
	require.NoError(t, err)
	_, err = nativeHTTPClient(server.Client(), fence).Do(request)
	require.Error(t, err)
	require.Zero(t, calls.Load())
	require.Equal(t, int32(1), marks.Load())
}

// TestNativeTransportRejectsFinalRequest passes the actual rewritten body to qualification.
// A local profile refusal reaches neither the durable marker nor the upstream
// transport, and the claimed fence also prevents a later corrected retry.
func TestNativeTransportRejectsFinalRequest(t *testing.T) {
	var calls, checks, marks atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	rewritten := `{"model":"gpt-5.1","max_tokens":7}`
	ctx := requeststate.WithNativeDispatch(t.Context(), func(request *http.Request) error {
		checks.Add(1)
		raw, err := io.ReadAll(request.Body)
		if err != nil {
			return err
		}
		require.Equal(t, rewritten, string(raw))
		if string(raw) == rewritten {
			return errors.New("synthetic final profile refusal")
		}
		marks.Add(1)
		return nil
	})
	client := nativeHTTPClient(server.Client(), requeststate.NativeDispatchFromContext(ctx))
	for _, raw := range []string{rewritten, `{"model":"gpt-5.1","max_completion_tokens":7}`} {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL+"/v1/chat/completions", strings.NewReader(raw))
		require.NoError(t, err)
		_, err = client.Do(request)
		require.Error(t, err)
	}
	require.Zero(t, calls.Load())
	require.Zero(t, marks.Load())
	require.Equal(t, int32(1), checks.Load())
}
