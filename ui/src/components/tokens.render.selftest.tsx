/**
 * A personal token's network lock, as the Account page lists it.
 *
 * The lock is what stops a copied token working elsewhere, so the list must
 * say which tokens have one and where from, and must not show a token with an
 * unreadable lock as if it were simply unlocked: the server refuses it, and
 * its owner needs to see why before revoking it.
 */
import { renderToStaticMarkup } from "react-dom/server";
import { ThemeProvider } from "@mui/material/styles";
import baseTheme from "../theme";
import { TokenRow } from "./AccountTokens";
import type { APIToken } from "../api/auth";

let failures = 0;
let checks = 0;
function check(ok: boolean, what: string): void {
  checks += 1;
  if (!ok) {
    failures += 1;
    console.log(`  FAIL  ${what}`);
  }
}

const base: APIToken = {
  id: "pat_1",
  name: "office-cron",
  createdAt: "2026-12-01T00:00:00Z",
  mfaRequired: false,
};

function row(t: APIToken): string {
  return renderToStaticMarkup(
    <ThemeProvider theme={baseTheme}>
      <TokenRow token={t} onRevoke={() => {}} busy={false} />
    </ThemeProvider>,
  );
}

console.log("API tokens — network lock");

const locked = row({ ...base, allowedNets: ["192.168.1.0/24", "10.100.0.7/32"] });
check(/data-token-lock="192.168.1.0\/24,10.100.0.7\/32"/.test(locked), "a locked token shows its networks");
check(locked.includes("only from 192.168.1.0/24, 10.100.0.7/32"), "the networks are readable in the label");

const open = row(base);
check(!open.includes("data-token-lock"), "an unlocked token shows no lock");

const broken = row({ ...base, netLockError: "token network lock unreadable" });
check(/data-token-lock="error"/.test(broken), "an unreadable lock is shown as a fault");
check(!/data-token-lock="[^e]/.test(broken), "an unreadable lock is not shown as networks");

console.log(`${checks - failures}/${checks} checks passed`);
if (failures > 0) process.exit(1);
