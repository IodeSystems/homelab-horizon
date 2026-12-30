package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/iodesystems/homelab-horizon/internal/db"
)

// tokenReq is a GET carrying tok, arriving directly from ip (no proxy).
func tokenReq(method, path, tok, ip string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	r.RemoteAddr = net.JoinHostPort(ip, "40000")
	return r
}

func mustNets(t *testing.T, spec string) []netip.Prefix {
	t.Helper()
	n, err := db.ParseAllowedNets(spec)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A token locked to networks is accepted only from inside them: the lock is a
// second factor that is a place rather than a code, so a copied token that
// leaves the network is dead weight.
func TestALockedTokenWorksOnlyFromItsNetworks(t *testing.T) {
	s := userServer(t)
	ctx := context.Background()
	user, _ := s.users.CreateUser(ctx, "carl", "", db.RoleAdmin)

	tok, meta, err := s.users.CreateAPITokenWith(ctx, user.ID, "office-cron", db.APITokenOptions{
		AllowedNets: mustNets(t, "192.168.1.0/24, 10.100.0.7"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(meta.AllowedNets); got != 2 {
		t.Fatalf("lock round-trip: %d networks, want 2", got)
	}

	for _, c := range []struct {
		ip   string
		want bool
	}{
		{"192.168.1.160", true},
		{"10.100.0.7", true},   // a bare address is that one host
		{"10.100.0.8", false},  // ...and not its neighbour
		{"192.168.2.1", false}, // outside
		{"203.0.113.9", false}, // the internet
		{"::ffff:192.168.1.5", true},
	} {
		got := s.currentUser(tokenReq(http.MethodGet, "/api/v1/pci/controls", tok, c.ip)) != nil
		if got != c.want {
			t.Errorf("from %s: authenticated=%v, want %v", c.ip, got, c.want)
		}
	}

	t.Run("no address is not inside", func(t *testing.T) {
		if _, _, err := s.users.LookupAPIToken(ctx, tok, ""); err != db.ErrTokenNetwork {
			t.Errorf("lookup with no address = %v, want ErrTokenNetwork", err)
		}
	})

	t.Run("a refused attempt is not recorded as a use", func(t *testing.T) {
		_ = s.currentUser(tokenReq(http.MethodGet, "/", tok, "192.168.1.160"))
		_ = s.currentUser(tokenReq(http.MethodGet, "/", tok, "203.0.113.9"))
		list, _ := s.users.ListAPITokens(ctx, user.ID)
		if list[0].LastUsedIP != "192.168.1.160" {
			t.Errorf("last used from %q: an outside attempt overwrote where the token really runs",
				list[0].LastUsedIP)
		}
	})

	t.Run("an unlocked token still works from anywhere", func(t *testing.T) {
		open, _, _ := s.users.CreateAPIToken(ctx, user.ID, "anywhere", 0, false)
		if s.currentUser(tokenReq(http.MethodGet, "/", open, "203.0.113.9")) == nil {
			t.Error("a token with no lock was refused")
		}
	})
}

// An unreadable lock must never read as "no lock" (CLAUDE.md #2): that would
// turn a damaged row into a token usable from anywhere. It is refused, and
// still listed, so its owner can find it and revoke it.
func TestAnUnreadableLockRefusesAndStillLists(t *testing.T) {
	s := userServer(t)
	ctx := context.Background()
	user, _ := s.users.CreateUser(ctx, "carl", "", db.RoleAdmin)
	tok, meta, _ := s.users.CreateAPITokenWith(ctx, user.ID, "damaged", db.APITokenOptions{
		AllowedNets: mustNets(t, "192.168.1.0/24"),
	})

	for _, bad := range []string{"", "not-a-network", " , "} {
		if _, err := s.users.ExecContext(ctx, `UPDATE api_tokens SET allowed_nets = ? WHERE id = ?`, bad, meta.ID); err != nil {
			t.Fatal(err)
		}
		if s.currentUser(tokenReq(http.MethodGet, "/", tok, "192.168.1.160")) != nil {
			t.Errorf("lock %q: authenticated; an unreadable lock must refuse", bad)
		}
		list, err := s.users.ListAPITokens(ctx, user.ID)
		if err != nil || len(list) != 1 || list[0].NetLockError == "" {
			t.Errorf("lock %q: list = %+v, %v; want the token, with its fault", bad, list, err)
		}
	}
}

func TestTokenNetworksAreParsedStrictly(t *testing.T) {
	got, err := db.ParseAllowedNets("10.0.0.7/24 10.0.0.0/24,192.168.1.160,2001:db8::1/64")
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, n := range got {
		s = append(s, n.String())
	}
	if want := "10.0.0.0/24 192.168.1.160/32 2001:db8::/64"; strings.Join(s, " ") != want {
		t.Errorf("parsed %v, want %s (masked, deduplicated, bare address = one host)", s, want)
	}
	for _, bad := range []string{"10.0.0.0/33", "office", "10.0.0", "::ffff:10.0.0.1/120"} {
		if _, err := db.ParseAllowedNets(bad); err == nil {
			t.Errorf("%q parsed; want refused", bad)
		}
	}

	t.Run("the create endpoint refuses a bad network rather than minting an unlocked token", func(t *testing.T) {
		srv := userServer(t)
		user, _ := srv.users.CreateUser(context.Background(), "carl", "", db.RoleAdmin)
		pat, _, _ := srv.users.CreateAPIToken(context.Background(), user.ID, "setup", 0, false)
		r := httptest.NewRequest(http.MethodPost, "/api/v1/account/tokens",
			strings.NewReader(`{"name":"x","allowedNets":["office"]}`))
		r.Header.Set("Authorization", "Bearer "+pat)
		w := httptest.NewRecorder()
		srv.handleAPIAccountTokens(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("status %d, want 400: %s", w.Code, w.Body)
		}
		if list, _ := srv.users.ListAPITokens(context.Background(), user.ID); len(list) != 1 {
			t.Errorf("%d tokens after a refused create, want 1", len(list))
		}
	})
}

type rotateResp struct {
	Token string `json:"token"`
	Meta  struct {
		ID          string     `json:"id"`
		Name        string     `json:"name"`
		ExpiresAt   *time.Time `json:"expiresAt"`
		MFARequired bool       `json:"mfaRequired"`
		AllowedNets []string   `json:"allowedNets"`
	} `json:"meta"`
}

// A personal token can replace itself, through the real mux, and the
// replacement carries every constraint of the original: rotating cannot widen
// a lock, drop a code requirement or stretch an expiry.
func TestAPersonalTokenRotatesItselfKeepingEveryConstraint(t *testing.T) {
	s := userServer(t)
	ctx := context.Background()
	user, secret := enrolledUser(t, s)
	h := s.handler()

	old, oldMeta, err := s.users.CreateAPITokenWith(ctx, user.ID, "ci-deploy", db.APITokenOptions{
		TTL: 30 * 24 * time.Hour, MFARequired: true, AllowedNets: mustNets(t, "192.168.1.0/24"),
	})
	if err != nil {
		t.Fatal(err)
	}
	code := func() string {
		c, err := totp.GenerateCode(secret, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	rotate := func(tok, ip, otp string) *httptest.ResponseRecorder {
		r := tokenReq(http.MethodPost, "/api/v1/account/tokens/rotate", tok, ip)
		if otp != "" {
			r.Header.Set(otpHeader, otp)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	t.Run("not from outside its networks", func(t *testing.T) {
		if w := rotate(old, "203.0.113.9", code()); w.Code != http.StatusUnauthorized {
			t.Errorf("status %d from outside, want 401: %s", w.Code, w.Body)
		}
	})
	t.Run("not without its code", func(t *testing.T) {
		if w := rotate(old, "192.168.1.20", ""); w.Code != http.StatusUnauthorized {
			t.Errorf("status %d without the code, want 401: %s", w.Code, w.Body)
		}
	})

	w := rotate(old, "192.168.1.20", code())
	if w.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", w.Code, w.Body)
	}
	var got rotateResp
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(got.Token, db.APITokenPrefix) || got.Token == old {
		t.Fatalf("new token %q: want a fresh hz_pat_", got.Token)
	}
	if got.Meta.ID == oldMeta.ID || got.Meta.Name != "ci-deploy" || !got.Meta.MFARequired ||
		strings.Join(got.Meta.AllowedNets, ",") != "192.168.1.0/24" ||
		got.Meta.ExpiresAt == nil || !got.Meta.ExpiresAt.Equal(*oldMeta.ExpiresAt) {
		t.Errorf("rotated meta %+v: want a new id, same name, code, lock and expiry %v",
			got.Meta, oldMeta.ExpiresAt)
	}

	inside := func(tok string) *http.Request {
		r := tokenReq(http.MethodGet, "/", tok, "192.168.1.20")
		r.Header.Set(otpHeader, code())
		return r
	}
	if s.currentUser(inside(old)) != nil {
		t.Error("the old token still works after rotating")
	}
	if u := s.currentUser(inside(got.Token)); u == nil || u.ID != user.ID {
		t.Error("the new token does not authenticate as its owner")
	}
	if s.currentUser(tokenReq(http.MethodGet, "/", got.Token, "203.0.113.9")) != nil {
		t.Error("the new token lost the network lock")
	}
	if list, _ := s.users.ListAPITokens(ctx, user.ID); len(list) != 1 {
		t.Errorf("%d live tokens after rotating, want 1", len(list))
	}

	t.Run("the old token cannot rotate again", func(t *testing.T) {
		if w := rotate(old, "192.168.1.20", code()); w.Code != http.StatusUnauthorized {
			t.Errorf("status %d, want 401", w.Code)
		}
	})
	t.Run("two rotations of one token: the second is refused", func(t *testing.T) {
		_, meta, _ := s.users.CreateAPIToken(ctx, user.ID, "racer", 0, false)
		if _, _, err := s.users.RotateAPIToken(ctx, meta); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.users.RotateAPIToken(ctx, meta); err != db.ErrNotFound {
			t.Errorf("second rotation = %v, want ErrNotFound", err)
		}
	})
	t.Run("only the token itself can ask", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodPost, "/api/v1/account/tokens/rotate", nil)
		r.RemoteAddr = "192.168.1.20:40000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("status %d with no bearer, want 401", w.Code)
		}
	})
}
