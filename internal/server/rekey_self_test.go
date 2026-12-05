package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/db"
	"github.com/iodesystems/homelab-horizon/internal/wireguard"
)

// fakeRekeyWire stands in for the running interface: which keys are on it,
// and which have handshaken.
type fakeRekeyWire struct {
	on        map[string]bool
	handshake map[string]time.Time
	added     []string
	removed   []string
}

func newFakeRekeyWire() *fakeRekeyWire {
	return &fakeRekeyWire{on: map[string]bool{}, handshake: map[string]time.Time{}}
}

func (f *fakeRekeyWire) AddStagedPeer(k string) error {
	f.on[k] = true
	f.added = append(f.added, k)
	return nil
}

func (f *fakeRekeyWire) RemoveStagedPeer(k string) error {
	delete(f.on, k)
	f.removed = append(f.removed, k)
	return nil
}

func (f *fakeRekeyWire) PeerTraffic() (map[string]wireguard.PeerTraffic, error) {
	out := map[string]wireguard.PeerTraffic{}
	for k := range f.on {
		out[k] = wireguard.PeerTraffic{LatestHandshake: f.handshake[k]}
	}
	return out, nil
}

func testWGKey(b byte) string {
	return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32))
}

var (
	laptopOldKey = testWGKey(1)
	laptopNewKey = testWGKey(2)
	phoneKey     = testWGKey(3)
)

const laptopIP = "10.101.0.3"

type rekeyFixture struct {
	s      *Server
	wgPath string
	wire   *fakeRekeyWire
	carl   *db.User
	secret string
}

// rekeyServer: carl (authenticator enrolled) owns carl-laptop at 10.101.0.3;
// carl-phone at 10.101.0.4 has no owner.
func rekeyServer(t *testing.T) *rekeyFixture {
	t.Helper()
	s, wgPath := inviteServer(t)
	ctx := context.Background()
	if err := s.wg.AddPeer("carl-laptop", laptopOldKey, laptopIP+"/32"); err != nil {
		t.Fatal(err)
	}
	if err := s.wg.AddPeer("carl-phone", phoneKey, "10.101.0.4/32"); err != nil {
		t.Fatal(err)
	}
	carl, err := s.users.UserByUsername(ctx, "carl")
	if err != nil {
		t.Fatal(err)
	}
	key, err := totp.Generate(totp.GenerateOpts{Issuer: "hz-test", AccountName: "carl"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.users.AddCredential(ctx, carl.ID, db.KindTOTP, key.Secret(), "", "test"); err != nil {
		t.Fatal(err)
	}
	if err := s.users.SetPeerOwner(ctx, "carl-laptop", carl.ID); err != nil {
		t.Fatal(err)
	}
	wire := newFakeRekeyWire()
	s.selfRekey.runtime = wire
	return &rekeyFixture{s: s, wgPath: wgPath, wire: wire, carl: carl, secret: key.Secret()}
}

func (f *rekeyFixture) code(t *testing.T, at time.Time) string {
	t.Helper()
	c, err := totp.GenerateCode(f.secret, at)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// selfRekeyRequest is a request arriving through the tunnel of the client at ip.
func selfRekeyRequest(s *Server, ip, method string, body any) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	} else {
		rd = bytes.NewReader(nil)
	}
	r := httptest.NewRequest(method, "/api/v1/vpn/self/rekey", rd)
	r.RemoteAddr = ip + ":40000"
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	return w
}

// TestSelfRekeySwapsOnFirstHandshake: staging leaves the old key in place and
// puts the new one on the wire with no address; the swap happens only once the
// new key handshakes, and keeps the client's name, address and owner.
func TestSelfRekeySwapsOnFirstHandshake(t *testing.T) {
	f := rekeyServer(t)
	s := f.s

	w := selfRekeyRequest(s, laptopIP, http.MethodGet, nil)
	var st apitypes.SelfRekeyStatusResp
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &st) != nil || st.Name != "carl-laptop" || st.Owner != "carl" || st.Pending != nil {
		t.Fatalf("status: %d %s", w.Code, w.Body.String())
	}

	w = selfRekeyRequest(s, laptopIP, http.MethodPost, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "Carl", Code: f.code(t, time.Now())})
	var out apitypes.SelfRekeyResp
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("stage: %d %s", w.Code, w.Body.String())
	}
	if out.Name != "carl-laptop" || out.Address != laptopIP || out.Pending.PublicKey != laptopNewKey || out.Pending.By != "carl" {
		t.Fatalf("stage answer: %+v", out)
	}
	if !strings.Contains(out.Config, apitypes.InvitePrivateKeyPlaceholder) || !strings.Contains(out.Config, laptopIP) {
		t.Fatalf("config has no placeholder or address:\n%s", out.Config)
	}
	if !f.wire.on[laptopNewKey] {
		t.Fatal("the new key is not staged on the interface")
	}
	if p := s.wg.GetPeerByPublicKey(laptopOldKey); p == nil || p.Name != "carl-laptop" {
		t.Fatal("staging changed the configured key; the old key must keep working until the new one connects")
	}

	// No handshake yet: nothing moves.
	s.selfRekeyOnce(time.Now())
	if s.wg.GetPeerByPublicKey(laptopNewKey) != nil {
		t.Fatal("swapped before the new key handshook")
	}

	f.wire.handshake[laptopNewKey] = time.Now()
	s.selfRekeyOnce(time.Now())

	if s.wg.GetPeerByPublicKey(laptopOldKey) != nil {
		t.Fatal("the old key is still a client after the swap")
	}
	p := s.wg.GetPeerByPublicKey(laptopNewKey)
	if p == nil || p.Name != "carl-laptop" || p.AllowedIPs != laptopIP+"/32" {
		t.Fatalf("after the swap: %+v, want carl-laptop at %s/32", p, laptopIP)
	}
	conf, _ := os.ReadFile(f.wgPath)
	if strings.Contains(string(conf), laptopOldKey) || !strings.Contains(string(conf), laptopNewKey) {
		t.Fatalf("wg0.conf after the swap:\n%s", conf)
	}
	found := false
	for _, wp := range s.cfg().WGPeers {
		if wp.Name == "carl-laptop" {
			found = wp.PublicKey == laptopNewKey
		}
	}
	if !found {
		t.Fatalf("config WGPeers not updated: %+v", s.cfg().WGPeers)
	}
	if owner, err := s.users.PeerOwner(context.Background(), "carl-laptop"); err != nil || owner != f.carl.ID {
		t.Fatalf("owner after the swap = %q, %v", owner, err)
	}
	if len(s.selfRekey.pending) != 0 {
		t.Fatal("still pending after the swap")
	}
}

// TestSelfRekeyRefusals: the tunnel alone is not enough, and the device's own
// mistakes are told apart from a failed authorization.
func TestSelfRekeyRefusals(t *testing.T) {
	f := rekeyServer(t)
	s := f.s
	now := time.Now()
	good := func(pub string) apitypes.SelfRekeyReq {
		return apitypes.SelfRekeyReq{PublicKey: pub, Username: "carl", Code: f.code(t, now)}
	}

	cases := []struct {
		name string
		ip   string
		req  apitypes.SelfRekeyReq
		want int
	}{
		{"not through the VPN", "192.0.2.10", good(laptopNewKey), http.StatusForbidden},
		{"an address with no client", "10.101.0.77", good(laptopNewKey), http.StatusForbidden},
		{"not a key", laptopIP, good("not-a-key"), http.StatusBadRequest},
		{"the current key", laptopIP, good(laptopOldKey), http.StatusBadRequest},
		{"another client's key", laptopIP, good(phoneKey), http.StatusConflict},
		{"no code", laptopIP, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "carl"}, http.StatusBadRequest},
		{"wrong code", laptopIP, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "carl", Code: "000000"}, http.StatusUnauthorized},
		{"no such account", laptopIP, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "mallory", Code: f.code(t, now)}, http.StatusUnauthorized},
	}
	for _, c := range cases {
		w := selfRekeyRequest(s, c.ip, http.MethodPost, c.req)
		if w.Code != c.want {
			t.Errorf("%s: %d %s, want %d", c.name, w.Code, w.Body.String(), c.want)
		}
	}
	if len(f.wire.added) != 0 || len(s.selfRekey.pending) != 0 {
		t.Fatalf("a refused request staged something: %v", f.wire.added)
	}
}

// TestSelfRekeyNeedsTheOwner: another account's valid code does not re-key a
// client somebody owns; on an unowned client any account's code does.
func TestSelfRekeyNeedsTheOwner(t *testing.T) {
	f := rekeyServer(t)
	s := f.s
	ctx := context.Background()
	dave, err := s.users.CreateUser(ctx, "dave", "", db.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	key, _ := totp.Generate(totp.GenerateOpts{Issuer: "hz-test", AccountName: "dave"})
	if _, err := s.users.AddCredential(ctx, dave.ID, db.KindTOTP, key.Secret(), "", "test"); err != nil {
		t.Fatal(err)
	}
	daveCode, _ := totp.GenerateCode(key.Secret(), time.Now())

	w := selfRekeyRequest(s, laptopIP, http.MethodPost, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "dave", Code: daveCode})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("dave re-keying carl's laptop: %d %s, want 401", w.Code, w.Body.String())
	}
	w = selfRekeyRequest(s, "10.101.0.4", http.MethodPost, apitypes.SelfRekeyReq{PublicKey: testWGKey(9), Username: "dave", Code: daveCode})
	if w.Code != http.StatusOK {
		t.Fatalf("dave re-keying the unowned phone: %d %s, want 200", w.Code, w.Body.String())
	}
}

// TestSelfRekeyCodeOnce: a code that staged a key does not stage another.
func TestSelfRekeyCodeOnce(t *testing.T) {
	f := rekeyServer(t)
	code := f.code(t, time.Now())
	if w := selfRekeyRequest(f.s, laptopIP, http.MethodPost, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "carl", Code: code}); w.Code != 200 {
		t.Fatalf("first: %d %s", w.Code, w.Body.String())
	}
	if w := selfRekeyRequest(f.s, laptopIP, http.MethodPost, apitypes.SelfRekeyReq{PublicKey: testWGKey(7), Username: "carl", Code: code}); w.Code != http.StatusUnauthorized {
		t.Fatalf("the same code again: %d %s, want 401", w.Code, w.Body.String())
	}
	if f.s.selfRekey.pending["carl-laptop"].newKey != laptopNewKey {
		t.Fatal("the replayed code replaced the staged key")
	}
}

// TestSelfRekeyLocksOut: five failures lock the client's re-key, even for the
// right code, until the lockout passes.
func TestSelfRekeyLocksOut(t *testing.T) {
	f := rekeyServer(t)
	for i := 0; i < selfRekeyMaxFailures; i++ {
		w := selfRekeyRequest(f.s, laptopIP, http.MethodPost, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "carl", Code: "000000"})
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, w.Code)
		}
	}
	w := selfRekeyRequest(f.s, laptopIP, http.MethodPost, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "carl", Code: f.code(t, time.Now())})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("right code while locked: %d %s, want 429", w.Code, w.Body.String())
	}
	// The lock is the client's: another device is not locked by it.
	w = selfRekeyRequest(f.s, "10.101.0.4", http.MethodPost, apitypes.SelfRekeyReq{PublicKey: testWGKey(8), Username: "carl", Code: f.code(t, time.Now())})
	if w.Code != http.StatusOK {
		t.Fatalf("the phone, unlocked: %d %s", w.Code, w.Body.String())
	}
}

// TestSelfRekeyExpiresAndRestages: a staged key that a reload dropped goes
// back on the wire; one that never connects is dropped at expiry and the old
// key stays.
func TestSelfRekeyExpiresAndRestages(t *testing.T) {
	f := rekeyServer(t)
	s := f.s
	if w := selfRekeyRequest(s, laptopIP, http.MethodPost, apitypes.SelfRekeyReq{PublicKey: laptopNewKey, Username: "carl", Code: f.code(t, time.Now())}); w.Code != 200 {
		t.Fatalf("stage: %d %s", w.Code, w.Body.String())
	}
	delete(f.wire.on, laptopNewKey) // wg syncconf from the file drops it
	s.selfRekeyOnce(time.Now())
	if !f.wire.on[laptopNewKey] {
		t.Fatal("a staged key dropped by a reload was not put back")
	}

	s.selfRekeyOnce(time.Now().Add(selfRekeyTTL + time.Minute))
	if f.wire.on[laptopNewKey] || len(s.selfRekey.pending) != 0 {
		t.Fatal("an expired staged key is still there")
	}
	if p := s.wg.GetPeerByPublicKey(laptopOldKey); p == nil || p.Name != "carl-laptop" {
		t.Fatal("expiry touched the configured key")
	}
}

// TestDeletingAClientTakesItsNameOffTheAdminList: vpn_admins is by name, so a
// deleted admin's name left on it made the next client given that name (an
// invite, say) an admin without anyone deciding it.
func TestDeletingAClientTakesItsNameOffTheAdminList(t *testing.T) {
	f := rekeyServer(t)
	s := f.s
	if err := s.updateConfig(func(c *config.Config) { c.VPNAdmins = []string{"carl-laptop", "carl-phone"} }); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	s.handleAPIDeletePeer(w, asAdmin(s, http.MethodPost, "/api/v1/vpn/peers/delete", `{"publicKey":"`+laptopOldKey+`"}`))
	if w.Code != http.StatusOK {
		t.Fatalf("delete: %d %s", w.Code, w.Body.String())
	}
	if got := s.cfg().VPNAdmins; len(got) != 1 || got[0] != "carl-phone" {
		t.Fatalf("vpn_admins after deleting carl-laptop = %v, want [carl-phone]", got)
	}
}

// TestAdminRekeyStagesByDefault: the admin Rekey button hands back the new
// config and stages the key; the old key keeps working until the new one
// connects. Replacing it at once cut off a phone re-keyed through its own
// tunnel before the config reached it (2026-12-04). revokeNow still does.
func TestAdminRekeyStagesByDefault(t *testing.T) {
	f := rekeyServer(t)
	s := f.s
	minted := 10
	s.selfRekey.genKeyPair = func() (string, string, error) {
		minted++
		return testWGKey(byte(minted + 100)), testWGKey(byte(minted)), nil
	}
	w := httptest.NewRecorder()
	s.handleAPIRekeyPeer(w, asAdmin(s, http.MethodPost, "/api/v1/vpn/peers/rekey", `{"publicKey":"`+laptopOldKey+`"}`))
	var out apitypes.RekeyPeerResponse
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || !out.Staged || out.ExpiresAt == "" {
		t.Fatalf("rekey: %d %s", w.Code, w.Body.String())
	}
	if p := s.wg.GetPeerByPublicKey(laptopOldKey); p == nil {
		t.Fatal("the old key stopped working before the new one connected")
	}
	pend := s.selfRekey.pending["carl-laptop"]
	if pend == nil || !f.wire.on[pend.newKey] || !strings.Contains(out.Config, laptopIP) {
		t.Fatalf("not staged: %+v", pend)
	}

	w = httptest.NewRecorder()
	s.handleAPIRekeyPeer(w, asAdmin(s, http.MethodPost, "/api/v1/vpn/peers/rekey", `{"publicKey":"`+laptopOldKey+`","revokeNow":true}`))
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Staged {
		t.Fatalf("revokeNow: %d %s", w.Code, w.Body.String())
	}
	if s.wg.GetPeerByPublicKey(laptopOldKey) != nil {
		t.Fatal("revokeNow left the old key working")
	}
	if len(s.selfRekey.pending) != 0 || f.wire.on[pend.newKey] {
		t.Fatal("revokeNow left the earlier staged key behind")
	}
}
