package server

// Auto-synced from bin/hz-client. Do not edit directly.
var hzClientScriptContent = `#!/bin/bash
# NOTE: this file is copied verbatim into a Go raw string literal in
# internal/server/hz_client_script.go, which is what the server actually
# serves. Raw strings cannot contain a backtick — do not add one, in code or
# in comments, or the generated file will not compile.
set -euo pipefail

# Fatal errors must signal the top-level shell, not just the current one.
# bash runs every $(...) in a subshell, so an 'exit 1' inside one ends only
# that subshell — the caller carries on with an empty string, and set -e
# does not save you: an assignment from a failed command substitution does
# not abort the script. That is precisely how an unreachable control plane
# used to surface as slot state "unknown" instead of an error.
HZ_TOP_PID=$$
trap 'exit 1' TERM
die() {
  printf '%s\n' "$@" >&2
  kill -TERM "$HZ_TOP_PID" 2>/dev/null
  exit 1
}

usage() {
  cat <<'HELP'
hz-client - CLI for homelab-horizon services

USAGE
  HZ_TOKEN=<token> HZ_URL=<url> hz-client [--timeout SEC] <command> [args]

ENVIRONMENT
  HZ_TOKEN    Service/deploy token (required)
  OTP         One-time code, when the token is marked as requiring one
  HZ_URL      Horizon server URL, e.g. http://<hz-host>:8080 (required)

OPTIONS
  --timeout SEC    Max seconds to wait for state transitions (default: 30)

COMMANDS
  IP banning:
    bans                                        List all active bans
    ban <ip> [--timeout SEC] [--reason "..."]   Record a ban (rule lands within a minute)
    unban <ip>                                  Unban an IP address

  Rolling deploy:
    status                   Show deployment config and slot states
    rolling status           Show which rolling deploy phase you're in
    rolling start            Phase 1: drain+down next. Deploy your code to it.
    rolling continue         Phase 2: up next, verify, drain+down current. Deploy to it.
    rolling finalize         Phase 3: up current, verify. Both slots on new code.

  Low-level slot control:
    current up|drain|down    Control the current slot (listed second; hot standby)
    next    up|drain|down    Control the next slot (listed first; serves when up)

  Maintenance page:
    maint-page set <file>    Set a custom 503 page from file ("-" for stdin)
    maint-page clear         Remove the custom 503 page (revert to default)

  Static site (static-folder services):
    site push <dir> [--validate]   Upload <dir> as a new release (atomic swap)
    site rollback                  Revert to the previous release
    site releases                  List retained releases

  Token:
    token roll [--env FILE]  Replace this token with a new one; the old one stops
                             working at once. With --env, the new token is written
                             to FILE as HZ_TOKEN=... (other lines kept, mode 600);
                             without, it is printed once on stdout.
  Version:
    version record <slot> <ver>    Record the deployed version for a slot (next|current)
    version get                    Show the recorded version for each slot
    Note: each push replaces the WHOLE site (fresh release, atomic swap).
          Files removed locally are gone after the next push — there is no
          incremental/merge mode, so no --purge flag is needed.

ROLLING DEPLOY FLOW
  hz-client rolling start
  # next slot is now down — deploy new code to its backend
  hz-client rolling continue
  # next is verified healthy, current is now down — deploy to its backend
  hz-client rolling finalize

HEALTH CHECKS
  HAProxy probes every 3s with fall=2/rise=2, so a slot needs two consecutive
  successful checks (~6s) to reach "up". If not healthy within --timeout
  seconds, the command exits with an error.

EXAMPLES
  hz-client bans
  hz-client ban 1.2.3.4 --timeout 3600 --reason "brute force"
  hz-client unban 1.2.3.4
  hz-client status
  hz-client rolling start
  hz-client --timeout 60 rolling continue
  hz-client maint-page set maintenance.html
  echo "<h1>Down for upgrade</h1>" | hz-client maint-page set -
  hz-client maint-page clear
  hz-client site push ./public              # replace live site with ./public
  hz-client site push ./public --validate   # dry run: check the tarball, no swap
  hz-client site releases
  hz-client site rollback
HELP
}

# Parse global options before command
TIMEOUT=30
while [ $# -gt 0 ]; do
  case "$1" in
    --timeout)
      TIMEOUT="${2:?--timeout requires a value}"
      shift 2
      ;;
    --help|-h)
      usage
      exit 0
      ;;
    *)
      break
      ;;
  esac
done

if [ $# -lt 1 ]; then
  usage
  exit 0
fi

: "${HZ_TOKEN:?HZ_TOKEN environment variable is required}"
: "${HZ_URL:?HZ_URL environment variable is required}"

# Strip trailing slash from URL
HZ_URL="${HZ_URL%/}"

AUTH="Authorization: Bearer $HZ_TOKEN"

# A token may be marked as needing a one-time code with every request. Most are
# not — a token exists to work unattended — but for the ones that are, the code
# comes from OTP= in the environment and travels as a header, never in the URL:
# query strings end up in access logs and shell history, which is the one place
# a second factor must not be.
AUTH_ARGS=(-H "$AUTH")
if [ -n "${OTP:-}" ]; then
  AUTH_ARGS+=(-H "X-HZ-OTP: $OTP")
fi

# The wire contract this script was written against. It travels on every request
# so a server can refuse a script that is too old to understand its answers,
# instead of the mismatch surfacing as a field that silently reads empty.
#
# That is not hypothetical: the bans verb printed "created=- expires=never" for
# every ban for as long as this file has existed, because the server sends
# createdAt and this script read created_at. Nothing caught it. This header is
# what makes the next one of those a refusal naming both version numbers.
#
# Bump it in lockstep with hzapi.Version when this script is updated for a
# breaking change.
HZ_API_VERSION=1
AUTH_ARGS+=(-H "X-HZ-API-Version: $HZ_API_VERSION")

# Every HZ call goes through here.
#
# -L is load-bearing. The control plane answers http:// with a 301 to https://,
# and curl -f does NOT treat 3xx as an error — so without -L the request
# "succeeds" with an empty body and exit 0. That silence is worse than a
# failure: it defeated -f, defeated every '|| exit 1' guard, and surfaced as a
# phantom "rolling deploy already in progress" that cost a real debugging
# session. -S restores the error message that -s suppresses.
#
# Deliberately no --retry here: most callers are POSTs that change slot state,
# and a retried mutation is worse than a reported failure. Read-only callers
# opt in by passing --retry themselves. Later flags win in curl, so a caller
# can also override --max-time (the site upload does).
hz_curl() {
  curl -fsSL --max-time 15 "${AUTH_ARGS[@]}" "$@"
}

# An http:// control plane that redirects to https:// is a trap. curl will not
# resend an Authorization header across a scheme change, so -L follows the
# redirect and every call returns 401. Deliberately NOT solved with
# --location-trusted: that would hand the bearer token to whatever the
# redirect points at. Catch it once, here, and name the fix.
case "$HZ_URL" in
  http://*)
    hz_redirect=$(curl -s -o /dev/null -w '%{redirect_url}' --max-time 10 \
      "$HZ_URL/api/deploy/status" 2>/dev/null || true)
    case "$hz_redirect" in
      https://*)
        die "hz: $HZ_URL redirects to https, and credentials are dropped on that hop." \
            "hz: set HZ_URL=https://${HZ_URL#http://} and re-run."
        ;;
    esac
    ;;
esac

# Preflight, so a token that needs a code says so once and clearly, instead of
# every command failing with an unexplained 401.
preflight=$(hz_curl "$HZ_URL/api/v1/auth/status" 2>/dev/null || true)
case "$preflight" in
  *'"otpRequired":true'*)
    echo "This token requires a one-time code." >&2
    echo "  Re-run with the code from your authenticator app:" >&2
    echo "    OTP=123456 $(basename "$0") $*" >&2
    exit 2
    ;;
esac
DEPLOY_API="$HZ_URL/api/deploy"
BAN_API="$HZ_URL/api/ban"
SITE_API="$HZ_URL/api/site"

CMD="$1"
shift

# --- Deploy helpers ---

status() {
  local raw
  raw=$(hz_curl --retry 2 --retry-connrefused "$DEPLOY_API/status") || { echo "Failed to fetch status"; exit 1; }
  if command -v python3 &>/dev/null; then
    echo "$raw" | python3 -c "
import sys, json
d = json.load(sys.stdin)
print(f\"Service:      {d['service']}\")
print(f\"Domain:       {d['domain']}\")
print(f\"Balance:      {d.get('balance', 'first')}\")
print(f\"Health check: {d.get('health_check', '-')}\")
md5 = d.get('maintenance_page_md5', '')
print(f\"Maint page:   {md5 if md5 else '(none)'}\")
print()
# HAProxy's order: next is listed first and serves whenever it is up.
for role in ('next', 'current'):
    s = d[role]
    v = s.get('version', '')
    print(f\"  {role:8s}  slot={s.get('slot','?')}  backend={s['backend']}  state={s['state']}  version={v if v else '-'}\")
"
  else
    echo "$raw"
  fi
}

deploy_post() {
  local path="$1"
  local resp
  resp=$(hz_curl -X POST "$DEPLOY_API/$path") || { echo "FAILED: $path"; exit 1; }
  echo "$resp" | python3 -m json.tool 2>/dev/null || echo "$resp"
}

# deploy_field reads one field of one slot out of the deploy status.
#
# It exits rather than returning a placeholder. The old code answered an
# unreachable control plane with the string "unknown", which callers then
# compared against "up"/"down" as though it were real state — so a network
# fault was indistinguishable from a slot genuinely being in an odd state.
# A control plane we cannot read is a stop condition, not a state.
deploy_field() {
  local slot="$1" field="$2" raw out
  raw=$(hz_curl --retry 2 --retry-connrefused "$DEPLOY_API/status") \
    || die "hz: cannot reach $DEPLOY_API/status (HZ_URL=$HZ_URL)"
  [ -n "$raw" ] \
    || die "hz: empty response from $DEPLOY_API/status (HZ_URL=$HZ_URL)"
  out=$(printf '%s' "$raw" | python3 -c "import sys,json; print(json.load(sys.stdin)['$slot']['$field'])") \
    || die "hz: could not read $slot.$field from $DEPLOY_API/status" \
           "-- response was: $(printf '%s' "$raw" | head -c 200)"
  printf '%s\n' "$out"
}

get_state() {
  deploy_field "$1" state
}

get_backend() {
  deploy_field "$1" backend
}

wait_drained() {
  local slot="$1"
  echo "  Waiting for $slot to drain (max ${TIMEOUT}s)..."
  for i in $(seq 1 "$TIMEOUT"); do
    local state
    state=$(get_state "$slot")
    if [ "$state" = "maint" ] || [ "$state" = "down" ]; then
      echo "  $slot is $state after ${i}s"
      return 0
    fi
    sleep 1
  done
  echo "  ERROR: $slot still not drained after ${TIMEOUT}s" >&2
  exit 1
}

wait_healthy() {
  local slot="$1"
  echo "  Waiting for $slot health check to pass (max ${TIMEOUT}s)..."
  for i in $(seq 1 "$TIMEOUT"); do
    local state
    state=$(get_state "$slot")
    if [ "$state" = "up" ]; then
      echo "  $slot is up after ${i}s"
      return 0
    fi
    sleep 1
  done
  echo "  ERROR: $slot not healthy after ${TIMEOUT}s — check that the service is running" >&2
  echo "  and responding to the health check endpoint." >&2
  exit 1
}

rolling_phase() {
  local current_state next_state
  current_state=$(get_state "current")
  next_state=$(get_state "next")

  if [ "$current_state" = "up" ] && [ "$next_state" = "up" ]; then
    echo "idle"
  elif [ "$current_state" = "up" ] && { [ "$next_state" = "maint" ] || [ "$next_state" = "down" ]; }; then
    echo "next-down"
  elif [ "$current_state" = "up" ] && { [ "$next_state" = "drain" ]; }; then
    echo "draining-next"
  elif { [ "$current_state" = "maint" ] || [ "$current_state" = "down" ]; } && [ "$next_state" = "up" ]; then
    echo "current-down"
  elif { [ "$current_state" = "drain" ]; } && [ "$next_state" = "up" ]; then
    echo "draining-current"
  else
    echo "unknown (current=$current_state, next=$next_state)"
  fi
}

# --- Ban helpers ---

ban_post() {
  local action="$1"
  shift
  local resp
  resp=$(hz_curl -X POST -H "Content-Type: application/json" -d "$1" "$BAN_API/$action") || {
    echo "FAILED: ban/$action"; exit 1
  }
  echo "$resp" | python3 -m json.tool 2>/dev/null || echo "$resp"
}

# --- Command dispatch ---

case "$CMD" in
  status)
    status
    ;;

  current|next)
    ACTION="${1:?Missing action (up|drain|down)}"
    echo "$CMD -> $ACTION"
    deploy_post "$CMD/$ACTION"
    ;;

  rolling)
    SUBCMD="${1:?Missing rolling subcommand (status|start|continue|finalize)}"
    shift

    case "$SUBCMD" in
      status)
        PHASE=$(rolling_phase)
        echo "Rolling phase: $PHASE"
        echo ""
        case "$PHASE" in
          idle)
            echo "Both slots are up. Run 'rolling start' to begin."
            ;;
          draining-next)
            echo "Next slot is draining. Waiting for it to finish."
            ;;
          next-down)
            NEXT_BACKEND=$(get_backend "next")
            echo "Next slot ($NEXT_BACKEND) is down."
            echo "Deploy your update to it, then run 'rolling continue'."
            ;;
          draining-current)
            echo "Current slot is draining. Waiting for it to finish."
            ;;
          current-down)
            CURRENT_BACKEND=$(get_backend "current")
            echo "Current slot ($CURRENT_BACKEND) is down."
            echo "Deploy your update to it, then run 'rolling finalize'."
            ;;
        esac
        echo ""
        status
        ;;

      start)
        echo "=== Rolling deploy: start ==="
        PHASE=$(rolling_phase)
        if [ "$PHASE" != "idle" ]; then
          echo "Cannot start: rolling deploy already in progress (phase: $PHASE)"
          echo "Use 'rolling status' to see current state."
          exit 1
        fi
        echo ""

        NEXT_BACKEND=$(get_backend "next")
        echo "Draining next slot ($NEXT_BACKEND)..."
        deploy_post "next/drain" > /dev/null
        wait_drained "next"

        echo "Taking next slot down..."
        deploy_post "next/down" > /dev/null
        echo ""

        echo "=== Next slot is down ==="
        echo "Deploy your update to: $NEXT_BACKEND"
        echo "Then run: hz-client rolling continue"
        ;;

      continue)
        echo "=== Rolling deploy: continue ==="
        PHASE=$(rolling_phase)
        if [ "$PHASE" != "next-down" ]; then
          echo "Cannot continue: expected phase 'next-down', got '$PHASE'"
          echo "Use 'rolling status' to see current state."
          exit 1
        fi
        echo ""

        echo "Bringing next slot up..."
        deploy_post "next/up" > /dev/null
        wait_healthy "next"
        echo ""

        CURRENT_BACKEND=$(get_backend "current")
        echo "Next is healthy. Draining current slot ($CURRENT_BACKEND)..."
        deploy_post "current/drain" > /dev/null
        wait_drained "current"

        echo "Taking current slot down..."
        deploy_post "current/down" > /dev/null
        echo ""

        echo "=== Current slot is down ==="
        echo "Deploy your update to: $CURRENT_BACKEND"
        echo "Then run: hz-client rolling finalize"
        ;;

      finalize)
        echo "=== Rolling deploy: finalize ==="
        PHASE=$(rolling_phase)
        if [ "$PHASE" != "current-down" ]; then
          echo "Cannot finalize: expected phase 'current-down', got '$PHASE'"
          echo "Use 'rolling status' to see current state."
          exit 1
        fi
        echo ""

        echo "Bringing current slot up..."
        deploy_post "current/up" > /dev/null
        wait_healthy "current"
        echo ""

        echo "=== Rolling deploy complete ==="
        status
        ;;

      *)
        echo "Unknown rolling subcommand: $SUBCMD"
        echo "Subcommands: status | start | continue | finalize"
        exit 1
        ;;
    esac
    ;;

  ban)
    IP="${1:?Missing IP address}"
    shift

    # Parse ban-specific options
    BAN_TIMEOUT=0
    BAN_REASON=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --timeout)
          BAN_TIMEOUT="${2:?--timeout requires a value}"
          shift 2
          ;;
        --reason)
          BAN_REASON="${2:?--reason requires a value}"
          shift 2
          ;;
        *)
          echo "Unknown ban option: $1" >&2
          exit 1
          ;;
      esac
    done

    echo "Recording a ban for $IP..."
    # Build JSON payload safely via python3 (handles quoting)
    PAYLOAD=$(python3 -c "
import json, sys
print(json.dumps({'ip': sys.argv[1], 'timeout': int(sys.argv[2]), 'reason': sys.argv[3]}))
" "$IP" "$BAN_TIMEOUT" "$BAN_REASON")
    ban_post "ban" "$PAYLOAD"
    echo "Recorded. hz installs the DROP rule on its next reconcile pass -"
    echo "within a minute - not inside this request. Until then the address"
    echo "still reaches your service."
    ;;

  unban)
    IP="${1:?Missing IP address}"
    echo "Unbanning $IP..."
    ban_post "unban" "{\"ip\": \"$IP\"}"
    ;;

  bans)
    raw=$(hz_curl "$BAN_API/list") || { echo "Failed to fetch bans"; exit 1; }
    if command -v python3 &>/dev/null; then
      echo "$raw" | python3 -c "
import sys, json
from datetime import datetime
d = json.load(sys.stdin)
bans = d.get('bans', [])
if not bans:
    print('No active bans.')
    sys.exit(0)
print(f'{len(bans)} active ban(s):')
print()
for b in bans:
    created = datetime.fromtimestamp(b['createdAt']).strftime('%Y-%m-%d %H:%M:%S') if b.get('createdAt') else '-'
    expires = datetime.fromtimestamp(b['expiresAt']).strftime('%Y-%m-%d %H:%M:%S') if b.get('expiresAt') else 'never'
    reason = b.get('reason', '-') or '-'
    service = b.get('service', '-') or '-'
    print(f\"  {b['ip']:20s}  created={created}  expires={expires}  reason={reason}  by={service}\")
"
    else
      echo "$raw"
    fi
    ;;

  maint-page)
    SUBCMD="${1:?Missing subcommand (set/clear)}"
    shift

    case "$SUBCMD" in
      set)
        FILE="${1:?Missing file argument ('-' for stdin)}"
        if [ "$FILE" = "-" ]; then
          HTML=$(cat)
        else
          [ -f "$FILE" ] || { echo "File not found: $FILE" >&2; exit 1; }
          HTML=$(cat "$FILE")
        fi
        PAYLOAD=$(python3 -c "import json,sys; print(json.dumps({'html': sys.stdin.read()}))" <<< "$HTML")
        resp=$(hz_curl -X POST -H "Content-Type: application/json" \
          -d "$PAYLOAD" "$DEPLOY_API/maint-page/set") || { echo "FAILED: maint-page/set"; exit 1; }
        echo "$resp" | python3 -c "
import sys, json
d = json.load(sys.stdin)
md5 = d.get('maintenance_page_md5', '')
print(f'Maintenance page set. MD5: {md5}')
"
        ;;
      clear)
        resp=$(hz_curl -X POST "$DEPLOY_API/maint-page/clear") || { echo "FAILED: maint-page/clear"; exit 1; }
        echo "Maintenance page cleared."
        ;;
      *)
        echo "Unknown maint-page subcommand: $SUBCMD"
        echo "Subcommands: set <file> | clear"
        exit 1
        ;;
    esac
    ;;

  site)
    SUBCMD="${1:?Missing site subcommand (push|rollback|releases)}"
    shift
    case "$SUBCMD" in
      push)
        DIR="${1:?Missing directory}"
        shift
        VALIDATE=0
        while [ $# -gt 0 ]; do
          case "$1" in
            --validate) VALIDATE=1; shift ;;
            *) echo "Unknown site push option: $1" >&2; exit 1 ;;
          esac
        done
        [ -d "$DIR" ] || { echo "Not a directory: $DIR" >&2; exit 1; }
        Q=""
        if [ "$VALIDATE" = 1 ]; then
          Q="?validate=1"
          echo "Validating $DIR (dry run, no swap)..."
        else
          echo "Uploading $DIR..."
        fi
        # Overrides hz_curl's 15s cap — a site tarball is not a status ping.
        # Note the body is a pipe: if HZ ever answers this with a redirect,
        # curl cannot rewind it and will fail loudly rather than silently.
        resp=$(tar czf - -C "$DIR" . | hz_curl --max-time 600 -X POST \
          -H "Content-Type: application/gzip" --data-binary @- "$SITE_API/upload$Q") \
          || { echo "FAILED: site upload" >&2; exit 1; }
        echo "$resp" | python3 -m json.tool 2>/dev/null || echo "$resp"
        ;;
      rollback)
        resp=$(hz_curl -X POST "$SITE_API/rollback") || { echo "FAILED: site rollback" >&2; exit 1; }
        echo "$resp" | python3 -m json.tool 2>/dev/null || echo "$resp"
        ;;
      releases)
        resp=$(hz_curl "$SITE_API/releases") || { echo "FAILED: site releases" >&2; exit 1; }
        echo "$resp" | python3 -m json.tool 2>/dev/null || echo "$resp"
        ;;
      *)
        echo "Unknown site subcommand: $SUBCMD"
        echo "Subcommands: push <dir> [--validate] | rollback | releases"
        exit 1
        ;;
    esac
    ;;

  token)
    SUBCMD="${1:?Missing token subcommand (roll)}"
    shift
    case "$SUBCMD" in
      roll)
        ENVFILE=""
        while [ $# -gt 0 ]; do
          case "$1" in
            --env) ENVFILE="${2:?--env needs a file}"; shift 2 ;;
            *) echo "Unknown token roll option: $1" >&2; exit 1 ;;
          esac
        done
        if [ -n "$ENVFILE" ] && [ ! -w "$ENVFILE" ] && [ ! -w "$(dirname "$ENVFILE")" ]; then
          die "token roll: cannot write $ENVFILE (nothing was rolled)"
        fi
        resp=$(hz_curl -X POST "$HZ_URL/api/token/roll") || { echo "FAILED: token roll (the token is unchanged)" >&2; exit 1; }
        NEW=$(printf '%s' "$resp" | python3 -c 'import json,sys; print(json.load(sys.stdin)["token"])') \
          || die "token roll: hz answered without a token: $resp"
        SVC=$(printf '%s' "$resp" | python3 -c 'import json,sys; print(json.load(sys.stdin).get("service",""))')
        if [ -n "$ENVFILE" ]; then
          if python3 - "$ENVFILE" "$NEW" <<'PY'
import os, sys
path, tok = sys.argv[1], sys.argv[2]
lines = open(path).read().splitlines() if os.path.exists(path) else []
out, done = [], False
for line in lines:
    key = line.strip()
    if key.startswith("export "):
        key = key[len("export "):]
    if key.split("=", 1)[0].strip() == "HZ_TOKEN":
        if not done:
            out.append("HZ_TOKEN=" + tok)
        done = True
        continue
    out.append(line)
if not done:
    out.append("HZ_TOKEN=" + tok)
tmp = path + ".hz-roll"
fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
os.write(fd, ("\n".join(out) + "\n").encode())
os.close(fd)
os.replace(tmp, path)
PY
          then
            echo "Rolled the $SVC token: the new one is in $ENVFILE (HZ_TOKEN); the old one no longer works." >&2
          else
            echo "Rolled the $SVC token, but writing $ENVFILE failed. The new token (keep it: the old one no longer works):" >&2
            printf '%s\n' "$NEW"
            exit 1
          fi
        else
          echo "Rolled the $SVC token; the old one no longer works. The new token, shown once:" >&2
          printf '%s\n' "$NEW"
        fi
        ;;
      *)
        echo "Unknown token subcommand: $SUBCMD"
        echo "Subcommands: roll [--env FILE]"
        exit 1
        ;;
    esac
    ;;

  version)
    SUBCMD="${1:?Missing version subcommand (record|get)}"
    shift

    case "$SUBCMD" in
      record)
        SLOT="${1:?Usage: hz-client version record <next|current> <version>}"
        shift
        [ $# -eq 1 ] || { echo "Usage: hz-client version record <next|current> <version>" >&2; exit 1; }
        VER="$1"
        case "$SLOT" in
          next|current) ;;
          *) echo "slot must be next or current" >&2; exit 1 ;;
        esac
        [ -n "$VER" ] || { echo "version must be non-empty" >&2; exit 1; }
        case "$VER" in
          *[[:space:]]*) echo "version must not contain whitespace" >&2; exit 1 ;;
        esac
        [ "${#VER}" -le 128 ] || { echo "version must be at most 128 characters" >&2; exit 1; }
        PAYLOAD=$(python3 -c "import json,sys; print(json.dumps({'slot': sys.argv[1], 'version': sys.argv[2]}))" "$SLOT" "$VER")
        resp=$(hz_curl -X POST -H "Content-Type: application/json" -d "$PAYLOAD" "$DEPLOY_API/version") \
          || { echo "FAILED: version record" >&2; exit 1; }
        printf 'recorded %s %s\n' "$SLOT" "$VER"
        ;;

      get)
        raw=$(hz_curl --retry 2 --retry-connrefused "$DEPLOY_API/version") \
          || { echo "FAILED: version get" >&2; exit 1; }
        echo "$raw" | python3 -c "
import sys, json
d = json.load(sys.stdin)
n = d.get('next', '')
c = d.get('current', '')
print(f\"next {n if n else '-'}\")
print(f\"current {c if c else '-'}\")
"
        ;;

      *)
        echo "Unknown version subcommand: $SUBCMD" >&2
        echo "Subcommands: record <next|current> <version> | get" >&2
        exit 1
        ;;
    esac
    ;;

  *)
    echo "Unknown command: $CMD"
    echo ""
    echo "Deploy:  status | current|next (up|drain|down) | rolling (...)"
    echo "Bans:    ban <ip> | unban <ip> | bans"
    echo "Maint:   maint-page set <file> | maint-page clear"
    echo "Site:    site push <dir> [--validate] | site rollback | site releases"
    echo "Token:   token roll [--env FILE]"
    echo "Version: version record <slot> <version> | version get"
    echo ""
    echo "Run 'hz-client --help' for full usage."
    exit 1
    ;;
esac`
