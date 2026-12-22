package auth

import (
	"net"
	"net/http"
	"strings"
)

// trustedProxies are the parsed trusted_proxies CIDRs. A request whose peer
// address is inside one comes from a reverse proxy dumpstore believes: its
// X-Remote-User (#195), X-Forwarded-For and X-Forwarded-Proto (#280) are
// honoured. The same headers from any other peer are ignored.
type trustedProxies []*net.IPNet

// parseTrustedProxies parses cidrs; invalid entries are skipped (they were
// validated at startup).
func parseTrustedProxies(cidrs []string) trustedProxies {
	var tp trustedProxies
	for _, cidr := range cidrs {
		if _, n, err := net.ParseCIDR(cidr); err == nil {
			tp = append(tp, n)
		}
	}
	return tp
}

func (tp trustedProxies) contains(ip net.IP) bool {
	for _, n := range tp {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// fromProxy reports whether r's peer address is a trusted proxy.
func (tp trustedProxies) fromProxy(r *http.Request) bool {
	ip := net.ParseIP(extractIP(r.RemoteAddr))
	return ip != nil && tp.contains(ip)
}

// clientIP is the address the login rate limiter keys on. Normally the peer
// address; behind a trusted proxy that is the proxy itself, so every client
// would share one bucket and a single attacker could lock everyone out. Then
// the client is taken from X-Forwarded-For: the rightmost entry that is not
// itself a trusted proxy. Proxies append to the header, so entries to the
// left of what our proxy added are whatever the client sent and can't be
// believed; an unparsable entry stops the walk at the last address we trust.
func (tp trustedProxies) clientIP(r *http.Request) net.IP {
	peer := net.ParseIP(extractIP(r.RemoteAddr))
	if peer == nil || !tp.contains(peer) {
		return peer
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	client := peer
	for i := len(hops) - 1; i >= 0; i-- {
		ip := parseHop(hops[i])
		if ip == nil {
			break
		}
		client = ip
		if !tp.contains(ip) {
			break
		}
	}
	return client
}

// parseHop parses one X-Forwarded-For entry: an IP, optionally with a port.
func parseHop(s string) net.IP {
	s = strings.TrimSpace(s)
	if ip := net.ParseIP(s); ip != nil {
		return ip
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		return net.ParseIP(host)
	}
	return nil
}

// isHTTPS reports whether the client's connection is HTTPS: TLS terminated
// here, or at a trusted proxy that says so in X-Forwarded-Proto. It decides
// the session cookie's Secure flag, which a TLS-terminating proxy setup
// (the recommended one, #212) otherwise never got (#280).
func (tp trustedProxies) isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !tp.fromProxy(r) {
		return false
	}
	proto, _, _ := strings.Cut(r.Header.Get("X-Forwarded-Proto"), ",")
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// rateKey is the rate-limit bucket for ip. IPv6 clients are keyed on their
// /64: one host can hand itself any address in it, so a per-address limit
// would be trivial to rotate around (#280).
func rateKey(ip net.IP) string {
	if ip == nil {
		return ""
	}
	if ip.To4() == nil {
		return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
	}
	return ip.String()
}
