# Test plan: st_1ma0hvv6ae5npbn0zar5v1

TestEnrolSeedLoadsAsTheChildsConfig takes one of two branches on `exec.LookPath("jq")`: with jq it runs the install script's own merge program, without it the test edits the seed in Go. The two must hand `config.Load` the same config, or the test passes on a jq-equipped box and fails on one without — a box-level nondeterminism, not a product one. This block runs the test BOTH ways and requires both to pass: with jq on PATH, and with jq genuinely off PATH (an empty directory plus only the Go toolchain, so `command -v jq` finds nothing). Either run's exit status is the block's, so the block fails when the two branches disagree.

```sh produces=both.log inputs=internal/server/hz_child_install_script_test.go
set -euo pipefail
# A PATH with everything the test shells out to (bash, od, ...) EXCEPT jq: a
# symlink farm of every directory on PATH, minus jq itself.
mkdir -p "$OUT/nojq"
OLD="${PATH:-}"
for d in $(echo "$OLD" | tr ':' ' '); do
  [ -d "$d" ] || continue
  for f in "$d"/*; do
    b=$(basename "$f")
    [ "$b" = jq ] && continue
    [ -e "$f" ] && ln -sf "$f" "$OUT/nojq/$b" 2>/dev/null || true
  done
done
{
  echo "== jq visible: $(command -v jq || echo no)"
  go test ./internal/server/ -run 'TestEnrolSeedLoadsAsTheChildsConfig' -count=1 -v
  echo "== jq stripped: $(PATH="$OUT/nojq" command -v jq || echo no); bash: $(PATH="$OUT/nojq" command -v bash || echo no)"
  env PATH="$OUT/nojq" go test ./internal/server/ -run 'TestEnrolSeedLoadsAsTheChildsConfig' -count=1 -v
} 2>&1 | tee "$OUT/both.log"
grep -E '^(--- (PASS|FAIL)|ok|FAIL)' "$OUT/both.log"
```

The block above must be able to fail: without the fix, the jq-stripped branch hands `config.Load` a seed with no `listen_addr`, `config.Load` falls back to the default `":8080"`, and the VPN-listener assertion in `assertSeededHumanVPN` fails. This block removes the fix's one line — from a copy under `$OUT`, substituted into the compile with `go test -overlay` — runs the jq-stripped branch, and requires it to FAIL on that assertion. The pass condition is the test's name AND the assertion's own message, `hz's VPN listener` (`hz_child_install_script_test.go:557`), both present in the log — the name alone would also be satisfied by a failure on some other assertion, which would prove nothing about the fix. The checked-in file is only ever read, so no signal can leave the worktree dirty; the in-place `sed`/EXIT-trap that used to do this is gone. If `-overlay` does not substitute the file, the block fails loudly (no `--- FAIL:`), and that must be reported rather than answered with a write back into the tree.

```sh produces=counterfactual.log inputs=internal/server/hz_child_install_script_test.go
set -euo pipefail
F=internal/server/hz_child_install_script_test.go
mkdir -p "$OUT/nojq"
for d in $(echo "${PATH:-}" | tr ':' ' '); do
  [ -d "$d" ] || continue
  for f in "$d"/*; do
    b=$(basename "$f"); [ "$b" = jq ] && continue
    [ -e "$f" ] && ln -sf "$f" "$OUT/nojq/$b" 2>/dev/null || true
  done
done
# Mutate a copy: the checked-in file is only ever read.
cp "$F" "$OUT/mutated.go"
sed -i '/doc\["listen_addr"\] = /d' "$OUT/mutated.go"
printf '{"Replace":{"internal/server/hz_child_install_script_test.go":"%s"}}\n' "$(cd "$OUT" && pwd)/mutated.go" > "$OUT/overlay.json"
env PATH="$OUT/nojq" go test -overlay="$OUT/overlay.json" ./internal/server/ -run 'TestEnrolSeedLoadsAsTheChildsConfig' -count=1 -v > "$OUT/counterfactual.log" 2>&1 || true
tail -8 "$OUT/counterfactual.log"
grep -q -- '--- FAIL: TestEnrolSeedLoadsAsTheChildsConfig' "$OUT/counterfactual.log"
grep -q -- "hz's VPN listener" "$OUT/counterfactual.log"
```

The scoped condition must refuse a failure the prose does not name. This block mutates a second copy so that the test still fails — on the child-service assertion, which comes before `assertSeededHumanVPN` — and requires the test-name grep to match while the `hz's VPN listener` grep does NOT. Under `set -e` the block is green only when both hold: the first shows the run genuinely failed, the second shows the scoped condition would not have accepted it.

```sh produces=scoped-negative.log inputs=internal/server/hz_child_install_script_test.go
set -euo pipefail
F=internal/server/hz_child_install_script_test.go
mkdir -p "$OUT/nojq"
for d in $(echo "${PATH:-}" | tr ':' ' '); do
  [ -d "$d" ] || continue
  for f in "$d"/*; do
    b=$(basename "$f"); [ "$b" = jq ] && continue
    [ -e "$f" ] && ln -sf "$f" "$OUT/nojq/$b" 2>/dev/null || true
  done
done
# A DIFFERENT failure: the seed's service token is wrong, so the child-service
# assertion fails first and the VPN-listener message is never printed. The
# checked-in file is only ever read.
cp "$F" "$OUT/mutated-token.go"
sed -i 's/Services\[0\]\.Token = svcToken/Services[0].Token = "wrong-token"/' "$OUT/mutated-token.go"
grep -q -- '"wrong-token"' "$OUT/mutated-token.go"
printf '{"Replace":{"internal/server/hz_child_install_script_test.go":"%s"}}\n' "$(cd "$OUT" && pwd)/mutated-token.go" > "$OUT/overlay-token.json"
env PATH="$OUT/nojq" go test -overlay="$OUT/overlay-token.json" ./internal/server/ -run 'TestEnrolSeedLoadsAsTheChildsConfig' -count=1 -v > "$OUT/scoped-negative.log" 2>&1 || true
tail -8 "$OUT/scoped-negative.log"
grep -q -- '--- FAIL: TestEnrolSeedLoadsAsTheChildsConfig' "$OUT/scoped-negative.log"
if grep -q -- "hz's VPN listener" "$OUT/scoped-negative.log"; then
  echo "the scoped condition accepted a failure on a DIFFERENT assertion: it is not scoped"
  exit 1
fi
```