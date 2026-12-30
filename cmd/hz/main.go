// Command hz is an operator CLI for a homelab-horizon instance. Unlike the
// per-service hz-client (bash, service-token scoped, served from the admin UI),
// hz authenticates with the instance ADMIN token and drives whole-instance
// service management: list/show/create/edit/delete, global sync, and an
// interactive setup questionnaire.
//
// Config: ~/.hz_config (JSON {"host","token"}), overridable by HZ_HOST/HZ_TOKEN
// env or --host/--token flags. Request schemas are dumped straight from the
// shared internal/apitypes structs (`hz schema service`), so they never drift.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"os"
	"strings"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
	"github.com/iodesystems/homelab-horizon/internal/db"

	"github.com/iodesystems/homelab-horizon/hzapi"
)

var (
	Version   = "dev"
	BuildTime = "unknown"
)

const usage = `hz - operator CLI for homelab-horizon (admin-token scoped)

USAGE
  hz [--host URL] [--token TOK] <command> [args]

CONNECTING (hz's own settings — NOT the 'hz config' command below)
  Resolved in order (later wins): ~/.hz_config -> env -> flags.
  ~/.hz_config   JSON: {"host": "http://192.168.1.89:8080", "token": "<admin-token>"}
  HZ_HOST HZ_TOKEN   env overrides
  --host --token     flag overrides
  HZ_CONFIG          alternate config path
  These say which instance hz talks to and as whom. There is no command that
  edits them — edit the file. 'hz config' is the config manager: the sealed
  application config hz holds for OTHER machines. Two different things that
  share a word; the second is the admin UI's Config page.

COMMANDS
  service list                       List services (table)
  service show <name> [--json]       Show one service
  service create [flags]             Create a service (see 'hz schema service')
  service edit <name> [flags]        Edit a service; only flags you pass change
  service assign <name> <project>[/<environment>]
                                     Put a service in the project tree. The project
                                     (and the rung, if named) must be declared first:
                                     declare, THEN assign. A project with no rung is
                                     legal — not every service is on a ladder
  service unassign <name>            Take a service out of the tree. It keeps its
                                     domains, backend and certificate and goes on
                                     working; it moves to (unassigned) in 'project ls'
  service delete <name>              Delete a service; reports the SubZone/DNS state
                                     it strands and requires --delete-orphans or
                                     --keep-orphans when there is any
  setup                              Interactive questionnaire -> create + sync
  sync [--wait]                      Trigger a global sync (--wait: block til done)
  pending                            Show unsynced config changes
  doctor [--deep] [--pci]            Check this hz and say what to fix: commands, kiosk,
                                     public UI, certs, pending, upstream. --deep also reads
                                     each DNS provider's zones and public DNS. --pci fails
                                     the warnings PCI DSS forbids. Exit 1 if failing
  ports next --host IP [--count N] [--from PORT]
                                     Find the next free port range on a host (safe band, common ports skipped)
  ports list --host IP [--count N] [--from PORT]
                                     List reserved ports on a host + suggested free ports
  proposal submit|ls|show|wait|approve|reject|token
                                     Propose a change for a person to approve with their
                                     code (HZ_TOKEN=hz_prop_…), or decide one (OTP=<code>).
                                     'hz proposal' for detail
  admin-token rotate                 Replace the shared admin token (OTP=<code>, or itself inside its lock)
  admin-token lock|unlock|show       Lock the shared admin token to networks (OTP=<code>)
  token rotate                       Replace the personal token in use with a new one
                                     (same lock, code and expiry); updates ~/.hz_config
  domain list [--json]               List every known domain: service, zone, HTTPS coverage, cert
  domain ssl add <domain>...         Give domains HTTPS (adds the SubZone that covers them)
  domain ssl rm <domain>... --confirm
                                     Drop HTTPS from domains (back to plain HTTP)
  domain ssl test-issue <zone>       Issue the zone's cert against LE STAGING; writes nothing (1/zone/10m)
  dns record list [--zone Z] [--all] [--json]
                                     Records hz owns on its zones (DKIM, SPF, verification)
                                     and whether each is live. --all: every record at the
                                     provider, with its owner (declared/derived/observed)
  dns record add --name N --type A|AAAA|CNAME|TXT|MX|NS --value V [--value V2]
                 [--ttl SEC] [--note "why"] [--zone Z]
                                     Declare values hz owns at (name, type) and publish them.
                                     The zone is the managed zone the name is in; a name in
                                     none is refused. TXT unquoted; MX "10 host"; NS (below
                                     the apex) delegates the name, one --value per
                                     nameserver, and nothing may be declared under it. A value
                                     already live that hz did not publish must be named to
                                     be adopted — hz refuses a write that would delete it
  dns record edit <name> --type T [--value V ...] [--ttl SEC] [--note "why"]
                                     Replace the declared values (or only TTL/note)
  dns record rm <name> --type T [--value V] [--confirm]
                                     Remove declared values. Deletes at the provider only a
                                     value hz declared that is live as declared; others at
                                     the name are left alone. Dry run without --confirm
  host list                          List declared hosts (table)
  host show <name>                   One host and EVERY record that resolves through it
                                     ('self' = this gateway's own address, @self)
  host add --name N --ip IP [--label k=v ...]
                                     Declare a host (error if name/ip already used)
  host set <name> <ip>               Repoint a host: every @<name> record follows it
  host adopt <name> [--confirm]      Rewrite records that carry this host's address as a
                                     plain string into @<name> references, so the next
                                     move is one edit. DRY RUN without --confirm
  host rm <name|ip>                  Remove a declared host (refused while referenced)
  exporter list                      List exporter jobs, then expanded live targets (up/down)
  exporter add --job J --mode port|service|static [mode flags] [--path P] [--bearer T] [--label k=v ...]
                                     Add a Prometheus exporter job (error if job exists)
  exporter rm <job>                  Remove an exporter job
  config ...                         The config manager. Was 'hz cm'; 'cm' still works
                                     as a deprecated alias for every verb below
  config key new <project>/<env>/<app>/<role> [--label L] [--set-current]
                                     Mint an environment key into the local keystore
  config key ls [<project>/<env>/<app>/<role>] [--json]
                                     List what this machine holds (ids and labels, never material)
  config key export <project>/<env>/<app>/<role> [--id KEYID]
                                     Print the key text for a password manager (terminal only)
  config key import <project>/<env>/<app>/<role> [--label L] [--created-at T]
                                     Read key text from STDIN into the keystore
  config key current <project>/<env>/<app>/<role> [--set KEYID]
                                     Read or move hz's advisory current-key pointer
  config machines [--json]           List enrolled boxes: addresses, secrets, fingerprint
  config pending [--all]             Show the approval queue
  project ls                         Services grouped by project and environment
  project show <project>             One project: its parent, its feed, its services
  project add <name> [--parent P]    Declare a project (writes immediately — a declared
                                     project holds nothing until something names it)
  project rm <name> [--cascade] [--confirm]
                                     Remove a project. Dry run without --confirm; refused
                                     while a child project, a rung or a service depends on
                                     it, naming each. --cascade takes them with it
  env ls                             Declared environments by project: posture, from,
                                     version, and how many services are in each
  env show <project>/<name>          One environment and the services in it
  env add <project>/<name> --posture <dev|staging|prod> [--from E] [--version V]
                                     Declare a rung in a project. The project must exist
                                     first: declare, THEN assign
  env set <project>/<name> [--posture P] [--from E] [--version V]
                                     Change one. Only the flags you pass are touched;
                                     --from "" clears the promotion edge
  env rm <project>/<name> [--cascade] [--confirm]
                                     Remove a rung. Dry run without --confirm; refused
                                     while a service is on it or another rung promotes
                                     from it
  env promote <project> <from> <to> --version X [--allow-downgrade]
                                     Move X up a promotion edge. Refused unless <from>'s
                                     newest deploy report is X, and unless X passed a
                                     restore test against every supported line's kept
                                     backup; pins its artifact sha256
  env apply <project> <env> --version V
                                     Make the rung RUN its newest promotion: desired
                                     answers the newest apply. A promote alone changes
                                     nothing a box pulls
  env hold <project> <env> --reason "why"
                                     Emergency stop on top of an apply; rides desired.
                                     --reason is REQUIRED
  env unhold <project> <env>         Lift the hold
  lines <project>                   Release lines per rung: supported (current / prior /
                                     pinned, and why), each line's kept backup, the next
                                     promotion's restore tests, and retired lines
  line pin <project> <line> --reason "why"
                                     Keep a line supported beyond current + prior.
                                     --reason is REQUIRED
  line unpin <project> <line>        Remove a pin
  machine ls [--multi-homed]         Declared machines: segment count, enrolment, membership.
                                     --multi-homed lists only the boxes that bridge
                                     segments, with the declared reason for each
  machine show <name>                One machine: its segments, its note, whether hz has
                                     issued it an agent credential
  machine add <name> [--segment S]... [--note "why"]
                                     Declare a machine — identity and segment membership.
                                     No project and no environment: those are coordinates
                                     of an instance, and one box hosts several. --note is
                                     REQUIRED with more than one --segment. Declaring is
                                     what lets hz issue that box an agent credential
  machine rm <name> [--cascade] [--confirm]
                                     Remove a machine. Dry run without --confirm; refused
                                     while its agent credential exists (--cascade revokes it)
  vpn invite [--name N] [--profile P] [--user U] [--expires 24h]
                                     Mint a single-use VPN invite and print its link.
                                     The invitee's browser makes the key; hz keeps the
                                     public half only, and only the link's sha256
  instance ls                      The hz instances: nested hz with their own config.
                                     Not machines — they never appear in machine ls
  instance add <name> --url U [--project P] [--vpn-client C] [--note TEXT]
                                     Declare a nested hz (the bootstrap does this too)
  instance rm <name> [--cascade] [--confirm]
                                     Remove one. Dry run without --confirm; refused while
                                     a rung's upstream names it (--cascade clears it)
  instance token <name>              Mint the instance token a nested hz pulls with.
                                     Shown ONCE; a re-mint replaces the old one
                                     (hz machine hz-token: deprecated alias, one release)
  build-agent add <name> --project P [--host H] [--note TEXT]
                                     Register a build agent for ONE project: it may
                                     start, log, state and finish builds of P and upload
                                     their artifacts. Not a machine; --host only labels
                                     the box. Token shown ONCE; re-running rotates it
  build-agent rm <name>              Revoke a build agent's token
  build-agent ls                     The build agents, by host, and their projects
                                     (hz builder: deprecated alias, one release)
  builds ls <project>                A project's builds: number, version, commit,
                                     agent, result (abandoned after 2h quiet)
  builds seed <project> --next N     Raise the next build number (never lowers it)
  nested bootstrap <project> <instance> --rung <name> --from <rung>
              --kiosk <hostname> | --human-vpn=false  [--human-vpn-range CIDR]
              [--posture P] [--platform linux-amd64|linux-arm64] [--url U]
                                     Declare a nested hz and its rung, and print ONE
                                     command that provisions it on a fresh Ubuntu box.
                                     Single use, expires in an hour
  segment ls                         Declared segments: project, range, interface, members,
                                     hub. A membership is a LABEL until a segment exists
  segment show <name>                One segment: its range, its interface, every addressed
                                     member with its peers, and the memberships not yet
                                     addressed
  segment add <name> --project P --cidr C --interface I [--note "what for"]
              [--member machine=M,address=A[,hub=true][,endpoint=H:P][,key=K]]...
                                     Declare the network a machine's segment name resolves
                                     to. Ranges may not overlap and two segments may not
                                     share an interface — that is what lets a machine be
                                     in two. Membership itself is declared on the machine
  segment set <name> [--cidr C] [--interface I] [--project P] [--note "what for"]
              [--hub <machine>] [--member machine=M[,address=A][,endpoint=H:P][,key=K]]...
              [--unaddress <machine>]... [--cascade] [--confirm]
                                     Change a segment that exists, and address or re-address
                                     one of its memberships. The NAME is identity and cannot
                                     change. --hub is a TOPOLOGY change: it rewires every
                                     member's peers, and the rewiring is printed. A --cidr
                                     that would strand an addressed member refuses and names
                                     them; --cascade unaddresses them, dry run until --confirm
  segment rm <name> [--cascade] [--confirm]
                                     Remove a segment. Dry run without --confirm; refused
                                     while a machine is a member (--cascade drops the
                                     membership from each)
  feed ls                            Every project's package feed and where it came from
  feed show <project>                The feed a project installs from, and which project declared it
  feed set <project> --url U --suite S --component C [--key-id ID] [--execute]
                                     Declare the package repository a project's machines
                                     install from. Dry run without --execute
  import [--merge] [--execute]       Propose a project tree for a gateway that has none:
                                     projects, environments and which service is on which
                                     rung, each with the evidence it came from. Services
                                     nothing explains are left unassigned, which is legal.
                                     Dry run without --execute; --merge is required to write
                                     over a config that already declares projects
  import --plan-out FILE             Write that proposal out as an editable plan file. It
                                     is a STARTING POINT: hz can only see what is in the
                                     config, and a flat estate (one domain, a subdomain
                                     per service) hides which services are one application
  import --from FILE [--execute]     Import the plan file you corrected. Validated hard
                                     first — unknown service, undeclared project, bad
                                     posture, a rung spread across projects, or a service
                                     the file forgot — and failures name the line
  config approve <registration-id>   Wrap this machine's environment key to the box's
                                     public key. You will be asked to TYPE the
                                     fingerprint the BOX printed; it is compared against
                                     the key hz served and a mismatch sends nothing
  config deny <registration-id> --reason=...
                                     Refuse a registration (not a revocation)
  config remove <machine> [--yes]    Remove an enrolled box so its name can be enrolled
                                     again — the fix for "enrolled with a different public
                                     key" after a rebuild. Destroys its registrations and
                                     machine secrets; NOT a revocation
  config promote <config-id> --to=<env> [--dry-run]
                                     Open under the source key, re-seal under the target's
  config show <config-id>            Decrypt a config locally and print it
  config resolve <project>/<env>/<app>/<role> --version=V [--json]
                                     What a box would get, and what it shadowed
  backup pull [--dir D] [--keep N]   Pull hz's backup zip to THIS machine, verify it (every
                                     sha256, the hz.db snapshot's integrity, schema version
                                     and row counts), write it 0600 and keep the newest N
                                     (default ~/backups/hz-<host>, 14). Fails LOUD, non-zero
  backup verify <zip>                The same checks on a file, plus: would it restore into
                                     this binary (schema not newer than this hz's)
  backup install-timer [--dir D] [--keep N] [--enable]
                                     Write a systemd USER timer + service here that run
                                     'backup pull' daily (Persistent=true); --enable starts it
  schema [service]                   Dump the JSON request schema
  version                            Print version

SERVICE FLAGS (create/edit)
  --name NAME               service name (create: required; edit: rename)
  --domain D                domain (repeatable) or --domains a,b,c — plain HTTP
  --domain-https D          domain served over HTTPS (repeatable) or --domains-https a,b
                            (also added to the service; combine with --domain for a mixed set)
  --https                   serve every domain over HTTPS
  --https=false             drop HTTPS from every domain not named by --domain-https
  --confirm                 required when the change flips HTTPS on a domain that already exists
  --backend HOST:PORT       proxy backend
  --static-root DIR         serve a static folder instead of a backend
  --self                    route to this hz instance's own admin UI
  --spa                     static: serve index.html for unknown paths
  --internal-only           not publicly reachable (default public)
  --public                  publicly reachable (clears --internal-only on edit)
  --health-check PATH       backend health-check path
  --deploy-next-backend HP  enable blue-green: standby backend host:port
  --balance MODE            first | roundrobin
  --internal-dns-ip IP      publish an internal (dnsmasq) A record
  --external-dns-ip IP      external A record (repeatable); --ttl SEC
  --timeout-connect/-server/-tunnel SEC   HAProxy timeout overrides
  --metrics                 enable Prometheus metrics discovery (probed + served in scrape config)
  --metrics-path PATH       metrics path to scrape (default /metrics)
  --metrics-bearer TOK      optional bearer token for probing/scraping metrics
  --forward P:PORT:IP:PORT  layer-4 port forward on the gateway (repeatable), e.g.
                            udp:4433:192.168.1.76:4433. For UDP/QUIC that HAProxy
                            cannot carry. Backend must be on the gateway's LAN; ports
                            22, 53, 80, 443 and horizon's own ports are refused.
                            edit: a forward with the same proto:port is replaced
  --remove-forward P:PORT   edit: remove the forward for proto:port (repeatable)
  --sync                    trigger a global sync after the mutation

SERVICE FLAGS (delete)
  --delete-orphans          also retract what the delete strands: the zone SubZone
                            that gave the domain HTTPS, and the record published
                            at the DNS provider
  --keep-orphans            leave both in place (the SubZone keeps a cert SAN and
                            an http->https redirect; the DNS record keeps resolving)
  --yes                     skip the confirmation prompt
  --sync                    trigger a global sync after the mutation
  One of --delete-orphans/--keep-orphans is required only when the delete would
  actually strand something. Coverage inherited from a wildcard SubZone, and any
  SubZone another service still uses, are never touched.

HOST FLAGS (add)
  --name N                  host name (required)
  --ip IP                   host IP (required)
  --label k=v               label (repeatable)
  --sync                    trigger a global sync after the mutation

EXPORTER FLAGS (add)
  --job J                   exporter job name (required)
  --mode M                  port | service | static (inferred from flags if omitted)
  --port N                  port mode: port to expand across --host (default --host '*')
  --host H                  port mode: host name/IP (repeatable); '*' = all known hosts
  --target HOST:PORT        static mode: explicit scrape target (repeatable)
  --path P                  metrics path(s), CSV for candidates hz probes in order
                            (default /metrics; e.g. /metrics,/api/metrics)
  --bearer TOK              optional bearer token
  --label k=v               label (repeatable)
  --sync                    trigger a global sync after the mutation
  Modes: port = expand a port over hosts; service = one target per service
         backend not already opted-in per-service; static = explicit --target list.

The generated Prometheus scrape config is served at
  GET /integration/prometheus/scrape.yaml
  GET /integration/prometheus/targets.json

CONFIG MANAGER ('hz config')
  Was 'hz cm'. The old spelling still works and does the same thing; it prints a
  one-line notice on stderr so a script that still uses it keeps running.

  Environment keys live in a keystore on THIS machine, under $HZ_HOME or ~/.hz.
  hz never holds one: it stores blobs it cannot open. Every value is sealed and
  unsealed here, and the approval ceremony runs here rather than in the browser
  because a page served by hz cannot defend against hz.

  No command takes key material in argv — argv is world-readable through /proc.
  Keys come from the keystore, or from stdin ('hz config key import').

  Blessing a config is NOT here. An application pushes its own config by linking
  configmgr and calling configmgr.Push: the key-to-binding declaration is then
  compiled into the app rather than kept as a JSON file beside it, and there is
  no separate binary for a laptop or a build box to be missing. hz keeps only
  what is generic — the keys, the ceremony, and operations on blobs it cannot
  read.

KEY CUSTODY ('hz config recovery')
  A keystore on one machine is a single point of failure: lose it and the
  environment keys are gone, not locked. A recovery recipient is a recipient
  that is always approved — every environment key is wrapped to its PUBLIC key
  as it is minted, so the key survives the loss of that machine. The PRIVATE
  half lives in a password manager, never on a box and never in hz.

    hz config recovery keygen --name ops       mint a recovery keypair (terminal only)
    hz config recovery add ops --public-key K  register the PUBLIC half with hz
    hz config recovery backfill [acme/prod]    wrap the keys that already exist (under a prefix)
    hz config recovery ls                      which keys are covered, and by whom
    hz config recovery verify acme/prod/web/app    PROVE a recovery key opens one

  Run verify. A backup nobody has restored from is not a backup, and every
  other command here reports only that a blob was produced.

EXAMPLES
  hz service list
  hz setup
  hz service delete rt.example.net --delete-orphans --sync
  hz service create --name ebb --domain ebb.example.net \
    --backend 192.168.1.76:8300 --internal-only --health-check /healthz --sync
  hz service create --name ebb --domains-https ebb.example.net \
    --backend 192.168.1.76:8300 --sync                            # HTTPS from the start
  hz service create --name mix --domain lan.example.com --domains-https www.example.com \
    --backend 192.168.1.76:8080                                   # lan.* stays HTTP, www.* gets HTTPS
  hz service edit ebb --https --confirm --sync                    # turn on HTTPS for existing domains
  hz service edit grafana.example.net --metrics --sync   # opt into /metrics scraping
  hz project add redline                                          # declare ...
  hz env add redline/staging --posture staging                    # ... then declare ...
  hz service assign ebb redline/staging                           # ... then assign
  hz service unassign ebb                                         # out of the tree, still serving
  hz machine add ci-1 --segment seg:intern --segment seg:storefront \
    --note "publishes packages, deploys storefront"               # multi-homed, and it says why
  hz machine ls --multi-homed                                     # every box that bridges segments
  hz domain list
  hz domain ssl add ebb.example.net --sync
  hz domain ssl test-issue example.net                            # LE staging, nothing written; 1 per zone per 10m
  hz sync --wait
  hz schema service
  hz host add --name nas --ip 192.168.1.50 --label role=storage
  hz service edit web --backend @nas:8080                          # points at the DECLARATION, not the address
  hz host show nas                                                # what breaks if that box moves
  hz host set nas 192.168.1.51 --sync                             # it moved; one edit moves every record
  hz host show self                                               # what points at THIS gateway
  hz service edit app --internal-dns-ip @self                     # hz pointing at itself, per instance
  hz exporter add --job node --mode port --port 9100 --sync       # node_exporter on every known host
  hz exporter add --job app-metrics --mode service --path /api/metrics  # every non-opted-in service backend
  hz exporter add --job pg --mode static --target 192.168.1.60:9187 --label db=main
  hz exporter list
`

func main() {
	args := os.Args[1:]

	// Split leading global flags (--host/--token/--help/--version) from the command.
	cfgHost, cfgToken := "", ""
	var cmd string
	var rest []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--help" || a == "-h":
			fmt.Print(usage)
			return
		case a == "--version":
			cmd = "version"
			i = len(args)
		case a == "--host":
			i++
			if i < len(args) {
				cfgHost = args[i]
			}
		case a == "--token":
			i++
			if i < len(args) {
				cfgToken = args[i]
			}
		case strings.HasPrefix(a, "--host="):
			cfgHost = strings.TrimPrefix(a, "--host=")
		case strings.HasPrefix(a, "--token="):
			cfgToken = strings.TrimPrefix(a, "--token=")
		default:
			cmd = a
			rest = args[i+1:]
			i = len(args)
		}
	}

	if cmd == "" {
		fmt.Print(usage)
		return
	}
	if cmd == "version" {
		fmt.Printf("hz %s (built %s)\n", Version, BuildTime)
		return
	}
	if cmd == "schema" {
		if err := runSchema(rest); err != nil {
			fatal(err)
		}
		return
	}

	// Config is resolved lazily on first request, so flag parsing and --help on
	// any subcommand work without a config present.
	c := newClient(cfgHost, cfgToken)

	err := run(c, cmd, rest, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return // flag already printed usage to stderr
	}
	if err != nil {
		fatal(err)
	}
}

// run dispatches a command and, when it changed something, ends by reporting
// what is still waiting on a sync (to stderr, so stdout stays the command's).
func run(c *client, cmd string, rest []string, stderr io.Writer) error {
	err := dispatch(c, cmd, rest)
	if err == nil {
		reportPending(c, cmd, stderr)
	}
	return err
}

// dispatch maps a top-level command word onto its runner.
//
// It is a function rather than a switch inline in main() so a test can assert
// what a word dispatches to — which is what the 'cm' -> 'config' rename needs:
// the old spelling has to reach the same runner, and a rename whose old form
// silently does nothing is worse than no rename at all.
func dispatch(c *client, cmd string, rest []string) error {
	var err error
	switch cmd {
	case "service":
		err = runService(c, rest)
	case "setup":
		err = runSetup(c, rest)
	case "sync":
		err = runSync(c, rest)
	case "pending":
		err = runPending(c, rest)
	case "doctor":
		err = runDoctor(c, rest)
	case "ports":
		err = runPorts(c, rest)
	case "domain":
		err = runDomain(c, rest)
	case "dns":
		err = runDNS(c, rest)
	case "host":
		err = runHost(c, rest)
	case "exporter":
		err = runExporter(c, rest)
	case "project":
		err = runProject(c, rest)
	case "env", "environment":
		err = runEnvironment(c, rest)
	case "machine", "machines":
		err = runMachine(c, rest)
	case "vpn":
		err = runVPN(c, rest)
	case "nested":
		err = runNested(c, rest)
	case "instance", "instances":
		err = runInstance(c, rest)
	case "build-agent", "build-agents":
		err = runBuildAgent(c, rest)
	case "builder", "builders": // deprecated, one release
		err = runBuilder(c, rest)
	case "builds", "build":
		err = runBuilds(c, rest)
	case "segment", "segments":
		err = runSegment(c, rest)
	case "proposal", "proposals":
		err = runProposal(c, rest)
	case "admin-token":
		err = runAdminToken(c, rest)
	case "token":
		err = runToken(c, rest)
	case "feed":
		err = runFeed(c, rest)
	case "lines":
		err = runLines(c, rest)
	case "line":
		err = runLine(c, rest)
	case "import":
		err = runImport(c, rest)
	case "backup":
		err = runBackup(c, rest)
	case "config":
		err = runCM(c, rest)
	case "cm":
		// `cm` was the original spelling and it is in muscle memory, in the
		// plan docs, and — the part that decides this — in scripts on boxes
		// this repo cannot see. Breaking it silently would turn a rename into
		// an outage, so it keeps working and says so on stderr, where a
		// pipeline reading stdout is unaffected.
		fmt.Fprintln(os.Stderr, "hz: 'hz cm' is now 'hz config'. The old name still works; nothing else changed.")
		err = runCM(c, rest)
	default:
		err = fmt.Errorf("unknown command: %s\nRun 'hz --help'", cmd)
	}
	return err
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error: "+err.Error())
	os.Exit(1)
}

// --- config ---

type config struct {
	Host  string `json:"host"`
	Token string `json:"token"`
}

func loadConfig(flagHost, flagToken string) (config, error) {
	var cfg config

	path := hzConfigPath()
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &cfg); err != nil {
			return cfg, fmt.Errorf("parsing %s: %w", path, err)
		}
	}

	if v := os.Getenv("HZ_HOST"); v != "" {
		cfg.Host = v
	}
	if v := os.Getenv("HZ_TOKEN"); v != "" {
		cfg.Token = v
	}
	if flagHost != "" {
		cfg.Host = flagHost
	}
	if flagToken != "" {
		cfg.Token = flagToken
	}

	cfg.Host = strings.TrimRight(cfg.Host, "/")
	if cfg.Host == "" {
		return cfg, fmt.Errorf("no host: set \"host\" in ~/.hz_config, HZ_HOST, or --host")
	}
	if cfg.Token == "" {
		return cfg, fmt.Errorf("no token: set \"token\" in ~/.hz_config, HZ_TOKEN, or --token")
	}
	return cfg, nil
}

// --- http client with admin-token login ---

type client struct {
	flagHost  string
	flagToken string
	host      string
	token     string
	http      *http.Client
	loggedn   bool

	// mutated is set by a successful non-GET request, so the command can end
	// by saying what is still waiting on a sync (reportPending).
	mutated bool
	// syncRunning is set when a sync was started and not waited for: the
	// pending list is then mid-change and reporting it would mislead.
	syncRunning bool
}

func newClient(flagHost, flagToken string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{
		flagHost:  flagHost,
		flagToken: flagToken,
		http:      &http.Client{Timeout: 30 * time.Second, Jar: jar},
	}
}

// login resolves config (lazily, so offline flag parsing/--help works) and
// exchanges the admin token for a session cookie (stored in the jar).
//
// A personal API token skips all of that: it is sent as a bearer on every
// request instead. Exchanging one for a cookie would throw away the thing it
// is for — the audit line naming which of a user's credentials acted — and the
// login endpoint only ever accepted the shared token, so a personal token
// presented there is refused with a message about a token that is switched off.
func (c *client) login() error {
	if c.loggedn {
		return nil
	}
	if c.host == "" {
		cfg, err := loadConfig(c.flagHost, c.flagToken)
		if err != nil {
			return err
		}
		c.host, c.token = cfg.Host, cfg.Token
	}
	if c.isPersonalToken() || c.isProposerToken() {
		c.loggedn = true
		return nil
	}
	body, _ := json.Marshal(apitypes.LoginRequest{Token: c.token})
	resp, err := c.http.Post(c.host+"/api/v1/auth/login", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("login failed (%d): %s", resp.StatusCode, apiError(raw))
	}
	var lr apitypes.LoginResponse
	if err := json.Unmarshal(raw, &lr); err != nil || !lr.OK {
		return fmt.Errorf("login rejected: token is not the admin token")
	}
	if lr.Invite {
		return fmt.Errorf("token is an invite, not the admin token")
	}
	c.loggedn = true
	return nil
}

// isPersonalToken reports whether the configured credential is a personal API
// token rather than the shared admin token.
//
// Matched on hz's prefix rather than by trying a login and falling back: a
// failed login against a server with the shared token disabled is
// indistinguishable from a wrong token, and guessing wrong would report the
// misleading "restart hz with -enable-admin-token" to somebody whose credential
// is perfectly good.
func (c *client) isPersonalToken() bool {
	return strings.HasPrefix(c.token, apiTokenPrefix)
}

// isProposerToken: a proposer token (hz_prop_) is sent as a bearer like a
// personal one, never exchanged at the admin login. It can only file and read
// proposals; see `hz proposal`.
func (c *client) isProposerToken() bool {
	return strings.HasPrefix(c.token, db.ProposerTokenPrefix)
}

// apiTokenPrefix is db.APITokenPrefix. It was duplicated while cmd/hz never
// opened a database; `hz backup pull|verify` opens a snapshot, so cmd/hz links
// internal/db (and SQLite) now and the copy would only be a second answer.
const apiTokenPrefix = db.APITokenPrefix

// do issues an authenticated request. body may be nil. If out is non-nil the
// JSON response is decoded into it.
func (c *client) do(method, path string, body, out interface{}) error {
	if err := c.login(); err != nil {
		return err
	}
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, c.host+path, rdr)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	// The contract this build compiled against. hz embeds and serves this
	// binary, so it usually matches — but an operator with an older hz on their
	// PATH is exactly the skew this catches.
	hzapi.SetRequest(req.Header)
	if c.isProposerToken() {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if c.isPersonalToken() {
		req.Header.Set("Authorization", "Bearer "+c.token)
		// OTP= in the environment rather than a flag: it changes every thirty
		// seconds, so it belongs beside the invocation, not in a config file or
		// a shell history entry that will be wrong by the time it is read back.
		if otp := strings.TrimSpace(os.Getenv("OTP")); otp != "" {
			req.Header.Set("X-HZ-OTP", otp)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusUnauthorized && c.isPersonalToken() && os.Getenv("OTP") == "" {
		// Ask the server whether the token wanted a code, so the advice is
		// based on what it actually said rather than on a guess about why a
		// request was refused.
		if c.tokenWantsOTP() {
			return fmt.Errorf("this token requires a one-time code; re-run with " +
				"OTP=<code from your authenticator app>")
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &apiStatusError{
			Code: resp.StatusCode,
			Msg:  fmt.Sprintf("%s %s -> %d: %s", method, path, resp.StatusCode, apiError(raw)),
		}
	}
	if method != http.MethodGet && !strings.HasSuffix(strings.SplitN(path, "?", 2)[0], "/preview") {
		c.mutated = true
	}
	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decoding %s response: %w", path, err)
		}
	}
	return nil
}

// apiStatusError carries the HTTP status alongside the message so callers can
// branch on it — chiefly to tell "this server is too old to know that endpoint"
// apart from a real failure.
type apiStatusError struct {
	Code int
	Msg  string
}

func (e *apiStatusError) Error() string { return e.Msg }

// apiError extracts the {"error":"..."} message servers return, falling back to
// the raw body.
func apiError(raw []byte) string {
	var e struct {
		Error string `json:"error"`
	}
	if json.Unmarshal(raw, &e) == nil && e.Error != "" {
		return e.Error
	}
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return "(empty response)"
	}
	return s
}

// tokenWantsOTP asks the server whether this token is one that needs a
// one-time code. Best effort: if the check itself fails, the caller falls back
// to reporting the original error rather than inventing a cause.
func (c *client) tokenWantsOTP() bool {
	req, err := http.NewRequest(http.MethodGet, c.host+"/api/v1/auth/status", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	hzapi.SetRequest(req.Header)
	resp, err := c.http.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()

	var status struct {
		OTPRequired bool `json:"otpRequired"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&status); err != nil {
		return false
	}
	return status.OTPRequired
}
