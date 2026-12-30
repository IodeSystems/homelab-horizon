# Research findings: livegate refusal remedy + plan.write ownership

Verified 2026-11-28 via three researcher sessions against the aw4 tree
(module `github.com/iodesystems/aw4` at `/home/nthalk/local/src/iodesystems/aw4`).
Supersedes the prior partial pass (seq 3929791).

## 1. Gate keyword scan

**File:** `internal/command/livegate.go` (87 lines)
**Entry:** `liveMachineDefinitionRefusal(node plan.Node) string` — lines 24–50

The scan lowercases `node.Title + "\n" + node.Body`, then for each machine in
`LiveMachines` (declared at `internal/command/triggers.go:15-17` as
`[]machine.Machine{machine.Sprint, machine.Maintenance, machine.RFX, machine.Overseer}`):

1. **`hasWord(text, name)`** (lines 76–87): whole-word match via `strings.FieldsFunc`
   on non-alphanumeric runes. A plan body citing "RFX" matches the "rfx" machine.
2. **`namesDefinitionChange(text)`** (lines 59–68): substring match against
   `definitionChangeWords` (lines 55–57): `["state", "transition", "guard", "hook", "timer", "setting"]`.
   Common plan prose triggers this.
3. **`namesMigration(text)`** (lines 70–74): substring match for `"migrat"`
   (covers migrate/migration/migrating/migrated). If present, the machine is skipped.

If all three pass (word present + definition-change word present + no "migrat"),
the gate fires and returns the refusal string.

**The false-positive mechanism (incident s_1m7j2btrk2netwk7t7wzjp):**
The plan body cited an RFX id and the token "RFX". `hasWord` matched "rfx"
(whole word, correct). `namesDefinitionChange` matched because plan prose
commonly contains "state", "transition", etc. `namesMigration` failed (no
"migrat" in the body). Result: false-positive refusal.

**Scope boundary:** The matching logic (lines 24–87) is owned by
p_1m7b3sdkg4jepw5nsn4w9k (issues i_1m7b3md7e80c3044md7tqd, i_1m76h55786g6w632wfm3eh).
This plan does NOT touch it.

## 2. Refusal composer

**File:** `internal/command/livegate.go`, lines 39–47

```go
return fmt.Sprintf(
    "plan: %s names a definition change to the %s machine "+
        "(a live machine with running instances) without naming a migration of its live "+
        "instances. Changing a live machine's definition — a state, transition, guard, "+
        "hook, timer, or a setting its timers read — changes its version hash, and "+
        "sameVersion then refuses every running instance started under the old hash. "+
        "Name the migration of the %s machine's live instances in the plan body, then "+
        "render feasible again.",
    node.ID, m.Name, m.Name)
```

Arguments: `node.ID`, `m.Name`, `m.Name`.

**Existing remedy clause:** lines 45–46:
"Name the migration of the %s machine's live instances in the plan body, then render feasible again."

**What Part 1 adds:** the specific trigger phrase from the text (so a citation
reads as a citation) and the reword-as-alternative move (drop the trigger
tokens from the body). The existing "name the migration" move stays.

### Test constraints (Part 1)

**File:** `internal/command/livegate_test.go` (94 lines)
**Test:** `TestFeasibleRefusesAPlanThatChangesALiveMachineWithoutAMigration` (lines 42–80)

Substring assertions at lines 61–65 — the refusal must contain ALL of:
- the plan id (`pl`)
- the machine name (lowercase: "sprint", "rfx", "maintenance")
- `"migration"`
- `"version hash"`
- `"feasible again"`

The other two tests in the file (`TestLiveGatePassesWhenTheBodyNamesTheMigration`,
`TestLiveGateOnlyFiresOnPlanNodes`) constrain the gate's logic, not the message text.

**Casing note:** `m.Name` is inserted into the template. The test asserts the
lowercase label. If `machine.RFX.Name` is "RFX" (capitalized), the lowercase
"rfx" assertion would fail — but the test is green on base, so `m.Name` is
almost certainly the lowercase form. The dev session should confirm when
rewriting the template.

## 3. plan.write ownership check

**File:** `internal/tool/plantasks.go`
**Function:** `planAnswersSession` — lines 87–204
**Caller:** `planWrite` at lines 215–241 (calls `planAnswersSession` at line 234)
**Shared by:** `plan.tasks` (line 258) and `plan.decompose`

### Pass branches (in order):

| Line | Condition | Notes |
|------|-----------|-------|
| 96 | `c.Node != "" && (target == c.Node \|\| own.Parent == target)` | Session's node is the target or its parent |
| 104 | `c.Session != "" && t.CreatedBy == c.Session` | Session created the plan |
| 120 | `primary(c.Delta)` where `primary(d)` = `d != "" && (t.Delta == d \|\| (t.Issue != "" && triaged(t.Issue) == d))` | Session's delta is the plan's primary ask |
| 123–127 | `c.Issue != "" && (t.Issue == c.Issue \|\| primary(triaged(c.Issue)))` | **The branch the incident hit** |
| 158–171 | Project-subject tech_lead lift: `c.Session != "" && c.Project.Name != "" && c.Delta == "" && c.Issue == "" && target == live[0] && s.Role == "tech_lead" && s.SubjectKind == orchestrator.OnProject && s.Subject == c.Project.Name` | Subject must be the PROJECT name, not an issue id |

### The incident's failure (settled 2026-11-28)

The incident session (s_1m7j2btrk2netwk7t7wzjp) was a **project-subject**
tech_lead session:

- `subject_kind = "project"`, `subject = "homelab-horizon"`, `role = "tech_lead"`
  (event seq 3084391, session.started)
- `c.Issue == ""`, `c.Delta == ""`, `c.Node == ""` → branches 96, 104, 120,
  123–127 are all skipped
- The lift at 158–171 was the only remaining pass path

**Why the lift refused — settled:**

The lift requires `live[0] == target`. At refusal time (2026-11-16 ~11:55),
there were TWO live implementation_plans on homelab-horizon:

| Plan | Created | Status | Position in `live` |
|------|---------|--------|--------------------|
| p_1m6zfjs8a7z4hmddkypbs1 | 2026-11-08 22:22 | feasible | **live[0]** |
| p_1m7j1jxt4cfa2vgm09km82 | 2026-11-16 03:23 | draft | live[1] |

The incident plan was **NOT live[0]**. The older feasible plan preceded it in
DAG iteration order. The lift failed on condition (5) `live[0] == target`,
not because the plan was a draft (a draft IS in `live` — it is not in
`Settled()`, not `Proposed`, not retired, not replaced, not a variant).

**Verbatim refusal** (event seq 3085801, kind=entry.appended,
payload->>'error', 462 chars):

> plan p_1m7j1jxt4cfa2vgm09km82 is an implementation_plan whose primary ask
> is issue i_1m7hs2aca5a29h6pqkdkm2, and this session answers nothing (no
> node, delta or issue); only a session on the plan's own ask may rewrite
> its prose or put work under it. Put your work on your own ask instead.
> Create a plan for your own request (plan.decompose kind=implementation_plan,
> no parent) and work under THAT plan, or leave p_1m7j1jxt4cfa2vgm09km82 to
> a session at that plan

The "session answers" argument is `"nothing (no node, delta or issue)"`
because the session has no node, delta, or issue. The plan's primary ask is
`issue i_1m7hs2aca5a29h6pqkdkm2`.

### What Part 2 changes (restated 2026-11-28)

The original proposal — credit `c.Issue == t.Issue` as ownership — does not
address the incident. The incident session has `c.Issue == ""`; it is
project-subject, not issue-subject.

**Corrected fix:** extend the project-subject tech_lead lift (lines 158–171)
to also pass when the target is a **draft** plan on the session's project,
not only when it is `live[0]`.

Rationale:
- The `live[0] == target` condition exists to prevent a project-subject
  tech_lead from overwriting another feature's settled plan (the S2 incident
  where a delta session used the lift to overwrite another feature's plan).
- A **draft** plan is one in composition — it has no settled ownership by
  another session. The project-subject tech_lead IS the one composing it.
- The guard's purpose is to stop a session from rewording a plan rooted in a
  DIFFERENT request. A project-subject tech_lead rewording a draft plan on
  its own project is the canonical owner acting on its own plan.

Concretely: in the lift branch, change the condition from
`live[0] == target` to `(live[0] == target || targetIsDraft(target))`,
where `targetIsDraft` checks the target plan's status. A session answering a
genuinely different request (different project, or a non-draft plan not at
live[0]) is still refused with the same message naming both asks.

### Test constraints (Part 2)

**File:** `internal/tool/plantasks_test.go`

| Test | Lines | What it pins |
|------|-------|-------------|
| `TestPlanAnswersSessionRefusesADeltaSessionAtTheOneLivePlan` | 763–807 | Delta-session on foreign live plan → refused. No-delta tech_lead → refused. |
| `TestPlanAnswersSessionLiftsForAProjectSubjectTechLead` | 811–845 | Project-subject tech_lead of own project → allowed. Other project → refused. Non-tech_lead → refused. |
| `TestADeltaSessionIsRefusedTheNamedPlanBesideAnIssuePlan` | 853–891 | Delta session on named plan beside an issue plan → refused. |

These pin **allow/refuse outcomes only**, not message text. The corrected
fix changes the lift's condition from `live[0] == target` to
`(live[0] == target || targetIsDraft(target))`. The existing tests:
- `TestPlanAnswersSessionLiftsForAProjectSubjectTechLead` (811–845) allows a
  project-subject tech_lead at `live[0]` — still passes (live[0] branch).
- The refuse cases in that test (other project, non-tech_lead) are unaffected
  by the draft condition.
- The new test must verify: project-subject tech_lead at a **draft** plan
  that is NOT live[0] → allowed (the incident case).
- The new test must also verify: project-subject tech_lead at a **non-draft**
  plan that is NOT live[0] → refused (the S2 case, must stay refused).

## 4. Refusal-message convention in aw4

Observed in both the livegate.go template and the plantasks.go refusal
(lines 191–196):

> The refusal names **what is wrong** (the machine + the missing migration,
> or the plan + the primary ask + what the session answers) and **what to do**
> (the remedy clause). It does NOT name the specific trigger phrase in the
> text, nor does it offer the reword-as-alternative move.

The plantasks.go refusal (lines 191–196):
```
"plan %s is an implementation_plan whose primary ask is %s, and this session answers %s; " +
"only a session on the plan's own ask may rewrite its prose or put work under it. " +
"Put your work on your own ask instead. Create a plan for your own request " +
"(plan.decompose kind=implementation_plan, no parent) and work under THAT plan, " +
"or leave %s to a session at that plan"
```

The "session answers" argument is `"nothing (no node, delta or issue)"`
(line 153) when all three are empty.

## 5. Files the dev tasks will touch

| Part | File | Lines | What changes |
|------|------|-------|-------------|
| 1 | `internal/command/livegate.go` | 39–47 | Extend the Sprintf template: add the trigger phrase and the reword move |
| 1 | `internal/command/livegate_test.go` | 42–80 | Add assertions for the new trigger-phrase and reword-move text |
| 2 | `internal/tool/plantasks.go` | 158–171 | Extend the project-subject tech_lead lift: change `live[0] == target` to `(live[0] == target \|\| targetIsDraft(target))` so a project-subject tech_lead can reword a draft plan on its own project, not only live[0] |
| 2 | `internal/tool/plantasks_test.go` | new test | Test that a project-subject tech_lead at a **draft** plan that is NOT live[0] can plan.write (the incident case), and that a project-subject tech_lead at a **non-draft** plan that is NOT live[0] is still refused (the S2 case) |

## 6. Out of scope (confirmed)

- `livegate.go:24-87` matching logic (hasWord/namesDefinitionChange/namesMigration)
  → owned by p_1m7b3sdkg4jepw5nsn4w9k
- `internal/command/triggers.go:15-17` LiveMachines declaration
  → not touched by this plan
- The dispatch prompts (sp_1m404t6360s8jyarb62ce6)
  → already carry the rule; nothing changes
