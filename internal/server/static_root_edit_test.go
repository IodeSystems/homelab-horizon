package server

import (
	"net/http"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/config"
)

// The static_root guard (config.ValidateService: absolute, no system
// directory) ran only when a service was ADDED. An edit stored whatever it
// was given, so the guard the add enforces could be undone one request later
// by turning an ordinary site into one rooted at "/" or /etc.
func TestAnEditCannotRootAStaticSiteInASystemDirectory(t *testing.T) {
	s := newTestServer(t, &config.Config{
		ListenAddr: ":8080",
		Services: []config.Service{{Name: "docs", Domains: []string{"docs.example.com"},
			Proxy: &config.ProxyConfig{StaticRoot: "/var/lib/homelab-horizon/web/docs"}}},
	})
	for _, root := range []string{"/", "/etc", "/etc/ssl", "relative/path", "/var/lib/homelab-horizon"} {
		w := editService(s, `{"originalName":"docs","name":"docs","domains":["docs.example.com"],
			"proxy":{"staticRoot":"`+root+`","internalOnly":false}}`)
		if w.Code == http.StatusOK {
			t.Errorf("edit to static_root %q was accepted", root)
		}
		if got := s.cfg().Services[0].Proxy.StaticRoot; got != "/var/lib/homelab-horizon/web/docs" {
			t.Fatalf("after refusing %q the root is %q: a refused edit changed the service", root, got)
		}
	}
	w := editService(s, `{"originalName":"docs","name":"docs","domains":["docs.example.com"],
		"proxy":{"staticRoot":"/srv/docs","internalOnly":false}}`)
	if w.Code != http.StatusOK || s.cfg().Services[0].Proxy.StaticRoot != "/srv/docs" {
		t.Fatalf("an ordinary root was refused: %d %s", w.Code, w.Body)
	}
}
