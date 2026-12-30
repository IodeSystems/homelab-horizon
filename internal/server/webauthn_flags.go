package server

import (
	"log/slog"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// A credential record's flags (UP, UV, BE, BS) are part of the record, and
// go-webauthn checks an assertion against them: a BE that differs from the
// record is refused ("Backup Eligible flag inconsistency"). hz stored
// passkeys without them, so every record read back as BE=false and every
// synced passkey (1Password, iCloud, Google: all backup-eligible) failed at
// its first use, the account page's test included. They are stored now, as
// the raw byte, and written back after each successful assertion, which is
// the record update the library computes (§7.2).
//
// A record stored before that has no flags: unknown, not zero (CLAUDE.md #2).
// For one of those, and only those, the record takes BE and BS from the
// assertion presenting it, the assertion is then verified as usual (the
// signature over that same authenticator data still has to check), and the
// flags it produced are stored, so it happens once per credential.

func credentialFlagsByte(c *webauthn.Credential) uint8 {
	return uint8(c.Flags.ProtocolValue())
}

func storedFlagsPtr(c *webauthn.Credential) *uint8 {
	f := credentialFlagsByte(c)
	return &f
}

func applyStoredFlags(c *webauthn.Credential, f *uint8) {
	if f != nil {
		c.Flags = webauthn.NewCredentialFlags(protocol.AuthenticatorFlags(*f))
	}
}

// flagsUnknown is the set of credential ids (raw bytes as a string) whose
// stored record carries no flags.
type flagsUnknown map[string]bool

// adopt gives the credential this assertion presents, if its record has no
// flags, the assertion's BE and BS. It reports whether it did.
func (u flagsUnknown) adopt(creds []webauthn.Credential, parsed *protocol.ParsedCredentialAssertionData, who string) bool {
	if parsed == nil || !u[string(parsed.RawID)] {
		return false
	}
	got := parsed.Response.AuthenticatorData.Flags
	for i := range creds {
		if string(creds[i].ID) != string(parsed.RawID) {
			continue
		}
		// UV stays as recorded (false: never initialized), as Update would.
		f := got &^ protocol.FlagUserVerified
		creds[i].Flags = webauthn.NewCredentialFlags(f)
		slog.Warn("passkey stored without its flags; adopting this assertion's",
			"who", who, "backup_eligible", got.HasBackupEligible(), "backup_state", got.HasBackupState())
		return true
	}
	return false
}
