# Test plan: st_1maymmrghc9j8zme4hekdc

Format the counterfactual test file with gofmt (the landing refusal) and verify TestChildScriptListenAddrTie passes, including both seeded-fault subtests.

```sh produces=tie.log inputs=internal/server/hz_child_install_script_counterfactual_test.go
set -e -o pipefail
gofmt -d internal/server/hz_child_install_script_counterfactual_test.go || true
gofmt -w internal/server/hz_child_install_script_counterfactual_test.go
echo "--- gofmt -l after ---"
gofmt -l internal/server/hz_child_install_script_counterfactual_test.go
test -z "$(gofmt -l internal/server/hz_child_install_script_counterfactual_test.go)"
echo "gofmt clean check done"
go test ./internal/server/ -run 'TestChildScriptListenAddrTie' -count=1 -v 2>&1 | tee "$OUT/tie.log"
grep -q '^--- PASS: TestChildScriptListenAddrTie' "$OUT/tie.log" && echo TIE_PASS
```
