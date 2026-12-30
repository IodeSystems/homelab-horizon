package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/db"
	"github.com/iodesystems/homelab-horizon/internal/wireguard"
)

// A browser on an admin VPN peer is authenticated by its address alone — no
// cookie, no token. This proves the whole person-sign-in path composes on
// that premise: the same request that is only a VPN admin can sign in with
// account credentials, the issued session then OUTRANKS the VPN-admin
// authentication in what auth status reports (method=user with the username,
// the precedence handleAPIAuthStatus already implements), and a person-scoped
// endpoint answers for that session. A wrong password from the same address
// still fails and issues nothing.
//
// If login grew a gate on "already authenticated as something else", or the
// session cookie stopped being honoured on a VPN-admin request, or status
// stopped preferring the named account, this test fails.
func TestVPNSessionPersonSignIn(t *testing.T) {
	s, wgPath := inviteServer(t)
	ctx := context.Background()

	// carl, with a password he can sign in with.
	carl, err := s.users.UserByUsername(ctx, "carl")
	if err != nil || carl == nil {
		t.Fatalf("carl: %v", err)
	}
	if err := s.users.SetPassword(ctx, carl.ID, "correct-horse-battery"); err != nil {
		t.Fatalf("password: %v", err)
	}

	// A second VPN client marked as admin. Its address is the ONLY thing the
	// sign-in request below carries.
	conf := inviteWG0 + `
[Peer]
# carl-1
PublicKey = hSDwCYkwp1R0i33ctD73Wg2/Og0mOBr066SpjqqbTmo=
AllowedIPs = 10.101.0.9/32
`
	if err := os.WriteFile(wgPath, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	s.wg = wireguard.NewConfig(wgPath, "wg0")
	if err := s.wg.Load(); err != nil {
		t.Fatal(err)
	}
	next := *s.cfg()
	next.VPNAdmins = []string{"carl-1"}
	s.config.Store(&next)

	// The request under test, rebuilt per step: address only, no cookie.
	vpnRequest := func(method, path string, body any) *http.Request {
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest(method, path, bytes.NewReader(raw))
		r.RemoteAddr = "10.101.0.9:40000"
		r.Header.Set("Content-Type", "application/json")
		return r
	}
	statusOf := func(r *http.Request) apitypes.AuthStatusResponse {
		t.Helper()
		w := httptest.NewRecorder()
		s.handleAPIAuthStatus(w, r)
		var st apitypes.AuthStatusResponse
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
			t.Fatalf("auth status: %d %s", w.Code, w.Body.String())
		}
		return st
	}

	// The premise: before sign-in, the address is authenticated as a VPN
	// admin and names no person. Without this the rest could pass for a
	// request that was never a VPN-admin session at all.
	before := statusOf(vpnRequest(http.MethodGet, "/api/v1/auth/status", nil))
	if !before.Authenticated || before.Method != "vpn" || before.Username != "" {
		t.Fatalf("pre-sign-in status = %+v, want authenticated vpn with no username", before)
	}

	// A wrong password from the same address fails and issues nothing.
	bad := httptest.NewRecorder()
	s.handleAPILogin(bad, vpnRequest(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "carl", "password": "wrong-password-entirely",
	}))
	if bad.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d, want 401: %s", bad.Code, bad.Body.String())
	}
	for _, c := range bad.Result().Cookies() {
		if c.Name == userSessionCookie && c.Value != "" {
			t.Fatal("a wrong password issued a session cookie")
		}
	}
	if after := statusOf(vpnRequest(http.MethodGet, "/api/v1/auth/status", nil)); !after.Authenticated || after.Method != "vpn" {
		t.Fatalf("status after a failed sign-in = %+v, want it unchanged (still vpn)", after)
	}

	// The sign-in: correct credentials on the address-only request.
	login := httptest.NewRecorder()
	s.handleAPILogin(login, vpnRequest(http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "carl", "password": "correct-horse-battery",
	}))
	if login.Code != http.StatusOK {
		t.Fatalf("sign-in from a VPN-admin session = %d: %s", login.Code, login.Body.String())
	}
	var resp apitypes.LoginResponse
	if err := json.Unmarshal(login.Body.Bytes(), &resp); err != nil || !resp.OK {
		t.Fatalf("sign-in response = %+v (%v)", resp, err)
	}
	cookie := sessionCookie(t, login)

	// The outranking: the same address, now carrying the session, is reported
	// as the named person — the precedence auth status already implements.
	after := vpnRequest(http.MethodGet, "/api/v1/auth/status", nil)
	after.AddCookie(cookie)
	got := statusOf(after)
	if !got.Authenticated || got.Method != "user" || got.Username != "carl" {
		t.Fatalf("post-sign-in status = %+v, want authenticated user carl", got)
	}

	// A person-scoped endpoint answers for the session: changing carl's own
	// password through it is only possible for a request authenticated as
	// carl, not as an anonymous VPN admin.
	pwReq := vpnRequest(http.MethodPost, "/api/v1/users/password", map[string]string{
		"currentPassword": "correct-horse-battery",
		"password":        "new-person-password",
	})
	pwReq.AddCookie(cookie)
	pw := httptest.NewRecorder()
	s.handleAPIUserPassword(pw, pwReq)
	if pw.Code != http.StatusOK {
		t.Fatalf("person endpoint on the signed-in session = %d: %s", pw.Code, pw.Body.String())
	}
	if _, err := s.users.VerifyPassword(ctx, "carl", "new-person-password"); err != nil {
		t.Fatalf("the password change through the person endpoint did not take: %v", err)
	}
}

// The shared admin token is the other credential this outranks: a request
// signed in with it (cookie "session") that then signs in as a person must
// also be reported as the named account, not as the token.
func TestSharedTokenSessionPersonSignInOutranksToken(t *testing.T) {
	s := userServer(t)
	ctx := context.Background()

	u, err := s.users.CreateUser(ctx, "carl", "", db.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.users.SetPassword(ctx, u.ID, "correct-horse-battery"); err != nil {
		t.Fatal(err)
	}

	// Before sign-in: the token's cookie, method not "user".
	tok := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	tok.AddCookie(&http.Cookie{Name: "session", Value: s.signCookie("admin")})
	w := httptest.NewRecorder()
	s.handleAPIAuthStatus(w, tok)
	var st apitypes.AuthStatusResponse
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
		t.Fatalf("auth status: %d %s", w.Code, w.Body.String())
	}
	if !st.Authenticated || st.Method == "user" {
		t.Fatalf("pre-sign-in status = %+v, want authenticated but not a person", st)
	}

	login := postJSON(t, s, s.handleAPILogin, "/api/v1/auth/login", map[string]string{
		"username": "carl", "password": "correct-horse-battery",
	}, &http.Cookie{Name: "session", Value: s.signCookie("admin")})
	if login.Code != http.StatusOK {
		t.Fatalf("sign-in under a token session = %d: %s", login.Code, login.Body.String())
	}

	r := httptest.NewRequest(http.MethodGet, "/api/v1/auth/status", nil)
	r.AddCookie(&http.Cookie{Name: "session", Value: s.signCookie("admin")})
	r.AddCookie(sessionCookie(t, login))
	w = httptest.NewRecorder()
	s.handleAPIAuthStatus(w, r)
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Method != "user" || st.Username != "carl" {
		t.Fatalf("post-sign-in status = %+v, want the named account to outrank the token", st)
	}
}
