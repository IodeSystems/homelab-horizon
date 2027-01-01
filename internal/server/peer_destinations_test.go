package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
)

// Setting a limit takes an admin, a reason, a real client, entries that parse
// and services that exist; what is stored is canonical; clearing removes it.
// The phone's limit leaves the laptop unlimited.
func TestALimitIsAnAdminDecisionWithAReason(t *testing.T) {
	s := foreverServer(t)
	cfg := *s.cfg()
	cfg.Services = []config.Service{{Name: "grafana", Domains: []string{"grafana.example.com"}}}
	s.config.Store(&cfg)
	h, p := s.handleAPIPeerDestinations, apitypes.PeerDestinationsPath

	for what, req := range map[string]apitypes.PeerDestinationsReq{
		"no reason":       {Name: "phone", Allow: []string{"hz"}},
		"unknown client":  {Name: "ghost", Allow: []string{"hz"}, Reason: "r"},
		"bad entry":       {Name: "phone", Allow: []string{"hz", "bogus"}, Reason: "r"},
		"unknown service": {Name: "phone", Allow: []string{"service:nope"}, Reason: "r"},
	} {
		if w := postForever(t, s, h, p, req, true); w.Code != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400 (%s)", what, w.Code, w.Body)
		}
	}
	if w := postForever(t, s, h, p, apitypes.PeerDestinationsReq{Name: "phone", Allow: []string{"hz"}, Reason: "r"}, false); w.Code != http.StatusUnauthorized {
		t.Errorf("no admin: status %d", w.Code)
	}
	if len(s.cfg().VPNDestinations) != 0 {
		t.Fatalf("a refused request stored a limit: %v", s.cfg().VPNDestinations)
	}

	w := postForever(t, s, h, p, apitypes.PeerDestinationsReq{Name: "phone", Allow: []string{"service:grafana", "192.168.1.7/24", "hz"}, Reason: "phone reaches little"}, true)
	if w.Code != http.StatusOK {
		t.Fatalf("set: status %d (%s)", w.Code, w.Body)
	}
	dl := s.cfg().VPNDestinations["phone"]
	if strings.Join(dl.Allow, ",") != "192.168.1.0/24,hz,service:grafana" || dl.Reason != "phone reaches little" || dl.SetBy == "" || dl.SetAt == 0 {
		t.Errorf("stored %+v", dl)
	}
	if _, ok := s.cfg().DestinationLimitFor("laptop"); ok {
		t.Errorf("the laptop was limited too")
	}

	if w := postForever(t, s, h, p, apitypes.PeerDestinationsReq{Name: "phone", Clear: true}, true); w.Code != http.StatusOK {
		t.Fatalf("clear: status %d", w.Code)
	}
	if _, ok := s.cfg().DestinationLimitFor("phone"); ok {
		t.Errorf("clear left the limit")
	}
}

// The L7 view carries each limited client's address and service entries, and
// leaves out an upstream client.
func TestTheHAProxyViewOfALimit(t *testing.T) {
	cfg := &config.Config{WGPeers: []config.WGPeer{{Name: "phone", AllowedIPs: "10.99.0.2/32"}}}
	_ = cfg.SetDestinationLimit("phone", config.DestinationLimit{Allow: []string{"service:grafana", "hz", "192.168.1.5"}, Reason: "r"})
	got := vpnLimitsFor(cfg)
	if len(got) != 1 || got[0].Source != "10.99.0.2" || strings.Join(got[0].Services, ",") != "grafana" {
		t.Errorf("L7 limits = %+v", got)
	}
	if j := mfaJailFor(cfg, nil); len(j.Limits) != 1 || j.Enabled {
		t.Errorf("MFA off: jail %+v, want limits carried and the jail off", j)
	}
}
