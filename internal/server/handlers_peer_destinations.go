package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
)

// handleAPIPeerDestinations sets or clears a VPN client's destination limit
// (admin only). POST apitypes.PeerDestinationsReq.
//
// Applied on both layers before answering: the WG chains (L3) and haproxy.cfg
// (L7, where the limit is baked in by address).
func (s *Server) handleAPIPeerDestinations(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req apitypes.PeerDestinationsReq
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
	if !req.Clear {
		exists := false
		for _, p := range s.wg.GetPeers() {
			if p.Name == name {
				exists = true
				break
			}
		}
		if err := checkPeerDestinations(s.cfg(), name, req.Allow, reason, exists); err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	actor := s.adminActor(r)
	var stored []string
	if err := s.updateConfig(func(cfg *config.Config) {
		if req.Clear {
			cfg.ClearDestinationLimit(name)
			return
		}
		// Validated above; the error is impossible here.
		_ = cfg.SetDestinationLimit(name, config.DestinationLimit{Allow: req.Allow, Reason: reason, SetAt: time.Now().Unix(), SetBy: actor})
		stored = cfg.VPNDestinations[name].Allow
	}); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
		return
	}
	slog.Warn("VPN client destinations", "peer", name, "clear", req.Clear, "allow", strings.Join(stored, ","), "reason", reason, "by", actor)
	s.rebuildWGChains()
	s.applyMFAJailConfig()
	writeJSON(w, map[string]any{"ok": true, "name": name, "allow": stored, "limited": !req.Clear})
}

// checkPeerDestinations decides a limit before anything is written.
func checkPeerDestinations(cfg *config.Config, name string, allow []string, reason string, exists bool) error {
	switch {
	case !exists:
		return fmt.Errorf("no VPN client named %q", name)
	case reason == "":
		return fmt.Errorf("reason required — a limit changes what the device reaches, so the reason is the record")
	case cfg.GetPeerProfile(name) == config.ProfileUpstream:
		return fmt.Errorf("%q is an upstream client (a nested hz): it reaches only hz's API already", name)
	}
	ds, err := config.ParseDestinations(allow)
	if err != nil {
		return err
	}
	services := map[string]bool{}
	for _, svc := range cfg.Services {
		services[svc.Name] = true
	}
	for _, d := range ds {
		if d.Kind == config.DestService && !services[d.Service] {
			return fmt.Errorf("no service named %q", d.Service)
		}
	}
	return nil
}
