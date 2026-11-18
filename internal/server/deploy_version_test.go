package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/haproxy"
)

func deployVersionTestServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	cfg := &config.Config{
		HAProxyConfigPath: filepath.Join(dir, "haproxy.cfg"),
		Services: []config.Service{{
			Name: "app", Domains: []string{"app.example.com"},
			Proxy: &config.ProxyConfig{
				Backend: "192.0.2.10:6302",
				Deploy: &config.DeployConfig{
					NextBackend: "192.0.2.10:6300",
					Token:       "deploy-tok",
					ActiveSlot:  "a",
				},
			},
		}},
	}
	s := newTestServer(t, cfg)
	t.Cleanup(s.monitor.Stop)
	s.haproxy = haproxy.New(cfg.HAProxyConfigPath, filepath.Join(dir, "haproxy.sock"))
	s.monitor.RefreshChecks(s.cfg())
	return s
}

func deployVersionRequest(t *testing.T, s *Server, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var req *http.Request
	if body != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	req.Header.Set("Authorization", "Bearer deploy-tok")
	rec := httptest.NewRecorder()
	s.handleDeployAPI(rec, req)
	return rec
}

func TestDeployVersionRoundTrip(t *testing.T) {
	s := deployVersionTestServer(t)

	// POST a version for next
	rec := deployVersionRequest(t, s, http.MethodPost, "/api/deploy/version", `{"slot":"next","version":"v1.2.3"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST version next = %d %s", rec.Code, rec.Body.String())
	}

	// GET and assert it comes back
	rec = deployVersionRequest(t, s, http.MethodGet, "/api/deploy/version", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET version = %d %s", rec.Code, rec.Body.String())
	}
	var got map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&got); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	if got["next"] != "v1.2.3" {
		t.Errorf("next version = %q, want v1.2.3", got["next"])
	}
	if got["current"] != "" {
		t.Errorf("current version = %q, want empty", got["current"])
	}
}

func TestDeployVersionValidation(t *testing.T) {
	s := deployVersionTestServer(t)

	// Bad slot
	rec := deployVersionRequest(t, s, http.MethodPost, "/api/deploy/version", `{"slot":"bogus","version":"v1.0.0"}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST bad slot = %d, want 400", rec.Code)
	}

	// Empty version
	rec = deployVersionRequest(t, s, http.MethodPost, "/api/deploy/version", `{"slot":"next","version":""}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST empty version = %d, want 400", rec.Code)
	}

	// Whitespace version
	rec = deployVersionRequest(t, s, http.MethodPost, "/api/deploy/version", `{"slot":"next","version":"has whitespace"}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST whitespace version = %d, want 400", rec.Code)
	}

	// Version too long (129 chars)
	long := strings.Repeat("a", 129)
	rec = deployVersionRequest(t, s, http.MethodPost, "/api/deploy/version", `{"slot":"next","version":"`+long+`"}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("POST long version = %d, want 400", rec.Code)
	}

	// State unchanged after all the bad requests
	rec = deployVersionRequest(t, s, http.MethodGet, "/api/deploy/version", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET version = %d", rec.Code)
	}
	var got map[string]string
	_ = json.NewDecoder(rec.Body).Decode(&got)
	if got["next"] != "" || got["current"] != "" {
		t.Errorf("versions after bad requests = %v, want both empty", got)
	}
}

func TestDeployVersionInStatus(t *testing.T) {
	s := deployVersionTestServer(t)

	// Record versions for both slots
	for _, slot := range []string{"next", "current"} {
		ver := "v-" + slot
		rec := deployVersionRequest(t, s, http.MethodPost, "/api/deploy/version", `{"slot":"`+slot+`","version":"`+ver+`"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST version %s = %d %s", slot, rec.Code, rec.Body.String())
		}
	}

	// Status should carry them
	rec := deployVersionRequest(t, s, http.MethodGet, "/api/deploy/status", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d %s", rec.Code, rec.Body.String())
	}
	var st apitypes.DeployStatus
	if err := json.NewDecoder(rec.Body).Decode(&st); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if st.Current.Version != "v-current" {
		t.Errorf("current version in status = %q, want v-current", st.Current.Version)
	}
	if st.Next.Version != "v-next" {
		t.Errorf("next version in status = %q, want v-next", st.Next.Version)
	}
}

func TestDeployVersionSurvivesReload(t *testing.T) {
	s := deployVersionTestServer(t)

	// Record a version
	rec := deployVersionRequest(t, s, http.MethodPost, "/api/deploy/version", `{"slot":"next","version":"v9.9.9"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST version = %d %s", rec.Code, rec.Body.String())
	}

	// Reload the config from disk (what happens on restart)
	reloaded, err := config.Load(s.configPath)
	if err != nil {
		t.Fatalf("reload config: %v", err)
	}
	if len(reloaded.Services) == 0 || reloaded.Services[0].Proxy == nil || reloaded.Services[0].Proxy.Deploy == nil {
		t.Fatal("reloaded config has no deploy config")
	}
	if reloaded.Services[0].Proxy.Deploy.VersionNext != "v9.9.9" {
		t.Errorf("version after reload = %q, want v9.9.9", reloaded.Services[0].Proxy.Deploy.VersionNext)
	}
}
