package iptables

import (
	"strings"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/config"
)

func TestRuleCanonical(t *testing.T) {
	r := Rule{Table: "nat", Chain: "POSTROUTING", Args: []string{"-o", "eth0", "-j", "MASQUERADE"}}
	want := "nat|POSTROUTING|-o eth0 -j MASQUERADE"
	if got := r.Canonical(); got != want {
		t.Errorf("Canonical() = %q, want %q", got, want)
	}
}

// TestRuleCanonicalNormalizesStateAndConntrack pins the equivalence between
// legacy `-m state --state X` and modern `-m conntrack --ctstate X`. Without
// this, the reconciler dup-inserts the FORWARD return-traffic rule on every
// 60s tick when iptables-nft rewrites the saved form to conntrack — slowly
// growing FORWARD until WG forwarding performance collapses.
func TestRuleCanonicalNormalizesStateAndConntrack(t *testing.T) {
	legacy := Rule{
		Table: "filter",
		Chain: "FORWARD",
		Args:  []string{"-o", "wg0", "-m", "state", "--state", "RELATED,ESTABLISHED", "-j", "ACCEPT"},
	}
	modern := Rule{
		Table: "filter",
		Chain: "FORWARD",
		Args:  []string{"-o", "wg0", "-m", "conntrack", "--ctstate", "RELATED,ESTABLISHED", "-j", "ACCEPT"},
	}
	if legacy.Canonical() != modern.Canonical() {
		t.Errorf("state/conntrack forms must canonicalize equal:\n  legacy:   %q\n  modern:   %q",
			legacy.Canonical(), modern.Canonical())
	}
	want := "filter|FORWARD|-o wg0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT"
	if legacy.Canonical() != want {
		t.Errorf("canonical form should be the conntrack one, got %q", legacy.Canonical())
	}
}

// TestRuleCanonicalNormalizesImplicitProtoMatch pins the other readback
// asymmetry. hz emits `-p tcp --dport N`; iptables-save always reports
// `-p tcp -m tcp --dport N`. Without collapsing those, every MFA-jail port
// rule reads as drifted forever — the chain is flushed and rebuilt on each
// 60s tick (jail momentarily absent) and the live rules show up as "unknown"
// in the IPTables tab. Caught by bin/e2e, not by rule-generation tests.
func TestRuleCanonicalNormalizesImplicitProtoMatch(t *testing.T) {
	emitted := Rule{
		Table: "filter",
		Chain: InputChainName,
		Args:  []string{"-s", "10.100.0.2/32", "-p", "tcp", "--dport", "8080", "-j", "ACCEPT"},
	}
	readback := Rule{
		Table: "filter",
		Chain: InputChainName,
		Args:  []string{"-s", "10.100.0.2/32", "-p", "tcp", "-m", "tcp", "--dport", "8080", "-j", "ACCEPT"},
	}
	if emitted.Canonical() != readback.Canonical() {
		t.Errorf("emitted and readback forms must canonicalize equal:\n  emitted:  %q\n  readback: %q",
			emitted.Canonical(), readback.Canonical())
	}

	udpEmitted := Rule{Table: "filter", Chain: InputChainName, Args: []string{"-p", "udp", "--dport", "53", "-j", "ACCEPT"}}
	udpReadback := Rule{Table: "filter", Chain: InputChainName, Args: []string{"-p", "udp", "-m", "udp", "--dport", "53", "-j", "ACCEPT"}}
	if udpEmitted.Canonical() != udpReadback.Canonical() {
		t.Errorf("udp forms must canonicalize equal:\n  %q\n  %q", udpEmitted.Canonical(), udpReadback.Canonical())
	}

	// A non-implicit match module must survive — dropping `-m multiport`
	// would make two genuinely different rules compare equal.
	multi := Rule{Table: "filter", Chain: InputChainName, Args: []string{"-p", "tcp", "-m", "multiport", "--dports", "80,443", "-j", "ACCEPT"}}
	if !strings.Contains(multi.Canonical(), "multiport") {
		t.Errorf("non-implicit match modules must be preserved, got %q", multi.Canonical())
	}
}

func TestRuleString(t *testing.T) {
	r := Rule{Table: "filter", Chain: "FORWARD", Args: []string{"-i", "wg0", "-j", "WG-FORWARD"}}
	want := "-t filter -A FORWARD -i wg0 -j WG-FORWARD"
	if got := r.String(); got != want {
		t.Errorf("String() = %q, want %q", got, want)
	}
}

func TestExpectedRulesEmptyInputs(t *testing.T) {
	if got := ExpectedRules(Inputs{}); got != nil {
		t.Errorf("empty WGInterface should produce nil, got %v", got)
	}
}

func TestExpectedRulesMinimal(t *testing.T) {
	in := Inputs{
		WGInterface: "wg0",
		OutIface:    "eth0",
	}
	got := ExpectedRules(in)
	// Expect: MASQUERADE + FORWARD jump + FORWARD return + INPUT jump +
	// default drop. No peers so no per-peer rules — and in particular no
	// WG-INPUT body, since only jailed peers get entries there.
	if len(got) != 5 {
		t.Fatalf("want 5 rules, got %d: %v", len(got), got)
	}
	wantCanon := []string{
		"nat|POSTROUTING|-o eth0 -j MASQUERADE",
		"filter|FORWARD|-i wg0 -j WG-FORWARD",
		"filter|FORWARD|-o wg0 -m conntrack --ctstate RELATED,ESTABLISHED -j ACCEPT",
		"filter|INPUT|-i wg0 -j WG-INPUT",
		"filter|WG-FORWARD|-j DROP",
	}
	for i, w := range wantCanon {
		if got[i].Canonical() != w {
			t.Errorf("rule[%d] = %q, want %q", i, got[i].Canonical(), w)
		}
	}
}

func TestExpectedRulesLanAccessProfile(t *testing.T) {
	in := Inputs{
		WGInterface: "wg0",
		OutIface:    "eth0",
		VPNRange:    "10.100.0.0/24",
		LanCIDR:     "192.168.1.0/24",
		Peers:       []PeerInput{{Name: "alice", IP: "10.100.0.42"}},
		Profiles:    map[string]string{"alice": "lan-access"},
	}
	got := ExpectedRules(in)
	// alice gets: VPN allow + LAN allow + DROP = 3 peer rules. Nothing in
	// WG-INPUT — she isn't jailed, so she falls through it.
	// Plus MASQUERADE + FORWARD x2 + INPUT jump + default DROP = 5 framing.
	if len(got) != 8 {
		t.Fatalf("want 8 rules, got %d:\n%v", len(got), got)
	}
	for _, r := range got {
		if r.Chain == InputChainName {
			t.Errorf("unjailed peer should have no %s rules, got %v", InputChainName, r)
		}
	}
	// Verify alice's LAN-allow rule is present.
	found := false
	for _, r := range got {
		if r.Canonical() == "filter|WG-FORWARD|-s 10.100.0.42/32 -d 192.168.1.0/24 -j ACCEPT" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected alice's lan-access rule, not found in:\n%v", got)
	}
}

func TestExpectedRulesFullTunnelProfile(t *testing.T) {
	in := Inputs{
		WGInterface: "wg0",
		OutIface:    "eth0",
		VPNRange:    "10.100.0.0/24",
		Peers:       []PeerInput{{Name: "bob", IP: "10.100.0.5"}},
		Profiles:    map[string]string{"bob": "full-tunnel"},
	}
	got := ExpectedRules(in)
	// bob gets a single bare ACCEPT (no VPN/LAN split, no drop).
	found := false
	for _, r := range got {
		if r.Canonical() == "filter|WG-FORWARD|-s 10.100.0.5/32 -j ACCEPT" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected bob's full-tunnel accept, got:\n%v", got)
	}
}

func TestExpectedRulesMFAJailOverridesProfile(t *testing.T) {
	in := Inputs{
		WGInterface: "wg0",
		OutIface:    "eth0",
		VPNRange:    "10.100.0.0/24",
		Peers:       []PeerInput{{Name: "mallory", IP: "10.100.0.99"}},
		Profiles:    map[string]string{"mallory": "full-tunnel"}, // would normally bypass
		JailedPeers: map[string]bool{"mallory": true},
		ServerWGIP:  "10.100.0.1",
		ListenPort:  "8080",
	}
	got := ExpectedRules(in)
	// Jail replaces full-tunnel with a bare DROP on the transit path, and
	// portal/DNS exceptions plus a DROP on the gateway-local path.
	want := map[string]bool{
		"filter|WG-FORWARD|-s 10.100.0.99/32 -j DROP":                                      false,
		"filter|WG-INPUT|-s 10.100.0.99/32 -d 10.100.0.1/32 -p tcp --dport 8080 -j ACCEPT": false,
		"filter|WG-INPUT|-s 10.100.0.99/32 -d 10.100.0.1/32 -p udp --dport 53 -j ACCEPT":   false,
		"filter|WG-INPUT|-s 10.100.0.99/32 -d 10.100.0.1/32 -p tcp --dport 53 -j ACCEPT":   false,
		"filter|WG-INPUT|-s 10.100.0.99/32 -j DROP":                                        false,
	}
	for _, r := range got {
		if _, ok := want[r.Canonical()]; ok {
			want[r.Canonical()] = true
		}
		if r.Canonical() == "filter|WG-FORWARD|-s 10.100.0.99/32 -j ACCEPT" {
			t.Errorf("MFA jail should suppress full-tunnel ACCEPT, but found it")
		}
	}
	for canon, found := range want {
		if !found {
			t.Errorf("MFA jail missing rule %q in:\n%v", canon, got)
		}
	}
}

// TestExpectedRulesMFAJailDropsAfterAcceptsInInputChain pins ordering inside
// WG-INPUT. iptables is first-match-wins, so a `-s peer -j DROP` emitted
// before the portal ACCEPT would jail the peer with no way to reach the page
// that un-jails it — a lockout that looks identical to a broken tunnel.
func TestExpectedRulesMFAJailDropsAfterAcceptsInInputChain(t *testing.T) {
	in := Inputs{
		WGInterface: "wg0",
		OutIface:    "eth0",
		Peers:       []PeerInput{{Name: "mallory", IP: "10.100.0.99"}},
		JailedPeers: map[string]bool{"mallory": true},
		ServerWGIP:  "10.100.0.1",
		ListenPort:  "8080",
	}
	var inputChain []Rule
	for _, r := range ExpectedRules(in) {
		if r.Chain == InputChainName {
			inputChain = append(inputChain, r)
		}
	}
	// The gateway-replies ACCEPT, the three portal/DNS ACCEPTs, the DROP.
	if len(inputChain) != 5 {
		t.Fatalf("want 5 %s rules, got %d: %v", InputChainName, len(inputChain), inputChain)
	}
	if inputChain[0].Canonical() != gatewayRepliesRule.Canonical() {
		t.Errorf("%s must open with the gateway-replies ACCEPT, got %v", InputChainName, inputChain[0])
	}
	for i, r := range inputChain[:4] {
		if r.Args[len(r.Args)-1] != "ACCEPT" {
			t.Errorf("%s rule[%d] should be an ACCEPT, got %v", InputChainName, i, r)
		}
	}
	if last := inputChain[4]; last.Args[len(last.Args)-1] != "DROP" {
		t.Errorf("%s must end in the peer DROP, got %v", InputChainName, last)
	}
}

// TestExpectedRulesMFAJailOpensHAProxyPorts covers the seam between the two
// jail layers: L3 must let a jailed peer reach HAProxy, or the L7 rules that
// decide portal-vs-deny never get a packet to judge and the peer just times
// out on the portal.
func TestExpectedRulesMFAJailOpensHAProxyPorts(t *testing.T) {
	in := Inputs{
		WGInterface:  "wg0",
		OutIface:     "eth0",
		Peers:        []PeerInput{{Name: "mallory", IP: "10.100.0.99"}},
		JailedPeers:  map[string]bool{"mallory": true},
		ServerWGIP:   "10.100.0.1",
		ListenPort:   "8080",
		HAProxyPorts: []string{"80", "443"},
	}
	want := []string{
		"filter|WG-INPUT|-s 10.100.0.99/32 -d 10.100.0.1/32 -p tcp --dport 8080 -j ACCEPT",
		"filter|WG-INPUT|-s 10.100.0.99/32 -d 10.100.0.1/32 -p tcp --dport 80 -j ACCEPT",
		"filter|WG-INPUT|-s 10.100.0.99/32 -d 10.100.0.1/32 -p tcp --dport 443 -j ACCEPT",
		"filter|WG-INPUT|-s 10.100.0.99/32 -j DROP",
	}
	got := ExpectedRules(in)
	for _, w := range want {
		found := false
		for _, r := range got {
			if r.Canonical() == w {
				found = true
			}
		}
		if !found {
			t.Errorf("missing %q in:\n%v", w, got)
		}
	}
}

// TestExpectedRulesMFAJailOpensHAProxyOnTheLANAddress: split DNS answers the
// portal's name with the gateway's LAN address, so a jail that admitted HAProxy
// only on the WG address dropped the portal itself (2026-12-04). HAProxy's
// ports are open on the LAN address too, before the DROP; hz's own port and
// DNS are not.
func TestExpectedRulesMFAJailOpensHAProxyOnTheLANAddress(t *testing.T) {
	in := Inputs{
		WGInterface:  "wg0",
		OutIface:     "eth0",
		Peers:        []PeerInput{{Name: "mallory", IP: "10.100.0.99"}},
		JailedPeers:  map[string]bool{"mallory": true},
		ServerWGIP:   "10.100.0.1",
		ListenPort:   "8080",
		HAProxyPorts: []string{"80", "443"},
		GatewayLANIP: "192.168.1.160",
	}
	var chain []string
	for _, r := range ExpectedRules(in) {
		if r.Chain == InputChainName {
			chain = append(chain, r.Canonical())
		}
	}
	idx := func(w string) int {
		for i, c := range chain {
			if c == w {
				return i
			}
		}
		return -1
	}
	drop := idx("filter|WG-INPUT|-s 10.100.0.99/32 -j DROP")
	for _, port := range []string{"80", "443"} {
		w := "filter|WG-INPUT|-s 10.100.0.99/32 -d 192.168.1.160/32 -p tcp --dport " + port + " -j ACCEPT"
		if i := idx(w); i < 0 || i > drop {
			t.Errorf("want %q before the DROP in:\n%v", w, chain)
		}
	}
	for _, c := range chain {
		if strings.Contains(c, "192.168.1.160") && (strings.Contains(c, "--dport 8080") || strings.Contains(c, "--dport 53")) {
			t.Errorf("only HAProxy's ports belong on the LAN address: %q", c)
		}
	}
}

// TestJailAllowsSkipsDuplicatePort: when horizon is itself reached on an
// HAProxy port, the same `--dport` rule would be emitted twice — harmless in
// iptables but it makes the chain drift-check compare unequal forever, which
// means a rebuild on every 60s tick.
func TestJailAllowsSkipsDuplicatePort(t *testing.T) {
	got := jailAllows("8080", []string{"80", "8080", ""})
	ports := map[string]int{}
	for _, a := range got {
		ports[a[len(a)-1]]++
	}
	if ports["8080"] != 1 {
		t.Errorf("port 8080 should appear once, got %d: %v", ports["8080"], got)
	}
	if ports["80"] != 1 {
		t.Errorf("port 80 should appear once, got %d: %v", ports["80"], got)
	}
}

// TestExpectedRulesMFAJailFailsOpenWithoutPortal covers the case where horizon
// can't name its own portal (no WG address or no listen port parsed). Emitting
// the DROPs anyway would strand the peer permanently, so the jail is skipped
// entirely and the peer keeps its profile.
func TestExpectedRulesMFAJailFailsOpenWithoutPortal(t *testing.T) {
	in := Inputs{
		WGInterface: "wg0",
		OutIface:    "eth0",
		VPNRange:    "10.100.0.0/24",
		Peers:       []PeerInput{{Name: "mallory", IP: "10.100.0.99"}},
		Profiles:    map[string]string{"mallory": "full-tunnel"},
		JailedPeers: map[string]bool{"mallory": true},
		ServerWGIP:  "10.100.0.1",
		ListenPort:  "", // unknown
	}
	got := ExpectedRules(in)
	for _, r := range got {
		if r.Chain == InputChainName {
			t.Errorf("no %s rules expected when the portal is unaddressable, got %v", InputChainName, r)
		}
	}
	found := false
	for _, r := range got {
		if r.Canonical() == "filter|WG-FORWARD|-s 10.100.0.99/32 -j ACCEPT" {
			found = true
		}
	}
	if !found {
		t.Errorf("jail should fail open to the peer's profile, got:\n%v", got)
	}
}

// With no persisted iface/CIDR there is nothing iface-derived to call stale;
// only the forward jumps are, which are always in the set (see StaleRules).
func TestStaleRulesOnlyForwardJumpsWhenNoPriorState(t *testing.T) {
	cfg := &config.Config{WGInterface: "wg0"}
	got := StaleRules(cfg, nil, "", "")
	jumps := ForwardJumpRules()
	if len(got) != len(jumps) {
		t.Fatalf("StaleRules with no LastLocalIface/LastLanCIDR should be only the forward jumps, got %v", got)
	}
	for i := range jumps {
		if got[i].Canonical() != jumps[i].Canonical() {
			t.Errorf("rule[%d] = %s, want %s", i, got[i], jumps[i])
		}
	}
}

func TestStaleRulesDiffersFromExpectedOnIfaceChange(t *testing.T) {
	cfg := &config.Config{
		WGInterface:    "wg0",
		VPNRange:       "10.100.0.0/24",
		LastLocalIface: "eth0",
		LastLanCIDR:    "192.168.1.0/24",
		VPNProfiles:    map[string]string{"alice": "lan-access"},
	}
	peers := []PeerInput{{Name: "alice", IP: "10.100.0.42"}}

	stale := StaleRules(cfg, peers, "", "")
	// Should have a MASQUERADE rule pinned to the OLD iface.
	found := false
	for _, r := range stale {
		if r.Canonical() == "nat|POSTROUTING|-o eth0 -j MASQUERADE" {
			found = true
		}
	}
	if !found {
		t.Errorf("stale rules should include MASQUERADE for LastLocalIface=eth0, got:\n%v", stale)
	}

	// And alice's LAN-access rule should reference the OLD LAN CIDR.
	foundLan := false
	for _, r := range stale {
		if r.Canonical() == "filter|WG-FORWARD|-s 10.100.0.42/32 -d 192.168.1.0/24 -j ACCEPT" {
			foundLan = true
		}
	}
	if !foundLan {
		t.Errorf("stale rules should include alice's lan-access to old LanCIDR, got:\n%v", stale)
	}
}

func TestPeerIPExtraction(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"10.100.0.42/32", "10.100.0.42"},
		{"10.100.0.42/32, fd00::42/128", "10.100.0.42"},
		{"10.100.0.42/24", "10.100.0.42"},
		{"", ""},
	}
	for _, c := range cases {
		if got := peerIP(c.in); got != c.want {
			t.Errorf("peerIP(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// A jailed (or upstream) peer may still be a BACKEND: HAProxy proxies to it and
// the replies must come back. Live 2026-11-07, the per-peer DROP ate the
// SYN-ACKs and the service hung. The accept is first, matches only the reply
// direction (so nothing the peer opened is admitted), and is absent when
// WG-INPUT has nothing else — empty still means "nobody jailed".
func TestWGInputAcceptsRepliesToGatewayConnectionsOnly(t *testing.T) {
	if got := strings.Join(gatewayRepliesRule.Args, " "); got != "-m conntrack --ctstate ESTABLISHED --ctdir REPLY -j ACCEPT" {
		t.Errorf("rule = %q; it must match only the REPLY direction, and in iptables-save readback form", got)
	}
	jailed := Inputs{
		WGInterface: "wg0", OutIface: "eth0", ServerWGIP: "10.100.0.1", ListenPort: "8080",
		Peers:       []PeerInput{{Name: "a", IP: "10.100.0.8"}, {Name: "b", IP: "10.100.0.9"}},
		JailedPeers: map[string]bool{"a": true, "b": true},
	}
	var input []Rule
	for _, r := range ExpectedRules(jailed) {
		if r.Chain == InputChainName {
			input = append(input, r)
		}
	}
	n := 0
	for _, r := range input {
		if r.Canonical() == gatewayRepliesRule.Canonical() {
			n++
		}
	}
	if n != 1 || input[0].Canonical() != gatewayRepliesRule.Canonical() {
		t.Errorf("want the replies ACCEPT exactly once, first in %s; got %d in %v", InputChainName, n, input)
	}

	free := jailed
	free.JailedPeers = nil
	for _, r := range ExpectedRules(free) {
		if r.Chain == InputChainName {
			t.Errorf("nobody jailed and no upstream peer, yet %s has %v", InputChainName, r)
		}
	}
}
