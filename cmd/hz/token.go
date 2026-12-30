package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
)

const tokenUsage = `usage:
  hz token rotate          (OTP=<code> if the token needs one)
      Replace the personal token hz is using with a new one: same name, expiry,
      code requirement and network lock. The old one stops working at once.
      If the token came from ~/.hz_config, the new one is written back there
      and not printed; otherwise (HZ_TOKEN, --token) it is printed alone on
      stdout, for whatever holds it.`

type tokenRotateResp struct {
	Token string `json:"token"`
	Meta  struct {
		Name        string   `json:"name"`
		AllowedNets []string `json:"allowedNets"`
	} `json:"meta"`
}

func runToken(c *client, args []string) error {
	if len(args) != 1 || args[0] != "rotate" {
		return fmt.Errorf("%s", tokenUsage)
	}
	if err := c.login(); err != nil {
		return err
	}
	if !c.isPersonalToken() {
		return fmt.Errorf("hz token rotate replaces a personal token (%s…); this is not one", apiTokenPrefix)
	}
	old := c.token
	var out tokenRotateResp
	if err := c.do(http.MethodPost, "/api/v1/account/tokens/rotate", nil, &out); err != nil {
		return err
	}
	c.token = out.Token

	path := hzConfigPath()
	wrote, err := replaceConfigToken(path, old, out.Token)
	if err != nil {
		// The old token is already dead: the new one must not be lost.
		fmt.Println(out.Token)
		return fmt.Errorf("rotated, but could not write %s (%v): the new token is above, store it now", path, err)
	}
	if wrote {
		fmt.Fprintf(os.Stderr, "Rotated %q. The new token is in %s; the old one no longer works.\n", out.Meta.Name, path)
	} else {
		fmt.Println(out.Token)
		fmt.Fprintf(os.Stderr, "Rotated %q. The old token no longer works: replace it wherever it was set.\n", out.Meta.Name)
	}
	return nil
}

// hzConfigPath is the config file loadConfig reads.
func hzConfigPath() string {
	if p := os.Getenv("HZ_CONFIG"); p != "" {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".hz_config")
}

// replaceConfigToken swaps old for next in the config file, if the file is
// where old came from. Other keys are kept as they were. Written to a private
// temp file and renamed, so a crash leaves the old file or the new one, never
// half of either.
func replaceConfigToken(path, old, next string) (bool, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		return false, err
	}
	if tok, _ := doc["token"].(string); tok != old {
		return false, nil // the token came from HZ_TOKEN or --token
	}
	doc["token"] = next
	nb, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hz_config.*")
	if err != nil {
		return false, err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if _, err := tmp.Write(append(nb, '\n')); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	return true, os.Rename(tmp.Name(), path)
}
