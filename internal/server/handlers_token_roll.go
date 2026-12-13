package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
)

// handleTokenAPI is /api/token/...: what a service token may do to itself.
//
//	POST /api/token/roll   Authorization: Bearer <the service's token>
//	                       → {"service", "token"}: a new token; the old one
//	                       (and a legacy deploy token) stop working at once
//
// A service token is a bearer credential that lives in scripts, CI and env
// files, and so gets pasted where it should not. Rolling it took the admin
// UI; now whoever holds it can replace it (hz-client token roll), with no
// more power than the token already had. The new token is in the response
// only: it is not logged.
func (s *Server) handleTokenAPI(w http.ResponseWriter, r *http.Request) {
	if strings.TrimPrefix(r.URL.Path, "/api/token/") != "roll" {
		http.Error(w, "unknown action", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	token := extractBearerToken(r)
	if token == "" {
		http.Error(w, "Authorization: Bearer <token> required", http.StatusUnauthorized)
		return
	}
	idx := s.findServiceByToken(token)
	if idx < 0 {
		http.Error(w, "invalid token", http.StatusUnauthorized)
		return
	}
	name := s.cfg().Services[idx].Name
	next, err := s.rollServiceToken(name, func(svc *config.Service) bool { return serviceHasToken(svc, token) })
	if errors.Is(err, errTokenGone) {
		http.Error(w, "invalid token (rolled meanwhile?)", http.StatusUnauthorized)
		return
	}
	if err != nil {
		http.Error(w, "saving the new token: "+err.Error(), http.StatusInternalServerError)
		return
	}
	slog.Info("service token rolled by its holder", "service", name, "from", s.getClientIP(r))
	writeJSON(w, apitypes.TokenRollResponse{Service: name, Token: next})
}

var errTokenGone = errors.New("no such service, or its token changed meanwhile")

// rollServiceToken gives service name a new token, if still(svc) holds for it
// at the moment of the write. The old token, and a legacy deploy token, stop
// working at once: one credential per service after a roll.
func (s *Server) rollServiceToken(name string, still func(*config.Service) bool) (string, error) {
	next := config.GenerateDeployToken()
	rolled := false
	err := s.updateConfig(func(cfg *config.Config) {
		// updateConfig's copy shares the services slice with the live
		// config: copy what is written, or the live config changes before
		// the new one is stored.
		cfg.Services = slices.Clone(cfg.Services)
		for i := range cfg.Services {
			svc := &cfg.Services[i]
			// Two rolls racing: the second finds the token gone and is refused.
			if svc.Name != name || !still(svc) {
				continue
			}
			svc.Token = next
			if svc.Proxy != nil && svc.Proxy.Deploy != nil && svc.Proxy.Deploy.Token != "" {
				p, d := *svc.Proxy, *svc.Proxy.Deploy
				d.Token = ""
				p.Deploy = &d
				svc.Proxy = &p
			}
			rolled = true
			return
		}
	})
	if err != nil {
		return "", err
	}
	if !rolled {
		return "", errTokenGone
	}
	return next, nil
}

// POST /api/v1/services/token/rotate {name} — admin.
//
// The admin's way to roll a service's token, for when the token itself is
// not at hand or must not be used: it leaked, or whoever saw it should not
// authenticate with it. Allowed in a proposal, so an agent can ask for it and
// a person approves with a code; the new token then reaches the approver
// only (a proposer reads statuses, never a successful response).
func (s *Server) handleAPIServiceTokenRotate(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req apitypes.ServiceTokenRotateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || strings.TrimSpace(req.Name) == "" {
		writeJSONError(w, http.StatusBadRequest, "name of the service is required")
		return
	}
	next, err := s.rollServiceToken(strings.TrimSpace(req.Name), func(*config.Service) bool { return true })
	if errors.Is(err, errTokenGone) {
		writeJSONError(w, http.StatusNotFound, "no service named "+req.Name)
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "saving the new token: "+err.Error())
		return
	}
	slog.Info("service token rotated by an admin", "service", req.Name, "by", s.adminActor(r))
	writeJSON(w, apitypes.TokenRollResponse{Service: req.Name, Token: next})
}
