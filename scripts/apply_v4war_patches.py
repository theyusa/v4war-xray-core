#!/usr/bin/env python3
"""Idempotent v4war patcher for upstream XTLS/Xray-core."""

from __future__ import annotations

import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent


def read_text(rel: str) -> str:
    return (ROOT / rel).read_text(encoding="utf-8")


def write_text(rel: str, content: str) -> None:
    path = ROOT / rel
    with path.open("w", encoding="utf-8", newline="\n") as f:
        f.write(content)


def replace_once(content: str, old: str, new: str, label: str) -> str:
    if new in content:
        return content
    count = content.count(old)
    if count != 1:
        raise RuntimeError(f"{label}: expected 1 match for anchor, found {count}")
    return content.replace(old, new, 1)


def patch_regex_once(content: str, pattern: str, repl: str, already_marker: str, label: str) -> str:
    if already_marker in content:
        return content
    new_content, n = re.subn(pattern, repl, content, count=1, flags=re.MULTILINE)
    if n != 1:
        raise RuntimeError(f"{label}: regex matched {n} times (expected 1)")
    return new_content


def patch_outbound_handler() -> None:
    rel = "app/proxyman/outbound/handler.go"
    s = read_text(rel)
    s = replace_once(
        s,
        '\t"github.com/xtls/xray-core/core"\n\t"github.com/xtls/xray-core/features/outbound"\n',
        '\t"github.com/xtls/xray-core/core"\n\t"github.com/xtls/xray-core/features/dns"\n\t"github.com/xtls/xray-core/features/outbound"\n',
        f"{rel}:import-dns",
    )
    s = replace_once(
        s,
        "\tproxy           proxy.Outbound\n\tmux             *mux.ClientManager\n",
        "\tproxy           proxy.Outbound\n\tdnsClient       dns.Client\n\tmux             *mux.ClientManager\n",
        f"{rel}:struct-dnsClient",
    )
    s = replace_once(
        s,
        "\tuplinkCounter, downlinkCounter := getStatCounter(v, config.Tag)\n\th := &Handler{\n\t\ttag:             config.Tag,\n\t\tuplinkCounter:   uplinkCounter,\n",
        "\tuplinkCounter, downlinkCounter := getStatCounter(v, config.Tag)\n\tdnsClient, _ := v.GetFeature(dns.ClientType()).(dns.Client)\n\th := &Handler{\n\t\ttag:             config.Tag,\n\t\tdnsClient:       dnsClient,\n\t\tuplinkCounter:   uplinkCounter,\n",
        f"{rel}:newhandler-dnsClient",
    )
    s = replace_once(
        s,
        "\t\t\th.streamSettings = mss\n\t\tdefault:\n",
        "\t\t\th.streamSettings = mss\n\t\t\tif w := internet.CoreWiringFromContext(ctx); w != nil {\n\t\t\t\tw.RegisterOutbound(mss)\n\t\t\t}\n\t\tdefault:\n",
        f"{rel}:register-outbound",
    )
    # Two DialingWorkerFactory blocks (mux and xudp)
    old_factory = "\t\t\t\t\t\tFactory: &mux.DialingWorkerFactory{\n\t\t\t\t\t\t\tProxy:  proxyHandler,\n\t\t\t\t\t\t\tDialer: h,\n"
    new_factory = "\t\t\t\t\t\tFactory: &mux.DialingWorkerFactory{\n\t\t\t\t\t\t\tContext: core.ToBackgroundDetachedContext(ctx),\n\t\t\t\t\t\t\tProxy:   proxyHandler,\n\t\t\t\t\t\t\tDialer:  h,\n"
    if old_factory in s:
        s = s.replace(old_factory, new_factory)
    elif new_factory not in s:
        raise RuntimeError(f"{rel}:DialingWorkerFactory anchor missing")

    s = replace_once(
        s,
        "ips, err := internet.LookupForIP(ob.Target.Address.Domain(), strategy, nil)",
        "ips, err := internet.LookupForIPWithClient(h.dnsClient, ob.Target.Address.Domain(), strategy, nil)",
        f"{rel}:lookup-with-client",
    )
    write_text(rel, s)


def patch_mux_client() -> None:
    rel = "common/mux/client.go"
    s = read_text(rel)
    s = replace_once(
        s,
        'import (\n\t"context"\n',
        'import (\n\t"cmp"\n\t"context"\n',
        f"{rel}:import-cmp",
    )
    s = replace_once(
        s,
        "type DialingWorkerFactory struct {\n\tProxy    proxy.Outbound\n",
        "type DialingWorkerFactory struct {\n\tContext  context.Context\n\tProxy    proxy.Outbound\n",
        f"{rel}:factory-context",
    )
    s = replace_once(
        s,
        "\t\tctx := session.ContextWithOutbounds(context.Background(), outbounds)\n",
        "\t\tbaseCtx := cmp.Or(f.Context, context.Background())\n\t\tctx := session.ContextWithOutbounds(baseCtx, outbounds)\n",
        f"{rel}:baseCtx",
    )
    write_text(rel, s)


def patch_core_xray() -> None:
    rel = "core/xray.go"
    s = read_text(rel)
    s = replace_once(
        s,
        "\tctx context.Context\n}\n",
        "\tctx context.Context\n\n\tcoreWiring *internet.CoreWiring\n}\n",
        f"{rel}:struct-coreWiring",
    )
    s = replace_once(
        s,
        """func New(config *Config) (*Instance, error) {
	server := &Instance{ctx: context.Background()}

	done, err := initInstanceWithConfig(config, server)
	if done {
		return nil, err
	}

	return server, nil
}

func NewWithContext(ctx context.Context, config *Config) (*Instance, error) {
	server := &Instance{ctx: ctx}""",
        """func New(config *Config) (*Instance, error) {
	return NewWithContext(context.Background(), config)
}

func NewWithContext(ctx context.Context, config *Config) (*Instance, error) {
	return newWithWiring(ctx, config, &internet.CoreWiring{})
}

// NewProbe creates a short-lived instance whose pending dials and sockets are retired when ctx is canceled.
func NewProbe(ctx context.Context, config *Config) (*Instance, error) {
	if ctx.Done() == nil {
		return nil, errors.New("a probe needs a cancellable context")
	}
	return newWithWiring(ctx, config, &internet.CoreWiring{Lifetime: ctx})
}

func newWithWiring(ctx context.Context, config *Config, wiring *internet.CoreWiring) (*Instance, error) {
	server := &Instance{ctx: ctx, coreWiring: wiring}""",
        f"{rel}:new-with-wiring",
    )
    s = replace_once(
        s,
        '\tserver.ctx = context.WithValue(server.ctx, "cone",\n\t\tplatform.NewEnvFlag(platform.UseCone).GetValue(func() string { return "" }) != "true")\n',
        '\tserver.ctx = context.WithValue(server.ctx, "cone",\n\t\tplatform.NewEnvFlag(platform.UseCone).GetValue(func() string { return "" }) != "true")\n\tserver.ctx = internet.ContextWithCoreWiring(server.ctx, server.coreWiring)\n',
        f"{rel}:context-wiring",
    )
    write_text(rel, s)


def patch_conf_transport_security() -> None:
    rel = "infra/conf/transport_security.go"
    s = read_text(rel)
    s = replace_once(
        s,
        '\tif c.AllowInsecure {\n\t\treturn nil, errors.PrintRemovedFeatureError(`"allowInsecure"`, `"pinnedPeerCertSha256"(pcs) and "verifyPeerCertByName"(vcn)`)\n\t}',
        "\tconfig.AllowInsecure = c.AllowInsecure",
        f"{rel}:allow-insecure",
    )
    write_text(rel, s)


def patch_distro_all() -> None:
    rel = "main/distro/all/all.go"
    s = read_text(rel)
    if "//go:build !with_lite_protocols" not in s:
        s = "//go:build !with_lite_protocols\n\n" + s
    write_text(rel, s)


def patch_internet_dialer() -> None:
    rel = "transport/internet/dialer.go"
    s = read_text(rel)
    s = replace_once(
        s,
        '\t"fmt"\n\t"strings"\n',
        '\t"fmt"\n\t"strings"\n\t"sync"\n',
        f"{rel}:import-sync",
    )
    s = replace_once(
        s,
        "func Dial(ctx context.Context, dest net.Destination, streamSettings *MemoryStreamConfig) (stat.Connection, error) {\n",
        "func Dial(ctx context.Context, dest net.Destination, streamSettings *MemoryStreamConfig) (stat.Connection, error) {\n\tif w := CoreWiringFromContext(ctx); w != nil && w.Lifetime != nil && w.Lifetime.Err() != nil {\n\t\treturn nil, w.Lifetime.Err()\n\t}\n",
        f"{rel}:dial-lifetime",
    )
    s = replace_once(
        s,
        """var (
\tdnsClient dns.Client
\tobm       outbound.Manager
)

func LookupForIP(domain string, strategy DomainStrategy, localAddr net.Address) ([]net.IP, error) {
\tif dnsClient == nil {
\t\treturn nil, errors.New("DNS client not initialized")
\t}

\tips, _, err := dnsClient.LookupIP(domain, dns.IPOption{""",
        """var (
\tsystemDialerAccess sync.RWMutex
\tdnsClient          dns.Client
\tobm                outbound.Manager
)

func systemDialerFeatures() (dns.Client, outbound.Manager) {
\tsystemDialerAccess.RLock()
\tdefer systemDialerAccess.RUnlock()
\treturn dnsClient, obm
}

func LookupForIP(domain string, strategy DomainStrategy, localAddr net.Address) ([]net.IP, error) {
\tclient, _ := systemDialerFeatures()
\treturn LookupForIPWithClient(client, domain, strategy, localAddr)
}

func LookupForIPWithClient(client dns.Client, domain string, strategy DomainStrategy, localAddr net.Address) ([]net.IP, error) {
\tif client == nil {
\t\treturn nil, errors.New("DNS client not initialized")
\t}

\tips, _, err := client.LookupIP(domain, dns.IPOption{""",
        f"{rel}:lookup-for-ip",
    )
    s = replace_once(
        s,
        """// DialSystem calls system dialer to create a network connection.
func DialSystem(ctx context.Context, dest net.Destination, sockopt *SocketConfig) (net.Conn, error) {
\tvar src net.Address
\toutbounds := session.OutboundsFromContext(ctx)
\tvar outboundName string
\tvar origTargetAddr net.Address
\tif len(outbounds) > 0 {
\t\tob := outbounds[len(outbounds)-1]
\t\tif sockopt == nil || len(sockopt.DialerProxy) == 0 {
\t\t\tsrc = ob.Gateway
\t\t}
\t\toutboundName = ob.Name
\t\torigTargetAddr = ob.OriginalTarget.Address
\t\tif origTargetAddr == nil {
\t\t\torigTargetAddr = ob.Target.Address
\t\t}
\t}
\tif sockopt == nil {
\t\treturn effectiveSystemDialer.Dial(ctx, src, dest, sockopt)
\t}

\tif newDest, err := checkAddressPortStrategy(ctx, dest, sockopt); err == nil && newDest != nil {
\t\terrors.LogInfo(ctx, "replace destination with "+newDest.String())
\t\tdest = *newDest
\t}

\tif sockopt.DomainStrategy.HasStrategy() && dest.Address.Family().IsDomain() {
\t\tfinalStrategy := sockopt.DomainStrategy
\t\tif outboundName == "freedom" && dest.Network == net.Network_UDP && origTargetAddr != nil && src == nil {
\t\t\tfinalStrategy = finalStrategy.GetDynamicStrategy(origTargetAddr.Family())
\t\t}
\t\tips, err := LookupForIP(dest.Address.Domain(), finalStrategy, src)
\t\tif err != nil {
\t\t\terrors.LogErrorInner(ctx, err, "failed to resolve ip")
\t\t\tif sockopt.DomainStrategy.ForceIP() {
\t\t\t\treturn nil, err
\t\t\t}
\t\t} else if sockopt.HappyEyeballs == nil || sockopt.HappyEyeballs.TryDelayMs == 0 || sockopt.HappyEyeballs.MaxConcurrentTry == 0 || len(ips) < 2 || len(sockopt.DialerProxy) > 0 || dest.Network != net.Network_TCP {
\t\t\tdest.Address = net.IPAddress(ips[dice.Roll(len(ips))])
\t\t\terrors.LogInfo(ctx, "replace destination with "+dest.String())
\t\t} else {
\t\t\treturn TcpRaceDial(ctx, src, ips, dest.Port, sockopt, dest.Address.String())
\t\t}
\t}

\tif len(sockopt.DialerProxy) > 0 {
\t\tif obm == nil {
\t\t\treturn nil, errors.New("there is no outbound manager for dialerProxy")
\t\t}
\t\th := obm.GetHandler(sockopt.DialerProxy)
\t\tif h == nil {
\t\t\treturn nil, errors.New("there is no outbound handler for dialerProxy")
\t\t}
\t\treturn redirect(ctx, dest, sockopt.DialerProxy, h), nil
\t}

\treturn effectiveSystemDialer.Dial(ctx, src, dest, sockopt)
}

func InitSystemDialer(dc dns.Client, om outbound.Manager) {
\tdnsClient = dc
\tobm = om
}""",
        """// DialSystem calls system dialer to create a network connection.
func DialSystem(ctx context.Context, dest net.Destination, sockopt *SocketConfig) (net.Conn, error) {
\twiring := CoreWiringFromContext(ctx)
\tif wiring == nil || wiring.Lifetime == nil {
\t\treturn dialSystem(ctx, dest, sockopt, wiring)
\t}
\towner := wiring.Lifetime
\tif err := owner.Err(); err != nil {
\t\treturn nil, err
\t}
\tdialCtx, cancel := context.WithCancel(ctx)
\tstop := context.AfterFunc(owner, cancel)
\tdefer stop()
\tdefer cancel()
\tconn, err := dialSystem(dialCtx, dest, sockopt, wiring)
\tif conn != nil {
\t\tcontext.AfterFunc(owner, func() { conn.Close() })
\t}
\treturn conn, err
}

func dialSystem(ctx context.Context, dest net.Destination, sockopt *SocketConfig, wiring *CoreWiring) (net.Conn, error) {
\tvar src net.Address
\toutbounds := session.OutboundsFromContext(ctx)
\tvar outboundName string
\tvar origTargetAddr net.Address
\tif len(outbounds) > 0 {
\t\tob := outbounds[len(outbounds)-1]
\t\tif sockopt == nil || len(sockopt.DialerProxy) == 0 {
\t\t\tsrc = ob.Gateway
\t\t}
\t\toutboundName = ob.Name
\t\torigTargetAddr = ob.OriginalTarget.Address
\t\tif origTargetAddr == nil {
\t\t\torigTargetAddr = ob.Target.Address
\t\t}
\t}

\tvar (
\t\twiredResolver dns.Client
\t\twiredStrategy DomainStrategy
\t\tbindIface     string
\t\tbindMark      uint32
\t\tbindActive    bool
\t)
\tif wiring != nil {
\t\twiredResolver, wiredStrategy = wiring.dnsResolution()
\t\tbindIface, bindMark, bindActive = wiring.bindState(sockopt)
\t}

\tif bindActive && bindIface == "" && !isLoopbackDestination(dest) {
\t\treturn nil, errors.New("core: no default interface available to bind egress")
\t}

\tif bindActive && bindIface != "" && !isLoopbackDestination(dest) {
\t\tsockopt = withEgressBind(sockopt, bindIface, bindMark)
\t}

\tif sockopt == nil && wiredResolver == nil {
\t\treturn effectiveSystemDialer.Dial(ctx, src, dest, sockopt)
\t}

\tinstanceDNS, instanceOBM := instanceFeatures(ctx)

\tif sockopt != nil {
\t\tif newDest, err := checkAddressPortStrategy(ctx, dest, sockopt); err == nil && newDest != nil {
\t\t\terrors.LogInfo(ctx, "replace destination with "+newDest.String())
\t\t\tdest = *newDest
\t\t}
\t}

\tresolveStrategy := DomainStrategy_AS_IS
\tresolveClient := instanceDNS
\twiredResolved := false
\tif sockopt != nil && sockopt.DomainStrategy.HasStrategy() {
\t\tresolveStrategy = sockopt.DomainStrategy
\t} else if wiredResolver != nil {
\t\tresolveStrategy = wiredStrategy
\t\tresolveClient = wiredResolver
\t\twiredResolved = true
\t}

\tif resolveStrategy.HasStrategy() && dest.Address.Family().IsDomain() {
\t\tfinalStrategy := resolveStrategy
\t\tif outboundName == "freedom" && dest.Network == net.Network_UDP && origTargetAddr != nil && src == nil {
\t\t\tfinalStrategy = finalStrategy.GetDynamicStrategy(origTargetAddr.Family())
\t\t}
\t\tips, err := LookupForIPWithClient(resolveClient, dest.Address.Domain(), finalStrategy, src)
\t\tif wiring != nil && wiring.Lifetime != nil && wiring.Lifetime.Err() != nil {
\t\t\treturn nil, wiring.Lifetime.Err()
\t\t}
\t\tif err != nil {
\t\t\terrors.LogErrorInner(ctx, err, "failed to resolve ip")
\t\t\tif resolveStrategy.ForceIP() {
\t\t\t\treturn nil, err
\t\t\t}
\t\t} else if sockopt == nil || sockopt.HappyEyeballs == nil || sockopt.HappyEyeballs.TryDelayMs == 0 || sockopt.HappyEyeballs.MaxConcurrentTry == 0 || len(ips) < 2 || len(sockopt.DialerProxy) > 0 || dest.Network != net.Network_TCP {
\t\t\tif wiredResolved && (sockopt == nil || len(sockopt.DialerProxy) == 0) {
\t\t\t\treturn dialSerial(ctx, src, ips, dest, sockopt)
\t\t\t}
\t\t\tpick := 0
\t\t\tif !wiredResolved {
\t\t\t\tpick = dice.Roll(len(ips))
\t\t\t}
\t\t\tdest.Address = net.IPAddress(ips[pick])
\t\t\terrors.LogInfo(ctx, "replace destination with "+dest.String())
\t\t} else {
\t\t\treturn TcpRaceDial(ctx, src, ips, dest.Port, sockopt, dest.Address.String())
\t\t}
\t}

\tif sockopt != nil && len(sockopt.DialerProxy) > 0 {
\t\tif instanceOBM == nil {
\t\t\treturn nil, errors.New("there is no outbound manager for dialerProxy")
\t\t}
\t\th := instanceOBM.GetHandler(sockopt.DialerProxy)
\t\tif h == nil {
\t\t\treturn nil, errors.New("there is no outbound handler for dialerProxy")
\t\t}
\t\treturn redirect(ctx, dest, sockopt.DialerProxy, h), nil
\t}

\treturn effectiveSystemDialer.Dial(ctx, src, dest, sockopt)
}

func InitSystemDialer(dc dns.Client, om outbound.Manager) {
\tsystemDialerAccess.Lock()
\tdefer systemDialerAccess.Unlock()
\tdnsClient = dc
\tobm = om
}""",
        f"{rel}:dial-system",
    )
    write_text(rel, s)


def patch_grpc_dial() -> None:
    rel = "transport/internet/grpc/dial.go"
    s = read_text(rel)
    s = replace_once(
        s,
        '\t"github.com/xtls/xray-core/common/utils"\n\t"github.com/xtls/xray-core/transport/internet"\n',
        '\t"github.com/xtls/xray-core/common/utils"\n\t"github.com/xtls/xray-core/core"\n\t"github.com/xtls/xray-core/transport/internet"\n',
        f"{rel}:import-core",
    )
    s = replace_once(
        s,
        """var (
\tglobalDialerMap    map[dialerConf]*grpc.ClientConn
\tglobalDialerAccess sync.Mutex
)""",
        """type clientConn struct {
\t*grpc.ClientConn
\tinstance *core.Instance
}

var (
\tglobalDialerMap    map[dialerConf]*clientConn
\tglobalDialerAccess sync.Mutex
)

func cleanDialers() {
\tticker := time.NewTicker(time.Second)
\tfor range ticker.C {
\t\tvar closed []*clientConn
\t\tglobalDialerAccess.Lock()
\t\tfor key, client := range globalDialerMap {
\t\t\tif client.instance != nil && !client.instance.IsRunning() {
\t\t\t\tclosed = append(closed, client)
\t\t\t\tdelete(globalDialerMap, key)
\t\t\t}
\t\t}
\t\tglobalDialerAccess.Unlock()
\t\tfor _, client := range closed {
\t\t\tclient.Close()
\t\t}
\t}
}""",
        f"{rel}:client-conn",
    )
    s = replace_once(
        s,
        "\tif globalDialerMap == nil {\n\t\tglobalDialerMap = make(map[dialerConf]*grpc.ClientConn)\n\t}",
        "\tif globalDialerMap == nil {\n\t\tglobalDialerMap = make(map[dialerConf]*clientConn)\n\t\tgo cleanDialers()\n\t}",
        f"{rel}:init-map",
    )
    s = replace_once(
        s,
        "\tif client, found := globalDialerMap[dialerConf{dest, streamSettings}]; found && client.GetState() != connectivity.Shutdown {\n\t\treturn client, nil\n\t}",
        "\tif client, found := globalDialerMap[dialerConf{dest, streamSettings}]; found && client.GetState() != connectivity.Shutdown {\n\t\treturn client.ClientConn, nil\n\t}",
        f"{rel}:return-client",
    )
    s = replace_once(
        s,
        "\t\t\tgctx = session.ContextWithTimeoutOnly(gctx, true)\n",
        "\t\t\tgctx = session.ContextWithTimeoutOnly(gctx, true)\n\t\t\tif w := internet.CoreWiringFromContext(ctx); w != nil {\n\t\t\t\tgctx = internet.ContextWithCoreWiring(gctx, w)\n\t\t\t}\n",
        f"{rel}:gctx-wiring",
    )
    s = replace_once(
        s,
        "\t\tsetUserAgent(conn, userAgent)\n\t\tconn.Connect()\n\t}\n\tglobalDialerMap[dialerConf{dest, streamSettings}] = conn\n",
        "\t\tsetUserAgent(conn, userAgent)\n\t\tconn.Connect()\n\t\tglobalDialerMap[dialerConf{dest, streamSettings}] = &clientConn{conn, core.FromContext(ctx)}\n\t}\n",
        f"{rel}:store-client",
    )
    write_text(rel, s)


def patch_sockopt_linux() -> None:
    rel = "transport/internet/sockopt_linux.go"
    s = read_text(rel)
    s = replace_once(
        s,
        '\tif config.Interface != "" {\n',
        '\tif config.Interface != "" && !IsLoopbackAddrPort(address) {\n',
        f"{rel}:loopback-guard",
    )
    write_text(rel, s)


def patch_splithttp() -> None:
    rel = "transport/internet/splithttp/dialer.go"
    s = read_text(rel)
    s = replace_once(
        s,
        '\t"github.com/xtls/xray-core/common/signal/done"\n\t"github.com/xtls/xray-core/transport/internet"\n',
        '\t"github.com/xtls/xray-core/common/signal/done"\n\t"github.com/xtls/xray-core/core"\n\t"github.com/xtls/xray-core/transport/internet"\n',
        f"{rel}:import-core",
    )
    s = replace_once(
        s,
        "\tif globalDialerMap == nil {\n\t\tglobalDialerMap = make(map[dialerConf]*XmuxManager)\n\t}",
        "\tif globalDialerMap == nil {\n\t\tglobalDialerMap = make(map[dialerConf]*XmuxManager)\n\t\tgo cleanDialers()\n\t}",
        f"{rel}:go-clean-dialers",
    )
    s = replace_once(
        s,
        "\t\txmuxManager = NewXmuxManager(xmuxConfig, func() XmuxConn {\n\t\t\treturn createHTTPClient(dest, streamSettings)\n\t\t})\n\t\tglobalDialerMap[key] = xmuxManager",
        "\t\txmuxManager = NewXmuxManager(xmuxConfig, func() XmuxConn {\n\t\t\treturn createHTTPClient(dest, streamSettings)\n\t\t})\n\t\txmuxManager.instance = core.FromContext(ctx)\n\t\tglobalDialerMap[key] = xmuxManager",
        f"{rel}:set-instance",
    )
    s = replace_once(
        s,
        "\treturn xmuxClient.XmuxConn.(DialerClient), xmuxClient\n}\n\nfunc decideHTTPVersion(",
        """\treturn xmuxClient.XmuxConn.(DialerClient), xmuxClient
}

func cleanDialers() {
\tticker := time.NewTicker(time.Second)
\tfor range ticker.C {
\t\tvar closed []*XmuxManager
\t\tglobalDialerAccess.Lock()
\t\tfor key, xmuxManager := range globalDialerMap {
\t\t\tif xmuxManager.instance != nil && !xmuxManager.instance.IsRunning() {
\t\t\t\tclosed = append(closed, xmuxManager)
\t\t\t\tdelete(globalDialerMap, key)
\t\t\t}
\t\t}
\t\tglobalDialerAccess.Unlock()
\t\tfor _, xmuxManager := range closed {
\t\t\txmuxManager.Close()
\t\t}
\t}
}

func decideHTTPVersion(""",
        f"{rel}:clean-dialers",
    )
    s = replace_once(
        s,
        "\t\t\tif streamSettings.SocketSettings != nil && streamSettings.SocketSettings.Penetrate {\n\t\t\t\tstreamSettings.DownloadSettings.SocketSettings = streamSettings.SocketSettings\n\t\t\t}\n\t\t}\n\t\tglobalDialerAccess.Unlock()",
        "\t\t\tif streamSettings.SocketSettings != nil && streamSettings.SocketSettings.Penetrate {\n\t\t\t\tstreamSettings.DownloadSettings.SocketSettings = streamSettings.SocketSettings\n\t\t\t}\n\t\t\tif w := internet.CoreWiringFromContext(ctx); w != nil {\n\t\t\t\tw.RegisterOutbound(streamSettings.DownloadSettings)\n\t\t\t}\n\t\t}\n\t\tglobalDialerAccess.Unlock()",
        f"{rel}:register-download",
    )
    write_text(rel, s)

    mux_rel = "transport/internet/splithttp/mux.go"
    ms = read_text(mux_rel)
    ms = replace_once(
        ms,
        '\t"github.com/xtls/xray-core/common/errors"\n)\n',
        '\t"github.com/xtls/xray-core/common/errors"\n\t"github.com/xtls/xray-core/core"\n)\n',
        f"{mux_rel}:import-core",
    )
    ms = replace_once(
        ms,
        "\txmuxClients []*XmuxClient\n}\n\nfunc NewXmuxManager(",
        """\txmuxClients []*XmuxClient
\tinstance    *core.Instance
}

func (m *XmuxManager) Close() {
\tfor _, xmuxClient := range m.xmuxClients {
\t\txmuxClient.NotUsed.Store(true)
\t\txmuxClient.maybeClose()
\t}
\tm.xmuxClients = nil
}

func NewXmuxManager(""",
        f"{mux_rel}:xmux-close",
    )
    write_text(mux_rel, ms)


def _decode_go_string_literal(lit: str) -> bytes:
    """Decode a double-quoted Go string literal into raw bytes."""
    assert lit.startswith('"') and lit.endswith('"')
    out = bytearray()
    i = 1
    end = len(lit) - 1
    simple = {
        "a": 7,
        "b": 8,
        "f": 12,
        "n": 10,
        "r": 13,
        "t": 9,
        "v": 11,
        "\\": 92,
        '"': 34,
    }
    while i < end:
        ch = lit[i]
        if ch != "\\":
            out.extend(ch.encode("utf-8"))
            i += 1
            continue
        i += 1
        esc = lit[i]
        if esc in simple:
            out.append(simple[esc])
            i += 1
        elif esc == "x":
            out.append(int(lit[i + 1 : i + 3], 16))
            i += 3
        elif esc in "01234567":
            out.append(int(lit[i : i + 3], 8))
            i += 3
        else:
            raise ValueError(f"Unsupported escape \\{esc} in Go string literal")
    return bytes(out)


def _encode_go_bytes(data: bytes) -> str:
    """Encode raw bytes into a Go string constant expression."""
    chunks: list[str] = []
    rev = {7: "\\a", 8: "\\b", 9: "\\t", 10: "\\n", 11: "\\v", 12: "\\f", 13: "\\r", 34: '\\"', 92: "\\\\"}
    cur = ['"']
    for b in data:
        if b in rev:
            cur.append(rev[b])
        elif 0x20 <= b < 0x7F:
            cur.append(chr(b))
        else:
            cur.append(f"\\x{b:02x}")
        if b == 10:  # break lines on '\n' just like protoc-gen-go
            cur.append('"')
            chunks.append("".join(cur))
            cur = ['"']
    if len(cur) > 1:
        cur.append('"')
        chunks.append("".join(cur))
    return '"" +\n\t' + " +\n\t".join(chunks)


def _read_varint(buf: bytes, pos: int) -> tuple[int, int]:
    val = 0
    shift = 0
    while True:
        b = buf[pos]
        pos += 1
        val |= (b & 0x7F) << shift
        if not (b & 0x80):
            return val, pos
        shift += 7


def _encode_varint(val: int) -> bytes:
    out = bytearray()
    while True:
        b = val & 0x7F
        val >>= 7
        if val:
            out.append(b | 0x80)
        else:
            out.append(b)
            return bytes(out)


def _patch_raw_desc_in_pb(s: str) -> str:
    if "allow_insecure" in s:
        return s
    m = re.search(
        r"const file_transport_internet_tls_config_proto_rawDesc = (.*?)\n\nvar \(",
        s,
        flags=re.DOTALL,
    )
    if not m:
        raise RuntimeError("transport/internet/tls/config.pb.go: rawDesc constant not found")
    expr = m.group(1)
    lits = re.findall(r'"(?:\\.|[^"\\])*"', expr)
    raw = b"".join(_decode_go_string_literal(l) for l in lits)

    # Locate Config message inside FileDescriptorProto (field 4 = message_type, tag 0x22)
    # Specifically look for b"\n\x06Config" preceded by varint length and 0x22.
    marker = b"\n\x06Config"
    idx = raw.find(marker)
    if idx < 2:
        raise RuntimeError("transport/internet/tls/config.pb.go: Config descriptor not found in rawDesc")

    # Walk back 1..3 bytes to find the 0x22 tag whose varint length equals the message span.
    tag_pos = -1
    old_len = 0
    len_start = -1
    for back in (1, 2, 3):
        cand = idx - back
        if cand >= 1 and raw[cand - 1] == 0x22:
            v, end = _read_varint(raw, cand)
            if end == idx:
                tag_pos = cand - 1
                len_start = cand
                old_len = v
                break
    if tag_pos < 0:
        raise RuntimeError("transport/internet/tls/config.pb.go: could not parse Config descriptor length")

    # FieldDescriptorProto for: bool allow_insecure = 1; (jsonName: allowInsecure)
    # 0x12 (field 2 of DescriptorProto = field), len=37,
    # 0x0a 0x0e "allow_insecure", 0x18 0x01 (number=1), 0x20 0x01 (label=OPTIONAL),
    # 0x28 0x08 (type=BOOL), 0x52 0x0d "allowInsecure"
    allow_insecure_field = (
        b"\x12\x25"
        b"\n\x0eallow_insecure"
        b"\x18\x01"
        b" \x01"
        b"(\x08"
        b"R\rallowInsecure"
    )
    new_len_bytes = _encode_varint(old_len + len(allow_insecure_field))
    insert_at = idx + len(marker)
    patched_raw = (
        raw[:len_start]
        + new_len_bytes
        + raw[idx:insert_at]
        + allow_insecure_field
        + raw[insert_at:]
    )
    new_expr = _encode_go_bytes(patched_raw)
    return s[: m.start(1)] + new_expr + s[m.end(1) :]


def patch_tls() -> None:
    # config.go
    rel = "transport/internet/tls/config.go"
    s = read_text(rel)
    s = replace_once(
        s,
        '\t"golang.org/x/crypto/x509roots/fallback/bundle"\n)',
        '\t"golang.org/x/crypto/x509roots/fallback/bundle"\n\t_ "golang.org/x/crypto/x509roots/fallback"\n)',
        f"{rel}:import-fallback",
    )
    s = replace_once(
        s,
        "func (r *RandCarrier) verifyPeerCert(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) (err error) {\n",
        "func (r *RandCarrier) verifyPeerCert(rawCerts [][]byte, verifiedChains [][]*x509.Certificate) (err error) {\n\tif r.AllowInsecure && len(r.PinnedPeerCertSha256) == 0 && len(r.VerifyPeerCertByName) == 0 {\n\t\treturn nil\n\t}\n",
        f"{rel}:verify-peer-cert",
    )
    s = replace_once(
        s,
        "\tVerifyPeerCertByName []string\n\tPinnedPeerCertSha256 [][]byte\n}\n",
        "\tVerifyPeerCertByName []string\n\tPinnedPeerCertSha256 [][]byte\n\tAllowInsecure        bool\n}\n",
        f"{rel}:rand-carrier-field",
    )
    s = replace_once(
        s,
        """\t\tVerifyPeerCertByName: slices.Clone(c.VerifyPeerCertByName),
\t\tPinnedPeerCertSha256: c.PinnedPeerCertSha256,
\t}
\tconfig := &tls.Config{
\t\tRand:                   randCarrier,""",
        """\t\tVerifyPeerCertByName: slices.Clone(c.VerifyPeerCertByName),
\t\tPinnedPeerCertSha256: c.PinnedPeerCertSha256,
\t\tAllowInsecure:        c.AllowInsecure,
\t}
\tconfig := &tls.Config{
\t\tInsecureSkipVerify:     c.AllowInsecure,
\t\tRand:                   randCarrier,""",
        f"{rel}:get-tls-config",
    )
    s = replace_once(
        s,
        "\tpool, err := x509.SystemCertPool()\n\tif err != nil {\n",
        "\tpool, err := x509.SystemCertPool()\n\tif err != nil || pool == nil {\n",
        f"{rel}:system-cert-pool",
    )
    write_text(rel, s)

    # config.proto
    proto_rel = "transport/internet/tls/config.proto"
    ps = read_text(proto_rel)
    ps = replace_once(
        ps,
        "message Config {\n  // Number 1 was assigned and used by an legacy option.\n",
        "message Config {\n  bool allow_insecure = 1;\n",
        f"{proto_rel}:allow-insecure",
    )
    write_text(proto_rel, ps)

    # config.pb.go
    pb_rel = "transport/internet/tls/config.pb.go"
    pbs = read_text(pb_rel)
    pbs = patch_regex_once(
        pbs,
        r"^type Config struct \{\n\tstate\s+protoimpl\.MessageState\s+`protogen:\"open\.v1\"`\n",
        "type Config struct {\n\tstate         protoimpl.MessageState `protogen:\"open.v1\"`\n\tAllowInsecure bool                   `protobuf:\"varint,1,opt,name=allow_insecure,json=allowInsecure,proto3\" json:\"allow_insecure,omitempty\"`\n",
        "AllowInsecure bool",
        f"{pb_rel}:struct-field",
    )
    pbs = replace_once(
        pbs,
        "func (x *Config) GetCertificate() []*Certificate {",
        """func (x *Config) GetAllowInsecure() bool {
\tif x != nil {
\t\treturn x.AllowInsecure
\t}
\treturn false
}

func (x *Config) GetCertificate() []*Certificate {""",
        f"{pb_rel}:getter",
    )
    pbs = _patch_raw_desc_in_pb(pbs)
    write_text(pb_rel, pbs)

    # config_other.go
    other_rel = "transport/internet/tls/config_other.go"
    os_str = read_text(other_rel)
    os_str = replace_once(
        os_str,
        "\tpool := loadCA(c.UseSystemCa).Clone()\n",
        """\tbase := loadCA(c.UseSystemCa)
\tvar pool *x509.CertPool
\tif base != nil {
\t\tpool = base.Clone()
\t} else {
\t\tpool = x509.NewCertPool()
\t}
""",
        f"{other_rel}:nil-pool",
    )
    write_text(other_rel, os_str)

    # config_test.go
    test_rel = "transport/internet/tls/config_test.go"
    ts = read_text(test_rel)
    ts = replace_once(
        ts,
        """\tif len(tlsConfig.CipherSuites) > 0 {
\t\tt.Fatal("Unexpected tls cipher suites list: ", tlsConfig.CipherSuites)
\t}
}""",
        """\tif len(tlsConfig.CipherSuites) > 0 {
\t\tt.Fatal("Unexpected tls cipher suites list: ", tlsConfig.CipherSuites)
\t}
\tif tlsConfig.InsecureSkipVerify {
\t\tt.Fatal("Expected InsecureSkipVerify to be false by default")
\t}

\tinsecureCfg := (&Config{AllowInsecure: true}).GetTLSConfig()
\tif !insecureCfg.InsecureSkipVerify {
\t\tt.Fatal("Expected InsecureSkipVerify to be true when AllowInsecure is true")
\t}
\tif err := insecureCfg.VerifyPeerCertificate(nil, nil); err != nil {
\t\tt.Fatalf("Expected VerifyPeerCertificate to return nil early when AllowInsecure is true and no pinning/name check is set: %v", err)
\t}

\tpinnedCfg := (&Config{
\t\tAllowInsecure:        true,
\t\tVerifyPeerCertByName: []string{"example.com"},
\t}).GetTLSConfig()
\tif err := pinnedCfg.VerifyPeerCertificate(nil, nil); err == nil {
\t\tt.Fatal("Expected VerifyPeerCertificate to enforce VerifyPeerCertByName even when AllowInsecure is true")
\t}
}""",
        f"{test_rel}:allow-insecure-test",
    )
    write_text(test_rel, ts)


def main() -> int:
    patch_outbound_handler()
    patch_mux_client()
    patch_core_xray()
    patch_conf_transport_security()
    patch_distro_all()
    patch_internet_dialer()
    patch_grpc_dial()
    patch_sockopt_linux()
    patch_splithttp()
    patch_tls()
    print("Applied v4war xray-core patches cleanly.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
