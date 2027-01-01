package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDestination(t *testing.T) {
	good := map[string]string{
		"192.168.1.20":         "192.168.1.20",
		" 192.168.1.20/32 ":    "192.168.1.20",
		"192.168.1.7/24":       "192.168.1.0/24",
		"tcp:192.168.1.20:22":  "tcp:192.168.1.20:22",
		"udp:10.100.0.0/24:53": "udp:10.100.0.0/24:53",
		"hz":                   "hz",
		"service:grafana":      "service:grafana",
		"service: grafana":     "service:grafana",
	}
	for in, want := range good {
		d, err := ParseDestination(in)
		if err != nil {
			t.Errorf("%q: %v", in, err)
			continue
		}
		if d.String() != want {
			t.Errorf("%q: canonical %q, want %q", in, d.String(), want)
		}
	}
	for _, in := range []string{"", "nope", "tcp:192.168.1.20", "tcp:192.168.1.20:0", "tcp:192.168.1.20:70000",
		"icmp:192.168.1.20:1", "service:", "service:a b", "::1", "fe80::/10", "192.168.1.300", "example.com"} {
		if _, err := ParseDestination(in); err == nil {
			t.Errorf("%q accepted", in)
		}
	}
}

// One bad entry refuses the list: a limit that dropped it would reach less, or
// other, than its author wrote.
func TestALimitWithABadEntryIsRefusedWhole(t *testing.T) {
	c := &Config{}
	if err := c.SetDestinationLimit("phone", DestinationLimit{Allow: []string{"hz", "bogus"}, Reason: "r"}); err == nil {
		t.Fatal("accepted")
	}
	if _, ok := c.VPNDestinations["phone"]; ok {
		t.Errorf("a refused limit was stored")
	}
	if err := c.SetDestinationLimit("phone", DestinationLimit{Allow: []string{"service:b", "hz", "hz", "192.168.1.7/24"}, Reason: "r"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.VPNDestinations["phone"].Allow, ","); got != "192.168.1.0/24,hz,service:b" {
		t.Errorf("stored %q, want canonical, sorted, deduplicated", got)
	}
}

// Save refuses a limit that does not parse (it would be enforced as nothing)
// and one on an upstream client. A stored entry edited behind hz's back fails
// closed: limited, with nothing listed — never unlimited.
func TestSaveRefusesABadLimitAndReadsOneClosed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	cfg := Default()
	cfg.VPNDestinations = map[string]DestinationLimit{"phone": {Allow: []string{"bogus"}, Reason: "r"}}
	if err := Save(path, cfg); err == nil {
		t.Error("Save accepted an entry that does not parse")
	}
	ds, limited := cfg.DestinationLimitFor("phone")
	if !limited || len(ds) != 0 {
		t.Errorf("bad stored entry: limited=%v entries=%v, want limited to nothing", limited, ds)
	}

	cfg.VPNDestinations = map[string]DestinationLimit{"nested": {Allow: []string{"hz"}, Reason: "r"}}
	cfg.SetPeerProfile("nested", ProfileUpstream)
	if err := Save(path, cfg); err == nil {
		t.Error("Save accepted a limit on an upstream client")
	}
	cfg.SetPeerProfile("nested", ProfileVPNOnly)
	if err := Save(path, cfg); err != nil {
		t.Errorf("control: a good limit on a vpn-only client refused: %v", err)
	}
}

func TestALimitFollowsItsDevice(t *testing.T) {
	c := &Config{}
	_ = c.SetDestinationLimit("phone", DestinationLimit{Allow: []string{"hz"}, Reason: "r"})
	c.RenamePeerProfile("phone", "pixel")
	if _, ok := c.VPNDestinations["phone"]; ok {
		t.Errorf("rename left the old name limited")
	}
	if _, ok := c.DestinationLimitFor("pixel"); !ok {
		t.Errorf("rename dropped the limit")
	}
	c.DeletePeerProfile("pixel")
	if _, ok := c.DestinationLimitFor("pixel"); ok {
		t.Errorf("delete left the limit")
	}
}
