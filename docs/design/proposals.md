# Proposals: an agent proposes, a person approves

Status: built on `feat/proposals` (2026-12-13). Not released.

## The problem

An agent working for the operator (a Claude session, a script) often knows
exactly what hz change is wanted: a route, a certificate, a backend move. The
operator's account needs a one-time code on every request, and an agent must
not hold that code. Until now the choice was:

- the agent asks the operator to type the commands, or
- the operator does it in the UI.

On a phone, both are slow.

A proposal splits the two halves. The agent writes the change down, and the
person approves it with their code from wherever they are.

## The shape

| | Proposer | Approver |
|---|---|---|
| Credential | proposer token `hz_prop_…` (`proposer_tokens`) | the person's own account and their **current** one-time code |
| Can | file a proposal; read its own | read every proposal; approve or reject |
| Cannot | change anything, read config, approve | approve with the shared admin token (not a person), or with a code already used |

A proposal is a title, a reason, and a list of requests: `{method, path, body}`.
Each request must go to an endpoint on `proposalOps`
(`internal/server/proposals.go`). The list holds additive changes only:

- `POST /api/v1/services/add`
- `POST|PUT /api/v1/services/edit`
- `POST /api/v1/services/assign`
- `POST /api/v1/domains/ssl/add`

Filing a proposal changes no config.

When a person approves, hz:

1. checks the allowlist again;
2. checks their code (a code works once; 5 wrong codes lock approving for 15 minutes);
3. claims the proposal (`pending → applying`, so exactly one approval runs it);
4. replays each request, in order, through the same handler chain hz serves, as
   the approver, and stops at the first one that fails;
5. records what each request answered (`applied` or `failed`, with a note saying
   what ran and what did not);
6. starts a sync, unless the proposal asked for none.

Notifications go to ntfy when a proposal is filed and when it is decided.

## Why replay, not a stored diff

A stored diff would be a second answer: it could disagree with what the
handlers would do by the time anyone approves it (CLAUDE.md #8). Replaying the
requests means every check the handlers make runs at the moment it matters:

- placement
- duplicate domains
- reserved ports
- the non-primary guard

It also means the audit names the person who approved, not the agent.

The **preview** is the forecast shown before approval. It runs a proposal's
service adds against a copy of the live config, using the add handler's own
steps, and diffs the result with the pending view's `diffConfig`. It stops at
the first request it cannot simulate, or that would fail, and says so.
`TestProposalPreviewMatchesWhatApplies` holds the forecast to what approval
then really changes.

## Where it is enforced

| Rule | Enforced by |
|---|---|
| A proposer token holds no authority | separate table and prefix; `currentUser` never resolves it. `TestProposerTokenIsNotAPersonalToken` (db) and `TestProposerTokenHoldsNoAuthority` (every allowlisted endpoint refuses it, as do the service list and the token mint). Positive control: a `currentUser` that resolves a proposer token fails the second test |
| Nothing applies without the approver's current code | `TestProposalAppliesOnlyOnApproval` (no code, a wrong code, the proposer itself) and `TestApprovalCodeWorksOnce`. Positive control: skipping the code check fails both |
| The shared admin token cannot decide | `TestSharedAdminTokenCannotDecide` |
| Acting as the approver happens only in the replay | `approverKey{}` is constructed only in `replayProposalOp` and read only in `currentUser`. `TestApproverKeyIsSetOnlyByTheReplay` parses the package to check |
| A proposal's content is fixed once filed, and its decision once made | triggers in migration `0019` (`TestProposalTriggers`) |
| Proposals and proposer tokens are never deleted | triggers in `0019`. Revoking a token stops new proposals; its existing proposals stay |

## How it relates to "the one authority" (CLAUDE.md)

CLAUDE.md says every approval gate gates one authority against itself, and
that no new gate should be added until that is settled.

A proposal is not that kind of gate. The proposer holds no authority at all.
The approver is the one authority, and it acts only with a second factor
presented at the moment of approval. Whether this settles the Tier 1 question
or is a separate mechanism is the operator's call. **CLAUDE.md is not edited
by this change.**

## Using it

```sh
# operator, once: mint a token for the agent
hz proposal token create claude          # prints hz_prop_… once

# agent
HZ_TOKEN=hz_prop_… hz proposal submit beta-route.json   # prints the id
HZ_TOKEN=hz_prop_… hz proposal wait prp_…               # exits 0 when applied

# operator: Proposals page in the UI, or
OTP=<code> hz proposal approve prp_…
```

## Not yet

- **Edits are not previewed.** The edit handler's logic is inline, and copying
  it would make a second answer. Pull it into a pure function shared by the
  handler and the preview, as a separate refactor that changes no behaviour.
- **No deploy proposals.** A deploy runs off-box (`bin/deploy` over SSH) and is
  not an hz API call. Proposing one needs hz to run a deploy itself, which
  CLAUDE.md #1 and #13 bound tightly. That is a design question, not an
  allowlist entry.
- **A partial failure is not rolled back.** The requests before the failing one
  stay applied, and the note says which. Rollback would need the handlers'
  side effects (DNS, certificates) to be undoable.
