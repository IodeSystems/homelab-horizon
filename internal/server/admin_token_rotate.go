package server

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
)

// The shared admin token can be rotated while hz serves. Before this it could
// only be switched off: a token that had been seen, copied into a script or
// pasted somewhere stayed valid for the life of the install.
//
// The token is three things at once, and rotating it ends all three:
//   - the bearer credential (API, MCP, hz-agent enrolment, backup download);
//   - the key that signs the shared-token session cookie, so every browser
//     signed in with it is signed out (the cookie's value never expires on its
//     own: only a new key retires it);
//   - what an in-flight HA join carries for its callback, so a join started
//     before the rotation must be started again.
// Named-user sessions and personal API tokens are untouched: they are rows in
// the identity store, not derived from this token.

func (s *Server) adminTok() string {
	s.adminTokenMu.RLock()
	defer s.adminTokenMu.RUnlock()
	return s.adminToken
}

func (s *Server) setAdminToken(t string) {
	s.adminTokenMu.Lock()
	s.adminToken = t
	s.adminTokenMu.Unlock()
}

// adminTokenMatches is the one comparison: constant time, and an empty token
// never matches anything.
func (s *Server) adminTokenMatches(tok string) bool {
	cur := s.adminTok()
	return cur != "" && tok != "" && subtle.ConstantTimeCompare([]byte(tok), []byte(cur)) == 1
}

func (s *Server) adminTokenFile() string { return s.configPath + ".token" }

// rotateAdminToken writes a new token to the token file and only then starts
// answering to it. If the write fails the old token stays in force, on disk
// and in memory: a rotation never leaves hz with a token it cannot restart
// with.
func (s *Server) rotateAdminToken() (string, error) {
	tok, err := WriteNewAdminToken(s.configPath)
	if err != nil {
		return "", err
	}
	s.setAdminToken(tok)
	return tok, nil
}

// WriteNewAdminToken replaces the token file beside configPath with a new
// token and returns it. The running server's half of a rotation is
// rotateAdminToken; the console (`homelab-horizon admin-token rotate`) calls
// this alone, and the token takes effect when hz next starts.
func WriteNewAdminToken(configPath string) (string, error) {
	if configPath == "" {
		return "", errors.New("hz has no config path, so there is no token file to write")
	}
	tok := generateToken(64)
	file := configPath + ".token"
	if err := writeFileAtomic(file, []byte(tok+"\n"), 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", file, err)
	}
	return tok, nil
}

// writeFileAtomic replaces path in one rename: a reader (hz restarting, a
// backup) sees the old file or the new one, never half of either.
func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }() // a no-op once renamed
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// POST /api/v1/admin-token/rotate {code}
//
// Two ways in:
//   - a named admin with a current authenticator code, the same gate as
//     approving a proposal; or
//   - the shared token itself (its session), ONLY while it has a network lock
//     and only from inside it. No code: the token has none of its own. The
//     lock is what makes this safe — a copy used from anywhere else is refused
//     before it gets here, so it cannot replace the token and lock you out.
//
// Refused to the shared token with no lock, to a VPN admin peer, and to a
// personal token without a code.
func (s *Server) handleAPIAdminTokenRotate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var by string
	if s.currentUser(r) == nil && s.sharedTokenSession(r) {
		_, locked, lockErr := s.adminTokenLock()
		if !locked || lockErr != nil {
			writeJSONError(w, http.StatusForbidden, "The shared admin token can rotate itself only while it is locked to networks "+
				"(Settings, or OTP=<code> hz admin-token lock <cidr>...). Without a lock, rotate it from your own account with your code.")
			return
		}
		by = "the shared admin token, from " + s.getClientIP(r)
	} else {
		u, err := s.approver(r)
		if err != nil {
			writeJSONError(w, http.StatusForbidden, "Rotating the admin token needs a signed-in admin account and its current code; "+err.Error())
			return
		}
		var req apitypes.AdminTokenRotateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
			return
		}
		if err := s.checkApprovalCode(r.Context(), u, req.Code, time.Now()); err != nil {
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
		by = u.Username
	}
	tok, err := s.rotateAdminToken()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error()+"; the old token is still in force")
		return
	}
	slog.Warn("admin token rotated", "by", by)
	s.notifyNtfy("hz admin token rotated", "rotated by "+by+"; the old token no longer works", "key", "high")
	disabled := s.cfg().AdminTokenDisabled
	writeJSON(w, apitypes.AdminTokenRotateResp{
		Token:     tok,
		TokenFile: s.adminTokenFile(),
		Disabled:  disabled,
		Update: []string{
			"the password manager entry that holds it",
			"~/.hz_config (or HZ_TOKEN) on every machine that uses it",
			"MCP clients configured with it",
			"browsers signed in with it: they are signed out",
			"an HA join started before now: start it again",
		},
	})
}
