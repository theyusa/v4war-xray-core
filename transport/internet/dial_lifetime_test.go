package internet

import (
	"context"
	"errors"
	"io"
	stdnet "net"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/net/cnc"
)

// Keep the underlying cancel context opaque so context.AfterFunc uses this
// implementation and the test can count callbacks registered with the owner.
type trackedDialLifetime struct {
	context.Context
	callbacks atomic.Int32
}

func (*trackedDialLifetime) Value(any) any { return nil }

func (l *trackedDialLifetime) AfterFunc(f func()) func() bool {
	l.callbacks.Add(1)
	stop := context.AfterFunc(l.Context, func() {
		l.callbacks.Add(-1)
		f()
	})
	return func() bool {
		if !stop() {
			return false
		}
		l.callbacks.Add(-1)
		return true
	}
}

func TestProbeUDPCloseUnregistersLifetimeCallback(t *testing.T) {
	owner, cancel := context.WithCancel(t.Context())
	defer cancel()
	lifetime := &trackedDialLifetime{Context: owner}
	ctx := ContextWithCoreWiring(t.Context(), &CoreWiring{Lifetime: lifetime})
	conn, err := DialSystem(ctx, net.UDPDestination(net.LocalHostIP, 12345), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	socket, ok := conn.(*net.PacketConnWrapper)
	if !ok {
		t.Fatalf("UDP dial returned %T, want *net.PacketConnWrapper", conn)
	}
	if _, ok := socket.PacketConn.(syscall.Conn); !ok {
		t.Fatal("the packet connection lost its socket control interface")
	}
	if count := lifetime.callbacks.Load(); count != 1 {
		t.Fatalf("%d owner callbacks after dialing, want 1", count)
	}
	// QUIC callers use the inner PacketConn and close it directly.
	if err := socket.PacketConn.Close(); err != nil {
		t.Fatal(err)
	}
	if count := lifetime.callbacks.Load(); count != 0 {
		t.Fatalf("%d owner callbacks retained after closing the socket", count)
	}
}

func TestProbeLifetimeClosesAnOpenConnection(t *testing.T) {
	owner, cancel := context.WithCancel(t.Context())
	defer cancel()
	localConn, remoteConn := stdnet.Pipe()
	defer remoteConn.Close()
	conn := bindDialLifetime(owner, localConn)
	defer conn.Close()
	if err := remoteConn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	cancel()
	if _, err := remoteConn.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("peer read error = %v, want EOF after owner cancellation", err)
	}
}

func TestProbeLifetimeKeepsRedirectConnectionType(t *testing.T) {
	owner, cancel := context.WithCancel(t.Context())
	defer cancel()
	lifetime := &trackedDialLifetime{Context: owner}
	conn := cnc.NewConnection(cnc.ConnectionInput(io.Discard), cnc.ConnectionOutput(strings.NewReader("")))
	if bound := bindDialLifetime(lifetime, conn); bound != conn {
		t.Fatalf("redirect connection changed from %T to %T", conn, bound)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if count := lifetime.callbacks.Load(); count != 0 {
		t.Fatalf("%d owner callbacks retained after closing the redirect", count)
	}
}
