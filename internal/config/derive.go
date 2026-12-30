package config

import (
	"github.com/iodesystems/homelab-horizon/internal/dnsmasq"

	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/haproxy"
	"github.com/iodesystems/homelab-horizon/internal/letsencrypt"
	"github.com/iodesystems/homelab-horizon/internal/route53"
)

// DefaultPublicIPMaxAge is the staleness threshold used when PublicIPMaxAge
// is 0 (unset). Cached IPs older than this are not published.
const DefaultPublicIPMaxAge = 3600 // 1 hour

// GetZoneForDomain finds the zone that a domain belongs to
// Returns nil if no matching zone is found
// Supports wildcard domains (e.g., "*.api.example.com" matches zone "example.com")
func (c *Config) GetZoneForDomain(domain string) *Zone {
	// Strip wildcard prefix for zone lookup
	checkDomain := strings.TrimPrefix(domain, "*.")

	for i := range c.Zones {
		zoneName := c.Zones[i].Name
		// Domain must be a subdomain of the zone or equal to it
		if checkDomain == zoneName || strings.HasSuffix(checkDomain, "."+zoneName) {
			return &c.Zones[i]
		}
	}
	return nil
}

// EffectivePublicIP returns the IP currently representing this host:
// PublicIPOverride if set, otherwise the cached PublicIP (which may be stale —
// callers that publish to DNS should check IsPublicIPStale first).
func (c *Config) EffectivePublicIP() string {
	if c.PublicIPOverride != "" {
		return c.PublicIPOverride
	}
	return c.PublicIP
}

// EffectivePublicIPMaxAge returns the configured staleness threshold,
// substituting DefaultPublicIPMaxAge when unset.
func (c *Config) EffectivePublicIPMaxAge() int {
	if c.PublicIPMaxAge > 0 {
		return c.PublicIPMaxAge
	}
	return DefaultPublicIPMaxAge
}

// IsPublicIPStale reports whether the cached PublicIP is too old to trust.
// Always false when an override is set; always true when the cache is empty
// or has never been checked.
func (c *Config) IsPublicIPStale() bool {
	if c.PublicIPOverride != "" {
		return false
	}
	if c.PublicIP == "" || c.PublicIPLastChecked == 0 {
		return true
	}
	return time.Now().Unix()-c.PublicIPLastChecked > int64(c.EffectivePublicIPMaxAge())
}

// GetPublicIPForService returns the first public IP for a service (for display/backward compat).
// May return a stale value — use PublishablePublicIPs for the DNS publish path.
func (c *Config) GetPublicIPForService(svc *Service) string {
	ips := c.GetPublicIPsForService(svc)
	if len(ips) > 0 {
		return ips[0]
	}
	return ""
}

// GetPublicIPsForService returns all public IPs known for a service, for
// *display* purposes. Returns the service's explicit ExternalDNS.IPs if set,
// otherwise falls back to the host's effective public IP (which may be stale).
// For the DNS publish path use PublishablePublicIPs instead.
func (c *Config) GetPublicIPsForService(svc *Service) []string {
	if svc.ExternalDNS == nil {
		return nil
	}
	if ips := svc.ExternalDNS.GetIPs(); len(ips) > 0 {
		return ips
	}
	if ip := c.EffectivePublicIP(); ip != "" {
		return []string{ip}
	}
	return nil
}

// PublishablePublicIPs is the publish-path counterpart to
// GetPublicIPsForService. It returns IPs safe to write to DNS:
//   - Service-explicit ExternalDNS.IPs are returned verbatim.
//   - The host's public IP is returned only when it is *not* stale.
//
// Returning nil here means "don't publish" — callers must handle this rather
// than coerce to an empty record.
func (c *Config) PublishablePublicIPs(svc *Service) []string {
	if svc.ExternalDNS == nil {
		return nil
	}
	if ips := svc.ExternalDNS.GetIPs(); len(ips) > 0 {
		return ips
	}
	if c.IsPublicIPStale() {
		return nil
	}
	if ip := c.EffectivePublicIP(); ip != "" {
		return []string{ip}
	}
	return nil
}

// DeriveDNSMappings generates dnsmasq address mappings from services
// Maps domain -> internal IP from InternalDNS config
// Replaces localhost/127.0.0.1 with LocalInterface IP since dnsmasq requires an IP address
func (c *Config) DeriveDNSMappings() map[string]string {
	mappings := c.deriveServiceDNSMappings()

	// Operator records last, so they win. A local record that shadows a
	// derived one is the override case this feature exists for; hz surfaces
	// the shadowing rather than refusing it (see LocalDNSConflicts).
	for _, r := range c.LocalDNSRecords {
		resolved, err := c.ResolveLocalDNSRecord(r)
		if err != nil {
			slog.Warn("skipping invalid local DNS record", "name", resolved.Name, "ip", r.IP, "err", err)
			continue
		}
		mappings[resolved.Name] = resolved.IP
	}

	return mappings
}

// deriveServiceDNSMappings is the service-derived half, before operator
// records are layered on.
//
// Separate because LocalDNSConflicts has to compare against what a service
// WOULD resolve to: asking the merged map is asking after the override has
// already won, which reports no conflicts, ever.
func (c *Config) deriveServiceDNSMappings() map[string]string {
	mappings := make(map[string]string)
	for name, d := range c.deriveServiceDNS() {
		mappings[name] = d.IP
	}
	return mappings
}

// DerivedDNSName is one name a service makes hz answer, and the service it
// comes from — the one that wins when several services claim the name.
type DerivedDNSName struct {
	IP      string
	Service string
}

// deriveServiceDNS is deriveServiceDNSMappings with the owning service kept.
// The one loop: the address and its owner cannot disagree.
func (c *Config) deriveServiceDNS() map[string]DerivedDNSName {
	mappings := make(map[string]DerivedDNSName)
	for _, svc := range c.Services {
		if svc.InternalDNS == nil || svc.InternalDNS.IP == "" {
			continue
		}
		// A host reference resolves to the declared address before anything
		// else looks at it; an unresolvable one drops the mapping rather than
		// publishing "@nas" as a dnsmasq answer.
		ip := c.resolveRefOrDrop(svc.InternalDNS.IP, HostRefKindInternalDNS, svc.Name)
		if ip == "" {
			continue
		}
		// Replace localhost with LocalInterface IP - dnsmasq requires an IP address.
		//
		// This rewrite is a SELF-REFERENCE spelled as a magic string, and it
		// predates references by years. "@self" is the same resolution named
		// out loud (and it happens above, in the resolve step), so a record
		// written that way arrives here already an address. The two spellings
		// are kept because every config written before references uses this
		// one, and rewriting them would change files nobody asked to change.
		// Publishing a loopback address into dnsmasq would broadcast it LAN-wide,
		// making every client resolve the domain to its own 127.0.0.1. If we can't
		// resolve a real interface IP, skip the mapping rather than leak loopback.
		if ip == "localhost" || ip == "127.0.0.1" {
			if c.LocalInterface == "" {
				slog.Warn("skipping loopback DNS mapping: local_interface unset",
					"service", svc.Name, "domains", svc.Domains)
				continue
			}
			ip = c.LocalInterface
		}
		for _, domain := range svc.Domains {
			mappings[domain] = DerivedDNSName{IP: ip, Service: svc.Name}
		}
	}
	return mappings
}

// DeriveWildcardDNSNames returns the local record names that should answer for
// their subdomains too.
//
// Separate from the mapping set because the two need different dnsmasq
// directives, and the mapping set is a plain name→IP map shared with callers
// that do not care about the distinction.
func (c *Config) DeriveWildcardDNSNames() map[string]bool {
	out := map[string]bool{}
	for _, r := range c.LocalDNSRecords {
		resolved, err := c.ResolveLocalDNSRecord(r)
		if r.Wildcard && err == nil {
			out[resolved.Name] = true
		}
	}
	return out
}

// HAProxyErrorsDir returns the directory where HAProxy's error files live:
// the default errors/503.http that haproxy.RenderError503 produces, and one
// <service>_503.http per service with a maintenance page.
//
// Exported because the agent's desired state has to name the same directory
// hz writes into — it is the directory the payload CLAIMS, and a claim
// computed from a second definition of "where the error pages go" would prune
// the wrong place.
func (c *Config) HAProxyErrorsDir() string {
	if c.HAProxyConfigPath != "" {
		return filepath.Join(filepath.Dir(c.HAProxyConfigPath), "errors")
	}
	return "/etc/haproxy/errors"
}

// MFAJailACLPath is the file HAProxy reads MFA-jailed source IPs from. Lives
// beside haproxy.cfg so it's covered by whatever backs that directory up.
func (c *Config) MFAJailACLPath() string {
	if c.HAProxyConfigPath != "" {
		return filepath.Join(filepath.Dir(c.HAProxyConfigPath), "mfa-jailed.lst")
	}
	return "/etc/haproxy/mfa-jailed.lst"
}

// HAProxyJailPorts returns HAProxy's bind ports, which MFA-jailed peers are
// allowed to reach so the L7 jail rules can decide portal-vs-deny. Empty when
// HAProxy is disabled — then the jail is L3-only and the portal is reachable
// only on hz's own port.
func (c *Config) HAProxyJailPorts() []string {
	if !c.HAProxyEnabled {
		return nil
	}
	var ports []string
	for _, p := range []int{c.HAProxyHTTPPort, c.HAProxyHTTPSPort} {
		if p > 0 {
			ports = append(ports, strconv.Itoa(p))
		}
	}
	return ports
}

// JailedPeerIPs returns the WG addresses of every currently MFA-jailed peer,
// which is what both the HAProxy ACL file and the WG-INPUT chain key off.
func (c *Config) JailedPeerIPs() []string {
	jailed := c.GetJailedPeers()
	if len(jailed) == 0 {
		return nil
	}
	ips := make([]string, 0, len(jailed))
	for _, p := range c.WGPeers {
		if !jailed[p.Name] {
			continue
		}
		if ip := firstPeerIP(p.AllowedIPs); ip != "" {
			ips = append(ips, ip)
		}
	}
	return ips
}

// firstPeerIP pulls a peer's /32 address out of its AllowedIPs list.
func firstPeerIP(allowedIPs string) string {
	for _, part := range strings.Split(allowedIPs, ",") {
		part = strings.TrimSpace(part)
		if strings.HasSuffix(part, "/32") {
			return strings.TrimSuffix(part, "/32")
		}
	}
	return ""
}

// DeriveHAProxyBackends generates HAProxy backends from services with Proxy config
func (c *Config) DeriveHAProxyBackends() []haproxy.Backend {
	var backends []haproxy.Backend
	for _, svc := range c.Services {
		if svc.Proxy == nil {
			continue
		}

		// A service routes either to an upstream host:port (Backend) or, for a
		// static-folder service, to hz's own loopback static listener. Validation
		// guarantees these are mutually exclusive.
		static := svc.Proxy.StaticRoot != ""
		self := svc.Proxy.Self
		// Resolved here, once, so haproxy.cfg carries a literal address — the
		// same point every other renderer resolves at.
		server := c.ServiceBackend(&svc)
		switch {
		case static:
			server = c.StaticServeAddr()
		case self:
			server = c.SelfBackendAddr()
		}
		if server == "" {
			continue
		}

		b := haproxy.Backend{
			Name:          svc.Name,
			DomainMatches: svc.Domains,
			Server:        server,
			InternalOnly:  svc.Proxy.InternalOnly,
			// A service that routes to hz's own UI — proxy.self, or a plain
			// proxy to hz's listener (RoutesToHZ) — is where the MFA portal
			// lives, so it's the one host an MFA-jailed VPN peer is allowed
			// through HAProxy to reach.
			MFAPortal: c.RoutesToHZ(&svc),
			// Per-service threshold; zero falls back to the gateway default.
			RateLimitRequests: svc.Proxy.RateLimitRequests,
		}
		if svc.Proxy.HealthCheck != nil && svc.Proxy.HealthCheck.Path != "" {
			b.HTTPCheck = true
			b.CheckPath = svc.Proxy.HealthCheck.Path
		}

		// Blue-green deploy: override server with current/next slots.
		// Not applicable to static or self services (validation rejects the combo).
		if !static && !self && svc.Proxy.Deploy != nil {
			b.Deploy = true
			b.HTTPCheck = true
			deploy := c.ResolvedDeploy(&svc)
			b.DeployBalance = deploy.Balance
			b.CurrentServer = deploy.CurrentServer(server)
			b.NextServer = deploy.InactiveServer(server)
		}

		// Custom 503 maintenance page
		if svc.Proxy.MaintenancePage != "" {
			b.ErrorFile503 = filepath.Join(c.HAProxyErrorsDir(), MaintenancePageName(svc.Name))
		}

		// Protocol to the backend (h2c for gRPC services).
		b.Proto = svc.Proxy.BackendProto
		b.PublicPaths = svc.Proxy.PublicPaths

		// Per-backend timeout overrides
		if svc.Proxy.Timeouts != nil {
			b.TimeoutConnect = svc.Proxy.Timeouts.ConnectSeconds
			b.TimeoutServer = svc.Proxy.Timeouts.ServerSeconds
			b.TimeoutTunnel = svc.Proxy.Timeouts.TunnelSeconds
		}

		// Metrics endpoint: deny it from non-local sources at the edge (the
		// public domain path stays closed; Prometheus scrapes the backend
		// directly over the internal network). Default path /metrics.
		if svc.Integrations != nil && svc.Integrations.Metrics != nil && !svc.Integrations.Metrics.Disabled {
			b.MetricsPath = svc.Integrations.Metrics.MetricsPath()
		}

		backends = append(backends, b)
	}
	return backends
}

// MaintenancePageSuffix is what every per-service maintenance page's file name
// ends in, and MaintenancePagePattern is the same fact as a file-name glob —
// which is the form the agent's directory claim takes
// (internal/agent.Directory).
//
// One fact, two spellings derived from it, because they have to agree: the
// writer below prunes by suffix and the agent prunes by claim, and a
// maintenance page the claim did not cover would simply never be removed on a
// box hz no longer writes to.
const (
	MaintenancePageSuffix  = "_503.http"
	MaintenancePagePattern = "*" + MaintenancePageSuffix
)

// MaintenancePageName is the file name for one service's maintenance page.
func MaintenancePageName(service string) string {
	return haproxy.SanitizeName(service) + MaintenancePageSuffix
}

// MaintenancePage is one per-service 503 page: the file name it goes in,
// inside the HAProxy errors directory, and the bytes that go in it.
type MaintenancePage struct {
	Name     string
	Contents string
}

// MaintenancePages renders every per-service maintenance page.
//
// PURE — it is the render half, split out so hz's writer and the agent's
// desired state are built from one renderer rather than two that agree today
// (the same discipline as haproxy.GenerateConfig, and the reason
// buildAgentDesired goes through accessors).
func (c *Config) MaintenancePages() []MaintenancePage {
	var out []MaintenancePage
	for _, svc := range c.Services {
		if svc.Proxy == nil || svc.Proxy.MaintenancePage == "" {
			continue
		}
		out = append(out, MaintenancePage{
			Name: MaintenancePageName(svc.Name),
			Contents: "HTTP/1.0 503 Service Unavailable\r\nCache-Control: no-cache\r\n" +
				"Connection: close\r\nContent-Type: text/html\r\n\r\n" + svc.Proxy.MaintenancePage,
		})
	}
	return out
}

// WriteMaintenancePageFiles writes per-service 503.http error files for any service
// with MaintenancePage set, and removes stale files for services where it was cleared.
//
// THE PRUNE IS WHY THE AGENT NEEDED A DIRECTORY CONCEPT. A list of files that
// should exist cannot express "and nothing else with this shape", so moving
// this function to the agent needed something agent.File does not model.
// It is served now as a claim on this
// directory; this writer stays until hz stops writing files at all (item 12
// step 5), and both work from MaintenancePages above.
func (c *Config) WriteMaintenancePageFiles() error {
	errorsDir := c.HAProxyErrorsDir()
	if err := os.MkdirAll(errorsDir, 0755); err != nil {
		return err
	}

	// Collect active filenames and write them
	active := make(map[string]bool)
	for _, page := range c.MaintenancePages() {
		active[page.Name] = true
		if err := os.WriteFile(filepath.Join(errorsDir, page.Name), []byte(page.Contents), 0644); err != nil {
			return err
		}
	}

	// Remove stale files (previously written, now cleared)
	entries, err := os.ReadDir(errorsDir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), MaintenancePageSuffix) && !active[e.Name()] {
			_ = os.Remove(filepath.Join(errorsDir, e.Name()))
		}
	}
	return nil
}

// DeriveRoute53Records generates Route53 A records from services with ExternalDNS config.
// Services with multiple IPs produce multiple records per domain (round-robin DNS).
func (c *Config) DeriveRoute53Records() []route53.Record {
	records, _ := c.DeriveRoute53Plan()
	return records
}

// ExternalDNSSkip is a service domain with external_dns that this hz's own
// external-DNS sync does not write, and why. It is a statement, not a silence:
// the caller reports every one.
type ExternalDNSSkip struct {
	Service string
	Name    string
	// Delegated is true when this is a nested hz and the name is one it hands
	// to its parent (ParentDNSAsks): the parent publishes it, so not writing
	// it here is correct, not a failure.
	Delegated bool
	Reason    string
}

// DeriveRoute53Plan is DeriveRoute53Records plus the names it leaves out on
// purpose. A name is left out when
//   - this hz is nested and asks its parent to publish the name (no zone here
//     with a dns_provider holds it), or
//   - its zone here has no dns_provider, so nothing here can publish it.
//
// The second used to be attempted anyway: an AWS CLI call with no hosted zone,
// which failed every cycle as "DNS sync failed ... failed to update record: "
// on a child whose name its parent was already publishing (2026-10-08).
func (c *Config) DeriveRoute53Plan() (records []route53.Record, skipped []ExternalDNSSkip) {
	for _, svc := range c.Services {
		if svc.ExternalDNS == nil {
			continue
		}

		publicIPs := c.PublishablePublicIPs(&svc)
		if len(publicIPs) == 0 {
			continue // No publishable public IP (missing or stale)
		}

		ttl := svc.ExternalDNS.TTL
		if ttl <= 0 {
			ttl = route53.DefaultTTL
		}

		for _, domain := range svc.Domains {
			if c.Upstream != nil && !c.selfPublishes(domain) {
				if ui := c.Upstream.UIName(); ui != "" && strings.EqualFold(strings.TrimSuffix(domain, "."), ui) {
					skipped = append(skipped, ExternalDNSSkip{Service: svc.Name, Name: domain,
						Reason: "this is this hz's VPN-only UI name: it is neither published here nor asked of the parent; remove external_dns from service " + svc.Name})
					continue
				}
				skipped = append(skipped, ExternalDNSSkip{Service: svc.Name, Name: domain, Delegated: true,
					Reason: "nested hz: no zone here with a DNS provider holds this name, so it is asked of the parent, which publishes it"})
				continue
			}
			zone := c.GetZoneForDomain(domain)
			if zone == nil {
				continue // No zone configured for this domain
			}
			// Only a zone's dns_provider writes it. A zone_id alone was the
			// legacy shape the AWS CLI wrote with ambient credentials; that
			// path is gone (2026-10-30), so hz needs no aws binary, and the
			// shape is reported here, never attempted.
			provider := zone.GetDNSProvider()
			if provider == nil {
				skipped = append(skipped, ExternalDNSSkip{Service: svc.Name, Name: domain,
					Reason: fmt.Sprintf("zone %s has no dns_provider, so nothing here publishes %s; add a provider to the zone or remove external_dns from service %s", zone.Name, domain, svc.Name)})
				continue
			}
			awsProfile := provider.AWSProfile
			for _, ip := range publicIPs {
				records = append(records, route53.Record{
					Name:       domain,
					Type:       "A",
					Value:      ip,
					TTL:        ttl,
					ZoneID:     zone.ZoneID,
					ZoneName:   zone.Name,
					AWSProfile: awsProfile,
				})
			}
		}
	}
	return records, skipped
}

// selfPublishes reports whether a zone here with a DNS provider holds name, so
// this hz publishes it itself. Its complement is exactly what a nested hz asks
// its parent for (ParentDNSAsks); both read this one predicate so they cannot
// disagree about who publishes a name.
func (c *Config) selfPublishes(name string) bool {
	n := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
	z := c.owningZone(strings.TrimPrefix(n, "*."))
	return z != nil && z.GetDNSProvider() != nil
}

// filterRedundantDomains removes non-wildcard domains that are already covered
// by a wildcard in the same list. A wildcard *.X covers any single-level
// subdomain of X, so "dev.example.com" is redundant if "*.example.com" is
// present. Let's Encrypt rejects such requests as malformed.
func filterRedundantDomains(domains []string) []string {
	// Collect all wildcard suffixes: "*.example.com" → ".example.com"
	wildcardSuffixes := make(map[string]bool)
	for _, d := range domains {
		if strings.HasPrefix(d, "*.") {
			wildcardSuffixes[d[1:]] = true // ".example.com"
		}
	}
	if len(wildcardSuffixes) == 0 {
		return domains
	}

	var filtered []string
	for _, d := range domains {
		if strings.HasPrefix(d, "*.") {
			// Keep all wildcards
			filtered = append(filtered, d)
			continue
		}
		// Check if this domain is a single-level match for any wildcard
		dotIdx := strings.Index(d, ".")
		if dotIdx > 0 {
			suffix := d[dotIdx:] // ".example.com"
			if wildcardSuffixes[suffix] {
				// Redundant — skip it
				continue
			}
		}
		filtered = append(filtered, d)
	}
	return filtered
}

// DeriveSSLDomains generates SSL domains from zones with SSL enabled
// Only requests certificates for domains explicitly specified in SubZones.
// SubZones specify which domains to include:
//   - "" (empty string) = root domain (e.g., "example.com")
//   - "*" = root wildcard (e.g., "*.example.com")
//   - "api" = subdomain (e.g., "api.example.com")
//   - "*.vpn" = wildcard subdomain (e.g., "*.vpn.example.com")
//
// The first SubZone becomes the primary domain, the rest are extra SANs.
// If SubZones is empty, no certificate is requested for that zone.
func (c *Config) DeriveSSLDomains() []letsencrypt.DomainConfig {
	var domains []letsencrypt.DomainConfig
	for i := range c.Zones {
		if d, ok := zoneSSLDomain(&c.Zones[i]); ok {
			domains = append(domains, d)
		}
	}
	return domains
}

// ZoneSSLDomain is the certificate request the renewal sweep makes for one
// zone, by name. ok is false for an unknown zone, one without SSL, or one
// whose sub_zones name nothing.
func (c *Config) ZoneSSLDomain(name string) (letsencrypt.DomainConfig, bool) {
	zone := c.GetZone(name)
	if zone == nil {
		return letsencrypt.DomainConfig{}, false
	}
	return zoneSSLDomain(zone)
}

// zoneSSLDomain is one zone's certificate request (see DeriveSSLDomains).
func zoneSSLDomain(zone *Zone) (letsencrypt.DomainConfig, bool) {
	if zone.SSL == nil || !zone.SSL.Enabled {
		return letsencrypt.DomainConfig{}, false
	}

	// Skip if no SubZones specified - only request what's explicitly configured
	if len(zone.SubZones) == 0 {
		return letsencrypt.DomainConfig{}, false
	}

	// Build domain list from sub-zones
	// Empty string "" means root domain, "*" means root wildcard, otherwise append to zone name
	var allDomains []string
	for _, subZone := range zone.SubZones {
		switch subZone {
		case "":
			allDomains = append(allDomains, zone.Name)
		case "*":
			allDomains = append(allDomains, "*."+zone.Name)
		default:
			allDomains = append(allDomains, subZone+"."+zone.Name)
		}
	}

	// Filter out non-wildcard domains that are redundant with a wildcard
	// in the same request. E.g., if *.example.net is present, remove
	// dev.example.net — Let's Encrypt rejects this as malformed.
	allDomains = filterRedundantDomains(allDomains)

	if len(allDomains) == 0 {
		return letsencrypt.DomainConfig{}, false
	}

	// First domain is primary, rest are extra SANs
	primaryDomain := allDomains[0]
	var extraSANs []string
	if len(allDomains) > 1 {
		extraSANs = allDomains[1:]
	}

	// Build DNS provider config for letsencrypt (zone id filled in from
	// the zone when the provider leaves it empty).
	dnsProvider := zoneLEProvider(zone)

	return letsencrypt.DomainConfig{
		Domain:      primaryDomain,
		ExtraSANs:   extraSANs,
		Email:       zone.SSL.Email,
		DNSProvider: dnsProvider,
	}, true
}

// HostPortEntry represents a single port reservation on a host
type HostPortEntry struct {
	Port    string `json:"port"`
	Proto   string `json:"proto"` // "tcp" or "udp"
	Service string `json:"service"`
	Domain  string `json:"domain,omitempty"`
	// Forward marks a reservation made by a layer-4 port forward (the public
	// port on the gateway, or the backend it points at).
	Forward bool `json:"forward,omitempty"`
	// Project is the owning service's Project, copied in at derive time — the
	// map is rebuilt on every read, so this is a view, never a stored second
	// answer. "" for infra (haproxy, wireguard, dnsmasq, hz) and for a service
	// with no project. Allocation ignores it.
	Project string `json:"project,omitempty"`
}

// HostPortMap represents all port reservations grouped by host IP
type HostPortMap struct {
	Hosts map[string][]HostPortEntry `json:"hosts"`
}

// DeriveHostPortMap builds a map of host -> reserved ports from the full config.
// Includes service proxy backends, HAProxy listen ports, WireGuard, dnsmasq, and the admin server.
func (c *Config) DeriveHostPortMap() HostPortMap {
	m := make(map[string][]HostPortEntry)
	gateway := c.GetWGGatewayIP()
	if gateway == "" {
		gateway = "server"
	}

	// Service proxy backends
	for _, svc := range c.Services {
		if svc.Proxy == nil || svc.Proxy.Backend == "" {
			continue
		}
		host, port, err := net.SplitHostPort(c.ServiceBackend(&svc))
		if err != nil {
			continue
		}
		// Normalize localhost to gateway
		if host == "localhost" || host == "127.0.0.1" {
			if c.LocalInterface != "" {
				host = c.LocalInterface
			} else {
				host = gateway
			}
		}
		m[host] = append(m[host], HostPortEntry{
			Port:    port,
			Proto:   "tcp",
			Service: svc.Name,
			Domain:  svc.PrimaryDomain(),
			Project: svc.Project,
		})

		// Blue-green deploy reserves a second "next" backend port for the
		// standby release — it's in use even when the service points at the
		// active one, so allocation must not hand it out.
		if svc.Proxy.Deploy != nil && svc.Proxy.Deploy.NextBackend != "" {
			if nh, np, err := net.SplitHostPort(c.ServiceNextBackend(&svc)); err == nil {
				if nh == "localhost" || nh == "127.0.0.1" {
					if c.LocalInterface != "" {
						nh = c.LocalInterface
					} else {
						nh = gateway
					}
				}
				m[nh] = append(m[nh], HostPortEntry{
					Port:    np,
					Proto:   "tcp",
					Service: svc.Name + " (deploy-next)",
					Domain:  svc.PrimaryDomain(),
					Project: svc.Project,
				})
			}
		}
	}

	// Layer-4 forwards reserve two ports: the public one on the gateway and the
	// one they point at on the backend. Keyed like a localhost backend, by the
	// gateway's LAN address, because that is the address the router forwards
	// to and the one an operator asks `hz ports list --host` about.
	for _, svc := range c.Services {
		for _, f := range svc.Forwards {
			gw := c.LocalInterface
			if gw == "" {
				gw = gateway
			}
			m[gw] = append(m[gw], HostPortEntry{
				Port:    strconv.Itoa(f.Port),
				Proto:   f.Proto,
				Service: svc.Name + " (forward)",
				Domain:  svc.PrimaryDomain(),
				Forward: true,
				Project: svc.Project,
			})
			// The gateway half above is reserved whatever the backend says; only
			// the target half needs an address, so only it resolves.
			if bh, bp, err := net.SplitHostPort(c.resolveRefOrDrop(f.Backend, HostRefKindForward, svc.Name)); err == nil {
				m[bh] = append(m[bh], HostPortEntry{
					Port:    bp,
					Proto:   f.Proto,
					Service: svc.Name + " (forward target)",
					Domain:  svc.PrimaryDomain(),
					Forward: true,
					Project: svc.Project,
				})
			}
		}
	}

	// HAProxy listen ports (on gateway)
	if c.HAProxyEnabled {
		httpPort := c.HAProxyHTTPPort
		if httpPort == 0 {
			httpPort = 80
		}
		httpsPort := c.HAProxyHTTPSPort
		if httpsPort == 0 {
			httpsPort = 443
		}
		m[gateway] = append(m[gateway], HostPortEntry{
			Port:    fmt.Sprintf("%d", httpPort),
			Proto:   "tcp",
			Service: "haproxy",
		})
		m[gateway] = append(m[gateway], HostPortEntry{
			Port:    fmt.Sprintf("%d", httpsPort),
			Proto:   "tcp",
			Service: "haproxy-tls",
		})
	}

	// WireGuard port (from ServerEndpoint)
	if c.ServerEndpoint != "" {
		if _, port, err := net.SplitHostPort(c.ServerEndpoint); err == nil {
			m[gateway] = append(m[gateway], HostPortEntry{
				Port:    port,
				Proto:   "udp",
				Service: "wireguard",
			})
		}
	}

	// dnsmasq
	if c.DNSMasqEnabled {
		m[gateway] = append(m[gateway], HostPortEntry{
			Port:    "53",
			Proto:   "udp",
			Service: "dnsmasq",
		})
	}

	// Admin server
	if c.ListenAddr != "" {
		if _, port, err := net.SplitHostPort(c.ListenAddr); err == nil {
			m[gateway] = append(m[gateway], HostPortEntry{
				Port:    port,
				Proto:   "tcp",
				Service: "homelab-horizon",
			})
		}
	}

	// Declared hosts — ensure they appear in the map even if no service routes
	// to them, so the topology view (and exporter "*" expansion) sees them.
	for _, h := range c.Hosts {
		if h.IP == "" {
			continue
		}
		if _, ok := m[h.IP]; !ok {
			m[h.IP] = nil
		}
	}

	return HostPortMap{Hosts: m}
}

// DeriveKnownHostIPs returns the sorted, unique set of host IPs hz knows about —
// every key of the derived host/port map (service backends, gateway, declared
// hosts). This is the population an exporter's Hosts:["*"] expands over.
func (c *Config) DeriveKnownHostIPs() []string {
	m := c.DeriveHostPortMap()
	out := make([]string, 0, len(m.Hosts))
	for ip := range m.Hosts {
		out = append(out, ip)
	}
	sort.Strings(out)
	return out
}

// scrapeExcluder returns a predicate reporting whether a host IP is excluded
// from Prometheus scraping by ScrapeExclusions. Each exclusion is a bare IP or a
// CIDR; malformed entries are ignored. Known hosts stay in DeriveKnownHostIPs
// (so the UI can still list + un-exclude them) — exclusion only drops the target
// at emit time, keeping it out of the served scrape config.
func (c *Config) scrapeExcluder() func(string) bool {
	if len(c.ScrapeExclusions) == 0 {
		return func(string) bool { return false }
	}
	exact := map[string]bool{}
	var nets []*net.IPNet
	for _, e := range c.ScrapeExclusions {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if strings.Contains(e, "/") {
			if _, n, err := net.ParseCIDR(e); err == nil {
				nets = append(nets, n)
			}
			continue
		}
		// An exclusion names a machine, so "@nas" is the natural way to write
		// one: it keeps excluding the same box after the box moves. A CIDR is
		// a range rather than a host and takes no reference.
		if e = c.resolveRefOrDrop(e, HostRefKindScrapeExclusion, ""); e == "" {
			continue
		}
		exact[e] = true
	}
	return func(ip string) bool {
		if exact[ip] {
			return true
		}
		if len(nets) > 0 {
			if p := net.ParseIP(ip); p != nil {
				for _, n := range nets {
					if n.Contains(p) {
						return true
					}
				}
			}
		}
		return false
	}
}

// ExporterTarget is one expanded exporter endpoint. Path is the primary/first
// candidate; Paths is the full ordered candidate set (>1 for multi-path rules,
// which hz probes to pick the live path per target). Servers that resolve a live
// path override Path with it.
type ExporterTarget struct {
	Job     string
	Address string // host:port
	Path    string
	Paths   []string
	Bearer  string
	Labels  map[string]string // static + per-host declared labels (job/instance are set by Prometheus)
}

// metricsOptedIn reports whether a service already has per-service Prometheus
// metrics enabled, so a service-mode exporter rule can skip it (no duplicate job).
func (s *Service) metricsOptedIn() bool {
	return s.Integrations != nil && s.Integrations.Metrics != nil && !s.Integrations.Metrics.Disabled
}

// NodeExporterJob is the job name hz uses for the synthesized node-exporter
// scrape. Fixed so dashboards and recording rules can rely on it.
const NodeExporterJob = "node"

// DefaultNodeExporterPort is prometheus-node-exporter's listening port.
const DefaultNodeExporterPort = 9100

// EffectiveExporters returns the declared exporters plus the ones hz
// synthesizes for software it manages or detects.
//
// node-exporter is expressed as an ordinary port-mode exporter over every
// known host rather than as a special case, so it inherits the whole existing
// pipeline: host expansion, scrape exclusions, dedup, probing, and the served
// scrape.yaml / targets.json. "Merged into the scrape endpoint" is then a
// property of the data, not a second code path that can drift from the first.
//
// An explicitly declared job of the same name wins — an operator who has
// written their own node job meant it.
func (c *Config) EffectiveExporters() []Exporter {
	if !c.NodeExporterEnabled {
		return c.Exporters
	}
	for _, e := range c.Exporters {
		if e.Job == NodeExporterJob {
			return c.Exporters
		}
	}
	port := c.NodeExporterPort
	if port <= 0 {
		port = DefaultNodeExporterPort
	}
	return append([]Exporter{{
		Job:   NodeExporterJob,
		Mode:  "port",
		Port:  port,
		Hosts: []string{"*"},
		Path:  "/metrics",
	}}, c.Exporters...)
}

// DeriveExporterTargets expands every configured Exporter into concrete targets
// per its mode: port (Port × Hosts, "*" = all known hosts), service (one target
// per non-opted-in service backend, blue-green per slot), or static (the Targets
// list). Per-host declared labels merge under the exporter's own Labels (exporter
// wins). Output is sorted (job, then address); duplicate addresses within a job
// collapse.
func (c *Config) DeriveExporterTargets() []ExporterTarget {
	excluded := c.scrapeExcluder()
	// name/ip -> declared labels, and name -> ip resolution.
	labelsByIP := map[string]map[string]string{}
	ipByName := map[string]string{}
	for _, h := range c.Hosts {
		if h.IP == "" {
			continue
		}
		if len(h.Labels) > 0 {
			labelsByIP[h.IP] = h.Labels
		}
		if h.Name != "" {
			ipByName[h.Name] = h.IP
		}
	}

	var out []ExporterTarget
	for _, e := range c.EffectiveExporters() {
		if e.Job == "" {
			continue
		}
		paths := e.PathList()

		// emit adds one target, merging declared host labels (by IP) under the
		// per-target labels already set (caller/exporter labels win).
		emit := func(addr string, labels map[string]string) {
			if addr == "" {
				return
			}
			if labels == nil {
				labels = map[string]string{}
			}
			for k, v := range e.Labels {
				if _, ok := labels[k]; !ok {
					labels[k] = v
				}
			}
			if host, _, err := net.SplitHostPort(addr); err == nil {
				for k, v := range labelsByIP[host] {
					if _, ok := labels[k]; !ok {
						labels[k] = v
					}
				}
			}
			out = append(out, ExporterTarget{Job: e.Job, Address: addr, Path: paths[0], Paths: paths, Bearer: e.Bearer, Labels: labels})
		}

		seen := map[string]bool{}
		emitOnce := func(addr string, labels map[string]string) {
			addr = strings.TrimSpace(addr)
			if addr == "" || seen[addr] {
				return
			}
			// Drop targets whose host is excluded from scraping.
			host := addr
			if h, _, err := net.SplitHostPort(addr); err == nil {
				host = h
			}
			if excluded(host) {
				return
			}
			seen[addr] = true
			emit(addr, labels)
		}

		switch e.EffectiveMode() {
		case "static":
			for _, t := range e.Targets {
				// A static target may be written "@nas:9100"; the scrape
				// config carries the address it resolves to.
				emitOnce(c.resolveRefOrDrop(strings.TrimSpace(t), HostRefKindExporterTarget, e.Job), nil)
			}

		case "service":
			for i := range c.Services {
				svc := &c.Services[i]
				if svc.Proxy == nil || svc.Proxy.Backend == "" || svc.metricsOptedIn() {
					continue
				}
				if svc.Proxy.Deploy != nil && svc.Proxy.Deploy.NextBackend != "" {
					emitOnce(c.ServiceBackend(svc), map[string]string{"service": svc.Name, "slot": "current"})
					emitOnce(c.ServiceNextBackend(svc), map[string]string{"service": svc.Name, "slot": "next"})
					continue
				}
				emitOnce(c.ServiceBackend(svc), map[string]string{"service": svc.Name})
			}

		default: // "port"
			hosts := e.Hosts
			if len(hosts) == 0 {
				hosts = []string{"*"}
			}
			for _, h := range hosts {
				if h == "*" {
					hosts = c.DeriveKnownHostIPs()
					break
				}
			}
			if e.Port > 0 {
				for _, h := range hosts {
					ip := strings.TrimSpace(h)
					if ip == "*" {
						continue
					}
					// Two spellings reach the same place. The bare name is the
					// original, port-mode-only resolution and stays for
					// compatibility; "@name" is the sigil form every other
					// consumer takes, accepted here so one syntax works
					// everywhere.
					//
					// Resolution goes through ResolveHostRef rather than the
					// local ipByName map, which is built from c.Hosts alone and
					// therefore has no entry for "self": "@self" here used to
					// resolve to "" and the target was dropped without a word,
					// while the same address written literally produced a
					// target. That is a rendered difference between two
					// spellings that must mean the same thing, and it is the
					// one field kind `hz host adopt` could not have rewritten.
					if name := HostRefName(ip); name != "" {
						ip = c.resolveRefOrDrop(ip, HostRefKindExporterHost, e.Job)
					} else if resolved, ok := ipByName[ip]; ok {
						ip = resolved
					}
					if ip == "" {
						continue
					}
					emitOnce(net.JoinHostPort(ip, strconv.Itoa(e.Port)), nil)
				}
			}
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Job != out[j].Job {
			return out[i].Job < out[j].Job
		}
		return out[i].Address < out[j].Address
	})
	return out
}

// GetServicesForZone returns all services belonging to a zone
func (c *Config) GetServicesForZone(zone *Zone) []Service {
	var services []Service
	for _, svc := range c.Services {
		for _, domain := range svc.Domains {
			if domain == zone.Name || strings.HasSuffix(domain, "."+zone.Name) {
				services = append(services, svc)
				break
			}
		}
	}
	return services
}

// GetExternalServices returns all services with ExternalDNS configured
func (c *Config) GetExternalServices() []Service {
	var services []Service
	for _, svc := range c.Services {
		if svc.ExternalDNS != nil {
			services = append(services, svc)
		}
	}
	return services
}

// GetInternalOnlyServices returns all services without ExternalDNS
func (c *Config) GetInternalOnlyServices() []Service {
	var services []Service
	for _, svc := range c.Services {
		if svc.ExternalDNS == nil {
			services = append(services, svc)
		}
	}
	return services
}

// GetProxiedServices returns all services with Proxy configured
func (c *Config) GetProxiedServices() []Service {
	var services []Service
	for _, svc := range c.Services {
		if svc.Proxy != nil {
			services = append(services, svc)
		}
	}
	return services
}

// ValidateService validates a service configuration
func (c *Config) ValidateService(svc *Service) error {
	if svc.Name == "" {
		return &ValidationError{Field: "name", Message: "service name is required"}
	}
	if len(svc.Domains) == 0 {
		return &ValidationError{Field: "domain", Message: "at least one domain is required"}
	}

	for _, domain := range svc.Domains {
		if domain == "" {
			return &ValidationError{Field: "domain", Message: "domain must not be empty"}
		}

		// Reject anything that isn't a plain hostname. Domains are written
		// verbatim into haproxy.cfg ACLs (hdr_end(host) -i <domain>); a stray
		// newline or metacharacter that still suffix-matched a zone would let a
		// crafted domain inject HAProxy directives.
		if !isValidDomainName(domain) {
			return &ValidationError{Field: "domain", Message: "domain contains invalid characters"}
		}

		// Validate wildcard domain format if present
		if strings.HasPrefix(domain, "*") {
			if !strings.HasPrefix(domain, "*.") {
				return &ValidationError{Field: "domain", Message: "wildcard must be in format *.subdomain.example.com"}
			}
			// Ensure there's a valid domain after the wildcard
			baseDomain := strings.TrimPrefix(domain, "*.")
			if baseDomain == "" || !strings.Contains(baseDomain, ".") {
				return &ValidationError{Field: "domain", Message: "wildcard must have a valid domain (e.g., *.api.example.com)"}
			}
		}

		// Check zone exists for domain
		zone := c.GetZoneForDomain(domain)
		if zone == nil {
			return &ValidationError{Field: "domain", Message: fmt.Sprintf("no zone configured for domain %q", domain)}
		}
		if err := c.ServiceDomainDelegationError(svc.Name, domain); err != nil {
			return &ValidationError{Field: "domain", Message: err.Error()}
		}
	}

	// Validate InternalDNS if present. A host reference resolves first, so the
	// address check below runs on what dnsmasq will actually answer with.
	if svc.InternalDNS != nil && svc.InternalDNS.IP != "" {
		ip, err := c.ResolveHostRef(svc.InternalDNS.IP)
		if err != nil {
			return hostRefError("internal_dns.ip", err)
		}
		// Allow localhost or valid IP
		if ip != "localhost" && ip != "127.0.0.1" {
			if net.ParseIP(ip) == nil {
				return &ValidationError{Field: "internal_dns.ip", Message: "invalid IP address"}
			}
		}
	}

	// Validate Proxy backend address format if present
	if svc.Proxy != nil && svc.Proxy.Backend != "" {
		backend, err := c.ResolveHostRef(svc.Proxy.Backend)
		if err != nil {
			return hostRefError("proxy.backend", err)
		}
		if _, _, err := net.SplitHostPort(backend); err != nil {
			return &ValidationError{Field: "proxy.backend", Message: "invalid address format (expected host:port)"}
		}
	}

	// The standby slot had NO validator at all until host references arrived:
	// a next_backend was accepted in any shape and only failed later, in the
	// generated haproxy.cfg. It gets the same two checks slot A has, for the
	// same reason — a reference must resolve, and the result must be an
	// address HAProxy can write into a `server` line.
	if svc.Proxy != nil && svc.Proxy.Deploy != nil && svc.Proxy.Deploy.NextBackend != "" {
		next, err := c.ResolveHostRef(svc.Proxy.Deploy.NextBackend)
		if err != nil {
			return hostRefError("proxy.deploy.next_backend", err)
		}
		if _, _, err := net.SplitHostPort(next); err != nil {
			return &ValidationError{Field: "proxy.deploy.next_backend", Message: "invalid address format (expected host:port)"}
		}
	}

	if err := ValidateStaticRoot(svc.Proxy); err != nil {
		return err
	}

	// Self (proxy to this hz instance) is mutually exclusive with the other
	// backend sources and with blue-green deploy.
	if svc.Proxy != nil && svc.Proxy.Self {
		if svc.Proxy.Backend != "" || svc.Proxy.StaticRoot != "" {
			return &ValidationError{Field: "proxy.self", Message: "self is mutually exclusive with backend and static_root"}
		}
		if svc.Proxy.Deploy != nil {
			return &ValidationError{Field: "proxy.self", Message: "self cannot be combined with blue-green deploy"}
		}
	}

	// Public path exemptions only mean something against an internal-only
	// service; on a public one they would silently do nothing, which is worse
	// than refusing.
	if svc.Proxy != nil && len(svc.Proxy.PublicPaths) > 0 {
		if !svc.Proxy.InternalOnly {
			return &ValidationError{Field: "proxy.public_paths", Message: "public_paths needs internal_only — on a public service every path is already reachable"}
		}
		for _, p := range svc.Proxy.PublicPaths {
			if !strings.HasPrefix(strings.TrimSpace(p), "/") {
				return &ValidationError{Field: "proxy.public_paths", Message: "each path must start with /"}
			}
		}
	}

	// Backend protocol: only a value hz knows, and only where there is a real
	// backend. HAProxy speaks h2c by prior knowledge with no fallback, so a
	// typo here would silently mean HTTP/1.1 and a static or self service
	// pointed at hz's own HTTP/1.1 servers would simply break; the same holds
	// for https against hz's own plain-HTTP listeners.
	if svc.Proxy != nil && svc.Proxy.BackendProto != "" {
		if !ValidBackendProto(svc.Proxy.BackendProto) {
			return &ValidationError{Field: "proxy.backend_proto", Message: `unknown protocol (use "h2", "https", or leave empty for HTTP/1.1)`}
		}
		if svc.Proxy.Backend == "" && svc.Proxy.Deploy == nil {
			return &ValidationError{Field: "proxy.backend_proto", Message: "backend_proto needs a backend (not valid for static or self services)"}
		}
	}

	// SPA fallback only applies to static-folder services.
	if svc.Proxy != nil && svc.Proxy.SPA && svc.Proxy.StaticRoot == "" {
		return &ValidationError{Field: "proxy.spa", Message: "spa requires static_root"}
	}

	if err := c.ValidateForwards(svc.Forwards, svc.Name); err != nil {
		return err
	}

	return nil
}

// ValidateStaticRoot checks a static-folder backend: mutually exclusive with
// proxying and blue-green, an absolute path, and not a system directory. The
// one check for both add (ValidateService) and edit (handleAPIEditService),
// which once skipped it and so could root an existing site at "/".
func ValidateStaticRoot(p *ProxyConfig) error {
	if p == nil || p.StaticRoot == "" {
		return nil
	}
	if p.Backend != "" {
		return &ValidationError{Field: "proxy.static_root", Message: "static_root and backend are mutually exclusive"}
	}
	if p.Deploy != nil {
		return &ValidationError{Field: "proxy.static_root", Message: "static_root cannot be combined with blue-green deploy"}
	}
	if !filepath.IsAbs(p.StaticRoot) {
		return &ValidationError{Field: "proxy.static_root", Message: "must be an absolute path"}
	}
	// Guardrail against the catastrophic copy-paste (serving / or /etc as
	// root). This is a footgun stop, not the isolation boundary — the runtime
	// os.Root confinement in the static server is. It matters twice: hz SERVES
	// what is under the root, and a site upload WRITES there, as root.
	if isSensitiveRoot(p.StaticRoot) {
		return &ValidationError{Field: "proxy.static_root", Message: "refusing to serve a system directory"}
	}
	return nil
}

// StaticWebDir is the base directory for hz-managed static-site roots. It sits
// under the systemd unit's state dir (/var/lib/homelab-horizon), namespaced
// beneath web/ so managed roots are grouped and kept separate from other state.
const StaticWebDir = "/var/lib/homelab-horizon/web"

// DeriveStaticRoot returns an hz-managed static-root path for a service, derived
// from its name (StaticWebDir/<slug>). The path is made unique against every
// other service's static_root by appending -2, -3, ... so two services never
// share a managed directory.
func (c *Config) DeriveStaticRoot(name string) string {
	slug := staticRootSlug(name)
	if slug == "" {
		slug = "site"
	}

	taken := make(map[string]bool)
	for i := range c.Services {
		if p := c.Services[i].Proxy; p != nil && p.StaticRoot != "" {
			taken[p.StaticRoot] = true
		}
	}

	base := filepath.Join(StaticWebDir, slug)
	candidate := base
	for n := 2; taken[candidate]; n++ {
		candidate = fmt.Sprintf("%s-%d", base, n)
	}
	return candidate
}

// staticRootSlug turns a service name into a safe single path segment:
// lowercased, with any run of characters outside [a-z0-9._-] collapsed to a
// single dash, and leading/trailing dashes/dots trimmed.
func staticRootSlug(name string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-' {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash {
			b.WriteRune('-')
			prevDash = true
		}
	}
	return strings.Trim(b.String(), "-.")
}

// isValidDomainName reports whether d is a plain DNS hostname (optionally a
// leading "*." wildcard) made only of letters, digits, dots and hyphens. It
// deliberately rejects control characters, spaces, and HAProxy metacharacters
// so a domain cannot inject directives into the generated haproxy.cfg.
func isValidDomainName(d string) bool {
	d = strings.TrimPrefix(d, "*.")
	if d == "" || len(d) > 253 {
		return false
	}
	for _, r := range d {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '-':
		default:
			return false
		}
	}
	return true
}

// ValidateZone validates a zone configuration
func (c *Config) ValidateZone(zone *Zone) error {
	if zone.Name == "" {
		return &ValidationError{Field: "name", Message: "zone name is required"}
	}
	if zone.ZoneID == "" {
		return &ValidationError{Field: "zone_id", Message: "Route53 zone ID is required"}
	}
	if zone.SSL != nil && zone.SSL.Enabled && zone.SSL.Email == "" {
		return &ValidationError{Field: "ssl.email", Message: "email is required for SSL"}
	}
	return nil
}

// ValidationError represents a validation error for a specific field
type ValidationError struct {
	Field   string
	Message string
}

func (e *ValidationError) Error() string {
	return e.Field + ": " + e.Message
}

// isSensitiveRoot reports whether p is, or resolves to, the filesystem root or
// a system directory that should never be exposed as a static site. The
// literal path and its symlink-resolved target are both checked, so a
// static_root that is a symlink to /etc can't slip past the guard.
func isSensitiveRoot(p string) bool {
	if isSensitivePath(filepath.Clean(p)) {
		return true
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return isSensitivePath(resolved)
	}
	return false
}

func isSensitivePath(clean string) bool {
	if clean == "/" {
		return true
	}
	// hz's own state directory holds its database, ACME account key and
	// issued TLS keys. Only the managed web roots beneath it are a site's.
	if strings.HasPrefix(clean, StaticWebDir+"/") {
		return false
	}
	for _, s := range []string{"/etc", "/root", "/boot", "/proc", "/sys", "/dev", "/run",
		"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/var/lib/homelab-horizon"} {
		if clean == s || strings.HasPrefix(clean, s+"/") {
			return true
		}
	}
	return false
}

// extractIP extracts the IP address from an address string (removes port if present)
func extractIP(address string) string {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		// No port, return as-is if it's a valid IP
		if ip := net.ParseIP(address); ip != nil {
			return address
		}
		return address // Return anyway, might be a hostname
	}
	return host
}

// AddService adds a service to the configuration
// Returns an error if validation fails or service already exists
func (c *Config) AddService(svc Service) error {
	// Check for duplicate
	for _, existing := range c.Services {
		if existing.Name == svc.Name {
			return &ValidationError{Field: "name", Message: "service with this name already exists"}
		}
		for _, newDomain := range svc.Domains {
			for _, existingDomain := range existing.Domains {
				if newDomain == existingDomain {
					return &ValidationError{Field: "domain", Message: fmt.Sprintf("domain %q already used by service %q", newDomain, existing.Name)}
				}
			}
		}
	}

	if err := c.ValidateService(&svc); err != nil {
		return err
	}

	c.Services = append(c.Services, svc)
	return nil
}

// RemoveService removes a service by name
func (c *Config) RemoveService(name string) bool {
	for i, svc := range c.Services {
		if svc.Name == name {
			c.Services = append(c.Services[:i], c.Services[i+1:]...)
			return true
		}
	}
	return false
}

// AddZone adds a zone to the configuration
// Returns an error if validation fails or zone already exists
func (c *Config) AddZone(zone Zone) error {
	// Check for duplicate
	for _, existing := range c.Zones {
		if existing.Name == zone.Name {
			return &ValidationError{Field: "name", Message: "zone already exists"}
		}
	}

	if err := c.ValidateZone(&zone); err != nil {
		return err
	}

	c.Zones = append(c.Zones, zone)
	return nil
}

// RemoveZone removes a zone by name
// Also removes all services belonging to that zone
func (c *Config) RemoveZone(name string) bool {
	for i, zone := range c.Zones {
		if zone.Name == name {
			// Remove all services that have any domain in this zone
			var remaining []Service
			for _, svc := range c.Services {
				inZone := false
				for _, domain := range svc.Domains {
					if domain == zone.Name || strings.HasSuffix(domain, "."+zone.Name) {
						inZone = true
						break
					}
				}
				if !inZone {
					remaining = append(remaining, svc)
				}
			}
			c.Services = remaining

			// Remove the zone
			c.Zones = append(c.Zones[:i], c.Zones[i+1:]...)
			return true
		}
	}
	return false
}

// GetZone returns a zone by name
// Also handles wildcard domain format (e.g., "*.example.com" -> "example.com")
func (c *Config) GetZone(name string) *Zone {
	// Strip wildcard prefix if present
	zoneName := strings.TrimPrefix(name, "*.")

	for i := range c.Zones {
		if c.Zones[i].Name == zoneName {
			return &c.Zones[i]
		}
	}
	return nil
}

// GetService returns a service by name
func (c *Config) GetService(name string) *Service {
	for i := range c.Services {
		if c.Services[i].Name == name {
			return &c.Services[i]
		}
	}
	return nil
}

// DeriveDNSRecords returns everything hz's resolver should answer for, tagged
// with how each should be served.
//
// Service domains stay wildcards, which is what hz has always written for them:
// they front a vhost, and narrowing them now would stop answering for
// subdomains someone may rely on. Operator records follow their own flag, and
// default to exact — a machine called "desktop" should not also answer for
// "anything.desktop".
func (c *Config) DeriveDNSRecords() []dnsmasq.Record {
	comments := map[string]string{}
	wildcards := c.DeriveWildcardDNSNames()
	local := map[string]bool{}
	for _, r := range c.LocalDNSRecords {
		resolved, err := c.ResolveLocalDNSRecord(r)
		if err != nil {
			continue
		}
		local[resolved.Name] = true
		comments[resolved.Name] = resolved.Comment
	}

	mappings := c.DeriveDNSMappings()
	records := make([]dnsmasq.Record, 0, len(mappings))
	wild := map[string]bool{}
	for name, ip := range mappings {
		// A derived service domain is a wildcard; an operator record is
		// one only if it says so.
		w := !local[name] || wildcards[name]
		if w {
			wild[strings.ToLower(name)] = true
		}
		records = append(records, dnsmasq.Record{
			Name:     name,
			IP:       ip,
			Wildcard: w,
			Comment:  comments[name],
		})
	}
	forwarded := map[string]bool{}
	// A delegated subdomain is not this hz's to answer. A service domain above
	// it is a wildcard address= that would answer for it too — measured on the
	// office hz: address=/redline.iodesystems.com/192.168.1.160 answered .160
	// for loadtest.redline.iodesystems.com. Forwarding it upstream gives
	// internal clients the delegated zone's public answer.
	for i := range c.Zones {
		for _, d := range c.Zones[i].Delegations() {
			if d.Name == strings.ToLower(c.Zones[i].Name) {
				continue // refused by validation; never forward a whole zone away
			}
			forwarded[d.Name] = true
			records = append(records, dnsmasq.Record{
				Name:            d.Name,
				ForwardUpstream: true,
				Comment:         d.describe() + "; resolved upstream, not answered here",
			})
		}
	}
	// The same carve-out for a name declared here as pointing ELSEWHERE — a
	// zone record to another address, or an hz instance's own domain — which
	// is not a delegation, so the loop above does not see it
	// (externalNameForwards).
	for _, r := range c.externalNameForwards(mappings, wild) {
		if !forwarded[r.Name] {
			records = append(records, r)
		}
	}
	return records
}

// DeriveDNSRecordsDerivedOnly exposes the service-derived mappings for the UI,
// which shows them beside the operator's own records.
func (c *Config) DeriveDNSRecordsDerivedOnly() map[string]string {
	return c.deriveServiceDNSMappings()
}

// DeriveDNSNamesByService is DeriveDNSRecordsDerivedOnly with each name's
// owning service.
func (c *Config) DeriveDNSNamesByService() map[string]DerivedDNSName {
	return c.deriveServiceDNS()
}

// ServicePort is one port a service uses, and what uses it.
type ServicePort struct {
	Port int
	// Label is "backend", "slot a (current)", "slot b (next)" (blue-green;
	// the role follows active_slot), "http" or "https" (HAProxy, in front of a
	// proxied service). No slot is marked active: under next-first, which one
	// serves is HAProxy's live answer, not a config field.
	Label string
}

// ServicePorts lists the ports a service uses: its backend port, both
// blue-green slots when it has proxy.deploy, and HAProxy's ports when it is
// proxied. Derived from the config on each call; nil for a service that uses
// none. A backend that does not parse as host:port contributes nothing.
func (c *Config) ServicePorts(svc *Service) []ServicePort {
	if svc == nil || svc.Proxy == nil {
		return nil
	}
	var out []ServicePort
	backendPort := func(addr string) int {
		_, p, err := net.SplitHostPort(addr)
		if err != nil {
			return 0
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return 0
		}
		return n
	}
	if d := c.ResolvedDeploy(svc); d != nil && svc.Proxy.Backend != "" {
		if p := backendPort(c.ServiceBackend(svc)); p > 0 {
			out = append(out, ServicePort{Port: p, Label: "slot a (" + slotRole(d.ActiveSlot != "b") + ")"})
		}
		if p := backendPort(d.NextBackend); p > 0 {
			out = append(out, ServicePort{Port: p, Label: "slot b (" + slotRole(d.ActiveSlot == "b") + ")"})
		}
	} else if p := backendPort(c.ServiceBackend(svc)); p > 0 {
		out = append(out, ServicePort{Port: p, Label: "backend"})
	}
	httpPort, httpsPort := c.HAProxyHTTPPort, c.HAProxyHTTPSPort
	if httpPort == 0 {
		httpPort = 80
	}
	if httpsPort == 0 {
		httpsPort = 443
	}
	out = append(out, ServicePort{Port: httpPort, Label: "http"})
	if c.SSLEnabled {
		out = append(out, ServicePort{Port: httpsPort, Label: "https"})
	}
	return out
}

// slotRole is a blue-green slot's role: "current" for the slot active_slot
// names, "next" for the other.
func slotRole(current bool) string {
	if current {
		return "current"
	}
	return "next"
}
