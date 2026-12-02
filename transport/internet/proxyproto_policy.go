package internet

import (
	"context"
	"net/netip"
	"os"
	"strings"
	"sync"

	"github.com/pires/go-proxyproto"
	"github.com/xtls/xray-core/common/errors"
	"github.com/xtls/xray-core/common/net"
)

// ProxyProtocolTrustedEnv names the environment variable that lists the IPs and CIDRs
// allowed to send a PROXY protocol header, separated by commas. It only matters for
// inbounds with "acceptProxyProtocol" enabled.
const ProxyProtocolTrustedEnv = "XRAY_PP_TRUSTED"

// proxyProtocolTrust decides which peers must send a PROXY protocol header.
type proxyProtocolTrust struct {
	// restricted is false when the variable is unset or empty: every peer must send
	// the header then, as in upstream.
	restricted bool
	prefixes   []netip.Prefix
}

var (
	proxyProtocolTrustOnce   sync.Once
	proxyProtocolTrustLoaded *proxyProtocolTrust
)

// proxyProtocolPolicy returns the policy for listeners that accept PROXY protocol. The
// environment is read once, when the first such listener is created, so that warnings
// about invalid entries appear at startup.
func proxyProtocolPolicy() proxyproto.ConnPolicyFunc {
	proxyProtocolTrustOnce.Do(func() {
		proxyProtocolTrustLoaded = parseProxyProtocolTrust(os.Getenv(ProxyProtocolTrustedEnv))
	})
	return proxyProtocolTrustLoaded.policy
}

func parseProxyProtocolTrust(list string) *proxyProtocolTrust {
	t := &proxyProtocolTrust{}
	for _, item := range strings.Split(list, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		// Set even if the item is invalid: a typo must not make the listener
		// accept headers from everyone.
		t.restricted = true
		prefix, err := parseTrustedPrefix(item)
		if err != nil {
			errors.LogWarningInner(context.Background(), err, "ignoring invalid entry in ", ProxyProtocolTrustedEnv, ": ", item)
			continue
		}
		t.prefixes = append(t.prefixes, prefix)
	}
	if t.restricted && len(t.prefixes) == 0 {
		errors.LogWarning(context.Background(), ProxyProtocolTrustedEnv, " has no valid entries, PROXY protocol headers will not be read from any TCP peer")
	}
	return t
}

// parseTrustedPrefix parses an IP or a CIDR. IPv4-mapped IPv6 becomes plain IPv4, because
// peers are unmapped before they are matched.
func parseTrustedPrefix(s string) (netip.Prefix, error) {
	if !strings.Contains(s, "/") {
		addr, err := netip.ParseAddr(s)
		if err != nil {
			return netip.Prefix{}, err
		}
		addr = addr.Unmap().WithZone("")
		return netip.PrefixFrom(addr, addr.BitLen()), nil
	}
	prefix, err := netip.ParsePrefix(s)
	if err != nil {
		return netip.Prefix{}, err
	}
	if prefix.Addr().Is4In6() {
		if prefix.Bits() < 96 {
			return netip.Prefix{}, errors.New("IPv4-mapped prefix is shorter than /96")
		}
		prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
	}
	return prefix.Masked(), nil
}

func (t *proxyProtocolTrust) policy(opts proxyproto.ConnPolicyOptions) (proxyproto.Policy, error) {
	if !t.restricted {
		return proxyproto.REQUIRE, nil
	}
	tcpAddr, ok := opts.Upstream.(*net.TCPAddr)
	if !ok {
		return proxyproto.REQUIRE, nil
	}
	addr := tcpAddr.AddrPort().Addr().Unmap().WithZone("")
	for _, prefix := range t.prefixes {
		if prefix.Contains(addr) {
			return proxyproto.REQUIRE, nil
		}
	}
	// Never USE: it would let any direct client forge its IP with a header of its own.
	return proxyproto.SKIP, nil
}
