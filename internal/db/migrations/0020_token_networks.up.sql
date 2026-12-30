-- A token can be locked to the networks it may be used from.
--
-- NULL means no lock: usable from anywhere, as every token was before this
-- column existed. A lock is a comma-separated list of CIDR prefixes in their
-- canonical form ("10.0.0.0/24,192.168.1.160/32"). An empty string is never
-- written: "no networks" and "no opinion" must not share a spelling
-- (CLAUDE.md #2), and a lock that unexpectedly reads empty or unparsable is
-- refused at lookup rather than taken for "anywhere".
ALTER TABLE api_tokens ADD COLUMN allowed_nets TEXT;
