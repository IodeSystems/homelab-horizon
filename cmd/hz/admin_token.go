package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
)

const adminTokenUsage = `usage:
  hz admin-token rotate          OTP=<your code> required
      Replace the shared admin token now. Your own account (a personal token or
      session), never the shared token itself. Prints the new token once: put it
      in your password manager. The old one stops working at once, and every
      browser signed in with it is signed out.`

func runAdminToken(c *client, args []string) error {
	if len(args) != 1 || args[0] != "rotate" {
		return fmt.Errorf("%s", adminTokenUsage)
	}
	code := strings.TrimSpace(os.Getenv("OTP"))
	if code == "" {
		return fmt.Errorf("rotating needs your current code: OTP=<code> hz admin-token rotate")
	}
	var out apitypes.AdminTokenRotateResp
	if err := c.do(http.MethodPost, apitypes.AdminTokenRotatePath, apitypes.AdminTokenRotateRequest{Code: code}, &out); err != nil {
		return err
	}
	filed(c)
	// The token alone on stdout, so `hz admin-token rotate | op item edit …`
	// works; everything else to stderr.
	fmt.Println(out.Token)
	fmt.Fprintf(os.Stderr, "Rotated. The old admin token no longer works. hz keeps the new one only in %s.\n", out.TokenFile)
	if out.Disabled {
		fmt.Fprintln(os.Stderr, "  Note: the shared admin token is disabled; this one works only after a console --enable-admin-token.")
	}
	fmt.Fprintln(os.Stderr, "Update what held the old one:")
	for _, u := range out.Update {
		fmt.Fprintln(os.Stderr, "  - "+u)
	}
	return nil
}
