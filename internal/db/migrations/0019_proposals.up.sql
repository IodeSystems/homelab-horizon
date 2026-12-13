-- Proposals: an agent stages a change, a person approves it with their code.
--
-- A PROPOSER TOKEN is its own record, not an api_tokens row with a flag. A
-- personal token IS its user (it carries their role, and RoleAdmin is the only
-- role), so a "propose-only" bit on api_tokens would be one forgotten check
-- away from full admin. A proposer token lives in a table the admin lookup
-- never reads, under a prefix currentUser never accepts: it cannot
-- authenticate as anyone, by construction.
--
-- A PROPOSAL holds the requests it would make (ops: JSON [{method, path,
-- body}]), never their effect. Nothing is applied until approval, and then
-- through the same handlers, as the approving user, so every check those
-- handlers make runs at the moment it matters.
--
-- Lifecycle: pending -> rejected, or pending -> applying -> applied | failed.
-- 'applying' is the claim: one approval wins, a second sees it is no longer
-- pending. Once decided, a proposal's decision and outcome are fixed by
-- trigger, and nothing is ever deleted: the list is the audit trail.

CREATE TABLE proposer_tokens (
    id           TEXT PRIMARY KEY,
    token_hash   TEXT NOT NULL UNIQUE,
    -- The admin who minted it, by username, as a record. Not a foreign key: a
    -- proposer token acts as nobody, so it does not die with its minter, and
    -- a cascade would have to delete the proposals that name it, which are
    -- never deleted. Revoking is the way to stop one.
    created_by   TEXT NOT NULL CHECK (created_by <> ''),
    name         TEXT NOT NULL CHECK (name <> ''),
    created_at   TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_used_at TIMESTAMP,
    revoked_at   TIMESTAMP
);

CREATE TABLE proposals (
    id            TEXT PRIMARY KEY,
    token_id      TEXT NOT NULL REFERENCES proposer_tokens (id),
    title         TEXT NOT NULL CHECK (title <> ''),
    reason        TEXT NOT NULL CHECK (reason <> ''),
    ops           TEXT NOT NULL CHECK (json_valid(ops) AND json_array_length(ops) >= 1),
    sync          INTEGER NOT NULL DEFAULT 1 CHECK (sync IN (0, 1)),
    state         TEXT NOT NULL DEFAULT 'pending'
                  CHECK (state IN ('pending', 'rejected', 'applying', 'applied', 'failed')),
    created_at    TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    decided_by    TEXT NOT NULL DEFAULT '',
    decided_at    TIMESTAMP,
    note          TEXT NOT NULL DEFAULT '',
    -- JSON [{status, body}] per op that ran; '' until applied or failed.
    result        TEXT NOT NULL DEFAULT ''
);

CREATE TRIGGER proposer_tokens_no_delete BEFORE DELETE ON proposer_tokens
BEGIN
    SELECT RAISE(ABORT, 'a proposer token is revoked, never deleted: its proposals name it');
END;

CREATE INDEX proposals_state ON proposals (state, created_at);

CREATE TRIGGER proposals_what_is_fixed BEFORE UPDATE OF id, token_id, title, reason, ops, sync, created_at ON proposals
BEGIN
    SELECT RAISE(ABORT, 'a proposal''s content is fixed once proposed: approve or reject what was asked, or propose again');
END;

CREATE TRIGGER proposals_transitions BEFORE UPDATE OF state ON proposals
WHEN NOT (
    (OLD.state = 'pending'  AND NEW.state IN ('rejected', 'applying')) OR
    (OLD.state = 'applying' AND NEW.state IN ('applied', 'failed'))
)
BEGIN
    SELECT RAISE(ABORT, 'proposal state moves pending -> rejected, or pending -> applying -> applied | failed, and never back');
END;

CREATE TRIGGER proposals_decision_final BEFORE UPDATE OF decided_by, decided_at, note, result ON proposals
WHEN OLD.state IN ('rejected', 'applied', 'failed')
BEGIN
    SELECT RAISE(ABORT, 'a decided proposal is final');
END;

CREATE TRIGGER proposals_no_delete BEFORE DELETE ON proposals
BEGIN
    SELECT RAISE(ABORT, 'proposals are never deleted: the list is the record of what was asked and who decided');
END;
