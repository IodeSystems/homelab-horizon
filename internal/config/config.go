package config

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Routing profile constants for WireGuard peers
const (
	ProfileLanAccess  = "lan-access"
	ProfileFullTunnel = "full-tunnel"
	ProfileVPNOnly    = "vpn-only"

	// ProfileUpstream is a nested hz reaching this (its parent) hz: the one
	// port hz's own API listens on, at the gateway's WG address, and nothing
	// else — no other VPN client, no LAN, nothing forwarded. See vpn_upstream.go.
	ProfileUpstream = "upstream"
)

// DNSProviderType identifies the DNS provider for ACME challenges and DNS management
type DNSProviderType string

const (
	DNSProviderRoute53      DNSProviderType = "route53"
	DNSProviderNamecom      DNSProviderType = "namecom"
	DNSProviderCloudflare   DNSProviderType = "cloudflare"
	DNSProviderDigitalOcean DNSProviderType = "digitalocean"
	DNSProviderHetzner      DNSProviderType = "hetzner"
	DNSProviderGandi        DNSProviderType = "gandi"
	DNSProviderGoogleCloud  DNSProviderType = "googlecloud"
	DNSProviderDuckDNS      DNSProviderType = "duckdns"
)

// DNSProviderConfig holds provider-specific credentials for DNS operations
type DNSProviderConfig struct {
	Type DNSProviderType `json:"type"`

	// Zone name (domain) for libdns providers - e.g., "example.com"
	// This is automatically populated from the parent Zone.Name
	ZoneName string `json:"zone_name,omitempty"`

	// Generic API token (used by multiple providers)
	APIToken string `json:"api_token,omitempty"`

	// Route53 credentials
	AWSAccessKeyID     string `json:"aws_access_key_id,omitempty"`
	AWSSecretAccessKey string `json:"aws_secret_access_key,omitempty"`
	AWSRegion          string `json:"aws_region,omitempty"`
	AWSHostedZoneID    string `json:"aws_hosted_zone_id,omitempty"`
	AWSProfile         string `json:"aws_profile,omitempty"`

	// Name.com credentials
	NamecomUsername string `json:"namecom_username,omitempty"`
	NamecomAPIToken string `json:"namecom_api_token,omitempty"`

	// Cloudflare credentials
	CloudflareAPIToken string `json:"cloudflare_api_token,omitempty"`
	CloudflareZoneID   string `json:"cloudflare_zone_id,omitempty"` // Optional: Cloudflare zone ID (if not provided, looked up by zone name)

	// Google Cloud DNS credentials
	GCPProject            string `json:"gcp_project,omitempty"`
	GCPServiceAccountJSON string `json:"gcp_service_account_json,omitempty"` // JSON key file contents or path
}

// Validate checks if the provider config has required fields
func (d *DNSProviderConfig) Validate() error {
	switch d.Type {
	case DNSProviderRoute53:
		// Either AWS profile or explicit credentials required
		if d.AWSProfile == "" && (d.AWSAccessKeyID == "" || d.AWSSecretAccessKey == "") {
			return errors.New("route53 requires aws_profile or aws_access_key_id + aws_secret_access_key")
		}
	case DNSProviderNamecom:
		if d.NamecomUsername == "" || d.NamecomAPIToken == "" {
			return errors.New("namecom requires namecom_username and namecom_api_token")
		}
	case DNSProviderCloudflare:
		if d.CloudflareAPIToken == "" {
			return errors.New("cloudflare requires cloudflare_api_token")
		}
	case DNSProviderDigitalOcean:
		if d.APIToken == "" {
			return errors.New("digitalocean requires api_token")
		}
	case DNSProviderHetzner:
		if d.APIToken == "" {
			return errors.New("hetzner requires api_token")
		}
	case DNSProviderGandi:
		if d.APIToken == "" {
			return errors.New("gandi requires api_token (bearer token)")
		}
	case DNSProviderGoogleCloud:
		if d.GCPProject == "" {
			return errors.New("googlecloud requires gcp_project")
		}
	case DNSProviderDuckDNS:
		if d.APIToken == "" {
			return errors.New("duckdns requires api_token")
		}
	default:
		return fmt.Errorf("unknown dns provider type: %s", d.Type)
	}
	return nil
}

// SearchPaths defines where to look for config files, in order of preference
var SearchPaths = []string{
	"/etc/homelab-horizon/config.json",
	"/etc/homelab-horizon.json",
	"./config.json",
	"./homelab-horizon.json",
}

type Config struct {
	// Core server settings
	ListenAddr string `json:"listen_addr"`

	// listenOverride is a start-option bind (--listen) that applies to this
	// run only.
	//
	// Unexported so it cannot be serialised. Writing it into ListenAddr would
	// look equivalent and is not: hz saves the config during startup for
	// unrelated reasons (public IP detection, EnsureLocalInterface), and any
	// one of those would persist the override — turning a flag that reverts on
	// restart into a permanent change nobody asked to make. That is the whole
	// safety property of --listen, so it gets a field that Save cannot see.
	listenOverride string

	// VPNListen is the second listener: hz ALSO answers on the gateway's
	// WireGuard address, at ListenAddr's port, when ListenAddr is a specific
	// address that is not already that one (loopback, a LAN IP). nil means on.
	// It exists so a nested hz's upstream client (vpn_upstream.go) reaches this
	// hz while --listen keeps the plain-HTTP port off the LAN. Never 0.0.0.0:
	// the whole point of binding loopback is that the LAN does not see this
	// port. Per-instance; peer-sync pins it (mergeRemoteIntoLocal).
	VPNListen *bool `json:"vpn_listen,omitempty"`
	// noVPNListen is --no-vpn-listen: this run only, never saved — the same
	// reasoning as listenOverride.
	noVPNListen bool

	AdminToken string `json:"admin_token,omitempty"`
	KioskURL   string `json:"kiosk_url"`
	// AdminURL, when set, is the canonical base URL hz uses for integration
	// snippets (e.g. "https://hz.example.com"). It overrides the self-service
	// domain and the request host. Set this when neither is what an integration
	// client should target.
	AdminURL string `json:"admin_url,omitempty"`

	// WireGuard VPN configuration (Layer 1: VPN Clients)
	WGInterface     string `json:"wg_interface"`
	WGConfigPath    string `json:"wg_config_path"`
	InvitesFile     string `json:"invites_file"`
	ServerEndpoint  string `json:"server_endpoint"`
	ServerPublicKey string `json:"server_public_key"`
	VPNRange        string `json:"vpn_range"`
	DNS             string `json:"dns"`
	AllowedIPs      string `json:"allowed_ips"`

	// Services configuration (Layer 2: Services)
	Zones    []Zone    `json:"zones"`
	Services []Service `json:"services"`
	// Projects is the tree, and deliberately only the tree: a name and a parent. No
	// inherited settings. Inheritance semantics (what overrides, what merges, what is
	// transitive) are the expensive half and are not needed until one project actually
	// shares something with another. A parent field costs nothing now and keeps that door
	// open; inheritance would have to be lived with.
	Projects []Project `json:"projects,omitempty"`
	// Environments are the rungs: a project, a name, a posture, the environment it
	// promotes from, and the version it declares. Additive in exactly the way Projects
	// is — a record that says what is true, conferring nothing. `From` names the
	// promotion source and does NOT inherit posture, version or anything else; the
	// moment it did, changing one environment would silently change another.
	Environments []Environment `json:"environments,omitempty"`
	// Machines are the boxes: identity and segment membership, and deliberately
	// neither a project nor an environment — those are coordinates of an
	// INSTANCE, and one machine hosts instances from several projects
	// (docs/design/architecture.md, "Instance, not machine, carries the environment").
	// Additive in exactly the way Projects and Environments are. See
	// internal/config/machine.go for what else is absent and why.
	Machines []Machine `json:"machines,omitempty"`
	// BuildAgents are the credentials allowed to start builds, one project
	// each — not machines — and the sha256 of each one's token
	// (build_agent.go). Declared state.
	BuildAgents []BuildAgent `json:"build_agents,omitempty"`
	// LegacyBuilders is the pre-2026-10-02 `builders` key. Read only:
	// LoadFromJSON and Save migrate it into BuildAgents and clear it.
	LegacyBuilders []LegacyBuilder `json:"builders,omitempty"`
	// HZInstances are the nested hz this one serves rungs to (hz_instance.go):
	// a separate config layer each, NOT a Machine and not an HA peer.
	// Environment.Upstream names one. Declared state.
	HZInstances []HZInstance `json:"hz_instances,omitempty"`
	// LegacyMachineHZ is every pre-B3 `machines[].hz` marker, captured by
	// UnmarshalJSON. Never written: LoadFromJSON and Save migrate it into
	// HZInstances (MigrateLegacyMachineHZ) and clear it.
	LegacyMachineHZ []LegacyMachineHZ `json:"-"`
	// LegacyHZCarriers are the machines that carried a migrated marker and
	// nothing else — removal candidates the server settles against its agent
	// credential store (SettleLegacyHZCarriers). Never written.
	LegacyHZCarriers []string `json:"-"`
	// Segments are the networks a Machine.Segments NAME resolves to: a project,
	// a range, an interface, and the addressed members on it. Additive in
	// exactly the way Projects, Environments and Machines are, and empty on
	// every config written before it existed — which is why ValidateMachines
	// checks a membership's EXISTENCE only once one segment is declared. See
	// internal/config/segment.go for the shape and what it deliberately does
	// not hold.
	Segments []Segment `json:"segments,omitempty"`

	// Key custody. Both fields are fleet-shared and both ride the backup zip,
	// which is the whole reason they are here rather than in the identity
	// database — see internal/config/recovery.go for that argument and for why
	// a stored wrap discloses nothing.
	//
	// Opt-in: empty is the default and a config with no recipients behaves
	// exactly as it did before this existed.
	RecoveryRecipients []RecoveryRecipient `json:"recovery_recipients,omitempty"`
	RecoveryWraps      []RecoveryWrap      `json:"recovery_wraps,omitempty"`

	// Public IP for external access.
	// PublicIP is the *cached* result of auto-detection. Treat as
	// possibly-stale: callers that publish to DNS should consult
	// IsPublicIPStale() before using it. Local-only (each peer has its own
	// public IP); pinned in mergeRemoteIntoLocal.
	PublicIP string `json:"public_ip,omitempty"`
	// PublicIPOverride, when non-empty, is used in place of auto-detection.
	// Set this only for hosts with a known-static public IP. Local-only.
	PublicIPOverride string `json:"public_ip_override,omitempty"`
	// PublicIPLastChecked is the unix-seconds timestamp of the last
	// successful auto-detection. 0 = never. Local-only.
	PublicIPLastChecked int64 `json:"public_ip_last_checked,omitempty"`
	// PublicIPInterval controls how often the background detector runs
	// (seconds; 0 = disabled). Fleet-shared.
	PublicIPInterval int `json:"public_ip_interval"`
	// PublicIPMaxAge is the staleness threshold in seconds. Once the
	// cached IP is older than this, it is no longer published to DNS
	// (the system would rather publish nothing than the wrong IP).
	// 0 = use default (3600). Fleet-shared.
	PublicIPMaxAge int `json:"public_ip_max_age"`

	// DNSMasq configuration
	DNSMasqEnabled    bool     `json:"dnsmasq_enabled"`
	DNSMasqConfigPath string   `json:"dnsmasq_config_path"`
	DNSMasqHostsPath  string   `json:"dnsmasq_hosts_path"`
	DNSMasqInterfaces []string `json:"dnsmasq_interfaces"` // Additional interfaces for dnsmasq (beyond WG interface)
	UpstreamDNS       []string `json:"upstream_dns"`

	// DNSProbeName is the name the forwarding check resolves. It must be a
	// name dnsmasq does NOT serve itself, or the check passes on a box with no
	// route to the internet. Empty means dnsmasq.DefaultProbeName.
	DNSProbeName   string `json:"dns_probe_name,omitempty"`
	LocalInterface string `json:"local_interface"` // Local interface IP for DNS resolution of localhost-bound services

	// LastLocalIface and LastLanCIDR persist what the interface sync last
	// reconciled against. On startup the watcher seeds from these (not from
	// live detection) so drift that occurred while horizon was down — e.g.
	// someone plugged in a new eth while the service was stopped — still
	// triggers reconfiguration. Empty = never reconciled; triggers a one-time
	// sync on first run. Also useful as a manual recovery lever: set to the
	// stale iface name to force cleanup of its MASQUERADE rule.
	// Local-only: excluded from peer-sync (pinned back in mergePulledConfig).
	LastLocalIface string `json:"last_local_iface,omitempty"`
	LastLanCIDR    string `json:"last_lan_cidr,omitempty"`

	// BlessedIPTablesRules is the admin-blessed external iptables rules on
	// this host — rules horizon didn't emit but the admin has marked as OK.
	// Canonical-form strings (iptables.Rule.Canonical()). The reconciler
	// leaves blessed rules alone regardless of what the classifier thinks
	// of them.
	// Local-only: excluded from peer-sync. Different hosts in a fleet can
	// have different adjacent tooling (monitoring, host-specific VPN
	// clients) and bless lists should track the local machine, not the
	// synced config.
	BlessedIPTablesRules []string `json:"blessed_iptables_rules,omitempty"`

	// LastPublishedRecords is the last value set hz successfully published to a
	// DNS provider, keyed "zone|name|TYPE" (values order-independent). Drift
	// detection compares live provider state against this to tell an intentional
	// change (live == last published) from an out-of-band edit (live differs from
	// both what we published and what we want now).
	// Local-only: each peer publishes its own records; excluded from peer-sync
	// (pinned in mergeRemoteIntoLocal).
	LastPublishedRecords map[string][]string `json:"last_published_records,omitempty"`

	// DNSDriftBlocked halts ALL DNS publishing: an out-of-band change was
	// detected at a provider, so hz refuses to sync until an operator accepts the
	// live state via POST /api/v1/dns/drift/clear. DNSDriftDetail describes the
	// first drift that triggered the block.
	// Local-only: excluded from peer-sync (pinned in mergeRemoteIntoLocal).
	DNSDriftBlocked bool          `json:"dns_drift_blocked,omitempty"`
	DNSDriftDetail  *DNSDriftInfo `json:"dns_drift_detail,omitempty"`

	// HAProxy configuration
	HAProxyEnabled    bool   `json:"haproxy_enabled"`
	HAProxyConfigPath string `json:"haproxy_config_path"`
	HAProxyHTTPPort   int    `json:"haproxy_http_port"`
	HAProxyHTTPSPort  int    `json:"haproxy_https_port"`
	// HAProxyMetricsPort exposes HAProxy's built-in Prometheus exporter on a
	// dedicated listener, restricted to RFC1918 sources. 0 disables it.
	// HAProxy has carried the exporter since 2.0, so this needs no extra
	// package or process — unlike prometheus-haproxy-exporter, which would
	// scrape the stats socket from the outside for strictly less detail.
	HAProxyMetricsPort int `json:"haproxy_metrics_port,omitempty"`

	// HAProxyTLSMinVersion is the floor for TLS on every bind. Default
	// TLSv1.2: PCI DSS 4.2.1 has prohibited TLS 1.0/1.1 since 2018, and 1.2
	// is still what a long tail of clients speaks — defaulting to 1.3 would
	// silently break them. Set "TLSv1.3" to raise it.
	//
	// Previously unset, so the generated config inherited whatever the distro
	// build defaulted to. Probably fine on a modern Ubuntu, but "probably, by
	// inheritance" is not something an assessor can be shown.
	HAProxyTLSMinVersion string `json:"haproxy_tls_min_version,omitempty"`

	// UsersDB is where the identity store lives. Defaults to
	// /var/lib/homelab-horizon/hz.db. State, not config: unlike this file it
	// is never synced to HA peers, because replicating credentials as a side
	// effect of editing a service would be indefensible.
	UsersDB string `json:"users_db,omitempty"`

	// ArtifactMaxBytes caps one artifact upload (PUT /api/v1/artifacts/).
	// 0 is the default, 512 MiB. Artifacts live in <data dir>/artifacts, the
	// directory UsersDB is in (upstream_hz.go).
	ArtifactMaxBytes int64 `json:"artifact_max_bytes,omitempty"`

	// Upstream makes THIS hz a nested ("child") hz for the listed rungs: it
	// pulls their applied artifact from the parent hz and serves it locally
	// (upstream_hz.go, plan/plan.md N4a). nil is "not nested".
	Upstream *UpstreamHZ `json:"upstream,omitempty"`

	// RateLimit is the coarse volume tier at the edge (EDGE-4).
	//
	// hz already had two blunt instruments: an iptables ban, which is binary
	// and permanent until lifted, and nothing at all below it. Between them
	// sits the common case — a client hammering an expensive endpoint, which
	// deserves a 429 rather than a ban or a shrug.
	RateLimit *RateLimit `json:"rate_limit,omitempty"`

	// UIDir is where the admin frontend lives on disk. Empty means the
	// STATIC_DIR env var, then the working tree, then the copy compiled into
	// the binary, then the pre-v0.1.0 install directory —
	// see server.uiDir. The UI ships beside the binary rather than inside it
	// (WEB-5/DEPLOY-5).
	UIDir string `json:"ui_dir,omitempty"`

	// LocalDNSDomain is appended to bare local records, so one record answers
	// for both "desktop" and "desktop.<domain>".
	//
	// Worth setting, because a bare label is not reachable through anything
	// but hz: an upstream resolver has no domain to forward a single-label
	// query for, and answers it out of its own empty table. "lan" is the
	// conventional choice; ".local" is not, being reserved for mDNS by
	// RFC 6762.
	LocalDNSDomain string `json:"local_dns_domain,omitempty"`

	// LocalDNSRecords are operator-authored answers hz's resolver serves to
	// the LAN and VPN, on top of the ones derived from services.
	//
	// This is the split-horizon half of the product that was missing: hz
	// published names outward through Route53 and derived internal names from
	// services, but there was no way to say "this name means this address in
	// here" — neither for a host that has no public presence at all, nor to
	// point a public name at a LAN address for clients inside.
	//
	// In config rather than only in the generated hosts file, because the
	// file is rewritten wholesale from the derivation on every sync: a record
	// added there by hand survives exactly until the next service change.
	LocalDNSRecords []LocalDNSRecord `json:"local_dns_records,omitempty"`

	// Policy is the account rules an operator opts into: idle timeout,
	// lockout, password age and reuse. Grouped rather than scattered across
	// the config because they are decided together, usually because an
	// assessor asked.
	Policy AccountPolicy `json:"account_policy,omitempty"`

	// OIDC, when configured, adds a single-sign-on option to the login page.
	//
	// Additive by design: local accounts and the admin token keep working, and
	// hz must never depend on the provider to let someone in. hz fronts the
	// network an IdP is usually reached over, so an outage that takes the IdP
	// down is exactly when an operator needs to log in and fix it.
	OIDC *OIDCConfig `json:"oidc,omitempty"`

	// CertWarningDays is how many days before expiry a TLS check starts
	// warning instead of passing. Defaults to 7 — see
	// monitor.defaultCertWarningDays for why. Raise it if renewal needs a
	// human in the loop and that human is not always around.
	CertWarningDays int `json:"cert_warning_days,omitempty"`

	// StaticServePort is the loopback port hz binds to serve static-folder
	// services (ProxyConfig.StaticRoot). HAProxy routes those services here.
	// Bound to 127.0.0.1 only — never publicly reachable. Defaults to 8091.
	StaticServePort int `json:"static_serve_port,omitempty"`

	// SSL/Let's Encrypt configuration
	SSLEnabled        bool   `json:"ssl_enabled"`
	SSLCertDir        string `json:"ssl_cert_dir"`
	SSLHAProxyCertDir string `json:"ssl_haproxy_cert_dir"`

	// Service monitoring with ntfy notifications
	NtfyURL string `json:"ntfy_url,omitempty"` // e.g., "https://ntfy.sh/my-homelab-alerts"
	// NtfyToken is an optional ntfy access token, sent as
	// "Authorization: Bearer <token>" on every notification hz posts. Empty
	// means an unauthenticated POST (a public topic whose name is the
	// secret). WRITE-ONLY across the API: the settings endpoint reports only
	// hasNtfyToken, and it is excluded from the pending diff (pending.go
	// settingsExcluded).
	//
	// PEER-SYNC REPLICATES IT. It is not pinned in mergeRemoteIntoLocal, so
	// it travels in the full config the primary serves at /api/peer/config
	// (peer-only, over the site-to-site tunnel) and every peer stores and
	// uses the primary's value: one token for the fleet, a rotation on the
	// primary reaches every peer on its next pull, and a token set on a
	// non-primary is overwritten by that pull.
	NtfyToken          string         `json:"ntfy_token,omitempty"`
	ServiceChecks      []ServiceCheck `json:"service_checks,omitempty"`       // Health checks for services
	DisabledAutoChecks []string       `json:"disabled_auto_checks,omitempty"` // Names of disabled auto-generated checks

	// RemoteProbes are outside-in vantage points running hz-probe. hz polls
	// them; they never dial hz. Local-only, like BlessedIPTablesRules: the
	// token is a credential for a host this peer chose, and a peer with its
	// own vantage points should not inherit somebody else's.
	RemoteProbes []RemoteProbe `json:"remote_probes,omitempty"`

	// VPN-based admin authentication
	VPNAdmins []string `json:"vpn_admins,omitempty"` // Client names with admin access via VPN IP

	// Per-peer routing profiles: "lan-access" (default), "full-tunnel",
	// "vpn-only", "upstream" (ValidPeerProfile)
	VPNProfiles map[string]string `json:"vpn_profiles,omitempty"`

	// VPNProjects attributes a VPN client to a project: peer name -> project.
	// Absent means global. ATTRIBUTION ONLY — no renderer reads it; wg0.conf,
	// the WG-FORWARD/WG-INPUT chains and the peer's client config are the same
	// for every value (TestAttributionChangesNoRenderedArtifact).
	//
	// A map keyed by peer name, like VPNProfiles, and NOT a field on WGPeer:
	// WGPeers is rebuilt from wg0.conf on every peer write
	// (internal/server/handlers_peer.go snapshotWGPeers), which would drop it.
	VPNProjects map[string]string `json:"vpn_projects,omitempty"`

	// WireGuard MFA (TOTP or passkey, per-connect)
	VPNMFAEnabled   bool              `json:"vpn_mfa_enabled,omitempty"`
	VPNMFADurations []string          `json:"vpn_mfa_durations,omitempty"` // e.g. ["2h","4h","8h","forever"]
	VPNMFASecrets   map[string]string `json:"vpn_mfa_secrets,omitempty"`   // peer name -> base32 TOTP secret
	VPNMFASessions  map[string]int64  `json:"vpn_mfa_sessions,omitempty"`  // peer name -> expiry unix timestamp; always in the future when set (see VPNForeverDevices)

	// VPNForeverDevices are VPN clients an admin has set to stay unlocked:
	// the device answers MFA never again (owner, 2027-01-01: "My phone wants
	// forever, or at least, a very low frustration VPN experience"). It used
	// to be a session a person could pick for themselves at verify (expiry 0
	// in VPNMFASessions); now only an admin grants it, per device, with a
	// reason, and every one is reported (MFAExemption, hz doctor).
	// MigrateForeverSessions carries the old sessions over, so no device
	// that had forever loses it. Honoured only under scope admins-exempt,
	// exactly as the old forever session was: scope "all" exists to remove
	// standing bypasses for people. Revoked for inactivity when the operator
	// set a timeout, as the old session was (StaleMFASessions).
	VPNForeverDevices map[string]ForeverDevice `json:"vpn_forever_devices,omitempty"` // peer name -> grant

	// VPNDestinations limits what a VPN client reaches to a short list,
	// narrower than its profile (destinations.go). Absent: no limit.
	VPNDestinations map[string]DestinationLimit `json:"vpn_destinations,omitempty"` // peer name -> limit

	// VPNMFAInactivityMinutes re-jails a peer that has gone quiet, without
	// waiting for its session to expire. Zero disables it, which is the
	// default: a session that lasts as long as it was granted for is the
	// behaviour an operator already agreed to, and shortening it silently
	// would strand people mid-task.
	//
	// Idleness is measured from the peer's byte counters, not its handshake:
	// hz ships PersistentKeepalive in every client config, and WireGuard
	// rekeys on keepalives, so handshakes stay fresh on a tunnel nobody is
	// using. See internal/server/peer_activity.go and
	// MFAInactivityFloorMinutes.
	VPNMFAInactivityMinutes int `json:"vpn_mfa_inactivity_minutes,omitempty"`

	// PCISAQLevel is the self-assessment questionnaire being validated against
	// ("a", "a-ep", "d"), or empty for none. Filters the control checklist to
	// the requirements that level actually asks about — see SAQNone.
	PCISAQLevel string `json:"pci_saq_level,omitempty"`

	// JournalRetention is hz saying "I keep this machine's journal", and it is
	// the RECORD the log-retention hand-over needed (privilege-audit.md §7 B,
	// §3.1 #13). Until it existed, the only trace of an operator asking for
	// twelve months of audit history was the drop-in file itself — so hz could
	// write that file from a button but could never DECLARE it, and a
	// declaration is what the agent owns.
	//
	// Off is not "hz wants a short journal": it is hz having no opinion about
	// this machine's journal at all, and hz emits nothing for journald in that
	// state. There is deliberately no way to express "keep less" — hz has
	// never had one, and inventing it here would mean claiming a directory in
	// order to take something away.
	//
	// Set by the log_persistence fixer (PCI DSS 10.5.1), and ADOPTED at boot on
	// a machine whose drop-in predates this field — see
	// Server.adoptJournalRetention.
	JournalRetention bool `json:"journal_retention,omitempty"`

	// Passkeys, an alternative second factor to TOTP. A peer may hold several
	// (laptop platform authenticator, a hardware key as backup); any one of
	// them opens a session, and either factor satisfies the jail.
	VPNMFAPasskeys map[string][]Passkey `json:"vpn_mfa_passkeys,omitempty"` // peer name -> credentials

	// VPNMFAScope decides whether VPN admins are exempt from the jail.
	//
	// "" / MFAScopeAdminsExempt (default, and the historical behaviour):
	// anyone in VPNAdmins bypasses MFA permanently, so an operator can't lock
	// themselves out.
	//
	// MFAScopeAll: no PERSON is exempt, admins included. Required by PCI DSS
	// 8.5.1, which permits no standing bypass for any user — a person's only
	// escape is a documented, time-limited exception (VPNMFAExceptions).
	// Machines are not users: an upstream client and an infra client
	// (VPNInfraClients) stay exempt here, as system accounts under 8.6.
	// A person's "forever" MFA session is not honoured in this scope and
	// cannot be requested (MFADurations drops it).
	VPNMFAScope string `json:"vpn_mfa_scope,omitempty"`

	// VPNMFAExceptions are time-limited, reasoned bypasses. They always
	// expire: a permanent exception is the thing "all" mode exists to
	// eliminate, so there is deliberately no way to express one.
	VPNMFAExceptions map[string]MFAException `json:"vpn_mfa_exceptions,omitempty"` // peer name -> exception

	// VPNInfraClients are VPN clients tagged "infra": a machine — a service
	// box — with no person to answer an MFA prompt. Every other client is
	// "user" (owner, 2026-11-07: "VPN can be tagged infra or user"; "This is a
	// service box, so it should be exempt"). Exempt from the jail in BOTH
	// scopes, the way an upstream client is: PCI DSS treats a system account
	// doing automated work under 8.6, not 8.4's MFA. Never expires, so it
	// carries a required reason and who/when, and every one is reported
	// (MFAExemption, hz doctor). Honoured only while the profile is vpn-only.
	VPNInfraClients map[string]InfraClient `json:"vpn_infra_clients,omitempty"` // peer name -> tag

	// WireGuard VPN client peers — shared state, replicated to non-primary
	// instances via the pull loop. Handlers update this after every WG
	// mutation; applyNewConfig applies it to the local WG config file.
	WGPeers []WGPeer `json:"wg_peers,omitempty"`

	// AdminTokenDisabled turns off the shared admin token, leaving VPN admin
	// peers as the only way in.
	//
	// A shared bearer token means no individual accountability — every action
	// is attributable to "whoever holds it" and nothing finer, which is what
	// PCI DSS 8.2.1 exists to prevent. Disabling it is the hardened state once
	// there is another way to administer the box.
	//
	// Recovery is deliberately physical rather than remote: restart hz with
	// -enable-admin-token, which clears this and persists. Someone locked out
	// of the network cannot re-enable it, and someone at the console always
	// can.
	AdminTokenDisabled bool `json:"admin_token_disabled,omitempty"`

	// AdminTokenNets locks the shared admin token to these networks (CIDRs or
	// bare addresses). Absent or empty: no lock, the token works from anywhere
	// it reaches hz. Set: the token, and every session it signed, is refused
	// from any other address, and it may rotate ITSELF from inside the lock
	// (no named account, no code). An entry that does not parse refuses the
	// token everywhere rather than reading as "no lock" (CLAUDE.md #2).
	// Set from a named account with its code (POST /api/v1/admin-token/networks)
	// or at the console (homelab-horizon admin-token networks).
	AdminTokenNets []string `json:"admin_token_nets,omitempty"`

	// NodeExporterEnabled folds prometheus-node-exporter into the scrape
	// config hz serves, and lets autoheal install it. hz deliberately does not
	// reimplement host metrics — node-exporter does that better — so this is
	// how CPU/memory/disk reach a dashboard.
	//
	// Set automatically when hz detects node-exporter already running, so an
	// operator who installed it by hand doesn't have to tell hz twice. Visible
	// in config either way, and switchable off.
	NodeExporterEnabled bool `json:"node_exporter_enabled,omitempty"`
	NodeExporterPort    int  `json:"node_exporter_port,omitempty"` // default 9100

	// IP banning
	IPBans []IPBan `json:"ip_bans,omitempty"`

	// `auto_heal` was here. Deleted 2026-09-22 with autoheal.Run
	// (privilege-classification.md §3.5): a boot-path apt-get install gated
	// behind a key that defaulted off. An unknown key in config.json is
	// ignored on load, so a box that still carries it simply stops acting on
	// it — which on every non-HA box is what was already happening.
	// Dependencies are installed by `homelab-horizon install-deps`.

	// Multi-instance HA (fleet) — see plan/plan.md
	PeerID        string `json:"peer_id,omitempty"`        // local identity within the fleet
	ConfigPrimary bool   `json:"config_primary,omitempty"` // true if THIS instance is the config primary
	Peers         []Peer `json:"peers,omitempty"`          // every other instance in the fleet

	// Observability topology — declared hosts and Prometheus exporter scrape
	// jobs for endpoints hz does not proxy.
	Hosts     []HostDecl `json:"hosts,omitempty"`     // extra hosts beyond those derived from the port map
	Exporters []Exporter `json:"exporters,omitempty"` // Prometheus exporter jobs (node, postgres, ...)

	// ScrapeExclusions are host addresses hz must NOT emit as Prometheus scrape
	// targets — each entry is a bare IP or a CIDR. Use it to drop a redundant
	// address of a machine reachable at several (e.g. a VPN IP when the box is
	// already scraped at its LAN IP), so it isn't counted twice.
	ScrapeExclusions []string `json:"scrape_exclusions,omitempty"`

	// PortExclusions are operator additions to the built-in port denylist that
	// `ports next`/`ports list` (and any /api/v1/ports client) must skip when
	// allocating. See internal/config/ports.go.
	PortExclusions []PortRange `json:"port_exclusions,omitempty"`

	// ScrapeToken is a read-only bearer that authorizes the Prometheus discovery
	// endpoints (/integration/prometheus/{scrape.yaml,targets.json}). Generated
	// on first use; rotatable. Separate from the admin token so a scraper never
	// holds admin rights. Empty until first requested.
	ScrapeToken string `json:"scrape_token,omitempty"`
}

// HostDecl is an operator-declared host in the topology, beyond the hosts hz
// derives from service backends / HAProxy / WireGuard. It gives hz somewhere to
// attach exporters and static labels for a box it doesn't itself route to (a
// NAS, a DB server). Declared hosts also surface in the derived host/port map.
type HostDecl struct {
	Name   string            `json:"name"`             // logical name, e.g. "nas"
	IP     string            `json:"ip"`               // host address
	Labels map[string]string `json:"labels,omitempty"` // static labels applied to this host's exporter targets
}

// Exporter is a Prometheus scrape job for endpoints hz does NOT proxy. Its Mode
// picks how its targets are generated:
//
//	port    — expand Port across Hosts (a name, an IP, or "*" = every known host).
//	service — one target per service backend (blue-green: per slot), for services
//	          not already opted-in via per-service metrics, probed at Path.
//	static  — the explicit host:port list in Targets.
//
// hz probes each target for liveness but always emits it in the served scrape
// config — Prometheus owns up/down alerting.
type Exporter struct {
	Job     string            `json:"job"`               // Prometheus job_name, e.g. "node"
	Mode    string            `json:"mode,omitempty"`    // "port" | "service" | "static" (inferred if empty)
	Path    string            `json:"path,omitempty"`    // metrics path; default "/metrics"
	Port    int               `json:"port,omitempty"`    // port mode: expand across Hosts
	Hosts   []string          `json:"hosts,omitempty"`   // port mode: host names/IPs, or ["*"] = all known
	Targets []string          `json:"targets,omitempty"` // static mode: explicit host:port targets
	Bearer  string            `json:"bearer,omitempty"`  // optional token, sent as Authorization: Bearer
	Labels  map[string]string `json:"labels,omitempty"`  // static labels applied to every target in this job
}

// MetricsPath returns the exporter's first/primary metrics path, defaulting to
// "/metrics". Use PathList for the full candidate set (multi-path rules).
func (e *Exporter) MetricsPath() string {
	if ps := e.PathList(); len(ps) > 0 {
		return ps[0]
	}
	return "/metrics"
}

// PathList returns the exporter's metrics-path candidates, parsed from the
// comma-separated Path field (e.g. "/metrics,/api/metrics"). Blanks are dropped;
// an empty Path yields ["/metrics"]. hz probes candidates in order and scrapes
// the first that responds per target.
func (e *Exporter) PathList() []string {
	if e == nil || strings.TrimSpace(e.Path) == "" {
		return []string{"/metrics"}
	}
	var out []string
	seen := map[string]bool{}
	for _, p := range strings.Split(e.Path, ",") {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	if len(out) == 0 {
		return []string{"/metrics"}
	}
	return out
}

// EffectiveMode returns the exporter's mode, inferring one for back-compat with
// configs written before the Mode field existed (Port set -> port; Targets set
// -> static; otherwise port).
func (e *Exporter) EffectiveMode() string {
	switch e.Mode {
	case "port", "service", "static":
		return e.Mode
	}
	if len(e.Targets) > 0 && e.Port == 0 {
		return "static"
	}
	return "port"
}

// WGPeer represents a WireGuard VPN client peer. This is the shared-state
// representation stored in config.json and replicated across fleet members.
// The WG config file on disk is derived from this list.
type WGPeer struct {
	Name       string `json:"name"`
	PublicKey  string `json:"public_key"`
	AllowedIPs string `json:"allowed_ips"`
}

// Peer describes another homelab-horizon instance in the fleet.
// All inter-peer traffic flows over the WireGuard site-to-site tunnel,
// so WGAddr must be reachable on the WG interface.
type Peer struct {
	ID      string `json:"id"`
	WGAddr  string `json:"wg_addr"`           // host[:port] reachable over WG (port defaults to local listen port)
	Primary bool   `json:"primary,omitempty"` // marks the config primary on non-primary instances

	// Phase 3: needed for multi-site client config generation.
	// When populated, GenerateMultiSiteClientConfig emits one [Peer]
	// block per site. When empty, single-site mode is assumed.
	ServerEndpoint  string `json:"server_endpoint,omitempty"` // e.g. "b.example.com:51820"
	ServerPublicKey string `json:"server_public_key,omitempty"`
	VPNRange        string `json:"vpn_range,omitempty"` // e.g. "10.0.2.0/24"
}

// PrimaryPeer returns the entry in Peers marked as primary, or nil if none.
func (c *Config) PrimaryPeer() *Peer {
	for i := range c.Peers {
		if c.Peers[i].Primary {
			return &c.Peers[i]
		}
	}
	return nil
}

// Project groups services, and later machines and config, under one name.
type Project struct {
	Name   string `json:"name"`
	Parent string `json:"parent,omitempty"`

	// Feed is the package repository this project's machines install from,
	// and the first — so far only — thing Parent confers on a descendant.
	// See internal/config/feed.go for why this one may cascade when sealed
	// config may not, and ResolveFeed for what a child declaring its own does
	// to an ancestor's.
	//
	// A pointer because absent and empty are different answers: nil is "this
	// project says nothing, ask my parent", and a zero Feed is a declaration
	// with nothing in it, which ValidateFeeds rejects. Collapsing the two is
	// goal property 6 in docs/design/architecture.md — the founding bug.
	Feed *Feed `json:"feed,omitempty"`

	// PinnedLines are release lines the operator keeps supported beyond the
	// derived two (current and prior) — internal/config/lines.go.
	PinnedLines []PinnedLine `json:"pinnedLines,omitempty"`
}

// ValidateProjects checks the project tree is usable: names unique, parents real, no
// cycles, and every service naming a project that exists.
//
// A service may name no project. That is the state every service is in today, and
// rejecting it would make this change a migration rather than an addition.
func (c *Config) ValidateProjects() error {
	byName := make(map[string]Project, len(c.Projects))
	for _, p := range c.Projects {
		if strings.TrimSpace(p.Name) == "" {
			return errors.New("a project has no name")
		}
		if _, dup := byName[p.Name]; dup {
			return fmt.Errorf("project %q is declared twice", p.Name)
		}
		if err := p.validatePins(); err != nil {
			return err
		}
		byName[p.Name] = p
	}
	for _, p := range c.Projects {
		if p.Parent == "" {
			continue
		}
		if _, ok := byName[p.Parent]; !ok {
			return fmt.Errorf("project %q names parent %q, which does not exist", p.Name, p.Parent)
		}
		// Walk to a root, bounded by the number of projects: a cycle cannot be longer
		// than that without repeating, so exceeding it IS the cycle.
		seen, cur := 0, p
		for cur.Parent != "" {
			if seen > len(c.Projects) {
				return fmt.Errorf("project %q is in a parent cycle", p.Name)
			}
			cur = byName[cur.Parent]
			seen++
		}
	}
	for _, svc := range c.Services {
		if svc.Project == "" {
			continue
		}
		if _, ok := byName[svc.Project]; !ok {
			return fmt.Errorf("service %q names project %q, which does not exist", svc.Name, svc.Project)
		}
	}
	// Attribution (docs/design/ui.md, Decision 1 amendment 6). Every one of
	// these is optional and "" means global; a NAMED project has to exist, or
	// the record reads as global on every screen while claiming an owner.
	attributed := func(kind, name, project string) error {
		if project == "" {
			return nil
		}
		if _, ok := byName[project]; !ok {
			return fmt.Errorf("%s %q names project %q, which does not exist", kind, name, project)
		}
		return nil
	}
	for _, m := range c.Machines {
		if err := attributed("machine", m.Name, m.Project); err != nil {
			return err
		}
	}
	for _, peer := range sortedKeys(c.VPNProjects) {
		if err := attributed("VPN client", peer, c.VPNProjects[peer]); err != nil {
			return err
		}
	}
	for _, chk := range c.ServiceChecks {
		if err := attributed("check", chk.Name, chk.Project); err != nil {
			return err
		}
	}
	for _, b := range c.IPBans {
		if err := attributed("ban", b.IP, b.Project); err != nil {
			return err
		}
	}
	for _, r := range c.PortExclusions {
		if err := attributed("port exclusion", r.Label(), r.Project); err != nil {
			return err
		}
	}
	return nil
}

// Postures are the three rungs, in order. The slice IS the ordering: dev < staging <
// prod. Kept explicit rather than left to string comparison, which would sort
// dev < prod < staging and quietly make a promotion to prod look like a demotion.
var Postures = []string{"dev", "staging", "prod"}

// PostureRank returns a posture's position in the ladder, or -1 if it is not one of
// the three. Compare ranks, never the strings.
func PostureRank(posture string) int {
	for i, p := range Postures {
		if p == posture {
			return i
		}
	}
	return -1
}

// Environment is a rung: a posture at a placement. Name and Posture are separate on
// purpose — several projects here have an environment *called* prod that sits at
// staging's isolation level, and an honest posture beside an established name is worth
// more than a relabel nobody would do. Collapsing the two would force the lie.
//
// From records that this environment is promoted into from another one in the same
// project. It confers nothing, exactly as Project.Parent does not: it is the edge, not
// an inheritance path. Version is the declared desired version and is opaque here — a
// Debian version, an image tag, a git sha. hz displays the drift against what an
// instance reports; it does not close it.
type Environment struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	Posture string `json:"posture"`
	From    string `json:"from,omitempty"`
	Version string `json:"version,omitempty"`

	// Upstream names the hz instance that holds this rung's placements, when
	// they are not ours. An environment with an Upstream is declared here so
	// that promotion edges into it and its version are ours to state — but
	// asking "which machines run it" is a question for that hz, not a gap in
	// this one (docs/design/estate.md Part A §5).
	//
	// It is the NAME of a declared HZInstance — a nested hz is its own record,
	// never a Machine (B3, hz_instance.go). "" is placed here: hz answers from
	// its own registrations. ValidateEnvironments refuses a name that resolves
	// to no instance.
	Upstream string `json:"upstream,omitempty"`
}

// envKey is the identity of an environment: names are unique per project, not globally,
// because every project gets to have a "prod".
type envKey struct{ project, name string }

// Promotion errors. They are values rather than strings because the promotion gate
// answers with one of them and the CLI has to tell "there is no edge" (never forcible —
// declare the edge) from "the edge runs the other way" (forcible, deliberately).
var (
	// ErrNoSuchEnvironment means nothing is declared under that name. Promoting into
	// an undeclared environment is not a permission question; there is no rung.
	ErrNoSuchEnvironment = errors.New("no such environment")
	// ErrAmbiguousEnvironment means several projects declare that name. Every project
	// gets to have a "prod", so a bare name is not always an identity.
	ErrAmbiguousEnvironment = errors.New("environment name is ambiguous across projects")
	// ErrNoPromotionEdge means the target declares no From. The edge is the whole
	// authority model — per-edge, asymmetric, separation of duties — so a target with
	// no From is an environment nobody has said may be promoted into, from anywhere.
	ErrNoPromotionEdge = errors.New("environment declares no promotion source")
	// ErrWrongPromotionSource means the target's From names a different environment
	// than the one being promoted from.
	ErrWrongPromotionSource = errors.New("environment does not promote from that source")
	// ErrNotUpward means the promotion does not climb the ladder by PostureRank.
	// Forcible, because `loadtest` and `virgin` borrow a posture laterally and a rung
	// is not a target — but never silent.
	ErrNotUpward = errors.New("promotion is not upward by posture")
)

// CheckUpstream refuses an Upstream that names no declared hz instance. ""
// is legal: placed here.
func (c *Config) CheckUpstream(upstream string) error {
	if upstream == "" {
		return nil
	}
	if _, ok := c.FindHZInstance(upstream); !ok {
		return fmt.Errorf("upstream %q names no declared hz instance — a nested hz is an Hz Instance record: declare it with its URL first%s",
			upstream, c.hzInstanceHint())
	}
	return nil
}

// EnvironmentsNamed returns every declared environment with this name, across projects.
// Zero, one or several: every project gets to have a "prod", so the name alone is not an
// identity and a caller holding only a name has to be told when it is ambiguous.
func (c *Config) EnvironmentsNamed(name string) []Environment {
	var out []Environment
	for _, e := range c.Environments {
		if e.Name == name {
			out = append(out, e)
		}
	}
	return out
}

// LookupEnvironment resolves an environment by name, narrowed by project when one is
// given. An empty project means "whichever project declares this name", which is an
// answer only while exactly one does.
func (c *Config) LookupEnvironment(project, name string) (Environment, error) {
	candidates := c.EnvironmentsNamed(name)
	if project != "" {
		for _, e := range candidates {
			if e.Project == project {
				return e, nil
			}
		}
		return Environment{}, fmt.Errorf("%w: %q in project %q", ErrNoSuchEnvironment, name, project)
	}
	switch len(candidates) {
	case 0:
		return Environment{}, fmt.Errorf("%w: %q", ErrNoSuchEnvironment, name)
	case 1:
		return candidates[0], nil
	default:
		projects := make([]string, 0, len(candidates))
		for _, e := range candidates {
			projects = append(projects, e.Project)
		}
		sort.Strings(projects)
		return Environment{}, fmt.Errorf("%w: %q is declared by %s; name the project",
			ErrAmbiguousEnvironment, name, strings.Join(projects, ", "))
	}
}

// CheckPromotion answers whether `from` may be promoted into `to`, and it is the only
// place that answer is computed.
//
// Two separate refusals, because they have different remedies and only one of them may
// ever be overridden:
//
//   - NO EDGE. The target declares no From, or declares a different one. An edge is a
//     statement that this promotion is a thing somebody intended; inventing one at the
//     command line would make per-edge authority decorative. Declare it, then promote.
//     Not forcible.
//   - NOT UPWARD. The edge exists but the target sits at or below the source's posture.
//     Refused by default — a config that ran nowhere stricter has generated no evidence
//     — but forcible, because a lateral rung (`loadtest`, `virgin`) borrowing a posture
//     is a real and intended shape, and refusing it outright would be wrong rather than
//     safe.
//
// Postures are compared by PostureRank and never as strings: "prod" < "staging"
// alphabetically, which would read a promotion to prod as a demotion.
func CheckPromotion(from, to Environment) error {
	if from.Project != to.Project {
		return fmt.Errorf("%w: %q is in project %q and %q is in project %q; promotion is within one project",
			ErrWrongPromotionSource, from.Name, from.Project, to.Name, to.Project)
	}
	if to.From == "" {
		return fmt.Errorf("%w: %q in project %q has no `from`, so there is no edge into it from %q — declare one",
			ErrNoPromotionEdge, to.Name, to.Project, from.Name)
	}
	if to.From != from.Name {
		return fmt.Errorf("%w: %q promotes from %q, not from %q",
			ErrWrongPromotionSource, to.Name, to.From, from.Name)
	}
	if PostureRank(to.Posture) <= PostureRank(from.Posture) {
		return fmt.Errorf("%w: %q is %s and %q is %s",
			ErrNotUpward, from.Name, from.Posture, to.Name, to.Posture)
	}
	return nil
}

// ValidateEnvironments checks the rungs are usable: names unique within a project,
// projects real, postures known, promotion sources real and within the same project,
// and no promotion cycles.
//
// The service rule is deliberately narrow: a service naming an environment that does
// not exist is an error ONLY when it also names a project. A service with neither stays
// legal — that is the state every service was in before the projects slice, and
// ValidateProjects already refuses to make this a migration. An environment name on a
// project-less service has nothing to resolve against, so there is nothing to check.
func (c *Config) ValidateEnvironments() error {
	projects := make(map[string]struct{}, len(c.Projects))
	for _, p := range c.Projects {
		projects[p.Name] = struct{}{}
	}

	byKey := make(map[envKey]Environment, len(c.Environments))
	for _, e := range c.Environments {
		if strings.TrimSpace(e.Name) == "" {
			return errors.New("an environment has no name")
		}
		if strings.TrimSpace(e.Project) == "" {
			return fmt.Errorf("environment %q has no project", e.Name)
		}
		k := envKey{e.Project, e.Name}
		if _, dup := byKey[k]; dup {
			return fmt.Errorf("environment %q is declared twice in project %q", e.Name, e.Project)
		}
		if _, ok := projects[e.Project]; !ok {
			return fmt.Errorf("environment %q names project %q, which does not exist", e.Name, e.Project)
		}
		if PostureRank(e.Posture) < 0 {
			return fmt.Errorf("environment %q in project %q has posture %q, which is not one of %s",
				e.Name, e.Project, e.Posture, strings.Join(Postures, ", "))
		}
		if err := c.CheckUpstream(e.Upstream); err != nil {
			return fmt.Errorf("environment %q in project %q: %w", e.Name, e.Project, err)
		}
		byKey[k] = e
	}

	for _, e := range c.Environments {
		if e.From == "" {
			continue
		}
		from := envKey{e.Project, e.From}
		if _, ok := byKey[from]; !ok {
			return fmt.Errorf("environment %q in project %q promotes from %q, which does not exist in that project",
				e.Name, e.Project, e.From)
		}
		// Walk to a source that promotes from nothing, bounded by the number of
		// environments: a cycle cannot be longer than that without repeating, so
		// exceeding it IS the cycle. Same shape as the project parent walk.
		seen, cur := 0, e
		for cur.From != "" {
			if seen > len(c.Environments) {
				return fmt.Errorf("environment %q in project %q is in a promotion cycle", e.Name, e.Project)
			}
			cur = byKey[envKey{cur.Project, cur.From}]
			seen++
		}
	}

	for _, svc := range c.Services {
		if svc.Project == "" || svc.Environment == "" {
			continue
		}
		if _, ok := byKey[envKey{svc.Project, svc.Environment}]; !ok {
			return fmt.Errorf("service %q names environment %q in project %q, which does not exist",
				svc.Name, svc.Environment, svc.Project)
		}
	}
	return nil
}

// ValidateFleet checks the multi-instance fields are internally consistent.
// Returns nil if no fleet is configured (single-instance mode).
func (c *Config) ValidateFleet() error {
	if c.PeerID == "" && len(c.Peers) == 0 && !c.ConfigPrimary {
		return nil // single-instance mode
	}
	if c.PeerID == "" {
		return errors.New("peer_id required when peers[] or config_primary is set")
	}
	primaries := 0
	for _, p := range c.Peers {
		if p.ID == "" || p.WGAddr == "" {
			return fmt.Errorf("peer entry missing id or wg_addr: %+v", p)
		}
		if p.ID == c.PeerID {
			return fmt.Errorf("peer entry %q duplicates own peer_id", p.ID)
		}
		if p.Primary {
			primaries++
		}
	}
	if c.ConfigPrimary && primaries > 0 {
		return errors.New("config_primary is true on this instance but a peer is also marked primary")
	}
	if !c.ConfigPrimary && primaries > 1 {
		return errors.New("more than one peer marked primary")
	}

	// Validate VPN ranges don't overlap when configured (site-to-site).
	if c.VPNRange != "" {
		ranges := []struct {
			id   string
			cidr string
		}{{c.PeerID, c.VPNRange}}
		for _, p := range c.Peers {
			if p.VPNRange != "" {
				ranges = append(ranges, struct {
					id   string
					cidr string
				}{p.ID, p.VPNRange})
			}
		}
		for i := 0; i < len(ranges); i++ {
			_, netI, errI := net.ParseCIDR(ranges[i].cidr)
			if errI != nil {
				continue
			}
			for j := i + 1; j < len(ranges); j++ {
				_, netJ, errJ := net.ParseCIDR(ranges[j].cidr)
				if errJ != nil {
					continue
				}
				if netI.Contains(netJ.IP) || netJ.Contains(netI.IP) {
					return fmt.Errorf("VPN ranges overlap: %s (%s) and %s (%s)",
						ranges[i].id, ranges[i].cidr, ranges[j].id, ranges[j].cidr)
				}
			}
		}
	}

	return nil
}

// IPBan represents a banned IP address
type IPBan struct {
	IP        string `json:"ip"`
	Timeout   int    `json:"timeout,omitempty"`    // seconds, 0 = permanent
	CreatedAt int64  `json:"created_at"`           // unix timestamp
	ExpiresAt int64  `json:"expires_at,omitempty"` // unix timestamp, 0 = never
	Reason    string `json:"reason,omitempty"`
	Service   string `json:"service,omitempty"` // which service banned it

	// Project attributes the ban; "" is global. ATTRIBUTION ONLY: enforcement
	// is one gateway-wide INPUT DROP whatever this says, and the ban-sync LWW
	// merge carries it with the rest of the record.
	Project string `json:"project,omitempty"`
}

// Zone represents a DNS zone with shared configuration for DNS provider and SSL
type Zone struct {
	Name        string             `json:"name"`                   // e.g., "example.com"
	ZoneID      string             `json:"zone_id"`                // Provider-specific zone ID
	DNSProvider *DNSProviderConfig `json:"dns_provider,omitempty"` // DNS provider configuration
	SSL         *ZoneSSL           `json:"ssl,omitempty"`
	SubZones    []string           `json:"sub_zones,omitempty"` // Sub-domains needing wildcard certs (e.g., "vpn" for *.vpn.example.com)
	Records     []DNSRecord        `json:"records,omitempty"`   // Statically-declared records hz publishes to the provider (e.g. TXT verification)

	// Tombstones are records hz published and has since been told to delete.
	// The entry outlives the deletion request on purpose: absence from Records
	// cannot express "delete this" — it is indistinguishable from "hz never
	// declared it", which is why a deleted service used to leave its record
	// resolving forever. A tombstone survives restarts and failed retractions
	// and is dropped only once the provider confirms the value is gone.
	Tombstones []DNSTombstone `json:"tombstones,omitempty"`

	// ObservedRecords are records live at the provider that hz does not own.
	// They are ingested on each sync so the zone's real contents are visible
	// and can never be mistaken for orphans. Strictly track-only: hz never
	// publishes or deletes them, so ingesting an MX or a third-party CNAME
	// cannot put it at risk. Rebuilt every sync, so it self-corrects.
	ObservedRecords []DNSRecord `json:"observed_records,omitempty"`
}

// DNSTombstone marks a record hz has been told to delete but has not yet
// confirmed gone at the provider. Value is part of the identity: a round-robin
// set is one record per value, so retracting by (name, type) alone would take
// out siblings hz was never asked to remove.
type DNSTombstone struct {
	Name      string `json:"name"`                 // FQDN
	Type      string `json:"type"`                 // A, AAAA, CNAME, TXT
	Value     string `json:"value"`                // the specific value being retracted
	CreatedAt int64  `json:"created_at,omitempty"` // unix seconds, for surfacing a stuck retraction
	Reason    string `json:"reason,omitempty"`     // e.g. "service ebb deleted"
	// NotConfirmed is set when the last retraction was accepted by the
	// provider but a read-back still found the value live: why, with what the
	// provider still serves. Empty means no unconfirmed attempt, not success —
	// a tombstone is only ever cleared by confirmation.
	NotConfirmed string `json:"not_confirmed,omitempty"`
}

// DNSRecord is a statically-declared DNS record that hz publishes to the zone's
// DNS provider on sync. Use it for records not derived from services — domain
// verification (Google/etc), SPF, DKIM, DMARC, static CNAMEs.
//
// Ownership: hz owns the full record set for each (Name, Type). On sync it
// publishes exactly the declared values and replaces any others at that
// name/type (libdns SetRecords semantics). So declare ALL values you want for
// a given name+type together — an undeclared TXT at the same name will be
// removed. Records at other names are untouched. The transient _acme-challenge
// TXT records used for SSL are at distinct names and are unaffected.
type DNSRecord struct {
	Name  string `json:"name"`          // FQDN ("foo.example.com"), zone apex (the zone name or "@"), or a label relative to the zone
	Type  string `json:"type"`          // A, AAAA, CNAME, TXT, MX
	Value string `json:"value"`         // record value (e.g. "google-site-verification=...", MX "10 mail.example.com")
	TTL   int    `json:"ttl,omitempty"` // seconds; defaults to 300
	// Note says why the record exists ("SES DKIM for iodesystems.com"). A
	// verification CNAME is an opaque token; six months on, nobody can tell
	// which service asked for it, and a record nobody can explain is a record
	// nobody dares remove.
	Note string `json:"note,omitempty"`
	// Instance is the hz instance this record is published FOR ("" = this
	// hz's own declaration): the instance asked for it and it lies inside the
	// instance's DNS grant (hz_instance_dns.go). Only that instance's request,
	// or narrowing its grant, changes it — no admin record edit does.
	Instance string `json:"instance,omitempty"`
}

// DNSDriftInfo records an out-of-band change detected at a DNS provider: the
// record set hz last published (Expected) no longer matches what's live (Live),
// and it isn't what hz was about to publish either. Its presence with
// DNSDriftBlocked halts sync until an operator clears it.
type DNSDriftInfo struct {
	Zone       string   `json:"zone"`
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Expected   []string `json:"expected"`          // what hz last published for (name,type)
	Live       []string `json:"live"`              // what's actually at the provider now
	Desired    []string `json:"desired,omitempty"` // what hz was about to write
	Reason     string   `json:"reason,omitempty"`  // which kind of conflict; see DNSConflict*
	DetectedAt int64    `json:"detected_at"`
}

// Why a DNS write was refused. Both halt sync, but they mean different things
// to whoever has to resolve them: one is a record of hz's that changed under it,
// the other is a name hz was about to claim from someone else. Telling them
// apart is the difference between "who edited my record?" and "that name was
// already in use".
const (
	DNSConflictOutOfBand = "out-of-band-change" // hz published here; live no longer matches
	DNSConflictTakeover  = "unclaimed-name"     // hz never published here; something else holds it
)

// NormalizedType returns the upper-cased record type.
func (r DNSRecord) NormalizedType() string {
	return strings.ToUpper(strings.TrimSpace(r.Type))
}

// EffectiveTTL returns the configured TTL or the 300s default.
func (r DNSRecord) EffectiveTTL() int {
	if r.TTL > 0 {
		return r.TTL
	}
	return 300
}

// Validate checks the record has the required fields and a value its type can
// carry. Set-level rules (a CNAME has one value and no siblings) need every
// record at the name and live in Zone.ValidateRecords.
func (r DNSRecord) Validate() error {
	if strings.TrimSpace(r.Name) == "" {
		return errors.New("dns record requires a name")
	}
	if r.NormalizedType() == "" {
		return errors.New("dns record requires a type")
	}
	if strings.TrimSpace(r.Value) == "" {
		return fmt.Errorf("dns record %s (%s) requires a value", r.Name, r.NormalizedType())
	}
	return validateRecordValue(r.NormalizedType(), strings.TrimSpace(r.Value))
}

// GetDNSProvider returns the DNS provider config with zone name populated
func (z *Zone) GetDNSProvider() *DNSProviderConfig {
	if z.DNSProvider == nil {
		return nil
	}
	// Ensure zone name is populated for libdns providers
	if z.DNSProvider.ZoneName == "" {
		z.DNSProvider.ZoneName = z.Name
	}
	return z.DNSProvider
}

// ZoneSSL configures wildcard SSL for a zone
type ZoneSSL struct {
	Enabled bool   `json:"enabled"`
	Email   string `json:"email"` // Let's Encrypt email
}

// Service represents a unified service configuration with clear separation of concerns
type Service struct {
	Name string `json:"name"` // Human-readable, e.g., "grafana"
	// Project and Environment are the two axes a service already had, encoded in its
	// hostname rather than declared: `beta.veliode.com` is project veliode, environment
	// beta. Naming them makes "what is in staging" a query instead of a grep, and lets a
	// service be joined to the config manager, whose addresses are environment/app/role.
	//
	// Both optional. A service that declares neither behaves exactly as before and is
	// reported as unassigned, which is how an existing config keeps working untouched.
	Project     string       `json:"project,omitempty"`
	Environment string       `json:"environment,omitempty"`
	Token       string       `json:"token,omitempty"`        // API token for service integration (ban, status)
	Domains     []string     `json:"domains"`                // FQDNs, e.g., ["app.example.com", "book.example.com"]
	InternalDNS *InternalDNS `json:"internal_dns,omitempty"` // dnsmasq config for VPN clients
	ExternalDNS *ExternalDNS `json:"external_dns,omitempty"` // Route53 config for public access
	Proxy       *ProxyConfig `json:"proxy,omitempty"`        // HAProxy reverse proxy config

	// PCIScope marks a service's relationship to the cardholder data
	// environment: "cde" (stores, processes or transmits account data),
	// "connected" (can reach the CDE), or empty/"out" (neither).
	//
	// Defaults to out, deliberately. Scope is the whole game in PCI — every
	// service kept out of the CDE is one you never have to evidence — so
	// scoping in is an explicit act. Defaulting to in would also flood the
	// compliance view with services nobody assessed, which trains people to
	// ignore it.
	//
	// hz cannot infer this. It sees traffic, not what an application does
	// with a card number.
	// Dormant marks a service as a reserved slot: the name, the certificate
	// and the proxy entry all stay, and nothing is expected to answer behind
	// them.
	//
	// Not the same as deleting it, and not the same as a fault. Hardware is
	// finite and not everything runs at once; a slot held open deliberately
	// should not spend that time red. What stays checked is what the
	// reservation actually consists of — the record still resolving and the
	// certificate still valid — because those are what you need intact on
	// the day you bring it back up, and they fail silently otherwise.
	Dormant bool `json:"dormant,omitempty"`

	// DormantReason is why, which is the thing nobody can reconstruct in six
	// months. Optional, and shown wherever the dormant state is.
	DormantReason string `json:"dormant_reason,omitempty"`

	PCIScope     string        `json:"pci_scope,omitempty"`
	Integrations *Integrations `json:"integrations,omitempty"` // Observability integrations (metrics, ...)

	// Forwards are layer-4 port forwards on the gateway for traffic HAProxy
	// cannot carry (UDP, QUIC/WebTransport). See Forward.
	Forwards []Forward `json:"forwards,omitempty"`
}

// Integrations holds optional per-service observability integrations that hz
// auto-detects and exposes. Pull-style integrations (Prometheus) are detected by
// probing the service and served as a discovery config under /integration/<tool>/
// for a central consumer to pull; push-style integrations (Loki via alloy) run a
// per-host agent and are handled separately.
type Integrations struct {
	Metrics *MetricsIntegration `json:"metrics,omitempty"` // Prometheus /metrics scraping
}

// MetricsIntegration enables Prometheus metrics discovery for a service. hz probes
// Path on the service's backend slot(s); a service appears in the served scrape
// config only if the probe succeeds (observed compatibility, not just declared).
// Auth is either network-restriction (the default — metrics are reachable only
// from the internal/VPN network, enforced at the hz edge) or an optional bearer
// token for endpoints that aren't network-isolated.
type MetricsIntegration struct {
	Disabled bool   `json:"disabled,omitempty"` // opt this service out of metrics discovery
	Path     string `json:"path,omitempty"`     // metrics path; default "/metrics"
	Bearer   string `json:"bearer,omitempty"`   // optional token; sent as Authorization: Bearer on probe + scrape
}

// MetricsPath returns the configured metrics path, defaulting to "/metrics".
func (m *MetricsIntegration) MetricsPath() string {
	if m == nil || m.Path == "" {
		return "/metrics"
	}
	return m.Path
}

// EnsureToken generates a token for this service if one doesn't exist.
func (s *Service) EnsureToken() {
	if s.Token == "" {
		s.Token = GenerateDeployToken()
	}
}

// PrimaryDomain returns the first domain, or "" if none configured
func (s *Service) PrimaryDomain() string {
	if len(s.Domains) > 0 {
		return s.Domains[0]
	}
	return ""
}

// UnmarshalJSON handles backwards compatibility: accepts both "domain":"x" and "domains":["x","y"]
func (s *Service) UnmarshalJSON(data []byte) error {
	// Use an alias to avoid infinite recursion
	type ServiceAlias Service
	var alias ServiceAlias
	if err := json.Unmarshal(data, &alias); err != nil {
		return err
	}
	*s = Service(alias)

	// Check for legacy "domain" field
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if domainRaw, ok := raw["domain"]; ok && len(s.Domains) == 0 {
		var single string
		if err := json.Unmarshal(domainRaw, &single); err == nil && single != "" {
			s.Domains = []string{single}
		}
	}
	return nil
}

// InternalDNS configures how VPN clients (via dnsmasq) resolve this domain
type InternalDNS struct {
	IP string `json:"ip"` // IP that dnsmasq returns for this domain
}

// ExternalDNS configures how public internet clients (via Route53) resolve this domain
type ExternalDNS struct {
	IP  string   `json:"ip,omitempty"`  // Deprecated: use IPs. Single IP kept for backward compat.
	IPs []string `json:"ips,omitempty"` // Multiple IPs for round-robin DNS
	TTL int      `json:"ttl,omitempty"` // Record TTL; route53.DefaultTTL when unset
}

// GetIPs returns all configured IPs, falling back to the legacy single IP field.
func (e *ExternalDNS) GetIPs() []string {
	if len(e.IPs) > 0 {
		return e.IPs
	}
	if e.IP != "" {
		return []string{e.IP}
	}
	return nil
}

// ProxyConfig configures HAProxy reverse proxying for this service.
//
// A service routes to one of two backend sources, mutually exclusive:
//   - Backend: an upstream host:port that HAProxy forwards to (reverse proxy).
//   - StaticRoot: a local directory whose files hz serves itself. HAProxy
//     routes the service's domains to hz's internal static listener
//     (see Config.StaticServeAddr); the document root is chosen by Host.
//
// Static services still inherit wildcard SSL, split-horizon DNS, health
// checks, timeouts, and internal-only restriction exactly like proxied ones.
type ProxyConfig struct {
	Backend      string       `json:"backend"`                 // host:port for HAProxy to forward to (mutually exclusive with StaticRoot/Self)
	StaticRoot   string       `json:"static_root,omitempty"`   // absolute path to a directory served as static files instead of proxying
	Self         bool         `json:"self,omitempty"`          // route to THIS hz instance's own admin UI (resolves to the local listen addr; HA-correct)
	SPA          bool         `json:"spa,omitempty"`           // static only: serve index.html for unknown non-asset paths (client-side routing)
	HealthCheck  *HealthCheck `json:"health_check,omitempty"`  // Optional health check
	InternalOnly bool         `json:"internal_only,omitempty"` // Restrict to local network access only

	// PublicPaths are path prefixes reachable from anywhere even when
	// InternalOnly is set — "internal, except this". A package repository that
	// a cloud box must reach, or a webhook a provider must post to, without
	// publishing the admin UI beside it.
	//
	// Prefixes, matched with path_beg. Meaningless without InternalOnly, and
	// validation says so rather than silently doing nothing.
	PublicPaths []string `json:"public_paths,omitempty"`

	// RateLimitRequests overrides the global threshold for this service.
	// Negative disables limiting for it entirely, which is what an endpoint
	// that legitimately takes sustained traffic needs.
	RateLimitRequests int            `json:"rate_limit_requests,omitempty"`
	Deploy            *DeployConfig  `json:"deploy,omitempty"`           // Blue-green deploy with current/next slots
	MaintenancePage   string         `json:"maintenance_page,omitempty"` // HTML body served as 503 during maintenance
	Timeouts          *ProxyTimeouts `json:"timeouts,omitempty"`         // Optional per-backend HAProxy timeout overrides

	// BackendProto is the protocol HAProxy speaks TO this backend. Empty is
	// HTTP/1.1, which is right for nearly everything. "h2" is cleartext
	// HTTP/2 (h2c) by prior knowledge — HAProxy does not negotiate and does
	// not fall back, so a backend that is not h2c fails outright. Set it only
	// for a backend that requires HTTP/2, such as a gRPC service. "https" is
	// HTTP/1.1 over TLS, for a backend that serves only TLS — see
	// BackendProtoHTTPS for what it does NOT check.
	BackendProto string `json:"backend_proto,omitempty"`
}

// BackendProtoH2 is cleartext HTTP/2 (h2c) to the backend.
const BackendProtoH2 = "h2"

// BackendProtoHTTPS is HTTP/1.1 over TLS to the backend, for a device that
// serves only HTTPS with a self-signed certificate (a KVM, a router UI).
//
// ⚠ The backend's certificate is NOT verified: HAProxy renders `ssl verify
// none`, and hz's derived svc:* check skips verification the same way. The
// link is encrypted but unauthenticated — anything that answers at the
// backend address is trusted. Acceptable for a device on the LAN; never use it
// for a backend reached across a network you do not control.
const BackendProtoHTTPS = "https"

// ValidBackendProto reports whether a backend_proto value is one hz knows.
func ValidBackendProto(v string) bool {
	return v == "" || v == BackendProtoH2 || v == BackendProtoHTTPS
}

// SelfBackendAddr returns the loopback address of this hz instance's own admin
// UI, derived from ListenAddr. Used by services with proxy.self so HAProxy
// routes to the local hz (correct per-instance, even in an HA fleet) without a
// hardcoded host:port.
func (c *Config) SelfBackendAddr() string {
	_, port, err := net.SplitHostPort(c.ListenAddr)
	if err != nil || port == "" {
		port = "8080"
	}
	return "127.0.0.1:" + port
}

// RoutesToHZ reports whether svc's traffic reaches this hz: a `self` service,
// or a plain proxy whose backend is hz's own listener — the older shape (a
// kiosk declared as `backend: localhost:8080`), which serves hz exactly as
// `self` does. A backend reaches hz when its port is hz's listen port and its
// host is an address that listener accepts: any loopback name or the LAN
// address when hz binds every interface; loopback only when hz binds loopback;
// exactly the bound address otherwise. Static and blue-green services never do.
//
// Used by the MFA jail (which host is the portal) and by hz doctor. Counting
// only `self` jailed peers out of a kiosk declared the older way (403 instead
// of the portal redirect, seen live 2026-11-06).
func (c *Config) RoutesToHZ(svc *Service) bool {
	if svc.Proxy == nil {
		return false
	}
	if svc.Proxy.Self {
		return true
	}
	if svc.Proxy.StaticRoot != "" || svc.Proxy.Deploy != nil {
		return false
	}
	bHost, bPort, err := net.SplitHostPort(c.ServiceBackend(svc))
	if err != nil {
		return false
	}
	lHost, lPort, err := net.SplitHostPort(strings.TrimSpace(c.EffectiveListenAddr()))
	if err != nil || lPort == "" {
		lHost, lPort = "", "8080"
	}
	if bPort != lPort {
		return false
	}
	loopbackHost := func(h string) bool {
		if strings.EqualFold(h, "localhost") {
			return true
		}
		ip := net.ParseIP(h)
		return ip != nil && ip.IsLoopback()
	}
	switch {
	case lHost == "" || lHost == "0.0.0.0" || lHost == "::":
		return loopbackHost(bHost) || (c.LocalInterface != "" && bHost == c.LocalInterface)
	case loopbackHost(lHost):
		return loopbackHost(bHost)
	default:
		return bHost == lHost
	}
}

// StaticServeAddr returns the loopback address hz binds to serve static-folder
// services, and that HAProxy backends for those services point at. Defaults to
// 127.0.0.1:8091 when StaticServePort is unset.
func (c *Config) StaticServeAddr() string {
	port := c.StaticServePort
	if port == 0 {
		port = 8091
	}
	return fmt.Sprintf("127.0.0.1:%d", port)
}

// ProxyTimeouts holds optional per-backend HAProxy timeout overrides, in
// seconds. A zero field means "inherit the HAProxy defaults section".
// These map to the timeout directives valid inside a backend block.
type ProxyTimeouts struct {
	ConnectSeconds int `json:"connect_seconds,omitempty"` // timeout connect — TCP connection to the backend
	ServerSeconds  int `json:"server_seconds,omitempty"`  // timeout server — inactivity waiting on the backend (long-running responses)
	TunnelSeconds  int `json:"tunnel_seconds,omitempty"`  // timeout tunnel — bidirectional/WebSocket connections after handshake
}

// DeployConfig enables blue-green deployment with two server slots.
// Slot A uses the port from ProxyConfig.Backend. Slot B uses NextBackend.
// Health checks use ProxyConfig.HealthCheck.Path for both slots.
// The deploy API uses Token for auth and manages drain/down/up transitions.
type DeployConfig struct {
	NextBackend    string `json:"next_backend"`              // Slot B address host:port (Slot A = ProxyConfig.Backend)
	Token          string `json:"token"`                     // Per-service deploy token
	ActiveSlot     string `json:"active_slot,omitempty"`     // "a" or "b" — which slot is currently serving (default "a")
	Balance        string `json:"balance,omitempty"`         // "first" (first listed server that is up serves; next is listed first) or "roundrobin" (even). Default "first".
	VersionNext    string `json:"version_next,omitempty"`    // Version string recorded for the next slot
	VersionCurrent string `json:"version_current,omitempty"` // Version string recorded for the current slot
}

// HealthCheck configures HAProxy health checks for a backend
type HealthCheck struct {
	Path string `json:"path"` // e.g., "/health", "/api/health"
}

// ServiceCheck configures a service health check with ntfy notifications
type ServiceCheck struct {
	Name     string `json:"name"`               // Human-readable name
	Type     string `json:"type"`               // "ping" or "http"
	Target   string `json:"target"`             // IP/hostname for ping, URL for http
	Interval int    `json:"interval,omitempty"` // Check interval in seconds (default 300)
	Enabled  bool   `json:"enabled"`            // Whether check is active (false = ignored)

	// Project attributes a standalone check; "" is global. Never set on the
	// svc:* checks the monitor derives from a service — those follow the
	// service's own Project and are not stored.
	Project string `json:"project,omitempty"`

	// InsecureTLS is set only on the svc:* check of a service whose
	// backend_proto is "https", and never stored: the probe then skips
	// certificate verification, as HAProxy does for that backend
	// (BackendProtoHTTPS). A configured check cannot set it, so an https://
	// check an operator writes always verifies.
	InsecureTLS bool `json:"-"`

	// Slots is set only on the svc:* check of a blue-green service, and never
	// stored. HAProxy serves such a service from whichever slot is healthy, so
	// a check of one address reads "failed" on a service that works. With
	// Slots, the monitor probes every slot with Type and reads ok if any
	// answers. Target is then a description, not something to dial.
	Slots []CheckSlot `json:"-"`
}

// CheckSlot is one blue-green slot as the monitor probes it.
type CheckSlot struct {
	Slot    string // "a" (ProxyConfig.Backend) or "b" (DeployConfig.NextBackend)
	Current bool   // DeployConfig.ActiveSlot names this slot: it holds the current role
	Addr    string // resolved host:port, for messages
	Target  string // what the probe dials: Addr for ping, a URL for http
}

// RemoteProbe is an hz-probe agent hz polls for an outside-in view.
//
// hz opens every connection, so this holds the agent's address and nothing
// about hz. The agent learns only what hz sends it: public hostnames and the
// public IP they should resolve to.
type RemoteProbe struct {
	Name string `json:"name"` // vantage label, used in check names

	// Mode is "push" (the agent reports to hz) or "pull" (hz dials the
	// agent). Empty means push, because that is what needs nothing inbound
	// and is what the installer configures.
	//
	// Pull needs the agent to have a public address, an open port and a
	// certificate it serves itself, plus an operator who re-pins it whenever
	// that address changes. Push needs hz to accept an authenticated POST on
	// an edge that is already public — which is the premise of the whole
	// feature, since these checks exist to verify that edge works.
	Mode string `json:"mode,omitempty"`

	URL     string `json:"url,omitempty"`     // pull only: agent base URL
	Token   string `json:"token"`             // shared token, sent as Authorization: Bearer
	Enabled bool   `json:"enabled"`           // false = ignored entirely
	Poll    int    `json:"poll,omitempty"`    // hz poll interval in seconds; 0 = 60
	Probe   int    `json:"probe,omitempty"`   // agent probe round in seconds; 0 = 60
	Timeout int    `json:"timeout,omitempty"` // per-probe timeout in seconds; 0 = 10

	// Resolvers the agent asks instead of its own. Named resolvers are what
	// make the answer mean something: a VPS's system resolver is usually a
	// caching forwarder with a view of its own.
	Resolvers []string `json:"resolvers,omitempty"`

	// PinSHA256 pins the agent's certificate by SHA-256 of its DER, for the
	// usual case of a VPS with an IP and no domain. Empty means ordinary
	// public-CA verification. Pull only — a pushing agent is a client, and
	// verifies hz's certificate rather than presenting one.
	PinSHA256 string `json:"pin_sha256,omitempty"`

	// NtfyURL is the ntfy topic the vantage alerts when it cannot report to
	// hz, and NtfyToken the optional ntfy access token for it. Both are
	// optional and both are secrets: write-only across the remotes API, and
	// kept out of the pending diff. hz hands them to THIS vantage in its push
	// reply (handleProbeReport) and to no one else; the vantage caches them,
	// because the alert exists for the time hz is down. Push only — a pulled
	// agent never dials hz, so it cannot see hz down.
	NtfyURL   string `json:"ntfy_url,omitempty"`
	NtfyToken string `json:"ntfy_token,omitempty"`
}

// Probe modes.
const (
	ProbeModePush = "push"
	ProbeModePull = "pull"
)

// ProbeMode is the entry's mode, defaulting to push.
func (r RemoteProbe) ProbeMode() string {
	if r.Mode == ProbeModePull {
		return ProbeModePull
	}
	return ProbeModePush
}

// IsPush reports whether the agent reports to hz rather than being dialled.
func (r RemoteProbe) IsPush() bool { return r.ProbeMode() == ProbeModePush }

// CurrentServer returns the host:port for the active slot.
// backend is ProxyConfig.Backend (slot A's address).
func (d *DeployConfig) CurrentServer(backend string) string {
	if d.ActiveSlot == "b" {
		return d.NextBackend
	}
	return backend
}

// InactiveServer returns the host:port for the inactive slot.
// backend is ProxyConfig.Backend (slot A's address).
func (d *DeployConfig) InactiveServer(backend string) string {
	if d.ActiveSlot == "b" {
		return backend
	}
	return d.NextBackend
}

// GenerateDeployToken creates a random 32-char hex token
func GenerateDeployToken() string {
	b := make([]byte, 16)
	rand.Read(b)
	return fmt.Sprintf("%x", b)
}

func Default() *Config {
	return &Config{
		// Core server settings
		ListenAddr: ":8080",
		KioskURL:   "https://kiosk.vpn.example.com",

		// WireGuard VPN configuration
		WGInterface:    "wg0",
		WGConfigPath:   "/etc/wireguard/wg0.conf",
		InvitesFile:    "/etc/homelab-horizon/invites.txt",
		ServerEndpoint: "vpn.example.com:51820",
		VPNRange:       "10.100.0.0/24",
		DNS:            "10.100.0.1",
		AllowedIPs:     "", // Empty = derive from VPN range + local network

		// Services configuration (Layer 2)
		Zones:            []Zone{},
		Services:         []Service{},
		PublicIP:         "",   // Auto-detected
		PublicIPInterval: 300,  // 5 minutes
		PublicIPMaxAge:   3600, // 1 hour staleness threshold

		// DNSMasq configuration
		DNSMasqEnabled:    true,
		DNSMasqConfigPath: "/etc/dnsmasq.d/wg-vpn.conf",
		DNSMasqHostsPath:  "/etc/dnsmasq.d/wg-hosts.conf",
		DNSMasqInterfaces: []string{},
		UpstreamDNS:       []string{"1.1.1.1", "8.8.8.8", "8.8.4.4"},
		LocalInterface:    "", // Auto-detected from eth0 or falls back to VPN server IP

		// HAProxy configuration
		HAProxyEnabled:       false,
		HAProxyConfigPath:    "/etc/haproxy/haproxy.cfg",
		HAProxyHTTPPort:      80,
		HAProxyHTTPSPort:     443,
		HAProxyMetricsPort:   8405,
		HAProxyTLSMinVersion: TLSMinDefault,
		StaticServePort:      8091,

		// SSL/Let's Encrypt configuration
		SSLEnabled:        false,
		SSLCertDir:        "/etc/letsencrypt",
		SSLHAProxyCertDir: "/etc/haproxy/certs",

		// Service monitoring
		NtfyURL:       "",
		ServiceChecks: []ServiceCheck{},
	}
}

// Find locates a config file from search paths, returns path and whether it exists
func Find() (string, bool) {
	for _, p := range SearchPaths {
		if _, err := os.Stat(p); err == nil {
			return p, true
		}
	}
	return SearchPaths[0], false // default to first path for creation
}

// stripJSONCComments removes // comments from JSONC content
func stripJSONCComments(data []byte) []byte {
	var buf bytes.Buffer
	lines := bytes.Split(data, []byte("\n"))
	for _, line := range lines {
		trimmed := bytes.TrimSpace(line)
		if bytes.HasPrefix(trimmed, []byte("//")) {
			continue
		}
		line = stripInlineComment(line)
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// stripInlineComment removes trailing // comments, respecting quoted strings
func stripInlineComment(line []byte) []byte {
	inString := false
	escaped := false
	for i := 0; i < len(line); i++ {
		if escaped {
			escaped = false
			continue
		}
		switch line[i] {
		case '\\':
			escaped = true
		case '"':
			inString = !inString
		case '/':
			if !inString && i+1 < len(line) && line[i+1] == '/' {
				return bytes.TrimRight(line[:i], " \t")
			}
		}
	}
	return line
}

// LoadFromJSON parses config JSON (with JSONC comment support), overlaying on defaults
func LoadFromJSON(data []byte) (*Config, error) {
	cfg := Default()
	data = stripJSONCComments(data)
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	if err := cfg.MigrateLegacyBuilders(); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	if err := cfg.MigrateLegacyMachineHZ(); err != nil {
		return nil, fmt.Errorf("parsing config: %w", err)
	}
	cfg.MigrateInstanceDNSGrants()
	cfg.MigrateForeverSessions()
	return cfg, nil
}

// Load reads config from path, overlaying on defaults
// Supports JSONC format (JSON with // comments)
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Default(), nil // just use defaults
		}
		return nil, err
	}
	return LoadFromJSON(data)
}

// LoadAuto finds and loads config from standard paths.
// If HZ_CONFIG env var is set, it is parsed as JSON config directly.
func LoadAuto() (*Config, string, error) {
	if envCfg := os.Getenv("HZ_CONFIG"); envCfg != "" {
		cfg, err := LoadFromJSON([]byte(envCfg))
		if err != nil {
			return nil, "", fmt.Errorf("parsing HZ_CONFIG: %w", err)
		}
		path := SearchPaths[0] // default save path
		slog.Info("loaded config from HZ_CONFIG environment variable")
		return cfg, path, nil
	}

	path, found := Find()
	cfg, err := Load(path)
	if err != nil {
		return nil, "", err
	}
	if !found {
		slog.Info("no config file found, using defaults", "create_at", path)
	} else {
		slog.Info("loaded config", "path", path)
	}
	return cfg, path, nil
}

func Save(path string, cfg *Config) error {
	// A config decoded without LoadFromJSON (a backup restore) still carries
	// the pre-B3 `machines[].hz` marker, captured by UnmarshalJSON. It is
	// migrated FIRST, before ValidateEnvironments reads an Upstream against
	// the instances — the instance token in use keeps its digest.
	if err := cfg.MigrateLegacyMachineHZ(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Same reason: a restored config predating N4h has TLS domains and no
	// DNS grant, which ValidateHZInstances below refuses.
	cfg.MigrateInstanceDNSGrants()
	// Same reason: a restored config may still carry forever MFA sessions
	// (expiry 0); each becomes a per-device grant, never a dropped session.
	cfg.MigrateForeverSessions()
	// Refuse to write a config whose project tree does not hold together. Save is the
	// one chokepoint every writer goes through, so a bad parent or a service naming a
	// project that does not exist is caught here rather than surfacing later as an
	// empty grouping that looks like "nothing is in that project".
	if err := cfg.ValidateProjects(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Same chokepoint, same reason: an environment naming a project that does not exist,
	// or a service pointing at a rung nobody declared, reads later as an empty
	// environment rather than a wrong one.
	if err := cfg.ValidateEnvironments(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Feeds are checked beside the tree, not inside it: the tree has to hold
	// together before a feed can be resolved through it, and a half-declared
	// feed reaches a machine as a sources entry that cannot fetch.
	if err := cfg.ValidateFeeds(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Machines, same chokepoint. A duplicate name would make two records answer
	// to one agent credential, and a machine that bridges segments without a
	// reason is the one thing architecture.md refuses to let pass silently —
	// both are cheaper to refuse at the write than to explain from a screen.
	if err := cfg.ValidateMachines(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Segments, same chokepoint. Two of these checks cannot be made anywhere
	// else and are silent when they fail: overlapping ranges give a machine in
	// both two routes for one prefix and one of them wins, and two segments on
	// one interface collide on the box rather than here. Both are cheaper to
	// refuse at the write than to debug from a network that half works.
	if err := cfg.ValidateSegments(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Recovery recipients, same chokepoint. A recipient whose public key does
	// not parse is a wrap that cannot be produced, and the moment that is
	// discovered is the moment somebody is trying to recover — so it is refused
	// at the write instead.
	if err := cfg.ValidateRecoveryRecipients(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Delegations, same chokepoint. A record, service domain or sub_zone below a
	// delegated name is written to a zone no resolver reads for it — silent at
	// the write, and the delegated zone's owner never sees it.
	if err := cfg.ValidateDelegations(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// The nested-hz upstream, same chokepoint: a URL with no host or a rung
	// listed twice is a puller that cannot start or two pullers for one cache.
	if err := cfg.ValidateUpstream(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Build agents, same chokepoint: an agent registered for a project nobody
	// declared, or a name outside the charset, is refused at the write. A
	// config decoded without LoadFromJSON (a backup restore) still carries the
	// legacy `builders` key, so it is migrated here first.
	if err := cfg.MigrateLegacyBuilders(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if err := cfg.ValidateBuildAgents(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// VPN destination limits, same chokepoint: an entry that does not parse
	// would be enforced as "nothing" (DestinationLimitFor fails closed).
	if err := cfg.ValidateDestinations(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	// Hz instances, same chokepoint (migrated at the top of Save).
	if err := cfg.ValidateHZInstances(); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	dir := filepath.Dir(path)
	if dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("creating config directory: %w", err)
		}
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}

// GetInterfaceIP returns the first IPv4 address of the specified network interface
func GetInterfaceIP(ifaceName string) (string, error) {
	iface, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return "", err
	}

	addrs, err := iface.Addrs()
	if err != nil {
		return "", err
	}

	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok {
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				return ip4.String(), nil
			}
		}
	}
	return "", fmt.Errorf("no IPv4 address found on %s", ifaceName)
}

// DetectDefaultInterface returns the name of the network interface used for the default route.
func DetectDefaultInterface() string {
	data, err := os.ReadFile("/proc/net/route")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		// Destination 00000000 = default route
		if len(fields) >= 2 && fields[1] == "00000000" {
			return fields[0]
		}
	}
	return ""
}

// DetectLocalInterface attempts to detect the local interface IP
// Uses the default route interface, falls back to eth0, then VPN range
func (c *Config) DetectLocalInterface() string {
	// Try the default route interface first
	if iface := DetectDefaultInterface(); iface != "" {
		if ip, err := GetInterfaceIP(iface); err == nil {
			return ip
		}
	}

	// Try eth0 as fallback
	if ip, err := GetInterfaceIP("eth0"); err == nil {
		return ip
	}

	// Fall back to VPN server IP (first IP in VPN range, typically .1)
	if c.VPNRange != "" {
		parts := strings.Split(c.VPNRange, "/")
		if len(parts) > 0 {
			base := strings.TrimSuffix(parts[0], ".0")
			return base + ".1"
		}
	}

	return "10.100.0.1" // Last resort default
}

// EnsureLocalInterface sets LocalInterface if not already configured
func (c *Config) EnsureLocalInterface() {
	if c.LocalInterface == "" {
		c.LocalInterface = c.DetectLocalInterface()
	}
}

// GetLocalNetworkCIDR attempts to get the CIDR for the local network interface
func GetLocalNetworkCIDR(ifaceName string) string {
	iface, err := net.InterfaceByName(ifaceName)
	if err != nil {
		return ""
	}

	addrs, err := iface.Addrs()
	if err != nil {
		return ""
	}

	for _, addr := range addrs {
		if ipNet, ok := addr.(*net.IPNet); ok {
			if ip4 := ipNet.IP.To4(); ip4 != nil {
				// Return the network CIDR (e.g., 192.168.1.0/24)
				ones, _ := ipNet.Mask.Size()
				network := ip4.Mask(ipNet.Mask)
				return fmt.Sprintf("%s/%d", network.String(), ones)
			}
		}
	}
	return ""
}

// DeriveAllowedIPs returns AllowedIPs based on VPN range and local network
// This restricts VPN traffic to only internal networks, not all internet traffic
func (c *Config) DeriveAllowedIPs() string {
	var cidrs []string

	// Always include VPN range
	if c.VPNRange != "" {
		cidrs = append(cidrs, c.VPNRange)
	}

	// Try to detect local network from the default route interface, then fall back to eth0
	iface := DetectDefaultInterface()
	if iface == "" {
		iface = "eth0"
	}
	if localCIDR := GetLocalNetworkCIDR(iface); localCIDR != "" {
		// Don't duplicate if it's the same as VPN range
		if localCIDR != c.VPNRange {
			cidrs = append(cidrs, localCIDR)
		}
	}

	if len(cidrs) == 0 {
		return "10.100.0.0/24" // Fallback
	}

	return strings.Join(cidrs, ", ")
}

// GetAllowedIPs returns AllowedIPs, deriving it if not explicitly set
func (c *Config) GetAllowedIPs() string {
	if c.AllowedIPs != "" {
		return c.AllowedIPs
	}
	return c.DeriveAllowedIPs()
}

// GetPeerProfile returns the routing profile for a peer, defaulting to "lan-access"
func (c *Config) GetPeerProfile(name string) string {
	if c.VPNProfiles != nil {
		if p, ok := c.VPNProfiles[name]; ok && p != "" {
			return p
		}
	}
	return ProfileLanAccess
}

// SetPeerProfile sets the routing profile for a peer
func (c *Config) SetPeerProfile(name, profile string) {
	if c.VPNProfiles == nil {
		c.VPNProfiles = make(map[string]string)
	}
	if profile == "" || profile == ProfileLanAccess {
		delete(c.VPNProfiles, name)
	} else {
		c.VPNProfiles[name] = profile
	}
}

// RenamePeerProfile updates the profile map key when a peer is renamed
func (c *Config) RenamePeerProfile(oldName, newName string) {
	if p, ok := c.VPNProfiles[oldName]; ok {
		delete(c.VPNProfiles, oldName)
		c.VPNProfiles[newName] = p
	}
	if dl, ok := c.VPNDestinations[oldName]; ok {
		delete(c.VPNDestinations, oldName)
		c.VPNDestinations[newName] = dl
	}
}

// DeletePeerProfile removes the profile entry for a peer
func (c *Config) DeletePeerProfile(name string) {
	if c.VPNProfiles != nil {
		delete(c.VPNProfiles, name)
	}
	c.ClearDestinationLimit(name)
}

// PeerProject is the project a VPN client is attributed to; "" is global.
func (c *Config) PeerProject(name string) string {
	return c.VPNProjects[name]
}

// SetPeerProject attributes a VPN client, or with "" makes it global. The
// name is not checked here — ValidateProjects checks it on Save, and a caller
// that must refuse before a side effect (creating the wg0.conf peer) calls
// CheckProjectRef first.
//
// COPY ON WRITE: a Config is copied shallowly by updateConfig, so writing into
// the existing map would change the config another goroutine is serving.
func (c *Config) SetPeerProject(name, project string) {
	next := make(map[string]string, len(c.VPNProjects)+1)
	for k, v := range c.VPNProjects {
		next[k] = v
	}
	if project == "" {
		delete(next, name)
	} else {
		next[name] = project
	}
	if len(next) == 0 {
		next = nil
	}
	c.VPNProjects = next
}

// RenamePeerProject carries a client's attribution across a rename. Without it
// a renamed client silently becomes global.
func (c *Config) RenamePeerProject(oldName, newName string) {
	p, ok := c.VPNProjects[oldName]
	if !ok || oldName == newName {
		return
	}
	c.SetPeerProject(oldName, "")
	c.SetPeerProject(newName, p)
}

// DeletePeerProject clears a deleted client's attribution, so a later client
// reusing the name does not inherit an owner nobody gave it.
func (c *Config) DeletePeerProject(name string) {
	if _, ok := c.VPNProjects[name]; ok {
		c.SetPeerProject(name, "")
	}
}

// CheckProjectRef refuses a non-empty project that is not declared, naming the
// ones that are. "" is legal and means global. For handlers that must refuse
// before a side effect Save cannot undo.
func (c *Config) CheckProjectRef(project string) error {
	if project == "" || c.hasProject(project) {
		return nil
	}
	return fmt.Errorf("no project %q — attribute to a declared project, or leave it empty for global%s", project, c.projectHint())
}

// IsPeerMFAJailed reports whether a peer is MFA-jailed: MFA is on and
// MFAExemption names no reason it is not.
func (c *Config) IsPeerMFAJailed(name string) bool {
	if !c.VPNMFAEnabled {
		return false
	}
	return c.MFAExemption(name) == ""
}

// GetJailedPeers returns a set of peer names that are currently MFA-jailed.
func (c *Config) GetJailedPeers() map[string]bool {
	jailed := make(map[string]bool)
	if !c.VPNMFAEnabled {
		return jailed
	}
	for _, p := range c.WGPeers {
		if c.IsPeerMFAJailed(p.Name) {
			jailed[p.Name] = true
		}
	}
	return jailed
}

// MFAInactivityFloorMinutes is the lowest inactivity timeout hz accepts.
//
// The counters behind this are sampled once a minute by the MFA pruner, so a
// window of one or two minutes would mostly measure sampling granularity —
// a peer active twice either side of a sample boundary can look quiet in
// between. Five minutes is several samples wide, so a single missed or late
// tick cannot re-jail somebody who never went away.
//
// This used to be justified by WireGuard's rekey interval, back when idleness
// was read from handshake times. That mechanism could not detect idleness at
// all; the floor survives it for the reason above.
const MFAInactivityFloorMinutes = 5

// MFAInactivityTimeout is the configured inactivity window, or zero when off.
func (c *Config) MFAInactivityTimeout() time.Duration {
	if c.VPNMFAInactivityMinutes < MFAInactivityFloorMinutes {
		return 0
	}
	return time.Duration(c.VPNMFAInactivityMinutes) * time.Minute
}

// StaleMFASessions returns the peers whose MFA session should be revoked for
// inactivity, given each peer's last handshake by peer NAME.
//
// Keyed by name rather than public key because peers live in the WireGuard
// config rather than here; the caller already holds both and resolving it there
// keeps this a decision rather than a lookup.
//
// A peer with no recorded handshake is left alone rather than revoked. Zero
// means "never since this interface came up", which is what every peer reports
// after a WireGuard restart — revoking on it would clear every session on the
// box the moment wg0 bounced. A peer with no tunnel cannot reach anything
// anyway, so its jail state is moot until it handshakes again.
//
// A forever device is included: the forever session it replaced was revoked
// for inactivity too, and the timeout is what PCI DSS 8.2.8 measures (re-auth
// after idling), so an operator who set one keeps it for every person's
// device. With the timeout off (the default) nothing here applies.
func (c *Config) StaleMFASessions(lastByPeer map[string]time.Time, now time.Time) []string {
	timeout := c.MFAInactivityTimeout()
	if timeout == 0 || len(c.VPNMFASessions)+len(c.VPNForeverDevices) == 0 {
		return nil
	}

	names := make([]string, 0, len(c.VPNMFASessions)+len(c.VPNForeverDevices))
	for name := range c.VPNMFASessions {
		names = append(names, name)
	}
	for name := range c.VPNForeverDevices {
		if _, dup := c.VPNMFASessions[name]; !dup {
			names = append(names, name)
		}
	}
	stale := make([]string, 0, len(names))
	for _, name := range names {
		last, ok := lastByPeer[name]
		if !ok || last.IsZero() {
			continue
		}
		if now.Sub(last) > timeout {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	return stale
}

// SetMFASession sets an MFA session for a peer with the given expiry timestamp.
// Use expiry=0 for a permanent session.
func (c *Config) SetMFASession(name string, expiry int64) {
	if c.VPNMFASessions == nil {
		c.VPNMFASessions = make(map[string]int64)
	}
	c.VPNMFASessions[name] = expiry
}

// ClearMFASession removes a peer's MFA session.
func (c *Config) ClearMFASession(name string) {
	if c.VPNMFASessions != nil {
		delete(c.VPNMFASessions, name)
	}
}

// SAQ levels for PCISAQLevel.
//
// Which self-assessment questionnaire an operator is validating against decides
// which requirements they are answerable for. SAQ A is a few dozen questions
// for a merchant who has fully outsourced payment handling; SAQ A-EP is ~140
// for one whose site can affect the payment page without ever seeing card data;
// SAQ D is the full standard. Showing an SAQ A merchant a finding about audit
// log retention is noise — Requirement 10 is not in their questionnaire at all.
const (
	SAQNone = ""     // no level declared: report every control hz knows
	SAQA    = "a"    // fully outsourced payments
	SAQAEP  = "a-ep" // partially outsourced; the site can affect the payment page
	SAQD    = "d"    // the full standard
)

// EffectiveSAQLevel normalises the declared level, defaulting to none.
func (c *Config) EffectiveSAQLevel() string {
	switch c.PCISAQLevel {
	case SAQA, SAQAEP, SAQD:
		return c.PCISAQLevel
	}
	return SAQNone
}

// PCI scope values for Service.PCIScope.
const (
	PCIScopeOut       = "out"       // default: not in the CDE
	PCIScopeConnected = "connected" // can reach the CDE
	PCIScopeCDE       = "cde"       // stores, processes or transmits account data
)

// EffectivePCIScope normalises the declared scope, defaulting to out.
func (s *Service) EffectivePCIScope() string {
	switch s.PCIScope {
	case PCIScopeCDE, PCIScopeConnected:
		return s.PCIScope
	}
	return PCIScopeOut
}

// InPCIScope reports whether a service is assessed at all.
func (s *Service) InPCIScope() bool {
	return s.EffectivePCIScope() != PCIScopeOut
}

// PCIScopedServices returns the services declared in or connected to the CDE.
func (c *Config) PCIScopedServices() []Service {
	var out []Service
	for _, svc := range c.Services {
		if svc.InPCIScope() {
			out = append(out, svc)
		}
	}
	return out
}

// LocalDNSRecord is one operator-authored DNS answer.
type LocalDNSRecord struct {
	// Name is the hostname. A bare label ("desktop") is served as-is, which
	// is what a phone or a Linux box asks for; macOS finds the same machine
	// over mDNS without this, which is exactly why an operator can be the
	// only one on the network who cannot reach it by name.
	Name string `json:"name"`
	IP   string `json:"ip"`

	// Wildcard also answers for every subdomain of Name.
	//
	// Off by default because it is the surprising behaviour: dnsmasq's
	// `address=/name/ip` matches the name AND everything under it, so a
	// record for "example.com" quietly captures every host in the domain.
	// That is occasionally what you want and rarely what you meant.
	Wildcard bool `json:"wildcard,omitempty"`

	// Comment is why this record exists, which is the thing nobody can
	// reconstruct in six months.
	Comment string `json:"comment,omitempty"`
}

// Normalized returns the record with its name lowercased and trimmed, which is
// how it is compared and written.
func (r LocalDNSRecord) Normalized() LocalDNSRecord {
	r.Name = strings.ToLower(strings.TrimSpace(r.Name))
	r.IP = strings.TrimSpace(r.IP)
	r.Comment = strings.TrimSpace(r.Comment)
	return r
}

// Validate reports why a record cannot be served, or nil.
//
// IP must be a literal address: dnsmasq answers with one, so a name here would
// have nothing to answer. A host reference ("@nas") is accepted as a SHAPE and
// resolved before this runs — see Config.ResolveLocalDNSRecord, which is what
// every caller with a config in hand uses.
func (r LocalDNSRecord) Validate() error {
	r = r.Normalized()
	switch {
	case r.Name == "":
		return errors.New("name is required")
	case IsHostRef(r.IP):
		return fmt.Errorf("%q is an unresolved host reference; resolve it against the declared hosts before serving it", r.IP)
	case net.ParseIP(r.IP) == nil:
		return fmt.Errorf("%q is not an IP address; local records answer with an address, not another name", r.IP)
	case strings.ContainsAny(r.Name, " 	/"):
		return fmt.Errorf("%q is not a hostname", r.Name)
	}
	return nil
}

// ResolveLocalDNSRecord normalizes a record and resolves a host reference in
// its IP, returning the record as it will be served.
//
// This is the form every consumer wants: the derive path calls it and drops
// what it refuses, the write path calls it and reports what it refuses. A bare
// record.Validate() only sees the shape, and a reference has the wrong shape by
// construction.
func (c *Config) ResolveLocalDNSRecord(r LocalDNSRecord) (LocalDNSRecord, error) {
	r = r.Normalized()
	ip, err := c.ResolveHostRef(r.IP)
	if err != nil {
		return r, err
	}
	r.IP = ip
	return r, r.Validate()
}

// LocalDNSConflicts returns the local records that shadow a name hz already
// derives from a service.
//
// Not an error: overriding a service's own name is a legitimate reason to want
// this feature — pointing a public domain at a LAN address for clients inside
// is the textbook split-horizon case. But it is worth showing, because the
// alternative is an operator wondering why their service moved.
func (c *Config) LocalDNSConflicts() map[string]string {
	derived := c.deriveServiceDNSMappings()
	out := map[string]string{}
	for _, r := range c.LocalDNSRecords {
		r = r.Normalized()
		if ip, ok := derived[r.Name]; ok && ip != r.IP {
			out[r.Name] = ip
		}
	}
	return out
}

// RateLimit configures edge request limiting.
//
// Deliberately coarse: one stick-table with one window, and a per-service
// request threshold compared against it. HAProxy tracks the rate per source IP
// in that window, so this catches volume rather than patterns — which is the
// tier that was missing, not a WAF.
type RateLimit struct {
	Enabled bool `json:"enabled"`

	// WindowSeconds is the period rates are measured over. One window for the
	// whole gateway, because each distinct window costs another stick-table
	// and the difference between 10s and 15s is not worth that.
	WindowSeconds int `json:"window_seconds,omitempty"`

	// Requests is the default threshold per source IP per window. A service
	// may override it; zero means unlimited.
	Requests int `json:"requests,omitempty"`

	// ExemptLocal skips limiting for RFC1918 and loopback sources, which is
	// the default: rate-limiting your own LAN and VPN traffic mostly means
	// throttling yourself, and the admin UI lives behind the same frontend.
	// Turn it off when the inside is not trusted either.
	ExemptLocal *bool `json:"exempt_local,omitempty"`
}

// Rate limit defaults. Ten seconds is short enough to catch a burst and long
// enough that a page loading twenty assets does not trip it.
const (
	DefaultRateWindowSeconds = 10
	DefaultRateRequests      = 100
)

// EffectiveWindowSeconds returns the measurement window.
func (r *RateLimit) EffectiveWindowSeconds() int {
	if r == nil || r.WindowSeconds <= 0 {
		return DefaultRateWindowSeconds
	}
	return r.WindowSeconds
}

// EffectiveRequests returns the default threshold.
func (r *RateLimit) EffectiveRequests() int {
	if r == nil || r.Requests <= 0 {
		return DefaultRateRequests
	}
	return r.Requests
}

// ExemptsLocal reports whether internal sources skip limiting.
func (r *RateLimit) ExemptsLocal() bool {
	if r == nil || r.ExemptLocal == nil {
		return true
	}
	return *r.ExemptLocal
}

// RateLimitActive reports whether the edge should emit limiting rules at all.
func (c *Config) RateLimitActive() bool {
	if c.RateLimit == nil || !c.RateLimit.Enabled {
		return false
	}
	// A global threshold, or at least one service that sets its own: without
	// either, the rules would track traffic and never deny anything.
	if c.RateLimit.Requests > 0 {
		return true
	}
	for _, svc := range c.Services {
		if svc.Proxy != nil && svc.Proxy.RateLimitRequests > 0 {
			return true
		}
	}
	return false
}

// AccountPolicy holds the opt-in account rules.
//
// Defaults are deliberately split. Lockout and password reuse are on, because
// they only ever act on someone doing something wrong and cost a correct user
// nothing. Idle timeout and password expiry are off, because both log people
// out of a working session and neither should arrive unannounced with an
// upgrade — the PCI controls report them as unmet until an operator decides.
type AccountPolicy struct {
	// IdleMinutes signs an account out after this long without a request.
	// Zero disables it; the absolute session lifetime still applies.
	// PCI DSS 8.2.8 wants 15.
	IdleMinutes int `json:"idle_minutes,omitempty"`

	// MaxFailedAttempts locks an account after this many consecutive failures.
	// PCI DSS 8.3.4 wants no more than 10.
	MaxFailedAttempts int `json:"max_failed_attempts,omitempty"`
	// LockoutMinutes is how long the lock lasts. 8.3.4 wants at least 30.
	LockoutMinutes int `json:"lockout_minutes,omitempty"`

	// PasswordMaxAgeDays forces a change after this long. Zero disables it.
	// 8.3.9 wants 90 when a password is the only factor — which is why the
	// control reports met for an account that also holds a second factor.
	PasswordMaxAgeDays int `json:"password_max_age_days,omitempty"`

	// PasswordHistory is how many previous passwords may not be reused.
	// 8.3.7 wants 4.
	PasswordHistory int `json:"password_history,omitempty"`
}

// Policy defaults. Applied by the accessors below rather than written into the
// config on load, so an unset field stays unset on disk and the default can
// move without rewriting everyone's file.
const (
	DefaultMaxFailedAttempts = 10
	DefaultLockoutMinutes    = 30
	DefaultPasswordHistory   = 4
)

// EffectiveMaxFailedAttempts returns the lockout threshold, or the default.
// Negative disables lockout entirely, which is a choice an operator can make
// but has to make explicitly.
func (p AccountPolicy) EffectiveMaxFailedAttempts() int {
	if p.MaxFailedAttempts == 0 {
		return DefaultMaxFailedAttempts
	}
	if p.MaxFailedAttempts < 0 {
		return 0
	}
	return p.MaxFailedAttempts
}

// EffectiveLockoutMinutes returns how long a lock lasts, or the default.
func (p AccountPolicy) EffectiveLockoutMinutes() int {
	if p.LockoutMinutes <= 0 {
		return DefaultLockoutMinutes
	}
	return p.LockoutMinutes
}

// EffectivePasswordHistory returns how many old passwords are barred.
func (p AccountPolicy) EffectivePasswordHistory() int {
	if p.PasswordHistory == 0 {
		return DefaultPasswordHistory
	}
	if p.PasswordHistory < 0 {
		return 0
	}
	return p.PasswordHistory
}

// OIDCConfig configures hz as an OpenID Connect relying party.
type OIDCConfig struct {
	Enabled bool `json:"enabled"`

	// Issuer is the provider's base URL; discovery hangs off it. Everything
	// else -- endpoints, JWKS -- is read from the provider rather than
	// configured here, because a hand-copied endpoint that disagrees with the
	// discovery document fails in ways nobody can debug from the UI.
	Issuer       string `json:"issuer"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`

	// Name is what the login button says ("Sign in with Authentik").
	Name string `json:"name,omitempty"`

	// Scopes beyond the openid/profile/email baseline -- typically the one
	// that carries groups, which varies by provider.
	Scopes []string `json:"scopes,omitempty"`

	// GroupsClaim names the ID token claim holding group membership.
	GroupsClaim string `json:"groups_claim,omitempty"`
	// AdminGroups grants admin. Empty means every authenticated user who
	// passes AllowedGroups is an admin, which is only reasonable on a
	// provider dedicated to this gateway.
	AdminGroups []string `json:"admin_groups,omitempty"`
	// AllowedGroups gates access entirely. Empty means any account the
	// provider authenticates may sign in -- correct for a private IdP, wrong
	// for a shared one, so it is worth stating rather than defaulting.
	AllowedGroups []string `json:"allowed_groups,omitempty"`

	// AutoProvision creates a local user on first successful sign-in. With it
	// off, someone must already have an account for SSO to attach to, which
	// is how an operator keeps the account list a deliberate thing.
	AutoProvision bool `json:"auto_provision,omitempty"`

	// AllowedEmailDomains gates on the domain of a VERIFIED email claim.
	// Empty means no domain gate.
	//
	// This exists because group claims are not universal: Google Workspace
	// sends no groups by default, so AllowedGroups cannot gate it at all. A
	// domain is what that provider does assert.
	//
	// On its own a domain is weak — a consumer account can carry a company
	// address, and a multi-tenant provider may pass an email nobody verified
	// — so pair it with RequiredClaims (Workspace: hd) on any provider that
	// is not exclusively yours.
	AllowedEmailDomains []string `json:"allowed_email_domains,omitempty"`

	// RequiredClaims demands a claim carry one of the listed values, for
	// providers that assert tenancy outside the groups claim: Google
	// Workspace's `hd`, or a tenant id. Every entry must match.
	RequiredClaims map[string][]string `json:"required_claims,omitempty"`
}

// OIDCReady reports whether single sign-on can be offered, and why not.
//
// Requires an https admin_url for the same reason passkeys do: the redirect
// URI is derived from it, and a provider will not redirect to a URL that was
// guessed from a request host.
func (c *Config) OIDCReady() (bool, string) {
	if c.OIDC == nil || !c.OIDC.Enabled {
		return false, ""
	}
	switch {
	case strings.TrimSpace(c.OIDC.Issuer) == "":
		return false, "oidc.issuer is not set"
	case strings.TrimSpace(c.OIDC.ClientID) == "":
		return false, "oidc.client_id is not set"
	case strings.TrimSpace(c.AdminURL) == "":
		return false, "admin_url is not set, so there is no redirect URI to give the provider"
	case !strings.HasPrefix(strings.TrimSpace(c.AdminURL), "https://"):
		return false, "admin_url must be https for an OIDC redirect"
	}
	return true, ""
}

// OIDCRedirectURI is the callback the provider must have registered.
func (c *Config) OIDCRedirectURI() string {
	return strings.TrimRight(strings.TrimSpace(c.AdminURL), "/") + "/api/v1/auth/oidc/callback"
}

// OIDCDisplayName is the label for the login button.
func (c *Config) OIDCDisplayName() string {
	if c.OIDC != nil && strings.TrimSpace(c.OIDC.Name) != "" {
		return c.OIDC.Name
	}
	return "single sign-on"
}

// SetListenOverride applies a start-option bind for this run.
func (c *Config) SetListenOverride(addr string) {
	c.listenOverride = strings.TrimSpace(addr)
}

// ListenOverride returns the start-option bind, or empty.
func (c *Config) ListenOverride() string { return c.listenOverride }

// SetNoVPNListen applies --no-vpn-listen for this run.
func (c *Config) SetNoVPNListen(off bool) { c.noVPNListen = off }

// NoVPNListen reports --no-vpn-listen.
func (c *Config) NoVPNListen() bool { return c.noVPNListen }

// VPNListenEnabled reports whether hz may add its VPN listener: on unless
// vpn_listen is false or --no-vpn-listen was given. Whether one is actually
// added also depends on the primary bind (server.vpnListenTarget).
func (c *Config) VPNListenEnabled() bool {
	if c.noVPNListen {
		return false
	}
	return c.VPNListen == nil || *c.VPNListen
}

// EffectiveListenAddr is the address hz actually binds: the start option when
// given, otherwise the configured one.
//
// Everything that reasons about where hz listens must use this rather than
// ListenAddr — a compliance control reporting the file's value while the
// process is bound somewhere else is worse than not reporting at all.
func (c *Config) EffectiveListenAddr() string {
	if c.listenOverride != "" {
		return c.listenOverride
	}
	return c.ListenAddr
}

// AdminBoundToLoopback reports whether hz's own listener is reachable only
// from the machine itself.
//
// This is what decides PCI DSS 2.2.7 for hz. The admin UI speaks plain HTTP:
// that is fine when the only way to reach it is through HAProxy's TLS
// frontend, because the cleartext hop is loopback and never touches a network.
// It is a finding when hz binds a LAN address, because then the admin
// interface — and its session cookie — cross the wire in the clear.
func (c *Config) AdminBoundToLoopback() bool {
	addr := strings.TrimSpace(c.EffectiveListenAddr())
	if addr == "" {
		return false
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")

	// ":8080" and "0.0.0.0:8080" both mean every interface.
	if host == "" || host == "0.0.0.0" || host == "::" || host == "*" {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// AdminAccessEncrypted decides PCI DSS 2.2.7 for hz: is every way to reach hz's
// plain-HTTP listener encrypted?
//
// Two paths count, and the operator decided the second (2026-09-29):
//   - loopback: the only route in is HAProxy's TLS frontend; the cleartext
//     hop never touches a network (AdminBoundToLoopback).
//   - the WireGuard address: traffic arrives over wg0, encrypted by WireGuard
//     (ChaCha20-Poly1305). The VPN listener binds ONLY this address — never
//     0.0.0.0, pinned by TestTheVPNListenerNeverBindsEveryInterface — so it
//     never makes this false; a primary bound to the WG address counts too.
//
// Anything else — every interface, or a LAN address — is a finding.
func (c *Config) AdminAccessEncrypted(wgIP string) bool {
	if c.AdminBoundToLoopback() {
		return true
	}
	wgIP = strings.TrimSpace(wgIP)
	if wgIP == "" {
		return false
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(c.EffectiveListenAddr()))
	if err != nil {
		return false
	}
	return strings.Trim(strings.TrimSpace(host), "[]") == wgIP
}

// UsersDBPath is the configured identity store path, or the default.
func (c *Config) UsersDBPath() string {
	if strings.TrimSpace(c.UsersDB) != "" {
		return c.UsersDB
	}
	return "/var/lib/homelab-horizon/hz.db"
}

// TLS floor values accepted for HAProxyTLSMinVersion.
const (
	TLSMinDefault = "TLSv1.2"
)

// ValidTLSMinVersions are the values HAProxy accepts for ssl-min-ver. 1.0 and
// 1.1 are listed because hz reports configuration truthfully rather than
// refusing it — an operator with a legacy client may need them, and the
// control metric will say so rather than the config silently lying.
var ValidTLSMinVersions = []string{"TLSv1.0", "TLSv1.1", "TLSv1.2", "TLSv1.3"}

// TLSMinVersion returns the configured floor, defaulting to TLSv1.2.
func (c *Config) TLSMinVersion() string {
	for _, v := range ValidTLSMinVersions {
		if c.HAProxyTLSMinVersion == v {
			return v
		}
	}
	return TLSMinDefault
}

// TLSFloorMeetsPCI reports whether the floor is TLS 1.2 or better, which is
// what PCI DSS 4.2.1 requires.
func (c *Config) TLSFloorMeetsPCI() bool {
	switch c.TLSMinVersion() {
	case "TLSv1.2", "TLSv1.3":
		return true
	}
	return false
}

// MFA scope modes. See Config.VPNMFAScope.
const (
	MFAScopeAdminsExempt = "admins-exempt" // default; VPN admins bypass the jail
	MFAScopeAll          = "all"           // nobody is exempt, admins included
)

// DefaultMFADurations is the session-duration allowlist when the operator has
// not set one.
var DefaultMFADurations = []string{"2h", "4h", "8h"}

// MFADurations is the session durations a peer may request: the operator's
// list (or the default), never "forever". A device that stays unlocked is an
// admin's per-device grant (VPNForeverDevices), not something a person picks
// at verify; an operator list that still names "forever" has it dropped here.
// If that leaves nothing (the operator allowed only "forever"), the default
// list applies, so a person can still verify.
func (c *Config) MFADurations() []string {
	if out := c.mfaDurationsFrom(c.VPNMFADurations); len(out) > 0 {
		return out
	}
	return c.mfaDurationsFrom(DefaultMFADurations)
}

func (c *Config) mfaDurationsFrom(allowed []string) []string {
	out := make([]string, 0, len(allowed))
	for _, d := range allowed {
		if d == "forever" {
			continue
		}
		out = append(out, d)
	}
	return out
}

// MFAException is a time-limited bypass of the MFA jail for one peer.
//
// Expires is mandatory and always in the future when granted — PCI DSS 8.5.1
// allows a bypass only "on an exception basis, for a limited time period",
// and a field that can express "never" would be used that way. Reason is
// mandatory for the same reason: an exception nobody had to justify is a
// standing bypass with extra steps.
type MFAException struct {
	Expires   int64  `json:"expires"`              // unix seconds; never 0
	Reason    string `json:"reason"`               // why, for the audit trail
	GrantedAt int64  `json:"granted_at,omitempty"` // unix seconds
	GrantedBy string `json:"granted_by,omitempty"` // best-effort attribution
}

// Passkey is one stored WebAuthn credential, in a form that survives a JSON
// round-trip through config.json. Binary fields are base64 so the file stays
// readable and diffable; the webauthn library's own struct is not stable
// enough to persist directly.
type Passkey struct {
	Label        string `json:"label,omitempty"`  // operator-facing, e.g. "work laptop"
	CredentialID string `json:"credential_id"`    // base64 raw credential ID
	PublicKey    string `json:"public_key"`       // base64 COSE key
	AAGUID       string `json:"aaguid,omitempty"` // base64 authenticator model id
	SignCount    uint32 `json:"sign_count"`       // clone detection — see UpdatePasskeySignCount
	CloneWarning bool   `json:"clone_warning,omitempty"`
	Transports   string `json:"transports,omitempty"` // comma-joined hints ("internal,hybrid")
	AddedAt      int64  `json:"added_at,omitempty"`
	// Flags: the authenticator flags byte (UP, UV, BE, BS). nil = stored
	// before hz kept it: unknown, not zero (a synced passkey is BE).
	Flags *uint8 `json:"flags,omitempty"`
}

// PasskeysFor returns a peer's credentials, nil if it has none.
func (c *Config) PasskeysFor(name string) []Passkey {
	if c.VPNMFAPasskeys == nil {
		return nil
	}
	return c.VPNMFAPasskeys[name]
}

// AddPasskey appends a credential for a peer. Callers must reject duplicate
// credential IDs before getting here — the WebAuthn ceremony does that by
// passing the existing set as the exclusion list.
func (c *Config) AddPasskey(name string, k Passkey) {
	if c.VPNMFAPasskeys == nil {
		c.VPNMFAPasskeys = make(map[string][]Passkey)
	}
	c.VPNMFAPasskeys[name] = append(c.VPNMFAPasskeys[name], k)
}

// DeletePasskey removes one credential by its base64 ID. Returns false if the
// peer never had it.
func (c *Config) DeletePasskey(name, credentialID string) bool {
	keys := c.PasskeysFor(name)
	for i, k := range keys {
		if k.CredentialID != credentialID {
			continue
		}
		remaining := append(keys[:i:i], keys[i+1:]...)
		if len(remaining) == 0 {
			delete(c.VPNMFAPasskeys, name)
		} else {
			c.VPNMFAPasskeys[name] = remaining
		}
		return true
	}
	return false
}

// UpdatePasskeySignCount records the counter an assertion reported. A counter
// that fails to advance is the only cloned-authenticator signal the protocol
// offers, so it is persisted even though nothing rejects on it yet.
func (c *Config) UpdatePasskeySignCount(name, credentialID string, count uint32, cloneWarning bool, flags uint8) {
	keys := c.PasskeysFor(name)
	for i := range keys {
		if keys[i].CredentialID == credentialID {
			keys[i].SignCount = count
			keys[i].CloneWarning = cloneWarning
			keys[i].Flags = &flags
			return
		}
	}
}

// ClearPasskeys drops every credential for a peer.
func (c *Config) ClearPasskeys(name string) {
	if c.VPNMFAPasskeys != nil {
		delete(c.VPNMFAPasskeys, name)
	}
}

// HasSecondFactor reports whether a peer can satisfy the jail at all — either
// factor will do. A peer with neither is unenrolled and must set one up.
func (c *Config) HasSecondFactor(name string) bool {
	if c.VPNMFASecrets != nil && c.VPNMFASecrets[name] != "" {
		return true
	}
	return len(c.PasskeysFor(name)) > 0
}

// SetMFASecret sets a peer's TOTP secret.
func (c *Config) SetMFASecret(name, secret string) {
	if c.VPNMFASecrets == nil {
		c.VPNMFASecrets = make(map[string]string)
	}
	c.VPNMFASecrets[name] = secret
}

// ClearMFASecret removes a peer's TOTP secret (forces re-enrollment).
func (c *Config) ClearMFASecret(name string) {
	if c.VPNMFASecrets != nil {
		delete(c.VPNMFASecrets, name)
	}
	// Also clear any active session
	c.ClearMFASession(name)
}

// MFAScope returns the configured scope, defaulting to admins-exempt so an
// existing deployment keeps behaving exactly as it did before this field
// existed. Opting into "all" is a deliberate act.
func (c *Config) MFAScope() string {
	if c.VPNMFAScope == MFAScopeAll {
		return MFAScopeAll
	}
	return MFAScopeAdminsExempt
}

// HasActiveMFAException reports whether a peer holds an unexpired exception.
func (c *Config) HasActiveMFAException(name string) bool {
	if c.VPNMFAExceptions == nil {
		return false
	}
	e, ok := c.VPNMFAExceptions[name]
	return ok && e.Expires > time.Now().Unix()
}

// GrantMFAException records a time-limited bypass. Callers validate the
// duration and reason; this only stores what it is given.
func (c *Config) GrantMFAException(name string, e MFAException) {
	if c.VPNMFAExceptions == nil {
		c.VPNMFAExceptions = make(map[string]MFAException)
	}
	c.VPNMFAExceptions[name] = e
}

// RevokeMFAException ends an exception early. Returns false if there wasn't one.
func (c *Config) RevokeMFAException(name string) bool {
	if c.VPNMFAExceptions == nil {
		return false
	}
	if _, ok := c.VPNMFAExceptions[name]; !ok {
		return false
	}
	delete(c.VPNMFAExceptions, name)
	return true
}

// PruneExpiredMFAExceptions drops lapsed exceptions. Returns true if any went,
// so the caller knows to rebuild the chains — an expired exception that stays
// in the map is a bypass that outlived its authorisation.
func (c *Config) PruneExpiredMFAExceptions() bool {
	if c.VPNMFAExceptions == nil {
		return false
	}
	now := time.Now().Unix()
	pruned := false
	for name, e := range c.VPNMFAExceptions {
		if e.Expires <= now {
			delete(c.VPNMFAExceptions, name)
			pruned = true
		}
	}
	return pruned
}

// AdminsWithoutSecondFactor lists VPN admins holding neither a TOTP secret nor
// a passkey. Switching to "all" scope strips their standing bypass, so these
// are exactly the peers that would be jailed with no way to unlock — the set
// the API refuses on unless the caller forces it.
func (c *Config) AdminsWithoutSecondFactor() []string {
	var out []string
	for _, name := range c.VPNAdmins {
		if !c.HasSecondFactor(name) {
			out = append(out, name)
		}
	}
	return out
}

// PruneExpiredMFASessions removes expired MFA sessions. Returns true if any were pruned.
func (c *Config) PruneExpiredMFASessions() bool {
	if c.VPNMFASessions == nil {
		return false
	}
	now := time.Now().Unix()
	pruned := false
	for name, expiry := range c.VPNMFASessions {
		if expiry != 0 && expiry <= now {
			delete(c.VPNMFASessions, name)
			pruned = true
		}
	}
	return pruned
}

// ForeverDevice is an admin's grant that one VPN client stays unlocked.
type ForeverDevice struct {
	Reason string `json:"reason"`           // why, for the audit trail; required
	SetAt  int64  `json:"set_at,omitempty"` // unix seconds; 0 when carried over from a forever session
	SetBy  string `json:"set_by,omitempty"` // best-effort attribution
}

// ForeverCarriedOverReason is the reason MigrateForeverSessions records.
const ForeverCarriedOverReason = "carried over: this device had a forever MFA session before forever became a per-device admin grant"

// SetForeverDevice grants a device forever. Callers validate the reason and
// the peer; this only stores what it is given. Any timed session is dropped:
// the grant supersedes it, and revoking the grant must not leave one behind.
func (c *Config) SetForeverDevice(name string, fd ForeverDevice) {
	if c.VPNForeverDevices == nil {
		c.VPNForeverDevices = make(map[string]ForeverDevice)
	}
	c.VPNForeverDevices[name] = fd
	c.ClearMFASession(name)
}

// ClearForeverDevice removes a forever grant. Returns false if there was none.
func (c *Config) ClearForeverDevice(name string) bool {
	if _, ok := c.VPNForeverDevices[name]; !ok {
		return false
	}
	delete(c.VPNForeverDevices, name)
	return true
}

// IsForeverDevice reports whether a device has a forever grant (whether or
// not it is honoured — see MFAExemption).
func (c *Config) IsForeverDevice(name string) bool {
	_, ok := c.VPNForeverDevices[name]
	return ok
}

// MigrateForeverSessions turns every forever MFA session (expiry 0) into a
// per-device forever grant, so a device that had forever keeps it. Idempotent:
// afterwards no session has expiry 0. A device that already has a grant
// keeps its own. Run at load, before anything reads the sessions.
func (c *Config) MigrateForeverSessions() {
	for name, expiry := range c.VPNMFASessions {
		if expiry != 0 {
			continue
		}
		if !c.IsForeverDevice(name) {
			if c.VPNForeverDevices == nil {
				c.VPNForeverDevices = make(map[string]ForeverDevice)
			}
			c.VPNForeverDevices[name] = ForeverDevice{Reason: ForeverCarriedOverReason, SetBy: "carried over"}
		}
		delete(c.VPNMFASessions, name)
	}
}

// InfraClient tags a VPN client a machine that needs no MFA.
type InfraClient struct {
	Reason string `json:"reason"`           // why, for the audit trail; required
	SetAt  int64  `json:"set_at,omitempty"` // unix seconds
	SetBy  string `json:"set_by,omitempty"` // best-effort attribution
}

// SetInfraClient tags a client infra. Callers validate the reason and the
// peer; this only stores what it is given.
func (c *Config) SetInfraClient(name string, ic InfraClient) {
	if c.VPNInfraClients == nil {
		c.VPNInfraClients = make(map[string]InfraClient)
	}
	c.VPNInfraClients[name] = ic
}

// ClearInfraClient returns a client to "user". Returns false if it was not infra.
func (c *Config) ClearInfraClient(name string) bool {
	if _, ok := c.VPNInfraClients[name]; !ok {
		return false
	}
	delete(c.VPNInfraClients, name)
	return true
}

// IsInfraClient reports whether a client is tagged infra (whether or not the
// tag is currently honoured — see MFAExemption).
func (c *Config) IsInfraClient(name string) bool {
	_, ok := c.VPNInfraClients[name]
	return ok
}

// MFA exemption reasons, as MFAExemption reports them.
const (
	MFAExemptUpstream  = "upstream"  // a nested hz's client: hz's API only
	MFAExemptInfra     = "infra"     // a client tagged infra (VPNInfraClients)
	MFAExemptException = "exception" // a live, time-limited MFAException
	MFAExemptAdmin     = "admin"     // a VPN admin, scope admins-exempt only
	MFAExemptForever   = "forever"   // an admin set this device to stay unlocked (VPNForeverDevices)
	MFAExemptSession   = "session"   // a person passed MFA; the session is live
)

// MFAExemption reports why a peer is NOT jailed, or "" when it is (or when
// MFA is off, where nothing is jailed and nothing is exempt). The ONE place the
// jail is decided: IsPeerMFAJailed is its negation, and the report of VPN
// clients without MFA reads the same answers, so the two cannot disagree.
func (c *Config) MFAExemption(name string) string {
	// An upstream client is never jailed: it can reach only hz's API
	// (ProfileUpstream's rules), which authenticates it by enrolment, so MFA
	// would protect nothing it can reach — and a jailed machine has no person
	// to answer the prompt. Exempted here, where the jail set is built, so the
	// rules, the HAProxy ACL and the jailed-peer count all agree.
	if c.GetPeerProfile(name) == ProfileUpstream {
		return MFAExemptUpstream
	}
	// An infra client: a machine, vpn-only. Honoured in both scopes for the
	// upstream client's reason. A tag on a client whose profile has since
	// changed is NOT honoured — an MFA-free machine with LAN access or a full
	// tunnel is a different risk than the one that was tagged.
	if c.IsInfraClient(name) && c.GetPeerProfile(name) == ProfileVPNOnly {
		return MFAExemptInfra
	}
	// A live, time-limited exception. Honoured in both scopes.
	if c.HasActiveMFAException(name) {
		return MFAExemptException
	}
	// VPN admins bypass MFA — unless scope is "all", where the whole point is
	// that nobody has a standing bypass, admins least of all: they are the
	// highest-privilege identities on the box.
	if c.MFAScope() != MFAScopeAll {
		for _, admin := range c.VPNAdmins {
			if admin == name {
				return MFAExemptAdmin
			}
		}
	}
	// A device set to stay unlocked. A standing bypass for a person's
	// device, which is what scope "all" exists to remove: not honoured
	// there (as the forever session it replaced was not). The person
	// verifies and gets a time-limited session.
	if c.IsForeverDevice(name) && c.MFAScope() != MFAScopeAll {
		return MFAExemptForever
	}
	if c.VPNMFASessions != nil {
		// A session is always time-limited. An expiry of 0 is the old
		// forever session, which MigrateForeverSessions turns into a
		// grant at load; one that somehow remains is not honoured, since
		// nothing recorded who granted it or why.
		if expiry, ok := c.VPNMFASessions[name]; ok && expiry != 0 && expiry > time.Now().Unix() {
			return MFAExemptSession
		}
	}
	return ""
}

// RenameMFAPeer updates MFA maps when a peer is renamed.
func (c *Config) RenameMFAPeer(oldName, newName string) {
	if ic, ok := c.VPNInfraClients[oldName]; ok {
		delete(c.VPNInfraClients, oldName)
		c.VPNInfraClients[newName] = ic
	}
	if fd, ok := c.VPNForeverDevices[oldName]; ok {
		delete(c.VPNForeverDevices, oldName)
		c.VPNForeverDevices[newName] = fd
	}
	if c.VPNMFASecrets != nil {
		if s, ok := c.VPNMFASecrets[oldName]; ok {
			delete(c.VPNMFASecrets, oldName)
			c.VPNMFASecrets[newName] = s
		}
	}
	if c.VPNMFASessions != nil {
		if s, ok := c.VPNMFASessions[oldName]; ok {
			delete(c.VPNMFASessions, oldName)
			c.VPNMFASessions[newName] = s
		}
	}
	if c.VPNMFAPasskeys != nil {
		if k, ok := c.VPNMFAPasskeys[oldName]; ok {
			delete(c.VPNMFAPasskeys, oldName)
			c.VPNMFAPasskeys[newName] = k
		}
	}
	if c.VPNMFAExceptions != nil {
		if e, ok := c.VPNMFAExceptions[oldName]; ok {
			delete(c.VPNMFAExceptions, oldName)
			c.VPNMFAExceptions[newName] = e
		}
	}
}

// DeleteMFAPeer removes all MFA state for a peer.
func (c *Config) DeleteMFAPeer(name string) {
	c.ClearMFASecret(name)
	c.ClearPasskeys(name)
	c.RevokeMFAException(name)
	c.ClearInfraClient(name)
	c.ClearForeverDevice(name)
}

// GetAllowedIPsForProfile returns client-side AllowedIPs for a routing profile
func (c *Config) GetAllowedIPsForProfile(profile string) string {
	switch profile {
	case ProfileFullTunnel:
		return "0.0.0.0/0, ::/0"
	case ProfileVPNOnly:
		if c.VPNRange != "" {
			return c.VPNRange
		}
		return "10.100.0.0/24"
	case ProfileUpstream:
		// The gateway's own WG address and nothing else. The server renders
		// an upstream config from the LIVE wg0 address instead
		// (wireguard.GenerateUpstreamClientConfig), the same address the
		// rules admit; this is the answer when only the config is at hand.
		return c.GetWGGatewayIP() + "/32"
	default:
		return c.GetAllowedIPs()
	}
}

// GetWGGatewayIP returns the WireGuard gateway IP (first IP in VPN range, typically .1)
func (c *Config) GetWGGatewayIP() string {
	if c.VPNRange != "" {
		parts := strings.Split(c.VPNRange, "/")
		if len(parts) > 0 {
			base := strings.TrimSuffix(parts[0], ".0")
			return base + ".1"
		}
	}
	return "10.100.0.1" // Fallback
}

// Template returns a commented config template for user reference
func Template() string {
	return strings.TrimSpace(`
{
  // HTTP server listen address
  "listen_addr": ":8080",

  // When listen_addr is a specific address (e.g. 127.0.0.1:8080), hz also
  // listens on the gateway's WireGuard address at the same port, so a nested
  // hz can reach it over its upstream VPN client. Never on every interface.
  // Default true; --no-vpn-listen turns it off for one run.
  "vpn_listen": true,

  // Public URL of this kiosk (for invite QR codes)
  "kiosk_url": "https://vpn.example.com",

  // === LAYER 1: VPN CLIENTS (WireGuard) ===

  // WireGuard interface name
  "wg_interface": "wg0",

  // Path to WireGuard configuration file
  "wg_config_path": "/etc/wireguard/wg0.conf",

  // File to store invite tokens (one per line)
  "invites_file": "invites.txt",

  // Public endpoint for clients to connect to (host:port)
  "server_endpoint": "vpn.example.com:51820",

  // Server's WireGuard public key (auto-detected if empty)
  "server_public_key": "",

  // VPN IP address range (CIDR notation).
  //
  // Pick something unfashionable. This range, and the LAN this host sits on,
  // both have to differ from whatever network a remote client is on — and
  // 192.168.0.x, 192.168.1.x, 10.0.0.x and the phone-hotspot ranges are what
  // that client is most likely to already be using. A collision does not
  // fail loudly: the client's own route wins, hz keeps resolving names, and
  // the connections land on the wrong side of it.
  "vpn_range": "10.100.0.0/24",

  // DNS server for VPN clients
  "dns": "10.100.0.1",

  // Routes to send through VPN (empty = auto-detect VPN + local network)
  "allowed_ips": "",

  // === LAYER 2: SERVICES (Split-Horizon DNS) ===

  // DNS Zones - shared configuration for Route53 and SSL certificates
  "zones": [
    {
      "name": "example.com",
      "zone_id": "Z1234567890ABC",
      "aws_profile": "default",
      "ssl": {
        "enabled": true,
        "email": "admin@example.com"
      },
      // Static records hz publishes on DNS sync (verification, SPF, DKIM, ...).
      // hz owns each (name, type) set: it publishes exactly these values and
      // replaces any others at that name/type. Declare all values for a name
      // together. Name may be an FQDN, the zone apex ("@"), or a relative label.
      "records": [
        { "name": "app.example.com", "type": "TXT", "value": "google-site-verification=XXdummyTokenXX", "ttl": 3600 }
      ]
    }
  ],

  // Services - unified service definitions
  // Each service configures: internal DNS (dnsmasq), external DNS (Route53), proxy (HAProxy)
  "services": [
    {
      "name": "grafana",
      "domain": "grafana.example.com",
      "internal_dns": { "ip": "10.100.0.1" },
      "external_dns": { "ip": "", "ttl": 300 },
      "proxy": {
        "backend": "10.100.0.50:3000",
        "health_check": { "path": "/api/health" }
      }
    },
    {
      "name": "internal-db",
      "domain": "db.example.com",
      "internal_dns": { "ip": "10.100.0.100" }
    }
  ],

  // Public IP for HAProxy services (auto-detected if empty)
  "public_ip": "",
  "public_ip_interval": 300,

  // === SUBSYSTEM SETTINGS ===

  // DNSMasq (internal DNS for VPN clients)
  "dnsmasq_enabled": true,
  "dnsmasq_config_path": "/etc/dnsmasq.d/wg-vpn.conf",
  "dnsmasq_hosts_path": "/etc/dnsmasq.d/wg-hosts.conf",
  "upstream_dns": ["1.1.1.1", "8.8.8.8"],

  // Local interface IP for localhost-bound services (auto-detected from eth0 if empty)
  // When a service backend is "localhost:port", this IP is used in DNS mappings
  "local_interface": "",

  // HAProxy (reverse proxy for external access)
  "haproxy_enabled": true,
  "haproxy_config_path": "/etc/haproxy/haproxy.cfg",
  "haproxy_http_port": 80,
  "haproxy_https_port": 443,

  // SSL/Let's Encrypt
  "ssl_enabled": true,
  "ssl_cert_dir": "/etc/letsencrypt",
  "ssl_haproxy_cert_dir": "/etc/haproxy/certs",

  // Outside-in vantage points running hz-probe.
  //
  // Normally you do not write these by hand: add one from the Checks page and
  // it registers itself on its first report. The agent is sent the served
  // hostnames and the public IP, nothing else.
  //
  // mode "push" (the default) means the agent reports to hz and needs nothing
  // inbound — no address, no open port, no certificate of its own. mode
  // "pull" means hz dials it, which needs all three plus a pinned
  // certificate; "url" and "pin_sha256" apply only then.
  "remote_probes": [
    // {
    //   "name": "vps-nyc",
    //   "mode": "push",
    //   "token": "SHARED_TOKEN",
    //   "enabled": true,
    //   "probe": 300,
    //   "resolvers": ["1.1.1.1:53", "8.8.8.8:53"]
    // }
  ]
}
`) + "\n"
}

// IAMPolicyTemplate returns an IAM policy JSON that grants the minimum permissions
// needed for Route53 DNS management and Let's Encrypt DNS challenges
func IAMPolicyTemplate(zoneIDs ...string) string {
	if len(zoneIDs) == 0 {
		zoneIDs = []string{"YOUR_ZONE_ID_HERE"}
	}

	// Build the zone ARN list
	zoneARNs := ""
	for i, id := range zoneIDs {
		if i > 0 {
			zoneARNs += ",\n                "
		}
		zoneARNs += `"arn:aws:route53:::hostedzone/` + id + `"`
	}

	return `{
    "Version": "2012-10-17",
    "Statement": [
        {
            "Sid": "Route53ListZones",
            "Effect": "Allow",
            "Action": [
                "route53:ListHostedZones",
                "route53:ListHostedZonesByName"
            ],
            "Resource": "*"
        },
        {
            "Sid": "Route53ManageRecords",
            "Effect": "Allow",
            "Action": [
                "route53:GetHostedZone",
                "route53:ListResourceRecordSets",
                "route53:ChangeResourceRecordSets",
                "route53:GetChange"
            ],
            "Resource": [
                ` + zoneARNs + `
            ]
        },
        {
            "Sid": "Route53GetChanges",
            "Effect": "Allow",
            "Action": [
                "route53:GetChange"
            ],
            "Resource": "arn:aws:route53:::change/*"
        }
    ]
}

Instructions:
1. Go to AWS IAM Console: https://console.aws.amazon.com/iam/
2. Navigate to Users > [Your User] > Permissions > Add inline policy
3. Choose JSON tab and paste the policy above (without these instructions)
4. Replace YOUR_ZONE_ID_HERE with your actual Route53 hosted zone IDs
5. Name the policy "homelab-horizon-route53" and create it

Alternatively, you can use the AWS CLI:
  aws iam put-user-policy \
    --user-name YOUR_USER_NAME \
    --policy-name homelab-horizon-route53 \
    --policy-document file://policy.json
`
}

// systemdServiceTemplate is the single source of truth for the systemd service file.
// Args: workDir, execStart, workDir, workDir
const systemdServiceTemplate = `[Unit]
Description=Homelab Horizon - Split-Horizon DNS & VPN Management
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStartPre=+/bin/mkdir -p %s /etc/letsencrypt /etc/haproxy/certs /etc/systemd/journald.conf.d
ExecStart=%s
WorkingDirectory=%s
Restart=on-failure
RestartSec=5
User=root
Group=root

# NotifyAccess=main with Type=simple: hz is "active" the moment it is serving
# (which is what we want — it keeps serving even when every subsystem is down,
# because it is the tool you fix them with), but it also sends STATUS= so
# "systemctl status homelab-horizon" says WHICH subsystems are down. Without
# this line systemd discards the notification and the box reports a clean
# "active" while WireGuard, dnsmasq and HAProxy have all failed. Not
# Type=notify: that would block the boot behind a readiness hz deliberately
# does not gate on. See internal/server/sdnotify.go.
NotifyAccess=main

# StateDirectory creates /var/lib/homelab-horizon, sets its ownership, and adds
# it to ReadWritePaths implicitly — which the ReadWritePaths entry below cannot
# do on its own, because a dash-prefixed path that does not exist is skipped
# rather than created. A fresh install with no such directory therefore had a
# read-only /var, could not create its database, logged one ERROR and carried on
# serving. Declaring it here is systemd's own answer and removes the mkdir that
# was papering over it.
StateDirectory=homelab-horizon
# 0751, and every digit is load-bearing.
#
# NOT systemd's 0755 default: db.Open creates this directory 0750 itself, and
# letting the unit widen it would have made the identity store's directory
# world-listable on every install. The database file is 0600 regardless, but the
# directory listing is not nothing. That is what this mode defends and it still
# does: o+r is absent, so the directory cannot be LISTED.
#
# NOT 0750 either, which is what it was until 2026-09-25. The static file server
# runs as a separate unprivileged identity and its roots live under here
# (StaticWebDir). Without o+x that identity cannot TRAVERSE to a known path, so
# every hz-managed static site answered 500 — measured on the gateway, where two
# public sites had been doing so for six days while the process logged
# "static: cannot open root" and nothing escalated it.
#
# o+x without o+r is exactly the difference: reach a path you already know,
# never enumerate what is here.
StateDirectoryMode=0751

# File system isolation. /var/lib/homelab-horizon holds static-site releases
# (the only writable, non-sensitive place for served files under the sandbox).
ProtectSystem=strict
ReadWritePaths=-/etc/wireguard -/etc/dnsmasq.d -/etc/haproxy -/etc/letsencrypt -/etc/systemd/system -/etc/systemd/journald.conf.d -/proc/sys/net/ipv4 -/var/lib/haproxy -/var/lib/homelab-horizon -%s
ProtectHome=read-only
PrivateTmp=true
ProtectKernelTunables=true

# Network capabilities for WireGuard
AmbientCapabilities=CAP_NET_ADMIN CAP_NET_RAW

# Security restrictions
NoNewPrivileges=false

[Install]
WantedBy=multi-user.target
`

// GenerateServiceFile produces the systemd service file content.
// binaryPath is the absolute path to the homelab-horizon binary.
// configPath is the absolute path to the config file (may be empty).
func GenerateServiceFile(binaryPath, configPath string) string {
	execStart := binaryPath
	workDir := "/etc/homelab-horizon"

	if configPath != "" {
		execStart = fmt.Sprintf("%s -config %s", binaryPath, configPath)
		dir := filepath.Dir(configPath)
		if dir != "" && dir != "." {
			workDir = dir
		}
	}

	return fmt.Sprintf(systemdServiceTemplate, workDir, execStart, workDir, workDir)
}
