package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/db"
)

// hz's sessions are SameSite=Strict, and that is not a cross-origin defence:
// "same site" is the registrable domain, so a page on ANY sibling name
// (a static site hz serves, a service behind it, dun's per-user origins) is
// same-site with hz's UI and the browser sends the cookie along. A form or a
// no-cors fetch can POST text/plain, which needs no preflight, and hz's JSON
// handlers decode the body whatever its Content-Type. So a page on
// evil.example.com could act as a signed-in admin of hz.example.com.
//
// The browser says where a request came from (Sec-Fetch-Site, Origin); a
// state-changing request from another origin is refused. Clients that are
// not browsers send neither header and are unaffected.
func TestACrossOriginBrowserRequestCannotActAsTheSignedInAdmin(t *testing.T) {
	s := userServer(t)
	ctx := context.Background()
	user, _ := s.users.CreateUser(ctx, "carl", "", db.RoleAdmin)
	sess, _, err := s.users.CreateSession(ctx, user.ID, db.DefaultSessionTTL, "192.168.1.20", "browser")
	if err != nil {
		t.Fatal(err)
	}
	h := s.handler()

	mint := func(hdr map[string]string) int {
		r := httptest.NewRequest(http.MethodPost, "https://hz.example.com/api/v1/account/tokens",
			strings.NewReader(`{"name":"planted"}`))
		r.Header.Set("Content-Type", "text/plain")
		r.AddCookie(&http.Cookie{Name: userSessionCookie, Value: sess})
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	live := func() int {
		l, _ := s.users.ListAPITokens(ctx, user.ID)
		return len(l)
	}

	t.Run("a sibling subdomain is refused", func(t *testing.T) {
		code := mint(map[string]string{"Sec-Fetch-Site": "same-site", "Origin": "https://evil.example.com"})
		if code == http.StatusOK || live() != 0 {
			t.Fatalf("status %d, %d tokens: a page on a sibling name minted a token as the signed-in admin", code, live())
		}
	})
	t.Run("another site is refused", func(t *testing.T) {
		code := mint(map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.test"})
		if code == http.StatusOK || live() != 0 {
			t.Fatalf("status %d: a cross-site page minted a token", code)
		}
	})
	t.Run("an old browser that sends only Origin is refused", func(t *testing.T) {
		code := mint(map[string]string{"Origin": "https://evil.example.com"})
		if code == http.StatusOK || live() != 0 {
			t.Fatalf("status %d: an Origin-only cross-origin request minted a token", code)
		}
	})
	t.Run("hz's own UI still works", func(t *testing.T) {
		if code := mint(map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://hz.example.com"}); code != http.StatusOK {
			t.Fatalf("status %d: the UI's own request was refused", code)
		}
	})
	t.Run("a non-browser client still works", func(t *testing.T) {
		if code := mint(nil); code != http.StatusOK {
			t.Fatalf("status %d: a script with no browser headers was refused", code)
		}
	})
}
