/**
 * Assertions for the Account page's "Sign in as a person" path, driven through
 * the real router — same harness as `settings.render.selftest.tsx`:
 * `react-dom/server` to a string, substring assertions over it, the real
 * `routeTree.gen.ts`.
 *
 * Two sessions have to behave differently on /account:
 *
 * - authenticated as a VPN admin peer (or the shared admin token): no person is
 *   named, so the page offers a "Sign in as a person" path, and following it
 *   (?signin=person) shows the normal login form inline — the VPN-admin
 *   authentication is not disturbed, a named account simply outranks it.
 * - authenticated as a named account: no sign-in path is offered at all, even
 *   with a stale ?signin=person link in the URL, and the account's own cards
 *   render.
 *
 * Deleting the path (the button, or the ?signin=person branch) or offering it
 * to a named session fails a check below.
 */
import { renderToStaticMarkup } from "react-dom/server";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { RouterProvider, createRouter, createMemoryHistory } from "@tanstack/react-router";
import { ThemeProvider } from "@mui/material/styles";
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

const VPN_ADMIN = { authenticated: true, method: "vpn" } as const;
const SHARED_TOKEN = { authenticated: true, method: "cookie" } as const;
const PERSON = { authenticated: true, method: "user", username: "ops", role: "admin" } as const;

function seeded(auth: Record<string, unknown>): QueryClient {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, staleTime: Infinity } } });
  qc.setQueryData(["auth", "status"], auth);
  return qc;
}

async function at(path: string, auth: Record<string, unknown>): Promise<{ html: string; text: string }> {
  const router = createRouter({ routeTree, history: createMemoryHistory({ initialEntries: [path] }) });
  await router.load();
  const html = renderToStaticMarkup(
    <QueryClientProvider client={seeded(auth)}>
      <ThemeProvider theme={baseTheme}>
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

console.log("account — the sign-in-as-a-person path, rendered through the real router");

// ---------------------------------------------------------------------------
console.log("· VPN-admin session: the path is offered, the form is not");
// ---------------------------------------------------------------------------
{
  const r = await at("/account", VPN_ADMIN);
  check(r.text.includes("an admin VPN peer"), "the page says the session is an admin VPN peer");
  check(r.text.includes("Sign in as a person"), "a 'Sign in as a person' control is offered");
  check(r.html.includes('href="/account?signin=person"') || r.html.includes("signin=person"),
    "the control leads to the login form (?signin=person)");
  check(!r.text.includes("Username"), "the login form is not shown before the path is taken");
  check(!r.text.includes("Your sign-in, the credentials"), "no person-account cards for a VPN-admin session");
}

// ---------------------------------------------------------------------------
console.log("· shared admin token session: the same path is offered");
// ---------------------------------------------------------------------------
{
  const r = await at("/account", SHARED_TOKEN);
  check(r.text.includes("the shared admin token"), "the page says the session is the shared admin token");
  check(r.text.includes("Sign in as a person"), "the path is offered on a shared-token session too");
}

// ---------------------------------------------------------------------------
console.log("· VPN-admin session taking the path: the normal login form appears");
// ---------------------------------------------------------------------------
{
  const r = await at("/account?signin=person", VPN_ADMIN);
  check(r.text.includes("Username"), "the login form's username field renders");
  check(r.text.includes("Password"), "the login form's password field renders");
  check(r.text.includes("Sign in"), "the form's sign-in control renders");
  check(!r.text.includes("Sign in as a person"), "the offer itself does not stack under the form");
}

// ---------------------------------------------------------------------------
console.log("· signed in as a person: no path, the account's own settings show");
// ---------------------------------------------------------------------------
{
  const r = await at("/account", PERSON);
  check(!r.text.includes("Sign in as a person"), "no sign-in path is offered to a named session");
  check(!r.text.includes("an admin VPN peer"), "no VPN-admin notice leaks onto the account page");
  check(r.text.includes("Your sign-in, the credentials"), "the account page's own content renders");
  check(r.text.includes("ops"), "the signed-in username is shown");
}

// ---------------------------------------------------------------------------
console.log("· a stale ?signin=person link on a person session changes nothing");
// ---------------------------------------------------------------------------
{
  const r = await at("/account?signin=person", PERSON);
  check(!r.text.includes("Sign in as a person"), "still no sign-in path");
  check(!r.text.includes("Username"), "the login form does not render for a named session");
  check(r.text.includes("Your sign-in, the credentials"), "the account's own settings render");
}

console.log(`\n${checks - failures}/${checks} checks passed`);
if (failures > 0) {
  throw new Error(`${failures} account render check(s) failed`);
}