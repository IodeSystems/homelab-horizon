package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// The carry-over is what keeps a device that had forever: an expiry-0 session
// in a config written before forever became a per-device grant loads as a
// grant, with a reason on record, and stays unjailed. A timed session is left
// exactly as it was.
//
// Positive control: the same JSON decoded WITHOUT the carry-over (plain
// json.Unmarshal, as a backup restore does) jails the phone under the new
// rules — so the carry-over, not a leftover rule, is what keeps it unlocked.
func TestAForeverSessionCarriesOverAtLoad(t *testing.T) {
	live := time.Now().Add(time.Hour).Unix()
	raw, _ := json.Marshal(map[string]any{
		"vpn_mfa_enabled":  true,
		"vpn_mfa_sessions": map[string]int64{"phone": 0, "laptop": live},
		"wg_peers": []map[string]string{
			{"name": "phone", "allowed_ips": "10.100.0.2/32"},
			{"name": "laptop", "allowed_ips": "10.100.0.3/32"},
			{"name": "tablet", "allowed_ips": "10.100.0.4/32"},
		},
	})

	var plain Config
	if err := json.Unmarshal(raw, &plain); err != nil {
		t.Fatal(err)
	}
	if !plain.IsPeerMFAJailed("phone") {
		t.Fatalf("control: without the carry-over the phone is not jailed (%q) — the test would prove nothing", plain.MFAExemption("phone"))
	}

	cfg, err := LoadFromJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.MFAExemption("phone"); got != MFAExemptForever {
		t.Errorf("phone after load: exemption %q, want %q", got, MFAExemptForever)
	}
	fd := cfg.VPNForeverDevices["phone"]
	if fd.Reason != ForeverCarriedOverReason || fd.SetBy == "" {
		t.Errorf("phone's grant carries no record: %+v", fd)
	}
	if _, ok := cfg.VPNMFASessions["phone"]; ok {
		t.Errorf("the forever session is still a session: %v", cfg.VPNMFASessions)
	}
	if cfg.VPNMFASessions["laptop"] != live || cfg.MFAExemption("laptop") != MFAExemptSession {
		t.Errorf("a timed session was changed: %v, %q", cfg.VPNMFASessions, cfg.MFAExemption("laptop"))
	}
	if cfg.IsForeverDevice("laptop") || cfg.IsForeverDevice("tablet") {
		t.Errorf("a device without forever was given it: %v", cfg.VPNForeverDevices)
	}
	// The jail set is what the rules are rendered from: only the tablet.
	if got := cfg.JailedPeerIPs(); !slices.Equal(got, []string{"10.100.0.4"}) {
		t.Errorf("jailed after load = %v, want only the tablet", got)
	}

	// Idempotent: loading what was saved changes nothing further.
	again, _ := json.Marshal(cfg)
	cfg2, err := LoadFromJSON(again)
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.VPNForeverDevices["phone"] != fd || len(cfg2.VPNForeverDevices) != 1 {
		t.Errorf("a second load changed the grants: %v", cfg2.VPNForeverDevices)
	}
}

// A config that reaches Save without LoadFromJSON (a backup restore decodes
// with plain json) is carried over there too: the file written has the grant.
func TestAForeverSessionCarriesOverAtSave(t *testing.T) {
	cfg := Default()
	cfg.VPNMFAEnabled = true
	cfg.VPNMFASessions = map[string]int64{"phone": 0}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk Config
	if err := json.Unmarshal(b, &onDisk); err != nil {
		t.Fatal(err)
	}
	if !onDisk.IsForeverDevice("phone") || onDisk.VPNMFASessions["phone"] != 0 && len(onDisk.VPNMFASessions) > 0 {
		t.Errorf("saved without the carry-over: forever=%v sessions=%v", onDisk.VPNForeverDevices, onDisk.VPNMFASessions)
	}
	if _, ok := onDisk.VPNMFASessions["phone"]; ok {
		t.Errorf("the forever session was saved as a session: %v", onDisk.VPNMFASessions)
	}
}

// A device that already has its own grant keeps it: the carry-over never
// overwrites a reason an admin wrote.
func TestTheCarryOverKeepsAnAdminsReason(t *testing.T) {
	c := &Config{VPNMFASessions: map[string]int64{"phone": 0}}
	c.VPNForeverDevices = map[string]ForeverDevice{"phone": {Reason: "the owner's phone", SetBy: "carl", SetAt: 7}}
	c.MigrateForeverSessions()
	if got := c.VPNForeverDevices["phone"]; got.Reason != "the owner's phone" || got.SetBy != "carl" || got.SetAt != 7 {
		t.Errorf("grant overwritten: %+v", got)
	}
	if len(c.VPNMFASessions) != 0 {
		t.Errorf("session left behind: %v", c.VPNMFASessions)
	}
}

// A grant follows its device through a rename and goes with it on delete;
// setting one drops a timed session, so revoking the grant leaves nothing open.
func TestAForeverGrantFollowsItsDevice(t *testing.T) {
	c := &Config{VPNMFAEnabled: true}
	c.SetMFASession("phone", time.Now().Add(time.Hour).Unix())
	c.SetForeverDevice("phone", ForeverDevice{Reason: "r"})
	if _, ok := c.VPNMFASessions["phone"]; ok {
		t.Errorf("a timed session survived the grant")
	}
	c.RenameMFAPeer("phone", "pixel")
	if c.IsForeverDevice("phone") || !c.IsForeverDevice("pixel") {
		t.Errorf("rename: %v", c.VPNForeverDevices)
	}
	c.DeleteMFAPeer("pixel")
	if c.IsForeverDevice("pixel") {
		t.Errorf("delete left the grant: %v", c.VPNForeverDevices)
	}
	if c.ClearForeverDevice("pixel") {
		t.Errorf("clearing a missing grant reported one")
	}
}

// The idle timeout covers a forever device, as it covered the forever session
// it replaced: an operator who set one (PCI 8.2.8) keeps it for every device.
// With the timeout off, the default, a forever device is never stale.
func TestTheIdleTimeoutCoversAForeverDevice(t *testing.T) {
	now := time.Now()
	c := &Config{VPNMFAEnabled: true}
	c.SetForeverDevice("phone", ForeverDevice{Reason: "r"})
	last := map[string]time.Time{"phone": now.Add(-2 * time.Hour)}
	if got := c.StaleMFASessions(last, now); len(got) != 0 {
		t.Errorf("timeout off: stale = %v", got)
	}
	c.VPNMFAInactivityMinutes = 15
	if got := c.StaleMFASessions(last, now); !slices.Equal(got, []string{"phone"}) {
		t.Errorf("timeout on: stale = %v, want [phone]", got)
	}
}
