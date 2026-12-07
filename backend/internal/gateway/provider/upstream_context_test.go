package provider

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/TokenFlux/TokenRouter/internal/gateway/requeststate"
	"github.com/TokenFlux/TokenRouter/internal/pkg/requestcontext"
	"github.com/TokenFlux/TokenRouter/internal/upstream/openai"
)

// TestDetachedUpstreamReceivesInternalAbort exercises the unconditional and
// streaming detachment entry points after client cancellation. Both contexts
// stay usable until the server abort signal is cancelled, then report
// context.Canceled.
func TestDetachedUpstreamReceivesInternalAbort(t *testing.T) {
	for _, stream := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			client, cancelClient := context.WithCancel(context.Background())
			request, abort := requestcontext.WithAbort(client)
			defer abort()
			var upstream context.Context
			var release context.CancelFunc
			if stream {
				upstream, release = DetachStreamUpstreamContext(request, true)
			} else {
				upstream, release = DetachUpstreamContext(request)
			}
			defer release()
			// Cancel the client before the separate abort signal, then let asynchronous
			// context propagation settle so each assertion observes its intended source.
			cancelClient()
			synctest.Wait()
			require.NoError(t, upstream.Err())
			abort()
			synctest.Wait()
			require.ErrorIs(t, upstream.Err(), context.Canceled)
		})
	}
}

// TestOpenAIRequestContextLifetime sends Chat and ordinary or guarded HTTP
// exchanges through the detached context adapter. The sent context remains
// alive for response-body reads and later receives server cancellation.
func TestOpenAIRequestContextLifetime(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("response"))
	}))
	defer server.Close()
	for _, kind := range []string{"chat", "exchange", "guarded_exchange"} {
		t.Run(kind, func(t *testing.T) {
			request, abort := requestcontext.WithAbort(context.Background())
			defer abort()
			var sent context.Context
			send := func(r *http.Request) (*http.Response, error) {
				sent = r.Context()
				return http.DefaultClient.Do(r)
			}
			var response *http.Response
			var err error
			if kind == "chat" {
				response, err = openai.SendChatRequest(request, []byte(`{}`), openai.CCRequestOptions{
					URL: server.URL, RequestContext: DetachUpstreamContext,
					ObserveEndpoint: func() {}, AllowHeader: func(string) bool { return false },
					PrepareTransport: func(*http.Request) {}, FinalizeHeaders: func(http.Header) {},
					Do: send, TransportError: func(err error) error { return err },
				})
			} else {
				timeout := time.Duration(0)
				if kind == "guarded_exchange" {
					timeout = time.Minute
				}
				response, err = openai.ExchangeHTTP(request, nil, openai.HTTPExchangeOptions{
					StartedAt: time.Now(), FirstOutputTimeout: timeout, RequestContext: DetachUpstreamContext,
					Build: func(ctx context.Context, _ []byte) (*http.Request, error) {
						return http.NewRequestWithContext(ctx, http.MethodPost, server.URL, nil)
					},
					ApplyHeaders: func(http.Header) {}, Do: send, Latency: func(time.Duration) {},
					HeaderTimeout: func() error { return context.DeadlineExceeded }, TransportError: func(err error) error { return err },
				})
			}
			require.NoError(t, err)
			defer func() { require.NoError(t, response.Body.Close()) }()
			require.NoError(t, sent.Err())
			body, err := io.ReadAll(response.Body)
			require.NoError(t, err)
			require.Equal(t, "response", string(body))
			abort()
			require.Eventually(t, func() bool { return sent.Err() != nil }, time.Second, time.Millisecond)
		})
	}
}

// TestNativeUpstreamRetainsAdmissionContext verifies the paid request's deadline,
// cancellation and single-dispatch fence survive both forwarding adapters.
func TestNativeUpstreamRetainsAdmissionContext(t *testing.T) {
	for _, adapter := range []struct {
		name   string
		detach func(context.Context) (context.Context, context.CancelFunc)
	}{
		{"chat", DetachUpstreamContext},
		{"stream", func(ctx context.Context) (context.Context, context.CancelFunc) {
			return DetachStreamUpstreamContext(ctx, true)
		}},
	} {
		t.Run(adapter.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, cancelClient := context.WithCancel(context.Background())
				defer cancelClient()
				request, abort := requestcontext.WithAbort(client)
				defer abort()
				bounded, cancelBound := context.WithTimeout(request, 120*time.Second)
				defer cancelBound()
				native := requeststate.WithNativeDispatch(bounded, func(*http.Request) error { return nil })
				upstream, release := adapter.detach(native)
				defer release()
				deadline, ok := upstream.Deadline()
				require.True(t, ok, "native admission deadline must reach upstream")
				expected, _ := bounded.Deadline()
				require.Equal(t, expected, deadline)
				require.Same(t, requeststate.NativeDispatchFromContext(native), requeststate.NativeDispatchFromContext(upstream))
				cancelClient()
				synctest.Wait()
				require.ErrorIs(t, upstream.Err(), context.Canceled)
			})
		})
	}
}

// TestNativeChatCancelsHeldUpstream uses the real Chat request builder and
// loopback HTTP. A client disconnect must close the exact pending upstream
// exchange before it responds, without waiting for the server abort signal.
func TestNativeChatCancelsHeldUpstream(t *testing.T) {
	started, stopped, releaseServer := make(chan struct{}), make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		select {
		case <-r.Context().Done():
			close(stopped)
		case <-releaseServer:
		}
	}))
	defer server.Close()
	defer close(releaseServer)

	client, cancelClient := context.WithCancel(context.Background())
	defer cancelClient()
	request, abort := requestcontext.WithAbort(client)
	defer abort()
	bounded, cancelBound := context.WithTimeout(request, 30*time.Second)
	defer cancelBound()
	native := requeststate.WithNativeDispatch(bounded, func(*http.Request) error { return nil })
	finished := make(chan error, 1)
	go func() {
		response, err := openai.SendChatRequest(native, []byte(`{}`), openai.CCRequestOptions{
			URL: server.URL, RequestContext: DetachUpstreamContext,
			ObserveEndpoint: func() {}, AllowHeader: func(string) bool { return false },
			PrepareTransport: func(*http.Request) {}, FinalizeHeaders: func(http.Header) {},
			Do: server.Client().Do, TransportError: func(err error) error { return err },
		})
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		finished <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("native Chat did not reach the held upstream")
	}
	cancelClient()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("held upstream did not observe client cancellation")
	}
	select {
	case err := <-finished:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(5 * time.Second):
		t.Fatal("native Chat exchange did not return after cancellation")
	}
}
