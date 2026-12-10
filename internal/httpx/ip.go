package httpx

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
)

var loopback = []netip.Prefix{
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("::1/128"),
}

func inAny(a netip.Addr, ps []netip.Prefix) bool {
	a = a.Unmap()
	for _, p := range ps {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ClientIP returns the client address for rate limiting and logs.
//
// X-Forwarded-For is honoured only when the immediate peer is trusted. Go routes always sit
// behind the Next.js server on the same host, so loopback peers are always trusted; operators add
// their load balancer ranges via TRUSTED_PROXY_CIDRS. The XFF chain is walked right to left and
// the first address that is not itself trusted is the client.
func ClientIP(r *http.Request, trusted []netip.Prefix) netip.Addr {
	peer := parseHostAddr(r.RemoteAddr)
	all := append(append([]netip.Prefix{}, loopback...), trusted...)
	if !peer.IsValid() || !inAny(peer, all) {
		return peer
	}
	hops := r.Header.Values("X-Forwarded-For")
	var chain []string
	for _, h := range hops {
		for _, p := range strings.Split(h, ",") {
			if p = strings.TrimSpace(p); p != "" {
				chain = append(chain, p)
			}
		}
	}
	for i := len(chain) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(chain[i])
		if err != nil {
			return peer // malformed chain: fall back to the peer, never trust garbage
		}
		a = a.Unmap()
		if !inAny(a, all) {
			return a
		}
		peer = a
	}
	return peer
}

func parseHostAddr(hostport string) netip.Addr {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		host = hostport
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}
