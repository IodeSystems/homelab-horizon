package server

import (
	"testing"

	"github.com/iodesystems/homelab-horizon/internal/config"
)

// A verify cannot mint a forever session in either scope: "forever" and an
// empty duration are refused, so a person is never handed a standing bypass —
// that is an admin's per-device grant now. A timed duration still works, which
// is the positive control that the refusal is about forever, not about verify.
func TestVerifyNeverMintsForever(t *testing.T) {
	s := &Server{}
	for _, scope := range []string{"", config.MFAScopeAll} {
		cfg := &config.Config{VPNMFAEnabled: true, VPNMFAScope: scope}
		for _, d := range []string{"forever", ""} {
			if _, err := s.mfaSessionExpiry(cfg, d); err == nil {
				t.Errorf("scope %q: %q accepted", scope, d)
			}
		}
		cfg.VPNMFADurations = []string{"forever", "2h"}
		if _, err := s.mfaSessionExpiry(cfg, "forever"); err == nil {
			t.Errorf("scope %q: operator list naming forever: accepted", scope)
		}
		if exp, err := s.mfaSessionExpiry(cfg, "2h"); err != nil || exp == 0 {
			t.Errorf("scope %q: 2h refused: expiry %d err %v", scope, exp, err)
		}
	}
}
