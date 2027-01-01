package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/iptables"
	"github.com/iodesystems/homelab-horizon/internal/qr"
	"github.com/iodesystems/homelab-horizon/internal/wireguard"
)

func (s *Server) handleAPIAddPeer(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req apitypes.PeerAddReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Name required")
		return
	}
	// A name is the peer's identity everywhere hz keys by it (profile,
	// project, VPN admin, owner); two peers sharing one share all of those.
	if err := s.checkNewPeerName(name); err != nil {
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	// Before the peer exists: wg0.conf is written by AddPeer below, and a
	// refusal from Save after it would leave a client nobody attributed.
	project := strings.TrimSpace(req.Project)
	if err := s.cfg().CheckProjectRef(project); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	extraIPs := strings.TrimSpace(req.ExtraIPs)
	profile := strings.TrimSpace(req.Profile)
	if profile == "" {
		profile = config.ProfileLanAccess
	}
	if err := s.cfg().CheckPeerProfileChange(name, profile); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	// An upstream client is refused here, before anything is written, when
	// the address it would be handed could not answer — a config that
	// reaches nothing is worse than no config.
	parentURL := ""
	if profile == config.ProfileUpstream {
		if extraIPs != "" {
			writeJSONError(w, http.StatusBadRequest, "an upstream client routes nothing behind it — extra allowed IPs would make the gateway route those subnets to a nested hz")
			return
		}
		u, err := s.upstreamParentURL()
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		parentURL = u
	}

	privKey, pubKey, err := wireguard.GenerateKeyPair()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	clientIP, err := s.wg.GetNextIP(s.cfg().VPNRange)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	allowedIPs := clientIP
	if extraIPs != "" {
		allowedIPs = clientIP + ", " + extraIPs
	}

	if err := s.wg.AddPeer(name, pubKey, allowedIPs); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	wgPeers := s.snapshotWGPeers()
	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.SetPeerProfile(name, profile)
		cfg.SetPeerProject(name, project)
		cfg.WGPeers = wgPeers
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}

	s.applyPeerChange() // wg reload + chain rebuild

	// Record whose device this is, when a person rather than a token created
	// it. Best effort: the peer exists and works regardless, and failing the
	// request over a bookkeeping row would be the wrong trade — an unowned peer
	// is the same state every peer created before this feature is in.
	if user := s.currentUser(r); user != nil && s.users != nil {
		if err := s.users.SetPeerOwner(r.Context(), name, user.ID); err != nil {
			slog.Warn("could not record peer owner", "peer", name, "user", user.Username, "err", err)
		}
	}

	clientConfig := s.generateClientConfig(privKey, strings.TrimSuffix(clientIP, "/32"), profile)

	qrCode := qr.GenerateSVG(clientConfig, 256)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.AddPeerResponse{
		OK:        true,
		Config:    clientConfig,
		QRCode:    qrCode,
		PublicKey: pubKey,
		ParentURL: parentURL,
	})
}

func (s *Server) handleAPIEditPeer(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req apitypes.PeerEditReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	pubkey := strings.TrimSpace(req.PublicKey)
	name := strings.TrimSpace(req.Name)
	if pubkey == "" {
		writeJSONError(w, http.StatusBadRequest, "Public key required")
		return
	}
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Name required")
		return
	}
	// nil leaves the attribution alone; checked before wg0.conf is touched.
	var project *string
	if req.Project != nil {
		p := strings.TrimSpace(*req.Project)
		if err := s.cfg().CheckProjectRef(p); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		project = &p
	}

	peer := s.wg.GetPeerByPublicKey(pubkey)
	if peer == nil {
		writeJSONError(w, http.StatusNotFound, "Peer not found")
		return
	}
	// A rename may not take another peer's name.
	if !strings.EqualFold(name, peer.Name) {
		if err := s.checkNewPeerName(name); err != nil {
			writeJSONError(w, http.StatusConflict, err.Error())
			return
		}
	}
	// Checked against the peer's CURRENT name (a link names it) and before
	// wg0.conf is touched, for the reason CheckPeerProfileChange gives.
	profile := strings.TrimSpace(req.Profile)
	if profile == "" {
		profile = config.ProfileLanAccess
	}
	if err := s.cfg().CheckPeerProfileChange(peer.Name, profile); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if profile == config.ProfileUpstream && strings.TrimSpace(req.ExtraIPs) != "" {
		writeJSONError(w, http.StatusBadRequest, "an upstream client routes nothing behind it — extra allowed IPs would make the gateway route those subnets to a nested hz")
		return
	}

	// Extract primary IP (first /32) from current AllowedIPs
	currentIPs := strings.Split(peer.AllowedIPs, ",")
	var primaryIP string
	for _, ip := range currentIPs {
		ip = strings.TrimSpace(ip)
		if strings.HasSuffix(ip, "/32") {
			primaryIP = ip
			break
		}
	}
	if primaryIP == "" {
		primaryIP = strings.TrimSpace(currentIPs[0])
	}

	extraIPs := strings.TrimSpace(req.ExtraIPs)
	allowedIPs := primaryIP
	if extraIPs != "" {
		allowedIPs = primaryIP + ", " + extraIPs
	}

	if err := s.wg.UpdatePeer(pubkey, name, allowedIPs); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	oldName := peer.Name
	wgPeers := s.snapshotWGPeers()
	if err := s.updateConfig(func(cfg *config.Config) {
		if oldName != name {
			for i, adminName := range cfg.VPNAdmins {
				if adminName == oldName {
					cfg.VPNAdmins[i] = name
					break
				}
			}
			cfg.RenamePeerProfile(oldName, name)
			cfg.RenamePeerProject(oldName, name)
			cfg.RenameMFAPeer(oldName, name)
			cfg.RenameUpstreamClient(oldName, name)
		}
		cfg.SetPeerProfile(name, profile)
		if project != nil {
			cfg.SetPeerProject(name, *project)
		}
		cfg.WGPeers = wgPeers
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}

	if err := s.wg.Reload(); err != nil {
		slog.Warn("wg.Reload", "err", err)
	}
	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
}

func (s *Server) handleAPIDeletePeer(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		PublicKey string `json:"publicKey"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	if req.PublicKey == "" {
		writeJSONError(w, http.StatusBadRequest, "Public key required")
		return
	}

	// Look up peer name before removing so we can clean up profile
	peer := s.wg.GetPeerByPublicKey(req.PublicKey)

	// A nested hz's link is refused here, before wg0.conf is touched: the
	// machine would name a client that no longer exists, and every later
	// Save would be refused for it. The machine's removal (cascade) is the
	// path that takes the client with it, and says so in its dry run.
	if peer != nil {
		if m := s.cfg().UpstreamLinkOf(peer.Name); m != "" {
			writeJSONError(w, http.StatusConflict, fmt.Sprintf("%s is the VPN client of nested hz %s. Remove %s with cascade, which removes this client too", peer.Name, m, m))
			return
		}
	}

	if err := s.wg.RemovePeer(req.PublicKey); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	peerName := ""
	if peer != nil {
		peerName = peer.Name
	}
	// A limit is baked into haproxy.cfg by address; the next client given
	// this address must not inherit it, so the config is re-rendered below.
	_, hadLimit := s.cfg().VPNDestinations[peerName]
	wgPeers := s.snapshotWGPeers()
	if err := s.updateConfig(func(cfg *config.Config) {
		if peerName != "" {
			cfg.DeletePeerProfile(peerName)
			cfg.DeletePeerProject(peerName)
			cfg.DeleteMFAPeer(peerName)
			// vpn_admins is by name: left in place, the next client given
			// this name (an invite, say) would be an admin without anyone
			// deciding it.
			cfg.VPNAdmins = slices.DeleteFunc(slices.Clone(cfg.VPNAdmins), func(n string) bool { return n == peerName })
		}
		cfg.WGPeers = wgPeers
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}

	if err := s.wg.Reload(); err != nil {
		slog.Warn("wg.Reload", "err", err)
	}
	s.rebuildWGChains()
	if hadLimit {
		s.applyMFAJailConfig()
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
}

func (s *Server) handleAPIToggleAdmin(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req apitypes.ToggleAdminReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	clientName := strings.TrimSpace(req.Name)
	if clientName == "" {
		writeJSONError(w, http.StatusBadRequest, "Client name required")
		return
	}

	isCurrentlyAdmin := false
	for _, adminName := range s.cfg().VPNAdmins {
		if adminName == clientName {
			isCurrentlyAdmin = true
			break
		}
	}
	// No admin field: flip (the UI's chip). An admin field: SET — idempotent,
	// so a re-run cannot undo it. `vpn add --vpn-admin` sends one; it used to
	// flip, and a second run of the same command demoted the client.
	want := !isCurrentlyAdmin
	if req.Admin != nil {
		want = *req.Admin
	}
	if want == isCurrentlyAdmin {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(apitypes.ToggleAdminResponse{OK: true, IsAdmin: want})
		return
	}
	// A VPN admin is signed in to hz's API by its address alone
	// (isVPNAdmin), and hz's API is the one thing an upstream client reaches.
	// Demoting is always allowed.
	if want && s.cfg().GetPeerProfile(clientName) == config.ProfileUpstream {
		writeJSONError(w, http.StatusBadRequest, clientName+" is an upstream client (a nested hz). It cannot be a VPN admin: that would sign whoever holds that box in to this hz's API with no credential")
		return
	}

	if err := s.updateConfig(func(cfg *config.Config) {
		if isCurrentlyAdmin {
			newAdmins := make([]string, 0, len(cfg.VPNAdmins)-1)
			for _, adminName := range cfg.VPNAdmins {
				if adminName != clientName {
					newAdmins = append(newAdmins, adminName)
				}
			}
			cfg.VPNAdmins = newAdmins
		} else {
			cfg.VPNAdmins = append(cfg.VPNAdmins, clientName)
		}
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}

	// Admin status is an MFA-jail input (admins bypass), so promoting or
	// demoting changes who should be jailed *right now*. Without this the
	// config says one thing and the chains keep enforcing the other until
	// some unrelated event rebuilds them — and the dangerous direction is
	// demotion, where the ex-admin keeps unjailed access.
	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.ToggleAdminResponse{
		OK:      true,
		IsAdmin: want,
	})
}

func (s *Server) handleAPIReloadWG(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	if err := s.wg.Reload(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Reload failed: "+err.Error())
		return
	}

	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
}

func (s *Server) handleAPISetPeerProfile(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Name    string `json:"name"`
		Profile string `json:"profile"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	name := strings.TrimSpace(req.Name)
	profile := strings.TrimSpace(req.Profile)
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Name required")
		return
	}

	if err := s.cfg().CheckPeerProfileChange(name, profile); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	if err := s.updateConfig(func(cfg *config.Config) {
		cfg.SetPeerProfile(name, profile)
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	s.rebuildWGChains()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true, "profile": profile})
}

// generateClientConfig produces a WG client config, using multi-site mode
// when fleet peers have VPNRange configured (site-to-site topology).
func (s *Server) generateClientConfig(clientPrivKey, clientIP, profile string) string {
	cfg := s.cfg()

	// Upstream first: one site, the gateway's WG address /32, no DNS — the
	// address the rules admit, from the same source the rules read it from.
	if profile == config.ProfileUpstream {
		return wireguard.GenerateUpstreamClientConfig(
			clientPrivKey, clientIP, cfg.ServerPublicKey, cfg.ServerEndpoint, s.gatewayWGIP())
	}

	// Check if any fleet peer has VPNRange — if so, multi-site mode.
	var sites []wireguard.SitePeer
	for _, p := range cfg.Peers {
		if p.VPNRange != "" && p.ServerPublicKey != "" && p.ServerEndpoint != "" {
			sites = append(sites, wireguard.SitePeer{
				PublicKey:  p.ServerPublicKey,
				Endpoint:   p.ServerEndpoint,
				AllowedIPs: p.VPNRange,
			})
		}
	}

	if len(sites) > 0 {
		// Multi-site: add local site as a peer too.
		sites = append([]wireguard.SitePeer{{
			PublicKey:  cfg.ServerPublicKey,
			Endpoint:   cfg.ServerEndpoint,
			AllowedIPs: cfg.VPNRange,
		}}, sites...)
		return wireguard.GenerateMultiSiteClientConfig(clientPrivKey, clientIP, cfg.DNS, sites)
	}

	// Single-site: use the original generator with profile-based AllowedIPs.
	return wireguard.GenerateClientConfig(
		clientPrivKey, clientIP,
		cfg.ServerPublicKey, cfg.ServerEndpoint,
		cfg.DNS, cfg.GetAllowedIPsForProfile(profile),
	)
}

// gatewayWGIP is this gateway's address on wg0, read the way every
// iptables.Inputs.ServerWGIP is (wg0.conf's Address, mask dropped), so an
// upstream client's config and the rule that admits it name one address.
func (s *Server) gatewayWGIP() string {
	if s.wg == nil {
		return ""
	}
	return strings.TrimSpace(strings.Split(s.wg.GetAddress(), "/")[0])
}

// rebuildWGChains rebuilds both horizon-owned iptables chains from the current
// peers, profiles, and MFA jail state: WG-FORWARD (traffic transiting the
// gateway) and WG-INPUT (traffic addressed to the gateway itself).
//
// Both must be rebuilt together. A jail that only covers WG-FORWARD lets the
// peer talk to every listener on the gateway — including HAProxy, which would
// then reach the LAN on its behalf.
func (s *Server) rebuildWGChains() {
	opts := s.wgChainOpts()
	if err := wireguard.RebuildForwardChain(opts); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to rebuild WG-FORWARD chain: %v\n", err)
	}
	if err := wireguard.RebuildInputChain(opts); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: failed to rebuild WG-INPUT chain: %v\n", err)
	}
	// L7 half of the same transition — see internal/server/mfa_jail.go.
	s.syncMFAJailACL()
}

// wgChainOpts snapshots everything the two chain builders need: peers,
// profiles, network coordinates, and the current MFA jail set. Shared by the
// rebuild path and the system-fix handler so the jail can't be applied by one
// and silently dropped by the other.
func (s *Server) wgChainOpts() wireguard.ForwardChainOpts {
	cfg := s.cfg()
	listenPort := ""
	if addr := cfg.ListenAddr; addr != "" {
		if _, p, err := net.SplitHostPort(addr); err == nil {
			listenPort = p
		}
	}
	return wireguard.ForwardChainOpts{
		Peers:        s.wg.GetPeers(),
		Profiles:     cfg.VPNProfiles,
		VPNRange:     cfg.VPNRange,
		LanCIDR:      config.GetLocalNetworkCIDR(config.DetectDefaultInterface()),
		JailedPeers:  cfg.GetJailedPeers(),
		HAProxyPorts: cfg.HAProxyJailPorts(),
		ServerWGIP:   strings.TrimSpace(strings.Split(s.wg.GetAddress(), "/")[0]),
		ListenPort:   listenPort,
		GatewayLANIP: cfg.LocalInterface,
		Limits:       iptables.LimitsFromConfig(cfg),
	}
}

func (s *Server) handleAPIGetPeerConfig(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	publicKey := r.URL.Query().Get("publicKey")
	if publicKey == "" {
		writeJSONError(w, http.StatusBadRequest, "publicKey query param required")
		return
	}

	peer := s.wg.GetPeerByPublicKey(publicKey)
	if peer == nil {
		writeJSONError(w, http.StatusNotFound, "Peer not found")
		return
	}

	// Extract primary IP
	primaryIP := ""
	for _, part := range strings.Split(peer.AllowedIPs, ",") {
		part = strings.TrimSpace(part)
		if strings.HasSuffix(part, "/32") {
			primaryIP = strings.TrimSuffix(part, "/32")
			break
		}
	}
	if primaryIP == "" {
		primaryIP = strings.Split(strings.TrimSpace(peer.AllowedIPs), "/")[0]
	}

	profile := s.cfg().GetPeerProfile(peer.Name)
	if profile == "" {
		profile = "lan-access"
	}

	clientConfig := s.generateClientConfig("<YOUR_PRIVATE_KEY>", primaryIP, profile)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(apitypes.PeerConfigResponse{
		OK:     true,
		Config: clientConfig,
	})
}

func (s *Server) handleAPIRekeyPeer(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req apitypes.RekeyPeerReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	if req.PublicKey == "" {
		writeJSONError(w, http.StatusBadRequest, "Public key required")
		return
	}

	peer := s.wg.GetPeerByPublicKey(req.PublicKey)
	if peer == nil {
		writeJSONError(w, http.StatusNotFound, "Peer not found")
		return
	}

	// Generate new keypair
	gen := wireguard.GenerateKeyPair
	if s.selfRekey.genKeyPair != nil {
		gen = s.selfRekey.genKeyPair
	}
	privKey, pubKey, err := gen()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	// By default the new key is STAGED: it takes the peer's slot on its first
	// handshake (rekey_self.go) and the old key works until then. Replacing it
	// at once cut off a device re-keyed through its own tunnel before the
	// config could reach it (2026-12-04). RevokeNow is the old behaviour, for
	// a key someone else holds.
	var staged *selfRekeyPending
	s.selfRekey.mu.Lock()
	if req.RevokeNow {
		if old := s.selfRekey.pending[peer.Name]; old != nil {
			if old.onWire {
				_ = s.rekeyRuntime().RemoveStagedPeer(old.newKey)
			}
			delete(s.selfRekey.pending, peer.Name)
		}
		if err := s.wg.ReplacePeerKey(req.PublicKey, pubKey); err != nil {
			s.selfRekey.mu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		wgPeers := s.snapshotWGPeers()
		if err := s.updateConfig(func(cfg *config.Config) {
			cfg.WGPeers = wgPeers
		}); err != nil {
			s.selfRekey.mu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
			return
		}
		s.applyPeerChange()
		slog.Info("vpn re-key: old key revoked at once", "peer", peer.Name, "new_key", shortKey(pubKey))
	} else {
		by := "admin"
		if u := s.currentUser(r); u != nil {
			by = u.Username
		}
		var err error
		staged, err = s.stageRekeyLocked(peer, pubKey, by, time.Now())
		if err != nil {
			s.selfRekey.mu.Unlock()
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
	}
	s.selfRekey.mu.Unlock()

	// Extract primary IP
	primaryIP := ""
	for _, part := range strings.Split(peer.AllowedIPs, ",") {
		part = strings.TrimSpace(part)
		if strings.HasSuffix(part, "/32") {
			primaryIP = strings.TrimSuffix(part, "/32")
			break
		}
	}
	if primaryIP == "" {
		primaryIP = strings.Split(strings.TrimSpace(peer.AllowedIPs), "/")[0]
	}

	profile := s.cfg().GetPeerProfile(peer.Name)
	if profile == "" {
		profile = "lan-access"
	}

	clientConfig := s.generateClientConfig(privKey, primaryIP, profile)

	qrCode := qr.GenerateSVG(clientConfig, 256)

	resp := apitypes.RekeyPeerResponse{OK: true, Config: clientConfig, QRCode: qrCode}
	if staged != nil {
		resp.Staged = true
		resp.ExpiresAt = staged.expires.UTC().Format(time.RFC3339)
	}

	// A share link is an unauthenticated URL on the kiosk that serves this
	// client's full config, private key included, until revoked or hz
	// restarts. Only when the admin asks for one. Any share for this peer is
	// removed either way: it carries the key just replaced.
	s.configSharesMu.Lock()
	for t, share := range s.configShares {
		if share.PeerName == peer.Name {
			delete(s.configShares, t)
		}
	}
	if req.Share {
		resp.ShareToken = generateToken(32)
		s.configShares[resp.ShareToken] = &configShare{
			Token:    resp.ShareToken,
			PeerName: peer.Name,
			Config:   clientConfig,
			QRCode:   qrCode,
		}
		resp.ShareURL = strings.TrimSuffix(s.cfg().KioskURL, "/") + "/share/" + resp.ShareToken
	}
	s.configSharesMu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

func (s *Server) handleAPIListConfigShares(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}

	s.configSharesMu.Lock()
	shares := make([]apitypes.ConfigShareResp, 0, len(s.configShares))
	for _, share := range s.configShares {
		url := strings.TrimSuffix(s.cfg().KioskURL, "/") + "/share/" + share.Token
		shares = append(shares, apitypes.ConfigShareResp{
			Token:    share.Token,
			URL:      url,
			PeerName: share.PeerName,
		})
	}
	s.configSharesMu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(shares)
}

func (s *Server) handleAPIDeleteConfigShare(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}

	var req struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}

	if req.Token == "" {
		writeJSONError(w, http.StatusBadRequest, "Token required")
		return
	}

	s.configSharesMu.Lock()
	delete(s.configShares, req.Token)
	s.configSharesMu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{"ok": true})
}
