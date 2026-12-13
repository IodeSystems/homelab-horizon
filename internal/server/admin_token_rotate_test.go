package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
)

// loginShared signs in with the shared admin token and returns the session
// cookie it is given, or nil.
func (f *proposalFixture) loginShared(t *testing.T, tok string) *http.Cookie {
	t.Helper()
	w := f.do(t, "", http.MethodPost, "/api/v1/auth/login", map[string]string{"token": tok})
	for _, c := range w.Result().Cookies() {
		if c.Name == "session" && c.Value != "" {
			return c
		}
	}
	return nil
}

// asAdminCheck: a request only an admin may make, carrying a cookie.
func (f *proposalFixture) adminWith(t *testing.T, c *http.Cookie) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, apitypes.ProposerTokensPath, nil)
	r.AddCookie(c)
	w := httptest.NewRecorder()
	f.s.handler().ServeHTTP(w, r)
	return w.Code
}

func (f *proposalFixture) rotate(t *testing.T, bearer string, cookie *http.Cookie, code string) (*httptest.ResponseRecorder, apitypes.AdminTokenRotateResp) {
	t.Helper()
	raw, _ := json.Marshal(apitypes.AdminTokenRotateRequest{Code: code})
	r := httptest.NewRequest(http.MethodPost, apitypes.AdminTokenRotatePath, strings.NewReader(string(raw)))
	r.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	f.s.handler().ServeHTTP(w, r)
	var out apitypes.AdminTokenRotateResp
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w, out
}

// The case rotation exists for is a token someone else may hold, so the token
// cannot rotate itself (it would lock its owner out), and neither can a
// person without a current code.
func TestAdminTokenRotationNeedsAPersonAndACode(t *testing.T) {
	f := proposalServer(t)
	old := f.s.adminTok()
	shared := f.loginShared(t, old)
	if shared == nil || f.adminWith(t, shared) != http.StatusOK {
		t.Fatal("precondition: the shared token signs in and administers")
	}
	if w, _ := f.rotate(t, "", shared, f.code(t)); w.Code != http.StatusForbidden {
		t.Errorf("the shared token rotated itself: %d %s", w.Code, w.Body.String())
	}
	if w, _ := f.rotate(t, f.pat, nil, ""); w.Code != http.StatusForbidden {
		t.Errorf("no code: %d", w.Code)
	}
	if w, _ := f.rotate(t, f.pat, nil, "000000"); w.Code != http.StatusForbidden {
		t.Errorf("wrong code: %d", w.Code)
	}
	if w, _ := f.rotate(t, f.proposer, nil, f.code(t)); w.Code != http.StatusForbidden {
		t.Errorf("a proposer token rotated it: %d", w.Code)
	}
	if f.s.adminTok() != old {
		t.Fatal("a refused rotation changed the token")
	}

	w, out := f.rotate(t, f.pat, nil, f.code(t))
	if w.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", w.Code, w.Body.String())
	}
	if out.Token == "" || out.Token == old || len(out.Token) != 64 || f.s.adminTok() != out.Token {
		t.Fatalf("new token: %q (old %q, live %q)", out.Token, old, f.s.adminTok())
	}
	// On disk, so a restart keeps it; 0600, because the file IS the credential.
	file := f.s.configPath + ".token"
	b, err := os.ReadFile(file)
	if err != nil || strings.TrimSpace(string(b)) != out.Token || out.TokenFile != file {
		t.Fatalf("token file %s: %q %v (resp says %s)", file, b, err, out.TokenFile)
	}
	if st, _ := os.Stat(file); st.Mode().Perm() != 0o600 {
		t.Errorf("token file mode %v", st.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(file), ".*token.*")); len(left) != 0 {
		t.Errorf("the atomic write left temp files: %v", left)
	}
}

// Rotation retires everything the old token was: a sign-in with it, the
// sessions it minted (their signed value never expires on its own), and
// nothing a person holds.
func TestRotatedTokenRetiresTheOld(t *testing.T) {
	f := proposalServer(t)
	old := f.s.adminTok()
	session := f.loginShared(t, old)
	if session == nil {
		t.Fatal("precondition: login")
	}
	w, out := f.rotate(t, f.pat, nil, f.code(t))
	if w.Code != http.StatusOK {
		t.Fatalf("rotate: %d %s", w.Code, w.Body.String())
	}
	if code := f.adminWith(t, session); code == http.StatusOK {
		t.Error("a session minted by the old token still administers")
	}
	if f.loginShared(t, old) != nil {
		t.Error("the old token still signs in")
	}
	fresh := f.loginShared(t, out.Token)
	if fresh == nil || f.adminWith(t, fresh) != http.StatusOK {
		t.Error("the new token does not sign in")
	}
	// A person's own credentials are not derived from the shared token.
	if w := f.do(t, f.pat, http.MethodGet, apitypes.ProposerTokensPath, nil); w.Code != http.StatusOK {
		t.Errorf("carl's personal token stopped working: %d", w.Code)
	}
}

// Every read of the shared token goes through adminTok(), and every
// comparison through adminTokenMatches: a raw field read races a rotation,
// and a hand-rolled compare is where "==" (not constant time) crept in twice.
func TestAdminTokenHasOneReaderAndOneComparison(t *testing.T) {
	raw := regexp.MustCompile(`\bs\.adminToken\b`)
	cmp := regexp.MustCompile(`(==|!=)\s*s\.adminTok\(\)|s\.adminTok\(\)\s*(==|!=)\s*[a-z]|ConstantTimeCompare\([^)]*adminTok`)
	files, _ := filepath.Glob("*.go")
	checked := 0
	for _, p := range files {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for i, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			if p != "admin_token_rotate.go" && raw.MatchString(line) {
				t.Errorf("%s:%d reads the field directly: %s", p, i+1, strings.TrimSpace(line))
			}
			if p != "admin_token_rotate.go" && cmp.MatchString(line) {
				t.Errorf("%s:%d compares the token by hand: %s", p, i+1, strings.TrimSpace(line))
			}
		}
	}
	if checked < 50 {
		t.Fatalf("scanned %d files: the glob is not looking at the package", checked)
	}
}

// The admin's roll of a service token, and the same through a proposal: the
// case of dun-beta (2026-12-13), whose token an agent had seen and so should
// not be the one to authenticate with it.
func TestAServiceTokenRotatesWithoutTheTokenAndOnlyTheApproverSeesIt(t *testing.T) {
	f := proposalServer(t)
	tokenOf := func(name string) string {
		for _, s := range f.s.cfg().Services {
			if s.Name == name {
				return s.Token
			}
		}
		return ""
	}
	f.s.cfg().Services[0].Token = "old-sprink-token"

	body := apitypes.ServiceTokenRotateRequest{Name: "sprink"}
	if w := f.do(t, f.proposer, http.MethodPost, apitypes.ServiceTokenRotatePath, body); w.Code != http.StatusUnauthorized {
		t.Errorf("a proposer rotated directly: %d", w.Code)
	}
	if w := f.do(t, "old-sprink-token", http.MethodPost, apitypes.ServiceTokenRotatePath, body); w.Code != http.StatusUnauthorized {
		t.Errorf("the service token used the admin path: %d", w.Code)
	}
	if w := f.do(t, f.pat, http.MethodPost, apitypes.ServiceTokenRotatePath, apitypes.ServiceTokenRotateRequest{Name: "nope"}); w.Code != http.StatusNotFound {
		t.Errorf("an unknown service: %d", w.Code)
	}
	w := f.do(t, f.pat, http.MethodPost, apitypes.ServiceTokenRotatePath, body)
	var got apitypes.TokenRollResponse
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if w.Code != http.StatusOK || got.Token == "" || got.Token == "old-sprink-token" || tokenOf("sprink") != got.Token {
		t.Fatalf("admin rotate: %d %s (stored %q)", w.Code, w.Body.String(), tokenOf("sprink"))
	}
	if f.s.findServiceByToken("old-sprink-token") >= 0 {
		t.Error("the old token still names the service")
	}

	// Through a proposal: approved with a code, applied, and the proposer
	// reads that it worked, never what the new token is.
	before := tokenOf("sprink")
	raw, _ := json.Marshal(body)
	p := f.propose(t, apitypes.ProposalOp{Method: http.MethodPost, Path: apitypes.ServiceTokenRotatePath, Body: raw})
	if w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+p.ID+"/approve", apitypes.ProposalApproveRequest{Code: f.code(t)}); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	after := tokenOf("sprink")
	if after == "" || after == before {
		t.Fatal("the approved rotation did not rotate")
	}
	r := f.do(t, f.proposer, http.MethodGet, apitypes.ProposalsPath+"/"+p.ID, nil)
	if strings.Contains(r.Body.String(), after) || !strings.Contains(r.Body.String(), `"status":200`) {
		t.Errorf("the proposer's read: %s", r.Body.String())
	}
}
