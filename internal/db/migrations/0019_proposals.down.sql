-- Reverse 0019. LOSES every proposal and every proposer token. Run this only
-- to test that it runs.

DROP TRIGGER IF EXISTS proposals_no_delete;
DROP TRIGGER IF EXISTS proposals_decision_final;
DROP TRIGGER IF EXISTS proposals_transitions;
DROP TRIGGER IF EXISTS proposals_what_is_fixed;
DROP INDEX IF EXISTS proposals_state;
DROP TABLE IF EXISTS proposals;
DROP TRIGGER IF EXISTS proposer_tokens_no_delete;
DROP TABLE IF EXISTS proposer_tokens;
