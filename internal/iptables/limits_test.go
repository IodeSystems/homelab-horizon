package iptables

import (
	"slices"
	"strings"
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/config"
)

func limitInputs(limits LimitSet, profiles map[string]string) Inputs {
	return Inputs{
		WGInterface:  "wg0",
		OutIface:     "eth0",
		VPNRange:     "10.100.0.0/24",
		LanCIDR:      "192.168.1.0/24",
		Peers:        []PeerInput{{Name: "phone", IP: "10.100.0.5"}, {Name: "laptop", IP: "10.100.0.6"}},
		ServerWGIP:   "10.100.0.1",
		ListenPort:   "8080",
		HAProxyPorts: []string{"80", "443"},
		GatewayLANIP: "192.168.1.2",
		Profiles:     profiles,
		Limits:       limits,
	}
}

func mustLimit(t *testing.T, entries ...string) []config.Destination {
	t.Helper()
	ds, err := config.ParseDestinations(entries)
	if err != nil {
		t.Fatal(err)
	}
	return ds
}

// peerRules is every WG-FORWARD / WG-INPUT rule naming src, as strings.
func peerRules(rules []Rule, src string) (fwd, inp []string) {
	for _, r := range rules {
		s := r.String()
		if !strings.Contains(s, " -s "+src+"/32 ") {
			continue
		}
		switch r.Chain {
		case ForwardChainName:
			fwd = append(fwd, strings.Join(r.Args, " "))
		case InputChainName:
			inp = append(inp, strings.Join(r.Args, " "))
		}
	}
	return fwd, inp
}

// Default unchanged: with no limits the rules are byte-for-byte what they were,
// and a limit on one client changes no rule of another.
func TestNoLimitChangesNoRule(t *testing.T) {
	base := ExpectedRules(limitInputs(nil, nil))
	if got := ExpectedRules(limitInputs(LimitSet{}, nil)); !slices.Equal(ruleStrings(got), ruleStrings(base)) {
		t.Errorf("an empty limit set changed the rules")
	}
	limited := ExpectedRules(limitInputs(LimitSet{"phone": mustLimit(t, "hz")}, nil))
	bf, bi := peerRules(base, "10.100.0.6")
	lf, li := peerRules(limited, "10.100.0.6")
	if !slices.Equal(bf, lf) || !slices.Equal(bi, li) {
		t.Errorf("limiting the phone changed the laptop's rules:\n%v %v\n%v %v", bf, bi, lf, li)
	}
}

// A lan-access client limited to one SSH port and one host reaches exactly
// those through the gateway, and on the gateway itself only DNS. Positive
// control: unlimited, the same client is accepted to the whole LAN, and the
// gateway's INPUT does not drop it.
func TestALimitedClientReachesOnlyItsList(t *testing.T) {
	base := ExpectedRules(limitInputs(nil, nil))
	bf, bi := peerRules(base, "10.100.0.5")
	if !slices.Contains(bf, "-s 10.100.0.5/32 -d 192.168.1.0/24 -j ACCEPT") || len(bi) != 0 {
		t.Fatalf("control: unlimited lan-access rules are not what this test assumes: %v / %v", bf, bi)
	}

	rules := ExpectedRules(limitInputs(LimitSet{"phone": mustLimit(t, "tcp:192.168.1.20:22", "192.168.1.30")}, nil))
	fwd, inp := peerRules(rules, "10.100.0.5")
	wantFwd := []string{
		"-s 10.100.0.5/32 -d 192.168.1.30/32 -j ACCEPT",
		"-s 10.100.0.5/32 -d 192.168.1.20/32 -p tcp --dport 22 -j ACCEPT",
		"-s 10.100.0.5/32 -j DROP",
	}
	if !slices.Equal(fwd, wantFwd) {
		t.Errorf("WG-FORWARD:\n got %q\nwant %q", fwd, wantFwd)
	}
	wantInp := []string{
		"-s 10.100.0.5/32 -d 10.100.0.1/32 -p udp --dport 53 -j ACCEPT",
		"-s 10.100.0.5/32 -d 10.100.0.1/32 -p tcp --dport 53 -j ACCEPT",
		"-s 10.100.0.5/32 -d 192.168.1.2/32 -p udp --dport 53 -j ACCEPT",
		"-s 10.100.0.5/32 -d 192.168.1.2/32 -p tcp --dport 53 -j ACCEPT",
		"-s 10.100.0.5/32 -j DROP",
	}
	if !slices.Equal(inp, wantInp) {
		t.Errorf("WG-INPUT (hz, HAProxy, sshd must all be closed):\n got %q\nwant %q", inp, wantInp)
	}
}

// The gateway's own services open only by name: "hz" opens hz's port, a
// service entry opens HAProxy's ports (L7 then picks the vhosts), and an
// address entry naming the gateway opens just that port on it.
func TestTheGatewaysOwnPortsOpenOnlyByName(t *testing.T) {
	rules := ExpectedRules(limitInputs(LimitSet{"phone": mustLimit(t, "hz", "service:grafana", "tcp:10.100.0.1:22")}, nil))
	_, inp := peerRules(rules, "10.100.0.5")
	for _, want := range []string{
		"-s 10.100.0.5/32 -d 10.100.0.1/32 -p tcp --dport 8080 -j ACCEPT",
		"-s 10.100.0.5/32 -d 10.100.0.1/32 -p tcp --dport 443 -j ACCEPT",
		"-s 10.100.0.5/32 -d 192.168.1.2/32 -p tcp --dport 443 -j ACCEPT",
		"-s 10.100.0.5/32 -d 10.100.0.1/32 -p tcp --dport 22 -j ACCEPT",
	} {
		if !slices.Contains(inp, want) {
			t.Errorf("missing %q in %q", want, inp)
		}
	}
	if inp[len(inp)-1] != "-s 10.100.0.5/32 -j DROP" {
		t.Errorf("WG-INPUT does not end in the client's DROP: %q", inp)
	}
	if slices.Contains(inp, "-s 10.100.0.5/32 -d 192.168.1.2/32 -p tcp --dport 22 -j ACCEPT") {
		t.Errorf("sshd on the LAN address opened by an entry naming only the WG address")
	}
}

// A limit narrows, never widens: a vpn-only client limited to a LAN address
// reaches nothing on the LAN; a full-tunnel one reaches the internet host it
// names and nothing else.
func TestALimitNeverWidensTheProfile(t *testing.T) {
	rules := ExpectedRules(limitInputs(LimitSet{"phone": mustLimit(t, "192.168.1.20", "10.100.0.0/16")},
		map[string]string{"phone": config.ProfileVPNOnly}))
	fwd, _ := peerRules(rules, "10.100.0.5")
	want := []string{"-s 10.100.0.5/32 -d 10.100.0.0/24 -j ACCEPT", "-s 10.100.0.5/32 -j DROP"}
	if !slices.Equal(fwd, want) {
		t.Errorf("vpn-only limited: got %q, want %q (the LAN entry dropped, the /16 cut to the VPN range)", fwd, want)
	}

	rules = ExpectedRules(limitInputs(LimitSet{"phone": mustLimit(t, "1.1.1.1")},
		map[string]string{"phone": config.ProfileFullTunnel}))
	fwd, _ = peerRules(rules, "10.100.0.5")
	want = []string{"-s 10.100.0.5/32 -d 1.1.1.1/32 -j ACCEPT", "-s 10.100.0.5/32 -j DROP"}
	if !slices.Equal(fwd, want) {
		t.Errorf("full-tunnel limited: got %q, want %q", fwd, want)
	}
}

// The jail wins over a limit, and an upstream client takes none.
func TestTheJailAndUpstreamWinOverALimit(t *testing.T) {
	in := limitInputs(LimitSet{"phone": mustLimit(t, "192.168.1.0/24"), "laptop": mustLimit(t, "192.168.1.0/24")},
		map[string]string{"laptop": config.ProfileUpstream})
	in.JailedPeers = map[string]bool{"phone": true}
	rules := ExpectedRules(in)
	fwd, _ := peerRules(rules, "10.100.0.5")
	if !slices.Equal(fwd, []string{"-s 10.100.0.5/32 -j DROP"}) {
		t.Errorf("jailed + limited: WG-FORWARD %q, want the jail's single DROP", fwd)
	}
	fwd, inp := peerRules(rules, "10.100.0.6")
	if slices.Contains(fwd, "-s 10.100.0.6/32 -d 192.168.1.0/24 -j ACCEPT") {
		t.Errorf("upstream + limited: the limit applied: %q", fwd)
	}
	if !slices.Contains(inp, "-s 10.100.0.6/32 -d 10.100.0.1/32 -p tcp --dport 8080 -j ACCEPT") {
		t.Errorf("upstream rules missing: %q", inp)
	}
}

func TestIntersect(t *testing.T) {
	p := func(s string) config.Destination { return mustLimit(t, s)[0] }
	cases := []struct{ a, b, want string }{
		{"192.168.1.20", "192.168.1.0/24", "192.168.1.20/32"},
		{"192.168.0.0/16", "192.168.1.0/24", "192.168.1.0/24"},
		{"10.0.0.0/8", "192.168.1.0/24", ""},
	}
	for _, c := range cases {
		x, ok := intersect(p(c.a).Prefix, p(c.b).Prefix)
		got := ""
		if ok {
			got = x.String()
		}
		if got != c.want {
			t.Errorf("%s ∩ %s = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}
