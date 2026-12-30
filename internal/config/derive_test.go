package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/route53"
)

func TestGetZoneForDomain(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{
			{Name: "example.com", ZoneID: "Z1"},
			{Name: "other.io", ZoneID: "Z2"},
			{Name: "sub.example.com", ZoneID: "Z3"},
		},
	}

	tests := []struct {
		domain   string
		wantZone string
		wantNil  bool
	}{
		{"example.com", "example.com", false},
		{"app.example.com", "example.com", false},
		{"deep.app.example.com", "example.com", false},
		{"other.io", "other.io", false},
		{"api.other.io", "other.io", false},
		{"sub.example.com", "example.com", false},
		{"app.sub.example.com", "example.com", false},
		{"notfound.net", "", true},
		{"exampleXcom", "", true},
		// Wildcard domain tests
		{"*.example.com", "example.com", false},
		{"*.api.example.com", "example.com", false},
		{"*.other.io", "other.io", false},
		{"*.notfound.net", "", true},
	}

	for _, tt := range tests {
		t.Run(tt.domain, func(t *testing.T) {
			zone := cfg.GetZoneForDomain(tt.domain)
			if tt.wantNil {
				if zone != nil {
					t.Errorf("GetZoneForDomain(%s) = %v, want nil", tt.domain, zone.Name)
				}
			} else {
				if zone == nil {
					t.Errorf("GetZoneForDomain(%s) = nil, want %s", tt.domain, tt.wantZone)
				} else if zone.Name != tt.wantZone {
					t.Errorf("GetZoneForDomain(%s) = %s, want %s", tt.domain, zone.Name, tt.wantZone)
				}
			}
		})
	}
}

func TestGetPublicIPForService(t *testing.T) {
	cfg := &Config{PublicIP: "1.2.3.4"}

	tests := []struct {
		name   string
		svc    Service
		wantIP string
	}{
		{
			name:   "no external DNS",
			svc:    Service{Name: "test", ExternalDNS: nil},
			wantIP: "",
		},
		{
			name:   "external DNS with specific IP",
			svc:    Service{Name: "test", ExternalDNS: &ExternalDNS{IP: "5.6.7.8"}},
			wantIP: "5.6.7.8",
		},
		{
			name:   "external DNS without IP uses global",
			svc:    Service{Name: "test", ExternalDNS: &ExternalDNS{}},
			wantIP: "1.2.3.4",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := cfg.GetPublicIPForService(&tt.svc)
			if got != tt.wantIP {
				t.Errorf("GetPublicIPForService() = %s, want %s", got, tt.wantIP)
			}
		})
	}
}

func TestEffectivePublicIP(t *testing.T) {
	tests := []struct {
		name string
		cfg  Config
		want string
	}{
		{"override beats cache", Config{PublicIP: "1.1.1.1", PublicIPOverride: "9.9.9.9"}, "9.9.9.9"},
		{"cache when no override", Config{PublicIP: "1.1.1.1"}, "1.1.1.1"},
		{"empty when nothing set", Config{}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.cfg.EffectivePublicIP()
			if got != tt.want {
				t.Errorf("EffectivePublicIP() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestIsPublicIPStale(t *testing.T) {
	now := time.Now().Unix()
	tests := []struct {
		name      string
		cfg       Config
		wantStale bool
	}{
		{
			name:      "override is never stale",
			cfg:       Config{PublicIPOverride: "9.9.9.9"},
			wantStale: false,
		},
		{
			name:      "empty cache is stale",
			cfg:       Config{},
			wantStale: true,
		},
		{
			name:      "cache without timestamp is stale",
			cfg:       Config{PublicIP: "1.1.1.1"},
			wantStale: true,
		},
		{
			name:      "fresh cache within max-age",
			cfg:       Config{PublicIP: "1.1.1.1", PublicIPLastChecked: now - 10, PublicIPMaxAge: 3600},
			wantStale: false,
		},
		{
			name:      "cache beyond max-age is stale",
			cfg:       Config{PublicIP: "1.1.1.1", PublicIPLastChecked: now - 7200, PublicIPMaxAge: 3600},
			wantStale: true,
		},
		{
			name:      "default max-age is 3600",
			cfg:       Config{PublicIP: "1.1.1.1", PublicIPLastChecked: now - 7200, PublicIPMaxAge: 0},
			wantStale: true,
		},
		{
			name:      "default max-age fresh edge",
			cfg:       Config{PublicIP: "1.1.1.1", PublicIPLastChecked: now - 1000, PublicIPMaxAge: 0},
			wantStale: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.cfg.IsPublicIPStale(); got != tt.wantStale {
				t.Errorf("IsPublicIPStale() = %v, want %v", got, tt.wantStale)
			}
		})
	}
}

func TestPublishablePublicIPs(t *testing.T) {
	now := time.Now().Unix()
	fresh := Config{PublicIP: "1.1.1.1", PublicIPLastChecked: now, PublicIPMaxAge: 3600}
	stale := Config{PublicIP: "1.1.1.1", PublicIPLastChecked: now - 7200, PublicIPMaxAge: 3600}

	t.Run("fresh cache: fallback service gets cache", func(t *testing.T) {
		svc := Service{ExternalDNS: &ExternalDNS{}}
		got := fresh.PublishablePublicIPs(&svc)
		if len(got) != 1 || got[0] != "1.1.1.1" {
			t.Errorf("got %v, want [1.1.1.1]", got)
		}
	})

	t.Run("stale cache: fallback service gets nothing", func(t *testing.T) {
		svc := Service{ExternalDNS: &ExternalDNS{}}
		got := stale.PublishablePublicIPs(&svc)
		if len(got) != 0 {
			t.Errorf("got %v, want nil (stale should not publish)", got)
		}
	})

	t.Run("stale cache: explicit service IPs still publish", func(t *testing.T) {
		svc := Service{ExternalDNS: &ExternalDNS{IP: "5.6.7.8"}}
		got := stale.PublishablePublicIPs(&svc)
		if len(got) != 1 || got[0] != "5.6.7.8" {
			t.Errorf("got %v, want [5.6.7.8]", got)
		}
	})

	t.Run("override: fallback service uses override regardless of cache age", func(t *testing.T) {
		cfg := Config{
			PublicIP:            "1.1.1.1",
			PublicIPOverride:    "9.9.9.9",
			PublicIPLastChecked: now - 99999, // very stale
			PublicIPMaxAge:      3600,
		}
		svc := Service{ExternalDNS: &ExternalDNS{}}
		got := cfg.PublishablePublicIPs(&svc)
		if len(got) != 1 || got[0] != "9.9.9.9" {
			t.Errorf("got %v, want [9.9.9.9]", got)
		}
	})

	t.Run("no external DNS: never publishes", func(t *testing.T) {
		svc := Service{ExternalDNS: nil}
		got := fresh.PublishablePublicIPs(&svc)
		if got != nil {
			t.Errorf("got %v, want nil", got)
		}
	})
}

func TestDeriveDNSMappings(t *testing.T) {
	cfg := &Config{
		LocalInterface: "192.168.1.100",
		Services: []Service{
			{Domains: []string{"app.example.com"}, InternalDNS: &InternalDNS{IP: "192.168.1.50"}},
			{Domains: []string{"api.example.com"}, InternalDNS: &InternalDNS{IP: "192.168.1.51"}},
			{Domains: []string{"local.example.com"}, InternalDNS: &InternalDNS{IP: "localhost"}},
			{Domains: []string{"loopback.example.com"}, InternalDNS: &InternalDNS{IP: "127.0.0.1"}},
			{Domains: []string{"external.example.com"}, InternalDNS: nil},
			{Domains: []string{"empty.example.com"}, InternalDNS: &InternalDNS{IP: ""}},
		},
	}

	mappings := cfg.DeriveDNSMappings()

	tests := []struct {
		domain string
		wantIP string
		exists bool
	}{
		{"app.example.com", "192.168.1.50", true},
		{"api.example.com", "192.168.1.51", true},
		{"local.example.com", "192.168.1.100", true},
		{"loopback.example.com", "192.168.1.100", true},
		{"external.example.com", "", false},
		{"empty.example.com", "", false},
	}

	for _, tt := range tests {
		t.Run(tt.domain, func(t *testing.T) {
			ip, exists := mappings[tt.domain]
			if exists != tt.exists {
				t.Errorf("mappings[%s] exists = %v, want %v", tt.domain, exists, tt.exists)
			}
			if exists && ip != tt.wantIP {
				t.Errorf("mappings[%s] = %s, want %s", tt.domain, ip, tt.wantIP)
			}
		})
	}
}

func TestDeriveDNSMappings_LoopbackSkippedWhenNoLocalInterface(t *testing.T) {
	cfg := &Config{
		LocalInterface: "", // unset: cannot normalize loopback to a real IP
		Services: []Service{
			{Name: "hz", Domains: []string{"hz.office.example.com"}, InternalDNS: &InternalDNS{IP: "localhost"}},
			{Name: "lo", Domains: []string{"loopback.example.com"}, InternalDNS: &InternalDNS{IP: "127.0.0.1"}},
			{Name: "real", Domains: []string{"real.example.com"}, InternalDNS: &InternalDNS{IP: "192.168.1.50"}},
		},
	}

	mappings := cfg.DeriveDNSMappings()

	// Loopback entries must be skipped, never published as 127.0.0.1 LAN-wide.
	if ip, ok := mappings["hz.office.example.com"]; ok {
		t.Errorf("loopback hz mapping should be skipped, got %q", ip)
	}
	if ip, ok := mappings["loopback.example.com"]; ok {
		t.Errorf("loopback mapping should be skipped, got %q", ip)
	}
	// Real IPs are unaffected.
	if ip := mappings["real.example.com"]; ip != "192.168.1.50" {
		t.Errorf("real.example.com = %q, want 192.168.1.50", ip)
	}
}

func TestDeriveHAProxyBackends(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{
				Name:    "grafana",
				Domains: []string{"grafana.example.com"},
				Proxy:   &ProxyConfig{Backend: "192.168.1.50:3000"},
			},
			{
				Name:    "prom",
				Domains: []string{"prom.example.com"},
				Proxy: &ProxyConfig{
					Backend:     "192.168.1.51:9090",
					HealthCheck: &HealthCheck{Path: "/api/health"},
				},
			},
			{
				Name:    "internal",
				Domains: []string{"internal.example.com"},
				Proxy:   nil,
			},
			{
				Name:    "empty-backend",
				Domains: []string{"empty.example.com"},
				Proxy:   &ProxyConfig{Backend: ""},
			},
		},
	}

	backends := cfg.DeriveHAProxyBackends()

	if len(backends) != 2 {
		t.Fatalf("Expected 2 backends, got %d", len(backends))
	}

	if backends[0].Name != "grafana" {
		t.Errorf("Expected first backend grafana, got %s", backends[0].Name)
	}
	if backends[0].Server != "192.168.1.50:3000" {
		t.Errorf("Expected grafana server 192.168.1.50:3000, got %s", backends[0].Server)
	}
	if backends[0].HTTPCheck {
		t.Error("Expected grafana HTTPCheck false")
	}

	if backends[1].Name != "prom" {
		t.Errorf("Expected second backend prom, got %s", backends[1].Name)
	}
	if !backends[1].HTTPCheck {
		t.Error("Expected prom HTTPCheck true")
	}
	if backends[1].CheckPath != "/api/health" {
		t.Errorf("Expected prom CheckPath /api/health, got %s", backends[1].CheckPath)
	}
}

func TestDeriveHAProxyBackends_Static(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{
				Name:    "docs",
				Domains: []string{"docs.example.com"},
				Proxy:   &ProxyConfig{StaticRoot: "/var/www/docs", InternalOnly: true},
			},
		},
	}

	backends := cfg.DeriveHAProxyBackends()
	if len(backends) != 1 {
		t.Fatalf("Expected 1 backend, got %d", len(backends))
	}
	// Static services route to hz's own loopback static listener, not an upstream.
	if backends[0].Server != cfg.StaticServeAddr() {
		t.Errorf("Expected static backend server %s, got %s", cfg.StaticServeAddr(), backends[0].Server)
	}
	if !backends[0].InternalOnly {
		t.Error("Expected static backend to inherit InternalOnly")
	}

	// A custom StaticServePort changes the derived backend address.
	cfg.StaticServePort = 9099
	backends = cfg.DeriveHAProxyBackends()
	if backends[0].Server != "127.0.0.1:9099" {
		t.Errorf("Expected static backend server 127.0.0.1:9099, got %s", backends[0].Server)
	}
}

func TestDeriveHAProxyBackends_Self(t *testing.T) {
	cfg := &Config{
		ListenAddr: ":8080",
		Services: []Service{
			{Name: "admin", Domains: []string{"hz.example.com"}, Proxy: &ProxyConfig{Self: true, InternalOnly: true}},
		},
	}
	backends := cfg.DeriveHAProxyBackends()
	if len(backends) != 1 {
		t.Fatalf("expected 1 backend, got %d", len(backends))
	}
	if backends[0].Server != "127.0.0.1:8080" {
		t.Errorf("self backend = %s, want 127.0.0.1:8080 (local listen addr)", backends[0].Server)
	}

	// Backend tracks a custom listen port (no hardcoded value).
	cfg.ListenAddr = "0.0.0.0:9999"
	if backends = cfg.DeriveHAProxyBackends(); backends[0].Server != "127.0.0.1:9999" {
		t.Errorf("self backend = %s, want 127.0.0.1:9999", backends[0].Server)
	}
}

func TestDeriveHAProxyBackends_MultiDomain(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{
				Name:    "multi-app",
				Domains: []string{"app.example.com", "book.example.com", "portal.example.com"},
				Proxy:   &ProxyConfig{Backend: "192.168.1.50:8080"},
			},
		},
	}

	backends := cfg.DeriveHAProxyBackends()

	if len(backends) != 1 {
		t.Fatalf("Expected 1 backend, got %d", len(backends))
	}

	b := backends[0]
	if len(b.DomainMatches) != 3 {
		t.Fatalf("Expected 3 domain matches, got %d", len(b.DomainMatches))
	}
	if b.DomainMatches[0] != "app.example.com" {
		t.Errorf("Expected first domain app.example.com, got %s", b.DomainMatches[0])
	}
	if b.DomainMatches[1] != "book.example.com" {
		t.Errorf("Expected second domain book.example.com, got %s", b.DomainMatches[1])
	}
	if b.DomainMatches[2] != "portal.example.com" {
		t.Errorf("Expected third domain portal.example.com, got %s", b.DomainMatches[2])
	}
}

func TestDeriveDNSMappings_MultiDomain(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{
				Domains:     []string{"app.example.com", "book.example.com"},
				InternalDNS: &InternalDNS{IP: "192.168.1.50"},
			},
		},
	}

	mappings := cfg.DeriveDNSMappings()

	if len(mappings) != 2 {
		t.Fatalf("Expected 2 mappings, got %d", len(mappings))
	}
	if mappings["app.example.com"] != "192.168.1.50" {
		t.Errorf("Expected app mapping 192.168.1.50, got %s", mappings["app.example.com"])
	}
	if mappings["book.example.com"] != "192.168.1.50" {
		t.Errorf("Expected book mapping 192.168.1.50, got %s", mappings["book.example.com"])
	}
}

func TestGetServicesForZone(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{
			{Name: "example.com", ZoneID: "Z1"},
		},
		Services: []Service{
			{Name: "app", Domains: []string{"app.example.com"}},
			{Name: "api", Domains: []string{"api.example.com"}},
			{Name: "root", Domains: []string{"example.com"}},
			{Name: "other", Domains: []string{"app.other.io"}},
		},
	}

	zone := cfg.GetZoneForDomain("example.com")
	services := cfg.GetServicesForZone(zone)

	if len(services) != 3 {
		t.Fatalf("Expected 3 services, got %d", len(services))
	}

	names := make(map[string]bool)
	for _, svc := range services {
		names[svc.Name] = true
	}

	if !names["app"] || !names["api"] || !names["root"] {
		t.Errorf("Expected app, api, root services, got %v", names)
	}
	if names["other"] {
		t.Error("Did not expect 'other' service")
	}
}

func TestGetExternalServices(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{Name: "external1", ExternalDNS: &ExternalDNS{}},
			{Name: "internal1", ExternalDNS: nil},
			{Name: "external2", ExternalDNS: &ExternalDNS{IP: "1.2.3.4"}},
			{Name: "internal2"},
		},
	}

	services := cfg.GetExternalServices()
	if len(services) != 2 {
		t.Fatalf("Expected 2 external services, got %d", len(services))
	}

	names := []string{services[0].Name, services[1].Name}
	if names[0] != "external1" || names[1] != "external2" {
		t.Errorf("Expected external1, external2, got %v", names)
	}
}

func TestGetInternalOnlyServices(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{Name: "external1", ExternalDNS: &ExternalDNS{}},
			{Name: "internal1", ExternalDNS: nil},
			{Name: "external2", ExternalDNS: &ExternalDNS{IP: "1.2.3.4"}},
			{Name: "internal2"},
		},
	}

	services := cfg.GetInternalOnlyServices()
	if len(services) != 2 {
		t.Fatalf("Expected 2 internal services, got %d", len(services))
	}

	names := []string{services[0].Name, services[1].Name}
	if names[0] != "internal1" || names[1] != "internal2" {
		t.Errorf("Expected internal1, internal2, got %v", names)
	}
}

func TestGetProxiedServices(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{Name: "proxied1", Proxy: &ProxyConfig{Backend: "1.2.3.4:80"}},
			{Name: "direct1", Proxy: nil},
			{Name: "proxied2", Proxy: &ProxyConfig{Backend: "5.6.7.8:443"}},
		},
	}

	services := cfg.GetProxiedServices()
	if len(services) != 2 {
		t.Fatalf("Expected 2 proxied services, got %d", len(services))
	}
}

func TestValidateService(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{{Name: "example.com", ZoneID: "Z1"}},
	}

	tests := []struct {
		name    string
		svc     Service
		wantErr string
	}{
		{
			name:    "valid service",
			svc:     Service{Name: "app", Domains: []string{"app.example.com"}},
			wantErr: "",
		},
		{
			name: "backend_proto h2 on a real backend",
			svc: Service{Name: "id", Domains: []string{"id.example.com"},
				Proxy: &ProxyConfig{Backend: "127.0.0.1:20005", BackendProto: "h2"}},
			wantErr: "",
		},
		{
			name: "backend_proto https on a real backend",
			svc: Service{Name: "kvm", Domains: []string{"kvm.example.com"},
				Proxy: &ProxyConfig{Backend: "192.168.1.171:443", BackendProto: "https"}},
			wantErr: "",
		},
		{
			// hz's own file server speaks plain HTTP; TLS to it would break the site.
			name: "backend_proto https on a static service",
			svc: Service{Name: "docs", Domains: []string{"docs.example.com"},
				Proxy: &ProxyConfig{StaticRoot: "/srv/docs", BackendProto: "https"}},
			wantErr: "proxy.backend_proto",
		},
		{
			name: "public_paths on an internal-only service",
			svc: Service{Name: "index", Domains: []string{"index.example.com"},
				Proxy: &ProxyConfig{Backend: "127.0.0.1:3000", InternalOnly: true,
					PublicPaths: []string{"/api/packages/iodesystems/debian/"}}},
			wantErr: "",
		},
		{
			// On a public service every path is already reachable, so an
			// exemption would silently mean nothing.
			name: "public_paths without internal_only",
			svc: Service{Name: "index", Domains: []string{"index.example.com"},
				Proxy: &ProxyConfig{Backend: "127.0.0.1:3000",
					PublicPaths: []string{"/api/packages/"}}},
			wantErr: "proxy.public_paths",
		},
		{
			name: "public_paths must be paths",
			svc: Service{Name: "index", Domains: []string{"index.example.com"},
				Proxy: &ProxyConfig{Backend: "127.0.0.1:3000", InternalOnly: true,
					PublicPaths: []string{"api/packages"}}},
			wantErr: "proxy.public_paths",
		},
		{
			// A typo must not quietly mean HTTP/1.1: h2c has no negotiation,
			// so the failure would show up as the service being down.
			name: "backend_proto typo",
			svc: Service{Name: "id", Domains: []string{"id.example.com"},
				Proxy: &ProxyConfig{Backend: "127.0.0.1:20005", BackendProto: "http2"}},
			wantErr: "proxy.backend_proto",
		},
		{
			// static and self point at hz's own HTTP/1.1 servers.
			name: "backend_proto on a self service",
			svc: Service{Name: "id", Domains: []string{"id.example.com"},
				Proxy: &ProxyConfig{Self: true, BackendProto: "h2"}},
			wantErr: "proxy.backend_proto",
		},
		{
			name:    "missing name",
			svc:     Service{Name: "", Domains: []string{"app.example.com"}},
			wantErr: "name",
		},
		{
			name:    "missing domain",
			svc:     Service{Name: "app", Domains: nil},
			wantErr: "domain",
		},
		{
			name:    "no zone for domain",
			svc:     Service{Name: "app", Domains: []string{"app.other.io"}},
			wantErr: "domain",
		},
		{
			name:    "valid internal DNS",
			svc:     Service{Name: "app", Domains: []string{"app.example.com"}, InternalDNS: &InternalDNS{IP: "192.168.1.1"}},
			wantErr: "",
		},
		{
			name:    "localhost internal DNS",
			svc:     Service{Name: "app", Domains: []string{"app.example.com"}, InternalDNS: &InternalDNS{IP: "localhost"}},
			wantErr: "",
		},
		{
			name:    "invalid internal DNS IP",
			svc:     Service{Name: "app", Domains: []string{"app.example.com"}, InternalDNS: &InternalDNS{IP: "not-an-ip"}},
			wantErr: "internal_dns.ip",
		},
		{
			name:    "valid proxy backend",
			svc:     Service{Name: "app", Domains: []string{"app.example.com"}, Proxy: &ProxyConfig{Backend: "192.168.1.1:8080"}},
			wantErr: "",
		},
		{
			name:    "invalid proxy backend",
			svc:     Service{Name: "app", Domains: []string{"app.example.com"}, Proxy: &ProxyConfig{Backend: "no-port"}},
			wantErr: "proxy.backend",
		},
		// Wildcard domain validation tests
		{
			name:    "valid wildcard domain",
			svc:     Service{Name: "wildcard", Domains: []string{"*.api.example.com"}},
			wantErr: "",
		},
		{
			name:    "wildcard at root level",
			svc:     Service{Name: "wildcard", Domains: []string{"*.example.com"}},
			wantErr: "",
		},
		{
			name:    "invalid wildcard format - missing dot",
			svc:     Service{Name: "bad", Domains: []string{"*example.com"}},
			wantErr: "domain",
		},
		{
			name:    "invalid wildcard - no domain after",
			svc:     Service{Name: "bad", Domains: []string{"*."}},
			wantErr: "domain",
		},
		{
			name:    "invalid wildcard - single label",
			svc:     Service{Name: "bad", Domains: []string{"*.com"}},
			wantErr: "domain",
		},
		// Static-folder backend validation
		{
			name:    "valid static root",
			svc:     Service{Name: "docs", Domains: []string{"docs.example.com"}, Proxy: &ProxyConfig{StaticRoot: "/var/www/docs"}},
			wantErr: "",
		},
		{
			name:    "static root relative path",
			svc:     Service{Name: "docs", Domains: []string{"docs.example.com"}, Proxy: &ProxyConfig{StaticRoot: "var/www/docs"}},
			wantErr: "proxy.static_root",
		},
		{
			name:    "static root and backend mutually exclusive",
			svc:     Service{Name: "docs", Domains: []string{"docs.example.com"}, Proxy: &ProxyConfig{StaticRoot: "/var/www/docs", Backend: "192.168.1.1:8080"}},
			wantErr: "proxy.static_root",
		},
		{
			name:    "static root with deploy rejected",
			svc:     Service{Name: "docs", Domains: []string{"docs.example.com"}, Proxy: &ProxyConfig{StaticRoot: "/var/www/docs", Deploy: &DeployConfig{NextBackend: "192.168.1.1:8081"}}},
			wantErr: "proxy.static_root",
		},
		{
			name:    "static root filesystem root rejected",
			svc:     Service{Name: "docs", Domains: []string{"docs.example.com"}, Proxy: &ProxyConfig{StaticRoot: "/"}},
			wantErr: "proxy.static_root",
		},
		{
			name:    "static root /etc rejected",
			svc:     Service{Name: "docs", Domains: []string{"docs.example.com"}, Proxy: &ProxyConfig{StaticRoot: "/etc/ssl"}},
			wantErr: "proxy.static_root",
		},
		{
			name:    "spa with static root ok",
			svc:     Service{Name: "docs", Domains: []string{"docs.example.com"}, Proxy: &ProxyConfig{StaticRoot: "/var/www/docs", SPA: true}},
			wantErr: "",
		},
		{
			name:    "spa without static root rejected",
			svc:     Service{Name: "docs", Domains: []string{"docs.example.com"}, Proxy: &ProxyConfig{Backend: "192.168.1.1:80", SPA: true}},
			wantErr: "proxy.spa",
		},
		{
			name:    "domain with control character rejected",
			svc:     Service{Name: "x", Domains: []string{"evil\n  acl.example.com"}},
			wantErr: "domain",
		},
		{
			name:    "self ok",
			svc:     Service{Name: "admin", Domains: []string{"app.example.com"}, Proxy: &ProxyConfig{Self: true}},
			wantErr: "",
		},
		{
			name:    "self with backend rejected",
			svc:     Service{Name: "admin", Domains: []string{"app.example.com"}, Proxy: &ProxyConfig{Self: true, Backend: "192.168.1.1:80"}},
			wantErr: "proxy.self",
		},
		{
			name:    "self with static_root rejected",
			svc:     Service{Name: "admin", Domains: []string{"app.example.com"}, Proxy: &ProxyConfig{Self: true, StaticRoot: "/var/lib/homelab-horizon/web/x"}},
			wantErr: "proxy.self",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := cfg.ValidateService(&tt.svc)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("ValidateService() error = %v, want nil", err)
				}
			} else {
				if err == nil {
					t.Errorf("ValidateService() error = nil, want error containing %s", tt.wantErr)
				} else {
					ve, ok := err.(*ValidationError)
					if !ok || ve.Field != tt.wantErr {
						t.Errorf("ValidateService() error field = %v, want %s", err, tt.wantErr)
					}
				}
			}
		})
	}
}

// A static_root that is a symlink to a system directory must be rejected — the
// literal path looks innocent, so the guard has to resolve symlinks.
func TestValidateService_RejectsSymlinkedSensitiveRoot(t *testing.T) {
	cfg := &Config{Zones: []Zone{{Name: "example.com", ZoneID: "Z1"}}}

	link := filepath.Join(t.TempDir(), "innocent")
	if err := os.Symlink("/etc", link); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}

	svc := Service{Name: "x", Domains: []string{"x.example.com"}, Proxy: &ProxyConfig{StaticRoot: link}}
	err := cfg.ValidateService(&svc)
	ve, ok := err.(*ValidationError)
	if !ok || ve.Field != "proxy.static_root" {
		t.Fatalf("expected proxy.static_root error, got %v", err)
	}
}

func TestValidateZone(t *testing.T) {
	cfg := &Config{}

	tests := []struct {
		name    string
		zone    Zone
		wantErr string
	}{
		{
			name:    "valid zone",
			zone:    Zone{Name: "example.com", ZoneID: "Z1234"},
			wantErr: "",
		},
		{
			name:    "missing name",
			zone:    Zone{Name: "", ZoneID: "Z1234"},
			wantErr: "name",
		},
		{
			name:    "missing zone ID",
			zone:    Zone{Name: "example.com", ZoneID: ""},
			wantErr: "zone_id",
		},
		{
			name:    "SSL enabled without email",
			zone:    Zone{Name: "example.com", ZoneID: "Z1234", SSL: &ZoneSSL{Enabled: true}},
			wantErr: "ssl.email",
		},
		{
			name:    "SSL enabled with email",
			zone:    Zone{Name: "example.com", ZoneID: "Z1234", SSL: &ZoneSSL{Enabled: true, Email: "admin@example.com"}},
			wantErr: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := cfg.ValidateZone(&tt.zone)
			if tt.wantErr == "" {
				if err != nil {
					t.Errorf("ValidateZone() error = %v, want nil", err)
				}
			} else {
				if err == nil {
					t.Errorf("ValidateZone() error = nil, want error containing %s", tt.wantErr)
				} else {
					ve, ok := err.(*ValidationError)
					if !ok || ve.Field != tt.wantErr {
						t.Errorf("ValidateZone() error field = %v, want %s", err, tt.wantErr)
					}
				}
			}
		})
	}
}

func TestAddService(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{{Name: "example.com", ZoneID: "Z1"}},
		Services: []Service{
			{Name: "existing", Domains: []string{"existing.example.com"}},
		},
	}

	err := cfg.AddService(Service{Name: "new", Domains: []string{"new.example.com"}})
	if err != nil {
		t.Errorf("AddService() error = %v", err)
	}
	if len(cfg.Services) != 2 {
		t.Errorf("Expected 2 services, got %d", len(cfg.Services))
	}

	err = cfg.AddService(Service{Name: "existing", Domains: []string{"another.example.com"}})
	if err == nil {
		t.Error("AddService() should fail for duplicate name")
	}

	err = cfg.AddService(Service{Name: "dup-domain", Domains: []string{"existing.example.com"}})
	if err == nil {
		t.Error("AddService() should fail for duplicate domain")
	}
}

func TestRemoveService(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{Name: "svc1", Domains: []string{"svc1.example.com"}},
			{Name: "svc2", Domains: []string{"svc2.example.com"}},
			{Name: "svc3", Domains: []string{"svc3.example.com"}},
		},
	}

	removed := cfg.RemoveService("svc2")
	if !removed {
		t.Error("RemoveService() should return true")
	}
	if len(cfg.Services) != 2 {
		t.Errorf("Expected 2 services, got %d", len(cfg.Services))
	}

	removed = cfg.RemoveService("nonexistent")
	if removed {
		t.Error("RemoveService() should return false for nonexistent")
	}
}

func TestAddZone(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{{Name: "example.com", ZoneID: "Z1"}},
	}

	err := cfg.AddZone(Zone{Name: "other.io", ZoneID: "Z2"})
	if err != nil {
		t.Errorf("AddZone() error = %v", err)
	}
	if len(cfg.Zones) != 2 {
		t.Errorf("Expected 2 zones, got %d", len(cfg.Zones))
	}

	err = cfg.AddZone(Zone{Name: "example.com", ZoneID: "Z3"})
	if err == nil {
		t.Error("AddZone() should fail for duplicate name")
	}
}

func TestRemoveZone(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{
			{Name: "example.com", ZoneID: "Z1"},
			{Name: "other.io", ZoneID: "Z2"},
		},
		Services: []Service{
			{Name: "svc1", Domains: []string{"svc1.example.com"}},
			{Name: "svc2", Domains: []string{"svc2.example.com"}},
			{Name: "svc3", Domains: []string{"svc3.other.io"}},
		},
	}

	removed := cfg.RemoveZone("example.com")
	if !removed {
		t.Error("RemoveZone() should return true")
	}
	if len(cfg.Zones) != 1 {
		t.Errorf("Expected 1 zone, got %d", len(cfg.Zones))
	}
	if len(cfg.Services) != 1 {
		t.Errorf("Expected 1 service remaining, got %d", len(cfg.Services))
	}
	if cfg.Services[0].Name != "svc3" {
		t.Errorf("Expected svc3 to remain, got %s", cfg.Services[0].Name)
	}

	removed = cfg.RemoveZone("nonexistent")
	if removed {
		t.Error("RemoveZone() should return false for nonexistent")
	}
}

func TestGetZone(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{
			{Name: "example.com", ZoneID: "Z1"},
			{Name: "other.io", ZoneID: "Z2"},
		},
	}

	zone := cfg.GetZone("example.com")
	if zone == nil || zone.Name != "example.com" {
		t.Error("GetZone(example.com) failed")
	}

	zone = cfg.GetZone("*.example.com")
	if zone == nil || zone.Name != "example.com" {
		t.Error("GetZone(*.example.com) should strip wildcard")
	}

	zone = cfg.GetZone("nonexistent.net")
	if zone != nil {
		t.Error("GetZone(nonexistent.net) should return nil")
	}
}

func TestGetService(t *testing.T) {
	cfg := &Config{
		Services: []Service{
			{Name: "svc1", Domains: []string{"svc1.example.com"}},
			{Name: "svc2", Domains: []string{"svc2.example.com"}},
		},
	}

	svc := cfg.GetService("svc1")
	if svc == nil || svc.Name != "svc1" {
		t.Error("GetService(svc1) failed")
	}

	svc = cfg.GetService("nonexistent")
	if svc != nil {
		t.Error("GetService(nonexistent) should return nil")
	}
}

func TestExtractIP(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"192.168.1.1:8080", "192.168.1.1"},
		{"192.168.1.1", "192.168.1.1"},
		{"hostname:8080", "hostname"},
		{"hostname", "hostname"},
		{"[::1]:8080", "::1"},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got := extractIP(tt.input)
			if got != tt.want {
				t.Errorf("extractIP(%s) = %s, want %s", tt.input, got, tt.want)
			}
		})
	}
}

func TestServiceJSON_BackwardsCompat(t *testing.T) {
	// Legacy format: "domain": "x"
	legacy := `{"name":"test","domain":"app.example.com"}`
	var svc Service
	if err := json.Unmarshal([]byte(legacy), &svc); err != nil {
		t.Fatalf("Unmarshal legacy format: %v", err)
	}
	if len(svc.Domains) != 1 || svc.Domains[0] != "app.example.com" {
		t.Errorf("Legacy domain not migrated: %v", svc.Domains)
	}

	// New format: "domains": ["x", "y"]
	multi := `{"name":"test","domains":["app.example.com","book.example.com"]}`
	var svc2 Service
	if err := json.Unmarshal([]byte(multi), &svc2); err != nil {
		t.Fatalf("Unmarshal multi format: %v", err)
	}
	if len(svc2.Domains) != 2 {
		t.Errorf("Expected 2 domains, got %d", len(svc2.Domains))
	}

	// Marshal produces "domains" key
	data, err := json.Marshal(svc)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), `"domains"`) {
		t.Errorf("Marshal should use domains key: %s", data)
	}
}

func TestValidationError(t *testing.T) {
	err := &ValidationError{Field: "name", Message: "is required"}
	expected := "name: is required"
	if err.Error() != expected {
		t.Errorf("ValidationError.Error() = %s, want %s", err.Error(), expected)
	}
}

func TestDeriveSSLDomains(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{
			{
				Name:     "example.com",
				ZoneID:   "Z1",
				SubZones: []string{"*", "*.vpn"},
				SSL:      &ZoneSSL{Enabled: true, Email: "admin@example.com"},
				DNSProvider: &DNSProviderConfig{
					Type:       "route53",
					AWSProfile: "default",
				},
			},
			{
				Name:     "nossl.io",
				ZoneID:   "Z2",
				SubZones: []string{"*"},
				SSL:      &ZoneSSL{Enabled: false},
			},
			{
				Name:     "nosub.io",
				ZoneID:   "Z3",
				SubZones: []string{},
				SSL:      &ZoneSSL{Enabled: true, Email: "admin@nosub.io"},
			},
			{
				Name:     "rootonly.io",
				ZoneID:   "Z4",
				SubZones: []string{"", "*"},
				SSL:      &ZoneSSL{Enabled: true, Email: "admin@rootonly.io"},
			},
		},
	}

	domains := cfg.DeriveSSLDomains()

	if len(domains) != 2 {
		t.Fatalf("Expected 2 SSL domain configs, got %d", len(domains))
	}

	if domains[0].Domain != "*.example.com" {
		t.Errorf("Expected primary domain *.example.com, got %s", domains[0].Domain)
	}
	if len(domains[0].ExtraSANs) != 1 || domains[0].ExtraSANs[0] != "*.vpn.example.com" {
		t.Errorf("Expected ExtraSANs [*.vpn.example.com], got %v", domains[0].ExtraSANs)
	}
	if domains[0].Email != "admin@example.com" {
		t.Errorf("Expected email admin@example.com, got %s", domains[0].Email)
	}

	if domains[1].Domain != "rootonly.io" {
		t.Errorf("Expected primary domain rootonly.io, got %s", domains[1].Domain)
	}
	if len(domains[1].ExtraSANs) != 1 || domains[1].ExtraSANs[0] != "*.rootonly.io" {
		t.Errorf("Expected ExtraSANs [*.rootonly.io], got %v", domains[1].ExtraSANs)
	}
}

func TestFilterRedundantDomains(t *testing.T) {
	tests := []struct {
		name   string
		input  []string
		expect []string
	}{
		{
			name:   "no wildcards, no filtering",
			input:  []string{"example.com", "dev.example.com"},
			expect: []string{"example.com", "dev.example.com"},
		},
		{
			name:   "wildcard removes single-level subdomain",
			input:  []string{"*.example.net", "dev.example.net", "kc.example.net"},
			expect: []string{"*.example.net"},
		},
		{
			name:   "wildcard does not remove multi-level subdomain",
			input:  []string{"*.example.net", "app.vpn.example.net"},
			expect: []string{"*.example.net", "app.vpn.example.net"},
		},
		{
			name:   "wildcard does not remove root domain",
			input:  []string{"*.example.com", "example.com"},
			expect: []string{"*.example.com", "example.com"},
		},
		{
			name:   "sub-level wildcard removes its single-level matches",
			input:  []string{"*.vpn.example.com", "admin.vpn.example.com"},
			expect: []string{"*.vpn.example.com"},
		},
		{
			name:   "mixed wildcards and non-redundant",
			input:  []string{"*.example.net", "vpn.example.net", "*.vpn.example.net", "kiosk.vpn.example.net"},
			expect: []string{"*.example.net", "*.vpn.example.net"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := filterRedundantDomains(tt.input)
			if len(got) != len(tt.expect) {
				t.Fatalf("got %v, want %v", got, tt.expect)
			}
			for i := range got {
				if got[i] != tt.expect[i] {
					t.Errorf("got[%d] = %q, want %q", i, got[i], tt.expect[i])
				}
			}
		})
	}
}

func TestDeriveStaticRoot(t *testing.T) {
	base := "/var/lib/homelab-horizon/web"

	t.Run("derives from name", func(t *testing.T) {
		c := &Config{}
		if got := c.DeriveStaticRoot("life"); got != base+"/life" {
			t.Errorf("DeriveStaticRoot(life) = %q, want %q", got, base+"/life")
		}
	})

	t.Run("slugifies spaces and case", func(t *testing.T) {
		c := &Config{}
		if got := c.DeriveStaticRoot("Veliode Beta"); got != base+"/veliode-beta" {
			t.Errorf("got %q, want %q", got, base+"/veliode-beta")
		}
	})

	t.Run("appends -2 on collision with an existing static root", func(t *testing.T) {
		c := &Config{Services: []Service{
			{Name: "other", Proxy: &ProxyConfig{StaticRoot: base + "/life"}},
		}}
		if got := c.DeriveStaticRoot("life"); got != base+"/life-2" {
			t.Errorf("got %q, want %q", got, base+"/life-2")
		}
	})

	t.Run("keeps incrementing past multiple collisions", func(t *testing.T) {
		c := &Config{Services: []Service{
			{Name: "a", Proxy: &ProxyConfig{StaticRoot: base + "/life"}},
			{Name: "b", Proxy: &ProxyConfig{StaticRoot: base + "/life-2"}},
		}}
		if got := c.DeriveStaticRoot("life"); got != base+"/life-3" {
			t.Errorf("got %q, want %q", got, base+"/life-3")
		}
	})

	t.Run("falls back to site for an empty slug", func(t *testing.T) {
		c := &Config{}
		if got := c.DeriveStaticRoot("!!!"); got != base+"/site" {
			t.Errorf("got %q, want %q", got, base+"/site")
		}
	})
}

// The TTL on published records is half of how long a client keeps dialling a
// WAN address that has moved — the other half is how long hz takes to notice.
// A roaming VPN client pays the sum, so this default is load-bearing rather
// than cosmetic.
func TestDeriveRoute53RecordsTTL(t *testing.T) {
	cfg := &Config{
		Zones: []Zone{{Name: "example.com", ZoneID: "Z1", DNSProvider: &DNSProviderConfig{Type: DNSProviderRoute53, AWSProfile: "p"}}},
		Services: []Service{
			{
				Name:        "vpn",
				Domains:     []string{"vpn.example.com"},
				ExternalDNS: &ExternalDNS{IP: "5.6.7.8"},
			},
			{
				Name:        "slow",
				Domains:     []string{"slow.example.com"},
				ExternalDNS: &ExternalDNS{IP: "5.6.7.8", TTL: 3600},
			},
		},
	}

	got := map[string]int{}
	for _, r := range cfg.DeriveRoute53Records() {
		got[r.Name] = r.TTL
	}

	if got["vpn.example.com"] != route53.DefaultTTL {
		t.Errorf("default TTL = %d, want %d", got["vpn.example.com"], route53.DefaultTTL)
	}
	if got["slow.example.com"] != 3600 {
		t.Errorf("explicit TTL = %d, want 3600 (a service's own choice must win)", got["slow.example.com"])
	}
}

// hz's own state directory and the system program directories are refused as
// a static root; the managed web roots under the state directory are not.
func TestStaticRootRefusesHzStateAndSystemPrograms(t *testing.T) {
	for root, refused := range map[string]bool{
		"/var/lib/homelab-horizon":                true,
		"/var/lib/homelab-horizon/acme":           true,
		"/var/lib/homelab-horizon/web":            true, // every site at once, and swap would replace it
		"/var/lib/homelab-horizon/web/docs":       false,
		"/var/lib/homelab-horizon/web/a/../../db": true, // cleaned before it is judged
		"/usr/local/bin/site":                     true,
		"/lib/x":                                  true,
		"/srv/docs":                               false,
		"/var/www/docs":                           false,
	} {
		err := ValidateStaticRoot(&ProxyConfig{StaticRoot: root})
		if (err != nil) != refused {
			t.Errorf("%s: err = %v, want refused=%v", root, err, refused)
		}
	}
}
