//go:build integration

package integration

import (
	"net/http"
	"strings"
	"testing"
)

// backupDumpstoreConf copies dumpstore.conf aside and restores it
// byte-for-byte when the test ends, so config-writing endpoints (TLS,
// password) cannot leave the VM configured differently for the next deploy.
// The running process keeps its in-memory copy until restarted; the file is
// what the next start reads.
func backupDumpstoreConf(t *testing.T) {
	t.Helper()
	const backup = "/tmp/itest-dumpstore.conf"
	conf := "$(ls /etc/dumpstore/dumpstore.conf /usr/local/etc/dumpstore/dumpstore.conf 2>/dev/null | head -1)"
	vmExec(t, "c="+conf+"; [ -n \"$c\" ] && cp -p \"$c\" "+backup)
	t.Cleanup(func() {
		if out, err := vmExecErr("c=" + conf + "; mv " + backup + " \"$c\""); err != nil {
			t.Errorf("restoring dumpstore.conf failed — fix the VM by hand: %v\n%s", err, out)
		}
	})
}

// TestTLSGencert generates a self-signed certificate and points the TLS
// config at it. dumpstore only serves TLS when started with --tls, so the
// running suite keeps talking plain HTTP either way.
func TestTLSGencert(t *testing.T) {
	const certDir = "/etc/dumpstore/itest-tls"
	const host = "itest.dumpstore.local"
	backupDumpstoreConf(t)
	_, _ = vmExecErr("rm -rf " + certDir)
	t.Cleanup(func() { _, _ = vmExecErr("rm -rf " + certDir) })

	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/tls/self-signed", map[string]string{"hostname": "bad host!"})
	apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/tls/self-signed", map[string]string{"hostname": host, "cert_dir": "relative/dir"})

	assertTasks(t, apiOK(t, "POST", "/api/v1/tls/self-signed", map[string]string{"hostname": host, "cert_dir": certDir}))
	st := decode[struct {
		Enabled    bool   `json:"enabled"`
		CN         string `json:"cn"`
		SelfSigned bool   `json:"self_signed"`
		CertPath   string `json:"cert_path"`
	}](t, apiOK(t, "GET", "/api/v1/tls", nil))
	if !st.Enabled || st.CN != host || !st.SelfSigned || st.CertPath != certDir+"/cert.pem" {
		t.Fatalf("tls/status after gencert: %+v", st)
	}
	vmExec(t, "test -s "+certDir+"/cert.pem && test -s "+certDir+"/key.pem")

	// A second run with another hostname replaces the certificate (#197).
	const host2 = "itest2.dumpstore.local"
	assertTasks(t, apiOK(t, "POST", "/api/v1/tls/self-signed", map[string]string{"hostname": host2, "cert_dir": certDir}))
	if cn := decode[struct {
		CN string `json:"cn"`
	}](t, apiOK(t, "GET", "/api/v1/tls", nil)).CN; cn != host2 {
		t.Fatalf("CN after second gencert: %q, want %q", cn, host2)
	}

	assertTasks(t, apiOK(t, "PATCH", "/api/v1/tls", map[string]string{
		"cert_path": certDir + "/cert.pem", "key_path": certDir + "/key.pem",
	}))
	// A pair that does not load is refused before anything is written.
	apiStatus(t, http.StatusBadRequest, "PATCH", "/api/v1/tls", map[string]string{
		"cert_path": certDir + "/missing.pem", "key_path": certDir + "/key.pem",
	})
	apiStatus(t, http.StatusBadRequest, "PATCH", "/api/v1/tls", map[string]string{"cert_path": certDir + "/cert.pem"})
}

// TestACMEValidation covers the ACME routes as far as the VMs allow (#235):
// a real issue or renew needs a public domain and an ACME server, so only
// the refusals before lego runs are checked — bad input, and renew without
// an issued certificate. Nothing is written in either case.
func TestACMEValidation(t *testing.T) {
	for _, body := range []map[string]string{
		{"email": "", "domain": "nas.example.org"},
		{"email": "admin@example.org", "domain": ""},
		{"email": "not-an-email", "domain": "nas.example.org"},
		{"email": "admin@example.org", "domain": "bad domain!"},
		{"email": "admin@example.org", "domain": "-oProxy.example.org"},
		{"email": "admin@example.org", "domain": "nas.example.org", "cert_dir": "relative/dir"},
	} {
		apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/tls/acme/issue", body)
	}

	st := decode[struct {
		ACMEDomain string `json:"acme_domain"`
	}](t, apiOK(t, "GET", "/api/v1/tls", nil))
	if st.ACMEDomain != "" {
		t.Skipf("ACME is configured on this VM (%s); the not-configured refusal can't be checked", st.ACMEDomain)
	}
	body := apiStatus(t, http.StatusBadRequest, "POST", "/api/v1/tls/acme/renew", nil)
	if !strings.Contains(string(body), "not configured") {
		t.Fatalf("renew without ACME: %s", truncate(body, 300))
	}
}
