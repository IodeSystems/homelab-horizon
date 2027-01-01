package haproxy

import (
	"path/filepath"
	"strings"
	"testing"
)

// A limited VPN client is refused every vhost but its listed services and the
// MFA portal, in every frontend, with MFA on or off, and before use_backend.
// A listed service with no backend is left out (its ACL is not declared, and
// referencing it would stop HAProxy from starting). No limits: no rule at all.
func TestAVPNLimitRefusesEveryOtherVhost(t *testing.T) {
	certDir := t.TempDir()
	writeTestCert(t, filepath.Join(certDir, "vpn.pem"), []string{"vpn.example.com"})
	backends := append(jailBackends(), Backend{Name: "grafana", DomainMatches: []string{"grafana.example.com"}, Server: "192.168.1.21:80"})

	h := New("/tmp/haproxy.cfg", "/tmp/admin.sock")
	h.SetBackends(backends)
	plain := h.GenerateConfig(80, 443, &SSLConfig{Enabled: true, CertDir: certDir})
	if strings.Contains(plain, "vpn_limit") {
		t.Fatalf("no limits, yet a limit rule:\n%s", plain)
	}

	for _, mfa := range []bool{false, true} {
		j := MFAJail{Limits: []VPNLimit{{Source: "10.100.0.5", Services: []string{"grafana", "gone"}}}}
		if mfa {
			j.Enabled, j.ACLPath = true, "/etc/haproxy/mfa-jailed.lst"
		}
		h.SetMFAJail(j)
		got := h.GenerateConfig(80, 443, &SSLConfig{Enabled: true, CertDir: certDir})
		deny := "http-request deny deny_status 403 if vpn_limit_0 !host_grafana !host_portal"
		if n := strings.Count(got, "acl vpn_limit_0 src 10.100.0.5/32"); n != 2 {
			t.Errorf("mfa=%v: %d limit ACLs, want one per frontend (2):\n%s", mfa, n, got)
		}
		if n := strings.Count(got, deny); n != 2 {
			t.Errorf("mfa=%v: %d limit denies, want 2:\n%s", mfa, n, got)
		}
		if strings.Contains(got, "host_gone") {
			t.Errorf("mfa=%v: a service with no backend was referenced", mfa)
		}
		if strings.Contains(got, "!host_wiki") {
			t.Errorf("mfa=%v: an unlisted service was let through", mfa)
		}
		for _, fe := range strings.Split(got, "frontend ")[1:] {
			d, u := strings.Index(fe, deny), strings.Index(fe, "use_backend")
			if d >= 0 && u >= 0 && d > u {
				t.Errorf("mfa=%v: the limit comes after use_backend, so it never fires", mfa)
			}
			if mfa {
				if jl := strings.Index(fe, "acl mfa_jailed"); jl >= 0 && d >= 0 && jl > d {
					t.Errorf("the limit comes before the jail: a jailed limited client would get a 403, not the portal")
				}
			}
		}
	}
}
