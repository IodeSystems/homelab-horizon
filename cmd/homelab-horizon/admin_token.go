package main

import (
	"github.com/spf13/cobra"

	"github.com/iodesystems/homelab-horizon/internal/server"
)

// `homelab-horizon admin-token rotate`: the console path, for when nobody can
// sign in to rotate it from the web (Settings, or `hz admin-token rotate`). It
// needs root, which is what reading the token file already needs, and it is
// never reachable over HTTP. The running server keeps answering to the old
// token until it restarts: the file is what it reads at start.
func newAdminTokenCmd(opts *serveOpts) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "admin-token",
		Short: "Manage the shared admin token from the console",
	}
	cmd.AddCommand(&cobra.Command{
		Use:   "rotate",
		Short: "Replace the shared admin token (takes effect when hz restarts)",
		Long: "Writes a new token to <config>.token, the file hz reads at start.\n" +
			"The token is not printed: read it from the file. Until hz restarts the old\n" +
			"token still works; from the web UI a rotation takes effect at once.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := server.WriteNewAdminToken(opts.configPath); err != nil {
				return err
			}
			say(cmd.OutOrStdout(), "A new admin token is in %s.token (0600); it is not shown.\n", opts.configPath)
			say(cmd.OutOrStdout(), "  It takes effect when hz restarts:  sudo systemctl restart homelab-horizon\n")
			say(cmd.OutOrStdout(), "  Then update whatever holds the old one: your password manager, ~/.hz_config, MCP clients.\n")
			return nil
		},
	})
	return cmd
}
