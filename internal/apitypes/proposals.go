package apitypes

import "encoding/json"

// Proposals: an agent stages a change with a proposer token; a person
// approves it with their one-time code, and only then does it run, through
// the same handlers and as that person. See internal/server/proposals.go.

const (
	ProposalsPath       = "/api/v1/proposals"
	ProposerTokensPath  = "/api/v1/proposer-tokens"
	ProposerTokenPrefix = "hz_prop_"
)

// ProposalOp is one request a proposal would make, exactly as it would be
// sent. Body is the request's JSON body.
type ProposalOp struct {
	Method string          `json:"method"`
	Path   string          `json:"path"`
	Body   json.RawMessage `json:"body,omitempty" tstype:"unknown"`
}

// ProposalCreateRequest is POST /api/v1/proposals, with a proposer token.
type ProposalCreateRequest struct {
	Title  string       `json:"title"`
	Reason string       `json:"reason"`
	Ops    []ProposalOp `json:"ops"`
	// Sync runs a sync after the ops apply. Omitted means true: a change that
	// is approved but not pushed to the gateway is the surprise to avoid.
	Sync *bool `json:"sync,omitempty"`
}

// ProposalOpResult is what one op answered when it ran.
type ProposalOpResult struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
}

// ProposalResp is one proposal.
type ProposalResp struct {
	ID         string             `json:"id"`
	ProposedBy string             `json:"proposedBy"` // the proposer token's name
	Title      string             `json:"title"`
	Reason     string             `json:"reason"`
	Ops        []ProposalOp       `json:"ops"`
	Sync       bool               `json:"sync"`
	State      string             `json:"state"` // pending | rejected | applying | applied | failed
	CreatedAt  string             `json:"createdAt"`
	DecidedBy  string             `json:"decidedBy,omitempty"`
	DecidedAt  string             `json:"decidedAt,omitempty"`
	Note       string             `json:"note,omitempty"`
	Result     []ProposalOpResult `json:"result,omitempty"`
	// Preview is what approving would change, computed now against the live
	// config, for a pending proposal shown to an admin. Only service adds are
	// simulated; PreviewNote says where the preview stopped or what would fail.
	// It is a forecast: the handlers check again at approval.
	Preview     []PendingItem `json:"preview,omitempty"`
	PreviewNote string        `json:"previewNote,omitempty"`
	// SyncStarted says whether approving started a sync (false if one was
	// already running, or the proposal asked for none). Only on the answer
	// to an approval.
	SyncStarted bool `json:"syncStarted,omitempty"`
}

// ProposalListResp is GET /api/v1/proposals.
type ProposalListResp struct {
	Proposals []ProposalResp `json:"proposals"`
}

// ProposalApproveRequest is POST /api/v1/proposals/<id>/approve. Code is the
// approver's CURRENT one-time code, asked for here even when the session
// already passed MFA at login: approving is the act the code stands behind.
type ProposalApproveRequest struct {
	Code string `json:"code"`
}

// ProposalRejectRequest is POST /api/v1/proposals/<id>/reject.
type ProposalRejectRequest struct {
	Note string `json:"note"`
}

// ProposerTokenResp is one proposer token. The token itself is only ever in
// ProposerTokenCreateResp.
type ProposerTokenResp struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	CreatedBy  string `json:"createdBy"`
	CreatedAt  string `json:"createdAt"`
	LastUsedAt string `json:"lastUsedAt,omitempty"`
	RevokedAt  string `json:"revokedAt,omitempty"`
}

// ProposerTokenListResp is GET /api/v1/proposer-tokens.
type ProposerTokenListResp struct {
	Tokens []ProposerTokenResp `json:"tokens"`
}

// ProposerTokenCreateRequest is POST /api/v1/proposer-tokens.
type ProposerTokenCreateRequest struct {
	Name string `json:"name"`
}

// ProposerTokenCreateResp carries the token, once.
type ProposerTokenCreateResp struct {
	Token string            `json:"token"`
	Meta  ProposerTokenResp `json:"meta"`
}

// ProposerTokenRevokeRequest is POST /api/v1/proposer-tokens/revoke.
type ProposerTokenRevokeRequest struct {
	ID string `json:"id"`
}
