package core

import (
	"context"

	"github.com/xtls/xray-core/features/dns"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/transport/internet"
)

func init() {
	internet.SetInstanceWiringResolver(func(ctx context.Context) *internet.CoreWiring {
		if inst := FromContext(ctx); inst != nil {
			return inst.coreWiring
		}
		return nil
	})

	internet.SetInstanceFeatureResolver(func(ctx context.Context) (dns.Client, outbound.Manager) {
		inst := FromContext(ctx)
		if inst == nil {
			return nil, nil
		}
		client, _ := inst.GetFeature(dns.ClientType()).(dns.Client)
		manager, _ := inst.GetFeature(outbound.ManagerType()).(outbound.Manager)
		return client, manager
	})
}

func (s *Instance) SetEgress(name string, mark uint32) {
	if s.coreWiring != nil {
		s.coreWiring.SetEgress(name, mark)
	}
}

func (s *Instance) SetOutboundDNS(resolver dns.Client, strategy internet.DomainStrategy) {
	if s.coreWiring == nil {
		return
	}
	s.coreWiring.SetDNS(resolver, strategy)
}

func (s *Instance) ClearCoreWiring() {
	if s.coreWiring != nil {
		s.coreWiring.Clear()
	}
}
