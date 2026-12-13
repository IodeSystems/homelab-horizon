package db

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	ashid "github.com/wildeagency/ashid/go"
)

// Proposals: an agent stages a change and a person approves it with their
// one-time code. See migration 0019 for why a proposer token is its own
// record rather than an api_tokens row with a flag.

// ProposerTokenPrefix marks a proposer token. It is deliberately NOT a
// prefix of, nor prefixed by, APITokenPrefix: currentUser decides "is this a
// personal token" by prefix, and a proposer token must never be read as one.
const ProposerTokenPrefix = "hz_prop_"

// ProposerToken is a proposer token's metadata. The token exists once, at
// creation; the database keeps its SHA-256.
type ProposerToken struct {
	ID         string
	Name       string
	CreatedBy  string // username of the admin who minted it
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// Proposal states. The transitions are enforced by trigger (0019).
const (
	ProposalPending  = "pending"
	ProposalRejected = "rejected"
	ProposalApplying = "applying"
	ProposalApplied  = "applied"
	ProposalFailed   = "failed"
)

// ProposalOp is one request a proposal would make, exactly as it would be
// sent. Body is the raw JSON body; it is stored and replayed byte for byte.
type ProposalOp struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty"`
}

// ProposalOpResult is what one op answered when it ran at approval.
type ProposalOpResult struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// Proposal is a staged change and, once decided, its outcome.
type Proposal struct {
	ID        string
	TokenID   string
	TokenName string
	Title     string
	Reason    string
	Ops       []ProposalOp
	Sync      bool
	State     string
	CreatedAt time.Time
	DecidedBy string
	DecidedAt *time.Time
	Note      string
	Result    []ProposalOpResult
}

// ErrProposalDecided is returned when a decision is asked of a proposal that
// is no longer pending: someone else decided first.
var ErrProposalDecided = errors.New("proposal is no longer pending")

// CreateProposerToken mints a proposer token and returns the raw value, the
// only time it exists outside the caller.
func (d *DB) CreateProposerToken(ctx context.Context, name, createdBy string) (string, *ProposerToken, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", nil, fmt.Errorf("a proposer token needs a name, so its proposals say who asked")
	}
	if createdBy == "" {
		return "", nil, fmt.Errorf("a proposer token is minted by a named account")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", nil, fmt.Errorf("generate proposer token: %w", err)
	}
	token := ProposerTokenPrefix + base64.RawURLEncoding.EncodeToString(raw)
	id := ashid.New("ptk")
	if _, err := d.ExecContext(ctx,
		`INSERT INTO proposer_tokens (id, token_hash, created_by, name) VALUES (?, ?, ?, ?)`,
		id, hashToken(token), createdBy, name); err != nil {
		return "", nil, fmt.Errorf("create proposer token: %w", err)
	}
	t, err := d.proposerTokenByID(ctx, id)
	if err != nil {
		return "", nil, err
	}
	return token, t, nil
}

// LookupProposerToken resolves a live (unrevoked) proposer token.
func (d *DB) LookupProposerToken(ctx context.Context, token string) (*ProposerToken, error) {
	if !strings.HasPrefix(token, ProposerTokenPrefix) {
		return nil, ErrNotFound
	}
	var id string
	err := d.QueryRowContext(ctx,
		`SELECT id FROM proposer_tokens WHERE token_hash = ? AND revoked_at IS NULL`,
		hashToken(token)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	_, _ = d.ExecContext(ctx, `UPDATE proposer_tokens SET last_used_at = ? WHERE id = ?`, time.Now(), id)
	return d.proposerTokenByID(ctx, id)
}

func (d *DB) proposerTokenByID(ctx context.Context, id string) (*ProposerToken, error) {
	var t ProposerToken
	var used, revoked sql.NullTime
	err := d.QueryRowContext(ctx,
		`SELECT id, name, created_by, created_at, last_used_at, revoked_at FROM proposer_tokens WHERE id = ?`,
		id).Scan(&t.ID, &t.Name, &t.CreatedBy, &t.CreatedAt, &used, &revoked)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	if used.Valid {
		t.LastUsedAt = &used.Time
	}
	if revoked.Valid {
		t.RevokedAt = &revoked.Time
	}
	return &t, nil
}

// ListProposerTokens lists every proposer token, revoked ones included.
func (d *DB) ListProposerTokens(ctx context.Context) ([]ProposerToken, error) {
	rows, err := d.QueryContext(ctx, `SELECT id FROM proposer_tokens ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	out := make([]ProposerToken, 0, len(ids))
	for _, id := range ids {
		t, err := d.proposerTokenByID(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, nil
}

// RevokeProposerToken stops a proposer token. Its proposals stay, and a
// pending one can still be decided: revoking stops new asks, not old ones.
func (d *DB) RevokeProposerToken(ctx context.Context, id string) error {
	res, err := d.ExecContext(ctx,
		`UPDATE proposer_tokens SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, time.Now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateProposal records a proposal as pending.
func (d *DB) CreateProposal(ctx context.Context, tokenID, title, reason string, ops []ProposalOp, sync bool) (*Proposal, error) {
	title, reason = strings.TrimSpace(title), strings.TrimSpace(reason)
	if title == "" || reason == "" {
		return nil, fmt.Errorf("a proposal needs a title and a reason: the reason is what the approver decides on")
	}
	if len(ops) == 0 {
		return nil, fmt.Errorf("a proposal needs at least one op")
	}
	raw, err := json.Marshal(ops)
	if err != nil {
		return nil, err
	}
	id := ashid.New("prp")
	if _, err := d.ExecContext(ctx,
		`INSERT INTO proposals (id, token_id, title, reason, ops, sync) VALUES (?, ?, ?, ?, ?, ?)`,
		id, tokenID, title, reason, string(raw), sync); err != nil {
		return nil, fmt.Errorf("create proposal: %w", err)
	}
	return d.GetProposal(ctx, id)
}

const proposalColumns = `p.id, p.token_id, t.name, p.title, p.reason, p.ops, p.sync, p.state,
	p.created_at, p.decided_by, p.decided_at, p.note, p.result`

func scanProposal(r rowScanner) (*Proposal, error) {
	var p Proposal
	var ops, result string
	var decided sql.NullTime
	if err := r.Scan(&p.ID, &p.TokenID, &p.TokenName, &p.Title, &p.Reason, &ops, &p.Sync, &p.State,
		&p.CreatedAt, &p.DecidedBy, &decided, &p.Note, &result); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(ops), &p.Ops); err != nil {
		return nil, fmt.Errorf("proposal %s: ops: %w", p.ID, err)
	}
	if result != "" {
		if err := json.Unmarshal([]byte(result), &p.Result); err != nil {
			return nil, fmt.Errorf("proposal %s: result: %w", p.ID, err)
		}
	}
	if decided.Valid {
		p.DecidedAt = &decided.Time
	}
	return &p, nil
}

// GetProposal reads one proposal.
func (d *DB) GetProposal(ctx context.Context, id string) (*Proposal, error) {
	p, err := scanProposal(d.QueryRowContext(ctx,
		`SELECT `+proposalColumns+` FROM proposals p JOIN proposer_tokens t ON t.id = p.token_id WHERE p.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// ListProposals lists proposals, newest first. tokenID "" means every token.
func (d *DB) ListProposals(ctx context.Context, tokenID string) ([]Proposal, error) {
	q := `SELECT ` + proposalColumns + ` FROM proposals p JOIN proposer_tokens t ON t.id = p.token_id`
	var args []any
	if tokenID != "" {
		q += ` WHERE p.token_id = ?`
		args = append(args, tokenID)
	}
	q += ` ORDER BY p.created_at DESC, p.id DESC`
	rows, err := d.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Proposal
	for rows.Next() {
		p, err := scanProposal(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *p)
	}
	return out, rows.Err()
}

// RejectProposal decides a pending proposal against.
func (d *DB) RejectProposal(ctx context.Context, id, by, note string) error {
	return d.decide(ctx, id, ProposalPending, ProposalRejected, by, note, nil)
}

// ClaimProposal moves a pending proposal to applying, so exactly one approval
// runs it. ErrProposalDecided if it was not pending.
func (d *DB) ClaimProposal(ctx context.Context, id, by string) error {
	return d.decide(ctx, id, ProposalPending, ProposalApplying, by, "", nil)
}

// FinishProposal records how an applying proposal ended.
func (d *DB) FinishProposal(ctx context.Context, id string, ok bool, result []ProposalOpResult, note string) error {
	state := ProposalApplied
	if !ok {
		state = ProposalFailed
	}
	return d.decide(ctx, id, ProposalApplying, state, "", note, result)
}

func (d *DB) decide(ctx context.Context, id, from, to, by, note string, result []ProposalOpResult) error {
	var res sql.Result
	var err error
	switch {
	case result != nil:
		raw, merr := json.Marshal(result)
		if merr != nil {
			return merr
		}
		res, err = d.ExecContext(ctx,
			`UPDATE proposals SET state = ?, note = ?, result = ? WHERE id = ? AND state = ?`,
			to, note, string(raw), id, from)
	case by != "":
		res, err = d.ExecContext(ctx,
			`UPDATE proposals SET state = ?, decided_by = ?, decided_at = ?, note = ? WHERE id = ? AND state = ?`,
			to, by, time.Now(), note, id, from)
	default:
		res, err = d.ExecContext(ctx,
			`UPDATE proposals SET state = ?, note = ? WHERE id = ? AND state = ?`, to, note, id, from)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		if _, gerr := d.GetProposal(ctx, id); errors.Is(gerr, ErrNotFound) {
			return ErrNotFound
		}
		return ErrProposalDecided
	}
	return nil
}
