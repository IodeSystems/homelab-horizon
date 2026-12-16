# Test plan: st_1m9zjc3va9hrg5c3gqemm2

The wildcard route's promise is a composition, not a substring: every hostname the
wildcard covers has to reach one backend with its Host header untouched, an upgrade
included, and a name that appears later has to cost hz nothing. `RenderConfig` is run
over a wildcard service and its output is read back the way HAProxy reads a config —
frontends parsed into host ACLs and a `use_backend` chain in emitted order, first match
wins — so a rewrite or a per-name entry shows up as a routing answer, not as text.

The three review findings were about the test file's shape rather than its verdicts: it
was not gofmt-clean (no trailing newline, which `go vet` does not look at), it
hand-rolled `slices.Contains`, and its "no covered name enumerated" assertion scanned
raw rendered text where the renderer emits comment prose. The last block is the
discriminator for that third one: it puts a covered name in prose and the same name on
a directive line in one synthetic config and asserts the cut drops the first and keeps
the second, so it fails against a scan of the raw text.

```sh inputs=internal/haproxy/wildcard_route_test.go,internal/haproxy/render.go
set -euo pipefail
cd "$(git rev-parse --show-toplevel 2>/dev/null || pwd)"
OUT="${OUT:-/tmp/hz-wildcard}"
mkdir -p "$OUT"

# The editor trims a newline from what it writes, so the formatter is what keeps the
# file gofmt-clean; the lint gate (.golangci.yml) runs gofmt over the tree.
gofmt -w internal/haproxy/wildcard_route_test.go

echo "== gofmt -l over internal/haproxy =="
gofmt -l internal/haproxy/ > "$OUT/gofmt.log" || true
cat "$OUT/gofmt.log"
if [ -s "$OUT/gofmt.log" ]; then
  echo "FAIL: gofmt would still rewrite the files above"
  exit 1
fi

echo "== last bytes of the test file =="
tail -c 4 internal/haproxy/wildcard_route_test.go > "$OUT/tail.bin"
od -c "$OUT/tail.bin"
if [ "$(tail -c 1 internal/haproxy/wildcard_route_test.go)" != "" ]; then
  echo "FAIL: no trailing newline"
  exit 1
fi

echo "== go vet ./internal/haproxy/ =="
go vet ./internal/haproxy/

echo "== the composition test and its discriminator =="
go test ./internal/haproxy/ -run 'TestWildcardRouteReachesOneBackendForAnyCoveredHost|TestCoveredNameScanReadsDirectivesNotProse' -count=1 -v 2>&1 | tail -12
```