# Credentials: what hz issues, and how each one is rotated

Written 2026-12-13, after the first real proposal leaked a service token to a
proposer and the question "do we have a rotation story?" had no single
answer. Every row is checked against the code, not recalled.

| Credential | Held by | Rotate | Old one dies |
|---|---|---|---|
| **Shared admin token** (`<config>.token`) | the operator's password manager, `~/.hz_config`, MCP clients | Settings → System → *Rotate the admin token*, or `OTP=<code> hz admin-token rotate`: named admin + current code, at once. Console: `homelab-horizon admin-token rotate`, then restart | at once (web, CLI); at restart (console) |
| Personal API token (`hz_pat_`) | a person's scripts | Account → API tokens: create a new one, revoke the old | on revoke |
| Proposer token (`hz_prop_`) | an agent | Proposals → *Who can propose*: revoke, mint again | on revoke |
| Service token (hz-client) | a service's deploy | its holder: `hz-client token roll` (`POST /api/token/roll`). An admin, without the token: the service's Integration dialog → *Rotate token* (`POST /api/v1/services/token/rotate`), which a proposal may also ask for | at once: one token per service after a roll |
| Build agent (`hzb_`) | a build host | mint again under the same name (`rotated: true`) | at once |
| hz instance (`hzi_`) | a nested hz | mint again (`POST /api/v1/machines/hz-token`): the stored digest is replaced | at once |
| Outside vantage probe token | a remote probe | a new token, saved on the vantage | when saved |
| Scrape token | Prometheus | Observability → rotate (`POST /api/v1/integration/scrape-token`) | at once; re-run `setup.sh` |
| WireGuard client key | a device | VPN → re-key, or the client's own self re-key | after the swap |

## The shared admin token is three things

`internal/server/admin_token_rotate.go`. Rotating it ends all three:

1. the bearer credential (login, MCP, hz-agent enrolment, backup download,
   hz CLI install);
2. the key that signs the shared-token session cookie. The cookie's signed
   value is the constant `"admin"`, and its 24h `MaxAge` is only advice to the
   browser, so a copied cookie works until the key changes. Rotation is what
   retires it;
3. what an in-flight HA join carries for its callback.

Named-user sessions and personal tokens are rows in the identity store, never
derived from this token, so a rotation leaves them alone
(`TestRotatedTokenRetiresTheOld`).

**The shared token cannot rotate itself**, and a person needs a current code
(the proposal approval gate, `approver` + `checkApprovalCode`): a leaked token
must not be able to lock its owner out
(`TestAdminTokenRotationNeedsAPersonAndACode`).

The token file is written atomically (temp file and rename) before the
running server starts answering to the new token, so a failed write leaves
the old token in force on disk and in memory.

Every read goes through `adminTok()` (rotation is concurrent with serving) and
every comparison through `adminTokenMatches()` (constant time; two login paths
used `==` before). `TestAdminTokenHasOneReaderAndOneComparison` scans the
package for either slipping back in.

## Not built

- **One Credentials page**: every credential with its age, last use and a
  rotate control. Today each lives on its own page.
- **Agent enrolment credentials**: no rotation path was found; needs a look.
- **A proposer reads only statuses** of what its approved proposal did (the
  leak this started from: `TestProposerNeverReadsASuccessfulResponse`). An
  admin sees the full responses.
