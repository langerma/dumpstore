package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestTLSAddrs: without a password the HTTPS and redirect listeners must
// stay on loopback like the plain listener (#192); with one they bind all
// interfaces as before.
func TestTLSAddrs(t *testing.T) {
	for _, c := range []struct {
		loopbackOnly            bool
		wantHTTPS, wantRedirect string
	}{
		{true, "127.0.0.1:443", "127.0.0.1:80"},
		{false, ":443", ":80"},
	} {
		https, redirect := tlsAddrs(c.loopbackOnly, "443", "80")
		if https != c.wantHTTPS || redirect != c.wantRedirect {
			t.Errorf("tlsAddrs(loopbackOnly=%v) = %q, %q; want %q, %q",
				c.loopbackOnly, https, redirect, c.wantHTTPS, c.wantRedirect)
		}
	}
}

// TestRedirectTarget: the HTTP→HTTPS redirect must point at the TLS port.
func TestRedirectTarget(t *testing.T) {
	for _, c := range []struct{ host, tlsPort, want string }{
		{"nas.local:8082", "8443", "https://nas.local:8443/login?x=1"},
		{"nas.local", "8443", "https://nas.local:8443/login?x=1"},
		{"nas.local:80", "443", "https://nas.local/login?x=1"},
		{"nas.local", "443", "https://nas.local/login?x=1"},
		{"192.0.2.1:8080", "8443", "https://192.0.2.1:8443/login?x=1"},
		{"[2001:db8::1]:8080", "8443", "https://[2001:db8::1]:8443/login?x=1"},
		{"[2001:db8::1]:80", "443", "https://[2001:db8::1]/login?x=1"},
		{"[2001:db8::1]", "443", "https://[2001:db8::1]/login?x=1"},
	} {
		if got := redirectTarget(c.host, c.tlsPort, "/login?x=1"); got != c.want {
			t.Errorf("redirectTarget(%q, %q) = %q, want %q", c.host, c.tlsPort, got, c.want)
		}
	}
}

// TestRedirectHost covers #280: the redirect keeps the request's Host only
// when the certificate covers it or it is the address the request arrived
// on; anything else (a foreign name or IP an attacker put in Host) is
// replaced by that local address, so the redirect can't point elsewhere.
func TestRedirectHost(t *testing.T) {
	cert := writeTestCert(t, []string{"nas.example.com", "*.lan.example.com"}, []net.IP{net.ParseIP("192.0.2.10")})
	hosts := loadCertHosts(cert)
	for _, c := range []struct{ reqHost, local, want string }{
		{"nas.example.com:80", "192.0.2.10:80", "nas.example.com"},
		{"NAS.Example.com", "192.0.2.10:80", "NAS.Example.com"},
		{"box.lan.example.com", "192.0.2.10:80", "box.lan.example.com"},
		{"a.b.lan.example.com", "192.0.2.10:80", "192.0.2.10"}, // wildcard covers one label
		{"lan.example.com", "192.0.2.10:80", "192.0.2.10"},
		{"evil.example.org", "192.0.2.10:80", "192.0.2.10"},
		{"198.51.100.7", "192.0.2.10:80", "192.0.2.10"},  // foreign IP
		{"192.0.2.10:80", "192.0.2.20:80", "192.0.2.10"}, // IP on the certificate
		{"203.0.113.5", "203.0.113.5:80", "203.0.113.5"}, // the address it arrived on
		{"[2001:db8::5]:80", "[2001:db8::5]:80", "2001:db8::5"},
		{"", "192.0.2.10:80", "192.0.2.10"},
	} {
		if got := redirectHost(c.reqHost, c.local, hosts); got != c.want {
			t.Errorf("redirectHost(%q, %q) = %q, want %q", c.reqHost, c.local, got, c.want)
		}
	}
	// Without a readable certificate only the local address is used.
	if got := redirectHost("nas.example.com", "192.0.2.10:80", loadCertHosts(filepath.Join(t.TempDir(), "missing.pem"))); got != "192.0.2.10" {
		t.Errorf("no certificate: got %q, want the local address", got)
	}
}

func writeTestCert(t *testing.T, names []string, ips []net.IP) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		DNSNames:     names,
		IPAddresses:  ips,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(t.TempDir(), "cert.pem")
	if err := os.WriteFile(p, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
