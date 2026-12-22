package main

import (
	"crypto/x509"
	"encoding/pem"
	"net"
	"os"
	"strings"
)

// certHosts are the names and addresses the TLS certificate covers. The
// certificate is loaded once at startup (a new one needs a restart), so
// these are read once too.
type certHosts struct {
	names []string // DNS names, lowercase; "*.example.com" wildcards allowed
	ips   []net.IP
}

// loadCertHosts reads the first certificate in the PEM file at path. An
// unreadable certificate yields no hosts: every redirect then goes to the
// address the request arrived on.
func loadCertHosts(path string) certHosts {
	data, err := os.ReadFile(path)
	if err != nil {
		return certHosts{}
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return certHosts{}
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return certHosts{}
	}
	h := certHosts{ips: cert.IPAddresses}
	for _, n := range cert.DNSNames {
		h.names = append(h.names, strings.ToLower(n))
	}
	return h
}

// covers reports whether host (no port, no brackets) is one of the
// certificate's names or addresses. A "*.example.com" name covers exactly
// one extra label, as in TLS.
func (c certHosts) covers(host string) bool {
	if ip := net.ParseIP(host); ip != nil {
		for _, cip := range c.ips {
			if cip.Equal(ip) {
				return true
			}
		}
		return false
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, n := range c.names {
		if n == host {
			return true
		}
		if rest, ok := strings.CutPrefix(n, "*."); ok {
			if label, parent, found := strings.Cut(host, "."); found && label != "" && parent == rest {
				return true
			}
		}
	}
	return false
}

// redirectHost picks the host for the HTTP→HTTPS redirect (#280). The
// request's Host header is attacker-controlled, so it is kept only when the
// TLS certificate covers it, or when it is the very address the request
// arrived on (someone browsing to http://<ip>). Anything else — an unknown
// name, a foreign IP — is replaced by that local address, which the client
// demonstrably reached: the redirect can't be steered to another host.
func redirectHost(requestHost, localAddr string, cert certHosts) string {
	host := requestHost
	if h, _, err := net.SplitHostPort(requestHost); err == nil {
		host = h
	} else {
		host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
	}
	local, _, err := net.SplitHostPort(localAddr)
	if err != nil {
		local = localAddr
	}
	if cert.covers(host) {
		return host
	}
	if ip, lip := net.ParseIP(host), net.ParseIP(local); ip != nil && lip != nil && ip.Equal(lip) {
		return host
	}
	return local
}
