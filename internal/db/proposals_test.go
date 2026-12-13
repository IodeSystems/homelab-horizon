package db

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Migration 0019: proposer tokens and proposals.

func TestProposerTokenIsNotAPersonalToken(t *testing.T) {
	ctx := context.Background()
	d := open(t)
	raw, meta, err := d.CreateProposerToken(ctx, "claude", "carl")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, ProposerTokenPrefix) {
		t.Fatalf("token %q lacks the proposer prefix", raw)
	}
	// The whole design rests on this: currentUser reads a personal token by
	// prefix, and a proposer token must never be one.
	if strings.HasPrefix(raw, APITokenPrefix) || strings.HasPrefix(APITokenPrefix, ProposerTokenPrefix) ||
		strings.HasPrefix(ProposerTokenPrefix, APITokenPrefix) {
		t.Fatal("the proposer and personal prefixes overlap")
	}
	if _, _, err := d.LookupAPIToken(ctx, raw, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a proposer token resolved as a personal token: %v", err)
	}
	got, err := d.LookupProposerToken(ctx, raw)
	if err != nil || got.ID != meta.ID || got.Name != "claude" || got.CreatedBy != "carl" {
		t.Fatalf("lookup: %+v %v", got, err)
	}
	if err := d.RevokeProposerToken(ctx, meta.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.LookupProposerToken(ctx, raw); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a revoked token still resolves: %v", err)
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM proposer_tokens WHERE id = ?`, meta.ID); err == nil {
		t.Fatal("a proposer token was deleted; it must only be revoked")
	}
}

func newProposal(t *testing.T, d *DB) *Proposal {
	t.Helper()
	ctx := context.Background()
	_, tok, err := d.CreateProposerToken(ctx, "claude", "carl")
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.CreateProposal(ctx, tok.ID, "beta route", "dun asked for it",
		[]ProposalOp{{Method: "POST", Path: "/api/v1/services/add", Body: json.RawMessage(`{"name":"x"}`)}}, true)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProposalRoundTrip(t *testing.T) {
	ctx := context.Background()
	d := open(t)
	p := newProposal(t, d)
	if p.State != ProposalPending || p.TokenName != "claude" || !p.Sync || len(p.Ops) != 1 {
		t.Fatalf("created: %+v", p)
	}
	if string(p.Ops[0].Body) != `{"name":"x"}` {
		t.Errorf("the body did not round-trip byte for byte: %s", p.Ops[0].Body)
	}
	if _, err := d.CreateProposal(ctx, p.TokenID, "t", "", p.Ops, true); err == nil {
		t.Error("a proposal with no reason was accepted")
	}
	if _, err := d.CreateProposal(ctx, p.TokenID, "t", "r", nil, true); err == nil {
		t.Error("a proposal with no ops was accepted")
	}
}

// One approval wins; the loser is told, not silently run twice.
func TestProposalClaimIsExclusive(t *testing.T) {
	ctx := context.Background()
	d := open(t)
	p := newProposal(t, d)
	if err := d.ClaimProposal(ctx, p.ID, "carl"); err != nil {
		t.Fatal(err)
	}
	if err := d.ClaimProposal(ctx, p.ID, "carl"); !errors.Is(err, ErrProposalDecided) {
		t.Fatalf("a second claim: %v", err)
	}
	if err := d.RejectProposal(ctx, p.ID, "carl", "no"); !errors.Is(err, ErrProposalDecided) {
		t.Fatalf("rejecting an applying proposal: %v", err)
	}
	res := []ProposalOpResult{{Status: 200, Body: "{}"}}
	if err := d.FinishProposal(ctx, p.ID, true, res, ""); err != nil {
		t.Fatal(err)
	}
	got, _ := d.GetProposal(ctx, p.ID)
	if got.State != ProposalApplied || got.DecidedBy != "carl" || got.DecidedAt == nil || len(got.Result) != 1 {
		t.Fatalf("finished: %+v", got)
	}
	if err := d.ClaimProposal(ctx, "prp_nope", "carl"); !errors.Is(err, ErrNotFound) {
		t.Errorf("claiming a missing proposal: %v", err)
	}
}

// The database itself refuses the edits the code never makes.
func TestProposalTriggers(t *testing.T) {
	ctx := context.Background()
	d := open(t)
	p := newProposal(t, d)
	if _, err := d.ExecContext(ctx, `UPDATE proposals SET ops = '[{"method":"POST","path":"/x"}]' WHERE id = ?`, p.ID); err == nil {
		t.Error("a pending proposal's ops were rewritten")
	}
	if _, err := d.ExecContext(ctx, `UPDATE proposals SET state = 'applied' WHERE id = ?`, p.ID); err == nil {
		t.Error("pending went straight to applied, skipping the claim")
	}
	if err := d.RejectProposal(ctx, p.ID, "carl", "not now"); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `UPDATE proposals SET state = 'pending' WHERE id = ?`, p.ID); err == nil {
		t.Error("a rejected proposal was reopened")
	}
	if _, err := d.ExecContext(ctx, `UPDATE proposals SET note = 'edited' WHERE id = ?`, p.ID); err == nil {
		t.Error("a decided proposal's note was edited")
	}
	if _, err := d.ExecContext(ctx, `DELETE FROM proposals WHERE id = ?`, p.ID); err == nil {
		t.Error("a proposal was deleted")
	}
}

func TestProposalDownMigrationRuns(t *testing.T) {
	d := open(t)
	body, err := migrationFS.ReadFile("migrations/0019_proposals.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(context.Background(), string(body)); err != nil {
		t.Fatalf("down: %v", err)
	}
}
