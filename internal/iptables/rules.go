// Package iptables owns the horizon-managed iptables rule set: generating what
// the current config wants (ExpectedRules), generating what the *previous*
// config wanted (StaleRules, used to find drift), and a canonical form for
// set comparison in the classifier.
//
// The scope of "what horizon manages" is deliberately narrow — only the chains
// it touches:
//   - nat POSTROUTING  (a single MASQUERADE rule pinned to the default iface)
//   - filter FORWARD   (jump to WG-FORWARD + stateful return traffic)
//   - filter WG-FORWARD (per-peer profile rules + default drop)
//   - filter INPUT     (jump to WG-INPUT for wg-incoming traffic, plus one
//     `-s <addr>/32 -j DROP` per banned address)
//   - filter WG-INPUT  (MFA jail rules and `upstream`-profile rules for traffic
//     to the gateway itself)
//   - layer-4 port forwards (forwards.go): nat HZ-PREROUTING, nat
//     HZ-POSTROUTING and filter HZ-FORWARD, plus one jump into each from nat
//     PREROUTING (narrowed to that jump on readback), nat POSTROUTING and
//     filter FORWARD — only while a forward is configured
//
// Other iptables state on the host is none of horizon's business — the
// classifier treats it as "unknown" and leaves it alone unless the admin
// explicitly removes it via the IPTables tab. In particular, INPUT is read
// back only for horizon's WG-INPUT jump and for source-DROP rules (the shape
// of a ban): a typical host has a pile of unrelated INPUT rules (ufw, docker)
// and horizon must not claim them.
//
// The package is split along one seam, and the split is load-bearing for the
// hz-agent work (docs/design/architecture.md, "hz-agent de-roots the hz web surface"):
//
//	rules.go     pure  inputs in, desired rule set out.
//	forwards.go  pure  the layer-4 forward half of that rule set.
//	classify.go  pure  live ∪ expected ∪ stale ∪ blessed → a verdict per rule,
//	                   plus the iptables-save parser the reader feeds it.
//	reconcile.go root  the side effects: run iptables-save to read the host,
//	                   run iptables to add, delete and rebuild.
//
// Nothing in the pure half reads a file, runs a command, looks at a clock or
// consults the environment — everything arrives as an argument, so what a
// machine *should* have installed can be computed, diffed and tested without
// being on that machine and without being root. seam_test.go guards that.
package iptables

// This file is part of the PURE half of the package: config in, rules out.

import (
	"net"
	"strings"

	"github.com/iodesystems/homelab-horizon/internal/config"
)

// ForwardChainName is the chain horizon inserts per-peer profile rules into.
// Kept as a constant so both generators and callers use the same spelling.
const ForwardChainName = "WG-FORWARD"

// InputChainName is the chain that enforces the MFA jail for traffic addressed
// to the gateway itself.
//
// WG-FORWARD cannot do this job. Packets from a peer to the server's own wg0
// address are locally delivered, so they traverse INPUT and never reach
// FORWARD — a jailed peer could otherwise reach every daemon listening on the
// gateway (dnsmasq, sshd, and critically HAProxy, which would then originate
// LAN-bound connections *from the gateway* and sidestep WG-FORWARD entirely).
//
// The chain holds rules for jailed peers and `upstream`-profile peers only
// (upstreamRules), and has no catch-all DROP: every other peer falls through it
// untouched. With MFA off it is empty, and the
// INPUT jump is a no-op hash lookup.
const InputChainName = "WG-INPUT"

// jailDNSPort is opened to the gateway for jailed peers. Clients are handed
// the gateway as their resolver in the WG config, so with DNS blocked the
// captive portal is unreachable by name and the whole tunnel reads as "broken"
// rather than "locked" — a support call instead of a login. It widens the jail
// by exactly one on-box resolver.
const jailDNSPort = "53"

// Rule is one iptables rule in a stable, table/chain-aware form. Args is the
// rule body (everything that would appear after `-A <chain>` on the command
// line), split for easier programmatic manipulation.
//
// Canonical returns a deterministic string suitable for set membership — two
// rules with semantically equivalent specs produce the same string regardless
// of how they were constructed.
type Rule struct {
	Table string   // "nat", "filter"
	Chain string   // "POSTROUTING", "FORWARD", "WG-FORWARD"
	Args  []string // rule body, e.g. {"-o", "eth0", "-j", "MASQUERADE"}
}

// Canonical returns "<table>|<chain>|<space-joined-args>". The format is for
// internal comparison only; it's not valid iptables syntax. Stable across
// Go versions — arg order is preserved as provided because iptables treats
// arg order as significant for matching.
//
// Equivalence normalization: legacy `-m state --state X` and modern
// `-m conntrack --ctstate X` are semantically identical (the kernel treats
// them the same; iptables-nft transparently converts one to the other on
// some distros). Canonical collapses both to the conntrack form so the
// classifier sees them as the same rule and doesn't dup-insert when the
// emitted form and the saved form disagree.
//
// Likewise the implicit `-m tcp` / `-m udp` match module: `-p tcp --dport N`
// is accepted on input but always read back as `-p tcp -m tcp --dport N`, so
// the emitted and saved forms of every port rule differ by those two tokens.
// Left unnormalized, an MFA-jail chain looks permanently drifted and gets
// flushed and rebuilt on every reconcile tick — with the jail briefly absent
// each time — while the live rules pile up in the UI as "unknown".
func (r Rule) Canonical() string {
	return r.Table + "|" + r.Chain + "|" + strings.Join(canonicalizeArgs(r.Args), " ")
}

// canonicalizeArgs rewrites equivalent iptables match modules to a single
// canonical form for comparison. Currently handles state→conntrack only;
// extend here if other modules show similar legacy/modern divergence.
func canonicalizeArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		// `-m state --state X` → `-m conntrack --ctstate X`
		if args[i] == "-m" && i+3 < len(args) && args[i+1] == "state" && args[i+2] == "--state" {
			out = append(out, "-m", "conntrack", "--ctstate", args[i+3])
			i += 3
			continue
		}
		// Drop the implicit `-m tcp` / `-m udp`: it's what the kernel adds to
		// a `-p tcp`/`-p udp` rule on readback, and carries no meaning of its
		// own. Dropped from both sides, so the comparison stays symmetric.
		if args[i] == "-m" && i+1 < len(args) && (args[i+1] == "tcp" || args[i+1] == "udp") {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// String returns a human-readable form matching how iptables-save prints
// rules, useful for logging and UI display:
//
//	-t nat -A POSTROUTING -o eth0 -j MASQUERADE
func (r Rule) String() string {
	return "-t " + r.Table + " -A " + r.Chain + " " + strings.Join(r.Args, " ")
}

// Inputs carries the variable inputs that drive rule generation. Pulled out of
// *config.Config so that StaleRules can substitute LastLocalIface / LastLanCIDR
// without mutating the live config.
type Inputs struct {
	WGInterface string          // "wg0"
	OutIface    string          // default-route iface, e.g. "eth0"
	VPNRange    string          // "10.100.0.0/24"
	LanCIDR     string          // "192.168.1.0/24" — may be empty
	Peers       []PeerInput     // per-peer facts (IP, profile, MFA jail status)
	ServerWGIP  string          // "10.100.0.1" — for MFA jail rule
	ListenPort  string          // horizon's HTTP port, for MFA jail rule
	JailedPeers map[string]bool // peer name → currently MFA-jailed

	// HAProxyPorts are the gateway's HAProxy bind ports (80/443). Jailed peers
	// are allowed to reach them so HAProxy can apply the L7 half of the jail —
	// which vhost they asked for is a question only it can answer. Empty when
	// HAProxy is disabled, in which case the jail stays purely L3.
	HAProxyPorts []string
	Profiles     map[string]string // peer name → profile

	// Limits are the VPN clients held to a short list of destinations
	// (config.VPNDestinations, LimitsFromConfig): peer name → entries. A
	// peer absent here reaches what its profile allows; present with no
	// entries, DNS and the portal only. See limits.go.
	Limits LimitSet

	// GatewayLANIP is the gateway's own LAN address (config local_interface).
	// Jailed peers may reach HAProxy's ports there as well as on ServerWGIP:
	// split DNS answers the kiosk/portal name with this address, so a jail
	// that admitted only the WG address dropped the very page that frees the
	// peer (2026-12-04). Only HAProxy's ports: its L7 jail then decides.
	GatewayLANIP string

	// Forwards are the layer-4 port forwards to emit (see forwards.go).
	// ReservedPorts are gateway ports no forward may claim
	// (config.ForwardReservedPorts); the generator enforces them on top of its
	// fixed set, so a forward skipped here is never installed.
	Forwards      []ForwardInput
	ReservedPorts map[int]string

	// BannedIPs are the addresses horizon wants dropped in filter INPUT — the
	// IPs from cfg.IPBans, minus any whose ExpiresAt has passed. The expiry
	// filtering is the caller's because it needs a clock and this half has
	// none; emitting an already-expired ban would have the reconciler reinstall
	// a rule the 30s expiry loop is on its way to removing.
	//
	// Supplying them makes a ban an EXPECTED rule: horizon generates it, so the
	// classifier calls it horizon's own and the IPTables tab offers no action
	// on it (a ban is lifted through the Bans API, not by unblessing a rule).
	// Leave it empty and a live ban rule falls to "unknown", which is what the
	// reconciler saw before bans were modelled at all.
	BannedIPs []string
}

// PeerInput is the subset of a WG peer we need to emit forward rules. Keeping
// this type here (instead of reusing wireguard.Peer) avoids a cycle since
// wireguard will eventually call into this package.
type PeerInput struct {
	Name       string
	IP         string // /32 address, e.g. "10.100.0.42"
	AllowedIPs string // raw AllowedIPs string if IP is empty we can parse it
}

// ExpectedRules generates the rule set horizon wants to see installed, given
// the inputs. Order within the returned slice is deterministic but doesn't
// match runtime insertion order — the classifier compares by canonical form,
// not by position.
//
// Returns an empty slice for trivially-empty inputs (no WG interface). Callers
// should handle that case however they prefer (e.g. skip reconciliation).
func ExpectedRules(in Inputs) []Rule {
	if in.WGInterface == "" {
		return nil
	}

	rules := make([]Rule, 0, 9+5*len(in.Peers))

	// nat POSTROUTING: one MASQUERADE rule pinned to the default iface.
	if in.OutIface != "" {
		rules = append(rules, Rule{
			Table: "nat",
			Chain: "POSTROUTING",
			Args:  []string{"-o", in.OutIface, "-j", "MASQUERADE"},
		})
	}

	// filter FORWARD: jump to WG-FORWARD + stateful return traffic.
	rules = append(rules, Rule{
		Table: "filter",
		Chain: "FORWARD",
		Args:  []string{"-i", in.WGInterface, "-j", ForwardChainName},
	})
	rules = append(rules, Rule{
		Table: "filter",
		Chain: "FORWARD",
		Args:  []string{"-o", in.WGInterface, "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"},
	})

	// filter INPUT: jump to WG-INPUT for wg-incoming traffic. Emitted
	// unconditionally (not only when peers are jailed) so the enforcement
	// point is already in place when MFA is switched on, and so the rule
	// doesn't flap in and out on every jail transition.
	rules = append(rules, Rule{
		Table: "filter",
		Chain: "INPUT",
		Args:  []string{"-i", in.WGInterface, "-j", InputChainName},
	})

	rules = append(rules, banRules(in.BannedIPs)...)

	// WG-FORWARD / WG-INPUT bodies: per-peer rules + default drop.
	for _, p := range in.Peers {
		ip := p.IP
		if ip == "" {
			ip = peerIP(p.AllowedIPs)
		}
		if ip == "" {
			continue
		}

		// MFA jail takes precedence over profile. Enforced on both paths:
		// WG-FORWARD drops everything transiting the gateway, WG-INPUT drops
		// everything addressed to the gateway except the portal (and DNS).
		//
		// Fails open when we can't name the portal: emitting the DROPs
		// without the matching ACCEPTs would strand the peer with no way to
		// reach the very page that un-jails it.
		if in.JailedPeers[p.Name] && in.ServerWGIP != "" && in.ListenPort != "" {
			rules = append(rules, Rule{
				Table: "filter",
				Chain: ForwardChainName,
				Args:  []string{"-s", ip + "/32", "-j", "DROP"},
			})
			for _, allow := range jailAllows(in.ListenPort, in.HAProxyPorts) {
				args := append([]string{"-s", ip + "/32", "-d", in.ServerWGIP + "/32"}, allow...)
				rules = append(rules, Rule{
					Table: "filter",
					Chain: InputChainName,
					Args:  append(args, "-j", "ACCEPT"),
				})
			}
			if lan := in.GatewayLANIP; lan != "" && lan != in.ServerWGIP {
				for _, port := range in.HAProxyPorts {
					if port == "" {
						continue
					}
					rules = append(rules, Rule{
						Table: "filter",
						Chain: InputChainName,
						Args:  []string{"-s", ip + "/32", "-d", lan + "/32", "-p", "tcp", "--dport", port, "-j", "ACCEPT"},
					})
				}
			}
			rules = append(rules, Rule{
				Table: "filter",
				Chain: InputChainName,
				Args:  []string{"-s", ip + "/32", "-j", "DROP"},
			})
			continue
		}

		profile := in.Profiles[p.Name]
		if profile == "" {
			profile = "lan-access"
		}

		// A limited client: its short list, in place of its profile's
		// rules (and never wider than them). Upstream takes no limit.
		if ds, limited := in.Limits[p.Name]; limited && profile != "upstream" {
			rules = append(rules, limitRules(ip, ds, in, profile)...)
			continue
		}

		switch profile {
		case "upstream":
			rules = append(rules, upstreamRules(ip, in.ServerWGIP, in.ListenPort)...)
		case "full-tunnel":
			rules = append(rules, Rule{
				Table: "filter",
				Chain: ForwardChainName,
				Args:  []string{"-s", ip + "/32", "-j", "ACCEPT"},
			})
		case "vpn-only":
			if in.VPNRange != "" {
				rules = append(rules, Rule{
					Table: "filter",
					Chain: ForwardChainName,
					Args:  []string{"-s", ip + "/32", "-d", in.VPNRange, "-j", "ACCEPT"},
				})
			}
			rules = append(rules, Rule{
				Table: "filter",
				Chain: ForwardChainName,
				Args:  []string{"-s", ip + "/32", "-j", "DROP"},
			})
		default: // lan-access
			if in.VPNRange != "" {
				rules = append(rules, Rule{
					Table: "filter",
					Chain: ForwardChainName,
					Args:  []string{"-s", ip + "/32", "-d", in.VPNRange, "-j", "ACCEPT"},
				})
			}
			if in.LanCIDR != "" {
				rules = append(rules, Rule{
					Table: "filter",
					Chain: ForwardChainName,
					Args:  []string{"-s", ip + "/32", "-d", in.LanCIDR, "-j", "ACCEPT"},
				})
			}
			rules = append(rules, Rule{
				Table: "filter",
				Chain: ForwardChainName,
				Args:  []string{"-s", ip + "/32", "-j", "DROP"},
			})
		}
	}

	// Default drop — anything not matched above.
	rules = append(rules, Rule{
		Table: "filter",
		Chain: ForwardChainName,
		Args:  []string{"-j", "DROP"},
	})

	rules = withGatewayReplies(rules)

	// Layer-4 port forwards: jumps plus the HZ-* chain bodies. Nothing when
	// no forward is configured. Never touches INPUT.
	rules = append(rules, forwardRules(in)...)

	return rules
}

// StaleRules returns what horizon *would have* generated under the previous
// iface/CIDR, for use by the classifier to identify drift. Returns empty if
// neither LastLocalIface nor LastLanCIDR is persisted (nothing to diff against).
//
// Substitutes only the network coordinates — peers, profiles, VPN range, and
// server WG IP come from the current config because they're unchanged by an
// interface swap. The only thing an iface/CIDR change rewrites is MASQUERADE's
// `-o` and lan-access's `-d <LanCIDR>`.
//
// BANS ARE DELIBERATELY ABSENT (Inputs.BannedIPs is left empty below). A ban
// rule does not depend on the interface, so it is not iface drift; and stale is
// the one classification Reconcile DELETES. Feeding the ban list in here would
// make "lifted in config" mean "deleted from the kernel by the next reconcile
// tick" — which is a wider delete scope than horizon had before, and removing
// the live rule is unbanIP's explicit job while handlers_ban.go is the writer.
// A ban that leaves the config therefore reads as unknown and is left alone.
// See TestBanRemovedFromConfigIsUnknownNotStale.
//
// The forward jumps (ForwardJumpRules) are always included. Classify ranks
// expected above stale, so they stay while any forward exists and are deleted
// once the last one is removed — without that, the jumps would outlive every
// forward as "unknown" rules in built-in chains.
func StaleRules(cfg *config.Config, peers []PeerInput, serverWGIP, listenPort string) []Rule {
	jumps := ForwardJumpRules()
	if cfg.LastLocalIface == "" && cfg.LastLanCIDR == "" {
		return jumps
	}
	return append(staleIfaceRules(cfg, peers, serverWGIP, listenPort), jumps...)
}

// staleIfaceRules is the previous-iface/CIDR half of StaleRules.
func staleIfaceRules(cfg *config.Config, peers []PeerInput, serverWGIP, listenPort string) []Rule {
	in := Inputs{
		WGInterface:  cfg.WGInterface,
		OutIface:     cfg.LastLocalIface,
		VPNRange:     cfg.VPNRange,
		LanCIDR:      cfg.LastLanCIDR,
		Peers:        peers,
		ServerWGIP:   serverWGIP,
		ListenPort:   listenPort,
		JailedPeers:  cfg.GetJailedPeers(),
		HAProxyPorts: cfg.HAProxyJailPorts(),
		Profiles:     cfg.VPNProfiles,
		GatewayLANIP: cfg.LocalInterface,
		Limits:       LimitsFromConfig(cfg),
	}
	return ExpectedRules(in)
}

// banRules emits one `filter INPUT -s <addr>/32 -j DROP` per banned address.
//
// EMITTED IN READBACK FORM. handlers_ban.go inserts `-s <addr> -j DROP` and the
// kernel prints it back as `-s <addr>/32 -j DROP`. Canonical does not normalize
// a host address to its /32, so emitting the bare form would mean the expected
// rule never matches the live one: the reconciler would read the ban as
// missing and insert a second copy on every pass. TestBanRuleReadbackRoundTrip
// is the guard.
//
// IPv4 ONLY. `iptables` is the v4 binary, so a v6 entry in cfg.IPBans has no
// live rule and cannot get one — handlers_ban.go's own insert fails for it.
// Generating a rule horizon can never install would show as a permanently
// missing expected rule and a failed add every pass, so the address is parsed
// and anything that is not a v4 host address is skipped. (Fixing the v6 ban
// path itself is handlers_ban.go's problem, not the generator's.)
//
// Only reached when there is a WireGuard interface: ExpectedRules returns
// nothing without one, and that stays true with bans. An empty expected set is
// how iptablesSectionFor says "horizon manages no firewall on this box"; a
// lone ban rule must not flip a WG-less machine into managed.
func banRules(bannedIPs []string) []Rule {
	out := make([]Rule, 0, len(bannedIPs))
	for _, b := range bannedIPs {
		ip := net.ParseIP(strings.TrimSpace(b))
		if ip == nil || ip.To4() == nil {
			continue
		}
		out = append(out, Rule{
			Table: "filter",
			Chain: "INPUT",
			Args:  []string{"-s", ip.String() + "/32", "-j", "DROP"},
		})
	}
	return out
}

// jailAllows returns the destination-port matchers a jailed peer is permitted
// to reach on the gateway, in rule order: horizon direct, HAProxy (where the
// L7 jail then decides which vhost), DNS.
//
// Shared by the generator here and internal/wireguard's immediate-apply path so
// the two can't drift — a jailed peer allowed through one and not the other is
// either a lockout or a hole, depending on which way it drifts.
func jailAllows(listenPort string, haproxyPorts []string) [][]string {
	allows := [][]string{{"-p", "tcp", "--dport", listenPort}}
	for _, p := range haproxyPorts {
		if p == "" || p == listenPort {
			continue
		}
		allows = append(allows, []string{"-p", "tcp", "--dport", p})
	}
	return append(allows,
		[]string{"-p", "udp", "--dport", jailDNSPort},
		[]string{"-p", "tcp", "--dport", jailDNSPort},
	)
}

// upstreamRules is the `upstream` profile (config.ProfileUpstream): a nested hz
// reaching this hz's API and nothing else.
//
//	WG-INPUT    -s <ip>/32 -d <serverWGIP>/32 -p tcp --dport <listenPort> -j ACCEPT
//	WG-INPUT    -s <ip>/32 -j DROP
//	WG-FORWARD  -s <ip>/32 -j DROP
//
// The one admitted port is hz's own listener — the port jailAllows calls
// "horizon direct" (the first matcher it returns) and the one a VPN admin's
// browser reaches hz on at the gateway's WG address. Not HAProxy's ports: HAProxy
// fronts every vhost, LAN backends included, so admitting them would forward
// the child to the LAN at L7 from the gateway itself. Not DNS: the child is
// given an IP (config.ParentAPIURL), not a name. The existing profiles put no
// rule in WG-INPUT at all, which is why they reach every daemon on the gateway;
// this one is the first that closes INPUT.
//
// FAILS CLOSED, the opposite of the MFA jail: without the gateway's address or
// hz's port there is no API rule to emit, and the DROPs are emitted anyway. The
// jail fails open because a person would be stranded from the page that frees
// them; an upstream client is a machine, and failing open would hand it every
// listener on the gateway.
func upstreamRules(ip, serverWGIP, listenPort string) []Rule {
	src := ip + "/32"
	var out []Rule
	if serverWGIP != "" && listenPort != "" {
		out = append(out, Rule{
			Table: "filter",
			Chain: InputChainName,
			Args:  []string{"-s", src, "-d", serverWGIP + "/32", "-p", "tcp", "--dport", listenPort, "-j", "ACCEPT"},
		})
	}
	return append(out,
		Rule{Table: "filter", Chain: InputChainName, Args: []string{"-s", src, "-j", "DROP"}},
		Rule{Table: "filter", Chain: ForwardChainName, Args: []string{"-s", src, "-j", "DROP"}},
	)
}

// gatewayRepliesRule accepts, in WG-INPUT, the replies on connections the
// GATEWAY opened to a peer — HAProxy proxying to a backend on a VPN client, hz
// probing it. Without it a jailed or upstream peer's per-peer DROP also ate
// its SYN-ACKs, so a service whose backend is that peer hung (seen live
// 2026-11-07: <a service> → a vpn-only client, half-open SYNs).
//
// `--ctdir REPLY` is the point. Plain RELATED,ESTABLISHED would also keep
// alive every connection the PEER opened before it was jailed (an SSH session
// to the gateway survives the jail); in the reply direction only flows whose
// original direction was gateway → peer match, so the jail still stops the
// peer from opening, or continuing, anything of its own.
//
// Emitted in iptables-save readback form, like every other expected rule.
var gatewayRepliesRule = Rule{
	Table: "filter",
	Chain: InputChainName,
	Args:  []string{"-m", "conntrack", "--ctstate", "ESTABLISHED", "--ctdir", "REPLY", "-j", "ACCEPT"},
}

// withGatewayReplies puts gatewayRepliesRule first in WG-INPUT, and only when
// WG-INPUT has per-peer rules at all: an empty WG-INPUT is what "nobody jailed,
// no upstream peer" looks like, and stays exactly that.
func withGatewayReplies(rules []Rule) []Rule {
	for i, r := range rules {
		if r.Table == "filter" && r.Chain == InputChainName {
			out := make([]Rule, 0, len(rules)+1)
			out = append(out, rules[:i]...)
			out = append(out, gatewayRepliesRule)
			return append(out, rules[i:]...)
		}
	}
	return rules
}

// peerIP pulls the first /32 IP from an AllowedIPs string, falling back to
// whatever's before the first `/` on the first entry.
func peerIP(allowedIPs string) string {
	for _, part := range strings.Split(allowedIPs, ",") {
		part = strings.TrimSpace(part)
		if strings.HasSuffix(part, "/32") {
			return strings.TrimSuffix(part, "/32")
		}
	}
	parts := strings.Split(strings.TrimSpace(allowedIPs), "/")
	if len(parts) > 0 {
		return parts[0]
	}
	return ""
}
