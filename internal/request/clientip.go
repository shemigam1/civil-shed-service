package request

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ClientIP returns the IP address of the client that made r.
//
// X-Forwarded-For is only believed when the direct peer (r.RemoteAddr) is one
// of trustedProxies. The header is then walked right to left, skipping our own
// proxies, and the first address that isn't a trusted proxy is returned. The
// leftmost entries are never used on their own, because any client can send a
// forged X-Forwarded-For and those entries are passed through untouched.
//
// With no trusted proxies configured, the peer address is always returned.
func ClientIP(r *http.Request, trustedProxies []netip.Prefix) string {
	peer, ok := parseAddr(r.RemoteAddr)
	if !ok {
		return r.RemoteAddr
	}

	if !isTrusted(peer, trustedProxies) {
		return peer.String()
	}

	hops := forwardedHops(r.Header.Values("X-Forwarded-For"))
	for i := len(hops) - 1; i >= 0; i-- {
		addr, ok := parseAddr(hops[i])
		if !ok {
			// A malformed hop means we can't trust anything further left.
			break
		}
		if !isTrusted(addr, trustedProxies) {
			return addr.String()
		}
	}

	// Every hop was one of our proxies (or the header was missing/malformed):
	// fall back to the peer we actually saw.
	return peer.String()
}

// ParsePrefixes parses a comma-separated list of CIDR prefixes or bare IP
// addresses (treated as single-address prefixes), e.g. "10.0.0.0/8, 127.0.0.1".
func ParsePrefixes(s string) ([]netip.Prefix, error) {
	var prefixes []netip.Prefix

	for part := range strings.SplitSeq(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		if strings.Contains(part, "/") {
			p, err := netip.ParsePrefix(part)
			if err != nil {
				return nil, fmt.Errorf("invalid prefix %q: %w", part, err)
			}
			prefixes = append(prefixes, p.Masked())
			continue
		}

		a, err := netip.ParseAddr(part)
		if err != nil {
			return nil, fmt.Errorf("invalid address %q: %w", part, err)
		}
		a = a.Unmap()
		prefixes = append(prefixes, netip.PrefixFrom(a, a.BitLen()))
	}

	return prefixes, nil
}

func forwardedHops(values []string) []string {
	var hops []string
	for _, v := range values {
		for hop := range strings.SplitSeq(v, ",") {
			hops = append(hops, strings.TrimSpace(hop))
		}
	}
	return hops
}

// parseAddr accepts "ip", "ip:port" and "[ipv6]:port".
func parseAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)

	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}

	a, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return a.Unmap(), true
}

func isTrusted(a netip.Addr, trusted []netip.Prefix) bool {
	for _, p := range trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}
