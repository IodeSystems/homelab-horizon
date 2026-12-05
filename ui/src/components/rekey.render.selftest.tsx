/**
 * The self re-key page (`/rekey`), rendered, state by state — and that it
 * renders through the real router WITHOUT a session: a VPN client that is not
 * an admin has no session, and its owner still re-keys it.
 *
 * Same harness as invite.render.selftest.tsx. Names and keys are placeholders.
 */
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider, createRouter, createMemoryHistory } from "@tanstack/react-router";
import { ThemeProvider } from "@mui/material/styles";
import type { ReactElement } from "react";
import baseTheme from "../theme";
import { routeTree } from "../routeTree.gen";
import { RekeyView, type KeySource, type RekeyState } from "../routes/rekey";
import { isPublicRoute } from "../routes/__root";
import { ConfigHandoff, tunnelFileName } from "./invite/ConfigHandoff";

let failures = 0;
let checks = 0;
function check(ok: boolean, what: string): void {
  checks += 1;
  if (!ok) {
    failures += 1;
    console.log(`  FAIL  ${what}`);
  }
}

const textOf = (html: string) =>
  html
    .replace(/<style[^>]*>[\s\S]*?<\/style>/g, " ")
    .replace(/<[^>]*>/g, " ")
    .replace(/&#x27;/g, "'")
    .replace(/&quot;/g, '"')
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/\s+/g, " ");

function draw(el: ReactElement): { html: string; text: string } {
  const html = renderToStaticMarkup(<ThemeProvider theme={baseTheme}>{el}</ThemeProvider>);
  return { html, text: textOf(html) };
}

const OLD = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=";
const NEW = "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=";
const status = { name: "carl-laptop", address: "10.100.0.3", publicKey: OLD, owner: "carl" };

const view = (state: RekeyState, o: { source?: KeySource; publicKey?: string; username?: string; code?: string } = {}) =>
  draw(
    <RekeyView
      state={state}
      source={o.source ?? "app"}
      onSource={() => {}}
      publicKey={o.publicKey ?? ""}
      onPublicKey={() => {}}
      username={o.username ?? "carl"}
      onUsername={() => {}}
      code={o.code ?? ""}
      onCode={() => {}}
      onStage={() => {}}
    />,
  );

const stageButtonDisabled = (html: string) => /<button[^>]*disabled[^>]*>Stage new key</.test(html);

console.log("VPN self re-key — rendered");

console.log("· off the VPN, and ready");
{
  check(view({ kind: "offvpn" }).text.includes("while it is connected to the VPN"), "off the VPN: says to open it through the tunnel");
  const ready = view({ kind: "ready", status });
  check(ready.text.includes("carl-laptop") && ready.text.includes("10.100.0.3") && ready.text.includes("AQEBAQEB…"), "names the device, address and current key");
  check(ready.text.includes("this device is carl's"), "says whose device it is");
  check(ready.text.includes("hz gets only its public half"), "says the private key stays on the device");
  check(stageButtonDisabled(ready.html), "no stage without a key and a code");
  const bad = view({ kind: "ready", status }, { publicKey: "not-a-key", code: "123456" });
  check(bad.text.includes("44 characters of base64") && stageButtonDisabled(bad.html), "a malformed key is called out, and cannot be staged");
  const good = view({ kind: "ready", status }, { publicKey: NEW, code: "123456" });
  check(!stageButtonDisabled(good.html), "a key and a code: stage is enabled");
  const browser = view({ kind: "ready", status }, { source: "browser", code: "123456" });
  check(!browser.text.includes("New PUBLIC key") && !stageButtonDisabled(browser.html), "key made here: no key field needed");
  const err = view({ kind: "ready", status, error: "That username and code do not authorize re-keying this device." });
  check(err.text.includes("do not authorize"), "the server's refusal is shown");
  const pending = view({ kind: "ready", status: { ...status, pending: { publicKey: NEW, by: "carl", expiresAt: "2026-12-04T23:00:00Z" } } });
  check(pending.text.includes("already staged") && pending.text.includes("replaces it"), "an earlier staging is shown, and what staging again does");
}

console.log("· staged, and done");
{
  const staged = {
    ok: true,
    name: "carl-laptop",
    address: "10.100.0.3",
    pending: { publicKey: NEW, by: "carl", expiresAt: "2026-12-04T23:00:00Z" },
    config: "[Interface]\nPrivateKey = <PRIVATE_KEY_FROM_THIS_DEVICE>\n",
  };
  const app = view({ kind: "staged", status, staged });
  check(app.text.includes("save the tunnel") && app.text.includes("Waiting for the new key's first connection"), "app key: what to do next, and that it is waiting");
  check(!app.text.includes("Download"), "app key: no config to download");
  const made = view({ kind: "staged", status, staged, config: "[Interface]\nPrivateKey = SECRET-ON-THIS-PAGE\n" });
  check(made.text.includes("SECRET-ON-THIS-PAGE") && made.text.includes("Download carl-laptop.conf") && made.text.includes("Save this now"), "browser key: the filled config, once, with a download");
  const done = view({ kind: "done", name: "carl-laptop", publicKey: NEW });
  check(done.text.includes("Done.") && done.text.includes("old key no longer connects"), "done says the old key is gone");
}

console.log("· the config hand-off, for a phone");
{
  check(tunnelFileName("carl-laptop") === "carl-laptop.conf", "a short name is the file name");
  check(tunnelFileName("carl's android phone 2") === "carl-s-android-.conf", "a long or odd name is cut to what the WireGuard app takes (15)");
  const h = draw(<ConfigHandoff name="carl-android-2" config={"[Interface]\nPrivateKey = K\n"} qrSvg='<svg data-qr="1"></svg>' />);
  check(/data-config-download[^>]*>Download carl-android-2\.conf/.test(h.html) || h.text.includes("Download carl-android-2.conf"), "download first, named for the app");
  check(h.text.includes("Import from file or archive"), "says how the app imports it");
  check(h.text.includes("Show QR code (for another device to scan)"), "the QR waits behind a button");
  check(/white-space:\s*pre-wrap/.test(h.html) && /word-break:\s*break-all/.test(h.html), "the config text wraps on a phone");
}

console.log("· /rekey renders without a session, through the real router");
{
  check(isPublicRoute("/rekey") && !isPublicRoute("/rekey/x"), "public route rule");
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(["auth", "status"], { authenticated: false });
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: ["/rekey"] }) });
  await router.load();
  const text = textOf(
    renderToStaticMarkup(
      <QueryClientProvider client={qc}>
        <ThemeProvider theme={baseTheme}>
          <RouterProvider router={router as never} />
        </ThemeProvider>
      </QueryClientProvider>,
    ),
  );
  check(text.includes("Re-key this VPN device"), "the re-key page, not the login");
  check(!/Sign in|Password/i.test(text), "no login form");
}

console.log(`rekey.render.selftest: ${checks - failures}/${checks} passed`);
if (failures > 0) process.exit(1);
