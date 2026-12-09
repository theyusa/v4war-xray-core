package internet

import (
	"context"
	"strings"
	"sync"

	"github.com/xtls/xray-core/common/errors"
	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/features/dns"
	"github.com/xtls/xray-core/features/outbound"
	"google.golang.org/protobuf/proto"
)

// CoreWiring carries per-instance egress wiring injected onto an Xray instance
// after core.New (before Start): physical egress interface + fwmark, optional
// lifetime cancellation for short-lived probe instances, and a dedicated outbound
// DNS resolver + strategy.
type CoreWiring struct {
	Lifetime     context.Context
	mu           sync.RWMutex
	iface        string
	mark         uint32
	bindActive   bool
	boundStreams []boundStream
	ifacePinned  map[string]bool
	dnsResolver  dns.Client
	dnsStrategy  DomainStrategy
}

type boundStream struct {
	mss *MemoryStreamConfig
	pin string
}

func (b boundStream) bind(iface string, mark uint32) {
	if b.pin != "" {
		iface = b.pin
	}
	bindStreamEgress(b.mss, iface, mark)
}

func (w *CoreWiring) RegisterOutbound(mss *MemoryStreamConfig) {
	if mss == nil {
		return
	}
	w.mu.Lock()
	b := boundStream{mss: mss}
	if sc := mss.SocketSettings; sc != nil && w.isPin(sc.Interface) {
		b.pin = sc.Interface
		w.noteIface(b.pin, true)
	}
	w.boundStreams = append(w.boundStreams, b)
	if w.bindActive {
		b.bind(w.iface, w.mark)
	}
	w.mu.Unlock()
}

func (w *CoreWiring) SetEgress(name string, mark uint32) {
	w.mu.Lock()
	w.iface = name
	w.mark = mark
	w.bindActive = true
	if name != "" {
		w.noteIface(name, false)
	}
	for _, b := range w.boundStreams {
		b.bind(name, mark)
	}
	w.mu.Unlock()
}

func (w *CoreWiring) isPin(name string) bool {
	pinned, seen := w.ifacePinned[name]
	return name != "" && (pinned || !seen)
}

func (w *CoreWiring) noteIface(name string, pinned bool) {
	if w.ifacePinned == nil {
		w.ifacePinned = make(map[string]bool)
	}
	w.ifacePinned[name] = w.ifacePinned[name] || pinned
}

func bindStreamEgress(mss *MemoryStreamConfig, iface string, mark uint32) {
	mss.SocketSettings = withEgressBind(mss.SocketSettings, iface, mark)
}

func withEgressBind(sc *SocketConfig, iface string, mark uint32) *SocketConfig {
	if sc != nil && sc.Interface == iface && (mark == 0 || sc.Mark == int32(mark)) {
		return sc
	}
	var out *SocketConfig
	if sc != nil {
		out = proto.Clone(sc).(*SocketConfig)
	} else {
		out = &SocketConfig{}
	}
	out.Interface = iface
	if mark != 0 {
		out.Mark = int32(mark)
	}
	return out
}

func (w *CoreWiring) SetDNS(resolver dns.Client, strategy DomainStrategy) {
	w.mu.Lock()
	w.dnsResolver = resolver
	w.dnsStrategy = strategy
	w.mu.Unlock()
}

func (w *CoreWiring) Clear() {
	w.mu.Lock()
	w.iface = ""
	w.mark = 0
	w.bindActive = false
	w.dnsResolver = nil
	w.dnsStrategy = DomainStrategy_AS_IS
	w.mu.Unlock()
}

func (w *CoreWiring) bindState(sc *SocketConfig) (iface string, mark uint32, active bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	iface = w.iface
	if sc != nil && w.isPin(sc.Interface) {
		iface = sc.Interface
	}
	return iface, w.mark, w.bindActive
}

func (w *CoreWiring) dnsResolution() (dns.Client, DomainStrategy) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.dnsResolver, w.dnsStrategy
}

type coreWiringKey struct{}

func ContextWithCoreWiring(ctx context.Context, w *CoreWiring) context.Context {
	return context.WithValue(ctx, coreWiringKey{}, w)
}

var instanceWiringResolver func(context.Context) *CoreWiring

func SetInstanceWiringResolver(f func(context.Context) *CoreWiring) {
	instanceWiringResolver = f
}

func CoreWiringFromContext(ctx context.Context) *CoreWiring {
	if w, ok := ctx.Value(coreWiringKey{}).(*CoreWiring); ok {
		return w
	}
	if resolve := instanceWiringResolver; resolve != nil {
		return resolve(ctx)
	}
	return nil
}

var instanceFeatureResolver func(context.Context) (dns.Client, outbound.Manager)

func SetInstanceFeatureResolver(f func(context.Context) (dns.Client, outbound.Manager)) {
	instanceFeatureResolver = f
}

func instanceFeatures(ctx context.Context) (dns.Client, outbound.Manager) {
	var (
		client  dns.Client
		manager outbound.Manager
	)
	if resolve := instanceFeatureResolver; resolve != nil {
		client, manager = resolve(ctx)
	}
	if client != nil && manager != nil {
		return client, manager
	}
	fallbackClient, fallbackManager := systemDialerFeatures()
	if client == nil {
		client = fallbackClient
	}
	if manager == nil {
		manager = fallbackManager
	}
	return client, manager
}

func isLoopbackDestination(dest net.Destination) bool {
	addr := dest.Address
	if addr == nil || addr.Family().IsDomain() {
		return false
	}
	return addr.IP().IsLoopback()
}

func IsLoopbackAddrPort(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		host = address
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func ParseDomainStrategy(s string) DomainStrategy {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "asis":
		return DomainStrategy_AS_IS
	case "useip":
		return DomainStrategy_USE_IP
	case "useipv4", "useip4":
		return DomainStrategy_USE_IP4
	case "useipv6", "useip6":
		return DomainStrategy_USE_IP6
	case "useipv4v6", "useip46":
		return DomainStrategy_USE_IP46
	case "useipv6v4", "useip64":
		return DomainStrategy_USE_IP64
	case "forceip":
		return DomainStrategy_FORCE_IP
	case "forceipv4", "forceip4":
		return DomainStrategy_FORCE_IP4
	case "forceipv6", "forceip6":
		return DomainStrategy_FORCE_IP6
	case "forceipv4v6", "forceip46":
		return DomainStrategy_FORCE_IP46
	case "forceipv6v4", "forceip64":
		return DomainStrategy_FORCE_IP64
	default:
		return DomainStrategy_USE_IP
	}
}

func dialSerial(ctx context.Context, src net.Address, ips []net.IP, dest net.Destination, sockopt *SocketConfig) (net.Conn, error) {
	var firstErr error
	for _, ip := range ips {
		dest.Address = net.IPAddress(ip)
		errors.LogInfo(ctx, "replace destination with "+dest.String())
		conn, err := effectiveSystemDialer.Dial(ctx, src, dest, sockopt)
		if err == nil {
			return conn, nil
		}
		errors.LogInfoInner(ctx, err, "failed to dial "+dest.String())
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return nil, firstErr
}
