package config

import (
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// A VPN client's destination limit: the short list of places it may reach,
// narrower than its profile (owner, 2027-01-01: the VPN "always on and quiet
// but reaches little"). A client with no limit reaches what its profile
// allows, exactly as before — absent is "no limit", never "nothing".
//
// Enforced on every path a packet from the client can take through the
// gateway, because a limit on one path alone is a comment:
//
//   - WG-FORWARD: traffic the gateway routes — to the LAN, the VPN, the
//     internet, and port forwards (DNATed before FORWARD, so the backend is
//     the destination that is checked).
//   - WG-INPUT: traffic to the gateway itself. DNS is always allowed (names
//     must resolve); hz's own port only with "hz"; HAProxy's ports only with
//     a "service:" entry; anything else (sshd, exporters) only as an explicit
//     address entry naming the gateway.
//   - HAProxy: of the vhosts on those ports, only the named services, plus the
//     MFA portal — which any jailed device may reach, so a limited one may too.
//
// The MFA jail takes precedence: a jailed client is held to the portal
// whatever its limit says. An upstream client (a nested hz) has no limit; its
// profile is narrower than any.

// DestinationLimit is the record: the entries, and who set them and why.
type DestinationLimit struct {
	Allow  []string `json:"allow"`            // entries; see ParseDestination. Empty: DNS and the portal only
	Reason string   `json:"reason"`           // why, for the audit trail; required
	SetAt  int64    `json:"set_at,omitempty"` // unix seconds
	SetBy  string   `json:"set_by,omitempty"` // best-effort attribution
}

// Destination kinds, as ParseDestination returns them.
const (
	DestNet     = "net"     // an address or network, optionally one protocol and port
	DestHZ      = "hz"      // hz's own port on the gateway
	DestService = "service" // one HAProxy service (its vhosts), by service name
)

// Destination is one parsed entry.
type Destination struct {
	Kind    string
	Prefix  netip.Prefix // DestNet
	Proto   string       // DestNet: "" (any), "tcp" or "udp"
	Port    int          // DestNet: 0 (any) with Proto "", else 1-65535
	Service string       // DestService
}

// String renders the entry in its canonical form.
func (d Destination) String() string {
	switch d.Kind {
	case DestHZ:
		return "hz"
	case DestService:
		return "service:" + d.Service
	}
	addr := d.Prefix.String()
	if d.Prefix.IsSingleIP() {
		addr = d.Prefix.Addr().String()
	}
	if d.Proto == "" {
		return addr
	}
	return d.Proto + ":" + addr + ":" + strconv.Itoa(d.Port)
}

// ParseDestination reads one entry:
//
//	192.168.1.20            an address, any protocol and port
//	192.168.1.0/24          a network
//	tcp:192.168.1.20:22     one TCP port at an address or network
//	udp:10.100.0.1:5353     one UDP port
//	hz                      hz's own port on the gateway
//	service:grafana         the HAProxy service named grafana (its vhosts)
//
// IPv4 only, as the rules are.
func ParseDestination(s string) (Destination, error) {
	s = strings.TrimSpace(s)
	switch {
	case s == "":
		return Destination{}, fmt.Errorf("empty destination")
	case s == "hz":
		return Destination{Kind: DestHZ}, nil
	case strings.HasPrefix(s, "service:"):
		name := strings.TrimSpace(strings.TrimPrefix(s, "service:"))
		if name == "" || strings.ContainsAny(name, " \t:") {
			return Destination{}, fmt.Errorf("%q: a service entry is service:<service name>", s)
		}
		return Destination{Kind: DestService, Service: name}, nil
	}
	d := Destination{Kind: DestNet}
	addr := s
	if proto, rest, ok := strings.Cut(s, ":"); ok {
		if proto != "tcp" && proto != "udp" {
			return Destination{}, fmt.Errorf("%q: a port entry is tcp:<address>:<port> or udp:<address>:<port>", s)
		}
		i := strings.LastIndex(rest, ":")
		if i < 0 {
			return Destination{}, fmt.Errorf("%q: no port (tcp:<address>:<port>)", s)
		}
		port, err := strconv.Atoi(rest[i+1:])
		if err != nil || port < 1 || port > 65535 {
			return Destination{}, fmt.Errorf("%q: port must be 1-65535", s)
		}
		d.Proto, d.Port, addr = proto, port, rest[:i]
	}
	var p netip.Prefix
	if strings.Contains(addr, "/") {
		pp, err := netip.ParsePrefix(addr)
		if err != nil {
			return Destination{}, fmt.Errorf("%q: %v", s, err)
		}
		p = pp.Masked()
	} else {
		a, err := netip.ParseAddr(addr)
		if err != nil {
			return Destination{}, fmt.Errorf("%q: not an address, a network, hz, or service:<name>", s)
		}
		p = netip.PrefixFrom(a, a.BitLen())
	}
	if !p.Addr().Is4() {
		return Destination{}, fmt.Errorf("%q: IPv4 only", s)
	}
	d.Prefix = p
	return d, nil
}

// ParseDestinations reads every entry, refusing the whole list on the first
// bad one (a limit that silently dropped an entry would reach less than its
// author wrote, or — for a mistyped narrower entry — nothing they meant).
// Duplicates collapse; the result is sorted by canonical form.
func ParseDestinations(entries []string) ([]Destination, error) {
	seen := map[string]bool{}
	out := make([]Destination, 0, len(entries))
	for _, e := range entries {
		d, err := ParseDestination(e)
		if err != nil {
			return nil, err
		}
		if seen[d.String()] {
			continue
		}
		seen[d.String()] = true
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out, nil
}

// SetDestinationLimit stores a limit. Callers validate; the entries are stored
// in canonical form.
func (c *Config) SetDestinationLimit(name string, dl DestinationLimit) error {
	ds, err := ParseDestinations(dl.Allow)
	if err != nil {
		return err
	}
	dl.Allow = make([]string, 0, len(ds))
	for _, d := range ds {
		dl.Allow = append(dl.Allow, d.String())
	}
	if c.VPNDestinations == nil {
		c.VPNDestinations = make(map[string]DestinationLimit)
	}
	c.VPNDestinations[name] = dl
	return nil
}

// ClearDestinationLimit removes a limit: the client reaches what its profile
// allows again. Returns false if there was none.
func (c *Config) ClearDestinationLimit(name string) bool {
	if _, ok := c.VPNDestinations[name]; !ok {
		return false
	}
	delete(c.VPNDestinations, name)
	return true
}

// DestinationLimitFor returns a client's parsed limit and whether it has one.
// A stored entry that no longer parses (hand-edited config) fails CLOSED: the
// client is limited to DNS and the portal, never unlimited — ValidateDestinations
// refuses such a config at Save, so this is a file edited behind hz's back.
func (c *Config) DestinationLimitFor(name string) ([]Destination, bool) {
	dl, ok := c.VPNDestinations[name]
	if !ok {
		return nil, false
	}
	ds, err := ParseDestinations(dl.Allow)
	if err != nil {
		return nil, true
	}
	return ds, true
}

// ValidateDestinations refuses a config whose limits do not parse, or that
// limits an upstream client. Part of Save's chokepoint.
func (c *Config) ValidateDestinations() error {
	names := make([]string, 0, len(c.VPNDestinations))
	for n := range c.VPNDestinations {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if _, err := ParseDestinations(c.VPNDestinations[n].Allow); err != nil {
			return fmt.Errorf("vpn_destinations[%s]: %w", n, err)
		}
		if c.GetPeerProfile(n) == ProfileUpstream {
			return fmt.Errorf("vpn_destinations[%s]: an upstream client reaches only hz's API already; it takes no destination limit", n)
		}
	}
	return nil
}
