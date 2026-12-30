package server

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/db"
)

// The shared admin token's network lock (config.AdminTokenNets).
//
// Every place hz ACCEPTS the shared token goes through adminTokenAccepts or,
// for the session cookie it signed, adminTokenAllowedFrom: the two logins, MCP,
// backup export, the install download, and isAdmin's cookie branch. The one
// bare adminTokenMatches left outside this file is agentCaller's, which only
// ever REFUSES on a match. TestEveryAdminTokenUseHonoursTheLock pins the list.
//
// A lock also changes who may rotate the token: from inside it, the token may
// rotate itself (handleAPIAdminTokenRotate). Without a lock it may not, because
// then a copy used from anywhere could replace the token and lock its owner out.

// parseAdminTokenNets reads a lock as stored. nil, nil is no lock; an entry
// that does not parse is an error, never "no lock" (CLAUDE.md #2).
func parseAdminTokenNets(stored []string) ([]netip.Prefix, error) {
	if len(stored) == 0 {
		return nil, nil
	}
	nets, err := db.ParseAllowedNets(strings.Join(stored, ","))
	if err != nil {
		return nil, err
	}
	if len(nets) == 0 {
		return nil, errors.New("admin_token_nets is set but names no network")
	}
	return nets, nil
}

// adminTokenLock is the lock in force: locked reports whether there is one,
// and err a lock that cannot be read, which refuses the token everywhere.
func (s *Server) adminTokenLock() (nets []netip.Prefix, locked bool, err error) {
	stored := s.cfg().AdminTokenNets
	if len(stored) == 0 {
		return nil, false, nil
	}
	nets, err = parseAdminTokenNets(stored)
	return nets, true, err
}

// adminTokenAllowedFrom reports whether the shared token may be used by this
// request's client address.
func (s *Server) adminTokenAllowedFrom(r *http.Request) bool {
	nets, locked, err := s.adminTokenLock()
	if !locked {
		return true
	}
	if err != nil {
		slog.Error("LOUD: admin token network lock unreadable; the token is refused everywhere", "err", err)
		return false
	}
	return db.AddrInNets(nets, s.getClientIP(r))
}

// adminTokenAccepts is the shared token presented AND usable from here. A
// correct token from outside its networks is logged: someone holds it who
// should not, or the lock is wrong.
func (s *Server) adminTokenAccepts(r *http.Request, tok string) bool {
	if !s.adminTokenMatches(tok) {
		return false
	}
	if !s.adminTokenAllowedFrom(r) {
		slog.Warn("admin token refused: outside its network lock", "ip", s.getClientIP(r), "path", r.URL.Path)
		return false
	}
	return true
}

// adminTokenOutsideLock: the right token, from outside its networks. For a
// refusal that says why; adminTokenAccepts logs it.
func (s *Server) adminTokenOutsideLock(r *http.Request, tok string) bool {
	return s.adminTokenMatches(tok) && !s.adminTokenAccepts(r, tok)
}

// sharedTokenSession reports whether the request is signed in with the shared
// token (its session cookie), as opposed to a named account or a VPN admin.
func (s *Server) sharedTokenSession(r *http.Request) bool {
	if s.cfg().AdminTokenDisabled {
		return false
	}
	c, err := r.Cookie("session")
	if err != nil {
		return false
	}
	v, ok := s.verifyCookie(c.Value)
	return ok && v == "admin" && s.adminTokenAllowedFrom(r)
}

// GET  /api/v1/admin-token/networks          the lock, for any admin
// POST /api/v1/admin-token/networks {nets, code}
//
// Setting, changing or clearing the lock needs a named admin and a current
// code, the gate rotation has: a lock is a security control, and the shared
// token must not be able to widen its own. An empty list clears it.
func (s *Server) handleAPIAdminTokenNets(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if !s.isAdmin(r) {
			writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		writeJSON(w, s.adminTokenNetsResp())
	case http.MethodPost:
		u, err := s.approver(r)
		if err != nil {
			writeJSONError(w, http.StatusForbidden, "Changing the admin token's network lock needs a signed-in admin account and its current code; "+err.Error())
			return
		}
		var req apitypes.AdminTokenNetsRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
			return
		}
		nets, err := parseAdminTokenNets(req.Nets)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.checkApprovalCode(r.Context(), u, req.Code, time.Now()); err != nil {
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
		stored := prefixStrings(nets)
		if err := s.updateConfig(func(c *config.Config) { c.AdminTokenNets = stored }); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "failed to save config: "+err.Error())
			return
		}
		what := "cleared"
		if len(stored) > 0 {
			what = strings.Join(stored, ", ")
		}
		slog.Warn("admin token network lock changed", "nets", what, "by", u.Username)
		s.notifyNtfy("hz admin token network lock changed", "set to "+what+" by "+u.Username, "key", "high")
		writeJSON(w, s.adminTokenNetsResp())
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (s *Server) adminTokenNetsResp() apitypes.AdminTokenNetsResp {
	stored := s.cfg().AdminTokenNets
	out := apitypes.AdminTokenNetsResp{Nets: append([]string{}, stored...)}
	if _, err := parseAdminTokenNets(stored); err != nil {
		out.Error = err.Error()
	}
	out.SelfRotate = len(stored) > 0 && out.Error == ""
	return out
}

func prefixStrings(nets []netip.Prefix) []string {
	if len(nets) == 0 {
		return nil
	}
	out := make([]string, len(nets))
	for i, n := range nets {
		out[i] = n.String()
	}
	return out
}
