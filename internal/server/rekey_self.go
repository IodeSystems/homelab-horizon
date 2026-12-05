package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/db"
	"github.com/iodesystems/homelab-horizon/internal/wireguard"
)

// A VPN client re-keys itself, in place.
//
// The device makes a new key pair (the WireGuard app's tunnel editor, `wg
// genkey`, or the browser) and sends hz the public half through its CURRENT
// tunnel, which is how hz knows which client it is. hz stages the new key on
// the running interface with no allowed IPs: it can handshake, nothing is
// routed to it. The device switches to the new private key and reconnects;
// the staged key's first handshake proves the device holds it, and hz then
// swaps it into the client's slot (ReplacePeerKey: same name, address,
// profile, admin standing and owner) and the old key stops working. A staged
// key that never handshakes is dropped at its expiry and the old key stays, so
// a mistake cannot lock the device out.
//
// The tunnel is NOT enough to ask: whoever stole the old key holds the tunnel
// too, and could re-key the slot to a key of their own and shut the owner out.
// So staging takes a current authenticator code of the account that owns the
// client (any account's, when nobody owns it). That holds for VPN admins as
// well, whose address otherwise signs them in without MFA. Failures lock the
// client's re-key out for a while, a code is accepted once, and every staging
// and swap is logged and posted to ntfy.
//
// hz never sees a private key here. A staged key lives in memory only: a
// restart forgets it (the old key keeps working; stage again).

const (
	selfRekeyTTL         = 30 * time.Minute
	selfRekeyTick        = 2 * time.Second
	selfRekeyMaxFailures = 5
	selfRekeyLockout     = 15 * time.Minute
	selfRekeyCodeReuse   = 2 * time.Minute
)

// selfRekeyRuntime is what the loop needs from the running interface; the
// real one is *wireguard.WGConfig, tests put a fake in.
type selfRekeyRuntime interface {
	AddStagedPeer(publicKey string) error
	RemoveStagedPeer(publicKey string) error
	PeerTraffic() (map[string]wireguard.PeerTraffic, error)
}

type selfRekeyPending struct {
	name     string
	oldKey   string
	newKey   string
	address  string
	by       string
	staged   time.Time
	expires  time.Time
	onWire   bool // added to the running interface (and not since dropped by a reload)
	attempts int
}

type selfRekeyFailures struct {
	count int
	first time.Time // the first failure of this run; a run older than the lockout starts over
	until time.Time // locked until, once count reaches selfRekeyMaxFailures
}

type selfRekeyState struct {
	mu        sync.Mutex
	pending   map[string]*selfRekeyPending  // client name -> staged key
	failures  map[string]*selfRekeyFailures // client name -> failed attempts
	usedCodes map[string]time.Time          // userID|code -> when it was used
	runtime   selfRekeyRuntime              // nil: s.wg

	// genKeyPair mints the admin Rekey button's key pair; nil is
	// wireguard.GenerateKeyPair (the wg binary). Tests only.
	genKeyPair func() (string, string, error)
}

func newSelfRekeyState() *selfRekeyState {
	return &selfRekeyState{
		pending:   map[string]*selfRekeyPending{},
		failures:  map[string]*selfRekeyFailures{},
		usedCodes: map[string]time.Time{},
	}
}

func (s *Server) rekeyRuntime() selfRekeyRuntime {
	if s.selfRekey.runtime != nil {
		return s.selfRekey.runtime
	}
	return s.wg
}

// selfRekeyClient is the VPN client a request came through, by its tunnel
// address; nil when it did not come through one.
func (s *Server) selfRekeyClient(r *http.Request) *wireguard.Peer {
	if s.wg == nil {
		return nil
	}
	ip := s.getClientIP(r)
	if ip == "" || !s.isInVPNRange(ip) {
		return nil
	}
	return s.wg.GetPeerByIP(ip)
}

func peerAddress(allowedIPs string) string {
	for _, part := range strings.Split(allowedIPs, ",") {
		part = strings.TrimSpace(part)
		if strings.HasSuffix(part, "/32") {
			return strings.TrimSuffix(part, "/32")
		}
	}
	return strings.Split(strings.TrimSpace(allowedIPs), "/")[0]
}

func (p *selfRekeyPending) view() apitypes.SelfRekeyPending {
	return apitypes.SelfRekeyPending{PublicKey: p.newKey, By: p.by, ExpiresAt: p.expires.UTC().Format(time.RFC3339)}
}

// GET  /api/v1/vpn/self/rekey — which client this is, and what is staged.
// POST /api/v1/vpn/self/rekey — stage a new key (apitypes.SelfRekeyReq).
func (s *Server) handleAPISelfRekey(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		s.selfRekeyStatus(w, r)
	case http.MethodPost:
		s.selfRekeyStage(w, r)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (s *Server) peerOwnerName(r *http.Request, peer string) (string, string, error) {
	if s.users == nil {
		return "", "", nil
	}
	id, err := s.users.PeerOwner(r.Context(), peer)
	if errors.Is(err, db.ErrNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	u, err := s.users.UserByID(r.Context(), id)
	if err != nil {
		return id, "", nil
	}
	return id, u.Username, nil
}

func (s *Server) selfRekeyStatus(w http.ResponseWriter, r *http.Request) {
	peer := s.selfRekeyClient(r)
	if peer == nil {
		writeJSON(w, apitypes.SelfRekeyStatusResp{})
		return
	}
	_, owner, _ := s.peerOwnerName(r, peer.Name)
	out := apitypes.SelfRekeyStatusResp{Name: peer.Name, Address: peerAddress(peer.AllowedIPs), PublicKey: peer.PublicKey, Owner: owner}
	s.selfRekey.mu.Lock()
	if p := s.selfRekey.pending[peer.Name]; p != nil {
		v := p.view()
		out.Pending = &v
	}
	s.selfRekey.mu.Unlock()
	writeJSON(w, out)
}

// selfRekeyDenied is the one answer for a wrong username, owner or code, so
// the response does not say which part was wrong.
const selfRekeyDenied = "That username and code do not authorize re-keying this device."

func (s *Server) selfRekeyStage(w http.ResponseWriter, r *http.Request) {
	peer := s.selfRekeyClient(r)
	if peer == nil {
		writeJSONError(w, http.StatusForbidden, "Open this page through the VPN connection you want to re-key: hz knows the device by the tunnel it comes through.")
		return
	}
	if s.cfg().GetPeerProfile(peer.Name) == config.ProfileUpstream {
		writeJSONError(w, http.StatusForbidden, "An upstream client cannot re-key itself here.")
		return
	}
	if s.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, errNoIdentityStore.Error())
		return
	}
	var req apitypes.SelfRekeyReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "Invalid JSON")
		return
	}
	pub := strings.TrimSpace(req.PublicKey)
	code := strings.TrimSpace(req.Code)
	now := time.Now()

	st := s.selfRekey
	st.mu.Lock()
	defer st.mu.Unlock()

	if f := st.failures[peer.Name]; f != nil && now.Before(f.until) {
		mins := int(time.Until(f.until).Minutes()) + 1
		writeJSONError(w, http.StatusTooManyRequests, fmt.Sprintf("Too many failed attempts for this device. Try again in %d minute(s).", mins))
		return
	}
	// The device's own mistakes come before the code is checked, so a typo in
	// the key does not count against it.
	if !wireguard.ValidatePublicKey(pub) {
		writeJSONError(w, http.StatusBadRequest, "That is not a WireGuard public key (44 characters of base64). Paste the PUBLIC key, never the private one.")
		return
	}
	if pub == peer.PublicKey {
		writeJSONError(w, http.StatusBadRequest, "That is this device's current key. Generate a new one.")
		return
	}
	if s.wg.GetPeerByPublicKey(pub) != nil {
		writeJSONError(w, http.StatusConflict, "That key is already a VPN client here. Generate a new one.")
		return
	}
	for name, p := range st.pending {
		if p.newKey == pub && name != peer.Name {
			writeJSONError(w, http.StatusConflict, "That key is already staged for another device. Generate a new one.")
			return
		}
	}
	if code == "" || strings.TrimSpace(req.Username) == "" {
		writeJSONError(w, http.StatusBadRequest, "Your username and a current code from your authenticator app are required.")
		return
	}

	user, ok := s.selfRekeyAuthorize(r, peer.Name, req.Username, code, now)
	if !ok {
		f := st.failures[peer.Name]
		if f == nil || (now.After(f.until) && now.Sub(f.first) > selfRekeyLockout) || (!f.until.IsZero() && now.After(f.until)) {
			f = &selfRekeyFailures{first: now}
			st.failures[peer.Name] = f
		}
		f.count++
		if f.count >= selfRekeyMaxFailures {
			f.until = now.Add(selfRekeyLockout)
			s.notifyNtfy("VPN re-key locked: "+peer.Name,
				fmt.Sprintf("%d failed re-key attempts through %s (%s); re-key is locked for %s. If this was not you, the device's key may be in someone else's hands: delete the client.",
					f.count, peer.Name, peerAddress(peer.AllowedIPs), selfRekeyLockout), "warning", "high")
		}
		slog.Warn("vpn self re-key refused", "peer", peer.Name, "username", db.NormalizeUsername(req.Username), "ip", s.getClientIP(r), "failures", f.count)
		writeJSONError(w, http.StatusUnauthorized, selfRekeyDenied)
		return
	}
	delete(st.failures, peer.Name)
	st.usedCodes[user.ID+"|"+code] = now

	p, err := s.stageRekeyLocked(peer, pub, user.Username, now)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	profile := s.cfg().GetPeerProfile(peer.Name)
	if profile == "" {
		profile = config.ProfileLanAccess
	}
	writeJSON(w, apitypes.SelfRekeyResp{
		OK: true, Name: peer.Name, Address: p.address, Pending: p.view(),
		Config: s.generateClientConfig(apitypes.InvitePrivateKeyPlaceholder, p.address, profile),
	})
}

// stageRekeyLocked puts pub on the interface as peer's staged key, replacing
// any key staged for it before. Called with s.selfRekey.mu held; used by the
// self re-key and by the admin Rekey button.
func (s *Server) stageRekeyLocked(peer *wireguard.Peer, pub, by string, now time.Time) (*selfRekeyPending, error) {
	st := s.selfRekey
	if old := st.pending[peer.Name]; old != nil && old.onWire {
		if err := s.rekeyRuntime().RemoveStagedPeer(old.newKey); err != nil {
			slog.Warn("vpn re-key: could not remove the earlier staged key", "peer", peer.Name, "err", err)
		}
	}
	delete(st.pending, peer.Name)
	p := &selfRekeyPending{
		name: peer.Name, oldKey: peer.PublicKey, newKey: pub, address: peerAddress(peer.AllowedIPs),
		by: by, staged: now, expires: now.Add(selfRekeyTTL),
	}
	if err := s.rekeyRuntime().AddStagedPeer(pub); err != nil {
		return nil, fmt.Errorf("could not stage the key on the VPN interface: %w", err)
	}
	p.onWire = true
	st.pending[peer.Name] = p

	slog.Info("vpn re-key staged", "peer", peer.Name, "by", by, "new_key", shortKey(pub), "expires", p.expires.UTC().Format(time.RFC3339))
	s.notifyNtfy("VPN re-key staged: "+peer.Name,
		fmt.Sprintf("%s staged a new key (%s…) for %s. It replaces the current key on its first connection, or is dropped at %s.",
			by, shortKey(pub), peer.Name, p.expires.UTC().Format(time.RFC3339)), "key", "default")
	return p, nil
}

// selfRekeyAuthorize checks the account: enabled, owner of the client (or the
// client has no owner), an authenticator enrolled, and the code current and
// not used before. Called with s.selfRekey.mu held.
func (s *Server) selfRekeyAuthorize(r *http.Request, peerName, username, code string, now time.Time) (*db.User, bool) {
	user, err := s.users.UserByUsername(r.Context(), username)
	if err != nil || !user.Enabled() {
		return nil, false
	}
	ownerID, _, err := s.peerOwnerName(r, peerName)
	if err != nil || (ownerID != "" && ownerID != user.ID) {
		return nil, false
	}
	secret, err := s.users.TOTPSecret(r.Context(), user.ID)
	if err != nil {
		return nil, false
	}
	for k, at := range s.selfRekey.usedCodes {
		if now.Sub(at) > selfRekeyCodeReuse {
			delete(s.selfRekey.usedCodes, k)
		}
	}
	if _, used := s.selfRekey.usedCodes[user.ID+"|"+code]; used {
		return nil, false
	}
	if !totp.Validate(code, secret) {
		return nil, false
	}
	return user, true
}

// runSelfRekeyLoop swaps a staged key in on its first handshake and drops the
// expired ones. Cheap when nothing is staged: no `wg` call at all.
func (s *Server) runSelfRekeyLoop() {
	t := time.NewTicker(selfRekeyTick)
	defer t.Stop()
	for range t.C {
		s.selfRekeyOnce(time.Now())
	}
}

func (s *Server) selfRekeyOnce(now time.Time) {
	st := s.selfRekey
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.pending) == 0 {
		return
	}
	rt := s.rekeyRuntime()
	traffic, err := rt.PeerTraffic()
	if err != nil {
		slog.Warn("vpn self re-key: could not read the interface", "err", err)
		return
	}
	for name, p := range st.pending {
		t, present := traffic[p.newKey]
		if present && !t.LatestHandshake.IsZero() {
			s.selfRekeyCommit(p)
			delete(st.pending, name)
			continue
		}
		if now.After(p.expires) {
			if present {
				if err := rt.RemoveStagedPeer(p.newKey); err != nil {
					slog.Warn("vpn self re-key: could not remove an expired staged key", "peer", name, "err", err)
				}
			}
			delete(st.pending, name)
			slog.Info("vpn self re-key expired; the current key stays", "peer", name, "new_key", shortKey(p.newKey))
			continue
		}
		// A reload (wg syncconf from the file) drops a staged key; put it back.
		if !present {
			if err := rt.AddStagedPeer(p.newKey); err != nil {
				p.attempts++
				slog.Warn("vpn self re-key: could not restage", "peer", name, "err", err, "attempts", p.attempts)
			}
		}
	}
}

// selfRekeyCommit moves the client's slot to the staged key. Called with
// s.selfRekey.mu held, after the staged key's first handshake.
func (s *Server) selfRekeyCommit(p *selfRekeyPending) {
	cur := s.wg.GetPeerByPublicKey(p.oldKey)
	if cur == nil || cur.Name != p.name {
		// Deleted, renamed or re-keyed by an admin meanwhile: that wins.
		_ = s.rekeyRuntime().RemoveStagedPeer(p.newKey)
		slog.Warn("vpn self re-key abandoned: the client changed since it was staged", "peer", p.name)
		return
	}
	if err := s.wg.ReplacePeerKey(p.oldKey, p.newKey); err != nil {
		slog.Error("vpn self re-key: could not write the new key", "peer", p.name, "err", err)
		return
	}
	wgPeers := s.snapshotWGPeers()
	if err := s.updateConfig(func(cfg *config.Config) { cfg.WGPeers = wgPeers }); err != nil {
		slog.Warn("vpn self re-key: updateConfig", "err", err)
	}
	s.applyPeerChange()

	// A share link for this client carries the key just retired.
	s.configSharesMu.Lock()
	for t, share := range s.configShares {
		if share.PeerName == p.name {
			delete(s.configShares, t)
		}
	}
	s.configSharesMu.Unlock()

	slog.Info("vpn self re-key done; the old key no longer works", "peer", p.name, "by", p.by, "old_key", shortKey(p.oldKey), "new_key", shortKey(p.newKey))
	s.notifyNtfy("VPN re-keyed: "+p.name,
		fmt.Sprintf("%s now uses key %s… (staged by %s). The old key %s… no longer connects.", p.name, shortKey(p.newKey), p.by, shortKey(p.oldKey)),
		"key", "default")
}
