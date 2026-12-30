package main

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
)

const adminTokenUsage = `usage:
  hz admin-token rotate                 Replace the shared admin token now.
      From your own account: OTP=<your code> required.
      With the shared token itself: no code, and only while the token is locked
      to networks and you are inside them. If the token came from ~/.hz_config
      the new one is written back there and not printed; otherwise it is
      printed alone on stdout. The old one stops working at once, and every
      browser signed in with it is signed out.
  hz admin-token lock <cidr>...         OTP=<your code> required
      Lock the shared token to these networks (CIDRs or bare addresses). From
      anywhere else it is refused, and inside them it may rotate itself.
  hz admin-token unlock                 OTP=<your code> required
  hz admin-token show                   The lock in force.`

func runAdminToken(c *client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", adminTokenUsage)
	}
	switch args[0] {
	case "rotate":
		if len(args) != 1 {
			return fmt.Errorf("%s", adminTokenUsage)
		}
		return adminTokenRotate(c)
	case "lock":
		if len(args) < 2 {
			return fmt.Errorf("lock names at least one network: OTP=<code> hz admin-token lock 192.168.1.0/24")
		}
		return adminTokenSetNets(c, args[1:])
	case "unlock":
		if len(args) != 1 {
			return fmt.Errorf("%s", adminTokenUsage)
		}
		return adminTokenSetNets(c, nil)
	case "show":
		var out apitypes.AdminTokenNetsResp
		if err := c.do(http.MethodGet, apitypes.AdminTokenNetsPath, nil, &out); err != nil {
			return err
		}
		printAdminTokenNets(out)
		return nil
	}
	return fmt.Errorf("%s", adminTokenUsage)
}

func adminTokenRotate(c *client) error {
	code := strings.TrimSpace(os.Getenv("OTP"))
	if err := c.login(); err != nil {
		return err
	}
	shared := !c.isPersonalToken() && !c.isProposerToken()
	if code == "" && !shared {
		return fmt.Errorf("rotating from your account needs your current code: OTP=<code> hz admin-token rotate")
	}
	old := c.token
	var out apitypes.AdminTokenRotateResp
	if err := c.do(http.MethodPost, apitypes.AdminTokenRotatePath, apitypes.AdminTokenRotateRequest{Code: code}, &out); err != nil {
		return err
	}
	filed(c)

	// Rotated with the shared token itself: it was in ~/.hz_config (or the
	// environment), so put the new one where the old one was.
	wrote := false
	if shared {
		path := hzConfigPath()
		var err error
		wrote, err = replaceConfigToken(path, old, out.Token)
		if err != nil {
			fmt.Println(out.Token)
			return fmt.Errorf("rotated, but could not write %s (%v): the new token is above, store it now", path, err)
		}
		if wrote {
			fmt.Fprintf(os.Stderr, "Rotated. The new admin token is in %s; the old one no longer works.\n", path)
		}
	}
	if !wrote {
		// The token alone on stdout, so `hz admin-token rotate | op item edit …`
		// works; everything else to stderr.
		fmt.Println(out.Token)
		fmt.Fprintf(os.Stderr, "Rotated. The old admin token no longer works. hz keeps the new one only in %s.\n", out.TokenFile)
	}
	if out.Disabled {
		fmt.Fprintln(os.Stderr, "  Note: the shared admin token is disabled; this one works only after a console --enable-admin-token.")
	}
	fmt.Fprintln(os.Stderr, "Update what held the old one:")
	for _, u := range out.Update {
		fmt.Fprintln(os.Stderr, "  - "+u)
	}
	return nil
}

func adminTokenSetNets(c *client, nets []string) error {
	code := strings.TrimSpace(os.Getenv("OTP"))
	if code == "" {
		return fmt.Errorf("changing the lock needs your current code: OTP=<code> hz admin-token lock|unlock")
	}
	var out apitypes.AdminTokenNetsResp
	if err := c.do(http.MethodPost, apitypes.AdminTokenNetsPath, apitypes.AdminTokenNetsRequest{Nets: nets, Code: code}, &out); err != nil {
		return err
	}
	printAdminTokenNets(out)
	return nil
}

func printAdminTokenNets(out apitypes.AdminTokenNetsResp) {
	switch {
	case out.Error != "":
		fmt.Printf("The lock is unreadable, so the shared token is refused everywhere: %s\n", out.Error)
	case len(out.Nets) == 0:
		fmt.Println("No lock: the shared token works from anywhere that reaches hz, and cannot rotate itself.")
	default:
		fmt.Printf("Locked to %s. Inside these the token may rotate itself (hz admin-token rotate).\n", strings.Join(out.Nets, ", "))
	}
}
