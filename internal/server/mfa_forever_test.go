package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/wireguard"
)

// foreverServer is a gateway with MFA on and two VPN clients, phone and laptop.
func foreverServer(t *testing.T) *Server {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wg0.conf")
	conf := "[Interface]\nPrivateKey = " + fakeWGPrivateKey + "\nAddress = 10.99.0.1/24\nListenPort = 51820\n\n" +
		"[Peer]\n# phone\nPublicKey = " + fakeWGPeerKey + "\nAllowedIPs = 10.99.0.2/32\n\n" +
		"[Peer]\n# laptop\nPublicKey = AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA=\nAllowedIPs = 10.99.0.3/32\n"
	if err := os.WriteFile(path, []byte(conf), 0o600); err != nil {
		t.Fatal(err)
	}
	s := newTestServer(t, &config.Config{VPNMFAEnabled: true, WGInterface: "wg0", WGConfigPath: path})
	s.wg = wireguard.NewConfig(path, "wg0")
	if err := s.wg.Load(); err != nil {
		t.Fatal(err)
	}
	return s
}

func postForever(t *testing.T, s *Server, h http.HandlerFunc, path string, body any, admin bool) *httptest.ResponseRecorder {
	t.Helper()
	b, _ := json.Marshal(body)
	var r *http.Request
	if admin {
		r = asAdmin(s, http.MethodPost, path, string(b))
	} else {
		r = httptest.NewRequest(http.MethodPost, path, nil)
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w
}

// An admin's session grant is time-limited and no longer than a person could
// pick: "forever" and "" are refused (with the way to a forever device named),
// and so is a duration past the longest allowed. 8h, the VPN page's Grant
// button, is accepted — the positive control that grants still work.
func TestGrantSessionIsNeverForever(t *testing.T) {
	s := foreverServer(t)
	for _, d := range []string{"forever", "", "9h", "-1h", "bogus"} {
		w := postForever(t, s, s.handleAPIMFAGrantSession, "/api/v1/mfa/grant-session", map[string]string{"name": "phone", "duration": d}, true)
		if w.Code != http.StatusBadRequest {
			t.Errorf("duration %q: status %d, want 400 (%s)", d, w.Code, w.Body)
		}
	}
	if _, ok := s.cfg().VPNMFASessions["phone"]; ok || s.cfg().IsForeverDevice("phone") {
		t.Fatalf("a refused grant wrote something: sessions %v forever %v", s.cfg().VPNMFASessions, s.cfg().VPNForeverDevices)
	}
	w := postForever(t, s, s.handleAPIMFAGrantSession, "/api/v1/mfa/grant-session", map[string]string{"name": "phone", "duration": "8h"}, true)
	if w.Code != http.StatusOK {
		t.Fatalf("8h: status %d (%s)", w.Code, w.Body)
	}
	if exp := s.cfg().VPNMFASessions["phone"]; exp == 0 {
		t.Errorf("8h grant stored expiry 0")
	}
	if got := s.cfg().MFAExemption("phone"); got != config.MFAExemptSession {
		t.Errorf("after 8h grant: exemption %q", got)
	}
}

// A forever device is an admin's grant with a reason, for a client that
// exists; revoking the session ends it too (the one quick action that locks a
// device again). Not an admin: refused, nothing written.
func TestAForeverDeviceIsAnAdminGrantWithAReason(t *testing.T) {
	s := foreverServer(t)
	h := s.handleAPIMFAForever
	p := apitypes.MFAForeverPath

	if w := postForever(t, s, h, p, apitypes.MFAForeverReq{Name: "phone", On: true, Reason: "r"}, false); w.Code != http.StatusUnauthorized {
		t.Errorf("no admin: status %d", w.Code)
	}
	if w := postForever(t, s, h, p, apitypes.MFAForeverReq{Name: "phone", On: true}, true); w.Code != http.StatusBadRequest {
		t.Errorf("no reason: status %d", w.Code)
	}
	if w := postForever(t, s, h, p, apitypes.MFAForeverReq{Name: "ghost", On: true, Reason: "r"}, true); w.Code != http.StatusBadRequest {
		t.Errorf("unknown client: status %d", w.Code)
	}
	if s.cfg().IsForeverDevice("phone") || s.cfg().IsForeverDevice("ghost") {
		t.Fatalf("a refused request wrote a grant: %v", s.cfg().VPNForeverDevices)
	}

	if w := postForever(t, s, h, p, apitypes.MFAForeverReq{Name: "phone", On: true, Reason: "the owner's phone"}, true); w.Code != http.StatusOK {
		t.Fatalf("grant: status %d (%s)", w.Code, w.Body)
	}
	fd := s.cfg().VPNForeverDevices["phone"]
	if fd.Reason != "the owner's phone" || fd.SetBy == "" || fd.SetAt == 0 {
		t.Errorf("grant record = %+v", fd)
	}
	if got := s.cfg().MFAExemption("phone"); got != config.MFAExemptForever {
		t.Errorf("exemption %q, want forever", got)
	}
	if s.cfg().MFAExemption("laptop") != "" {
		t.Errorf("the laptop was unlocked too")
	}
	exempt, _ := mfaExemptReport(s.cfg(), []string{"phone", "laptop"})
	if len(exempt) != 1 || exempt[0].Why != config.MFAExemptForever || exempt[0].Reason != "the owner's phone" {
		t.Errorf("report = %+v", exempt)
	}

	if w := postForever(t, s, s.handleAPIMFARevokeSession, "/api/v1/mfa/revoke-session", map[string]string{"name": "phone"}, true); w.Code != http.StatusOK {
		t.Fatalf("revoke: status %d", w.Code)
	}
	if s.cfg().IsForeverDevice("phone") || !s.cfg().IsPeerMFAJailed("phone") {
		t.Errorf("revoke left the phone unlocked: %v", s.cfg().VPNForeverDevices)
	}

	// Clearing through the endpoint works as well.
	postForever(t, s, h, p, apitypes.MFAForeverReq{Name: "phone", On: true, Reason: "r"}, true)
	if w := postForever(t, s, h, p, apitypes.MFAForeverReq{Name: "phone", On: false}, true); w.Code != http.StatusOK || s.cfg().IsForeverDevice("phone") {
		t.Errorf("clear: status %d, forever %v", w.Code, s.cfg().VPNForeverDevices)
	}
}
