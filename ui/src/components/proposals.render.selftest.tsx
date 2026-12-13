/**
 * `/proposals`, RENDERED through the real router at phone width — same
 * technique as `services.render.selftest.tsx`.
 *
 * Pins: a pending proposal shows what it would do (title, reason, who asked,
 * every request with its body) and asks for a code to approve; a decided one
 * says who decided and, when it failed, what the failing request answered; the
 * sidebar counts what is waiting.
 *
 * Names are placeholders — homelab-horizon is public.
 */
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider, createRouter, createMemoryHistory } from "@tanstack/react-router";
import { ThemeProvider, createTheme } from "@mui/material/styles";
import baseTheme from "../theme";
import { routeTree } from "../routeTree.gen";

let failures = 0;
let checks = 0;

function check(ok: boolean, what: string): void {
  checks += 1;
  if (!ok) {
    failures += 1;
    console.log(`  FAIL  ${what}`);
  }
}

function seeded(): QueryClient {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false, staleTime: Infinity } },
  });
  qc.setQueryData(["auth", "status"], { authenticated: true, username: "ops", role: "admin", configPrimary: true });
  qc.setQueryData(["projects"], []);
  qc.setQueryData(["environments"], []);
  qc.setQueryData(["settings"], { config: {} });
  qc.setQueryData(["proposer-tokens"], {
    tokens: [{ id: "ptk_1", name: "claude", createdBy: "ops", createdAt: "2026-12-01T00:00:00Z" }],
  });
  qc.setQueryData(["proposals"], {
    proposals: [
      {
        id: "prp_pending",
        proposedBy: "claude",
        title: "beta route for dun",
        reason: "the dun session asked for a staging route",
        ops: [
          {
            method: "POST",
            path: "/api/v1/services/add",
            body: { name: "dun-beta", domains: ["beta.example.com"], proxy: { backend: "192.168.1.160:7491" } },
          },
        ],
        sync: true,
        state: "pending",
        createdAt: "2026-12-13T00:00:00Z",
        preview: [
          {
            kind: "service",
            name: "dun-beta",
            change: "added",
            fields: [{ path: "proxy.backend", after: "192.168.1.160:7491" }],
          },
        ],
        previewNote: "the preview stops at request 2 (POST /api/v1/domains/ssl/add): only service adds are simulated; its body above is what runs",
      },
      {
        id: "prp_failed",
        proposedBy: "claude",
        title: "second route",
        reason: "r",
        ops: [{ method: "POST", path: "/api/v1/services/add", body: { name: "x" } }],
        sync: false,
        state: "failed",
        createdAt: "2026-12-12T00:00:00Z",
        decidedBy: "ops",
        decidedAt: "2026-12-12T01:00:00Z",
        note: "op 1 failed (400); the 0 op(s) before it applied and stay applied",
        result: [{ status: 400, body: '{"error":"Name and domains required"}' }],
      },
    ],
  });
  return qc;
}

const phoneTheme = createTheme(baseTheme, {
  components: {
    MuiUseMediaQuery: {
      defaultProps: { ssrMatchMedia: (q: string) => ({ matches: q.includes("max-width") }) },
    },
  },
});

async function at(path: string, theme = baseTheme): Promise<{ html: string; text: string }> {
  const router = createRouter({
    routeTree,
    history: createMemoryHistory({ initialEntries: [path] }),
  });
  await router.load();
  const html = renderToStaticMarkup(
    <QueryClientProvider client={seeded()}>
      <ThemeProvider theme={theme}>
        <RouterProvider router={router as never} />
      </ThemeProvider>
    </QueryClientProvider>,
  );
  const text = html
    .replace(/<style[^>]*>[\s\S]*?<\/style>/g, " ")
    .replace(/<[^>]*>/g, " ")
    .replace(/&#x27;/g, "'")
    .replace(/&quot;/g, '"')
    .replace(/&amp;/g, "&")
    .replace(/\s+/g, " ");
  return { html, text };
}

console.log("proposals — a pending proposal shows what it would do and asks for a code");
{
  const r = await at("/proposals", phoneTheme);
  check(r.html.includes('data-proposal="prp_pending"'), "the pending proposal is on the page");
  check(r.text.includes("beta route for dun") && r.text.includes("the dun session asked for a staging route"), "with its title and reason");
  check(r.text.includes("proposed by claude"), "…who asked");
  check(r.text.includes("/api/v1/services/add"), "…and the request it would make");
  check(r.html.includes('autoComplete="one-time-code"') && r.html.includes('inputMode="numeric"'), "the code field is a one-time-code field, numeric on a phone");
  const approveBtn = r.html.match(/<button[^>]*type="submit"[^>]*>(?:(?!<\/button>).)*Approve/)?.[0] ?? "";
  check(approveBtn !== "" && /\sdisabled=""/.test(approveBtn), `Approve waits for a code (${approveBtn ? "found the button" : "no button found"})`);
  check(r.text.includes("A sync follows"), "it says a sync follows");
  check(r.html.includes("data-proposal-preview") && r.text.includes("added service dun-beta"), "the forecast says what approving would add");
  check(r.text.includes("proxy.backend") && r.text.includes("the preview stops at request 2"), "…field by field, and where the forecast stops");
  // The previewed request's raw body is folded (the preview says it plainly);
  // the one the preview stopped at is open, because nothing else explains it.
  check(!r.text.includes('"backend": "192.168.1.160:7491"'), "a previewed request starts folded");
  check(r.text.includes("Nothing waiting") === false, "…and does not also say nothing is waiting");
}
console.log("proposals — a failed one says who decided and what broke");
{
  const r = await at("/proposals", phoneTheme);
  check(r.html.includes('data-proposal="prp_failed"'), "the failed proposal is listed under Decided");
  check(r.text.includes("approved by ops"), "…naming who approved it");
  check(r.text.includes("op 1 failed (400)"), "…and the note saying where it stopped");
  check(r.text.includes("Name and domains required"), "…and opens on what the failing request answered");
}
console.log("proposals — the sidebar counts what is waiting");
{
  const r = await at("/proposals");
  check(r.html.includes('data-proposals-pending="1"'), "the Proposals entry carries a count of 1");
}
console.log("proposals — who can propose");
{
  const r = await at("/proposals", phoneTheme);
  check(r.html.includes('data-proposer-token="claude"'), "the proposer token is listed");
  check(!r.text.includes("hz_prop_"), "…and no token value is on the page");
}


console.log("proposals — the page starts with the shared header");
{
  const r = await at("/proposals", phoneTheme);
  check((r.html.match(/data-page-header/g) ?? []).length === 1, "exactly one PageHeader");
  check((r.html.match(/<h1[ >]/g) ?? []).length === 1 && /<h1[^>]*>Proposals<\/h1>/.test(r.html), "and one h1, the page's title");
}

console.log(`${checks - failures}/${checks} passed`);
if (failures > 0) process.exit(1);
