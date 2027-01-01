package splithttp

import (
	"context"
	gotls "crypto/tls"
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"time"

	"github.com/apernet/quic-go"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/transport/internet"
	"github.com/xtls/xray-core/transport/internet/tls"
)

func TestHTTP3FailedDialClosesSocket(t *testing.T) {
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	tr := &quic.Transport{Conn: pc}
	_, err = dialHTTP3(t.Context(), tr, pc.LocalAddr(), &gotls.Config{}, &quic.Config{Versions: []quic.Version{0}})
	if err == nil {
		t.Fatal("expected unsupported QUIC version")
	}
	if err := pc.SetReadDeadline(time.Now()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("packet socket still open: %v", err)
	}
}

func TestFailedTLSHandshakeClosesSocket(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	result := make(chan error, 1)
	go func() {
		c, err := listener.Accept()
		if err != nil {
			result <- err
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		if _, err := c.Write([]byte("invalid TLS")); err != nil {
			result <- err
			return
		}
		_, err = io.Copy(io.Discard, c)
		result <- err
	}()
	dest := xnet.TCPDestination(xnet.LocalHostIP, xnet.Port(listener.Addr().(*net.TCPAddr).Port))
	client := createHTTPClient(dest, &internet.MemoryStreamConfig{
		ProtocolSettings: &Config{},
		SecuritySettings: &tls.Config{Fingerprint: "chrome", ServerName: "example.org"},
	}).(*DefaultDialerClient)
	defer client.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if c, err := client.dialUploadConn(ctx); err == nil {
		c.Close()
		t.Fatal("expected handshake failure")
	}
	select {
	case err := <-result:
		if err != nil && !errors.Is(err, syscall.ECONNRESET) {
			t.Fatalf("waiting for client close: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("listener did not receive a connection")
	}
}
