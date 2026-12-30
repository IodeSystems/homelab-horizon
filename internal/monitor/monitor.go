package monitor

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/letsencrypt"
	"github.com/iodesystems/homelab-horizon/internal/probe"
)

// Check states.
//
// StatusWarning is the third state: the check succeeded, and something about
// the answer says it will stop succeeding. A certificate six days from expiry
// serves perfectly today, so calling it "failed" is a lie the operator learns
// to ignore — and calling it "ok" is the silence this state exists to break.
const (
	StatusOK      = "ok"
	StatusWarning = "warning"
	StatusFailed  = "failed"
	StatusPending = "pending"

	// StatusDisabled is a check somebody switched off.
	StatusDisabled = "disabled"

	// StatusDormant is a check that is not run because the service is a
	// reserved slot — nothing is expected to answer. Distinct from disabled
	// on purpose: one says "stop telling me about this check", the other
	// says "this service is deliberately not running", and only the second
	// is a fact about the service worth showing next to it.
	StatusDormant = "dormant"
)

// WarningError marks a check result as degraded rather than broken. A check
// returns it in place of a plain error; everything else about the check's
// contract is unchanged.
type WarningError struct{ Msg string }

func (w *WarningError) Error() string { return w.Msg }

// Warnf builds a WarningError.
func Warnf(format string, args ...any) error {
	return &WarningError{Msg: fmt.Sprintf(format, args...)}
}

// isWarning reports whether an error is a warning rather than a failure.
func isWarning(err error) bool {
	var w *WarningError
	return errors.As(err, &w)
}

// CheckStatus represents the current status of a service check
type CheckStatus struct {
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Target    string    `json:"target"`
	Status    string    `json:"status"` // "ok", "warning", "failed", "pending", "disabled"
	LastCheck time.Time `json:"last_check"`
	LastError string    `json:"last_error,omitempty"`
	Interval  int       `json:"interval"`
	Enabled   bool      `json:"enabled"`
	AutoGen   bool      `json:"auto_gen"` // True if auto-generated from HAProxy service

	// Vantage names the remote hz-probe agent a result came from. Empty means
	// the check ran here. It is the difference between "this host can reach
	// the service" and "the internet can", which are not the same question
	// and have never had the same answer.
	Vantage string `json:"vantage,omitempty"`
}

// CheckResult records a single check execution for history tracking
type CheckResult struct {
	Timestamp time.Time `json:"timestamp"`
	Status    string    `json:"status"`  // "ok", "warning", "failed"
	Latency   int64     `json:"latency"` // milliseconds
	Error     string    `json:"error,omitempty"`
}

const maxHistoryPerCheck = 100

// CheckTypeWildcardCert watches the certificate hz holds for a wildcard route,
// read from the cert store. It is not "tls": that kind completes a handshake
// with a hostname, and a wildcard is not one a client can dial.
const CheckTypeWildcardCert = "cert"

// defaultCertWarningDays is how far ahead of expiry a certificate starts
// warning. Seven days covers a weekend plus slack: Let's Encrypt renews at 30
// days left, so anything still unrenewed inside a week means renewal is broken
// rather than pending, and there is still time to fix it by hand.
const defaultCertWarningDays = 7

// certWarningWindow is the configured lead time, or the default.
func (m *Monitor) certWarningWindow() time.Duration {
	days := defaultCertWarningDays
	if cfg := m.cfg(); cfg != nil && cfg.CertWarningDays > 0 {
		days = cfg.CertWarningDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// Monitor manages service health checks and notifications
type Monitor struct {
	mu sync.RWMutex

	// config is swapped, never mutated in place by a reader. It is atomic
	// because the remote-vantage reload replaces it while the local check
	// goroutines are still running — the whole point of that reload being
	// narrow is that it does not stop them first.
	config   atomic.Pointer[config.Config]
	statuses map[string]*CheckStatus  // keyed by check name
	history  map[string][]CheckResult // keyed by check name, ring buffer of last 100 results
	ctx      context.Context
	cancel   context.CancelFunc
	client   *http.Client
	// insecureClient skips certificate verification. Only a check derived
	// from an https backend (ServiceCheck.InsecureTLS) uses it.
	insecureClient *http.Client

	// externalNames keeps remote-vantage check names in discovery order.
	// Their statuses live in the same map as everything else, but they are
	// not derived from config the way getAllChecks' entries are — hz learns
	// they exist when an agent reports them.
	externalNames []string

	// remoteStates is per-vantage poll state, keyed by probe name.
	remoteStates map[string]*RemoteState

	// remoteResults is the newest probe result per vantage, keyed by
	// "<kind>:<host>". The check rows built from these lose the fact the edge
	// diagnosis needs — a healthy DNS row's answer — so the results are kept
	// beside them. See diagnose_live.go.
	remoteResults map[string]map[string]probe.Result

	// remoteCancel stops one vantage's poll loop, keyed by probe name. Each
	// loop gets its own context so a vantage can be added, edited or removed
	// without disturbing the others or the local checks.
	remoteCancel map[string]context.CancelFunc

	// subsystems is the set of hz's own daemons to watch and the probe that
	// answers for them. Atomic for the same reason config is: the check
	// goroutines read it while startup is still registering. See subsystem.go.
	subsystems subsystemsStore

	// checkCancel stops one local check's loop, keyed by check name. Same
	// reason as remoteCancel: a service being added, parked or deleted has to
	// take effect without restarting every check and discarding the history
	// of services that did not change.
	checkCancel map[string]context.CancelFunc
}

// New creates a new Monitor
func New(cfg *config.Config) *Monitor {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Monitor{
		statuses: make(map[string]*CheckStatus),
		history:  make(map[string][]CheckResult),
		ctx:      ctx,
		cancel:   cancel,
		client: &http.Client{
			Timeout: 10 * time.Second,
		},
		// For svc:* checks of an https backend only (ServiceCheck.InsecureTLS):
		// the same trust HAProxy gives that backend, `ssl verify none`.
		insecureClient: &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, // verify none by design: config.BackendProtoHTTPS
			},
		},
	}
	m.config.Store(cfg)
	return m
}

// cfg is the live config. Every read goes through it, so a reload can swap
// the pointer without stopping the goroutines that read it.
func (m *Monitor) cfg() *config.Config { return m.config.Load() }

// getAllChecks returns all checks: manual ServiceChecks + auto-generated from HAProxy services
func (m *Monitor) getAllChecks() []config.ServiceCheck {
	cfg := m.cfg()
	checks := make([]config.ServiceCheck, 0, len(cfg.ServiceChecks))

	// Add manual checks
	checks = append(checks, cfg.ServiceChecks...)

	// Auto-generate checks from HAProxy-proxied services
	for _, svc := range cfg.Services {
		if svc.Proxy == nil {
			continue
		}

		// Check if this service already has a manual check
		hasManualCheck := false
		for _, c := range cfg.ServiceChecks {
			if c.Name == svc.Name || c.Name == "svc:"+svc.Name {
				hasManualCheck = true
				break
			}
		}
		if hasManualCheck {
			continue
		}

		// Resolve what to probe:
		//   - proxied service: its backend host:port (http if a health path is set).
		//   - static service: hz's internal file server, which confirms the
		//     unprivileged child process is alive. Ping only — it host-routes,
		//     so a plain HTTP check without the right Host header would 404.
		//   - self service: hz itself; pointless to self-monitor, so skip.
		checkType := "ping"
		var target string
		var slots []config.CheckSlot
		insecureTLS := false
		switch {
		case svc.Proxy.StaticRoot != "":
			target = cfg.StaticServeAddr()
		case svc.Proxy.Backend != "":
			// Resolved: the check dials the address, so a host reference has
			// to have become one first.
			backend := cfg.ServiceBackend(&svc)
			if backend == "" {
				continue
			}
			path := ""
			if svc.Proxy.HealthCheck != nil && svc.Proxy.HealthCheck.Path != "" {
				checkType = "http"
				path = svc.Proxy.HealthCheck.Path
			}
			insecureTLS = svc.Proxy.BackendProto == config.BackendProtoHTTPS
			if insecureTLS {
				checkType = "http"
			}
			target = probeTarget(checkType, backend, path, insecureTLS)
			// Blue-green: HAProxy serves from whichever slot is healthy, so
			// probing proxy.backend alone reads "failed" on a working service.
			// Resolved here, on every derive, so a swap moves the check.
			if d := cfg.ResolvedDeploy(&svc); d != nil && d.NextBackend != "" {
				slots = deploySlots(d, backend, checkType, path, insecureTLS)
				target = describeSlots(slots)
			}
		default:
			continue
		}

		// Check if this auto-generated check was disabled
		checkName := "svc:" + svc.Name
		enabled := true
		for _, disabled := range cfg.DisabledAutoChecks {
			if disabled == checkName {
				enabled = false
				break
			}
		}
		// A reserved slot has nothing behind it on purpose. Pinging it would
		// report a fault that is the intended state.
		if svc.Dormant {
			enabled = false
		}

		checks = append(checks, config.ServiceCheck{
			Name:        checkName,
			Type:        checkType,
			Target:      target,
			Interval:    300,
			Enabled:     enabled,
			Slots:       slots,
			InsecureTLS: insecureTLS,
		})
	}

	checks = append(checks, m.tlsChecks()...)

	// Wildcard routes have no hostname to handshake with, so their expiry is
	// watched from the cert store instead. See wildcardCertChecks.
	checks = append(checks, m.wildcardCertChecks()...)

	// hz's own daemons. Last, so a name collision with a configured check
	// cannot displace one the admin wrote — the sys: prefix already makes
	// that impossible, and the ordering keeps the dashboard stable.
	checks = append(checks, m.subsystemChecks()...)

	return checks
}

// tlsChecks generates one TLS check per served domain.
//
// The backend checks above prove the application is alive; none of them touch
// the TLS edge in front of it, which is why a domain could read green while
// HAProxy served a certificate that did not carry its name. This closes that
// gap by asking the only question that settles it: complete a handshake for
// this hostname and look at what comes back.
//
// Hourly, not every five minutes. The two things it detects — a certificate
// that stops covering a name, and one running out of time — move on the scale
// of days, and the check costs a full handshake per domain.
func (m *Monitor) tlsChecks() []config.ServiceCheck {
	cfg := m.cfg()
	if !cfg.SSLEnabled {
		return nil
	}

	seen := make(map[string]bool)
	var out []config.ServiceCheck

	for _, svc := range cfg.Services {
		if svc.Proxy == nil {
			continue
		}
		for _, domain := range svc.Domains {
			domain = strings.ToLower(strings.TrimSpace(domain))
			// A wildcard is not a hostname a client can connect to; the
			// concrete names it covers are checked on their own.
			if domain == "" || seen[domain] || strings.HasPrefix(domain, "*.") {
				continue
			}
			seen[domain] = true

			name := "tls:" + domain
			enabled := true
			for _, disabled := range cfg.DisabledAutoChecks {
				if disabled == name {
					enabled = false
					break
				}
			}

			out = append(out, config.ServiceCheck{
				Name:     name,
				Type:     "tls",
				Target:   domain,
				Interval: 3600,
				Enabled:  enabled,
			})
		}
	}

	return out
}

// wildcardCertChecks generates one certificate-store watch per wildcard route.
//
// tlsChecks cannot cover these: a wildcard is not a hostname a client can dial,
// so there is no handshake to complete and no name to enumerate — which is the
// point of the route. "*.app.example.com" exists because the names it covers
// come and go (one per system, in dun's case) and hz is meant to need no change
// when one appears. The only certificate there is, is the wildcard's own, and
// the only way to watch it without inventing covered names is to read it where
// it is stored.
//
// So the check asks a different question of the same file: not "what does the
// server hand a client" but "when does this certificate stop being valid". It
// reads NotAfter off the fullchain hz was issued, on the same hourly clock as
// the handshake checks, because expiry moves on the scale of days.
func (m *Monitor) wildcardCertChecks() []config.ServiceCheck {
	cfg := m.cfg()
	if !cfg.SSLEnabled {
		return nil
	}

	var out []config.ServiceCheck
	seen := make(map[string]bool)

	// A wildcard route: a proxied service claiming *.zone.
	for _, svc := range cfg.Services {
		if svc.Proxy == nil {
			continue
		}
		for _, domain := range svc.Domains {
			domain = strings.ToLower(strings.TrimSpace(domain))
			if !strings.HasPrefix(domain, "*.") || seen[domain] {
				continue
			}
			seen[domain] = true
			out = append(out, m.wildcardCertCheck(domain))
		}
	}

	// A wildcard the zone's own certificate request covers (sub_zone "*" or
	// "*.sub"), whether or not a service claims the name: hz still holds that
	// certificate, and it still expires.
	for i := range cfg.Zones {
		zone := &cfg.Zones[i]
		if zone.SSL == nil || !zone.SSL.Enabled {
			continue
		}
		for _, sub := range zone.SubZones {
			if !strings.HasPrefix(sub, "*") {
				continue
			}
			var domain string
			if sub == "*" {
				domain = "*." + zone.Name
			} else {
				domain = sub + "." + zone.Name
			}
			domain = strings.ToLower(strings.TrimSpace(domain))
			if domain == "" || seen[domain] {
				continue
			}
			seen[domain] = true
			out = append(out, m.wildcardCertCheck(domain))
		}
	}

	return out
}

// wildcardCertCheck is the one check row for a wildcard name, honouring the
// same manual-disable list the handshake checks do: an operator who parked
// tls:zone.example.com parked the expiry watch for it too.
func (m *Monitor) wildcardCertCheck(domain string) config.ServiceCheck {
	name := CheckTypeWildcardCert + ":" + domain
	enabled := true
	for _, disabled := range m.cfg().DisabledAutoChecks {
		if disabled == name {
			enabled = false
			break
		}
	}
	return config.ServiceCheck{
		Name:     name,
		Type:     CheckTypeWildcardCert,
		Target:   domain,
		Interval: 3600,
		Enabled:  enabled,
	}
}

// Start begins running health checks in the background
func (m *Monitor) Start() {
	allChecks := m.getAllChecks()

	// Initialize statuses for all checks
	m.mu.Lock()
	for _, check := range allChecks {
		interval := check.Interval
		if interval <= 0 {
			interval = 300
		}
		status := StatusPending
		if !check.Enabled {
			status = StatusDisabled
			if m.dormantCheck(check.Name) {
				status = StatusDormant
			}
		}
		m.statuses[check.Name] = &CheckStatus{
			Name:     check.Name,
			Type:     check.Type,
			Target:   check.Target,
			Status:   status,
			Interval: interval,
			Enabled:  check.Enabled,
			AutoGen:  isAutoGen(check.Name),
		}
	}
	m.mu.Unlock()

	// Start a goroutine for each enabled check
	for _, check := range allChecks {
		m.startCheck(check)
	}

	m.startRemoteProbes()
}

// startCheck launches one check's loop under its own context.
func (m *Monitor) startCheck(check config.ServiceCheck) {
	if !check.Enabled {
		return
	}
	ctx, cancel := context.WithCancel(m.ctx)

	m.mu.Lock()
	if m.checkCancel == nil {
		m.checkCancel = make(map[string]context.CancelFunc)
	}
	if old, ok := m.checkCancel[check.Name]; ok {
		old()
	}
	m.checkCancel[check.Name] = cancel
	m.mu.Unlock()

	go m.runCheck(ctx, check)
}

// stopCheck halts one check's loop, leaving its history alone — a check that
// stops running has a past worth keeping.
func (m *Monitor) stopCheck(name string) {
	m.mu.Lock()
	if cancel, ok := m.checkCancel[name]; ok {
		cancel()
		delete(m.checkCancel, name)
	}
	m.mu.Unlock()
}

// RefreshChecks re-derives the local check set from the current config.
//
// The blunt alternative is Reload, which stops everything and clears all
// history — so adding one service, or parking one, would cost the history of
// every unrelated check. Here a check that did not change keeps running and
// keeps its past.
func (m *Monitor) RefreshChecks(cfg *config.Config) {
	m.config.Store(cfg)

	want := map[string]config.ServiceCheck{}
	for _, c := range m.getAllChecks() {
		want[c.Name] = c
	}

	// Every local check hz currently knows about — running or not. Looking
	// only at running ones would strand a check that was already parked or
	// disabled when its service was deleted: no goroutine to find, so its row
	// would sit there forever reading as current.
	m.mu.RLock()
	known := make([]string, 0, len(m.statuses))
	seen := make(map[string]bool, len(m.statuses))
	for name := range m.statuses {
		if strings.HasPrefix(name, externalPrefix) {
			continue // remote rows are ReloadRemotes' business
		}
		known = append(known, name)
		seen[name] = true
	}
	for name := range m.checkCancel {
		if !seen[name] {
			known = append(known, name)
		}
	}
	m.mu.RUnlock()

	// Gone or newly disabled: stop, and say why it stopped.
	for _, name := range known {
		c, still := want[name]
		if still && c.Enabled {
			continue
		}
		m.stopCheck(name)

		m.mu.Lock()
		if st, ok := m.statuses[name]; ok {
			if !still {
				delete(m.statuses, name)
				delete(m.history, name)
			} else {
				st.Enabled = false
				st.Status = StatusDisabled
				st.LastError = ""
			}
		}
		m.mu.Unlock()

		if still {
			// Re-read outside the lock: dormantCheck takes it.
			if m.dormantCheck(name) {
				m.mu.Lock()
				if st, ok := m.statuses[name]; ok {
					st.Status = StatusDormant
				}
				m.mu.Unlock()
			}
		}
	}

	// New or newly enabled.
	for name, c := range want {
		if !c.Enabled {
			// Make sure a check that was never started still shows its state.
			m.mu.Lock()
			if st, ok := m.statuses[name]; ok && st.Status != StatusDormant && st.Status != StatusDisabled {
				st.Enabled = false
				st.Status = StatusDisabled
			}
			m.mu.Unlock()
			if m.dormantCheck(name) {
				m.mu.Lock()
				if st, ok := m.statuses[name]; ok {
					st.Status = StatusDormant
				}
				m.mu.Unlock()
			}
			continue
		}
		m.mu.RLock()
		_, alreadyRunning := m.checkCancel[name]
		st := m.statuses[name]
		stale := st != nil && (st.Target != c.Target || st.Type != c.Type)
		m.mu.RUnlock()

		if alreadyRunning && !stale {
			continue
		}
		if stale {
			// The check still exists under the same name but now points
			// somewhere else — a service's backend was edited. Its loop holds
			// the old target in a local, so it has to be replaced or it goes
			// on probing an address nobody asked about.
			m.stopCheck(name)
			m.mu.Lock()
			if st := m.statuses[name]; st != nil {
				st.Target = c.Target
				st.Type = c.Type
				st.Status = StatusPending
				st.LastError = ""
			}
			m.mu.Unlock()
		}
		m.mu.Lock()
		if st, ok := m.statuses[name]; ok {
			st.Enabled = true
			if st.Status == StatusDisabled || st.Status == StatusDormant {
				st.Status = StatusPending
			}
		} else {
			interval := c.Interval
			if interval <= 0 {
				interval = 300
			}
			m.statuses[name] = &CheckStatus{
				Name: c.Name, Type: c.Type, Target: c.Target,
				Status: StatusPending, Interval: interval, Enabled: true,
				AutoGen: isAutoGen(c.Name),
			}
		}
		m.mu.Unlock()
		m.startCheck(c)
	}
}

// dormantCheck reports whether a check belongs to a service marked as a
// reserved slot.
func (m *Monitor) dormantCheck(name string) bool {
	svcName, ok := strings.CutPrefix(name, "svc:")
	if !ok {
		return false
	}
	for _, svc := range m.cfg().Services {
		if svc.Name == svcName {
			return svc.Dormant
		}
	}
	return false
}

// isAutoGen reports whether a check was generated rather than declared. Both
// prefixes are reserved: a manual check may not claim one, or it would collide
// with the generated check it shadows.
func isAutoGen(name string) bool {
	return strings.HasPrefix(name, "svc:") ||
		strings.HasPrefix(name, "tls:") ||
		strings.HasPrefix(name, externalPrefix)
}

// Stop halts all health checks
func (m *Monitor) Stop() {
	m.cancel()
}

// GetStatuses returns all current check statuses, ordered:
// manual checks first (in config order), then auto-generated (alphabetical).
func (m *Monitor) GetStatuses() []CheckStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	allChecks := m.getAllChecks()
	result := make([]CheckStatus, 0, len(allChecks))

	for _, check := range allChecks {
		if s, ok := m.statuses[check.Name]; ok {
			result = append(result, *s)
		}
	}

	// Remote-vantage rows last, in the order the agents first reported them.
	for _, name := range m.externalNames {
		if s, ok := m.statuses[name]; ok {
			result = append(result, *s)
		}
	}

	return result
}

// GetStatus returns the status for a specific check
func (m *Monitor) GetStatus(name string) *CheckStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()

	if s, ok := m.statuses[name]; ok {
		copy := *s
		return &copy
	}
	return nil
}

// GetHistory returns the check history for a specific check
func (m *Monitor) GetHistory(name string) []CheckResult {
	m.mu.RLock()
	defer m.mu.RUnlock()

	h := m.history[name]
	if h == nil {
		return []CheckResult{}
	}
	out := make([]CheckResult, len(h))
	copy(out, h)
	return out
}

// GetAllHistory returns the check history for all checks
func (m *Monitor) GetAllHistory() map[string][]CheckResult {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make(map[string][]CheckResult, len(m.history))
	for k, v := range m.history {
		c := make([]CheckResult, len(v))
		copy(c, v)
		out[k] = c
	}
	return out
}

// Reload updates the monitor with new configuration
func (m *Monitor) Reload(cfg *config.Config) {
	m.Stop()
	m.config.Store(cfg)
	m.ctx, m.cancel = context.WithCancel(context.Background())
	m.mu.Lock()
	m.statuses = make(map[string]*CheckStatus)
	m.history = make(map[string][]CheckResult)
	m.externalNames = nil
	m.remoteStates = nil
	m.remoteCancel = nil
	m.checkCancel = nil
	m.mu.Unlock()
	m.Start()
}

// SetCheckEnabled enables or disables a check
func (m *Monitor) SetCheckEnabled(name string, enabled bool) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	status, ok := m.statuses[name]
	if !ok {
		return false
	}

	status.Enabled = enabled
	if !enabled {
		status.Status = StatusDisabled
	} else if status.Status == StatusDisabled {
		status.Status = StatusPending
	}

	return true
}

// UpdateConfig updates the config pointer (for saving enabled state)
func (m *Monitor) UpdateConfig() {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Update enabled state in config for non-auto-generated checks
	cfg := m.cfg()
	for i := range cfg.ServiceChecks {
		if status, ok := m.statuses[cfg.ServiceChecks[i].Name]; ok {
			cfg.ServiceChecks[i].Enabled = status.Enabled
		}
	}

	// Update disabled auto-generated checks list
	var disabledAutoChecks []string
	for name, status := range m.statuses {
		if status.AutoGen && !status.Enabled {
			disabledAutoChecks = append(disabledAutoChecks, name)
		}
	}
	cfg.DisabledAutoChecks = disabledAutoChecks
}

// runCheck runs a single check on its interval
func (m *Monitor) runCheck(ctx context.Context, check config.ServiceCheck) {
	interval := check.Interval
	if interval <= 0 {
		interval = 300
	}

	// Wait before first check to let services finish starting
	select {
	case <-time.After(10 * time.Second):
	case <-ctx.Done():
		return
	}
	m.executeCheck(check)

	ticker := time.NewTicker(time.Duration(interval) * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.executeCheck(check)
		}
	}
}

// executeCheck performs a single health check
func (m *Monitor) executeCheck(check config.ServiceCheck) {
	var err error
	var newStatus string

	start := time.Now()

	switch strings.ToLower(check.Type) {
	case "ping", "http":
		if len(check.Slots) > 0 {
			err = m.doSlots(check.Type, check.Slots, check.InsecureTLS)
		} else {
			err = m.probe(check.Type, check.Target, check.InsecureTLS)
		}
	case "tls":
		err = m.doTLS(check.Target)
	case CheckTypeWildcardCert:
		err = m.doWildcardCert(check.Target)
	case CheckTypeSubsystem:
		err = m.doSubsystem(check.Target)
	default:
		err = fmt.Errorf("unknown check type: %s", check.Type)
	}

	latency := time.Since(start).Milliseconds()

	switch {
	case err == nil:
		newStatus = StatusOK
	case isWarning(err):
		newStatus = StatusWarning
	default:
		newStatus = StatusFailed
	}

	// Build history result
	result := CheckResult{
		Timestamp: time.Now(),
		Status:    newStatus,
		Latency:   latency,
	}
	if err != nil {
		result.Error = err.Error()
	}

	// Update status and check for state change
	m.mu.Lock()
	status := m.statuses[check.Name]
	if status == nil {
		interval := check.Interval
		if interval <= 0 {
			interval = 300
		}
		status = &CheckStatus{
			Name:     check.Name,
			Type:     check.Type,
			Target:   check.Target,
			Status:   StatusPending,
			Interval: interval,
		}
		m.statuses[check.Name] = status
	}

	previousStatus := status.Status
	status.Status = newStatus
	status.LastCheck = time.Now()
	if err != nil {
		status.LastError = err.Error()
	} else {
		status.LastError = ""
	}

	// Append to history ring buffer
	h := m.history[check.Name]
	h = append(h, result)
	if len(h) > maxHistoryPerCheck {
		h = h[len(h)-maxHistoryPerCheck:]
	}
	m.history[check.Name] = h

	m.mu.Unlock()

	// Notify on entering a bad state, once per transition.
	//
	// Warnings page too: an expiring certificate that only warns silently is
	// indistinguishable from one nobody is watching, and the whole point of the
	// state is to arrive before the outage. They go out at lower priority so
	// they read as "this needs scheduling", not "this is on fire".
	if newStatus != previousStatus && (newStatus == StatusFailed || newStatus == StatusWarning) {
		m.sendNotification(check, err, newStatus)
	}
}

// probe runs one ping or http probe. insecureTLS skips certificate
// verification; only a check derived from an https backend sets it.
func (m *Monitor) probe(checkType, target string, insecureTLS bool) error {
	if strings.EqualFold(checkType, "http") {
		if insecureTLS {
			return m.doHTTPWith(m.insecureClient, target)
		}
		return m.doHTTP(target)
	}
	return m.doPing(target)
}

// probeTarget is what a ping or http probe of a backend dials. A backend that
// serves only TLS (backend_proto "https") is always probed over https: a ping
// of it proves only the port is open, and an http:// probe of a TLS port
// fails every time.
func probeTarget(checkType, addr, path string, tls bool) string {
	if tls {
		if path == "" {
			path = "/"
		}
		return "https://" + addr + path
	}
	if checkType == "http" {
		return "http://" + addr + path
	}
	return addr
}

// deploySlots lists a blue-green service's two slots in HAProxy's order: next
// first, then current (render.go; under `balance first`, next serves whenever
// it is up). d must be resolved (Config.ResolvedDeploy), backend the resolved
// proxy.backend.
func deploySlots(d *config.DeployConfig, backend, checkType, path string, tls bool) []config.CheckSlot {
	a := config.CheckSlot{Slot: "a", Current: d.ActiveSlot != "b", Addr: backend}
	b := config.CheckSlot{Slot: "b", Current: d.ActiveSlot == "b", Addr: d.NextBackend}
	a.Target = probeTarget(checkType, a.Addr, path, tls)
	b.Target = probeTarget(checkType, b.Addr, path, tls)
	if a.Current {
		return []config.CheckSlot{b, a}
	}
	return []config.CheckSlot{a, b}
}

// slotName is "slot b (next) 192.0.2.5:6300". It names the slot's ROLE, never
// "active": which slot serves is HAProxy's live answer, not a config field.
func slotName(s config.CheckSlot) string {
	role := "next"
	if s.Current {
		role = "current"
	}
	return fmt.Sprintf("slot %s (%s) %s", s.Slot, role, s.Addr)
}

// describeSlots is the Target of a blue-green check. It names both slots and
// their roles, so an edited active_slot or slot address changes it, and
// RefreshChecks restarts the check on the new resolution.
func describeSlots(slots []config.CheckSlot) string {
	parts := make([]string, len(slots))
	for i, s := range slots {
		parts[i] = slotName(s)
	}
	return strings.Join(parts, ", ")
}

// doSlots probes every slot of a blue-green service and reads the result the
// way HAProxy does: the service is up if any slot answers.
//
//   - every slot up: ok.
//   - some slot down, another up: a warning naming the down slot. The service
//     works, so it is not a failure; a slot that cannot take over is still a
//     fact the operator must see, so it is not silent.
//   - no slot up: failed.
func (m *Monitor) doSlots(checkType string, slots []config.CheckSlot, insecureTLS bool) error {
	errs := make([]error, len(slots))
	var wg sync.WaitGroup
	for i, s := range slots {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = m.probe(checkType, s.Target, insecureTLS)
		}()
	}
	wg.Wait()

	var down, up []string
	for i, s := range slots {
		if errs[i] != nil {
			down = append(down, fmt.Sprintf("%s down (%v)", slotName(s), errs[i]))
		} else {
			up = append(up, slotName(s))
		}
	}
	switch {
	case len(down) == 0:
		return nil
	case len(up) == 0:
		return fmt.Errorf("no slot answers: %s", strings.Join(down, "; "))
	default:
		return Warnf("%s; serving from %s", strings.Join(down, "; "), strings.Join(up, ", "))
	}
}

// doPing performs an ICMP-like ping check (TCP connect fallback)
func (m *Monitor) doPing(target string) error {
	// Use TCP connect to port 80 as a ping substitute (ICMP requires root)
	// Try common ports
	ports := []string{"80", "443", "22"}

	for _, port := range ports {
		addr := target
		if !strings.Contains(target, ":") {
			addr = net.JoinHostPort(target, port)
		}

		conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
		if err == nil {
			_ = conn.Close()
			return nil
		}
	}

	// All ports failed, try ICMP-style check via dialer
	conn, err := net.DialTimeout("ip4:icmp", target, 5*time.Second)
	if err != nil {
		return fmt.Errorf("host unreachable: %s", target)
	}
	_ = conn.Close()
	return nil
}

// doHTTP performs an HTTP GET check
func (m *Monitor) doHTTP(target string) error { return m.doHTTPWith(m.client, target) }

func (m *Monitor) doHTTPWith(client *http.Client, target string) error {
	req, err := http.NewRequestWithContext(m.ctx, "GET", target, nil)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != 200 {
		return fmt.Errorf("expected 200, got %d", resp.StatusCode)
	}

	return nil
}

// doTLS completes a real TLS handshake and reports on the certificate the
// server actually hands a client.
//
// This is the check nothing else performs. Everywhere else — the Domains page,
// `domain list`, the SSL coverage map — reads what the config says should be
// covered, so a domain reads green while HAProxy serves a default certificate
// that does not carry its name. Only a handshake against the public hostname
// can tell the difference, because hostname verification is exactly the step
// those surfaces skip.
//
// Failure vs warning splits on whether it works today: a name the certificate
// does not cover is broken for every verifying client right now, while one
// expiring on Friday is fine until Friday.
func (m *Monitor) doTLS(target string) error {
	host, port := tlsHostPort(target)
	if host == "" {
		return fmt.Errorf("invalid TLS target: %s", target)
	}

	dialer := &net.Dialer{Timeout: 10 * time.Second}
	// ServerName drives SNI and hostname verification both: the gateway picks
	// its certificate from it, and the client then holds the server to it.
	// It stays the public hostname even when the dial is redirected below.
	conn, err := tls.DialWithDialer(dialer, "tcp", m.dialAddrFor(host, port), &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	})
	if err != nil {
		return fmt.Errorf("TLS handshake failed for %s: %w", host, err)
	}
	defer func() { _ = conn.Close() }()

	chain := conn.ConnectionState().PeerCertificates
	if len(chain) == 0 {
		return fmt.Errorf("no certificate presented by %s", host)
	}
	leaf := chain[0]

	left := time.Until(leaf.NotAfter)
	switch {
	case left <= 0:
		return fmt.Errorf("certificate for %s expired %s", host, leaf.NotAfter.Format(time.DateOnly))
	case left <= m.certWarningWindow():
		return Warnf("certificate for %s expires in %d day(s), on %s",
			host, int(left.Hours()/24), leaf.NotAfter.Format(time.DateOnly))
	}
	return nil
}

// doWildcardCert reports on the expiry of the certificate hz holds for a
// wildcard route, read where it is stored.
//
// The read is the same one the Domains page and the renewal sweep make
// (letsencrypt.CertPathsFor, then CertNotAfter), so the three surfaces cannot
// disagree about what the certificate says. Nothing here looks at the names the
// wildcard covers: they are not enumerated anywhere, by design, and a route
// whose members change weekly must not need a check per member.
//
// The failure/warning split is doTLS's: a wildcard route with no readable
// certificate is broken for every verifying client right now — HAProxy is
// serving something else under its name — while one expiring on Friday is fine
// until Friday.
func (m *Monitor) doWildcardCert(target string) error {
	wildcard := strings.ToLower(strings.TrimSpace(target))
	if !strings.HasPrefix(wildcard, "*.") {
		return fmt.Errorf("invalid certificate target: %s", target)
	}

	fullchain := letsencrypt.CertPathsFor(m.certDir(), wildcard).Fullchain
	data, err := os.ReadFile(fullchain)
	if err != nil {
		return fmt.Errorf("certificate for %s is not readable (%s): %w", wildcard, fullchain, err)
	}
	notAfter, ok := letsencrypt.CertNotAfter(data)
	if !ok {
		return fmt.Errorf("certificate for %s (%s) holds no parsable certificate", wildcard, fullchain)
	}

	left := time.Until(notAfter)
	switch {
	case left <= 0:
		return fmt.Errorf("certificate for %s expired %s", wildcard, notAfter.Format(time.DateOnly))
	case left <= m.certWarningWindow():
		return Warnf("certificate for %s expires in %d day(s), on %s",
			wildcard, int(left.Hours()/24), notAfter.Format(time.DateOnly))
	}
	return nil
}

// certDir is where hz keeps issued certificates. The default mirrors
// letsencrypt.New, so an empty config field does not turn every wildcard watch
// into a read of a relative path.
func (m *Monitor) certDir() string {
	if cfg := m.cfg(); cfg != nil && cfg.SSLCertDir != "" {
		return cfg.SSLCertDir
	}
	return "/etc/letsencrypt"
}

// dialAddrFor decides where to actually connect for a TLS check.
//
// Normally that is the hostname itself. But hz sits behind its own public IP,
// and a domain it serves resolves to exactly that address — so a check running
// on the gateway leaves the box, arrives back at its own WAN interface, and
// needs the router to hairpin it. Plenty of routers don't, and the check then
// fails with a timeout that says nothing about TLS. Detecting our own public
// IP and dialling loopback instead keeps the handshake pointed at the same
// HAProxy while removing the round trip that has nothing to do with what is
// being tested. SNI is unchanged, so HAProxy still picks the certificate by
// name and verification is still against the public hostname.
func (m *Monitor) dialAddrFor(host, port string) string {
	direct := net.JoinHostPort(host, port)
	cfg := m.cfg()
	if cfg == nil || cfg.PublicIP == "" {
		return direct
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return direct
	}
	for _, ip := range ips {
		if ip.String() == cfg.PublicIP {
			return net.JoinHostPort("127.0.0.1", port)
		}
	}
	return direct
}

// tlsHostPort splits a check target into host and port, accepting a bare
// hostname, host:port, or an https:// URL.
func tlsHostPort(target string) (host, port string) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", ""
	}
	if strings.Contains(target, "://") {
		u, err := url.Parse(target)
		if err != nil || u.Hostname() == "" {
			return "", ""
		}
		port = u.Port()
		if port == "" {
			port = "443"
		}
		return u.Hostname(), port
	}
	if h, p, err := net.SplitHostPort(target); err == nil {
		return h, p
	}
	return target, "443"
}

// sendNotification sends an ntfy notification for a check entering a bad state
func (m *Monitor) sendNotification(check config.ServiceCheck, checkErr error, status string) {
	cfg := m.cfg()
	if cfg.NtfyURL == "" {
		return
	}

	title := fmt.Sprintf("🔴 %s is DOWN", check.Name)
	message := fmt.Sprintf("Health check failed for %s (%s)\n\nTarget: %s\nError: %s",
		check.Name, check.Type, check.Target, checkErr.Error())
	priority, tags := "high", "warning,skull"

	if status == StatusWarning {
		title = fmt.Sprintf("🟡 %s needs attention", check.Name)
		message = fmt.Sprintf("Health check degraded for %s (%s)\n\nTarget: %s\nWarning: %s",
			check.Name, check.Type, check.Target, checkErr.Error())
		priority, tags = "default", "warning"
	}

	// A certificate watch reads differently from a degraded service: what is
	// expiring is a file on this box on a known date, and the operator's next
	// move is to renew it, not to go looking at a backend.
	if check.Type == CheckTypeWildcardCert && checkErr != nil {
		title = fmt.Sprintf("🟡 wildcard certificate for %s", check.Target)
		message = fmt.Sprintf("%s\n\nCheck: %s\nCertificate: %s\nPath: %s",
			checkErr.Error(), check.Name, check.Target,
			letsencrypt.CertPathsFor(m.certDir(), check.Target).Fullchain)
		priority, tags = "default", "warning,calendar"
	}

	body := bytes.NewBufferString(message)
	req, err := http.NewRequest("POST", cfg.NtfyURL, body)
	if err != nil {
		return
	}

	req.Header.Set("Title", title)
	req.Header.Set("Priority", priority)
	req.Header.Set("Tags", tags)
	// ntfy's access-token scheme. No token, no header: a public topic.
	if cfg.NtfyToken != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.NtfyToken)
	}

	resp, err := m.client.Do(req)
	if err != nil {
		return
	}
	_ = resp.Body.Close()
}

// RunCheck manually runs a check and returns the result.
// Searches both manual and auto-generated checks.
func (m *Monitor) RunCheck(name string) *CheckStatus {
	m.mu.RLock()
	allChecks := m.getAllChecks()
	m.mu.RUnlock()

	var check *config.ServiceCheck
	for i := range allChecks {
		if allChecks[i].Name == name {
			check = &allChecks[i]
			break
		}
	}

	if check == nil {
		return nil
	}

	m.executeCheck(*check)
	return m.GetStatus(name)
}

// SeedForTest records one synthetic result for a check, so a test can assert
// that a reload preserved (or cleared) history without waiting for a real
// check to run.
func (m *Monitor) SeedForTest(name, checkType, target string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.statuses[name] = &CheckStatus{
		Name: name, Type: checkType, Target: target,
		Status: StatusOK, LastCheck: time.Now(), Interval: 300, Enabled: true,
	}
	m.history[name] = []CheckResult{{Timestamp: time.Now(), Status: StatusOK, Latency: 3}}
}
