package server

import (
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
	next := config.GenerateDeployToken()
	rolled := false
	err := s.updateConfig(func(cfg *config.Config) {
		// updateConfig's copy shares the services slice with the live
		// config: copy what is written, or the live config changes before
		// the new one is stored.
		cfg.Services = slices.Clone(cfg.Services)
		for i := range cfg.Services {
			svc := &cfg.Services[i]
			// Still this service's token? Two rolls with one token race;
			// the second finds it gone and is refused.
			if svc.Name != name || !serviceHasToken(svc, token) {
				continue
			}
			svc.Token = next
			if svc.Proxy != nil && svc.Proxy.Deploy != nil && svc.Proxy.Deploy.Token != "" {
				p, d := *svc.Proxy, *svc.Proxy.Deploy
				d.Token = "" // one credential per service after a roll
				p.Deploy = &d
				svc.Proxy = &p
			}
			rolled = true
			return
		}
	})
	if err != nil {
		http.Error(w, "saving the new token: "+err.Error(), http.StatusInternalServerError)
		return
	}
	if !rolled {
		http.Error(w, "invalid token (rolled meanwhile?)", http.StatusUnauthorized)
		return
	}
	slog.Info("service token rolled by its holder", "service", name, "from", s.getClientIP(r))
	writeJSON(w, apitypes.TokenRollResponse{Service: name, Token: next})
}
