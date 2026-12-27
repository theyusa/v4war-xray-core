package internet

import (
	"context"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/net/cnc"
)

func bindDialLifetime(owner context.Context, conn net.Conn) net.Conn {
	switch conn := conn.(type) {
	case *net.PacketConnWrapper:
		// QUIC and UDP transports extract the inner packet connection. Attach
		// the lifetime there so either close path detaches the callback.
		packet := conn.PacketConn
		closePacket := net.CloseWithLifetime(owner, packet.Close)
		if udp, ok := packet.(*net.UDPConn); ok {
			packet = &lifetimeUDPConn{UDPConn: udp, close: closePacket}
		} else {
			packet = &lifetimePacketConn{PacketConn: packet, close: closePacket}
		}
		return &net.PacketConnWrapper{PacketConn: packet, Dest: conn.Dest}
	case *cnc.Connection:
		conn.BindLifetime(owner)
		return conn
	case *net.TCPConn:
		return &lifetimeTCPConn{TCPConn: conn, close: net.CloseWithLifetime(owner, conn.Close)}
	case *net.UDPConn:
		return &lifetimeUDPConn{UDPConn: conn, close: net.CloseWithLifetime(owner, conn.Close)}
	default:
		return &lifetimeConn{Conn: conn, close: net.CloseWithLifetime(owner, conn.Close)}
	}
}

type lifetimeUDPConn struct {
	*net.UDPConn
	close func() error
}

func (c *lifetimeUDPConn) Close() error { return c.close() }

type lifetimePacketConn struct {
	net.PacketConn
	close func() error
}

func (c *lifetimePacketConn) Close() error { return c.close() }

type lifetimeTCPConn struct {
	*net.TCPConn
	close func() error
}

func (c *lifetimeTCPConn) Close() error { return c.close() }

type lifetimeConn struct {
	net.Conn
	close func() error
}

func (c *lifetimeConn) Close() error { return c.close() }
