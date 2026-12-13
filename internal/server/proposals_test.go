package server

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/db"
)

type proposalFixture struct {
	s        *Server
	carl     *db.User
	secret   string
	pat      string // carl's personal token, no MFA flag
	proposer string // a proposer token
}

func proposalServer(t *testing.T) *proposalFixture {
	t.Helper()
	s := forwardEditServer(t)
	s.cfg().Zones = []config.Zone{{Name: "example.com", ZoneID: "Z1"}}
	store, err := db.Open(filepath.Join(t.TempDir(), "hz.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s.users = store
	carl, secret := enrolledUser(t, s)
	ctx := context.Background()
	pat, _, err := store.CreateAPIToken(ctx, carl.ID, "phone", 0, false)
	if err != nil {
		t.Fatal(err)
	}
	prop, _, err := store.CreateProposerToken(ctx, "claude", carl.Username)
	if err != nil {
		t.Fatal(err)
	}
	return &proposalFixture{s: s, carl: carl, secret: secret, pat: pat, proposer: prop}
}

func (f *proposalFixture) do(t *testing.T, bearer, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var rd *strings.Reader
	switch b := body.(type) {
	case nil:
		rd = strings.NewReader("")
	case string:
		rd = strings.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = strings.NewReader(string(raw))
	}
	r := httptest.NewRequest(method, path, rd)
	r.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	f.s.handler().ServeHTTP(w, r)
	return w
}

func (f *proposalFixture) code(t *testing.T) string {
	t.Helper()
	c, err := totp.GenerateCode(f.secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const betaAdd = `{"name":"dun-beta","domains":["beta.example.com"],"proxy":{"backend":"192.168.1.160:7491","internalOnly":false,"healthCheck":{"path":"/healthz"},"timeouts":{"serverSeconds":75,"tunnelSeconds":3600}}}`

func (f *proposalFixture) propose(t *testing.T, ops ...apitypes.ProposalOp) apitypes.ProposalResp {
	t.Helper()
	no := false
	w := f.do(t, f.proposer, http.MethodPost, apitypes.ProposalsPath, apitypes.ProposalCreateRequest{
		Title: "beta route", Reason: "dun asked for a staging route", Ops: ops, Sync: &no,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("propose: %d %s", w.Code, w.Body.String())
	}
	var p apitypes.ProposalResp
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func addOp(body string) apitypes.ProposalOp {
	return apitypes.ProposalOp{Method: "POST", Path: "/api/v1/services/add", Body: json.RawMessage(body)}
}

func (f *proposalFixture) hasService(name string) bool {
	for _, s := range f.s.cfg().Services {
		if s.Name == name {
			return true
		}
	}
	return false
}

// The proposer token is the whole point: it must not be able to do what it
// proposes. Every endpoint a proposal may call refuses it directly, and so
// does an ordinary admin read.
func TestProposerTokenHoldsNoAuthority(t *testing.T) {
	f := proposalServer(t)
	r := httptest.NewRequest(http.MethodGet, "/api/v1/services", nil)
	r.Header.Set("Authorization", "Bearer "+f.proposer)
	if f.s.isAdmin(r) || f.s.currentUser(r) != nil {
		t.Fatal("a proposer token authenticated as an admin")
	}
	for path, methods := range proposalOps {
		for _, m := range methods {
			w := f.do(t, f.proposer, m, path, betaAdd)
			if w.Code != http.StatusUnauthorized {
				t.Errorf("%s %s with a proposer token: %d, want 401", m, path, w.Code)
			}
		}
	}
	if w := f.do(t, f.proposer, http.MethodGet, "/api/v1/services", nil); w.Code != http.StatusUnauthorized {
		t.Errorf("a proposer token read the services: %d", w.Code)
	}
	if w := f.do(t, f.proposer, http.MethodPost, apitypes.ProposerTokensPath, `{"name":"more"}`); w.Code != http.StatusUnauthorized {
		t.Errorf("a proposer token minted a proposer token: %d", w.Code)
	}
	if f.hasService("dun-beta") {
		t.Fatal("a proposer token created a service")
	}
}

func TestProposalAppliesOnlyOnApproval(t *testing.T) {
	f := proposalServer(t)
	p := f.propose(t, addOp(betaAdd))
	if p.State != db.ProposalPending || p.ProposedBy != "claude" {
		t.Fatalf("filed: %+v", p)
	}
	if f.hasService("dun-beta") {
		t.Fatal("filing a proposal changed the config")
	}
	approve := apitypes.ProposalsPath + "/" + p.ID + "/approve"

	// No code, then a wrong code: refused, still pending, still not applied.
	for _, code := range []string{"", "000000"} {
		if w := f.do(t, f.pat, http.MethodPost, approve, apitypes.ProposalApproveRequest{Code: code}); w.Code != http.StatusForbidden {
			t.Errorf("approve with code %q: %d, want 403", code, w.Code)
		}
	}
	// The proposer cannot approve its own proposal.
	if w := f.do(t, f.proposer, http.MethodPost, approve, apitypes.ProposalApproveRequest{Code: f.code(t)}); w.Code != http.StatusForbidden {
		t.Errorf("the proposer approved: %d", w.Code)
	}
	if f.hasService("dun-beta") {
		t.Fatal("applied without an approval")
	}

	w := f.do(t, f.pat, http.MethodPost, approve, apitypes.ProposalApproveRequest{Code: f.code(t)})
	if w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	var done apitypes.ProposalResp
	_ = json.Unmarshal(w.Body.Bytes(), &done)
	if done.State != db.ProposalApplied || done.DecidedBy != "carl" || len(done.Result) != 1 || done.Result[0].Status != 200 {
		t.Fatalf("approved: %+v", done)
	}
	if !f.hasService("dun-beta") {
		t.Fatal("approved but the service is not there")
	}
	for _, s := range f.s.cfg().Services {
		if s.Name == "dun-beta" && (s.Proxy == nil || s.Proxy.Timeouts == nil || s.Proxy.Timeouts.TunnelSeconds != 3600) {
			t.Errorf("the body did not arrive intact: %+v", s.Proxy)
		}
	}
	// Decided is decided.
	if w := f.do(t, f.pat, http.MethodPost, approve, apitypes.ProposalApproveRequest{Code: f.code(t)}); w.Code != http.StatusConflict {
		t.Errorf("a second approval: %d, want 409", w.Code)
	}
}

// A code approves once: a second proposal needs the next code.
func TestApprovalCodeWorksOnce(t *testing.T) {
	f := proposalServer(t)
	a := f.propose(t, addOp(betaAdd))
	b := f.propose(t, addOp(strings.NewReplacer("dun-beta", "dun-gamma", "beta.example.com", "gamma.example.com").Replace(betaAdd)))
	code := f.code(t)
	if w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+a.ID+"/approve", apitypes.ProposalApproveRequest{Code: code}); w.Code != http.StatusOK {
		t.Fatalf("first: %d %s", w.Code, w.Body.String())
	}
	w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+b.ID+"/approve", apitypes.ProposalApproveRequest{Code: code})
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "already used") {
		t.Fatalf("reused code: %d %s", w.Code, w.Body.String())
	}
	if f.hasService("dun-gamma") {
		t.Fatal("a reused code applied a proposal")
	}
	// The next code does work: the refusal was the reuse, not the proposal.
	f.s.proposalGate().used = map[string]time.Time{}
	if w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+b.ID+"/approve", apitypes.ProposalApproveRequest{Code: f.code(t)}); w.Code != http.StatusOK || !f.hasService("dun-gamma") {
		t.Fatalf("a fresh code: %d %s", w.Code, w.Body.String())
	}
}

// The shared admin token is not a person: it can see proposals but not decide them.
func TestSharedAdminTokenCannotDecide(t *testing.T) {
	f := proposalServer(t)
	p := f.propose(t, addOp(betaAdd))
	for _, action := range []string{"approve", "reject"} {
		r := asAdmin(f.s, http.MethodPost, apitypes.ProposalsPath+"/"+p.ID+"/"+action, `{"code":"`+f.code(t)+`"}`)
		w := httptest.NewRecorder()
		f.s.handler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Errorf("%s with the shared admin session: %d, want 403", action, w.Code)
		}
	}
	r := asAdmin(f.s, http.MethodGet, apitypes.ProposalsPath, "")
	w := httptest.NewRecorder()
	f.s.handler().ServeHTTP(w, r)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), p.ID) {
		t.Errorf("the shared admin session could not list proposals: %d", w.Code)
	}
}

func TestProposalRefusesUnlistedOps(t *testing.T) {
	f := proposalServer(t)
	for _, op := range []apitypes.ProposalOp{
		{Method: "POST", Path: "/api/v1/services/delete", Body: json.RawMessage(`{"name":"sprink"}`)},
		{Method: "GET", Path: "/api/v1/services/add"},
		{Method: "POST", Path: "/api/v1/services/add?x=1", Body: json.RawMessage(betaAdd)},
		{Method: "POST", Path: apitypes.ProposerTokensPath, Body: json.RawMessage(`{"name":"x"}`)},
		{Method: "POST", Path: "/api/v1/proposals/x/approve", Body: json.RawMessage(`{}`)},
	} {
		w := f.do(t, f.proposer, http.MethodPost, apitypes.ProposalsPath, apitypes.ProposalCreateRequest{
			Title: "t", Reason: "r", Ops: []apitypes.ProposalOp{op},
		})
		if w.Code != http.StatusBadRequest {
			t.Errorf("%s %s was accepted into a proposal: %d", op.Method, op.Path, w.Code)
		}
	}
}

// A failing op stops the run and says what applied.
func TestProposalFailureIsRecorded(t *testing.T) {
	f := proposalServer(t)
	p := f.propose(t,
		addOp(betaAdd),
		addOp(`{"name":"no-domains","domains":[]}`),
		addOp(strings.Replace(betaAdd, "dun-beta", "never-runs", 1)),
	)
	w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+p.ID+"/approve", apitypes.ProposalApproveRequest{Code: f.code(t)})
	var done apitypes.ProposalResp
	_ = json.Unmarshal(w.Body.Bytes(), &done)
	if done.State != db.ProposalFailed || len(done.Result) != 2 || done.Result[1].Status != http.StatusBadRequest {
		t.Fatalf("failed run: %d %+v", w.Code, done)
	}
	if !strings.Contains(done.Note, "op 2 failed") || !strings.Contains(done.Note, "1 after it did not run") {
		t.Errorf("note does not say what happened: %q", done.Note)
	}
	if !f.hasService("dun-beta") || f.hasService("never-runs") {
		t.Error("the run did not stop where it failed")
	}
}

func TestProposerSeesOnlyItsOwn(t *testing.T) {
	f := proposalServer(t)
	mine := f.propose(t, addOp(betaAdd))
	other, _, err := f.s.users.CreateProposerToken(context.Background(), "someone-else", "carl")
	if err != nil {
		t.Fatal(err)
	}
	if w := f.do(t, other, http.MethodGet, apitypes.ProposalsPath+"/"+mine.ID, nil); w.Code != http.StatusNotFound {
		t.Errorf("another proposer read it: %d", w.Code)
	}
	w := f.do(t, other, http.MethodGet, apitypes.ProposalsPath, nil)
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), mine.ID) {
		t.Errorf("another proposer listed it: %d %s", w.Code, w.Body.String())
	}
	if w := f.do(t, f.proposer, http.MethodGet, apitypes.ProposalsPath+"/"+mine.ID, nil); w.Code != http.StatusOK {
		t.Errorf("its own proposer could not read it: %d", w.Code)
	}
}

func TestRejectedProposalNeverApplies(t *testing.T) {
	f := proposalServer(t)
	p := f.propose(t, addOp(betaAdd))
	if w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+p.ID+"/reject", `{"note":"not tonight"}`); w.Code != http.StatusOK {
		t.Fatalf("reject: %d %s", w.Code, w.Body.String())
	}
	if w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+p.ID+"/approve", apitypes.ProposalApproveRequest{Code: f.code(t)}); w.Code != http.StatusConflict {
		t.Errorf("approving a rejected proposal: %d", w.Code)
	}
	if f.hasService("dun-beta") {
		t.Fatal("a rejected proposal applied")
	}
}

// approverKey is a way to be someone. It must be set in exactly one place —
// the replay, after the code was checked — and read in exactly one.
func TestApproverKeyIsSetOnlyByTheReplay(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("no sources found (%v): the scan would pass vacuously", err)
	}
	uses := map[string]int{}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if cl, ok := n.(*ast.CompositeLit); ok {
					if id, ok := cl.Type.(*ast.Ident); ok && id.Name == "approverKey" {
						uses[fn.Name.Name]++
					}
				}
				return true
			})
		}
	}
	want := map[string]int{"replayProposalOp": 1, "currentUser": 1}
	if len(uses) != len(want) {
		t.Fatalf("approverKey{} is used in %v, want exactly %v", uses, want)
	}
	for fn, n := range want {
		if uses[fn] != n {
			t.Fatalf("approverKey{} is used in %v, want exactly %v", uses, want)
		}
	}
}

func (f *proposalFixture) get(t *testing.T, id string) apitypes.ProposalResp {
	t.Helper()
	w := f.do(t, f.pat, http.MethodGet, apitypes.ProposalsPath+"/"+id, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("get: %d %s", w.Code, w.Body.String())
	}
	var p apitypes.ProposalResp
	if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// The preview is a forecast, and this is what keeps it honest: what it says
// approval will change is what approval then changes.
func TestProposalPreviewMatchesWhatApplies(t *testing.T) {
	f := proposalServer(t)
	p := f.propose(t, addOp(betaAdd))
	preview := f.get(t, p.ID)
	if preview.PreviewNote != "" || len(preview.Preview) != 1 {
		t.Fatalf("preview: %q %+v", preview.PreviewNote, preview.Preview)
	}
	it := preview.Preview[0]
	if it.Kind != "service" || it.Name != "dun-beta" || it.Change != "added" || len(it.Fields) == 0 {
		t.Fatalf("preview item: %+v", it)
	}
	if f.hasService("dun-beta") {
		t.Fatal("previewing changed the live config")
	}

	before := *f.s.cfg()
	before.Services = append([]config.Service(nil), f.s.cfg().Services...)
	if w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+p.ID+"/approve", apitypes.ProposalApproveRequest{Code: f.code(t)}); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	actual := diffConfig(&before, f.s.cfg())
	if len(actual) != 1 || actual[0].Kind != it.Kind || actual[0].Name != it.Name || actual[0].Change != it.Change {
		t.Fatalf("approval changed %+v; the preview said %+v", actual, preview.Preview)
	}
	gotFields := map[string]string{}
	for _, fc := range diffFields([]byte("{}"), marshalServices(f.s.cfg())["dun-beta"]) {
		gotFields[fc.Path] = fc.After
	}
	for _, fc := range it.Fields {
		if gotFields[fc.Path] != fc.After {
			t.Errorf("field %s: preview %q, applied %q", fc.Path, fc.After, gotFields[fc.Path])
		}
	}
	if len(gotFields) != len(it.Fields) {
		t.Errorf("preview listed %d fields, the applied service has %d", len(it.Fields), len(gotFields))
	}
	// A decided proposal carries no forecast.
	if done := f.get(t, p.ID); len(done.Preview) != 0 {
		t.Errorf("an applied proposal still shows a preview: %+v", done.Preview)
	}
}

func TestProposalPreviewSaysWhatWouldFailAndWhereItStops(t *testing.T) {
	f := proposalServer(t)
	dup := f.propose(t, addOp(strings.Replace(betaAdd, "beta.example.com", "sprink.example.com", 1)))
	if got := f.get(t, dup.ID); !strings.Contains(got.PreviewNote, "would fail") || !strings.Contains(got.PreviewNote, "sprink") {
		t.Errorf("a duplicate domain: %q", got.PreviewNote)
	}
	mixed := f.propose(t, addOp(betaAdd), apitypes.ProposalOp{Method: "POST", Path: "/api/v1/domains/ssl/add", Body: json.RawMessage(`{"domain":"beta.example.com"}`)})
	got := f.get(t, mixed.ID)
	if !strings.Contains(got.PreviewNote, "stops at request 2") || len(got.Preview) != 1 {
		t.Errorf("a mixed proposal: %q %+v", got.PreviewNote, got.Preview)
	}
	// The proposer is not shown the forecast: it is computed from the live config.
	w := f.do(t, f.proposer, http.MethodGet, apitypes.ProposalsPath+"/"+mixed.ID, nil)
	if strings.Contains(w.Body.String(), `"preview"`) {
		t.Errorf("the proposer was shown a preview: %s", w.Body.String())
	}
}

// An approval must not hand the proposer what the handler hands an admin:
// adding a service answers with the service's integration token. Found live,
// 2026-12-13: the first real proposal's result carried dun-beta's token back
// to the proposer token that filed it.
func TestProposerNeverReadsASuccessfulResponse(t *testing.T) {
	f := proposalServer(t)
	p := f.propose(t, addOp(betaAdd), addOp(betaAdd)) // the second fails: duplicate
	w := f.do(t, f.pat, http.MethodPost, apitypes.ProposalsPath+"/"+p.ID+"/approve", apitypes.ProposalApproveRequest{Code: f.code(t)})
	var admin apitypes.ProposalResp
	_ = json.Unmarshal(w.Body.Bytes(), &admin)
	if len(admin.Result) != 2 || admin.Result[0].Status != 200 || !strings.Contains(admin.Result[0].Body, `"token"`) {
		t.Fatalf("precondition: the add answers the admin with a token: %+v", admin.Result)
	}
	if got := f.get(t, p.ID); !strings.Contains(got.Result[0].Body, `"token"`) {
		t.Errorf("the admin's read lost the body: %+v", got.Result)
	}
	one := f.do(t, f.proposer, http.MethodGet, apitypes.ProposalsPath+"/"+p.ID, nil)
	all := f.do(t, f.proposer, http.MethodGet, apitypes.ProposalsPath, nil)
	if one.Code != http.StatusOK || all.Code != http.StatusOK {
		t.Fatalf("proposer reads: %d, %d", one.Code, all.Code)
	}
	var single apitypes.ProposalResp
	var list apitypes.ProposalListResp
	_ = json.Unmarshal(one.Body.Bytes(), &single)
	_ = json.Unmarshal(all.Body.Bytes(), &list)
	if len(list.Proposals) != 1 {
		t.Fatalf("list: %+v", list)
	}
	for name, got := range map[string]apitypes.ProposalResp{"GET one": single, "GET list": list.Proposals[0]} {
		if len(got.Result) != 2 {
			t.Fatalf("%s: results %+v", name, got.Result)
		}
		if got.Result[0].Status != 200 || got.Result[0].Body != "" {
			t.Errorf("%s: the successful add's response reached the proposer: %+v", name, got.Result[0])
		}
		if got.Result[1] != admin.Result[1] || got.Result[1].Body == "" {
			t.Errorf("%s: the failure's error is the proposer's to read: got %+v, admin saw %+v", name, got.Result[1], admin.Result[1])
		}
	}
}
