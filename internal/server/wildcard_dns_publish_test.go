package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/libdns/libdns"

	"github.com/iodesystems/homelab-horizon/internal/config"
	"github.com/iodesystems/homelab-horizon/internal/dns"
)

// A zone store standing in for the zone's real DNS provider, at the libdns
// layer the zone's dns_provider is reached through: it holds the live record
// set, records every write, and answers a listing the way Route53 does — a
// wildcard name comes back escaped (`\052.app.dun`, not `*.app.dun`), which is
// the form that once made every wildcard sync read as unconfirmed.
type wildcardDNSStore struct {
	records []libdns.Record // live set, relative names as libdns writes them
	writes  int
}

func (z *wildcardDNSStore) GetRecords(context.Context, string) ([]libdns.Record, error) {
	out := make([]libdns.Record, 0, len(z.records))
	for _, r := range z.records {
		rr := r.RR()
		rr.Name = strings.ReplaceAll(rr.Name, "*", `\052`)
		out = append(out, rr)
	}
	return out, nil
}

func (z *wildcardDNSStore) SetRecords(_ context.Context, _ string, recs []libdns.Record) ([]libdns.Record, error) {
	z.writes++
	for _, rec := range recs {
		rr := rec.RR()
		z.records = without(z.records, rr)
		z.records = append(z.records, rec)
	}
	return recs, nil
}

func (z *wildcardDNSStore) DeleteRecords(_ context.Context, _ string, recs []libdns.Record) ([]libdns.Record, error) {
	for _, rec := range recs {
		z.records = without(z.records, rec.RR())
	}
	return recs, nil
}

// without returns a fresh slice holding every record except the one at this
// name and type. Fresh, not z.records[:0]: the loop below reads the same
// backing array it writes.
func without(recs []libdns.Record, rr libdns.RR) []libdns.Record {
	kept := make([]libdns.Record, 0, len(recs))
	for _, live := range recs {
		lrr := live.RR()
		if lrr.Name == rr.Name && lrr.Type == rr.Type {
			continue
		}
		kept = append(kept, live)
	}
	return kept
}

// liveValues returns what the zone serves at one name and type, through the
// adapter — so the escape on the way back out is part of the assertion.
func (z *wildcardDNSStore) liveValues(t *testing.T, a dns.Provider, name, recType string) []string {
	t.Helper()
	recs, err := a.ListRecords("Z1")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range recs {
		if strings.EqualFold(r.Name, name) && strings.EqualFold(r.Type, recType) {
			got = append(got, r.Value)
		}
	}
	return got
}

// wildcardDNSConfig is dun's shape: one zone, one service on it, external DNS
// on. The wildcard is not declared yet — the test adds it, which is what a
// person creating a system does, and hz must not need a change of its own.
func wildcardDNSConfig(domains ...string) *config.Config {
	return &config.Config{
		PublicIP:            "192.0.2.35",
		PublicIPLastChecked: time.Now().Unix(),
		Zones: []config.Zone{{
			Name:        "dun.iodesystems.com",
			ZoneID:      "Z1",
			DNSProvider: &config.DNSProviderConfig{Type: config.DNSProviderRoute53, AWSProfile: "p"},
		}},
		Services: []config.Service{{
			Name:        "dun-app",
			Domains:     domains,
			ExternalDNS: &config.ExternalDNS{},
		}},
	}
}

// The whole wildcard DNS chain, from a declared name to the zone: a service
// declaring *.app.dun.iodesystems.com has that record published to the zone's
// provider, a second reconcile of the same declaration writes nothing, and the
// exact record app.dun.iodesystems.com already resolved to before the wildcard
// was declared is left exactly as it was.
func TestWildcardRecordPublishedKeptInSyncAndApexUntouched(t *testing.T) {
	const (
		zone      = "dun.iodesystems.com"
		exact     = "app.dun.iodesystems.com"
		wildcard  = "*.app.dun.iodesystems.com"
		wantValue = "192.0.2.35"
	)

	cfg := wildcardDNSConfig(exact)
	s := newTestServer(t, cfg)
	store := &wildcardDNSStore{}
	adapter := dns.NewLibdnsAdapter("route53", zone, store)
	s.newDNSProvider = func(*config.DNSProviderConfig) (dns.Provider, error) { return adapter, nil }

	// 1. Before the wildcard: the landing-page name resolves to hz's address.
	s.syncExternalDNSRecords("reconcile")
	if got := store.liveValues(t, adapter, exact, "A"); len(got) != 1 || got[0] != wantValue {
		t.Fatalf("live %s = %v, want [%s]", exact, got, wantValue)
	}
	if got := store.liveValues(t, adapter, wildcard, "A"); len(got) != 0 {
		t.Fatalf("undeclared wildcard is live: %v", got)
	}

	// 2. A person creates a system: the service now declares the wildcard too.
	//    Nothing in hz changes but the declaration. Declared through the server's
	//    own config funnel — publishing re-stores the config, so mutating the
	//    local copy would edit a config nobody reads.
	writesBefore := store.writes
	s.updateConfig(func(c *config.Config) {
		svcs := append([]config.Service(nil), c.Services...)
		svcs[0].Domains = append([]string(nil), exact, wildcard)
		c.Services = svcs
	})
	s.syncExternalDNSRecords("reconcile")
	if store.writes == writesBefore {
		t.Fatal("the wildcard declaration wrote nothing to the provider")
	}
	if got := store.liveValues(t, adapter, wildcard, "A"); len(got) != 1 || got[0] != wantValue {
		t.Errorf("live %s = %v, want [%s]", wildcard, got, wantValue)
	}
	if got := store.liveValues(t, adapter, exact, "A"); len(got) != 1 || got[0] != wantValue {
		t.Errorf("the exact name moved with the wildcard: %v, want [%s]", got, wantValue)
	}

	// 3. Reconciling the same declaration again writes nothing: the record is
	//    kept in sync, not churned. The provider answers the wildcard escaped,
	//    so this also says the read-back decoded it.
	writesBefore = store.writes
	s.syncExternalDNSRecords("reconcile")
	if store.writes != writesBefore {
		t.Errorf("a second identical reconcile wrote %d more time(s); the wildcard reads as changed", store.writes-writesBefore)
	}
	if got := store.liveValues(t, adapter, wildcard, "A"); len(got) != 1 || got[0] != wantValue {
		t.Errorf("wildcard after re-reconcile = %v, want [%s]", got, wantValue)
	}

	// 4. Keeping in sync means following the declaration: a new address for the
	//    service reaches both names, and only those two.
	s.updateConfig(func(c *config.Config) {
		c.PublicIP = "192.0.2.36"
		c.PublicIPLastChecked = time.Now().Unix()
	})
	s.syncExternalDNSRecords("public IP changed")
	for _, name := range []string{exact, wildcard} {
		if got := store.liveValues(t, adapter, name, "A"); len(got) != 1 || got[0] != "192.0.2.36" {
			t.Errorf("live %s = %v, want [192.0.2.36]", name, got)
		}
	}
	if n := len(store.records); n != 2 {
		t.Errorf("the zone now serves %d record(s): %+v; want the two names above and nothing else", n, store.records)
	}
}
