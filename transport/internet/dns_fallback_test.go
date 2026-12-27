package internet_test

import (
	"testing"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/features/dns"
	"github.com/xtls/xray-core/transport/internet"
)

type fallbackDNSClient struct {
	dns.Client
	queries []dns.IPOption
}

func (c *fallbackDNSClient) LookupIP(_ string, option dns.IPOption) ([]net.IP, uint32, error) {
	c.queries = append(c.queries, option)
	if option.IPv4Enable {
		return []net.IP{net.ParseIP("192.0.2.10")}, 60, nil
	}
	return nil, 0, dns.ErrEmptyResponse
}

func TestLookupForIPFallbackUsesSuppliedClient(t *testing.T) {
	client := new(fallbackDNSClient)
	ips, err := internet.LookupForIPWithClient(client, "example.invalid", internet.DomainStrategy_USE_IP64, nil)
	if err != nil || len(ips) != 1 || !ips[0].Equal(net.ParseIP("192.0.2.10")) {
		t.Fatalf("fallback lookup returned %v, %v", ips, err)
	}
	if len(client.queries) != 2 ||
		client.queries[0] != (dns.IPOption{IPv6Enable: true}) ||
		client.queries[1] != (dns.IPOption{IPv4Enable: true}) {
		t.Fatalf("unexpected resolver calls: %+v", client.queries)
	}
}
