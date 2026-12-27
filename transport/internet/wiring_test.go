package internet

import (
	"context"
	"sync"
	"testing"

	"github.com/xtls/xray-core/common/net"
)

func TestEgressChangeDoesNotMutateStreamSettings(t *testing.T) {
	var wiring CoreWiring
	configured := &SocketConfig{Mark: 7}
	stream := &MemoryStreamConfig{SocketSettings: configured}
	wiring.RegisterOutbound(stream)
	var tasks sync.WaitGroup
	tasks.Go(func() {
		for range 1024 {
			wiring.SetEgress("wifi", 11)
			wiring.SetEgress("mobile", 12)
		}
	})
	for range 1024 {
		if actual := stream.SocketSettings; actual != configured {
			t.Error("network changes replaced the original stream socket settings")
			break
		}
	}
	tasks.Wait()
}

type captureEgressDialer struct {
	settings *SocketConfig
}

func (d *captureEgressDialer) Dial(_ context.Context, _ net.Address, _ net.Destination, settings *SocketConfig) (net.Conn, error) {
	d.settings = settings
	return nil, nil
}

func (*captureEgressDialer) DestIpAddress() net.IP { return nil }

func TestDialSystemAppliesCurrentEgress(t *testing.T) {
	old := effectiveSystemDialer
	dialer := new(captureEgressDialer)
	effectiveSystemDialer = dialer
	t.Cleanup(func() { effectiveSystemDialer = old })
	var wiring CoreWiring
	ctx := ContextWithCoreWiring(t.Context(), &wiring)
	configured := &MemoryStreamConfig{SocketSettings: &SocketConfig{Mark: 7}}
	pinned := &MemoryStreamConfig{SocketSettings: &SocketConfig{Interface: "pinned"}}
	wiring.RegisterOutbound(configured)
	wiring.RegisterOutbound(pinned)
	remote := net.TCPDestination(net.ParseAddress("192.0.2.1"), 443)
	check := func(dest net.Destination, base *SocketConfig, iface string, mark int32) {
		t.Helper()
		if _, err := DialSystem(ctx, dest, base); err != nil {
			t.Fatal(err)
		}
		if dialer.settings.GetInterface() != iface || dialer.settings.GetMark() != mark {
			t.Errorf("dial egress = %q/%d, want %q/%d", dialer.settings.GetInterface(), dialer.settings.GetMark(), iface, mark)
		}
	}
	wiring.SetEgress("wifi", 11)
	check(remote, configured.SocketSettings, "wifi", 11)
	check(remote, pinned.SocketSettings, "pinned", 11)
	wiring.SetEgress("mobile", 0)
	check(remote, configured.SocketSettings, "mobile", 7)
	check(net.TCPDestination(net.LocalHostIP, 443), configured.SocketSettings, "", 7)
	wiring.SetEgress("", 0)
	if _, err := DialSystem(ctx, remote, configured.SocketSettings); err == nil {
		t.Error("external dial succeeded without a default interface")
	}
	check(remote, pinned.SocketSettings, "pinned", 0)
}
