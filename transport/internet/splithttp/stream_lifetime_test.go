package splithttp

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"testing"
	"time"
)

type streamTransport func(*http.Request) (*http.Response, error)

func (f streamTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
func streamClient(f streamTransport) *DefaultDialerClient {
	return &DefaultDialerClient{transportConfig: &Config{}, client: &http.Client{Transport: f}}
}

func TestStreamDialFailurePropagates(t *testing.T) {
	failure := errors.New("test dial refused")
	c := streamClient(func(*http.Request) (*http.Response, error) { return nil, failure })
	reader, _, _, err := c.OpenStream(t.Context(), "https://localhost/", "id", nil, false)
	if reader != nil || !errors.Is(err, failure) {
		t.Fatalf("reader=%v err=%v", reader, err)
	}
}

func TestStreamDialCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan struct{})
	c := streamClient(func(r *http.Request) (*http.Response, error) {
		defer close(stopped)
		cancel()
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(time.Second):
			return nil, io.ErrUnexpectedEOF
		}
	})
	_, _, _, err := c.OpenStream(ctx, "https://localhost/", "id", nil, false)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("dial cancellation: %v", err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("transport remained blocked")
	}
}

func TestConnectedStreamLivesUntilClose(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	started := make(chan context.Context, 1)
	stopped := make(chan struct{})
	c := streamClient(func(r *http.Request) (*http.Response, error) {
		defer close(stopped)
		trace := httptrace.ContextClientTrace(r.Context())
		trace.GotConn(httptrace.GotConnInfo{Conn: a})
		trace.GotConn(httptrace.GotConnInfo{Conn: b})
		started <- r.Context()
		select {
		case <-r.Context().Done():
			return nil, r.Context().Err()
		case <-time.After(2 * time.Second):
			return nil, io.ErrUnexpectedEOF
		}
	})
	reader, _, _, err := c.OpenStream(ctx, "https://localhost/", "id", nil, false)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := (<-started).Err(); err != nil {
		t.Fatalf("stream inherited dial cancellation: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("closing stream did not stop transport")
	}
}
