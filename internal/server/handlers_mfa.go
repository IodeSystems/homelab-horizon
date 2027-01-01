package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/db"
)

// getPeerFromRequest identifies the VPN peer making the request by their VPN IP.
func (s *Server) getPeerFromRequest(r *http.Request) (string, error) {
	clientIP := s.getClientIP(r)
	if clientIP == "" {
		return "", fmt.Errorf("cannot determine client IP")
	}
	if !s.isInVPNRange(clientIP) {
		return "", fmt.Errorf("not a VPN client")
	}
	peer := s.wg.GetPeerByIP(clientIP)
	if peer == nil {
		return "", fmt.Errorf("unknown VPN peer")
	}
	return peer.Name, nil
}

// handleAPIMFAStatus returns the MFA enrollment and session state for the requesting peer.
func (s *Server) handleAPIMFAStatus(w http.ResponseWriter, r *http.Request) {
	peerName, err := s.getPeerFromRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}

	cfg := s.cfg()
	resp := apitypes.MFAStatusResponse{
		Durations: cfg.MFADurations(),
	}

	if cfg.VPNMFASecrets != nil {
		_, resp.Enrolled = cfg.VPNMFASecrets[peerName]
	}

	// The same decision the jail makes: a forever device is active with no
	// expiry; a timed session is active until it lapses.
	switch cfg.MFAExemption(peerName) {
	case config.MFAExemptForever:
		resp.SessionActive = true
	case config.MFAExemptSession:
		resp.SessionActive = true
		resp.SessionExpiry = time.Unix(cfg.VPNMFASessions[peerName], 0).Format(time.RFC3339)
	}

	resp.UIURL = kioskUIURL(cfg)
	resp.Profile = cfg.GetPeerProfile(peerName)
	resp.FullTunnel = resp.Profile == config.ProfileFullTunnel
	resp.PasskeysAvailable, resp.PasskeysUnavailableReason = PasskeysAvailable(cfg)
	for _, k := range cfg.PasskeysFor(peerName) {
		resp.Passkeys = append(resp.Passkeys, apitypes.PasskeyInfo{
			Label:        k.Label,
			CredentialID: k.CredentialID,
			AddedAt:      k.AddedAt,
			CloneWarning: k.CloneWarning,
		})
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// handleAPIMFAEnroll generates a new TOTP secret for the requesting peer.
// The secret is not saved until the peer confirms with a valid code via handleAPIMFAVerify.
func (s *Server) handleAPIMFAEnroll(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	peerName, err := s.getPeerFromRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}

	cfg := s.cfg()
	if cfg.VPNMFASecrets != nil {
		if _, enrolled := cfg.VPNMFASecrets[peerName]; enrolled {
			writeJSONError(w, http.StatusConflict, "Already enrolled. Admin must reset to re-enroll.")
			return
		}
	}

	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      "Horizon VPN",
		AccountName: peerName,
		Algorithm:   otp.AlgorithmSHA1,
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to generate TOTP key: "+err.Error())
		return
	}

	// Store pending secret — it becomes active when the user confirms with a valid code.
	// We store it immediately so the user can scan the QR and verify in the next step.
	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.SetMFASecret(peerName, key.Secret())
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.MFAEnrollResponse{
		OK:              true,
		ProvisioningURI: key.URL(),
		Secret:          key.Secret(),
	})
}

// handleAPIMFAVerify validates a TOTP code and creates an MFA session.
func (s *Server) handleAPIMFAVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	peerName, err := s.getPeerFromRequest(r)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}

	var req apitypes.MFAVerifyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeJSONError(w, http.StatusBadRequest, "Code required")
		return
	}

	cfg := s.cfg()
	secret := ""
	if cfg.VPNMFASecrets != nil {
		secret = cfg.VPNMFASecrets[peerName]
	}
	if secret == "" {
		writeJSONError(w, http.StatusBadRequest, "Not enrolled. Enroll first.")
		return
	}

	if !totp.Validate(code, secret) {
		writeJSONError(w, http.StatusUnauthorized, "Invalid code")
		return
	}

	expiry, err := s.mfaSessionExpiry(cfg, req.Duration)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.SetMFASession(peerName, expiry)
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	s.rebuildWGChains()

	resp := apitypes.MFAVerifyResponse{OK: true}
	if expiry != 0 {
		resp.Expiry = mfaExpiryString(expiry)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// mfaSessionExpiry validates a requested session duration against the
// operator's allowlist and returns the unix expiry (0 = forever).
//
// Shared by the TOTP and passkey paths deliberately: which factor was used
// says nothing about how long a session should last, and two copies of this
// would drift the moment someone edited one allowlist check.
func (s *Server) mfaSessionExpiry(cfg *config.Config, requested string) (int64, error) {
	duration := strings.TrimSpace(requested)

	// MFADurations never holds "forever": a device that stays unlocked is
	// an admin's grant (POST /api/v1/mfa/forever), not a person's pick.
	valid := false
	for _, a := range cfg.MFADurations() {
		if a == duration {
			valid = true
			break
		}
	}
	if !valid {
		return 0, fmt.Errorf("duration not allowed")
	}
	d, err := time.ParseDuration(duration)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid duration %q", duration)
	}
	return time.Now().Add(d).Unix(), nil
}

// mfaExpiryString renders a session expiry for the API.
func mfaExpiryString(expiry int64) string {
	return time.Unix(expiry, 0).Format(time.RFC3339)
}

// handleAPIMFAReset clears a peer's TOTP secret (admin only, forces re-enrollment).
func (s *Server) handleAPIMFAReset(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Peer name required")
		return
	}

	// Clears every factor, not just TOTP. An operator resetting a peer is
	// almost always responding to a lost or compromised device, and leaving a
	// registered passkey behind would let that device keep clearing the jail —
	// the opposite of what "reset" means.
	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.ClearMFASecret(name)
		cfg.ClearPasskeys(name)
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	slog.Info("MFA reset — TOTP secret and passkeys cleared", "peer", name)
	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

// handleAPIMFAGrantSession grants an MFA session to a peer (admin only).
func (s *Server) handleAPIMFAGrantSession(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Name     string `json:"name"`
		Duration string `json:"duration"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Peer name required")
		return
	}

	expiry, err := grantSessionExpiry(s.cfg(), req.Duration, time.Now())
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.SetMFASession(name, expiry)
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

// grantSessionExpiry decides an admin's session grant: a positive duration no
// longer than the longest a person may pick at verify. Never forever — that is
// a per-device grant with a reason (POST /api/v1/mfa/forever), and a session
// with expiry 0 would be an unrecorded one.
func grantSessionExpiry(cfg *config.Config, requested string, now time.Time) (int64, error) {
	duration := strings.TrimSpace(requested)
	if duration == "" || duration == "forever" {
		return 0, fmt.Errorf("a session is time-limited; to keep a device unlocked, set it forever with a reason (%s)", apitypes.MFAForeverPath)
	}
	d, err := time.ParseDuration(duration)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("invalid duration %q", duration)
	}
	var longest time.Duration
	for _, a := range cfg.MFADurations() {
		if ad, err := time.ParseDuration(a); err == nil && ad > longest {
			longest = ad
		}
	}
	if d > longest {
		return 0, fmt.Errorf("duration %s is longer than the longest allowed session (%s)", d, longest)
	}
	return now.Add(d).Unix(), nil
}

// handleAPIMFAForever sets or clears a device's forever grant (admin only).
// POST apitypes.MFAForeverReq.
func (s *Server) handleAPIMFAForever(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req apitypes.MFAForeverReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	name := strings.TrimSpace(req.Name)
	reason := strings.TrimSpace(req.Reason)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "peer name required")
		return
	}
	exists := false
	for _, p := range s.wg.GetPeers() {
		if p.Name == name {
			exists = true
			break
		}
	}
	if req.On && !exists {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("no VPN client named %q", name))
		return
	}
	if req.On && reason == "" {
		writeJSONError(w, http.StatusBadRequest, "reason required — a forever device skips MFA for good, so the reason is the record")
		return
	}
	actor := s.adminActor(r)
	if err := s.updateConfig(func(cfg *config.Config) {
		if req.On {
			cfg.SetForeverDevice(name, config.ForeverDevice{Reason: reason, SetAt: time.Now().Unix(), SetBy: actor})
		} else {
			cfg.ClearForeverDevice(name)
		}
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	// Loud, like an infra tag: a forever device weakens the control.
	slog.Warn("VPN client forever", "peer", name, "on", req.On, "reason", reason, "by", actor)
	s.rebuildWGChains()
	writeJSON(w, map[string]any{"ok": true, "name": name, "on": req.On})
}

// handleAPIMFARevokeSession revokes a peer's MFA session (admin only).
func (s *Server) handleAPIMFARevokeSession(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Peer name required")
		return
	}

	// Revoking is the one quick action that locks a device again, so it
	// ends a forever grant too.
	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.ClearMFASession(name)
		cfg.ClearForeverDevice(name)
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

// handleAPIMFASettings returns/updates global MFA settings (admin only).
func (s *Server) handleAPIMFASettings(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	if r.Method == http.MethodGet {
		cfg := s.cfg()
		durations := cfg.VPNMFADurations
		if durations == nil {
			durations = []string{}
		}
		resp := apitypes.MFASettingsResponse{
			Enabled:             cfg.VPNMFAEnabled,
			Durations:           durations,
			Scope:               cfg.MFAScope(),
			AdminsWithoutFactor: cfg.AdminsWithoutSecondFactor(),
			InactivityMinutes:   cfg.VPNMFAInactivityMinutes,
			InactivityFloor:     config.MFAInactivityFloorMinutes,
		}
		for name, e := range cfg.VPNMFAExceptions {
			if e.Expires <= time.Now().Unix() {
				continue // lapsed but not yet pruned; never show it as live
			}
			resp.Exceptions = append(resp.Exceptions, apitypes.MFAExceptionResp{
				Name:      name,
				Expires:   time.Unix(e.Expires, 0).Format(time.RFC3339),
				Reason:    e.Reason,
				GrantedBy: e.GrantedBy,
			})
		}
		sort.Slice(resp.Exceptions, func(i, j int) bool { return resp.Exceptions[i].Name < resp.Exceptions[j].Name })
		var names []string
		for _, p := range s.wg.GetPeers() {
			names = append(names, p.Name)
		}
		resp.Exempt, resp.InfraInactive = mfaExemptReport(cfg, names)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST required")
		return
	}

	var req struct {
		Enabled   bool     `json:"enabled"`
		Durations []string `json:"durations"`
		Scope     string   `json:"scope,omitempty"` // "" leaves it unchanged
		Force     bool     `json:"force,omitempty"` // accept the lockout risk below
		// nil leaves the inactivity timeout unchanged; 0 turns it off.
		InactivityMinutes *int `json:"inactivityMinutes,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	scope := strings.TrimSpace(req.Scope)
	if scope != "" && scope != config.MFAScopeAll && scope != config.MFAScopeAdminsExempt {
		writeJSONError(w, http.StatusBadRequest,
			"scope must be "+config.MFAScopeAll+" or "+config.MFAScopeAdminsExempt)
		return
	}

	// A value between 1 and the floor would read as configured and behave as
	// off, which is the worst of both: refuse it and say what the floor is.
	if req.InactivityMinutes != nil {
		v := *req.InactivityMinutes
		switch {
		case v < 0:
			writeJSONError(w, http.StatusBadRequest, "inactivityMinutes cannot be negative")
			return
		case v > 0 && v < config.MFAInactivityFloorMinutes:
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf(
				"inactivityMinutes must be 0 (off) or at least %d: WireGuard only handshakes "+
					"on traffic or rekey, so a shorter window re-jails peers whose tunnel is "+
					"healthy and merely idle", config.MFAInactivityFloorMinutes))
			return
		case v > 1440:
			writeJSONError(w, http.StatusBadRequest, "inactivityMinutes cannot exceed 1440 (a day)")
			return
		}
	}

	// Moving to "all" strips the standing admin bypass. An admin with no
	// second factor enrolled is then jailed like anyone else — recoverable
	// (the portal is reachable from inside the jail, and they can enrol
	// there), but not if they are headless or the portal is misconfigured.
	// Refuse by default and name the peers, rather than discovering it after
	// the chains rebuild.
	if scope == config.MFAScopeAll && req.Enabled && !req.Force {
		if stranded := s.cfg().AdminsWithoutSecondFactor(); len(stranded) > 0 {
			writeJSONError(w, http.StatusConflict,
				"these VPN admins have no TOTP secret or passkey and would be jailed: "+
					strings.Join(stranded, ", ")+
					" — enrol them first, or resend with force:true if that is intended")
			return
		}
	}

	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.VPNMFAEnabled = req.Enabled
		if len(req.Durations) > 0 {
			cfg.VPNMFADurations = req.Durations
		}
		if scope != "" {
			cfg.VPNMFAScope = scope
		}
		if req.InactivityMinutes != nil {
			cfg.VPNMFAInactivityMinutes = *req.InactivityMinutes
		}
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	s.rebuildWGChains()
	// Toggling MFA changes the rules baked into haproxy.cfg itself, not just
	// the jailed-source list, so the config has to be regenerated.
	s.applyMFAJailConfig()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

// maxExceptionDuration caps a bypass. PCI DSS 8.5.1 wants "a limited time
// period"; a week is long enough to cover a lost-phone weekend or a hardware
// swap, short enough that nobody quietly runs on one forever.
const maxExceptionDuration = 7 * 24 * time.Hour

// handleAPIMFAException grants a time-limited, reasoned bypass (admin only).
//
// This is the sanctioned escape hatch in "all" scope, and the recovery path
// when an admin has locked themselves out: it is reachable with the admin
// token from the LAN, so it does not require the caller to be un-jailed.
func (s *Server) handleAPIMFAException(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Name     string `json:"name"`
		Duration string `json:"duration"` // Go duration, e.g. "4h", "24h"
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	name := strings.TrimSpace(req.Name)
	reason := strings.TrimSpace(req.Reason)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Peer name required")
		return
	}
	// Mandatory, and not a formality: an unjustified exception is a standing
	// bypass with extra steps, which is the thing "all" scope exists to stop.
	if reason == "" {
		writeJSONError(w, http.StatusBadRequest, "Reason required — exceptions are auditable")
		return
	}

	d, err := time.ParseDuration(strings.TrimSpace(req.Duration))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid duration: "+err.Error())
		return
	}
	if d <= 0 {
		writeJSONError(w, http.StatusBadRequest, "Duration must be positive — exceptions always expire")
		return
	}
	if d > maxExceptionDuration {
		writeJSONError(w, http.StatusBadRequest,
			"Duration exceeds the "+maxExceptionDuration.String()+" maximum")
		return
	}

	expires := time.Now().Add(d).Unix()
	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.GrantMFAException(name, config.MFAException{
			Expires:   expires,
			Reason:    reason,
			GrantedAt: time.Now().Unix(),
			GrantedBy: s.adminActor(r),
		})
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	// Loud on purpose: this is the one path that weakens the control, so it
	// should be trivially greppable in the journal during an assessment.
	slog.Warn("MFA exception granted",
		"peer", name, "reason", reason, "expires", time.Unix(expires, 0).Format(time.RFC3339),
		"granted_by", s.adminActor(r))
	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":      true,
		"expires": time.Unix(expires, 0).Format(time.RFC3339),
	})
}

// VPN client tags. "user" is a person, who answers MFA; "infra" is a machine —
// a service box — that has nobody to answer it and is exempt, in both scopes,
// while vpn-only (config.VPNInfraClients).
const (
	peerTagUser  = "user"
	peerTagInfra = "infra"
)

// checkPeerTag decides a tag change before anything is written. exists is
// whether the client is in wg0.conf; profile is its current profile.
func checkPeerTag(name, tag, reason string, exists bool, profile string) error {
	switch {
	case name == "":
		return errors.New("peer name required")
	case !exists:
		return fmt.Errorf("no VPN client named %q", name)
	case tag != peerTagUser && tag != peerTagInfra:
		return fmt.Errorf(`tag must be %q or %q`, peerTagUser, peerTagInfra)
	case tag == peerTagUser:
		return nil
	case reason == "":
		// The exemption never expires, so the reason is the audit trail.
		return errors.New("reason required — an infra client skips MFA for good, so the reason is the record")
	case profile != config.ProfileVPNOnly:
		return fmt.Errorf("an infra client must be vpn-only (this one is %q): a machine with no MFA must not also reach the LAN or the internet through the gateway — change its profile first", profileOrDefault(profile))
	}
	return nil
}

func profileOrDefault(p string) string {
	if p == "" {
		return config.ProfileLanAccess
	}
	return p
}

// mfaExemptReport lists every client in peers that skips MFA right now, and
// why, read from config.MFAExemption — the same decision the jail uses — plus
// the infra tags that are not honoured because the client is not vpn-only.
// Empty when MFA is off: then nothing is jailed and nothing is "exempt".
func mfaExemptReport(cfg *config.Config, peers []string) (exempt []apitypes.MFAExemptResp, inactive []string) {
	if !cfg.VPNMFAEnabled {
		return nil, nil
	}
	sort.Strings(peers)
	stamp := func(unix int64) string {
		if unix == 0 {
			return ""
		}
		return time.Unix(unix, 0).UTC().Format(time.RFC3339)
	}
	for _, name := range peers {
		why := cfg.MFAExemption(name)
		if why == "" {
			if cfg.IsInfraClient(name) {
				inactive = append(inactive, name)
			}
			continue
		}
		e := apitypes.MFAExemptResp{Name: name, Why: why}
		switch why {
		case config.MFAExemptInfra:
			ic := cfg.VPNInfraClients[name]
			e.Reason, e.SetBy, e.SetAt = ic.Reason, ic.SetBy, stamp(ic.SetAt)
		case config.MFAExemptException:
			ex := cfg.VPNMFAExceptions[name]
			e.Reason, e.SetBy, e.SetAt = ex.Reason, ex.GrantedBy, stamp(ex.GrantedAt)
		case config.MFAExemptForever:
			fd := cfg.VPNForeverDevices[name]
			e.Reason, e.SetBy, e.SetAt = fd.Reason, fd.SetBy, stamp(fd.SetAt)
		}
		exempt = append(exempt, e)
	}
	return exempt, inactive
}

// handleAPIPeerTag tags a VPN client "infra" or "user" (admin only).
func (s *Server) handleAPIPeerTag(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req apitypes.PeerTagReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	name := strings.TrimSpace(req.Name)
	tag := strings.TrimSpace(req.Tag)
	reason := strings.TrimSpace(req.Reason)
	exists := false
	for _, p := range s.wg.GetPeers() {
		if p.Name == name {
			exists = true
			break
		}
	}
	if err := checkPeerTag(name, tag, reason, exists, s.cfg().GetPeerProfile(name)); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor := s.adminActor(r)
	if err := s.updateConfig(func(cfg *config.Config) {
		if tag == peerTagInfra {
			cfg.SetInfraClient(name, config.InfraClient{Reason: reason, SetAt: time.Now().Unix(), SetBy: actor})
		} else {
			cfg.ClearInfraClient(name)
		}
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	// Loud, like an exception grant: tagging infra weakens the control.
	slog.Warn("VPN client tagged", "peer", name, "tag", tag, "reason", reason, "by", actor)
	s.rebuildWGChains()
	writeJSON(w, map[string]any{"ok": true, "name": name, "tag": tag})
}

// handleAPIMFAExceptionRevoke ends an exception early (admin only).
func (s *Server) handleAPIMFAExceptionRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Peer name required")
		return
	}

	revoked := false
	if err := s.updateConfig(func(cfg *config.Config) {
		revoked = cfg.RevokeMFAException(name)
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	if !revoked {
		writeJSONError(w, http.StatusNotFound, "no active exception for that peer")
		return
	}
	slog.Info("MFA exception revoked", "peer", name, "by", s.adminActor(r))
	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

// adminActor is best-effort attribution for the audit line.
//
// Honest about its ceiling, in three tiers. A logged-in user is named exactly.
// A VPN admin can be named because the source IP maps to a peer. A request
// bearing the admin token cannot be attributed past "whoever holds it" — the
// token is shared by construction, which is the reason accounts exist.
func (s *Server) adminActor(r *http.Request) string {
	// A logged-in account is the one case where attribution is exact.
	if u := s.currentUser(r); u != nil {
		// A personal token names the person AND which of their credentials
		// acted, which is what makes a scripted change investigable: "carl did
		// this" is useful, "carl's ci-deploy token did this" says where to look.
		if tok := requestBearer(r); strings.HasPrefix(tok, db.APITokenPrefix) {
			if _, meta, err := s.users.LookupAPIToken(r.Context(), tok, s.getClientIP(r)); err == nil {
				return "user:" + u.Username + " (token:" + meta.Name + ")"
			}
		}
		return "user:" + u.Username
	}
	if ip := s.getClientIP(r); ip != "" && s.isInVPNRange(ip) {
		if peer := s.wg.GetPeerByIP(ip); peer != nil {
			return "vpn-admin:" + peer.Name
		}
	}
	return "admin-token"
}

// startMFASessionPruner starts a goroutine that periodically prunes expired MFA sessions.
func (s *Server) startMFASessionPruner(done <-chan struct{}) {
	ticker := time.NewTicker(60 * time.Second)
	go func() {
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if !s.cfg().VPNMFAEnabled {
					continue
				}
				// Sessions and exceptions both lapse on wall-clock time, and
				// a lapsed exception left in the map is a bypass outliving
				// its authorisation — prune them on the same tick.
				cur := s.cfg()
				// Inactivity, when configured, revokes on top of wall-clock
				// expiry: a peer that stopped using the tunnel should not keep
				// an open session simply because the clock has not run out.
				if stale := s.staleMFAPeers(cur); len(stale) > 0 {
					if err := s.updateConfig(func(cfg *config.Config) {
						for _, name := range stale {
							cfg.ClearMFASession(name)
							cfg.ClearForeverDevice(name)
						}
					}); err != nil {
						slog.Warn("updateConfig revoke idle MFA sessions", "err", err)
					} else {
						slog.Info("MFA sessions revoked for inactivity",
							"peers", strings.Join(stale, ","),
							"after_minutes", cur.VPNMFAInactivityMinutes)
						s.rebuildWGChains()
						s.syncMFAJailACL()
					}
					cur = s.cfg()
				}

				if cur.PruneExpiredMFASessions() || cur.PruneExpiredMFAExceptions() {
					if err := s.updateConfig(func(cfg *config.Config) {
						cfg.PruneExpiredMFASessions()
						if cfg.PruneExpiredMFAExceptions() {
							slog.Info("MFA exception expired")
						}
					}); err != nil {
						slog.Warn("updateConfig prune MFA state", "err", err)
					}
					s.rebuildWGChains()
				}
			}
		}
	}()
}

// staleMFAPeers lists peers whose MFA session has gone idle.
//
// Idleness is measured from byte counters, not from the WireGuard handshake.
// hz puts PersistentKeepalive = 25 in every client config, and a keepalive is a
// transmission that makes WireGuard rekey — so handshakes refresh every couple
// of minutes on a tunnel nobody is using, and an inactivity timeout built on
// them never fires. See internal/server/peer_activity.go.
//
// Resolves peers by name here because the mapping lives in the WireGuard config
// while the sessions live in hz's; the decision itself stays in
// config.StaleMFASessions so it can be tested without a kernel.
func (s *Server) staleMFAPeers(cur *config.Config) []string {
	if cur.MFAInactivityTimeout() == 0 || s.wg == nil {
		return nil
	}

	traffic, err := s.wg.PeerTraffic()
	if err != nil {
		// A failed read must not revoke anything: "wg is unavailable" is not
		// evidence that anyone went idle, and guessing would log out the whole
		// VPN over a transient error.
		slog.Warn("could not read WireGuard traffic; leaving MFA sessions alone", "err", err)
		return nil
	}

	bytesByPeer := make(map[string]uint64, len(traffic))
	for _, peer := range s.wg.GetPeers() {
		if t, ok := traffic[peer.PublicKey]; ok {
			// Both directions: a peer receiving a large download is in use
			// even while it sends almost nothing.
			bytesByPeer[peer.Name] = t.RX + t.TX
		}
	}
	return cur.StaleMFASessions(s.activity.observe(bytesByPeer, time.Now()), time.Now())
}
