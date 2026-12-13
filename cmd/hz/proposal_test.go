package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
)

type proposalCall struct {
	method, path, auth string
	body               string
}

func proposalCLIServer(t *testing.T, state *atomic.Value) (*httptest.Server, *[]proposalCall) {
	t.Helper()
	var mu sync.Mutex
	var calls []proposalCall
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, proposalCall{r.Method, r.URL.Path, r.Header.Get("Authorization"), string(raw)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		p := apitypes.ProposalResp{ID: "prp_1", ProposedBy: "claude", Title: "beta route", Reason: "dun", State: state.Load().(string),
			Ops: []apitypes.ProposalOp{{Method: "POST", Path: "/api/v1/services/add"}}, Sync: true}
		switch {
		case r.URL.Path == apitypes.ProposalsPath && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(p)
		case r.URL.Path == apitypes.ProposalsPath+"/prp_1":
			_ = json.NewEncoder(w).Encode(p)
		case r.URL.Path == apitypes.ProposalsPath+"/prp_1/approve":
			p.State, p.DecidedBy = "applied", "carl"
			_ = json.NewEncoder(w).Encode(p)
		default:
			http.Error(w, `{"error":"unexpected"}`, http.StatusTeapot)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &calls
}

// A proposer token is a bearer and nothing else: no admin login, no pending
// report after filing (it changed nothing, and would be refused).
func TestProposalSubmitWithAProposerToken(t *testing.T) {
	var state atomic.Value
	state.Store("pending")
	srv, calls := proposalCLIServer(t, &state)
	c := newClient(srv.URL, apitypes.ProposerTokenPrefix+"abc")
	file := filepath.Join(t.TempDir(), "p.json")
	if err := os.WriteFile(file, []byte(`{"title":"beta route","reason":"dun asked","ops":[{"method":"POST","path":"/api/v1/services/add","body":{"name":"dun-beta"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() {
		_ = captureStderr(t, func() {
			if err := run(c, "proposal", []string{"submit", file}, os.Stderr); err != nil {
				t.Fatal(err)
			}
		})
	})
	if strings.TrimSpace(out) != "prp_1" {
		t.Errorf("stdout is the id only: %q", out)
	}
	if len(*calls) != 1 {
		t.Fatalf("want exactly the one POST, got %+v", *calls)
	}
	got := (*calls)[0]
	if got.method != "POST" || got.path != apitypes.ProposalsPath || got.auth != "Bearer "+apitypes.ProposerTokenPrefix+"abc" {
		t.Errorf("the request: %+v", got)
	}
	if !strings.Contains(got.body, `"body":{"name":"dun-beta"}`) {
		t.Errorf("the op body did not travel as JSON: %s", got.body)
	}
}

func TestProposalSubmitRefusesUnknownFields(t *testing.T) {
	var state atomic.Value
	state.Store("pending")
	srv, calls := proposalCLIServer(t, &state)
	c := newClient(srv.URL, apitypes.ProposerTokenPrefix+"abc")
	file := filepath.Join(t.TempDir(), "p.json")
	_ = os.WriteFile(file, []byte(`{"title":"t","reason":"r","operations":[]}`), 0o600)
	if err := dispatch(c, "proposal", []string{"submit", file}); err == nil {
		t.Fatal("a misspelled field was sent anyway")
	}
	if len(*calls) != 0 {
		t.Errorf("sent: %+v", *calls)
	}
}

func TestProposalApproveTakesTheCodeFromOTP(t *testing.T) {
	var state atomic.Value
	state.Store("pending")
	srv, calls := proposalCLIServer(t, &state)
	c := newClient(srv.URL, apiTokenPrefix+"carl")
	t.Setenv("OTP", "")
	if err := dispatch(c, "proposal", []string{"approve", "prp_1"}); err == nil || !strings.Contains(err.Error(), "OTP=") {
		t.Fatalf("no code: %v", err)
	}
	if len(*calls) != 0 {
		t.Fatalf("approve without a code still called hz: %+v", *calls)
	}
	t.Setenv("OTP", "123456")
	_ = captureStdout(t, func() {
		if err := dispatch(c, "proposal", []string{"approve", "prp_1"}); err != nil {
			t.Fatal(err)
		}
	})
	last := (*calls)[len(*calls)-1]
	if last.path != apitypes.ProposalsPath+"/prp_1/approve" || !strings.Contains(last.body, `"code":"123456"`) {
		t.Errorf("approve sent %+v", last)
	}
}

func TestProposalWaitExitsOnTheDecision(t *testing.T) {
	old := proposalWaitPoll
	proposalWaitPoll = 10 * time.Millisecond
	t.Cleanup(func() { proposalWaitPoll = old })
	var state atomic.Value
	state.Store("pending")
	srv, _ := proposalCLIServer(t, &state)
	c := newClient(srv.URL, apitypes.ProposerTokenPrefix+"abc")
	go func() { time.Sleep(50 * time.Millisecond); state.Store("rejected") }()
	var err error
	_ = captureStdout(t, func() { err = dispatch(c, "proposal", []string{"wait", "prp_1", "--timeout", "5s"}) })
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("wait on a rejected proposal: %v", err)
	}
}
