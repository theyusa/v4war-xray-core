package outbound

import (
	"context"
	"fmt"
	"io"
	stdnet "net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/transport/internet/stat"
)

type testDialer struct {
	calls atomic.Int32
	dial  func(context.Context) (stat.Connection, error)
}

func (d *testDialer) Dial(ctx context.Context, _ net.Destination) (stat.Connection, error) {
	d.calls.Add(1)
	return d.dial(ctx)
}
func (d *testDialer) SetOutboundGateway(context.Context, *session.Outbound) {}
func (d *testDialer) DestIpAddress() net.IP                                 { return nil }

func TestPreconnectBackoffAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{}, 1)
	d := &testDialer{dial: func(context.Context) (stat.Connection, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		return nil, fmt.Errorf("test failure")
	}}
	h := &Handler{preConns: make(chan *ConnExpire), preCtx: ctx, preCancel: cancel}
	done := make(chan struct{})
	go func() { defer close(done); h.preConnect(ctx, d, net.Destination{}) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker didn't start")
	}
	time.Sleep(30 * time.Millisecond)
	if calls := d.calls.Load(); calls != 1 {
		t.Fatalf("dial retried without backoff: %d", calls)
	}
	h.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not terminate")
	}
}

func TestPreconnectCancellationClosesPendingSocket(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	left, right := stdnet.Pipe()
	defer right.Close()
	started := make(chan struct{})
	d := &testDialer{dial: func(context.Context) (stat.Connection, error) {
		close(started)
		return left, nil
	}}
	h := &Handler{preConns: make(chan *ConnExpire), preCtx: ctx, preCancel: cancel}
	done := make(chan struct{})
	go func() { defer close(done); h.preConnect(ctx, d, net.Destination{}) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker didn't start")
	}
	h.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker did not terminate")
	}
	right.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := right.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("pending socket still open: %v", err)
	}
}
