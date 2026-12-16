# Test plan: st_1m9zjc3z9dd8yn0vqpwzvc

**The wildcard cert watch, alerted and listed.** Runs the spec's named test plus its two siblings in `internal/monitor`.

`TestWildcardRouteCertWatchedAlertedAndListedWithExpiry` builds the dun shape — zone `app.dun.iodesystems.com` with SSL on and `SubZones: ["*"]`, service `dun-app` proxying `*.app.dun.iodesystems.com` to `127.0.0.1:7490` — files a cert expiring in three days, and asserts: exactly one watch named `cert:*.app.dun.iodesystems.com` (no per-covered-name fan-out), `tlsChecks` still skips wildcards, the check reports warning with days left and the date, one ntfy push carrying the route, and `GetStatuses` lists the route with its expiry. Absence cases: no ntfy configured → same single check; no wildcard route → no check; SSL off → no check.

`TestWildcardCertWatchBoundaryAndAbsence` covers the boundary (outside the window stays ok, inside warns, expired fails, missing cert fails naming the path, a bare hostname is refused) and `TestWildcardCertWatchHonoursDisabledAutoChecks` the operator opt-out.

```sh produces=wildcard_cert.log inputs=internal/monitor/monitor.go,internal/monitor/wildcard_cert_test.go
set -eu
go test ./internal/monitor/ -run 'TestWildcardRouteCertWatchedAlertedAndListedWithExpiry|TestWildcardCertWatch' -v > "$OUT/wildcard_cert.log" 2>&1
grep -E '^(=== RUN|--- (PASS|FAIL)|ok|FAIL)' "$OUT/wildcard_cert.log" | tail -40
```
