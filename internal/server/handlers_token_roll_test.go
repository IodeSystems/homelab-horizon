package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/iodesystems/homelab-horizon/hzclient"
	"github.com/iodesystems/homelab-horizon/internal/config"
)

func rollServer(t *testing.T) *Server {
	t.Helper()
	s := &Server{configPath: filepath.Join(t.TempDir(), "config.json")}
	s.config.Store(&config.Config{Services: []config.Service{
		{Name: "site", Token: "site-tok", Proxy: &config.ProxyConfig{Backend: "127.0.0.1:1",
			Deploy: &config.DeployConfig{NextBackend: "127.0.0.1:2", Token: "legacy-tok"}}},
		{Name: "other", Token: "other-tok"},
		{Name: "tokenless"},
	}})
	return s
}

func roll(s *Server, method, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "/api/token/roll", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	s.handleTokenAPI(w, r)
	return w
}

// A token rolls itself: the answer is a new token, the old one (and the
// legacy deploy token) stop at once, the new one works, other services are
// untouched, and the change is saved.
func TestServiceTokenRollsItself(t *testing.T) {
	s := rollServer(t)
	before := s.cfg()
	w := roll(s, http.MethodPost, "legacy-tok") // the legacy token may roll too
	if w.Code != http.StatusOK {
		t.Fatalf("roll = %d: %s", w.Code, w.Body)
	}
	var got hzclient.TokenRollResponse
	dec := json.NewDecoder(bytes.NewReader(w.Body.Bytes()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("the body does not decode as the client's type: %v (%s)", err, w.Body)
	}
	if got.Service != "site" || len(got.Token) != 32 || got.Token == "site-tok" {
		t.Fatalf("roll answered %+v", got)
	}
	for _, old := range []string{"site-tok", "legacy-tok"} {
		if s.findServiceByToken(old) >= 0 {
			t.Errorf("%s still authenticates after the roll", old)
		}
	}
	if i := s.findServiceByToken(got.Token); i < 0 || s.cfg().Services[i].Name != "site" {
		t.Errorf("the new token does not authenticate as site")
	}
	if s.findServiceByToken("other-tok") < 0 {
		t.Error("another service's token stopped working")
	}
	// The config before the roll was not written through (updateConfig's
	// copy shares the services slice).
	if before.Services[0].Token != "site-tok" || before.Services[0].Proxy.Deploy.Token != "legacy-tok" {
		t.Errorf("the roll changed the previous config in place: %+v", before.Services[0])
	}
	saved, err := config.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	if saved.Services[0].Token != got.Token {
		t.Error("the new token was not saved")
	}
	if w := roll(s, http.MethodPost, "site-tok"); w.Code != http.StatusUnauthorized {
		t.Errorf("rolling with the old token = %d, want 401", w.Code)
	}
}

func TestTokenRollRefusals(t *testing.T) {
	s := rollServer(t)
	for _, c := range []struct {
		method, token string
		want          int
	}{
		{http.MethodPost, "", http.StatusUnauthorized},
		{http.MethodPost, "nope", http.StatusUnauthorized},
		{http.MethodGet, "site-tok", http.StatusMethodNotAllowed},
	} {
		if w := roll(s, c.method, c.token); w.Code != c.want {
			t.Errorf("%s with %q = %d, want %d", c.method, c.token, w.Code, c.want)
		}
	}
	// A service with no token is never found by an empty bearer.
	if s.findServiceByToken("") >= 0 {
		t.Error("an empty token matched a service")
	}
	if s.cfg().Services[0].Token != "site-tok" {
		t.Error("a refused roll changed the token")
	}
}
