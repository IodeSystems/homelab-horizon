package monitor

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/letsencrypt"
)

// writeWildcardCert files a self-signed certificate where hz keeps the one for
// a wildcard: <dir>/live/<base>/fullchain.pem. The SAN is the wildcard itself —
// a covered name is never written down, because the route's members are not
// enumerated anywhere in hz.
func writeWildcardCert(t *testing.T, dir, wildcard string, notAfter time.Time) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(0x1),
		Subject:      pkix.Name{CommonName: wildcard},
		DNSNames:     []string{wildcard},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("cert: %v", err)
	}

	paths := letsencrypt.CertPathsFor(dir, wildcard)
	if err := os.MkdirAll(paths.LiveDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(paths.Fullchain, pemBytes, 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
}

// ntfyRecorder is the operator's phone: it records what hz pushed to it.
type ntfyRecorder struct {
	*httptest.Server
	mu   sync.Mutex
	hits []string
}

func newNtfyRecorder(t *testing.T) *ntfyRecorder {
	t.Helper()
	r := &ntfyRecorder{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.hits = append(r.hits, req.Header.Get("Title")+"|"+req.Header.Get("Priority")+"|"+string(body))
		r.mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(r.Close)
	return r
}

func (r *ntfyRecorder) sent() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.hits...)
}

// dunCfg is the shape the wildcard direction is configured as: one zone, one
// wildcard route proxied to dun's app, and no covered name written down
// anywhere — the ids are random and new ones appear without hz changing.
func dunCfg(certDir, ntfyURL string) *config.Config {
	return &config.Config{
		SSLEnabled:      true,
		SSLCertDir:      certDir,
		NtfyURL:         ntfyURL,
		CertWarningDays: 7,
		Zones: []config.Zone{
			{Name: "app.dun.iodesystems.com", SSL: &config.ZoneSSL{Enabled: true}, SubZones: []string{"*"}},
		},
		Services: []config.Service{
			{
				Name:    "dun-app",
				Domains: []string{"*.app.dun.iodesystems.com"},
				Proxy:   &config.ProxyConfig{Backend: "127.0.0.1:7490"},
			},
		},
	}
}

// A wildcard route is watched without enumerating its names: the certificate is
// read from the cert store, the operator is pushed a notification before the
// expiry, and the route is listed carrying that expiry.
func TestWildcardRouteCertWatchedAlertedAndListedWithExpiry(t *testing.T) {
	certDir := t.TempDir()
	ntfy := newNtfyRecorder(t)
	cfg := dunCfg(certDir, ntfy.URL)

	// Three days and change left: inside the default seven-day warning window,
	// and a Let's Encrypt cert that should already have renewed. The two hours
	// past a whole number of days keep the "in 3 day(s)" wording from landing on
	// the truncated 2.
	expiry := time.Now().Add(74 * time.Hour)
	writeWildcardCert(t, certDir, "*.app.dun.iodesystems.com", expiry)
	// What the warning must name is the date the CERTIFICATE carries, and a
	// parsed x509 NotAfter comes back in UTC — so the expectation is formatted
	// in UTC too. Comparing it against the local rendering made the test depend
	// on the wall clock: at a local time whose +74h falls in one UTC day and a
	// different local day (any evening west of UTC), the two dates differ and
	// the assertions fail on a certificate that says exactly the right thing.
	wantDate := expiry.UTC().Format(time.DateOnly)

	m := New(cfg)

	// The watch exists, and it is exactly one check — no per-covered-name fan
	// out, because no covered name is known.
	var watch config.ServiceCheck
	found := 0
	for _, c := range m.wildcardCertChecks() {
		found++
		if c.Target == "*.app.dun.iodesystems.com" {
			watch = c
		}
		if strings.Contains(c.Name, "sys-") || strings.Contains(c.Target, "sys-") {
			t.Errorf("a covered name was enumerated into a check: %q", c.Name)
		}
	}
	if found != 1 {
		t.Fatalf("generated %d wildcard checks, want 1 (the zone sub_zone and the service route are one certificate)", found)
	}
	if watch.Name != "cert:*.app.dun.iodesystems.com" || watch.Type != CheckTypeWildcardCert {
		t.Fatalf("watch = %+v, want cert:*.app.dun.iodesystems.com of type %q", watch, CheckTypeWildcardCert)
	}
	// The handshake checks still skip it: a wildcard is not a name to dial.
	for _, c := range m.tlsChecks() {
		if strings.HasPrefix(c.Target, "*.") {
			t.Errorf("tls check dials a wildcard: %q", c.Target)
		}
	}

	// Running it reports the certificate as expiring before it expires.
	status := m.RunCheck(watch.Name)
	if status == nil {
		t.Fatal("check did not record a status")
	}
	if status.Status != StatusWarning {
		t.Fatalf("status = %q (%s), want warning", status.Status, status.LastError)
	}
	if !strings.Contains(status.LastError, "expires in 3 day(s)") {
		t.Errorf("warning does not say how long is left: %q", status.LastError)
	}
	if !strings.Contains(status.LastError, wantDate) {
		t.Errorf("warning does not name the expiry date: %q", status.LastError)
	}

	// The operator is pushed a notification for it, once, before the expiry.
	sent := ntfy.sent()
	if len(sent) != 1 {
		t.Fatalf("ntfy received %d notifications, want 1: %v", len(sent), sent)
	}
	if !strings.Contains(sent[0], "*.app.dun.iodesystems.com") {
		t.Errorf("notification does not name the route: %q", sent[0])
	}
	if !strings.Contains(sent[0], wantDate) {
		t.Errorf("notification does not carry the expiry: %q", sent[0])
	}

	// The route is listed with its certificate's expiry: the row in the check
	// listing carries the name and what the certificate says about it.
	var row *CheckStatus
	for i := range m.GetStatuses() {
		if m.GetStatuses()[i].Name == watch.Name {
			row = &m.GetStatuses()[i]
			break
		}
	}
	if row == nil {
		t.Fatalf("wildcard route not listed: %v", m.GetStatuses())
	}
	if row.Target != "*.app.dun.iodesystems.com" || row.Status != StatusWarning {
		t.Errorf("listed row = %+v", *row)
	}
	if !strings.Contains(row.LastError, wantDate) {
		t.Errorf("listed row does not carry the expiry: %q", row.LastError)
	}

	// Absence: nothing enumerated, nothing watched, nothing pushed.
	if got := New(dunCfg(certDir, "")).wildcardCertChecks(); len(got) != 1 {
		t.Errorf("no ntfy configured still generated %d checks, want the same 1", len(got))
	}
	none := New(&config.Config{SSLEnabled: true, SSLCertDir: certDir})
	if got := none.wildcardCertChecks(); len(got) != 0 {
		t.Errorf("a config with no wildcard route generated %v", got)
	}
	off := New(&config.Config{SSLCertDir: certDir})
	if got := off.wildcardCertChecks(); len(got) != 0 {
		t.Errorf("ssl disabled generated %v", got)
	}
}

// The rest of the boundary: past the window it is ok and silent, a certificate
// that has gone is failed rather than warned, and a missing one is failed too.
func TestWildcardCertWatchBoundaryAndAbsence(t *testing.T) {
	certDir := t.TempDir()
	writeWildcardCert(t, certDir, "*.app.dun.iodesystems.com", time.Now().Add(60*24*time.Hour))

	m := New(dunCfg(certDir, ""))
	if err := m.doWildcardCert("*.app.dun.iodesystems.com"); err != nil {
		t.Fatalf("valid certificate = %v, want ok", err)
	}

	// Inside the window: a warning, not a failure.
	writeWildcardCert(t, certDir, "*.app.dun.iodesystems.com", time.Now().Add(24*time.Hour))
	if err := m.doWildcardCert("*.app.dun.iodesystems.com"); !isWarning(err) {
		t.Fatalf("expiring certificate = %v, want warning", err)
	}

	// Gone: failed, because what HAProxy serves under that name is not it.
	writeWildcardCert(t, certDir, "*.app.dun.iodesystems.com", time.Now().Add(-time.Hour))
	err := m.doWildcardCert("*.app.dun.iodesystems.com")
	if err == nil || isWarning(err) {
		t.Fatalf("expired certificate = %v, want failure", err)
	}

	// Never issued: also failed, and the message says where it looked.
	empty := t.TempDir()
	missing := New(dunCfg(empty, ""))
	err = missing.doWildcardCert("*.app.dun.iodesystems.com")
	if err == nil || isWarning(err) {
		t.Fatalf("missing certificate = %v, want failure", err)
	}
	if !strings.Contains(err.Error(), filepath.Join(empty, "live", "app.dun.iodesystems.com", "fullchain.pem")) {
		t.Errorf("missing-certificate error does not name the path: %v", err)
	}

	// Not a wildcard: refused rather than read as some other name's file.
	if err := missing.doWildcardCert("app.dun.iodesystems.com"); err == nil {
		t.Error("a bare hostname was accepted as a wildcard target")
	}
}

// An operator who parked the handshake check for a name parked the expiry
// watch for it too, under the same auto-check name.
func TestWildcardCertWatchHonoursDisabledAutoChecks(t *testing.T) {
	cfg := dunCfg(t.TempDir(), "")
	cfg.DisabledAutoChecks = []string{"cert:*.app.dun.iodesystems.com"}
	for _, c := range New(cfg).wildcardCertChecks() {
		if c.Enabled {
			t.Errorf("disabled check is enabled: %+v", c)
		}
	}
}
