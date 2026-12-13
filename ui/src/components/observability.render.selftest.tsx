/**
 * `/observability` › Exporters on a phone, RENDERED through the real router —
 * same technique as `services.render.selftest.tsx`.
 *
 * Pins: below `md` each exporter is a card (the seven-column table ran ~750px
 * wide on a 390px screen), the card still carries everything the row did, and
 * a desktop still gets the table.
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
  qc.setQueryData(["auth", "status"], {
    authenticated: true,
    username: "ops",
    role: "admin",
    configPrimary: true,
  });
  qc.setQueryData(["projects"], []);
  qc.setQueryData(["environments"], []);
  qc.setQueryData(["settings"], { config: {} });
  qc.setQueryData(["topology"], {
    hosts: [{ name: "box-a", ip: "10.0.0.5" }],
    selfHost: { name: "self", ip: "10.0.0.1" },
    exporters: [
      { job: "node-exporter", mode: "port", port: 9100, hosts: ["box-a", "box-b"] },
      { job: "static-thing", mode: "static", targets: ["10.0.0.9:9999"], path: "/probe" },
    ],
    targets: [
      { job: "node-exporter", address: "10.0.0.5:9100", path: "/metrics", alive: true },
      { job: "node-exporter", address: "10.0.0.6:9100", path: "/metrics", alive: false },
    ],
    knownHosts: [],
    scrapeExclusions: [],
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

console.log("observability — on a phone, exporters are cards");
{
  const phone = await at("/observability", phoneTheme);
  const cards = phone.html.match(/data-exporter-card="[^"]+"/g) ?? [];
  check(cards.length === 2, `a phone gets one card per exporter (got ${cards.length})`);
  check(!/>Mode<\/th>/.test(phone.html), "…and not the seven-column table");
  check(phone.text.includes("node-exporter") && phone.text.includes("static-thing"), "each card names its job");
  check(phone.text.includes(":9100 × box-a, box-b"), "the card carries the targets summary");
  check(phone.text.includes("scrapes /metrics") && phone.text.includes("scrapes /probe"), "…and the path");
  check(phone.text.includes("1/2 up"), "…and the up count");
  check(
    phone.html.includes('aria-label="Edit node-exporter"') && phone.html.includes('aria-label="Delete node-exporter"'),
    "…and its edit and delete actions",
  );
  check(phone.html.includes('aria-label="Show node-exporter targets"'), "…and the button that opens its targets");
}

console.log("observability — a desktop keeps the table");
{
  const desk = await at("/observability");
  check(/>Mode<\/th>/.test(desk.html), "the exporters table is there");
  check(!/data-exporter-card=/.test(desk.html), "…and no cards");
  check(desk.text.includes("node-exporter") && desk.text.includes("1/2 up"), "…with the same rows");
}


console.log("observability — the page starts with the shared header");
{
  const r = await at("/observability", phoneTheme);
  check((r.html.match(/data-page-header/g) ?? []).length === 1, "exactly one PageHeader");
  check((r.html.match(/<h1[ >]/g) ?? []).length === 1 && /<h1[^>]*>Observability<\/h1>/.test(r.html), "and one h1, the page's title");
}

console.log(`${checks - failures}/${checks} passed`);
if (failures > 0) process.exit(1);
