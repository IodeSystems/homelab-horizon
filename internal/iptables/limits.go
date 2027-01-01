package iptables

import (
	"net/netip"
	"sort"
	"strconv"

	"github.com/iodesystems/homelab-horizon/internal/config"
)

// A limited VPN client (config.VPNDestinations): the rules that hold it to its
// short list on both of the gateway's paths. See config/destinations.go for
// what the entries mean; this file only renders them.
//
//	WG-FORWARD  -s <ip>/32 -d <entry ∩ profile reach> [-p P --dport N] -j ACCEPT   (per entry, per reach)
//	WG-FORWARD  -s <ip>/32 -j DROP
//	WG-INPUT    -s <ip>/32 -d <gw>/32 -p udp|tcp --dport 53 -j ACCEPT              (DNS, always)
//	WG-INPUT    -s <ip>/32 -d <wg ip>/32 -p tcp --dport <hz port> -j ACCEPT        ("hz")
//	WG-INPUT    -s <ip>/32 -d <gw>/32 -p tcp --dport <haproxy port> -j ACCEPT      (any "service:")
//	WG-INPUT    -s <ip>/32 -d <gw>/32 [-p P --dport N] -j ACCEPT                   (an entry naming the gateway)
//	WG-INPUT    -s <ip>/32 -j DROP
//
// <gw> is each of the gateway's addresses a client reaches: its WireGuard
// address and its LAN address.
//
// A limit NARROWS the profile, never widens it: an entry outside what the
// profile reaches yields no rule (a vpn-only client limited to a LAN address
// still reaches nothing on the LAN). The intersection of two networks is the
// smaller one when one holds the other, else nothing.

// LimitSet is peer name -> parsed entries; see Inputs.Limits.
type LimitSet = map[string][]config.Destination

// LimitsFromConfig translates config.VPNDestinations for the generator: peer
// name -> parsed entries. A peer with a limit is present even with no entries
// (it then reaches DNS and the portal only).
func LimitsFromConfig(cfg *config.Config) LimitSet {
	if len(cfg.VPNDestinations) == 0 {
		return nil
	}
	out := make(map[string][]config.Destination, len(cfg.VPNDestinations))
	for name := range cfg.VPNDestinations {
		ds, _ := cfg.DestinationLimitFor(name)
		out[name] = ds
	}
	return out
}

// profileReach is what a profile may reach through WG-FORWARD, as networks.
func profileReach(profile, vpnRange, lanCIDR string) []netip.Prefix {
	var out []netip.Prefix
	add := func(s string) {
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
		}
	}
	switch profile {
	case config.ProfileFullTunnel:
		add("0.0.0.0/0")
	case config.ProfileVPNOnly:
		add(vpnRange)
	default: // lan-access
		add(vpnRange)
		add(lanCIDR)
	}
	return out
}

// intersect returns the overlap of two networks: the smaller when one holds
// the other. CIDR blocks either nest or are disjoint.
func intersect(a, b netip.Prefix) (netip.Prefix, bool) {
	switch {
	case a.Bits() >= b.Bits() && b.Contains(a.Addr()):
		return a, true
	case b.Bits() > a.Bits() && a.Contains(b.Addr()):
		return b, true
	}
	return netip.Prefix{}, false
}

func prefixArg(p netip.Prefix) string {
	return p.Masked().String()
}

func portArgs(d config.Destination) []string {
	if d.Proto == "" {
		return nil
	}
	return []string{"-p", d.Proto, "--dport", strconv.Itoa(d.Port)}
}

// limitRules renders one limited client's rules. Called in place of its
// profile's rules; the caller has already handled the jail and upstream.
func limitRules(ip string, ds []config.Destination, in Inputs, profile string) []Rule {
	src := ip + "/32"
	var fwd, inp []Rule
	seen := map[string]bool{}
	addRule := func(dst *[]Rule, chain string, args []string) {
		r := Rule{Table: "filter", Chain: chain, Args: args}
		if seen[r.String()] {
			return
		}
		seen[r.String()] = true
		*dst = append(*dst, r)
	}

	// The gateway's own addresses a client reaches.
	var gws []string
	for _, g := range []string{in.ServerWGIP, in.GatewayLANIP} {
		if g == "" {
			continue
		}
		dup := false
		for _, have := range gws {
			dup = dup || have == g
		}
		if !dup {
			gws = append(gws, g)
		}
	}

	wantHZ, wantWeb := false, false
	reach := profileReach(profile, in.VPNRange, in.LanCIDR)
	for _, d := range ds {
		switch d.Kind {
		case config.DestHZ:
			wantHZ = true
		case config.DestService:
			wantWeb = true
		case config.DestNet:
			for _, r := range reach {
				x, ok := intersect(d.Prefix, r)
				if !ok {
					continue
				}
				addRule(&fwd, ForwardChainName, append(append([]string{"-s", src, "-d", prefixArg(x)}, portArgs(d)...), "-j", "ACCEPT"))
			}
			for _, g := range gws {
				a, err := netip.ParseAddr(g)
				if err != nil || !d.Prefix.Contains(a) {
					continue
				}
				addRule(&inp, InputChainName, append(append([]string{"-s", src, "-d", g + "/32"}, portArgs(d)...), "-j", "ACCEPT"))
			}
		}
	}

	for _, g := range gws {
		for _, proto := range []string{"udp", "tcp"} {
			addRule(&inp, InputChainName, []string{"-s", src, "-d", g + "/32", "-p", proto, "--dport", jailDNSPort, "-j", "ACCEPT"})
		}
	}
	if wantHZ && in.ServerWGIP != "" && in.ListenPort != "" {
		addRule(&inp, InputChainName, []string{"-s", src, "-d", in.ServerWGIP + "/32", "-p", "tcp", "--dport", in.ListenPort, "-j", "ACCEPT"})
	}
	if wantWeb {
		ports := append([]string(nil), in.HAProxyPorts...)
		sort.Strings(ports)
		for _, g := range gws {
			for _, p := range ports {
				if p == "" {
					continue
				}
				addRule(&inp, InputChainName, []string{"-s", src, "-d", g + "/32", "-p", "tcp", "--dport", p, "-j", "ACCEPT"})
			}
		}
	}

	fwd = append(fwd, Rule{Table: "filter", Chain: ForwardChainName, Args: []string{"-s", src, "-j", "DROP"}})
	inp = append(inp, Rule{Table: "filter", Chain: InputChainName, Args: []string{"-s", src, "-j", "DROP"}})
	return append(fwd, inp...)
}
