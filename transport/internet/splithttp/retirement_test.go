package splithttp

import (
	"context"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

type countedXmuxConn struct{ closes atomic.Int32 }

func (c *countedXmuxConn) IsClosed() bool { return c.closes.Load() > 0 }
func (c *countedXmuxConn) Close() error   { c.closes.Add(1); return nil }

func TestRetiredXmuxWaitsForIndependentUpload(t *testing.T) {
	pool := NewXmuxManager(XmuxConfig{HMaxRequestTimes: &RangeConfig{From: 1, To: 1}}, func() XmuxConn { return &countedXmuxConn{} })
	defer pool.Close()
	client := pool.GetXmuxClient(context.Background())
	socket := client.XmuxConn.(*countedXmuxConn)
	client.hold()
	client.AddRunning()
	client.hold()
	client.LeftRequests.Store(0)
	if pool.GetXmuxClient(context.Background()) == client {
		t.Fatal("retired client was reused")
	}
	client.DoneRunning()
	client.release()
	if socket.closes.Load() != 0 {
		t.Fatal("retired client closed while upload held it")
	}
	client.release()
	client.maybeClose()
	if socket.closes.Load() != 1 {
		t.Fatalf("close count = %d", socket.closes.Load())
	}
}

func TestRetiredHTTP1PoolClosesIdleAndLateReturns(t *testing.T) {
	c := &DefaultDialerClient{}
	assertClosed := func(peer net.Conn) {
		t.Helper()
		defer peer.Close()
		peer.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := peer.Read(make([]byte, 1)); err != io.EOF {
			t.Fatalf("expected EOF, got %v", err)
		}
	}
	left, right := net.Pipe()
	c.putUploadConn(NewH1Conn(left))
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	assertClosed(right)
	left, right = net.Pipe()
	c.putUploadConn(NewH1Conn(left))
	assertClosed(right)
	if c.takeUploadConn() != nil {
		t.Fatal("retired pool kept a socket")
	}
}
