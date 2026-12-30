package letsencrypt

// The composition test for a wildcard route's certificate: one DNS-01
// issuance that covers the wildcard, filed and packaged like any other
// certificate, and renewed by the same per-domain decisions that renew the
// rest of hz's certificates. Every part had a unit test of its own
// (TestNeedsRenewal, TestCheckCertSANs*, TestDeriveSSLDomains in
// internal/config); what was missing is the chain — that a `*.`-prefixed
// domain survives config → issuance → renewal without being dropped, renamed
// onto a path of its own, or asked of the CA by HTTP-01, which cannot issue a
// wildcard at all.

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-acme/lego/v4/certificate"

	"github.com/iodesystems/homelab-horizon/internal/acme"
)

// recordingCA stands in for the conversation with Let's Encrypt. It records
// every issuance it is asked for — the SAN list and the DNS provider hz handed
// it — and answers with a real certificate carrying exactly those SANs, so the
// assertions below read a parsed certificate rather than a string.
type recordingCA struct {
	calls    []recordedCall
	notAfter time.Time
	seq      int64
}

type recordedCall struct {
	email    string
	domains  []string
	provider *acme.DNSProviderConfig
}

func (f *recordingCA) obtain(email string, domains []string, providerCfg *acme.DNSProviderConfig, _ func(string)) (*certificate.Resource, error) {
	f.calls = append(f.calls, recordedCall{email: email, domains: slices.Clone(domains), provider: providerCfg})
	f.seq++

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(f.seq),
		Subject:      pkix.Name{CommonName: domains[0]},
		DNSNames:     slices.Clone(domains),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     f.notAfter,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &certificate.Resource{
		Certificate: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		PrivateKey:  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	}, nil
}

func (f *recordingCA) count() int { return len(f.calls) }

// plantExpiringCert replaces the certificate at d's path with one carrying
// d's SANs that expires in days: the state a certificate is in ten days before
// the CA's 90-day one lapses, which is what the renewal sweep meets on a timer.
func plantExpiringCert(t *testing.T, certDir string, d DomainConfig, days int) {
	t.Helper()
	paths := CertPathsFor(certDir, d.Domain)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(99),
		Subject:      pkix.Name{CommonName: d.Domain},
		DNSNames:     RequestedSANs(d),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Duration(days) * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Fullchain, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.Privkey, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0600); err != nil {
		t.Fatal(err)
	}
}

// sweepDecision applies, in the order the renewal sweep applies them, the
// per-domain decisions for one domain, and reports whether it asked the CA for
// a certificate. The sweep itself (server.certRenewalSweep) iterates the
// derived domain list and owns fleet ownership and HAProxy repackaging; these
// are the three questions it puts to the manager, and the wildcard route has
// to answer them like any other domain.
func sweepDecision(m *Manager, d DomainConfig, withinDays int) (renewed bool, err error) {
	if status := m.GetDomainStatus(d); !status.CertExists {
		return true, m.RequestCertForDomain(d)
	}
	hasCert, missing, extra, err := m.CheckCertSANs(d)
	if err != nil {
		return false, err
	}
	if hasCert && (len(missing) > 0 || len(extra) > 0) {
		return true, m.RequestCertForDomain(d)
	}
	if m.NeedsRenewal(d, withinDays) {
		return true, m.RequestCertForDomain(d)
	}
	return false, nil
}

func TestWildcardCertObtainedByDNS01AndRenewedWithOthers(t *testing.T) {
	certDir := t.TempDir()
	haproxyDir := t.TempDir()

	// What a zone with sub_zones ["*.app"] derives beside the rest of hz's
	// certificates — the sub_zones → SAN mapping itself is proven by
	// TestDeriveSSLDomains and TestFilterRedundantDomains in internal/config.
	wildcard := DomainConfig{
		Domain:      "*.app.dun.iodesystems.com",
		Email:       "ops@iodesystems.com",
		DNSProvider: &DNSProviderConfig{Type: DNSProviderCloudflare, CloudflareAPIToken: "cf-token", CloudflareZoneID: "cf-zone"},
	}
	other := DomainConfig{
		Domain:      "vpn.homelab.example.net",
		Email:       "ops@iodesystems.com",
		DNSProvider: &DNSProviderConfig{Type: DNSProviderRoute53, AWSHostedZoneID: "Z1", AWSRegion: "us-east-1"},
	}
	domains := []DomainConfig{wildcard, other}

	ca := &recordingCA{notAfter: time.Now().Add(90 * 24 * time.Hour)}
	m := New(Config{Domains: domains, CertDir: certDir, HAProxyCertDir: haproxyDir})
	m.obtainFn = ca.obtain

	for _, d := range domains {
		if err := m.RequestCertForDomain(d); err != nil {
			t.Fatalf("issuing for %s: %v", d.Domain, err)
		}
	}

	// Obtained by DNS-01: each issuance was handed a DNS provider — the only
	// kind hz can use for a wildcard — and the acme package has no HTTP-01
	// path at all, so there is nothing for a wildcard to fall back to.
	if ca.count() != 2 {
		t.Fatalf("CA asked %d times, want 2", ca.count())
	}
	if got := ca.calls[0].domains; !slices.Equal(got, []string{"*.app.dun.iodesystems.com"}) {
		t.Errorf("SANs asked for the wildcard route = %v, want the wildcard itself", got)
	}
	if ca.calls[0].provider == nil || ca.calls[0].provider.Type != acme.DNSProviderType(DNSProviderCloudflare) {
		t.Errorf("provider for the wildcard route = %+v, want cloudflare", ca.calls[0].provider)
	}
	if ca.calls[0].email != wildcard.Email {
		t.Errorf("email = %q, want %q", ca.calls[0].email, wildcard.Email)
	}
	assertDNS01Only(t)

	// The certificate covers the wildcard: the SAN that was asked for is the
	// SAN on the certificate hz wrote, and the wildcard is not stripped on the
	// way — only the directory name is.
	certPath := CertPathsFor(certDir, wildcard.Domain)
	if certPath.Fullchain != filepath.Join(certDir, "live", "app.dun.iodesystems.com", "fullchain.pem") {
		t.Errorf("wildcard certificate filed at %q", certPath.Fullchain)
	}
	written, err := os.ReadFile(certPath.Fullchain)
	if err != nil {
		t.Fatal(err)
	}
	info := CertInfoFromPEM(written)
	if !slices.Contains(info.SANs, "*.app.dun.iodesystems.com") {
		t.Errorf("certificate SANs = %v, want the wildcard covered", info.SANs)
	}
	// Packaged for HAProxy under the base domain, like every other certificate.
	if _, err := os.Stat(HAProxyCertPathFor(haproxyDir, wildcard.Domain)); err != nil {
		t.Errorf("no HAProxy bundle for the wildcard route: %v", err)
	}

	// Fresh and in sync, the sweep asks the CA for nothing — including for the
	// wildcard route.
	for _, d := range domains {
		renewed, err := sweepDecision(m, d, 30)
		if err != nil {
			t.Fatalf("sweep decision for %s: %v", d.Domain, err)
		}
		if renewed {
			t.Errorf("%s is fresh and in sync but the sweep asked for a new certificate", d.Domain)
		}
	}
	if ca.count() != 2 {
		t.Fatalf("a fresh, in-sync set cost %d CA calls, want still 2", ca.count())
	}

	// Ten days before expiry, the same decisions renew the wildcard route
	// alongside hz's other certificates — not instead of them, and not apart
	// from them.
	for _, d := range domains {
		plantExpiringCert(t, certDir, d, 10)
	}
	renewed := 0
	for _, d := range domains {
		yes, err := sweepDecision(m, d, 30)
		if err != nil {
			t.Fatalf("sweep decision for %s: %v", d.Domain, err)
		}
		if yes {
			renewed++
		}
	}
	if renewed != len(domains) {
		t.Errorf("%d of %d certificates renewed, want all of them", renewed, len(domains))
	}
	if ca.count() != 4 {
		t.Fatalf("CA asked %d times after the expiry window, want 4", ca.count())
	}
	for i, d := range domains {
		got := ca.calls[2+i].domains
		if want := RequestedSANs(d); !slices.Equal(got, want) {
			t.Errorf("renewal SANs for %s = %v, want %v", d.Domain, got, want)
		}
		if got := ca.calls[2+i].provider; got == nil || string(got.Type) != string(d.DNSProvider.Type) {
			t.Errorf("renewal provider for %s = %+v, want %s", d.Domain, got, d.DNSProvider.Type)
		}
		notAfter, ok := CertNotAfter(mustRead(t, CertPathsFor(certDir, d.Domain).Fullchain))
		if !ok {
			t.Fatalf("no readable certificate for %s after renewal", d.Domain)
		}
		if NeedsRenewalAt(notAfter, time.Now(), 30) {
			t.Errorf("%s renewed to %s, still inside the 30 day window", d.Domain, notAfter)
		}
		if _, err := os.Stat(HAProxyCertPathFor(haproxyDir, d.Domain)); err != nil {
			t.Errorf("no HAProxy bundle for %s after renewal: %v", d.Domain, err)
		}
	}
}

// assertDNS01Only is the absence half of "obtained by a DNS-01 challenge": hz
// has no HTTP-01 path anywhere in the package that talks to the CA, and a
// provider type that cannot answer a DNS challenge is refused rather than
// silently falling back to something else.
func assertDNS01Only(t *testing.T) {
	t.Helper()
	apply, err := os.ReadFile(filepath.Join("..", "acme", "apply.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(apply), "SetDNS01Provider") {
		t.Error("internal/acme no longer sets a DNS-01 provider — a wildcard cannot be issued without one")
	}
	files, err := filepath.Glob(filepath.Join("..", "acme", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(strings.ToLower(string(src)), "http01") {
			t.Errorf("%s mentions HTTP-01: HTTP-01 cannot issue a wildcard and hz must have no such path", filepath.Base(f))
		}
	}
	if _, err := acme.CreateChallengeProvider(&acme.DNSProviderConfig{Type: acme.DNSProviderType("digitalocean")}, nil); err == nil {
		t.Error("a provider that cannot answer a DNS challenge was accepted; only DNS-01 can issue a wildcard")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
