package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/fxamacker/cbor/v2"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/db"
)

// A software authenticator: enough of one to make go-webauthn verify real
// registrations and assertions, with the flags byte under the test's control.
// Synced passkeys (1Password, iCloud, Google) are backup-eligible (BE) and
// backed up (BS); a hardware key is neither.

const (
	flagUP = 0x01
	flagUV = 0x04
	flagBE = 0x08
	flagBS = 0x10
	flagAT = 0x40

	testAdminURL = "https://hz.test.example"
	testRPID     = "hz.test.example"
)

var b64u = base64.RawURLEncoding

type softAuthenticator struct {
	key    *ecdsa.PrivateKey
	credID []byte
	count  uint32
}

func newSoftAuthenticator(t *testing.T) *softAuthenticator {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &softAuthenticator{key: k, credID: id}
}

func (a *softAuthenticator) authData(flags byte, attested bool) []byte {
	rp := sha256.Sum256([]byte(testRPID))
	out := append([]byte{}, rp[:]...)
	out = append(out, flags)
	a.count++
	out = binary.BigEndian.AppendUint32(out, a.count)
	if attested {
		out = append(out, make([]byte, 16)...) // AAGUID
		out = binary.BigEndian.AppendUint16(out, uint16(len(a.credID)))
		out = append(out, a.credID...)
		pt, _ := a.key.PublicKey.Bytes() // 0x04 || X || Y
		x, y := pt[1:33], pt[33:65]
		cose, _ := cbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: x, -3: y})
		out = append(out, cose...)
	}
	return out
}

func challengeOf(t *testing.T, options json.RawMessage) string {
	t.Helper()
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &o); err != nil || o.PublicKey.Challenge == "" {
		t.Fatalf("no challenge in options %s: %v", options, err)
	}
	return o.PublicKey.Challenge
}

func clientData(kind, challenge string) []byte {
	b, _ := json.Marshal(map[string]string{"type": kind, "challenge": challenge, "origin": testAdminURL})
	return b
}

func (a *softAuthenticator) register(t *testing.T, options json.RawMessage, flags byte) json.RawMessage {
	t.Helper()
	cd := clientData("webauthn.create", challengeOf(t, options))
	att, _ := cbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": a.authData(flags|flagAT, true)})
	b, _ := json.Marshal(map[string]any{
		"id": b64u.EncodeToString(a.credID), "rawId": b64u.EncodeToString(a.credID), "type": "public-key",
		"response": map[string]string{"clientDataJSON": b64u.EncodeToString(cd), "attestationObject": b64u.EncodeToString(att)},
	})
	return b
}

func (a *softAuthenticator) assert(t *testing.T, options json.RawMessage, flags byte, userHandle []byte) json.RawMessage {
	t.Helper()
	cd := clientData("webauthn.get", challengeOf(t, options))
	ad := a.authData(flags, false)
	h := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), h[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(map[string]any{
		"id": b64u.EncodeToString(a.credID), "rawId": b64u.EncodeToString(a.credID), "type": "public-key",
		"response": map[string]string{
			"clientDataJSON": b64u.EncodeToString(cd), "authenticatorData": b64u.EncodeToString(ad),
			"signature": b64u.EncodeToString(sig), "userHandle": b64u.EncodeToString(userHandle),
		},
	})
	return b
}

func (f *proposalFixture) begin(t *testing.T, path string) apitypes.PasskeyBeginResponse {
	t.Helper()
	w := f.do(t, f.pat, http.MethodPost, path, map[string]string{})
	var out apitypes.PasskeyBeginResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
	}
	return out
}

func (f *proposalFixture) enrolPasskey(t *testing.T, a *softAuthenticator, flags byte) {
	t.Helper()
	b := f.begin(t, "/api/v1/account/passkey/register/begin")
	w := f.do(t, f.pat, http.MethodPost, "/api/v1/account/passkey/register/finish",
		apitypes.PasskeyFinishRequest{CeremonyID: b.CeremonyID, Credential: a.register(t, b.Options, flags)})
	if w.Code != http.StatusOK {
		t.Fatalf("enrol: %d %s", w.Code, w.Body.String())
	}
}

// testPasskey runs the account page's "test this passkey" and reports ok.
func (f *proposalFixture) testPasskey(t *testing.T, a *softAuthenticator, flags byte, userID string) bool {
	t.Helper()
	b := f.begin(t, "/api/v1/account/passkey/test/begin")
	w := f.do(t, f.pat, http.MethodPost, "/api/v1/account/passkey/test/finish",
		apitypes.PasskeyFinishRequest{CeremonyID: b.CeremonyID, Credential: a.assert(t, b.Options, flags, []byte(userID))})
	var out struct {
		OK bool `json:"ok"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code == http.StatusOK && out.OK
}

func passkeyFixture(t *testing.T) (*proposalFixture, *db.User) {
	t.Helper()
	f := proposalServer(t)
	if f.s.ceremonies == nil {
		f.s.ceremonies = newCeremonyStore()
	}
	if err := f.s.updateConfig(func(c *config.Config) { c.AdminURL = testAdminURL }); err != nil {
		t.Fatal(err)
	}
	r, _ := http.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer "+f.pat)
	r.RemoteAddr = "192.0.2.1:1234"
	u := f.s.currentUser(r)
	if u == nil {
		t.Fatal("precondition: the fixture's personal token names a user")
	}
	return f, u
}

// The failure Carl hit on hz.office: a synced passkey enrolled, then refused
// at its first use with "Backup Eligible flag inconsistency", because the
// record was stored without its flags and read back as BE=false.
func TestASyncedPasskeyWorksRightAfterEnrolment(t *testing.T) {
	f, u := passkeyFixture(t)
	synced := newSoftAuthenticator(t)
	f.enrolPasskey(t, synced, flagUP|flagUV|flagBE|flagBS)
	if !f.testPasskey(t, synced, flagUP|flagUV|flagBE|flagBS, u.ID) {
		t.Fatal("a synced (backup-eligible) passkey was refused right after enrolment")
	}
	// And a second time: the record written back after the first assertion
	// must still agree with the authenticator.
	if !f.testPasskey(t, synced, flagUP|flagUV|flagBE|flagBS, u.ID) {
		t.Fatal("a synced passkey was refused on its second use")
	}

	// A hardware key (not backup-eligible) still works, so the fix did not
	// just flip the default.
	hw := newSoftAuthenticator(t)
	f.enrolPasskey(t, hw, flagUP|flagUV)
	if !f.testPasskey(t, hw, flagUP|flagUV, u.ID) {
		t.Fatal("a hardware (not backup-eligible) passkey was refused")
	}
}

// A record stored before hz kept flags has none: unknown, not zero. Its first
// assertion supplies them, they are stored, and from then on the library's
// check applies — a later assertion whose BE disagrees is refused.
func TestAPasskeyStoredWithoutFlagsAdoptsThemOnce(t *testing.T) {
	f, u := passkeyFixture(t)
	a := newSoftAuthenticator(t)
	f.enrolPasskey(t, a, flagUP|flagUV|flagBE|flagBS)

	// Make it a pre-fix record: strip the flags from the stored blob.
	ctx := context.Background()
	stored, err := f.s.users.CredentialsFor(ctx, u.ID, db.KindPasskey)
	if err != nil || len(stored) != 1 {
		t.Fatalf("stored passkeys: %v %v", stored, err)
	}
	blob, _ := stored[0].Passkey()
	if blob.Flags == nil || *blob.Flags&flagBE == 0 {
		t.Fatalf("enrolment did not store BE: %+v", blob.Flags)
	}
	blob.Flags = nil
	raw, _ := json.Marshal(blob)
	if _, err := f.s.users.ExecContext(ctx, `UPDATE credentials SET data = ? WHERE id = ?`, string(raw), stored[0].ID); err != nil {
		t.Fatal(err)
	}

	if !f.testPasskey(t, a, flagUP|flagUV|flagBE|flagBS, u.ID) {
		t.Fatal("a passkey stored without flags was refused instead of adopting them")
	}
	stored, _ = f.s.users.CredentialsFor(ctx, u.ID, db.KindPasskey)
	blob, _ = stored[0].Passkey()
	if blob.Flags == nil || *blob.Flags&flagBE == 0 {
		t.Fatalf("the adopted flags were not stored: %+v", blob.Flags)
	}
	if f.testPasskey(t, a, flagUP|flagUV, u.ID) {
		t.Fatal("after adoption, an assertion with a different BE was accepted: adoption must happen once")
	}
}

// The VPN peer store round-trips the flags too.
func TestPeerPasskeyFlagsRoundTrip(t *testing.T) {
	a := newSoftAuthenticator(t)
	fl := uint8(flagUP | flagUV | flagBE | flagBS)
	k := config.Passkey{CredentialID: base64.StdEncoding.EncodeToString(a.credID), PublicKey: "AA==", Flags: &fl}
	c, err := passkeyToCredential(k)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Flags.BackupEligible || !c.Flags.BackupState || credentialFlagsByte(&c) != fl {
		t.Fatalf("flags lost in passkeyToCredential: %+v", c.Flags)
	}
	if back := credentialToPasskey(&c, "x"); back.Flags == nil || *back.Flags != fl {
		t.Fatalf("flags lost in credentialToPasskey: %v", back.Flags)
	}
}
