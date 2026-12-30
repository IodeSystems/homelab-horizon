package server

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
)

// httptest requests come from 192.0.2.1, which is not a trusted proxy, so the
// lock sees that address.
const (
	lockInside  = "192.0.2.0/24"
	lockOutside = "10.99.0.0/16"
)

func (f *proposalFixture) lockAdminToken(t *testing.T, nets ...string) {
	t.Helper()
	if err := f.s.updateConfig(func(c *config.Config) { c.AdminTokenNets = nets }); err != nil {
		t.Fatal(err)
	}
}

// sendAs sends a request with the shared token used the way each path takes
// it, and reports the status.
func (f *proposalFixture) sendAs(t *testing.T, method, path string, set func(*http.Request)) int {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader("{}"))
	r.Header.Set("Content-Type", "application/json")
	set(r)
	w := httptest.NewRecorder()
	f.s.handler().ServeHTTP(w, r)
	return w.Code
}

// Every way the shared token gets in is refused from outside its lock: both
// sign-ins, a session it signed BEFORE the lock was set, MCP, backup export
// and the install download. And each works again from inside, so the refusal
// is the lock and not a broken path.
func TestTheAdminTokenLockGuardsEveryWayIn(t *testing.T) {
	f := proposalServer(t)
	tok := f.s.adminTok()
	session := f.loginShared(t, tok)
	if session == nil {
		t.Fatal("precondition: login")
	}
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
	paths := []struct {
		name string
		ok   func() bool
	}{
		{"api login", func() bool { return f.loginShared(t, tok) != nil }},
		{"form login", func() bool {
			r := httptest.NewRequest(http.MethodPost, "/auth", strings.NewReader("token="+tok))
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			w := httptest.NewRecorder()
			f.s.handler().ServeHTTP(w, r)
			return w.Code == http.StatusSeeOther && strings.HasPrefix(w.Header().Get("Location"), "/app/")
		}},
		{"session signed before the lock", func() bool { return f.adminWith(t, session) == http.StatusOK }},
		{"mcp", func() bool {
			return f.sendAs(t, http.MethodPost, "/mcp", bearer) != http.StatusUnauthorized
		}},
		{"backup export", func() bool {
			return f.sendAs(t, http.MethodGet, "/admin/backup/export", bearer) == http.StatusOK
		}},
		{"install grant", func() bool {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Header.Set("Authorization", "Bearer "+tok)
			return f.s.requireInstallGrant(httptest.NewRecorder(), r)
		}},
	}
	for _, p := range paths {
		if !p.ok() {
			t.Fatalf("precondition: %s works with no lock", p.name)
		}
	}

	f.lockAdminToken(t, lockOutside)
	for _, p := range paths {
		if p.ok() {
			t.Errorf("%s: the shared token got in from outside its lock", p.name)
		}
	}

	f.lockAdminToken(t, lockOutside, lockInside)
	for _, p := range paths {
		if !p.ok() {
			t.Errorf("%s: refused from inside the lock", p.name)
		}
	}
}

// A lock that cannot be read refuses the token; it never reads as "no lock".
func TestAnUnreadableAdminTokenLockRefuses(t *testing.T) {
	f := proposalServer(t)
	f.lockAdminToken(t, "not-a-network")
	if f.loginShared(t, f.s.adminTok()) != nil {
		t.Fatal("an unreadable lock let the token sign in")
	}
	w := f.do(t, f.pat, http.MethodGet, apitypes.AdminTokenNetsPath, nil)
	var out apitypes.AdminTokenNetsResp
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != http.StatusOK || out.Error == "" || out.SelfRotate {
		t.Fatalf("the lock's state should say it is unreadable: %d %+v", w.Code, out)
	}
}

// From inside its lock the token rotates itself, with no code; with no lock,
// or from outside, it cannot.
func TestTheAdminTokenRotatesItselfOnlyFromInsideItsLock(t *testing.T) {
	f := proposalServer(t)
	old := f.s.adminTok()
	session := f.loginShared(t, old)

	if w, _ := f.rotate(t, "", session, ""); w.Code != http.StatusForbidden {
		t.Fatalf("no lock: the token rotated itself (%d)", w.Code)
	}

	f.lockAdminToken(t, lockOutside)
	if w, _ := f.rotate(t, "", session, ""); w.Code == http.StatusOK {
		t.Fatal("outside its lock: the token rotated itself")
	}
	if f.s.adminTok() != old {
		t.Fatal("a refused self-rotation changed the token")
	}

	f.lockAdminToken(t, lockInside)
	w, out := f.rotate(t, "", session, "")
	if w.Code != http.StatusOK {
		t.Fatalf("inside its lock: %d %s", w.Code, w.Body.String())
	}
	if out.Token == "" || out.Token == old || f.s.adminTok() != out.Token {
		t.Fatalf("new token %q, live %q, old %q", out.Token, f.s.adminTok(), old)
	}
	if b, _ := os.ReadFile(f.s.configPath + ".token"); strings.TrimSpace(string(b)) != out.Token {
		t.Fatal("the self-rotated token is not the one on disk")
	}
	if f.adminWith(t, session) == http.StatusOK {
		t.Error("the session that rotated still administers on the old key")
	}
	if f.loginShared(t, out.Token) == nil {
		t.Error("the new token cannot sign in from inside the lock")
	}
	if got := f.s.cfg().AdminTokenNets; len(got) != 1 || got[0] != lockInside {
		t.Errorf("rotation changed the lock: %v", got)
	}
}

// The lock is set by a named admin with a code, never by the shared token: a
// token that could set its own lock could widen it.
func TestSettingTheAdminTokenLockNeedsAPersonAndACode(t *testing.T) {
	f := proposalServer(t)
	session := f.loginShared(t, f.s.adminTok())
	set := func(bearer string, c *http.Cookie, code string, nets ...string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(apitypes.AdminTokenNetsRequest{Nets: nets, Code: code})
		r := httptest.NewRequest(http.MethodPost, apitypes.AdminTokenNetsPath, strings.NewReader(string(raw)))
		r.Header.Set("Content-Type", "application/json")
		if bearer != "" {
			r.Header.Set("Authorization", "Bearer "+bearer)
		}
		if c != nil {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		f.s.handler().ServeHTTP(w, r)
		return w
	}
	if w := set("", session, f.code(t), "0.0.0.0/0"); w.Code != http.StatusForbidden {
		t.Errorf("the shared token set its own lock: %d", w.Code)
	}
	if w := set(f.pat, nil, "", lockInside); w.Code != http.StatusForbidden {
		t.Errorf("no code: %d", w.Code)
	}
	if w := set(f.proposer, nil, f.code(t), lockInside); w.Code != http.StatusForbidden {
		t.Errorf("a proposer set it: %d", w.Code)
	}
	if w := set(f.pat, nil, f.code(t), "10.0.0.0/33"); w.Code != http.StatusBadRequest {
		t.Errorf("a bad network: %d", w.Code)
	}
	if len(f.s.cfg().AdminTokenNets) != 0 {
		t.Fatalf("a refused request set the lock: %v", f.s.cfg().AdminTokenNets)
	}

	w := set(f.pat, nil, f.code(t), "192.0.2.77/24", "10.1.2.3")
	var out apitypes.AdminTokenNetsResp
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if w.Code != http.StatusOK || strings.Join(out.Nets, ",") != "192.0.2.0/24,10.1.2.3/32" || !out.SelfRotate {
		t.Fatalf("set: %d %+v", w.Code, out)
	}
	// Saved, so a restart keeps it.
	saved, err := config.Load(f.s.configPath)
	if err != nil || strings.Join(saved.AdminTokenNets, ",") != "192.0.2.0/24,10.1.2.3/32" {
		t.Fatalf("on disk: %v %v", saved.AdminTokenNets, err)
	}

	// A code is single-use; forget the one just spent rather than wait 30s.
	g := f.s.proposalGate()
	g.mu.Lock()
	clear(g.used)
	g.mu.Unlock()
	if w := set(f.pat, nil, f.code(t)); w.Code != http.StatusOK || len(f.s.cfg().AdminTokenNets) != 0 {
		t.Fatalf("an empty list should clear the lock: %d %v", w.Code, f.s.cfg().AdminTokenNets)
	}
}

// The structural half: the only bare adminTokenMatches calls outside the file
// that owns the lock are its definition and agentCaller's refusal. A new way
// in that compares the token directly would skip the lock, so it fails here.
func TestEveryAdminTokenUseHonoursTheLock(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	var found []string
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") || name == "admin_token_nets.go" {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok && sel.Sel.Name == "adminTokenMatches" {
					found = append(found, name+":"+fn.Name.Name)
				}
				return true
			})
		}
	}
	sort.Strings(found)
	want := []string{"agent_credential.go:agentCaller"}
	if strings.Join(found, " ") != strings.Join(want, " ") {
		t.Fatalf("adminTokenMatches is called from %v; only %v may (the rest go through adminTokenAccepts)", found, want)
	}
}
