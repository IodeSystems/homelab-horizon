package haproxy

import (
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestWildcardRouteReachesOneBackendForAnyCoveredHost is the composition test
// for a wildcard route: one backend answering a wildcard domain, run through
// the renderer, then read back the way HAProxy reads a config.
//
// It does not stop at substrings of the rendered text. The frontends are
// parsed into the routing table HAProxy evaluates — the host ACLs and the
// use_backend chain in emitted order, first match wins — and that table is
// asked where a request for a given Host lands. A hostname then becomes a
// question about behaviour rather than about text, which is what the promise
// is about: one of the names below has never existed anywhere, and hz must
// serve it anyway.
func TestWildcardRouteReachesOneBackendForAnyCoveredHost(t *testing.T) {
	// The shape internal/config's DeriveHAProxyBackends produces for a service
	// whose domain is a wildcard: one backend, the wildcard as its only domain
	// match, and a tunnel timeout. An upgraded connection is idle for as long
	// as the socket lives, which the defaults' 50s would cut.
	backends := []Backend{{
		Name:          "dun-app",
		DomainMatches: []string{"*.app.dun.iodesystems.com"},
		Server:        "192.168.1.20:7490",
		TimeoutTunnel: 3600,
	}}
	certs := []Cert{{
		File:     "dun.iodesystems.com.pem",
		DNSNames: []string{"dun.iodesystems.com", "*.app.dun.iodesystems.com"},
	}}

	inputs := []struct {
		name string
		in   ConfigInput
	}{
		{"with a wildcard cert", ConfigInput{HTTPPort: 80, HTTPSPort: 443, Backends: backends, TLS: TLSAssetsFor("/etc/haproxy/certs", certs)}},
		{"http only", ConfigInput{HTTPPort: 80, HTTPSPort: 443, Backends: backends}},
	}

	// Names one label under the wildcard, plus a deeper name and a mixed-case
	// one. "newsystem" is a name that exists nowhere else: hz was configured
	// without it and still has to serve it.
	covered := []string{
		"landing.app.dun.iodesystems.com",
		"newsystem.app.dun.iodesystems.com",
		"deep.nest.newsystem.app.dun.iodesystems.com",
		"MixedCase.app.dun.iodesystems.com",
	}
	// The wildcard does not cover its own base, and a longer suffix that
	// merely ends the same way is not covered either. Neither may reach
	// dun-app: a hole here is traffic to a backend dun never asked for.
	uncovered := []string{
		"app.dun.iodesystems.com",
		"app.dun.iodesystems.com.evil.test",
		"dun.iodesystems.com",
	}

	for _, in := range inputs {
		cfg := RenderConfig(in.in)
		secs := configSections(cfg)

		// The whole route is one backend, with one server on the configured
		// port. A second backend answering the wildcard would mean a covered
		// host reaches somewhere other than the one place.
		backend, ok := secs["backend dun_app_backend"]
		if !ok {
			t.Fatalf("%s: no dun_app_backend in the rendered config:\n%s", in.name, cfg)
		}
		if got := directiveValue(backend, "server"); got == "" {
			t.Errorf("%s: dun_app_backend names no server:\n%s", in.name, strings.Join(backend, "\n"))
		} else if !strings.Contains(got, "192.168.1.20:7490") {
			t.Errorf("%s: dun_app_backend server = %q, want 192.168.1.20:7490", in.name, got)
		}

		// An upgraded connection must outlive the defaults' client/server
		// timeout, or a WebSocket that goes quiet for a minute is dropped
		// mid-session.
		serverTO, ok := timeoutOf(secs["defaults"], "server")
		if !ok {
			t.Fatalf("%s: no timeout server in defaults:\n%s", in.name, cfg)
		}
		tunnelTO, ok := timeoutOf(backend, "tunnel")
		if !ok {
			t.Errorf("%s: dun_app_backend sets no timeout tunnel, so an idle upgrade is cut at %s", in.name, serverTO)
		} else if tunnelTO <= serverTO {
			t.Errorf("%s: timeout tunnel %s does not outlast timeout server %s", in.name, tunnelTO, serverTO)
		}

		// The Host the client sent must reach the backend as it arrived: any
		// rewrite of it is what makes a wildcard backend answer for the wrong
		// tenant.
		if rewrites := hostRewrites(cfg); len(rewrites) > 0 {
			t.Errorf("%s: the renderer rewrites the request's Host:\n%s", in.name, strings.Join(rewrites, "\n"))
		}

		// A name that appears later costs hz nothing: nothing in the config
		// enumerates covered names, so there is no per-name entry to add. The
		// scan runs over comment-free text: the renderer emits explanatory
		// comments (render.go:777-779, :851) and a label appearing in prose is
		// not a per-name entry.
		// The scan reads directives, not prose: configWithoutComments cuts each
		// line at its `#`, so a covered label in a comment cannot be mistaken
		// for a per-name entry.
		directives := configWithoutComments(cfg)
		for _, h := range covered {
			label := strings.SplitN(h, ".", 2)[0]
			if label != "MixedCase" && slices.ContainsFunc(directives, func(l string) bool {
				return strings.Contains(l, label)
			}) {
				t.Errorf("%s: rendered config enumerates %q, so a new name under the wildcard would need an hz change", in.name, label)
			}
		}

		// Every frontend this render emits routes the same way.
		fronts := make([]string, 0, 2)
		for _, fe := range []string{"http_front", "https_front"} {
			if _, ok := secs["frontend "+fe]; ok {
				fronts = append(fronts, fe)
			}
		}
		if len(fronts) == 0 {
			t.Fatalf("%s: rendered config has no frontend:\n%s", in.name, cfg)
		}

		for _, fe := range fronts {
			rt := parseRouting(secs["frontend "+fe])
			if len(rt.odd) > 0 {
				t.Errorf("%s/%s: routing is conditioned on something other than the host header, so a WebSocket upgrade would route differently:\n%s",
					in.name, fe, strings.Join(rt.odd, "\n"))
			}
			if len(rt.chain) == 0 {
				t.Errorf("%s/%s: no use_backend at all", in.name, fe)
				continue
			}
			for _, h := range covered {
				if got := backendFor(rt, h); got != "dun_app_backend" {
					t.Errorf("%s/%s: Host %q routes to %q, want dun_app_backend", in.name, fe, h, orNone(got))
				}
			}
			for _, h := range uncovered {
				if got := backendFor(rt, h); got != "" {
					t.Errorf("%s/%s: Host %q is not covered by the wildcard but routes to %q", in.name, fe, h, got)
				}
			}
		}
	}
}

// orNone keeps a failed assertion readable: an empty backend name is the
// answer "nothing matched", which must not print as nothing at all.
func orNone(backend string) string {
	if backend == "" {
		return "<no backend>"
	}
	return backend
}

// configSections splits a rendered config into its top-level sections. A line
// at column zero opens one; indented lines belong to the section before it.
// The map holds section kind and name ("frontend http_front") as the key.
func configSections(cfg string) map[string][]string {
	secs := map[string][]string{}
	cur := ""
	for _, line := range strings.Split(cfg, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			if cur != "" {
				secs[cur] = append(secs[cur], trimmed)
			}
			continue
		}
		f := strings.Fields(line)
		if len(f) == 1 {
			// `defaults` is a bare keyword: it has no name of its own.
			cur = ""
			if f[0] == "defaults" {
				cur = "defaults"
			}
			continue
		}
		switch f[0] {
		case "frontend", "backend", "listen", "defaults":
			cur = f[0] + " " + f[1]
			if _, ok := secs[cur]; !ok {
				secs[cur] = nil
			}
		default:
			cur = ""
		}
	}
	return secs
}

// directiveValue returns the tail of the line in lines that starts with name.
func directiveValue(lines []string, name string) string {
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) >= 2 && f[0] == name {
			return strings.Join(f[1:], " ")
		}
	}
	return ""
}

// timeoutOf reads `timeout <name> <duration>` out of a section. HAProxy takes a
// bare number as milliseconds, so the unit has to be honoured before two
// timeouts can be compared.
func timeoutOf(lines []string, name string) (time.Duration, bool) {
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) >= 3 && f[0] == "timeout" && f[1] == name {
			return haproxyDuration(f[2])
		}
	}
	return 0, false
}

func haproxyDuration(spec string) (time.Duration, bool) {
	for _, u := range []struct {
		suffix string
		unit   time.Duration
	}{{"ms", time.Millisecond}, {"s", time.Second}, {"m", time.Minute}, {"h", time.Hour}} {
		if strings.HasSuffix(spec, u.suffix) {
			n, err := strconv.Atoi(strings.TrimSuffix(spec, u.suffix))
			if err != nil {
				return 0, false
			}
			return time.Duration(n) * u.unit, true
		}
	}
	n, err := strconv.Atoi(spec)
	if err != nil {
		return 0, false
	}
	return time.Duration(n) * time.Millisecond, true
}

// hostACL is one `acl host_*` line's matcher: a set of patterns, matched
// exactly or as a host suffix.
type hostACL struct {
	suffix bool
	pats   []string
}

// chainStep is one `use_backend X if host_Y`.
type chainStep struct {
	acl     string
	backend string
}

// routingTable is one frontend's host routing, in the order HAProxy evaluates
// it. odd holds the lines that condition routing on something else — those
// would make a WebSocket upgrade route differently from an ordinary request
// for the same host.
type routingTable struct {
	acls  map[string]hostACL
	chain []chainStep
	odd   []string
}

func parseRouting(lines []string) routingTable {
	rt := routingTable{acls: map[string]hostACL{}}
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "acl":
			// acl host_<name> hdr_end(host)|hdr(host) -i <patterns...>
			if len(f) < 5 || !strings.HasPrefix(f[1], "host_") {
				continue
			}
			if f[2] != "hdr_end(host)" && f[2] != "hdr(host)" {
				rt.odd = append(rt.odd, l)
				continue
			}
			if f[3] != "-i" {
				rt.odd = append(rt.odd, l)
				continue
			}
			rt.acls[f[1]] = hostACL{suffix: f[2] == "hdr_end(host)", pats: f[4:]}
		case "use_backend":
			// use_backend <backend> if host_<acl>
			if len(f) != 4 || f[2] != "if" {
				rt.odd = append(rt.odd, l)
				continue
			}
			rt.chain = append(rt.chain, chainStep{acl: f[3], backend: f[1]})
			if _, ok := rt.acls[f[3]]; !ok {
				rt.odd = append(rt.odd, l)
			}
		}
	}
	return rt
}

// backendFor applies the table to a Host header, first match wins. "" means
// no backend claimed the host.
func backendFor(rt routingTable, host string) string {
	h := strings.ToLower(host)
	for _, s := range rt.chain {
		acl := rt.acls[s.acl]
		for _, p := range acl.pats {
			p = strings.ToLower(p)
			if acl.suffix {
				if strings.HasSuffix(h, p) {
					return s.backend
				}
			} else if h == p {
				return s.backend
			}
		}
	}
	return ""
}

// hostRewrites returns the lines that would alter the request's Host on its
// way to the backend, in any frontend.
func hostRewrites(cfg string) []string {
	// Every way HAProxy can rewrite a request header, in the forms this
	// renderer could plausibly emit them.
	actions := []string{"set-header", "add-header", "del-header", "replace-header", "hdr_del", "reqdel", "reqrep"}
	var out []string
	for _, l := range strings.Split(cfg, "\n") {
		f := strings.Fields(l)
		for i, tok := range f {
			if !slices.Contains(actions, tok) || i+1 >= len(f) {
				continue
			}
			// The target is the next field, possibly a sample like host.
			target := strings.Trim(f[i+1], "()")
			if strings.EqualFold(strings.SplitN(target, "(", 2)[0], "host") {
				out = append(out, strings.TrimSpace(l))
				break
			}
		}
	}
	return out
}

// TestCoveredNameScanReadsDirectivesNotProse is the discriminating test for the
// enumeration assertion in the composition test: a covered name that appears
// only in a comment is not enumerated, and the same name on a directive line is.
// A scan of the raw rendered text passes the first case by accident of wording
// and fails the second for the wrong reason.
func TestCoveredNameScanReadsDirectivesNotProse(t *testing.T) {
	cfg := strings.Join([]string{
		"frontend http_front",
		"    # landing.app.dun.iodesystems.com was the old name; nothing per name",
		"    use_backend dun_app_backend if host_dun",
		"    # nothing below enumerates a covered host",
		"    acl host_newsystem hdr_end(host) -i newsystem.app.dun.iodesystems.com",
		"    use_backend dun_app_backend if host_newsystem",
		"",
	}, "\n")

	got := configWithoutComments(cfg)
	joined := strings.Join(got, "\n")
	if strings.Contains(joined, "landing") {
		t.Errorf("a covered name in comment prose survived the cut:\n%s", joined)
	}
	if !strings.Contains(joined, "newsystem") {
		t.Errorf("a covered name on a directive line was cut away, so the scan would never fire:\n%s", joined)
	}
	// The directives themselves are still readable by the rest of the helpers.
	if rt := parseRouting(got[1:]); len(rt.chain) != 2 {
		t.Errorf("parseRouting over the stripped lines saw %d use_backend steps, want 2", len(rt.chain))
	}
}

// configWithoutComments returns the config's directive lines with each line's
// trailing comment cut at its `#`, blank lines dropped. RenderConfig emits
// explanatory comments (render.go:777-779, :851), and a covered name appearing
// in prose is not a per-name entry — so an assertion about enumeration has to
// read directives, not text.
func configWithoutComments(cfg string) []string {
	out := make([]string, 0, strings.Count(cfg, "\n"))
	for _, l := range strings.Split(cfg, "\n") {
		if l = strings.TrimSpace(strings.SplitN(l, "#", 2)[0]); l != "" {
			out = append(out, l)
		}
	}
	return out
}
