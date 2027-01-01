package server

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/agent"
	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/autoheal"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/db"
	"github.com/iodesystems/homelab-horizon/internal/dns"
	"github.com/iodesystems/homelab-horizon/internal/dnsmasq"
	"github.com/iodesystems/homelab-horizon/internal/haproxy"
	"github.com/iodesystems/homelab-horizon/internal/integration"
	"github.com/iodesystems/homelab-horizon/internal/iptables"
	"github.com/iodesystems/homelab-horizon/internal/letsencrypt"
	"github.com/iodesystems/homelab-horizon/internal/monitor"
	"github.com/iodesystems/homelab-horizon/internal/nested"
	"github.com/iodesystems/homelab-horizon/internal/route53"
	"github.com/iodesystems/homelab-horizon/internal/system"
	"github.com/iodesystems/homelab-horizon/internal/wireguard"
)

// HealthStatus tracks the background health check state
type HealthStatus struct {
	mu        sync.RWMutex
	healthy   bool
	lastCheck time.Time
}

func (h *HealthStatus) SetHealthy(healthy bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.healthy = healthy
	h.lastCheck = time.Now()
}

func (h *HealthStatus) IsHealthy() bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.healthy
}

// SyncBroadcaster manages sync state and broadcasts messages to multiple SSE clients
type SyncBroadcaster struct {
	mu          sync.RWMutex
	running     bool
	cancelled   bool
	history     []string // JSON-encoded messages
	subscribers map[chan string]struct{}
	done        chan struct{}
	cancel      chan struct{}
}

func NewSyncBroadcaster() *SyncBroadcaster {
	return &SyncBroadcaster{
		subscribers: make(map[chan string]struct{}),
	}
}

// IsRunning returns true if a sync is currently in progress
func (b *SyncBroadcaster) IsRunning() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.running
}

// IsCancelled returns true if the current sync has been cancelled
func (b *SyncBroadcaster) IsCancelled() bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.cancelled
}

// Cancel signals the sync to stop
func (b *SyncBroadcaster) Cancel() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running && !b.cancelled {
		b.cancelled = true
		if b.cancel != nil {
			close(b.cancel)
		}
	}
}

// CancelChan returns a channel that closes when cancel is requested
func (b *SyncBroadcaster) CancelChan() <-chan struct{} {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.cancel
}

// Start begins a new sync session, returns false if already running
func (b *SyncBroadcaster) Start() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.running {
		return false
	}
	b.running = true
	b.cancelled = false
	b.history = nil
	b.done = make(chan struct{})
	b.cancel = make(chan struct{})
	return true
}

// Finish marks the sync as complete
func (b *SyncBroadcaster) Finish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.running = false
	if b.done != nil {
		close(b.done)
		b.done = nil
	}
}

// Broadcast sends a message to all subscribers and stores in history
func (b *SyncBroadcaster) Broadcast(jsonMsg string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.history = append(b.history, jsonMsg)
	for ch := range b.subscribers {
		select {
		case ch <- jsonMsg:
		default:
			// Skip slow subscribers
		}
	}
}

// Subscribe returns a channel for receiving messages, the current history, and a done channel
func (b *SyncBroadcaster) Subscribe() (ch chan string, history []string, done <-chan struct{}, running bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch = make(chan string, 100)
	b.subscribers[ch] = struct{}{}
	history = make([]string, len(b.history))
	copy(history, b.history)
	var doneChan <-chan struct{}
	if b.done != nil {
		doneChan = b.done
	}
	return ch, history, doneChan, b.running
}

// Unsubscribe removes a subscriber
func (b *SyncBroadcaster) Unsubscribe(ch chan string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.subscribers, ch)
	close(ch)
}

// GetHistory returns a copy of the message history
func (b *SyncBroadcaster) GetHistory() []string {
	b.mu.RLock()
	defer b.mu.RUnlock()
	history := make([]string, len(b.history))
	copy(history, b.history)
	return history
}

// configShare stores a shared VPN config (created on re-key) for distribution via URL.
type configShare struct {
	Token    string
	PeerName string
	Config   string
	QRCode   string
}

// peerSyncStatus records the most recent peer-sync pull-loop attempts so the
// dashboard can surface "last successful pull" without having to scrape logs.
// Updated by pullConfigOnce, read by handleAPIDashboard.
type peerSyncStatus struct {
	mu            sync.RWMutex
	pullCount     int       // total pull attempts since startup
	lastPullAt    time.Time // timestamp of last attempt (success OR failure)
	lastSuccessAt time.Time // timestamp of last successful ping+fetch (regardless of apply)
	lastApplyAt   time.Time // timestamp of last config swap (only set when apply succeeds)
	lastError     string    // empty when last attempt succeeded
}

type Server struct {
	sslTests sslTestGate // POST /api/v1/ssl/test-issue, one per zone per cooldown
	// config is swapped atomically by applyNewConfig (peer-sync pull loop).
	// Always access via s.cfg() — never read the field directly outside the
	// few helpers below. In-place mutation of the pointed-to Config is still
	// racy with concurrent handler reads; that pre-existing race is tracked
	// separately and out of scope for this refactor.
	config         atomic.Pointer[config.Config]
	peerSyncStatus peerSyncStatus

	// The last thing announceAgentGuard said about hz-agent vs HA peer-sync,
	// so a refusal recomputed on every five-second poll is logged when it
	// changes rather than every time. See agent_fleet_guard.go.
	agentGuardSaid atomic.Pointer[string]

	// Per-peer traffic samples behind the VPN inactivity timeout. Not in the
	// config: a measurement rather than a setting. See peer_activity.go.
	activity *activityTracker

	// When published records were last compared against the zone, so a
	// reconcile happens on its own schedule rather than on every public-IP
	// check. See recordReconcileInterval.
	reconcileMu         sync.Mutex
	lastRecordReconcile time.Time

	configPath string

	// newDNSProvider builds the provider client for a zone. Nil means
	// dns.NewProvider; a test sets it to hand the record handlers a fake, since
	// they otherwise build a real Route53 client from the zone's config.
	newDNSProvider func(*config.DNSProviderConfig) (dns.Provider, error)

	// unitDir is where the agent payload says a systemd unit hz DECLARES
	// belongs. hz never writes into it — the agent does, once it is armed.
	//
	// A field rather than a constant because the tests that apply hz's payload
	// with the real agent would otherwise write /etc/systemd/system on the
	// machine running them. Empty means the default (static_unit.go).
	unitDir string

	// sysctlDir and ipForwardPath are the two paths hz's forwarding
	// declaration names (ipforward.go). Fields for the same reason unitDir is
	// one: a test that applies hz's payload with the real agent would
	// otherwise rewrite /etc/sysctl.d and set the kernel's forwarding flag on
	// the machine running the suite. Empty means the real ones.
	sysctlDir     string
	ipForwardPath string

	// journaldDir is the drop-in directory hz's log-retention declaration
	// names (logretention.go). A field for the same reason the two above are:
	// a test that applies hz's payload with the real agent would otherwise
	// rewrite /etc/systemd/journald.conf.d and restart the journal of the
	// machine running the suite. Empty means the real one.
	journaldDir string

	// egressIface overrides the default-route read for tests. nil means the
	// real one, config.DetectDefaultInterface.
	//
	// A field rather than a parameter because THREE places have to agree about
	// which interface this box routes through — hz's own reconciler, the rule
	// sets it serves, and the wg0.conf it declares (wg_masquerade.go). A test
	// that could not pin it could only assert the heal against whatever
	// interface the machine running the suite happens to have.
	//
	// A POINTER, NOT A STRING, because the empty answer is a real answer.
	// "there is no default route" is the state both stand-downs fire on, and a
	// plain string could not tell it from "no override" — so that case would
	// be testable only on a machine that happens to have no route, i.e. never
	// on a developer's box and unpredictably on a runner.
	egressIface *string

	// vpnLn is the second listener on the gateway's WG address
	// (vpn_listener.go); nil until Run starts serving. vpnListen overrides its
	// bind for tests; nil means listenFreebind.
	vpnLn     atomic.Pointer[vpnListener]
	vpnListen func(network, addr string) (net.Listener, error)

	// adminToken is the shared admin token. Read it through adminTok(): it can
	// be rotated while hz serves (admin_token_rotate.go). Tests that build a
	// Server literal set the field directly, which is safe before it serves.
	adminToken    string
	adminTokenMu  sync.RWMutex
	csrfSecret    string
	dryRun        bool
	version       string
	fs            system.FileSystem
	runner        system.CommandRunner
	wg            *wireguard.WGConfig
	dns           *dnsmasq.DNSMasq
	haproxy       *haproxy.HAProxy
	letsencrypt   *letsencrypt.Manager
	monitor       *monitor.Monitor
	sync          *SyncBroadcaster
	health        *HealthStatus
	metrics       *integration.Detector // Prometheus metrics discovery (pull integration)
	static        *staticSupervisor     // supervises the unprivileged static file server child
	ceremonies    *ceremonyStore        // in-flight WebAuthn ceremonies (see webauthn.go)
	users         *db.DB                // identity store; nil when unavailable (see users.go)
	pendingLogins *pendingLoginStore    // password done, second factor outstanding
	pendingTOTP   *pendingTOTPStore     // TOTP secrets awaiting confirmation
	oidcFlows     *oidcFlowStore        // in-flight OIDC authorizations
	oidcProviders *oidcProviderCache    // discovered provider metadata
	promHandler   http.Handler          // hz's own /metrics exposition
	hostFacts     hostFacts             // cached clock + patch state (see hostfacts.go)

	// subsystems is what startup actually achieved for WireGuard, dnsmasq and
	// HAProxy. hz keeps serving whatever it says; it just stops claiming to be
	// healthy. See startup_plan.go.
	subsystems *subsystemReport

	exporterMu     sync.RWMutex             // guards exporterStatus
	exporterStatus map[string]exporterProbe // job|address -> resolved live path + liveness (status only, not a serving gate)
	exporterSeen   map[string]bool          // job|address -> a probe has seen exposition there (service-mode serving gate)

	configSharesMu sync.Mutex

	// invitesMu serialises every read-modify-write of InvitesFile, which is
	// what makes an invite single use (invites.go).
	invitesMu sync.Mutex

	// peerApply replaces the wg reload + chain rebuild after an invite adds a
	// peer. Tests only; nil is the real one.
	peerApply    func()
	configShares map[string]*configShare // token -> share

	// selfRekey holds the keys VPN clients have staged for themselves
	// (rekey_self.go).
	selfRekey *selfRekeyState

	// Proposals (proposals.go): the approval-code bookkeeping, and the handler
	// chain an approved proposal is replayed through, kept from handler().
	proposalGateOnce sync.Once
	proposalGateVal  *proposalGate
	replayMu         sync.Mutex
	replay           http.Handler

	// installGrants makes the client-binary downloads redeemable rather than
	// anonymous: a token hz minted for an install command stays valid for an
	// hour. See install_grants.go.
	installGrants *installGrants
	joinTokens    *joinTokenStore // HA join tokens

	// peerInstancePaths and peerInstancePrefixes track routes that are
	// per-instance ops (not shared-config mutations) and therefore exempt
	// from nonPrimaryGuardMiddleware. Populated only during setupRoutes()
	// via handlePeerInstance / handlePeerInstanceSubtree, then read-only.
	// Single source of truth — there is no separate hand-curated exempt
	// list to keep in sync.
	peerInstancePaths    map[string]bool
	peerInstancePrefixes []string

	// peerAPIRoutes records every route registered behind peerOnlyMiddleware
	// (subtrees keep their trailing slash). Populated only by
	// registerPeerAPI, then read-only. Its purpose is to let the access
	// control test enumerate the surface instead of hand-listing it, so a
	// route added to registerPeerAPI is covered without touching the test.
	peerAPIRoutes []string

	// artifactDir is the parent's artifact store, <data dir>/artifacts (N4a,
	// handlers_api_artifacts.go). "" is no store: dry-run, and tests that
	// do not set one. artifactMu serialises retention.
	artifactDir string
	artifactMu  sync.Mutex
	// buildDir holds build logs, <data dir>/builds/<project>/<number>.log
	// (handlers_api_builds.go). "" is no log store. buildLogMu serialises
	// appends, so the cap is checked and written as one step.
	buildDir   string
	buildLogMu sync.Mutex

	// child is set when config.json has an upstream block: this hz is nested
	// for those rungs and serves them from its cache (handlers_nested.go).
	child *nested.Child

	// instanceCerts is what this process knows of the certificates it issues
	// for nested hz instances (instance_tls.go): the last issuance attempt and
	// the child's last pull, per instance. Memory only.
	instanceCerts instanceCertMemo
	// instanceDNS is what this process knows of the DNS requests nested hz
	// instances make of it (instance_dns.go): the last request per instance,
	// and the lock that serialises them. Memory only.
	instanceDNS instanceDNSMemo
	// obtainInstanceCert issues one instance certificate; nil is the real
	// CA conversation (letsencrypt.Manager.RequestInstanceCert). Tests
	// replace it so no test reaches a CA.
	obtainInstanceCert func(cfg *config.Config, instance string, dc letsencrypt.DomainConfig) error

	// The one-command bootstrap of a nested hz (handlers_nested_bootstrap.go):
	// the stored server binaries a child installs (<data dir>/child-bin; nil
	// is no store), the in-memory bootstrap grants, and the wg0 reload the
	// enrolment calls (nil is s.wg.Reload; tests replace it so a test never
	// runs systemd-run on the box running the suite).
	childBins       *childBinStore
	childGrants     *childGrants
	childGrantsOnce sync.Once
	childEnrolMu    sync.Mutex
	wgReload        func() error

	// dnsRunningProbe replaces `systemctl is-active dnsmasq` for the child
	// dnsmasq rule (child_sync.go); nil is the real probe.
	dnsRunningProbe func() bool

	// parentLANProbe replaces the live LAN read a child's human-VPN range
	// avoids (child_human_vpn.go); nil is the real read.
	parentLANProbe func() []string

	// startSyncRun replaces runSyncInternal for the start-sync
	// (start_sync.go); nil is the real sync. Tests count it.
	startSyncRun func(SyncLogger, <-chan struct{})
}

func New(configPath string) (*Server, error) {
	cfg, err := config.Load(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	return NewWithConfig(cfg, configPath, false, "dev")
}

func NewWithConfig(cfg *config.Config, configPath string, dryRun bool, version string) (*Server, error) {
	// A nested hz whose own WireGuard settings name its tunnel to the parent
	// is refused BEFORE anything below touches WireGuard or iptables (the
	// forward-chain setup is a few lines down). Refusing to start leaves the
	// tunnel exactly as wg-quick has it; starting would hand it to hz.
	// child_sync.go has the rest of what hz may touch on a child.
	if err := cfg.UpstreamTunnelCollision(); err != nil {
		return nil, fmt.Errorf("LOUD: refusing to start: %w", err)
	}
	// B3: a machine that carried a pre-B3 nested-hz marker and nothing else
	// is removed now — FIRST, before any Save below writes the config — unless
	// hz holds an agent credential for it (only the server can read that).
	if removed, _ := settleLegacyHZCarriers(cfg, configPath); len(removed) > 0 && configPath != "" {
		if err := config.Save(configPath, cfg); err != nil {
			slog.Error("LOUD: could not save the config after migrating hz instances off machines", "err", err)
		}
	}

	// Set up system interfaces
	var fs system.FileSystem
	var runner system.CommandRunner
	if dryRun {
		fs = system.NewDryRunFileSystem()
		runner = system.NewDryRunCommandRunner()
		slog.Info("dry run mode: no changes will be made")
	} else {
		fs = &system.RealFileSystem{}
		runner = &system.RealCommandRunner{}
	}

	// Load admin token from file, migrating from config if needed
	tokenFile := configPath + ".token"
	adminToken := ""
	isNewToken := false

	// Ensure directory for token file exists
	tokenDir := filepath.Dir(tokenFile)
	if _, err := os.Stat(tokenDir); os.IsNotExist(err) {
		if err := os.MkdirAll(tokenDir, 0755); err != nil {
			slog.Warn("failed to create token directory", "dir", tokenDir, "err", err)
		}
	}

	// Try to read from token file first
	if data, err := os.ReadFile(tokenFile); err == nil {
		adminToken = strings.TrimSpace(string(data))
	}

	// If file is empty/missing, try to migrate from config
	if adminToken == "" && cfg.AdminToken != "" {
		adminToken = cfg.AdminToken
		// Migrate: write to file and clear from config
		if err := os.WriteFile(tokenFile, []byte(adminToken+"\n"), 0600); err == nil {
			slog.Info("admin token migrated", "token_file", tokenFile)
		} else {
			slog.Warn("failed to migrate admin token", "token_file", tokenFile, "err", err)
		}
		cfg.AdminToken = ""
		_ = config.Save(configPath, cfg)
	}

	// If still empty, generate a new token
	if adminToken == "" {
		adminToken = generateToken(32)
		isNewToken = true
		if err := os.WriteFile(tokenFile, []byte(adminToken+"\n"), 0600); err == nil {
			slog.Info("admin token written to file (delete after reading)", "token_file", tokenFile)
		} else {
			slog.Warn("failed to write admin token", "token_file", tokenFile, "err", err)
		}
	}
	_ = isNewToken // suppress unused warning

	// Ensure LocalInterface is set for DNS mapping of localhost-bound services
	cfg.EnsureLocalInterface()
	slog.Info("local interface IP", "ip", cfg.LocalInterface)

	// Resolve effective public IP. Override wins; otherwise refresh the
	// cache synchronously on startup so we don't begin life with a stale
	// value persisted from a previous run.
	switch {
	case cfg.PublicIPOverride != "":
		slog.Info("public IP override active", "ip", cfg.PublicIPOverride)
	default:
		if ip, err := route53.GetPublicIP(); err == nil {
			prev := cfg.PublicIP
			cfg.PublicIP = ip
			cfg.PublicIPLastChecked = time.Now().Unix()
			if prev != "" && prev != ip {
				slog.Info("public IP changed", "ip", ip, "prev", prev)
			} else {
				slog.Info("public IP detected", "ip", ip)
			}
			_ = config.Save(configPath, cfg)
		} else if cfg.PublicIP != "" {
			slog.Warn("could not detect public IP, using cached value", "cached_ip", cfg.PublicIP, "err", err)
		} else {
			slog.Warn("could not detect public IP", "err", err)
		}
	}

	wg := wireguard.NewConfig(cfg.WGConfigPath, cfg.WGInterface)
	if err := wg.Load(); err != nil {
		slog.Warn("could not load WireGuard config", "err", err)
	}

	if cfg.ServerPublicKey == "" {
		if pubKey, err := wg.GetServerPublicKey(); err == nil {
			cfg.ServerPublicKey = pubKey
			_ = config.Save(configPath, cfg)
		}
	}

	// Migration: import WG config file peers into config.json WGPeers
	// if the field is empty (first run after upgrade or new install).
	if len(cfg.WGPeers) == 0 {
		wgPeers := wg.GetPeers()
		if len(wgPeers) > 0 {
			cfg.WGPeers = make([]config.WGPeer, len(wgPeers))
			for i, p := range wgPeers {
				cfg.WGPeers[i] = config.WGPeer{
					Name:       p.Name,
					PublicKey:  p.PublicKey,
					AllowedIPs: p.AllowedIPs,
				}
			}
			slog.Info("migrated WG peers into config.json", "count", len(wgPeers))
			_ = config.Save(configPath, cfg)
		}
	}

	// Set up the WG-FORWARD / WG-INPUT iptables chains for per-peer routing
	// profiles. Jail state is passed in from the start: a peer whose MFA
	// session expired while horizon was down must come back up jailed, not
	// wait for the first reconcile tick to notice.
	if !dryRun {
		listenPort := ""
		if _, p, err := net.SplitHostPort(cfg.ListenAddr); err == nil {
			listenPort = p
		}
		if err := wireguard.SetupForwardChain(cfg.WGInterface, wireguard.ForwardChainOpts{
			Peers:        wg.GetPeers(),
			Profiles:     cfg.VPNProfiles,
			VPNRange:     cfg.VPNRange,
			LanCIDR:      config.GetLocalNetworkCIDR(config.DetectDefaultInterface()),
			JailedPeers:  cfg.GetJailedPeers(),
			HAProxyPorts: cfg.HAProxyJailPorts(),
			ServerWGIP:   strings.TrimSpace(strings.Split(wg.GetAddress(), "/")[0]),
			ListenPort:   listenPort,
			// Without it a jailed peer could not reach the portal on the
			// gateway's LAN address (where split DNS points the kiosk name)
			// until the first rebuild after startup.
			GatewayLANIP: cfg.LocalInterface,
			Limits:       iptables.LimitsFromConfig(cfg),
		}); err != nil {
			slog.Warn("could not set up WG-FORWARD/WG-INPUT chains", "err", err)
		}
	}

	// Build list of interfaces for dnsmasq: WG interface + any additional configured interfaces
	dnsInterfaces := append([]string{cfg.WGInterface}, cfg.DNSMasqInterfaces...)
	dns := dnsmasq.New(cfg.DNSMasqConfigPath, cfg.DNSMasqHostsPath, dnsInterfaces, cfg.UpstreamDNS)
	dns.SetLocalDomain(cfg.LocalDNSDomain)

	// Initialize HAProxy with backends derived from services
	hap := haproxy.New(cfg.HAProxyConfigPath, "/run/haproxy/admin.sock")
	hapBackends := cfg.DeriveHAProxyBackends()
	hap.SetBackends(hapBackends)
	hap.SetMFAJail(mfaJailFor(cfg, hapBackends))
	hap.SetMetricsPort(cfg.HAProxyMetricsPort)
	hap.SetTLSMinVersion(cfg.TLSMinVersion())

	// Initialize Let's Encrypt manager with domains derived from zones
	le := letsencrypt.New(letsencrypt.Config{
		Domains:        cfg.DeriveSSLDomains(),
		CertDir:        cfg.SSLCertDir,
		HAProxyCertDir: cfg.SSLHAProxyCertDir,
	})

	// Initialize service monitor
	mon := monitor.New(cfg)

	s := &Server{
		configPath:     configPath,
		adminToken:     adminToken,
		csrfSecret:     generateToken(32),
		dryRun:         dryRun,
		version:        version,
		fs:             fs,
		runner:         runner,
		wg:             wg,
		dns:            dns,
		haproxy:        hap,
		letsencrypt:    le,
		monitor:        mon,
		sync:           NewSyncBroadcaster(),
		health:         &HealthStatus{healthy: true},
		metrics:        integration.NewDetector(),
		exporterStatus: map[string]exporterProbe{},
		exporterSeen:   map[string]bool{},
		static:         newStaticSupervisor(cfg.StaticServeAddr(), dryRun),
		configShares:   make(map[string]*configShare),
		installGrants:  newInstallGrants(),
		joinTokens:     newJoinTokenStore(),
		activity:       newActivityTracker(),
		ceremonies:     newCeremonyStore(),
		pendingLogins:  newPendingLoginStore(),
		pendingTOTP:    newPendingTOTPStore(),
		selfRekey:      newSelfRekeyState(),
		oidcFlows:      newOIDCFlowStore(),
		oidcProviders:  &oidcProviderCache{},
		subsystems:     newSubsystemReport(),
	}

	// Identity store. A failure here must not stop hz from serving: the admin
	// token and VPN-admin paths do not depend on it, and a gateway that
	// refuses to boot because a database file is unwritable is a worse outage
	// than one running without user accounts. s.users stays nil and every
	// caller checks.
	if !dryRun {
		// A backup import stages its database beside the live one; this is
		// the only moment nothing holds the file, so it is put in place here.
		if applied, err := db.ApplyPendingRestore(cfg.UsersDBPath()); err != nil {
			slog.Error("LOUD: staged database restore NOT applied; starting on the existing database", "error", err)
		} else if applied {
			slog.Warn("LOUD: database restored from a backup import; the previous one is kept as .pre-restore-<time>",
				"path", cfg.UsersDBPath())
		}
		if store, err := db.Open(cfg.UsersDBPath()); err != nil {
			slog.Error("identity store unavailable; user accounts are disabled this run", "error", err)
		} else {
			s.users = store
			slog.Info("identity store ready", "path", store.Path())
		}
		s.artifactDir = filepath.Join(cfg.DataDir(), "artifacts")
		s.buildDir = filepath.Join(cfg.DataDir(), "builds")
		s.childBins = newChildBinStore(filepath.Join(cfg.DataDir(), "child-bin"))
		s.child = childFromConfig(cfg)
		if s.child != nil {
			s.child.OnCertInstalled = s.applyHAProxyConfig
			// Names in zones the parent owns: asked of the parent (instance_dns.go).
			s.child.DNSAsks = s.parentDNSRequest
		}
	}
	s.config.Store(cfg)
	// Every HAProxy write puts the files the config names on disk first, from
	// the live config (handlers_haproxy.go).
	hap.SetSideFiles(s.haproxySideFilesNow)
	// After the config is stored: the collector reads live server state.
	s.promHandler = newPromHandler(s)
	s.static.Rebuild(cfg)
	s.initSyncedBaseline()

	return s, nil
}

// defaultIface is "which interface does this box route out of", and it is the
// ONE place hz asks.
//
// It is a privileged-ish READ (config.DetectDefaultInterface parses
// /proc/net/route) and it is the fact three different answers are derived
// from: the rule sets hz reconciles and serves, the stand-down decision when
// there is no default route, and the wg0.conf MASQUERADE clause hz declares
// (wg_masquerade.go). Asking three times means three answers, and during a
// route flap they need not agree.
//
// The override is for tests; see Server.egressIface.
func (s *Server) defaultIface() string {
	if s.egressIface != nil {
		return *s.egressIface
	}
	return config.DetectDefaultInterface()
}

// cfg returns the current live config. It is the only sanctioned way to read
// s.config — the underlying atomic.Pointer is swapped by the peer-sync pull
// loop and reading the field directly would race with that swap.
func (s *Server) cfg() *config.Config {
	return s.config.Load()
}

// updateConfig atomically copies the live config, applies a mutation function,
// stores the new copy, and persists to disk. This is the sanctioned way to
// mutate config — it avoids the torn-read race that direct s.cfg().X = Y
// mutations have with concurrent readers.
func (s *Server) updateConfig(fn func(cfg *config.Config)) error {
	old := s.cfg()
	cfg := *old
	fn(&cfg)
	// THE REVERSE HALF OF THE hz-agent / PEER-SYNC GUARD, at the funnel rather
	// than at the handlers, because a handler is something somebody can forget.
	// Every path that can put this machine into a fleet goes through here, and
	// the check costs one pointer comparison until one of them actually does —
	// only a mutation that introduces a fleet reads the observed store. The two
	// HA join handlers map the error to a 409 with this text; anything else
	// surfaces it as the error it already returns. See agent_fleet_guard.go.
	if err := s.refuseFleetWhileAgentArmed(old, &cfg); err != nil {
		return err
	}
	if err := refuseNewlyMissingDependencies(old, &cfg); err != nil {
		return err
	}
	s.config.Store(&cfg)
	s.syncVPNListener()
	return config.Save(s.configPath, &cfg)
}

func generateToken(length int) string {
	b := make([]byte, length)
	rand.Read(b)
	return hex.EncodeToString(b)[:length]
}

func (s *Server) signCookie(value string) string {
	h := hmac.New(sha256.New, []byte(s.adminTok()))
	h.Write([]byte(value))
	sig := base64.StdEncoding.EncodeToString(h.Sum(nil))
	return value + "|" + sig
}

func (s *Server) verifyCookie(cookie string) (string, bool) {
	parts := strings.SplitN(cookie, "|", 2)
	if len(parts) != 2 {
		return "", false
	}
	value, sig := parts[0], parts[1]

	h := hmac.New(sha256.New, []byte(s.adminTok()))
	h.Write([]byte(value))
	expected := base64.StdEncoding.EncodeToString(h.Sum(nil))

	if hmac.Equal([]byte(sig), []byte(expected)) {
		return value, true
	}
	return "", false
}

// CSRF token generation and validation

// validateCSRFToken verifies a CSRF token is valid for the session
func (s *Server) validateCSRFToken(token, sessionID string) bool {
	decoded, err := base64.StdEncoding.DecodeString(token)
	if err != nil {
		return false
	}

	// Split by | delimiter - sessionID is base64-encoded so won't contain |
	parts := strings.SplitN(string(decoded), "|", 3)
	if len(parts) != 3 {
		return false
	}

	encodedSession, timestampStr, sig := parts[0], parts[1], parts[2]

	// Decode and verify session matches
	decodedSession, err := base64.StdEncoding.DecodeString(encodedSession)
	if err != nil {
		return false
	}
	if string(decodedSession) != sessionID {
		return false
	}

	// Verify timestamp is not too old (24 hours max)
	var timestamp int64
	if _, err := fmt.Sscanf(timestampStr, "%d", &timestamp); err != nil {
		return false
	}
	if time.Now().Unix()-timestamp > 86400 {
		return false
	}

	// Verify signature
	data := fmt.Sprintf("%s|%s", encodedSession, timestampStr)
	h := hmac.New(sha256.New, []byte(s.csrfSecret))
	h.Write([]byte(data))
	expectedSig := base64.StdEncoding.EncodeToString(h.Sum(nil))

	return hmac.Equal([]byte(sig), []byte(expectedSig))
}

// getSessionID extracts session ID from request for CSRF validation
// For cookie-based auth, uses the session cookie
// For VPN-based auth, uses the client's VPN IP as a pseudo-session
func (s *Server) getSessionID(r *http.Request) string {
	// Try session cookie first
	cookie, err := r.Cookie("session")
	if err == nil && cookie.Value != "" {
		return cookie.Value
	}

	// For VPN admins, use their VPN IP as session ID
	// This allows CSRF tokens to work for VPN-authenticated users
	if s.isVPNAdmin(r) {
		clientIP := s.getClientIP(r)
		if clientIP != "" {
			return "vpn:" + clientIP
		}
	}

	return ""
}

// requireCSRF validates CSRF token for POST requests, returns false if invalid
func (s *Server) requireCSRF(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		return true
	}

	sessionID := s.getSessionID(r)
	if sessionID == "" {
		slog.Debug("CSRF: missing session", "method", r.Method, "path", r.URL.Path)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return false
	}

	csrfToken := r.FormValue("csrf_token")
	if csrfToken == "" {
		csrfToken = r.Header.Get("X-CSRF-Token")
	}

	if csrfToken == "" {
		slog.Debug("CSRF: missing token", "method", r.Method, "path", r.URL.Path)
		http.Error(w, "Missing CSRF token", http.StatusForbidden)
		return false
	}

	if !s.validateCSRFToken(csrfToken, sessionID) {
		slog.Warn("CSRF: invalid token", "method", r.Method, "path", r.URL.Path, "session_id", sessionID)
		http.Error(w, "Invalid CSRF token", http.StatusForbidden)
		return false
	}

	return true
}

// requireAdminPost validates admin auth and CSRF for POST requests
// Returns true if request should proceed, false if response was already written
func (s *Server) requireAdminPost(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return false
	}
	if !s.isAdmin(r) {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return false
	}
	return s.requireCSRF(w, r)
}

// mcpAuthMiddleware validates Bearer token auth for the MCP HTTP endpoint.
//
// The shared admin token is MCP's only credential, so the switch that turns
// the token off turns MCP off with it. Before, it did not: with
// AdminTokenDisabled set, the token was refused at login and in sessions
// (isAdmin) but still drove update_service and sync here, which is not
// "disabled" (and not 8.2.1, docs/design/estate.md). The compare is
// constant-time, and an empty token never matches.
func (s *Server) mcpAuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.cfg().AdminTokenDisabled {
			http.Error(w, "MCP authenticates with the shared admin token, which is disabled", http.StatusForbidden)
			return
		}
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		tok := strings.TrimPrefix(auth, prefix)
		if !strings.HasPrefix(auth, prefix) || !s.adminTokenAccepts(r, tok) {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) isAdmin(r *http.Request) bool {
	// A real account, checked first because it is the only path that names a
	// person. Unlike the token below it survives the token being disabled --
	// that is the entire point of having it.
	if u := s.currentUser(r); u != nil && u.Role == db.RoleAdmin {
		return true
	}

	// Session cookie, which is minted by the admin token. Both are gated by
	// the same switch: leaving existing sessions alive after the token is
	// disabled would mean the shared credential still works until the cookie
	// happens to expire.
	if !s.cfg().AdminTokenDisabled {
		cookie, err := r.Cookie("session")
		if err == nil {
			value, valid := s.verifyCookie(cookie.Value)
			if valid && value == "admin" && s.adminTokenAllowedFrom(r) {
				return true
			}
		}
	}

	// Check VPN-based admin authentication
	return s.isVPNAdmin(r)
}

// isVPNAdmin checks if the request comes from a VPN client marked as admin
func (s *Server) isVPNAdmin(r *http.Request) bool {
	if len(s.cfg().VPNAdmins) == 0 {
		return false
	}

	clientIP := s.getClientIP(r)
	if clientIP == "" {
		return false
	}

	if !s.isInVPNRange(clientIP) {
		return false
	}

	peer := s.wg.GetPeerByIP(clientIP)
	if peer == nil {
		return false
	}
	// Never an upstream client, whatever VPNAdmins says: it reaches only this
	// API, so an address-based sign-in would be the whole of its reach. The
	// toggle and CheckPeerProfileChange refuse the combination; this holds
	// if a config arrives with it anyway (peer-sync, a hand edit).
	if s.cfg().GetPeerProfile(peer.Name) == config.ProfileUpstream {
		return false
	}
	// Never a JAILED peer. In MFA scope "all" a VPN admin can be jailed, and
	// the L3 jail admits hz's own port ("horizon direct", jailAllows). Since
	// hz also listens on the WG address (vpn_listener.go), that port answers —
	// so an address-based sign-in here would let a jailed admin past the jail,
	// which HAProxy's L7 jail (portal only) no longer stands in front of.
	if s.cfg().IsPeerMFAJailed(peer.Name) {
		return false
	}

	for _, adminName := range s.cfg().VPNAdmins {
		if peer.Name == adminName {
			return true
		}
	}
	return false
}

// getClientIP extracts the client IP from the request
func (s *Server) getClientIP(r *http.Request) string {
	directIP, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		directIP = r.RemoteAddr
	}

	// Only trust X-Forwarded-For if the direct connection is from a trusted proxy
	if s.isTrustedProxy(directIP) {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			return strings.TrimSpace(parts[0])
		}
	}

	return directIP
}

// isTrustedProxy checks if an IP is a trusted reverse proxy (localhost or local interface)
func (s *Server) isTrustedProxy(ip string) bool {
	// Trust localhost
	if ip == "127.0.0.1" || ip == "::1" {
		return true
	}

	// Trust the server's local interface IP (where HAProxy runs)
	if s.cfg().LocalInterface != "" && ip == s.cfg().LocalInterface {
		return true
	}

	// Trust the VPN server IP (first IP in VPN range)
	if s.cfg().VPNRange != "" {
		_, vpnNet, err := net.ParseCIDR(s.cfg().VPNRange)
		if err == nil {
			// Server IP is typically .1 in the range
			serverIP := vpnNet.IP.To4()
			if serverIP != nil {
				serverIP[3] = 1
				if ip == serverIP.String() {
					return true
				}
			}
		}
	}

	return false
}

// isInVPNRange checks if an IP address is within the configured VPN range
func (s *Server) isInVPNRange(ip string) bool {
	if s.cfg().VPNRange == "" {
		return false
	}

	_, vpnNet, err := net.ParseCIDR(s.cfg().VPNRange)
	if err != nil {
		return false
	}

	clientIP := net.ParseIP(ip)
	if clientIP == nil {
		return false
	}

	return vpnNet.Contains(clientIP)
}

// Health check handler - returns minimal response based on background check

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if s.health.IsHealthy() {
		w.WriteHeader(http.StatusOK)
	} else {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

// runHealthCheck performs internal health checks and updates status.
// Also the heartbeat for the iptables reconciler — piggybacks here (every
// 60s) instead of having its own ticker because the classifier is cheap
// and the two loops share the same "check the host state" cadence.
func (s *Server) runHealthCheck() {
	status := s.wg.GetInterfaceStatus()
	dnsRunning := !s.cfg().DNSMasqEnabled || s.dns.Status().Running
	haproxyRunning := !s.cfg().HAProxyEnabled || s.haproxy.GetStatus().Running

	// A box nobody can authenticate to is NOT healthy, even with every network
	// service up. Without the identity store there is no admin, no API token, no
	// way to approve a config-manager registration and no way to fix any of it
	// from the outside — the network keeps flowing while the box has become
	// unadministrable, which is a state a human must be told about.
	//
	// This was previously omitted, so a fresh install whose database directory
	// could not be created logged one ERROR at boot, continued, answered /health
	// with 200, and looked fine to every monitor. Found on a cold-start VM
	// 2026-09-18; it does not reproduce on a box where that directory already
	// exists, which is exactly why nothing caught it.
	//
	// It does not restart-loop: the unit restarts on process exit, not on this.
	identityOK := s.users != nil

	healthy := status.Up && dnsRunning && haproxyRunning && identityOK
	s.health.SetHealthy(healthy)
	if !identityOK {
		slog.Warn("unhealthy: identity store unavailable, so this box cannot authenticate anyone")
	}

	// Self-heal iptables drift. Runs even if other health signals are
	// degraded — a stale MASQUERADE is itself often the cause of the
	// degradation.
	s.reconcileIPTables()

	// Re-probe observability integrations (Prometheus metrics discovery) so the
	// served scrape config tracks which services are currently compatible.
	s.refreshMetricsTargets()

	// Notice node-exporter if someone installed it outside hz.
	s.detectNodeExporter()

	// Clock and pending patches: measured here, never during a scrape.
	s.hostFacts.refresh()

}

// startHealthCheck starts background health monitoring every 60 seconds
func (s *Server) startHealthCheck() {
	// Run initial check
	s.runHealthCheck()

	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()

		for range ticker.C {
			s.runHealthCheck()
			// A WG address changed by any path (wg0.conf reload, restore)
			// rebinds within a tick; the config funnels also call it at once.
			s.syncVPNListener()
		}
	}()
}

// Route setup

func (s *Server) setupRoutes() *http.ServeMux {
	mux := http.NewServeMux()

	// Public routes (no CSRF needed)
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/app/", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("/auth", s.handleAuth) // kept for invite flow compatibility
	mux.HandleFunc("/logout", s.handleLogout)
	mux.HandleFunc("/invite/", s.handleInvite)
	mux.HandleFunc("/share/", s.handleConfigSharePage)

	// Deploy API (per-service token auth, no admin/CSRF). Per-instance op:
	// the deploy token authenticates regardless of which peer serves.
	s.handlePeerInstanceSubtree(mux, "/api/deploy/", s.handleDeployAPI)

	// Static site upload API (per-service token auth, no admin/CSRF).
	// Per-instance: site files are local to each box, like deploy slots.
	s.handlePeerInstanceSubtree(mux, "/api/site/", s.handleSiteAPI)

	// A service token replacing itself (per-service token auth, no CSRF).
	s.handlePeerInstanceSubtree(mux, "/api/token/", s.handleTokenAPI)

	// IP Ban API (deploy token auth, no CSRF). Per-instance until Phase 4
	// LWW sync.
	s.handlePeerInstanceSubtree(mux, "/api/ban/", s.handleBanAPI)

	// Admin ban management
	mux.HandleFunc("/api/v1/bans", s.handleAPIBanList)
	mux.HandleFunc("/api/v1/bans/add", s.handleAPIBanAdd)
	mux.HandleFunc("/api/v1/bans/remove", s.handleAPIBanRemove)

	// Service integration
	mux.HandleFunc("/api/v1/services/integration", s.handleAPIServiceIntegration)

	// Sync (reuse existing handlers, they check isAdmin internally).
	// Per-instance: re-derives haproxy/dnsmasq state from current config.
	s.handlePeerInstance(mux, "/api/v1/services/sync/stream", s.handleSyncServicesStream)
	s.handlePeerInstance(mux, "/api/v1/services/sync/status", s.handleSyncStatus)
	s.handlePeerInstance(mux, "/api/v1/services/sync/cancel", s.handleSyncCancel)

	// Kept admin routes
	mux.HandleFunc("/admin/haproxy/deploy-script", s.handleHZClientScript) // services download this
	mux.HandleFunc("/admin/haproxy/hz-client", s.handleHZClientScript)     // new canonical path
	mux.HandleFunc("/admin/hz/install", s.handleHZInstallScript)           // curl|bash installer for the hz operator CLI
	mux.HandleFunc("/admin/hz-probe/install", s.handleProbeInstallScript)  // curl|bash installer for the outside-in vantage agent
	mux.HandleFunc("/admin/hz-probe/bin/", s.handleProbeBinary)            // hz-probe binaries for the installer above
	mux.HandleFunc("/admin/hz-agent/bin/", s.handleAgentBinary)            // hz-agent, the root daemon: fetched once, by a human, with sudo
	mux.HandleFunc("/admin/hz/bin/", s.handleHZBinary)                     // per-arch hz binaries (needs -tags hzembed)
	mux.HandleFunc("/admin/hz-child/install/", s.handleChildInstallScript) // nested hz bootstrap script, for a live grant
	mux.HandleFunc("/admin/hz-child/enrol/", s.handleChildEnrol)           // nested hz enrolment: public key up, peer + token down

	// Backup/restore API (Bearer token auth)
	mux.HandleFunc("/admin/backup/export", s.backupAuthMiddleware(s.handleBackupExport))
	mux.HandleFunc("/admin/backup/import", s.backupAuthMiddleware(s.handleBackupImport))

	// MCP Streamable HTTP endpoint (Bearer token auth)
	mcpSrv := NewMCPServer(s, s.version)
	mcpHandler := mcpSrv.StreamableHTTPHandler()
	mux.Handle("/mcp", s.mcpAuthMiddleware(mcpHandler))

	// Multi-instance HA peer plumbing — bound to WG only, and restricted to
	// configured peers. Registered in one place (registerPeerAPI) so the
	// middleware cannot be forgotten on a new route and the surface can be
	// enumerated by its access-control test.
	s.registerPeerAPI(mux)

	// API v1 auth routes (JSON, SameSite cookie auth). Per-instance: a
	// non-primary spare must still allow login/logout for read-only access.
	s.handlePeerInstance(mux, "/api/v1/auth/status", s.handleAPIAuthStatus)
	s.handlePeerInstance(mux, "/api/v1/auth/login", s.handleAPILogin)
	s.handlePeerInstance(mux, "/api/v1/auth/logout", s.handleAPILogout)

	// API v1 user accounts
	s.handlePeerInstance(mux, "/api/v1/auth/oidc/status", s.handleAPIOIDCStatus)
	s.handlePeerInstance(mux, "/api/v1/auth/oidc/start", s.handleAPIOIDCStart)
	s.handlePeerInstance(mux, "/api/v1/auth/oidc/callback", s.handleAPIOIDCCallback)
	s.handlePeerInstance(mux, "/api/v1/auth/login/totp", s.handleAPILoginTOTP)
	s.handlePeerInstance(mux, "/api/v1/auth/login/change-password", s.handleAPILoginChangePassword)
	s.handlePeerInstance(mux, "/api/v1/auth/login/passkey/begin", s.handleAPILoginPasskeyBegin)
	s.handlePeerInstance(mux, "/api/v1/auth/login/passkey/finish", s.handleAPILoginPasskeyFinish)
	mux.HandleFunc("/api/v1/account/factors", s.handleAPIAccountFactors)
	mux.HandleFunc("/api/v1/account/totp/enroll", s.handleAPIAccountTOTPEnroll)
	mux.HandleFunc("/api/v1/account/totp/confirm", s.handleAPIAccountTOTPConfirm)
	mux.HandleFunc("/api/v1/account/passkey/register/begin", s.handleAPIAccountPasskeyRegisterBegin)
	mux.HandleFunc("/api/v1/account/passkey/register/finish", s.handleAPIAccountPasskeyRegisterFinish)
	mux.HandleFunc("/api/v1/users", s.handleAPIUsers)
	mux.HandleFunc("/api/v1/users/password", s.handleAPIUserPassword)
	mux.HandleFunc("/api/v1/users/disable", s.handleAPIUserDisable)
	mux.HandleFunc("/api/v1/policy", s.handleAPIPolicy)
	mux.HandleFunc("/api/v1/settings/oidc", s.handleAPIOIDCSettings)
	mux.HandleFunc("/api/v1/settings/ntfy", s.handleAPINtfySettings)
	mux.HandleFunc("/api/v1/settings/oidc/discover", s.handleAPIOIDCDiscover)
	mux.HandleFunc("/api/v1/rate-limit", s.handleAPIRateLimit)
	mux.HandleFunc("/api/v1/dns/local", s.handleAPILocalDNS)
	mux.HandleFunc("/api/v1/dns/local/domain", s.handleAPILocalDNSDomain)

	// API v1 data routes
	mux.HandleFunc("/api/v1/dashboard", s.handleAPIDashboard)
	mux.HandleFunc("/api/v1/services", s.handleAPIServices)
	mux.HandleFunc("/api/v1/environments", s.handleAPIEnvironments)
	mux.HandleFunc("/api/v1/projects", s.handleAPIProjects)
	mux.HandleFunc("/api/v1/projects/feed", s.handleAPIProjectFeed)
	// The write half of the tree. Separate paths rather than a method switch on
	// /api/v1/projects, matching /api/v1/services/{add,edit}: a removal needs a
	// body (cascade, confirm) and a DELETE with a body is a thing every proxy
	// disagrees about.
	mux.HandleFunc("/api/v1/projects/add", s.handleAPIProjectAdd)
	mux.HandleFunc("/api/v1/projects/rm", s.handleAPIProjectRm)
	mux.HandleFunc("/api/v1/environments/add", s.handleAPIEnvironmentAdd)
	mux.HandleFunc("/api/v1/environments/set", s.handleAPIEnvironmentSet)
	mux.HandleFunc("/api/v1/environments/rm", s.handleAPIEnvironmentRm)
	// The tested staging -> prod release (handlers_api_deploys.go). Plain
	// registrations, so a non-primary refuses the POSTs
	// (nonPrimaryGuardMiddleware): reports and promotions are in node-local
	// hz.db and belong on the primary. A peer still answers the GETs, and a
	// check there finds no promotion row and refuses — fail-closed.
	mux.HandleFunc("/api/v1/environments/promote", s.handleAPIEnvironmentPromote)
	mux.HandleFunc("/api/v1/deploys/report", s.handleAPIDeployReport)
	mux.HandleFunc("/api/v1/deploys/check", s.handleAPIDeployCheck)
	mux.HandleFunc("/api/v1/deploys/latest", s.handleAPIDeployLatest)
	mux.HandleFunc("/api/v1/promotions", s.handleAPIPromotions)
	// N4a (handlers_api_artifacts.go, handlers_api_apply.go): the artifact
	// store, apply, hold, desired and the instance token. Same placement rule
	// as above — they write hz.db and belong on the primary.
	mux.HandleFunc("/api/v1/artifacts", s.handleAPIArtifacts)
	mux.HandleFunc("/api/v1/artifacts/", s.handleAPIArtifact)
	mux.HandleFunc("/api/v1/environments/apply", s.handleAPIEnvironmentApply)
	mux.HandleFunc("/api/v1/environments/hold", s.handleAPIEnvironmentHold(true))
	mux.HandleFunc("/api/v1/environments/unhold", s.handleAPIEnvironmentHold(false))
	mux.HandleFunc("/api/v1/deploys/desired", s.handleAPIDeployDesired)
	mux.HandleFunc("/api/v1/deploys/applied", s.handleAPIDeploysApplied)
	mux.HandleFunc("/api/v1/machines/hz-token", s.handleAPIInstanceToken) // pre-B3 alias, one release
	// Hz instances: nested hz with their own config — never machines.
	mux.HandleFunc(apitypes.HZInstancesPath, s.handleAPIHZInstances)
	mux.HandleFunc(apitypes.HZInstancesPath+"/add", s.handleAPIHZInstanceAdd)
	mux.HandleFunc(apitypes.HZInstancesPath+"/set", s.handleAPIHZInstanceSet)
	mux.HandleFunc(apitypes.HZInstancesPath+"/rm", s.handleAPIHZInstanceRm)
	mux.HandleFunc(apitypes.HZInstancesPath+"/token", s.handleAPIInstanceToken)
	// GET /api/v1/hz-instances/<name>/cert — that instance's token only
	// (instance_tls.go).
	mux.HandleFunc(apitypes.HZInstancesPath+"/", s.handleAPIHZInstanceSubtree)
	// The build registry (handlers_api_builds.go): builders, and the builds
	// they start, log, state and finish. Same placement rule: the numbers and
	// the logs are on the primary.
	mux.HandleFunc("/api/v1/build-agents", s.handleAPIBuildAgents)
	mux.HandleFunc("/api/v1/build-agents/", s.handleAPIBuildAgent)
	mux.HandleFunc("/api/v1/builders", s.handleAPIBuilders) // deprecated, one release
	mux.HandleFunc("/api/v1/builders/", s.handleAPIBuilder)
	mux.HandleFunc("/api/v1/builds", s.handleAPIBuilds)
	mux.HandleFunc("/api/v1/builds/seed", s.handleAPIBuildSeed)
	mux.HandleFunc("/api/v1/builds/", s.handleAPIBuild)
	// The one-command bootstrap of a nested hz (handlers_nested_bootstrap.go).
	// Generate writes config.json; the binary is fetched by the child over its
	// upstream VPN client with its instance token.
	mux.HandleFunc(apitypes.NestedBootstrapPath, s.handleAPINestedBootstrap)
	mux.HandleFunc("/api/v1/nested/bin/", s.handleNestedBinary)
	// Release lines (handlers_api_lines.go). Same placement rule: the POSTs
	// write hz.db or config.json and belong on the primary.
	mux.HandleFunc("/api/v1/backups/kept", s.handleAPIKeptBackup)
	mux.HandleFunc("/api/v1/restore-tests/report", s.handleAPIRestoreTestReport)
	mux.HandleFunc("/api/v1/projects/lines", s.handleAPIProjectLines)
	mux.HandleFunc("/api/v1/projects/lines/pin", s.handleAPILinePin(true))
	mux.HandleFunc("/api/v1/projects/lines/unpin", s.handleAPILinePin(false))
	// The machines: identity and segment membership. No project and no
	// environment — those are coordinates of an instance, not of a box
	// (docs/design/architecture.md, "Instance, not machine, carries the environment").
	mux.HandleFunc("/api/v1/machines", s.handleAPIMachines)
	mux.HandleFunc("/api/v1/machines/add", s.handleAPIMachineAdd)
	mux.HandleFunc("/api/v1/machines/set", s.handleAPIMachineSet)
	mux.HandleFunc("/api/v1/machines/rm", s.handleAPIMachineRm)
	// The hz instances: this one and its HA peers. Read-only; the project
	// column is a join against the machines above.
	mux.HandleFunc(apitypes.InstancesPath, s.handleAPIInstances)
	// The segments: what a machine's segment NAME resolves to — a project, a
	// range, an interface and the addressed members on it.
	mux.HandleFunc("/api/v1/segments", s.handleAPISegments)
	mux.HandleFunc("/api/v1/segments/add", s.handleAPISegmentAdd)
	mux.HandleFunc("/api/v1/segments/set", s.handleAPISegmentSet)
	mux.HandleFunc("/api/v1/segments/rm", s.handleAPISegmentRm)
	// What hz says one machine should look like, for a human. The PURE
	// projection and nothing composed onto it — the agent's own poll
	// (agent.DesiredPath) is a different question with a different answer.
	// Read-only: hz publishes and the agent collects, so there is no apply
	// beside this and there is not going to be one.
	mux.HandleFunc(apitypes.MachineProjectionPath, s.handleAPIMachineProjection)
	mux.HandleFunc("/api/v1/import", s.handleAPIImport)
	mux.HandleFunc("/api/v1/domains", s.handleAPIDomains)
	mux.HandleFunc("/api/v1/vpn/peers", s.handleAPIVPNPeers)
	mux.HandleFunc("/api/v1/zones", s.handleAPIZones)
	mux.HandleFunc("/api/v1/sync/pending", s.handleAPIPendingChanges)

	// What hz-agent polls for: this machine's desired state, rendered by the
	// pure halves hz already uses. Per-instance, because it describes the box
	// answering the request — a spare must serve its own, not the primary's.
	s.handlePeerInstance(mux, agent.DesiredPath, s.handleAgentDesired)

	// The other direction: what the machine found. POST is the agent's own
	// report, GET is the admin read behind the drift screen. Per-instance for
	// the same reason the poll is — a report is about the box that sent it,
	// to the hz it polls, and a peer must not serve another peer's record.
	s.handlePeerInstance(mux, agent.ObservedPath, s.handleAgentObserved)

	// Where a machine's agent credential is ISSUED. hz is the issuer since
	// item 13 — `hz-agent enroll` asks rather than minting its own and writing
	// hz's store, which is what a remote agent must never be able to do.
	// Admin-gated, and refused for a machine hz does not declare.
	//
	// Per-instance for the same reason the poll and the report are: a
	// credential is recorded beside the config of the hz that issued it, and a
	// spare must write its own store rather than the primary's.
	s.handlePeerInstance(mux, agent.EnrollPath, s.handleAPIAgentEnroll)

	// API v1 mutation routes
	mux.HandleFunc("/api/v1/services/add", s.handleAPIAddService)
	mux.HandleFunc("/api/v1/services/edit", s.handleAPIEditService)
	mux.HandleFunc("/api/v1/services/assign", s.handleAPIServiceAssign)
	mux.HandleFunc("/api/v1/services/delete", s.handleAPIDeleteService)
	mux.HandleFunc("/api/v1/services/delete/preview", s.handleAPIDeleteServicePreview)
	// DNS sync routes are per-instance: each peer manages its own A
	// record (round-robin DNS). See plan/plan.md "External DNS" — never
	// touch another peer's A record.
	s.handlePeerInstance(mux, "/api/v1/dns/sync", s.handleAPISyncDNS)
	s.handlePeerInstance(mux, "/api/v1/dns/sync-all", s.handleAPISyncAllDNS)
	mux.HandleFunc("/api/v1/ports", s.handleAPIPorts)
	mux.HandleFunc("/api/v1/ports/exclusions", s.handleAPIPortExclusions)
	mux.HandleFunc("/api/v1/ports/observed", s.handleAPIPortsObserved) // what is actually listening
	mux.HandleFunc("/api/v1/dns/drift", s.handleAPIDNSDriftStatus)
	mux.HandleFunc("/api/v1/dns/drift/clear", s.handleAPIClearDNSDrift)
	mux.HandleFunc("/api/v1/zones/records", s.handleAPIZoneRecords)
	mux.HandleFunc("/api/v1/zones/records/add", s.handleAPIRecordAdd)
	mux.HandleFunc("/api/v1/zones/records/edit", s.handleAPIRecordEdit)
	mux.HandleFunc("/api/v1/zones/records/delete", s.handleAPIRecordDelete)
	mux.HandleFunc("/api/v1/zones/records/set", s.handleAPIRecordSet)
	mux.HandleFunc("/api/v1/zones/tombstones/cancel", s.handleAPITombstoneCancel)
	mux.HandleFunc("/api/v1/zones/subzone", s.handleAPIAddSubZone)
	mux.HandleFunc("/api/v1/ssl/request-cert", s.handleAPIRequestCert)
	mux.HandleFunc("/api/v1/ssl/test-issue", s.handleAPISSLTestIssue)
	mux.HandleFunc("/api/v1/domains/ssl/add", s.handleAPIDomainSSLAdd)
	// Proposals: an agent proposes with a proposer token, a person approves
	// with their code (proposals.go).
	mux.HandleFunc(apitypes.ProposalsPath, s.handleAPIProposals)
	mux.HandleFunc(apitypes.ProposalsPath+"/", s.handleAPIProposal)
	mux.HandleFunc(apitypes.ProposerTokensPath, s.handleAPIProposerTokens)
	mux.HandleFunc(apitypes.ProposerTokensPath+"/revoke", s.handleAPIProposerTokenRevoke)
	mux.HandleFunc("/api/v1/domains/ssl/remove", s.handleAPIDomainSSLRemove)
	// Trigger-sync is per-instance: re-derives haproxy/dnsmasq state.
	s.handlePeerInstance(mux, "/api/v1/services/sync", s.handleAPITriggerSync)
	mux.HandleFunc("/api/v1/vpn/peers/add", s.handleAPIAddPeer)
	mux.HandleFunc("/api/v1/vpn/peers/edit", s.handleAPIEditPeer)
	mux.HandleFunc("/api/v1/vpn/peers/delete", s.handleAPIDeletePeer)
	mux.HandleFunc("/api/v1/vpn/peers/toggle-admin", s.handleAPIToggleAdmin)
	mux.HandleFunc("/api/v1/vpn/peers/set-profile", s.handleAPISetPeerProfile)
	// Per-instance subsystem reload.
	s.handlePeerInstance(mux, "/api/v1/vpn/reload", s.handleAPIReloadWG)
	mux.HandleFunc("/api/v1/vpn/peers/config", s.handleAPIGetPeerConfig)
	mux.HandleFunc("/api/v1/vpn/peers/rekey", s.handleAPIRekeyPeer)
	// A client re-keying itself, through its own tunnel (rekey_self.go).
	mux.HandleFunc("/api/v1/vpn/self/rekey", s.handleAPISelfRekey)
	mux.HandleFunc("/api/v1/vpn/config-shares", s.handleAPIListConfigShares)
	mux.HandleFunc("/api/v1/vpn/config-shares/delete", s.handleAPIDeleteConfigShare)
	mux.HandleFunc("/api/v1/vpn/invites", s.handleAPIListInvites)
	mux.HandleFunc("/api/v1/vpn/invites/create", s.handleAPICreateInvite)
	mux.HandleFunc("/api/v1/vpn/invites/delete", s.handleAPIDeleteInvite)
	// The invitee's two calls: no session, the token is the credential, kiosk vhost only.
	mux.HandleFunc("/api/v1/vpn/invite/check", s.handleAPIInviteCheck)
	mux.HandleFunc("/api/v1/vpn/invite/redeem", s.handleAPIInviteRedeem)

	// HA fleet routes
	mux.HandleFunc("/api/v1/ha/status", s.handleAPIHAStatus)
	mux.HandleFunc("/api/v1/ha/create-join-token", s.handleAPIHACreateJoinToken)
	// HA join routes (public, token-authed by the join script)
	mux.HandleFunc("/admin/ha/join-script", s.handleHAJoinScript)
	mux.HandleFunc("/admin/ha/hz-binary", s.handleHABinary)
	mux.HandleFunc("/admin/ha/join-complete", s.handleHAJoinComplete)

	// MFA routes — status/enroll/verify are accessible from jail (VPN peer auth by IP)
	mux.HandleFunc("/api/v1/mfa/status", s.handleAPIMFAStatus)
	mux.HandleFunc("/api/v1/mfa/enroll", s.handleAPIMFAEnroll)
	mux.HandleFunc("/api/v1/mfa/verify", s.handleAPIMFAVerify)
	// Passkeys, the other second factor. Same jail-accessible, peer-IP-authed
	// footing as the TOTP routes above — they are how a jailed peer gets out.
	mux.HandleFunc("/api/v1/mfa/passkey/register/begin", s.handleAPIPasskeyRegisterBegin)
	mux.HandleFunc("/api/v1/mfa/passkey/register/finish", s.handleAPIPasskeyRegisterFinish)
	mux.HandleFunc("/api/v1/mfa/passkey/assert/begin", s.handleAPIPasskeyAssertBegin)
	mux.HandleFunc("/api/v1/mfa/passkey/assert/finish", s.handleAPIPasskeyAssertFinish)
	mux.HandleFunc("/api/v1/mfa/passkey/delete", s.handleAPIPasskeyDelete)
	// MFA admin routes
	mux.HandleFunc("/api/v1/mfa/settings", s.handleAPIMFASettings)
	mux.HandleFunc("/api/v1/mfa/reset", s.handleAPIMFAReset)
	mux.HandleFunc("/api/v1/mfa/grant-session", s.handleAPIMFAGrantSession)
	mux.HandleFunc("/api/v1/mfa/revoke-session", s.handleAPIMFARevokeSession)
	mux.HandleFunc(apitypes.MFAForeverPath, s.handleAPIMFAForever)
	mux.HandleFunc("/api/v1/admin-token/disable", s.handleAPIAdminTokenDisable)
	mux.HandleFunc(apitypes.AdminTokenRotatePath, s.handleAPIAdminTokenRotate)
	mux.HandleFunc(apitypes.AdminTokenNetsPath, s.handleAPIAdminTokenNets)
	mux.HandleFunc(apitypes.ServiceTokenRotatePath, s.handleAPIServiceTokenRotate)
	mux.HandleFunc("/api/v1/account/peers", s.handleAPIAccountPeers)
	mux.HandleFunc("/api/v1/account/peers/claim", s.handleAPIAccountPeerOwnership)
	mux.HandleFunc("/api/v1/account/peers/release", s.handleAPIAccountPeerOwnership)
	mux.HandleFunc("/api/v1/account/totp/test", s.handleAPIAccountTOTPTest)
	mux.HandleFunc("/api/v1/account/passkey/test/begin", s.handleAPIAccountPasskeyTestBegin)
	mux.HandleFunc("/api/v1/account/passkey/test/finish", s.handleAPIAccountPasskeyTestFinish)
	mux.HandleFunc("/api/v1/account/tokens", s.handleAPIAccountTokens)
	mux.HandleFunc("/api/v1/account/tokens/", s.handleAPIAccountTokenDelete)
	mux.HandleFunc("/api/v1/account/tokens/rotate", s.handleAPIAccountTokenRotate)
	mux.HandleFunc("/api/v1/pci/controls", s.handleAPIPCIControls)
	mux.HandleFunc("/api/v1/pci/level", s.handleAPIPCILevel)
	mux.HandleFunc("/api/v1/mfa/exception", s.handleAPIMFAException)
	mux.HandleFunc("/api/v1/mfa/exception/revoke", s.handleAPIMFAExceptionRevoke)
	mux.HandleFunc("/api/v1/vpn/peers/tag", s.handleAPIPeerTag)
	mux.HandleFunc(apitypes.PeerDestinationsPath, s.handleAPIPeerDestinations)

	// Config manager. The first three are the machine protocol, authenticated
	// as a VPN peer rather than as an admin — register is the one endpoint an
	// unapproved box may reach. The rest are admin. See
	// handlers_configmgr.go, whose header documents the status codes an agent
	// depends on to tell a denial from an unknown.
	mux.HandleFunc("/api/v1/cm/register", s.handleAPICMRegister)
	mux.HandleFunc("/api/v1/cm/register/", s.handleAPICMRegisterPoll)
	mux.HandleFunc("/api/v1/cm/config", s.handleAPICMConfig)
	mux.HandleFunc("/api/v1/cm/registrations", s.handleAPICMRegistrations)
	mux.HandleFunc("/api/v1/cm/registrations/", s.handleAPICMRegistrationAction)
	// Enrolled boxes. Registered from the shared constant rather than a
	// literal: the CLI reads the same one, so a rename is one edit instead of
	// two places that agree until they do not. cm_routes_test.go drives the
	// real mux with these constants for the same reason.
	mux.HandleFunc(apitypes.CMPathMachines, s.handleAPICMMachines)
	mux.HandleFunc(apitypes.CMPathMachines+"/", s.handleAPICMMachine)
	mux.HandleFunc("/api/v1/cm/configs", s.handleAPICMConfigs)
	mux.HandleFunc("/api/v1/cm/configs/", s.handleAPICMConfigByID)
	mux.HandleFunc("/api/v1/cm/resolve", s.handleAPICMResolve)
	mux.HandleFunc("/api/v1/cm/promote/gate", s.handleAPICMPromotionGate)
	mux.HandleFunc("/api/v1/cm/current-key", s.handleAPICMCurrentKey)
	// Version drift: the declared version of every instance's rung beside the
	// version that instance last reported. The join
	// docs/design/example-projection.md §7 records as missing — see
	// handlers_version_drift.go. Not the agent channel: different clock.
	mux.HandleFunc(apitypes.CMPathVersionDrift, s.handleAPICMVersionDrift)
	// Key custody. These read and write the CONFIG, not the identity store, so
	// they are gated on isAdmin alone and keep working on a box whose database
	// failed to open — which is exactly the box somebody is recovering.
	mux.HandleFunc(apitypes.CMPathRecovery, s.handleAPICMRecovery)
	mux.HandleFunc(apitypes.CMPathRecoveryRecipients, s.handleAPICMRecoveryRecipients)
	mux.HandleFunc(apitypes.CMPathRecoveryRecipients+"/", s.handleAPICMRecoveryRecipients)
	mux.HandleFunc(apitypes.CMPathRecoveryWraps, s.handleAPICMRecoveryWraps)

	// System health (on-host software stack). Per-instance — each peer reports
	// its own view; downstream/network checks live at /api/v1/checks.
	s.handlePeerInstance(mux, "/api/v1/system/health", s.handleAPISystemHealth)
	// On-host fixers. All per-instance: each peer repairs its own system.
	s.handlePeerInstance(mux, "/api/v1/system/fix/ip-forwarding", s.handleAPISystemFixIPForwarding)
	s.handlePeerInstance(mux, "/api/v1/system/fix/masquerade", s.handleAPISystemFixMasquerade)
	s.handlePeerInstance(mux, "/api/v1/system/fix/wg-forward-chain", s.handleAPISystemFixWGForwardChain)
	s.handlePeerInstance(mux, "/api/v1/system/fix/wg-rules", s.handleAPISystemFixWGRules)
	s.handlePeerInstance(mux, "/api/v1/system/fix/log-retention", s.handleAPISystemFixLogRetention)
	// There is no /api/v1/wg/create-config and no /api/v1/haproxy/fix-logging.
	// Both did their work by piping an hz-built shell string into
	// `systemd-run … bash -c` to escape hz's own ProtectSystem=strict sandbox,
	// which is §5.2 rules 1 and 3 at once, and between them they were the only
	// reason the systemdRun helper existed. They moved to the binaries that own
	// the files (docs/design/privilege-audit.md §7 A):
	//
	//   wg0.conf             sudo hz-agent wg-create-config     (refuses to replace one)
	//   haproxy's logging    sudo homelab-horizon fix-haproxy-logging
	//
	// hz still DIAGNOSES both — /api/v1/system/health carries the verdict and
	// the System Health card names the command, the same shape the unit rows
	// and the dependency rows already have.
	s.handlePeerInstance(mux, "/api/v1/dnsmasq/write-config", s.handleAPIDNSMasqWriteConfig)
	s.handlePeerInstance(mux, "/api/v1/dnsmasq/reload", s.handleAPIDNSMasqReload)
	s.handlePeerInstance(mux, "/api/v1/dnsmasq/start", s.handleAPIDNSMasqStart)
	s.handlePeerInstance(mux, "/api/v1/dnsmasq/fix-interfaces", s.handleAPIDNSMasqFixInterfaces)
	s.handlePeerInstance(mux, "/api/v1/system/apt-audit", s.handleAPISystemAptAudit)
	s.handlePeerInstance(mux, "/api/v1/system/metrics", s.handleAPISystemMetrics)

	// IPTables rule inventory + bless/unbless/reconcile. All per-instance
	// (iptables is a local-machine concern, bless is local-only). There is no
	// remove: hz will not run `iptables -D` with a table, chain and args from
	// a request body (privilege-classification.md §3.3). Reconcile deletes
	// stale rules; an unknown rule is not hz's to delete, and the UI hands the
	// operator the shell command for it.
	s.handlePeerInstance(mux, "/api/v1/iptables/rules", s.handleAPIIPTablesRules)
	s.handlePeerInstance(mux, "/api/v1/iptables/bless", s.handleAPIIPTablesBless)
	s.handlePeerInstance(mux, "/api/v1/iptables/unbless", s.handleAPIIPTablesUnbless)
	s.handlePeerInstance(mux, "/api/v1/iptables/reconcile", s.handleAPIIPTablesReconcile)

	// API v1 settings routes
	mux.HandleFunc("/api/v1/settings", s.handleAPISettings)
	// Per-instance: each peer manages its own public-IP detection.
	s.handlePeerInstance(mux, "/api/v1/public-ip/override", s.handleAPISetPublicIPOverride)
	s.handlePeerInstance(mux, "/api/v1/public-ip/refresh", s.handleAPIRefreshPublicIP)
	mux.HandleFunc("/api/v1/zones/add", s.handleAPIAddZone)
	mux.HandleFunc("/api/v1/zones/edit", s.handleAPIEditZone)
	mux.HandleFunc("/api/v1/zones/delete", s.handleAPIDeleteZone)
	// Per-instance haproxy ops: each peer writes/reloads its own config.
	s.handlePeerInstance(mux, "/api/v1/haproxy/write-config", s.handleAPIHAProxyWriteConfig)
	s.handlePeerInstance(mux, "/api/v1/haproxy/reload", s.handleAPIHAProxyReload)
	mux.HandleFunc("/api/v1/haproxy/config-preview", s.handleAPIHAProxyConfigPreview)
	mux.HandleFunc("/api/v1/doctor", s.handleAPIDoctor)
	mux.HandleFunc("/api/v1/checks", s.handleAPIChecks)
	mux.HandleFunc("/api/v1/checks/history", s.handleAPICheckHistory)
	mux.HandleFunc("/api/v1/checks/history/all", s.handleAPIAllCheckHistory)
	mux.HandleFunc("/api/v1/checks/add", s.handleAPIAddCheck)
	mux.HandleFunc("/api/v1/checks/delete", s.handleAPIDeleteCheck)
	mux.HandleFunc("/api/v1/checks/toggle", s.handleAPIToggleCheck)
	mux.HandleFunc("/api/v1/checks/run", s.handleAPIRunCheck)
	mux.HandleFunc(apitypes.ProbeDiagnosisPath, s.handleAPIProbeDiagnosis)
	mux.HandleFunc("/api/v1/checks/remotes", s.handleAPIRemotes)
	mux.HandleFunc("/api/v1/checks/remotes/add", s.handleAPIRemoteAdd)
	mux.HandleFunc("/api/v1/checks/remotes/update", s.handleAPIRemoteUpdate)
	mux.HandleFunc("/api/v1/checks/remotes/delete", s.handleAPIRemoteDelete)
	mux.HandleFunc("/api/v1/checks/remotes/test", s.handleAPIRemoteTest)
	mux.HandleFunc("/api/v1/checks/remotes/token", s.handleAPIRemoteToken)
	mux.HandleFunc("/api/v1/probe/report", s.handleProbeReport) // push ingest, public vhost

	// Integration discovery endpoints (network-restricted: local/VPN/admin).
	// Pull-style integrations: a central consumer scrapes hz for the config.
	mux.HandleFunc("/metrics", s.handleMetrics)
	mux.HandleFunc("/integration/prometheus/scrape.yaml", s.handleIntegrationPromScrape)
	mux.HandleFunc("/integration/prometheus/targets.json", s.handleIntegrationPromTargets)
	mux.HandleFunc("/integration/prometheus/setup.sh", s.handleIntegrationSetupScript)
	mux.HandleFunc("/integration/grafana/dashboard.json", s.handleIntegrationGrafanaDashboard)
	mux.HandleFunc("/api/v1/integration/scrape-token", s.handleIntegrationScrapeToken)

	// Observability topology (admin): declared hosts + Prometheus exporters.
	mux.HandleFunc("/api/v1/topology", s.handleAPITopology)
	mux.HandleFunc("/api/v1/topology/hosts", s.handleAPITopologyHosts)
	mux.HandleFunc("/api/v1/topology/hosts/show", s.handleAPITopologyHostShow)
	// The host screen's one read: every host at once, with each dependant's
	// authored value AND what it resolves to. See handlers_topology_hosts_view.go.
	mux.HandleFunc("/api/v1/topology/hosts/view", s.handleAPITopologyHostsView)
	mux.HandleFunc("/api/v1/topology/hosts/set", s.handleAPITopologyHostSet)
	mux.HandleFunc("/api/v1/topology/hosts/adopt", s.handleAPITopologyHostAdopt)
	mux.HandleFunc("/api/v1/topology/exporters", s.handleAPITopologyExporters)
	mux.HandleFunc("/api/v1/topology/scrape-exclusions", s.handleAPITopologyScrapeExclusions)
	mux.HandleFunc("/api/v1/topology/reprobe", s.handleAPITopologyReprobe)
	mux.HandleFunc("/api/v1/services/scan-metrics", s.handleAPIServiceScanMetrics)

	// React SPA
	s.setupSPA(mux)

	return mux
}

// handler returns the fully-wrapped HTTP handler (mux + middlewares).
func (s *Server) handler() http.Handler {
	inner := s.apiVersionMiddleware(s.nonPrimaryGuardMiddleware(s.setupRoutes()))
	s.replayMu.Lock()
	s.replay = inner // what an approved proposal is replayed through (proposals.go)
	s.replayMu.Unlock()
	return securityHeadersMiddleware(crossOriginGuard(inner))
}

// crossOriginGuard refuses a state-changing browser request from any origin
// but hz's own (net/http.CrossOriginProtection: Sec-Fetch-Site, else Origin
// against Host). The sessions are SameSite=Strict, which does NOT cover this:
// "site" is the registrable domain, so every sibling name (a static site hz
// serves, any service behind it) is same-site with hz's UI and the browser
// sends the cookie. A text/plain form POST needs no preflight, and the JSON
// handlers decode whatever body arrives. GET and HEAD pass, and so does a
// client that is not a browser, which sends neither header: the CLI, agents
// and hz-client are untouched. Pinned by cross_origin_test.go.
func crossOriginGuard(next http.Handler) http.Handler {
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		slog.Warn("refused a cross-origin request", "method", r.Method, "path", r.URL.Path,
			"origin", r.Header.Get("Origin"), "sec_fetch_site", r.Header.Get("Sec-Fetch-Site"))
		writeJSONError(w, http.StatusForbidden, "cross-origin request refused")
	}))
	return cop.Handler(next)
}

// securityHeadersMiddleware sets baseline security response headers on the
// admin UI/API. No CSP — the React SPA would need a tailored policy, tracked
// separately; these are the safe, app-agnostic headers.
func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// ensureServicesRunning brings up the subsystems hz is responsible for and
// records honestly what happened. See startup_plan.go for why the result is
// kept rather than logged and discarded.
//
// It returns the per-subsystem state so Run() can decide what to tell systemd
// and the log. It never stops hz from serving.
func (s *Server) ensureServicesRunning() []SubsystemState {
	// Ensure all services have API tokens
	tokensGenerated := false
	services := s.cfg().Services
	for i := range services {
		if services[i].Token == "" {
			services[i].EnsureToken()
			tokensGenerated = true
		}
	}
	if tokensGenerated {
		if err := s.updateConfig(func(cfg *config.Config) {
			cfg.Services = services
		}); err != nil {
			slog.Warn("updateConfig service tokens", "err", err)
		}
	}

	// In Docker, skip service management (no systemd)
	if _, err := os.Stat("/.dockerenv"); err == nil {
		slog.Info("running in Docker: skipping service startup (no systemd)")
		return nil
	}

	// Say what is missing, unconditionally. There is no longer a flag that
	// could install them instead: hz never installs packages at boot, so the
	// only thing startup can do about an absent dependency is name it and the
	// command that fixes it. An install with none of the dependencies present
	// used to produce cryptic start failures and no statement that the packages
	// simply were not there.
	if missing := autoheal.Missing(s.cfg()); len(missing) > 0 {
		pkgs := make([]string, 0, len(missing))
		for _, d := range missing {
			pkgs = append(pkgs, d.Package)
		}
		slog.Warn("dependencies missing; run `homelab-horizon install-deps`",
			"packages", strings.Join(pkgs, " "))
	}

	for _, p := range planStartup(s.observeSubsystems()) {
		s.subsystems.set(s.applySubsystemPlan(p))
	}
	return s.subsystems.all()
}

// observeSubsystems reads the machine. The only impure half of the startup
// decision; everything it returns feeds planStartup, which is pure.
func (s *Server) observeSubsystems() subsystemObservation {
	cfg := s.cfg()
	o := subsystemObservation{
		WGConfigPath: cfg.WGConfigPath,
		DNSEnabled:   cfg.DNSMasqEnabled,
		DNSChild:     cfg.Upstream != nil,
		HAEnabled:    cfg.HAProxyEnabled,
	}

	if cfg.WGConfigPath != "" {
		if _, err := os.Stat(cfg.WGConfigPath); err == nil {
			o.WGConfigExists = true
		}
	}
	o.WGUp = s.wg.GetInterfaceStatus().Up

	if o.DNSEnabled {
		_, err := exec.LookPath("dnsmasq")
		o.DNSBinaryOnPath = err == nil
		st := s.dns.Status()
		o.DNSConfigPath = cfg.DNSMasqConfigPath
		o.DNSConfigExists = st.ConfigExists
		o.DNSRunning = st.Running
		o.DNSMissingIface = st.MissingInterfaces
	}

	if o.HAEnabled {
		_, err := exec.LookPath("haproxy")
		o.HABinaryOnPath = err == nil
		o.HARunning = s.haproxy.GetStatus().Running
	}

	return o
}

// applySubsystemPlan executes one plan and reports the resulting state.
func (s *Server) applySubsystemPlan(p subsystemPlan) SubsystemState {
	if p.Skip != "" {
		// Not an error: hz was never asked to run this, or cannot yet. Said
		// once, plainly, with the thing to do about it.
		slog.Warn("subsystem not started", "subsystem", p.Name, "reason", p.Skip)
		return SubsystemState{Name: p.Name, Status: skipStatus(p.Skip), Detail: p.Skip}
	}

	if p.WriteConfig {
		if err := s.writeSubsystemConfig(p.Name); err != nil {
			detail := "could not write its configuration: " + err.Error()
			slog.Error("subsystem config write failed", "subsystem", p.Name, "err", err)
			return SubsystemState{Name: p.Name, Status: monitor.StatusFailed, Detail: detail}
		}
		slog.Info("subsystem configuration written", "subsystem", p.Name)
	}

	if p.Start {
		if err := s.startSubsystem(p.Name); err != nil {
			detail := "failed to start: " + err.Error()
			slog.Error("subsystem failed to start", "subsystem", p.Name, "err", err)
			return SubsystemState{Name: p.Name, Status: monitor.StatusFailed, Detail: detail}
		}
		slog.Info("subsystem started", "subsystem", p.Name)
	}

	return SubsystemState{Name: p.Name, Status: monitor.StatusOK, Detail: "running"}
}

// skipStatus classifies a skip reason. A subsystem switched off in the config
// is disabled — a decision, not a fault, and nothing should page about it.
// Anything else (not installed, not configured yet) is a warning: hz is not
// broken, but it is not doing that job either, and silence there is how a
// gateway ends up with no DNS and a green dashboard.
func skipStatus(reason string) string {
	if strings.Contains(reason, "disabled in the configuration") || strings.HasPrefix(reason, childDNSMasqSkipPrefix) {
		return monitor.StatusDisabled
	}
	return monitor.StatusWarning
}

func (s *Server) writeSubsystemConfig(name string) error {
	if name != SubsystemDNSMasq {
		return nil
	}
	if err := s.dns.WriteConfig(); err != nil {
		return err
	}
	return s.dns.SetRecords(s.cfg().DeriveDNSRecords())
}

func (s *Server) startSubsystem(name string) error {
	switch name {
	case SubsystemWireGuard:
		return s.wg.InterfaceUp()
	case SubsystemDNSMasq:
		return s.dns.Start()
	case SubsystemHAProxy:
		return s.haproxy.Start()
	}
	return nil
}

// probeSubsystem is the monitor's live re-read of a subsystem. It is what
// turns a startup failure into a check row that keeps failing — and clears
// itself once someone fixes it — rather than a line in the journal.
func (s *Server) probeSubsystem(name string) error {
	st, ok := s.subsystems.get(name)
	if !ok {
		return fmt.Errorf("unknown subsystem %q", name)
	}
	if st.Status == monitor.StatusDisabled {
		return nil
	}
	switch name {
	case SubsystemWireGuard:
		cfg := s.cfg()
		if cfg.WGConfigPath != "" {
			if _, err := os.Stat(cfg.WGConfigPath); err != nil {
				return monitor.Warnf("%s", st.Detail)
			}
		}
		if !s.wg.GetInterfaceStatus().Up {
			return fmt.Errorf("WireGuard interface %s is down", cfg.WGInterface)
		}
	case SubsystemDNSMasq:
		if _, err := exec.LookPath("dnsmasq"); err != nil {
			return monitor.Warnf("the dnsmasq binary is not installed (homelab-horizon install-deps)")
		}
		if !s.dns.Status().Running {
			return errors.New("dnsmasq is not running")
		}
	case SubsystemHAProxy:
		if _, err := exec.LookPath("haproxy"); err != nil {
			return monitor.Warnf("the haproxy binary is not installed (homelab-horizon install-deps)")
		}
		if !s.haproxy.GetStatus().Running {
			return errors.New("HAProxy is not running")
		}
	}
	return nil
}

// startRoute53Sync runs the background public-IP detector. Unlike the prior
// gated version, this always starts when the interval is positive — adding an
// external service later does not require a restart.
func (s *Server) startRoute53Sync() {
	interval := s.cfg().PublicIPInterval
	if interval <= 0 {
		return
	}

	if s.cfg().PublicIPOverride != "" {
		slog.Debug("public IP detection disabled (override active)", "ip", s.cfg().PublicIPOverride)
		return
	}

	// Named for what it does rather than for one consumer of it. The loop is
	// public-IP DETECTION — WireGuard client configs, the pinned-IP warnings
	// and the settings page all read the cached value, so it runs on a box
	// with no DNS provider at all. Only the record-sync half is conditional,
	// and it no-ops on its own when nothing derives a record. Logging it as
	// "Route53 sync" made a box with no provider look like it was talking to
	// AWS; say which half is live instead.
	slog.Info("starting public IP detection", "interval_s", interval,
		"dns_record_sync", len(s.cfg().DeriveRoute53Records()) > 0)

	go func() {
		ticker := time.NewTicker(time.Duration(interval) * time.Second)
		defer ticker.Stop()

		for range ticker.C {
			s.syncPublicIPAndRecords()
		}
	}()
}

// refreshPublicIP detects the current public IP, updates the cache and
// last-checked timestamp, and reports whether the IP actually changed.
// Returns (changed, err). On error the cache is not modified — the caller can
// detect ongoing failure via IsPublicIPStale.
func (s *Server) refreshPublicIP() (bool, error) {
	if s.cfg().PublicIPOverride != "" {
		// Override path: keep cache consistent but don't hit the network.
		// We still mark "last checked = now" so staleness logic treats
		// override hosts as fresh.
		return false, nil
	}
	newIP, err := route53.GetPublicIP()
	if err != nil {
		return false, err
	}
	prev := s.cfg().PublicIP
	changed := prev != newIP
	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.PublicIP = newIP
		cfg.PublicIPLastChecked = time.Now().Unix()
	}); err != nil {
		slog.Warn("updateConfig publicIP", "err", err)
	}
	if changed && prev != "" {
		slog.Info("public IP changed", "ip", newIP, "prev", prev)
	}
	return changed, nil
}

// refreshPublicIPIfStale fires a refresh only when the cache is past max-age.
// Safe to call from mutation handlers (they spawn it in a goroutine).
func (s *Server) refreshPublicIPIfStale() {
	if !s.cfg().IsPublicIPStale() {
		return
	}
	if _, err := s.refreshPublicIP(); err != nil {
		slog.Warn("stale-cache public IP refresh failed", "err", err)
	}
}

// recordReconcileInterval is how often published records are compared against
// the zone even when the public IP has not moved.
//
// Without it the only trigger was an address change, which meant nothing else
// about a record was ever reconciled: a lowered TTL, a record edited by hand in
// the console, or a value left behind by a sync that failed would all sit wrong
// until the address happened to move — and for a TTL, that is exactly the event
// it existed to shorten. Not every cycle, because each record costs an AWS CLI
// invocation and the public IP is checked far more often than records drift.
const recordReconcileInterval = 15 * time.Minute

// shouldSyncRecords decides whether to walk the records this cycle, and stamps
// the reconcile clock when it says yes. Split from the sync itself so the
// schedule can be tested without reaching AWS.
func (s *Server) shouldSyncRecords(ipChanged bool) bool {
	s.reconcileMu.Lock()
	defer s.reconcileMu.Unlock()

	// The zero value is far in the past, so the first cycle after start always
	// reconciles — which is what makes a config change take effect promptly
	// rather than at the next address change.
	due := time.Since(s.lastRecordReconcile) >= recordReconcileInterval
	if ipChanged || due {
		s.lastRecordReconcile = time.Now()
		return true
	}
	return false
}

func (s *Server) syncPublicIPAndRecords() {
	changed, err := s.refreshPublicIP()
	if err != nil {
		slog.Warn("failed to get public IP", "err", err)
		return
	}

	if !s.shouldSyncRecords(changed) {
		return
	}

	reason := "reconcile"
	if changed {
		reason = "public IP changed"
	}
	s.syncExternalDNSRecords(reason)
}

// syncExternalDNSRecords publishes every service's external DNS this hz
// publishes itself, and reports every name it leaves out: a name a nested hz
// hands its parent at DEBUG (correct, not a failure), a name in a zone with no
// provider at ERROR with the reason (nothing publishes it).
func (s *Server) syncExternalDNSRecords(reason string) {
	records, skipped := s.cfg().DeriveRoute53Plan()
	for _, sk := range skipped {
		if sk.Delegated {
			slog.Debug("external DNS: not written here; the parent hz publishes it",
				"service", sk.Service, "record", sk.Name, "reason", sk.Reason)
			continue
		}
		slog.Error("DNS sync failed", "service", sk.Service, "record", sk.Name, "err", sk.Reason)
	}
	if len(records) == 0 {
		return
	}
	if s.dnsSyncBlocked() {
		slog.Warn("external DNS held: DNS drift block active (clear drift to resume)", "reason", reason)
		return
	}

	slog.Info("syncing DNS records", "count", len(records), "reason", reason)

	results, err := s.publishExternalDNS(s.newDNSSyncRun(), records)
	for _, res := range results {
		switch {
		case res.Err != nil:
			slog.Error("DNS sync failed", "record", res.Name, "err", res.Err)
		case res.Changed:
			slog.Info("DNS record updated", "record", res.Name, "value", strings.Join(res.Values, ","))
		}
	}
	if errors.Is(err, errDNSDriftBlocked) {
		slog.Warn("external DNS stopped: drift detected (clear drift to resume)")
	}
}

const (
	certRenewalInterval = 12 * time.Hour
	certRenewalDays     = 30 // renew when cert expires within this many days
)

// startCertRenewal runs a background ticker that checks for certificates
// nearing expiry (or missing) and renews them without operator action.
// This is the prerequisite for Phase 2 ACME deterministic ownership —
// without it, a non-primary spare can never renew anything on its own
// because the mutating sync endpoint is guarded.
func (s *Server) startCertRenewal() {
	if !s.cfg().SSLEnabled {
		return
	}
	if len(s.cfg().DeriveSSLDomains()) == 0 && !s.cfg().HasInstanceDomains() {
		return
	}

	slog.Info("starting cert renewal sweep", "interval", certRenewalInterval, "renew_within_days", certRenewalDays)

	go func() {
		// First sweep shortly after startup so fresh instances converge.
		time.Sleep(1 * time.Minute)
		s.certRenewalSweep()

		ticker := time.NewTicker(certRenewalInterval)
		defer ticker.Stop()
		for range ticker.C {
			s.certRenewalSweep()
		}
	}()
}

// certRenewalSweep checks every configured SSL domain and renews certs
// that are missing, have stale SANs, or expire within certRenewalDays.
//
// In a fleet, each domain is deterministically assigned to one peer via
// certOwner(). This peer is responsible for renewal; all others skip.
// When the owner is down, ownership shifts to the next peer in the hash
// ring automatically (because alivePeers() excludes unreachable nodes).
func (s *Server) certRenewalSweep() {
	cfg := s.cfg()
	sslDomains := cfg.DeriveSSLDomains()
	if !cfg.SSLEnabled {
		return
	}
	// Nested instances' certificates: issued here, filed apart from this
	// hz's own, never packaged into its HAProxy (instance_tls.go).
	s.renewInstanceCerts(cfg)
	if len(sslDomains) == 0 {
		return
	}

	// Determine ownership when running in a fleet.
	alive := s.alivePeers() // nil in standalone mode
	if len(alive) > 0 {
		slog.Debug("cert-renewal: alive peers", "peers", alive)
	}

	// Build a fresh LE manager from current config so domain list is up to
	// date (config may have changed via pull loop since startup).
	le := letsencrypt.New(letsencrypt.Config{
		Domains:        sslDomains,
		CertDir:        cfg.SSLCertDir,
		HAProxyCertDir: cfg.SSLHAProxyCertDir,
	})

	renewedAny := false
	for _, domain := range sslDomains {
		// In a fleet, non-owners pull certs from the owner instead of
		// renewing. This is the "eager poll" from Phase 2 item 6.
		if len(alive) > 0 {
			owner := certOwner(domain.Domain, alive)
			if owner != cfg.PeerID {
				slog.Debug("cert-renewal: pulling cert from owner", "domain", domain.Domain, "owner", owner)
				if err := s.pullCertFromPeer(domain.Domain, owner, cfg); err != nil {
					slog.Warn("cert-renewal: pull from peer failed", "domain", domain.Domain, "owner", owner, "err", err)
				} else {
					renewedAny = true
				}
				continue
			}
			slog.Debug("cert-renewal: this peer is owner", "domain", domain.Domain, "peer", cfg.PeerID)
		}

		status := le.GetDomainStatus(domain)

		if !status.CertExists {
			slog.Info("cert-renewal: no cert, requesting", "domain", domain.Domain)
			if err := le.RequestCertForDomain(domain); err != nil {
				slog.Error("cert-renewal: request failed", "domain", domain.Domain, "err", err)
			} else {
				renewedAny = true
				slog.Info("cert-renewal: obtained", "domain", domain.Domain)
			}
			continue
		}

		// Check SANs both ways: sub-zones added since the last cert, and
		// sub-zones removed that the cert still carries.
		hasCert, missingSANs, extraSANs, _ := le.CheckCertSANs(domain)
		if hasCert && (len(missingSANs) > 0 || len(extraSANs) > 0) {
			slog.Info("cert-renewal: SAN set changed, renewing", "domain", domain.Domain,
				"missing_sans", missingSANs, "extra_sans", extraSANs)
			if err := le.RequestCertForDomain(domain); err != nil {
				slog.Error("cert-renewal: renewal failed", "domain", domain.Domain, "err", err)
			} else {
				renewedAny = true
				slog.Info("cert-renewal: renewed with updated SANs", "domain", domain.Domain)
			}
			continue
		}

		// Check expiry window.
		if le.NeedsRenewal(domain, certRenewalDays) {
			slog.Info("cert-renewal: expiring soon, renewing", "domain", domain.Domain, "within_days", certRenewalDays)
			if err := le.RequestCertForDomain(domain); err != nil {
				slog.Error("cert-renewal: renewal failed", "domain", domain.Domain, "err", err)
			} else {
				renewedAny = true
				slog.Info("cert-renewal: renewed", "domain", domain.Domain)
			}
			continue
		}
	}

	if !cfg.HAProxyEnabled {
		return
	}

	// Repackage + prune the HAProxy cert dir so orphaned certs (from removed
	// subzones) don't linger and get served via SNI after they expire.
	if err := le.PackageAllForHAProxy(); err != nil {
		slog.Warn("cert-renewal: repackage failed", "err", err)
	}
	pruned := le.PruneHAProxyCerts()

	// Validate what HAProxy actually serves — the ground truth CertExists can't
	// give us. A running HAProxy keeps a deleted/renewed cert in memory until
	// reloaded, so reload when the on-disk set changed OR when a probe shows the
	// served cert is wrong (expired/mismatched), then re-probe to confirm.
	problems := s.validateServedCerts(sslDomains)
	if renewedAny || pruned > 0 || len(problems) > 0 {
		if err := s.haproxy.Reload(); err != nil {
			slog.Warn("cert-renewal: haproxy reload failed", "err", err)
		} else {
			slog.Info("cert-renewal: reloaded haproxy", "renewed", renewedAny, "pruned", pruned, "served_problems", len(problems))
			if len(problems) > 0 {
				problems = s.validateServedCerts(sslDomains) // re-probe after reload
			}
		}
	}
	for _, p := range problems {
		slog.Warn("cert-renewal: served cert problem", "domain", p.Domain, "sni", p.SNI, "reason", p.Reason)
	}
}

func (s *Server) Run() error {
	return s.RunWithTokenCallback(nil)
}

// RunWithTokenCallback runs the server and calls the callback with the admin token if it was newly generated
func (s *Server) RunWithTokenCallback(onNewToken func(token string)) error {
	slog.Info("starting Homelab Horizon",
		"listen", s.cfg().EffectiveListenAddr(),
		"wg_config", s.cfg().WGConfigPath,
	)
	if s.cfg().DNSMasqEnabled {
		slog.Info("dnsmasq enabled", "config", s.cfg().DNSMasqConfigPath)
	}

	// Ensure dependent services are running. The result is kept, not logged
	// and dropped: it decides what hz tells systemd and the monitor below.
	states := s.ensureServicesRunning()

	// Give the monitor a row per subsystem before it starts, so a subsystem
	// that failed at boot is a failing CHECK — re-run on an interval,
	// notified on transition, visible at /api/v1/checks and in the UI — and
	// not three lines in a journal nobody reads.
	s.monitor.SetSubsystems(s.subsystems.names(), s.probeSubsystem)

	// A machine that already has hz's journald drop-in says so, once, before
	// anything serves a payload. First sighting ADOPTS, never acts
	// (logretention.go; CLAUDE.md §11).
	s.adoptJournalRetention()

	// Start background health check (every 60 seconds)
	s.startHealthCheck()

	// Expire the bans that ran out while hz was down, then keep expiring them.
	//
	// Nothing re-INSTALLS a ban here any more: cfg.IPBans is the declaration
	// and reconcileIPTables (above, on the 60s health tick) is what installs
	// a rule that is missing. The ban path stopped running iptables in 2026-09
	// — handlers_ban.go's header.
	go s.startBanExpiry()

	// Swap a VPN client's self-staged key in on its first handshake
	// (rekey_self.go). Idle, with no wg call, while nothing is staged.
	go s.runSelfRekeyLoop()

	// Start Route53 background sync for dynamic IP records
	s.startRoute53Sync()

	// Start service health monitor
	s.monitor.Start()
	slog.Info("service monitor started")

	// Start the static file server (unprivileged child process; see
	// staticSupervisor). No-op under dry-run.
	s.static.Start()

	// Start unattended cert renewal (Phase 2 prereq)
	s.startCertRenewal()

	// CHECK 1 OF THE hz-agent / PEER-SYNC GUARD (agent_fleet_guard.go).
	//
	// Said here, beside the loops it is about, and before they start: a machine
	// that boots already in a fleet gets one Error line naming both features and
	// the document, rather than an operator discovering months later that the
	// agent they installed has been answered 409 since the day they joined a
	// peer. The enforcement is handleAgentDesired; this is the announcement,
	// and check 2 in applyNewConfig is the one that stops the config on disk
	// from changing out from under it.
	s.announceAgentGuardAtBoot()

	// Start multi-instance config pull loop (no-op on primary / standalone)
	s.startPeerSync()

	// Start ban LWW sync across all fleet peers (Phase 4)
	s.startBanSync()

	// Start MFA session expiry pruner
	mfaDone := make(chan struct{})
	s.startMFASessionPruner(mfaDone)
	defer close(mfaDone)

	// N4a: artifact retention (at start, then daily) and, when this hz is
	// nested, the puller and report drainer. Both stop with the MFA pruner.
	s.startArtifactRetention(mfaDone)
	s.startChild(mfaDone)

	// A nested hz with unsynced changes syncs once, shortly (start_sync.go):
	// nobody is signed in to a child to press Sync.
	s.startSyncIfPending(startSyncDelay)

	// "server ready" is a claim, and it used to be made unconditionally — on a
	// boot where WireGuard, dnsmasq and HAProxy had all failed, hz logged it
	// anyway and systemd said `active`. hz still serves in that state on
	// purpose (a gateway that refuses to answer because dnsmasq is down cannot
	// be used to fix dnsmasq); it just stops saying it is fine.
	if summary := degradedSummary(states); summary != "" {
		slog.Warn("server ready but DEGRADED — hz is serving, subsystems are not",
			"listen", s.cfg().EffectiveListenAddr(), "degraded", summary)
		notifySystemd("READY=1\nSTATUS=degraded — " + summary)
	} else {
		slog.Info("server ready", "listen", s.cfg().EffectiveListenAddr())
		notifySystemd("READY=1\nSTATUS=serving; all subsystems up")
	}

	server := &http.Server{
		// EffectiveListenAddr, so a --listen override actually binds. It is not
		// in the persisted field by design; see config.SetListenOverride.
		Addr:         s.cfg().EffectiveListenAddr(),
		Handler:      s.handler(),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 10 * time.Minute, // Long timeout for SSE streams and certbot operations
	}

	// Graceful shutdown: serve in the background and drain in-flight requests on
	// SIGINT/SIGTERM (systemd stop) instead of dropping connections. ErrServerClosed
	// is the normal result of Shutdown and is not an error.
	errCh := make(chan error, 1)
	go func() {
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	// The second listener, on the gateway's WG address, served by the same
	// http.Server (vpn_listener.go). Binds in the background; never fails or
	// holds up the start.
	vpnLn := s.startVPNListener(server)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case err := <-errCh:
		return err
	case <-sig:
		slog.Info("shutting down (draining in-flight requests)")
		s.static.Stop()
		vpnLn.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return server.Shutdown(ctx)
	}
}
