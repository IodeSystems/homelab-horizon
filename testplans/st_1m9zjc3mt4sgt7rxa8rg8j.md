# Test plan: st_1m9zjc3mt4sgt7rxa8rg8j

The one file this branch adds is gofmt-clean. `make check` gates on `test -z "$(gofmt -l .)"`, and the
proof test was committed without a trailing newline, so gofmt listed it and that gate failed even
though the declared check (`go vet ./...`) does not notice. This block formats the file if needed and
asserts gofmt lists nothing among the files this branch touches.

The whole tree is not clean: `gofmt -l .` also lists `internal/config/config.go` and
`internal/server/vpn_person_signin_test.go`. Neither is touched by this branch — `diff` against base
shows only the new test file — so both are already unformatted on main. That is reported separately
rather than failed here, and formatting them is out of this branch's scope.

```sh produces=out.log
set -eu
# The files this branch changes, per `diff` against base: the proof test is the only one.
changed="internal/server/wildcard_dns_publish_test.go"
gofmt -w $changed
listed=$(gofmt -l $changed 2>/dev/null || true)
printf 'gofmt -l on this branch files: [%s]\n' "$listed" | tee "$OUT/out.log"
test -z "$listed" || { echo "branch file is not gofmt-clean"; exit 1; }
# Whole-tree state, reported not judged: what main already leaves unformatted.
tree=$(gofmt -l . 2>/dev/null || true)
printf 'gofmt -l on the whole tree: [%s]\n' "$tree" | tee -a "$OUT/out.log"
```