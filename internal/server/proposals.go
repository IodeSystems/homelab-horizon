package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/otp/totp"

	"github.com/iodesystems/homelab-horizon/hzapi"
	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/db"
)

// Proposals: an agent proposes, a person approves with their one-time code.
//
// THE PROPOSER HOLDS NO AUTHORITY. A proposer token (db.ProposerTokenPrefix)
// is not a personal token, is not looked up by currentUser, and is not the
// shared admin token, so isAdmin is false for every request bearing one: it
// can file a proposal and read its own proposals, nothing else.
//
// A PROPOSAL IS REQUESTS, NOT EFFECTS. It stores the requests it would make,
// each to an endpoint on proposalOps, and nothing in the config changes until
// a person approves. Then each request is replayed through the same handler
// chain hz serves, as the approving user (approverKey), so every check those
// handlers make runs against the config as it is at approval, and the audit
// names the person who approved, not the agent.
//
// THE CODE IS ASKED FOR AT APPROVAL, every time, even in a session that passed
// MFA at login, and a code approves once. Approving is the act the code
// stands behind; a session cookie left open on a phone is not.

// proposalOps is every endpoint a proposal may call, and with which methods.
// Additive changes only: nothing that deletes, nothing that changes who can
// sign in, nothing that touches credentials. Widen it deliberately, one
// endpoint at a time, with a test.
var proposalOps = map[string][]string{
	"/api/v1/services/add":          {http.MethodPost},
	"/api/v1/services/edit":         {http.MethodPost, http.MethodPut},
	"/api/v1/services/assign":       {http.MethodPost},
	"/api/v1/domains/ssl/add":       {http.MethodPost},
	"/api/v1/services/token/rotate": {http.MethodPost},
}

// proposalOpAllowed reports whether a proposal may make this request.
func proposalOpAllowed(method, path string) bool {
	if strings.ContainsAny(path, "?#") {
		return false
	}
	for _, m := range proposalOps[path] {
		if m == method {
			return true
		}
	}
	return false
}

const (
	proposalMaxOps        = 20
	proposalMaxBody       = 64 << 10
	proposalCodeReuse     = 2 * time.Minute
	proposalMaxFailures   = 5
	proposalLockout       = 15 * time.Minute
	proposalResultBodyCap = 4 << 10
)

// approverKey carries the approving user into a replayed request. Set in
// exactly one place, replayProposalOp, and read in exactly one, currentUser;
// TestApproverKeyIsSetOnlyByTheReplay pins both.
type approverKey struct{}

// proposalGate is the approval code bookkeeping: codes already used, and
// failures per user for the lockout.
type proposalGate struct {
	mu       sync.Mutex
	used     map[string]time.Time // userID|code -> when
	failures map[string]*proposalFailures
}

type proposalFailures struct {
	count int
	first time.Time
	until time.Time
}

func (s *Server) proposalGate() *proposalGate {
	s.proposalGateOnce.Do(func() {
		s.proposalGateVal = &proposalGate{used: map[string]time.Time{}, failures: map[string]*proposalFailures{}}
	})
	return s.proposalGateVal
}

// proposerFromRequest resolves a proposer token, or nil.
func (s *Server) proposerFromRequest(r *http.Request) *db.ProposerToken {
	if s.users == nil {
		return nil
	}
	tok := requestBearer(r)
	if !strings.HasPrefix(tok, db.ProposerTokenPrefix) {
		return nil
	}
	t, err := s.users.LookupProposerToken(r.Context(), tok)
	if err != nil {
		return nil
	}
	return t
}

func proposalResp(p *db.Proposal) apitypes.ProposalResp {
	out := apitypes.ProposalResp{
		ID: p.ID, ProposedBy: p.TokenName, Title: p.Title, Reason: p.Reason, Sync: p.Sync,
		State: p.State, CreatedAt: p.CreatedAt.UTC().Format(time.RFC3339),
		DecidedBy: p.DecidedBy, Note: p.Note,
	}
	for _, op := range p.Ops {
		out.Ops = append(out.Ops, apitypes.ProposalOp{Method: op.Method, Path: op.Path, Body: op.Body})
	}
	if p.DecidedAt != nil {
		out.DecidedAt = p.DecidedAt.UTC().Format(time.RFC3339)
	}
	for _, r := range p.Result {
		out.Result = append(out.Result, apitypes.ProposalOpResult{Status: r.Status, Body: r.Body})
	}
	return out
}

func proposerTokenResp(t *db.ProposerToken) apitypes.ProposerTokenResp {
	out := apitypes.ProposerTokenResp{
		ID: t.ID, Name: t.Name, CreatedBy: t.CreatedBy, CreatedAt: t.CreatedAt.UTC().Format(time.RFC3339),
	}
	if t.LastUsedAt != nil {
		out.LastUsedAt = t.LastUsedAt.UTC().Format(time.RFC3339)
	}
	if t.RevokedAt != nil {
		out.RevokedAt = t.RevokedAt.UTC().Format(time.RFC3339)
	}
	return out
}

// previewProposal forecasts what approving p would change, by running its
// service adds against a copy of the live config with the same steps the add
// handler takes (clean domains, serviceRequestToService, CheckAssignment,
// applyManagedStaticRoot, AddService). Nothing is stored. The first op it
// cannot simulate, or that would fail, ends the preview and says so.
// TestProposalPreviewMatchesWhatApplies holds it to what approval really does.
func (s *Server) previewProposal(p *db.Proposal) ([]apitypes.PendingItem, string) {
	cur := s.cfg()
	cp := *cur
	cp.Services = append([]config.Service(nil), cur.Services...)
	note := ""
	for i, op := range p.Ops {
		if op.Path != "/api/v1/services/add" {
			note = fmt.Sprintf("the preview stops at request %d (%s %s): only service adds are simulated; its body above is what runs", i+1, op.Method, op.Path)
			break
		}
		var req apitypes.ServiceRequest
		if err := json.Unmarshal(op.Body, &req); err != nil {
			note = fmt.Sprintf("request %d would fail: invalid JSON: %v", i+1, err)
			break
		}
		var domains []string
		for _, d := range req.Domains {
			if d = strings.TrimSpace(d); d != "" {
				domains = append(domains, d)
			}
		}
		req.Domains = domains
		if req.Name == "" || len(req.Domains) == 0 {
			note = fmt.Sprintf("request %d would fail: Name and domains required", i+1)
			break
		}
		svc := serviceRequestToService(&req)
		if err := cp.CheckAssignment(svc.Name, svc.Project, svc.Environment); err != nil {
			note = fmt.Sprintf("request %d would fail: %v", i+1, err)
			break
		}
		applyManagedStaticRoot(&cp, svc.Proxy, svc.Name, req.Proxy)
		if err := cp.AddService(svc); err != nil {
			note = fmt.Sprintf("request %d would fail: %v", i+1, err)
			break
		}
	}
	items := diffConfig(cur, &cp)
	after := marshalServices(&cp)
	for i := range items {
		// An added service has no "fields" in the pending view; here its
		// values ARE the change, so list them.
		if items[i].Kind == "service" && items[i].Change == "added" {
			items[i].Fields = diffFields([]byte("{}"), after[items[i].Name])
		}
	}
	return items, note
}

// forViewer shapes a proposal for whoever asked. An admin gets the forecast
// for a pending one, and every request's response in full.
//
// A proposer gets each request's status, and the body only of a request that
// FAILED (the error it needs to fix the proposal). A successful response is
// what the handler hands an admin, and some carry credentials: adding a
// service returns that service's integration token. A proposer token holds no
// authority, so it must not come out of an approval holding one.
func (s *Server) forViewer(r *http.Request, p *db.Proposal, out apitypes.ProposalResp) apitypes.ProposalResp {
	if s.isAdmin(r) {
		if p.State == db.ProposalPending {
			out.Preview, out.PreviewNote = s.previewProposal(p)
		}
		return out
	}
	for i := range out.Result {
		if out.Result[i].Status >= 200 && out.Result[i].Status < 300 {
			out.Result[i].Body = ""
		}
	}
	return out
}

// GET  /api/v1/proposals  — admin: every proposal; proposer: its own.
// POST /api/v1/proposals  — proposer only: file one.
func (s *Server) handleAPIProposals(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, errNoIdentityStore.Error())
		return
	}
	switch r.Method {
	case http.MethodGet:
		tokenID := ""
		if !s.isAdmin(r) {
			p := s.proposerFromRequest(r)
			if p == nil {
				writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
				return
			}
			tokenID = p.ID
		}
		list, err := s.users.ListProposals(r.Context(), tokenID)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out := apitypes.ProposalListResp{Proposals: []apitypes.ProposalResp{}}
		for i := range list {
			out.Proposals = append(out.Proposals, s.forViewer(r, &list[i], proposalResp(&list[i])))
		}
		writeJSON(w, out)
	case http.MethodPost:
		s.createProposal(w, r)
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

func (s *Server) createProposal(w http.ResponseWriter, r *http.Request) {
	tok := s.proposerFromRequest(r)
	if tok == nil {
		// An admin proposing to themselves would be approving their own ask
		// with the same authority; that is what Sync is for.
		writeJSONError(w, http.StatusUnauthorized, "proposals are filed with a proposer token (hz_prop_…)")
		return
	}
	var req apitypes.ProposalCreateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, proposalMaxOps*proposalMaxBody)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if len(req.Ops) == 0 || len(req.Ops) > proposalMaxOps {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("a proposal has 1 to %d ops", proposalMaxOps))
		return
	}
	ops := make([]db.ProposalOp, 0, len(req.Ops))
	for i, op := range req.Ops {
		method := strings.ToUpper(strings.TrimSpace(op.Method))
		if !proposalOpAllowed(method, op.Path) {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf(
				"op %d: %s %s is not something a proposal can do; allowed: %s", i+1, method, op.Path, allowedOpsList()))
			return
		}
		if len(op.Body) > proposalMaxBody {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("op %d: body over %d bytes", i+1, proposalMaxBody))
			return
		}
		if len(op.Body) > 0 && !json.Valid(op.Body) {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("op %d: body is not JSON", i+1))
			return
		}
		ops = append(ops, db.ProposalOp{Method: method, Path: op.Path, Body: op.Body})
	}
	sync := req.Sync == nil || *req.Sync
	p, err := s.users.CreateProposal(r.Context(), tok.ID, req.Title, req.Reason, ops, sync)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	slog.Info("proposal filed", "id", p.ID, "by", tok.Name, "title", p.Title, "ops", len(ops))
	s.notifyNtfy("Proposal: "+p.Title,
		fmt.Sprintf("%s proposes %d change(s): %s. Approve or reject it on the Proposals page.", tok.Name, len(ops), p.Reason),
		"inbox_tray", "default")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(proposalResp(p))
}

func allowedOpsList() string {
	var parts []string
	for path, methods := range proposalOps {
		parts = append(parts, strings.Join(methods, "|")+" "+path)
	}
	sort.Strings(parts)
	return strings.Join(parts, ", ")
}

// /api/v1/proposals/<id>, /approve, /reject
func (s *Server) handleAPIProposal(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, errNoIdentityStore.Error())
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, apitypes.ProposalsPath+"/")
	id, action, _ := strings.Cut(rest, "/")
	if id == "" {
		writeJSONError(w, http.StatusNotFound, "no proposal named")
		return
	}
	switch {
	case action == "" && r.Method == http.MethodGet:
		p, err := s.users.GetProposal(r.Context(), id)
		if err != nil {
			writeProposalErr(w, err)
			return
		}
		if !s.isAdmin(r) {
			tok := s.proposerFromRequest(r)
			if tok == nil || tok.ID != p.TokenID {
				// Not found, not forbidden: a proposer learns nothing about
				// proposals that are not its own.
				writeJSONError(w, http.StatusNotFound, "not found")
				return
			}
		}
		writeJSON(w, s.forViewer(r, p, proposalResp(p)))
	case action == "approve" && r.Method == http.MethodPost:
		s.approveProposal(w, r, id)
	case action == "reject" && r.Method == http.MethodPost:
		s.rejectProposal(w, r, id)
	default:
		writeJSONError(w, http.StatusNotFound, "not found")
	}
}

func writeProposalErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrNotFound):
		writeJSONError(w, http.StatusNotFound, "not found")
	case errors.Is(err, db.ErrProposalDecided):
		writeJSONError(w, http.StatusConflict, "this proposal has already been decided")
	default:
		writeJSONError(w, http.StatusInternalServerError, err.Error())
	}
}

// approver is the signed-in person deciding, or an error saying why there is
// none. The shared admin token is not a person and has no code.
func (s *Server) approver(r *http.Request) (*db.User, error) {
	if !s.isAdmin(r) {
		return nil, errors.New("Unauthorized")
	}
	u := s.currentUser(r)
	if u == nil || u.Role != db.RoleAdmin {
		return nil, errors.New("decide proposals from your own account: an approval names a person, and the shared admin token is not one")
	}
	return u, nil
}

func (s *Server) rejectProposal(w http.ResponseWriter, r *http.Request, id string) {
	u, err := s.approver(r)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	var req apitypes.ProposalRejectRequest
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req)
	if err := s.users.RejectProposal(r.Context(), id, u.Username, strings.TrimSpace(req.Note)); err != nil {
		writeProposalErr(w, err)
		return
	}
	p, err := s.users.GetProposal(r.Context(), id)
	if err != nil {
		writeProposalErr(w, err)
		return
	}
	slog.Info("proposal rejected", "id", id, "by", u.Username)
	writeJSON(w, proposalResp(p))
}

// checkApprovalCode verifies the approver's current code, once, with a
// lockout after repeated failures.
func (s *Server) checkApprovalCode(ctx context.Context, u *db.User, code string, now time.Time) error {
	code = strings.TrimSpace(code)
	g := s.proposalGate()
	g.mu.Lock()
	defer g.mu.Unlock()
	if f := g.failures[u.ID]; f != nil && now.Before(f.until) {
		return fmt.Errorf("too many wrong codes; approving is locked until %s", f.until.UTC().Format(time.RFC3339))
	}
	secret, err := s.users.TOTPSecret(ctx, u.ID)
	if err != nil {
		return errors.New("approving needs an authenticator on your account; enrol one under Account")
	}
	for k, at := range g.used {
		if now.Sub(at) > proposalCodeReuse {
			delete(g.used, k)
		}
	}
	_, reused := g.used[u.ID+"|"+code]
	if code == "" || reused || !totp.Validate(code, secret) {
		f := g.failures[u.ID]
		if f == nil || now.Sub(f.first) > proposalLockout {
			f = &proposalFailures{first: now}
			g.failures[u.ID] = f
		}
		f.count++
		if f.count >= proposalMaxFailures {
			f.until = now.Add(proposalLockout)
			s.notifyNtfy("Proposal approval locked: "+u.Username,
				fmt.Sprintf("%d wrong codes approving proposals as %s; approving is locked for %s.", f.count, u.Username, proposalLockout),
				"warning", "high")
		}
		if reused {
			return errors.New("that code was already used; wait for the next one")
		}
		return errors.New("wrong or expired code")
	}
	delete(g.failures, u.ID)
	g.used[u.ID+"|"+code] = now
	return nil
}

func (s *Server) approveProposal(w http.ResponseWriter, r *http.Request, id string) {
	u, err := s.approver(r)
	if err != nil {
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	var req apitypes.ProposalApproveRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	p, err := s.users.GetProposal(r.Context(), id)
	if err != nil {
		writeProposalErr(w, err)
		return
	}
	if p.State != db.ProposalPending {
		writeProposalErr(w, db.ErrProposalDecided)
		return
	}
	// The allowlist again, at the moment it matters: a row written before an
	// endpoint was taken off the list must not run it.
	for i, op := range p.Ops {
		if !proposalOpAllowed(op.Method, op.Path) {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("op %d (%s %s) is no longer something a proposal can do; reject it", i+1, op.Method, op.Path))
			return
		}
	}
	if err := s.checkApprovalCode(r.Context(), u, req.Code, time.Now()); err != nil {
		// 403, not 401: the caller IS signed in, and the UI's client turns a
		// 401 into a bare "Unauthorized", losing why the code was refused.
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}
	if err := s.users.ClaimProposal(r.Context(), id, u.Username); err != nil {
		writeProposalErr(w, err)
		return
	}

	results := make([]db.ProposalOpResult, 0, len(p.Ops))
	ok, note := true, ""
	for i, op := range p.Ops {
		res := s.replayProposalOp(r, u, op)
		results = append(results, res)
		if res.Status < 200 || res.Status >= 300 {
			ok = false
			if i+1 < len(p.Ops) {
				note = fmt.Sprintf("op %d failed (%d); the %d op(s) before it applied and stay applied; the %d after it did not run",
					i+1, res.Status, i, len(p.Ops)-i-1)
			} else {
				note = fmt.Sprintf("op %d failed (%d); the %d op(s) before it applied and stay applied", i+1, res.Status, i)
			}
			break
		}
	}
	if err := s.users.FinishProposal(r.Context(), id, ok, results, note); err != nil {
		slog.Error("LOUD: proposal ran but its outcome was not recorded", "id", id, "ok", ok, "err", err)
	}

	syncStarted := false
	if ok && p.Sync {
		if s.sync != nil && s.sync.Start() {
			syncStarted = true
			go s.runSync()
		}
	}
	slog.Info("proposal approved", "id", id, "by", u.Username, "ok", ok, "sync_started", syncStarted)
	outcome := "applied"
	if !ok {
		outcome = "FAILED: " + note
	}
	s.notifyNtfy("Proposal "+map[bool]string{true: "applied", false: "failed"}[ok]+": "+p.Title,
		fmt.Sprintf("%s approved %q (%s): %s", u.Username, p.Title, p.TokenName, outcome), "white_check_mark", "default")

	done, err := s.users.GetProposal(r.Context(), id)
	if err != nil {
		writeProposalErr(w, err)
		return
	}
	out := proposalResp(done)
	out.SyncStarted = syncStarted
	writeJSON(w, out)
}

// replayProposalOp makes one proposed request as the approving user, through
// the handler chain hz serves, and records what it answered.
func (s *Server) replayProposalOp(parent *http.Request, u *db.User, op db.ProposalOp) db.ProposalOpResult {
	ctx := context.WithValue(parent.Context(), approverKey{}, u)
	req, err := http.NewRequestWithContext(ctx, op.Method, op.Path, bytes.NewReader(op.Body))
	if err != nil {
		return db.ProposalOpResult{Status: http.StatusBadRequest, Body: err.Error()}
	}
	req.RemoteAddr = parent.RemoteAddr
	req.Host = parent.Host
	req.Header.Set("Content-Type", "application/json")
	hzapi.SetRequest(req.Header)
	rec := &opRecorder{header: http.Header{}}
	s.replayHandler().ServeHTTP(rec, req)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	body := rec.body.String()
	if len(body) > proposalResultBodyCap {
		body = body[:proposalResultBodyCap] + "…"
	}
	return db.ProposalOpResult{Status: rec.status, Body: body}
}

// replayHandler is the chain hz serves, minus response-only headers. Kept from
// handler() rather than rebuilt: building routes writes the peer-instance
// registry, which live requests read.
func (s *Server) replayHandler() http.Handler {
	s.replayMu.Lock()
	defer s.replayMu.Unlock()
	if s.replay == nil {
		s.replay = s.apiVersionMiddleware(s.nonPrimaryGuardMiddleware(s.setupRoutes()))
	}
	return s.replay
}

// opRecorder is the minimum ResponseWriter a replay needs.
type opRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (o *opRecorder) Header() http.Header { return o.header }
func (o *opRecorder) WriteHeader(code int) {
	if o.status == 0 {
		o.status = code
	}
}
func (o *opRecorder) Write(b []byte) (int, error) {
	if o.status == 0 {
		o.status = http.StatusOK
	}
	return o.body.Write(b)
}

// GET  /api/v1/proposer-tokens — list. POST — mint one (the token is in the
// answer, once).
func (s *Server) handleAPIProposerTokens(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if s.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, errNoIdentityStore.Error())
		return
	}
	switch r.Method {
	case http.MethodGet:
		list, err := s.users.ListProposerTokens(r.Context())
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		out := apitypes.ProposerTokenListResp{Tokens: []apitypes.ProposerTokenResp{}}
		for i := range list {
			out.Tokens = append(out.Tokens, proposerTokenResp(&list[i]))
		}
		writeJSON(w, out)
	case http.MethodPost:
		var req apitypes.ProposerTokenCreateRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		by := "shared admin token"
		if u := s.currentUser(r); u != nil {
			by = u.Username
		}
		raw, meta, err := s.users.CreateProposerToken(r.Context(), req.Name, by)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		slog.Info("proposer token minted", "name", meta.Name, "by", by)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(apitypes.ProposerTokenCreateResp{Token: raw, Meta: proposerTokenResp(meta)})
	default:
		writeJSONError(w, http.StatusMethodNotAllowed, "GET or POST")
	}
}

// POST /api/v1/proposer-tokens/revoke
func (s *Server) handleAPIProposerTokenRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.isAdmin(r) {
		writeJSONError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	if s.users == nil {
		writeJSONError(w, http.StatusServiceUnavailable, errNoIdentityStore.Error())
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var req apitypes.ProposerTokenRevokeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if err := s.users.RevokeProposerToken(r.Context(), req.ID); err != nil {
		writeProposalErr(w, err)
		return
	}
	writeJSONOK(w)
}
