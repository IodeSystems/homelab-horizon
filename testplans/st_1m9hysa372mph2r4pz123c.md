# Test plan: st_1m9hysa372mph2r4pz123c

## The Account page's sign-in-as-a-person path

Type-checks the UI (including the new `?signin=person` route search and the
`embedded` LoginPage prop) and runs the new render selftest
`ui/src/components/account.render.selftest.tsx` through the real router. It
covers both judged scenarios: a VPN-admin/shared-token session is offered the
path (and taking it shows the normal login form), and a named session is not
offered it and sees its own settings — including under a stale
`?signin=person` link.

```sh produces=account-render.log inputs=ui/src/routes/account.tsx,ui/src/components/LoginPage.tsx,ui/src/components/account.render.selftest.tsx,ui/package.json
set -e
cd ui
[ -d node_modules ] || pnpm install --frozen-lockfile
pnpm exec tsc -b
pnpm run test:account-render > "$OUT/account-render.log" 2>&1
tail -5 "$OUT/account-render.log"
```

## The whole UI selftest chain still passes

The Account change touches `LoginPage` (new optional `embedded` prop, SSR-safe
SSO error read) and the `test` chain gains `test:account-render`. Every
existing selftest that runs through vite (every `test:*-render` step — these
compile and execute via vite, not node's TS loader) must stay green, plus the
new one.

The plain `pnpm test` chain cannot run to completion on this host: its
direct-`node *.ts` steps (`test:logic`, `test:nested`, …) fail with
`ERR_NO_TYPESCRIPT` — `/usr/bin/node` v22.22.1 is not compiled with
TypeScript support, and no other node exists on the host (block 3 below).
Those steps and their files are byte-identical to main and untouched by this
change; the failure precedes any test code.

```sh produces=ui-suite.log inputs=ui/src/components/LoginPage.tsx,ui/package.json
set -e
cd ui
: > "$OUT/ui-suite.log"
for t in $(sed -n 's/.*"\(test:[a-z-]*\)": "vite build --ssr.*/\1/p' package.json); do
  echo "== $t ==" >> "$OUT/ui-suite.log"
  pnpm run "$t" >> "$OUT/ui-suite.log" 2>&1
done
grep -c '^== ' "$OUT/ui-suite.log"
tail -3 "$OUT/ui-suite.log"
```

## Diagnosis: the `test:logic` failure is the node loader, not this change

The full `pnpm test` chain fails in its second step, `test:logic`, whose script
(`node src/components/drift/observation.selftest.ts`) and file are byte-identical
to main and untouched by this change; the error is node refusing the `.ts`
extension before any test code runs. This block records the node version and
whether the same failure hits every direct-`node *.ts` step in the chain, and
whether `--experimental-strip-types` is the difference.

```sh
set -e
node --version
command -v node
cd ui
echo "--- test:logic file as-is ---"
node src/components/drift/observation.selftest.ts 2>&1 | grep -m3 -E "Error|error|throw|code:" || true
echo "--- with --experimental-strip-types ---"
node --experimental-strip-types src/components/drift/observation.selftest.ts 2>&1 | grep -m3 -E "Error|error|throw|code:|passed" || true
echo "--- second direct-node step, test:nested ---"
node src/components/instances/declareNested.selftest.ts 2>&1 | grep -m3 -E "Error|error|throw|code:|passed" || true
echo "--- candidate nodes on this host ---"
which -a node nodejs 2>/dev/null || true
ls ~/.nvm/versions/node 2>/dev/null || true
ls /usr/local/bin 2>/dev/null | grep -i -E "^node|^tsx|^deno|^bun" || true
ls ~/.local/share/pnpm/node 2>/dev/null || true
```
