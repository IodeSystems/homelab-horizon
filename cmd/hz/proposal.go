package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/iodesystems/homelab-horizon/internal/apitypes"
)

// `hz proposal`: an agent proposes a change with a proposer token (HZ_TOKEN=
// hz_prop_…); a person approves it, in the UI's Proposals page or here with
// OTP=<code>. Nothing a proposal asks for runs until then, and then as the
// approver. See internal/server/proposals.go.

const proposalUsage = `usage:
  hz proposal submit <file.json | ->
      File a proposal (proposer token). The file is
        {"title": "...", "reason": "...", "sync": true,
         "ops": [{"method": "POST", "path": "/api/v1/services/add", "body": {...}}]}
      Allowed ops: POST /api/v1/services/add, POST|PUT /api/v1/services/edit,
      POST /api/v1/services/assign, POST /api/v1/domains/ssl/add. Bodies are
      the same JSON those endpoints take ('hz schema service'). Prints the id.
  hz proposal ls
      Proposals, newest first (a proposer token sees its own).
  hz proposal show <id> [--json]
      One proposal: what it asks, and once decided, who decided and what each
      request answered.
  hz proposal wait <id> [--timeout 1h]
      Block until it is decided. Exit 0 if applied, 1 if rejected or failed.
  hz proposal approve <id>        OTP=<your code> required
  hz proposal reject <id> [--note TEXT]
      Decide one (your own account; not a proposer token, not the shared token).
  hz proposal token create <name> | ls | revoke <id>
      Proposer tokens (admin). create prints the token once.
`

func runProposal(c *client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", proposalUsage)
	}
	switch args[0] {
	case "submit":
		return proposalSubmit(c, args[1:])
	case "ls", "list":
		return proposalList(c)
	case "show":
		return proposalShow(c, args[1:])
	case "wait":
		return proposalWait(c, args[1:])
	case "approve":
		return proposalApprove(c, args[1:])
	case "reject":
		return proposalReject(c, args[1:])
	case "token", "tokens":
		return proposerToken(c, args[1:])
	default:
		return fmt.Errorf("unknown proposal subcommand: %s\n%s", args[0], proposalUsage)
	}
}

// filed marks a proposal command as one that changed no config, so the
// pending report that follows a mutation is not printed (and, with a proposer
// token, would only be refused).
func filed(c *client) { c.mutated = false }

func proposalSubmit(c *client, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%s", proposalUsage)
	}
	var raw []byte
	var err error
	if args[0] == "-" {
		raw, err = io.ReadAll(os.Stdin)
	} else {
		raw, err = os.ReadFile(args[0])
	}
	if err != nil {
		return err
	}
	var req apitypes.ProposalCreateRequest
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return fmt.Errorf("reading the proposal: %w", err)
	}
	var out apitypes.ProposalResp
	if err := c.do(http.MethodPost, apitypes.ProposalsPath, req, &out); err != nil {
		return err
	}
	filed(c)
	fmt.Println(out.ID)
	fmt.Fprintf(os.Stderr, "Filed %q (%d request(s)). Nothing has changed: it waits for approval at %s/app/proposals\n",
		out.Title, len(out.Ops), c.host)
	return nil
}

func proposalList(c *client) error {
	var out apitypes.ProposalListResp
	if err := c.do(http.MethodGet, apitypes.ProposalsPath, nil, &out); err != nil {
		return err
	}
	if len(out.Proposals) == 0 {
		fmt.Println("No proposals.")
		return nil
	}
	for _, p := range out.Proposals {
		fmt.Printf("%-28s %-9s %-16s %s\n", p.ID, p.State, p.ProposedBy, p.Title)
	}
	return nil
}

func getProposal(c *client, id string) (apitypes.ProposalResp, error) {
	var out apitypes.ProposalResp
	err := c.do(http.MethodGet, apitypes.ProposalsPath+"/"+url.PathEscape(id), nil, &out)
	return out, err
}

func printProposal(p apitypes.ProposalResp) {
	fmt.Printf("%s  %s\n", p.ID, p.State)
	fmt.Printf("  %s\n  proposed by %s at %s\n  why: %s\n", p.Title, p.ProposedBy, p.CreatedAt, p.Reason)
	if p.DecidedBy != "" {
		verb := "approved"
		if p.State == "rejected" {
			verb = "rejected"
		}
		fmt.Printf("  %s by %s at %s\n", verb, p.DecidedBy, p.DecidedAt)
	}
	if p.Note != "" {
		fmt.Printf("  note: %s\n", p.Note)
	}
	for i, op := range p.Ops {
		status := ""
		if i < len(p.Result) {
			status = fmt.Sprintf("  -> %d", p.Result[i].Status)
		}
		fmt.Printf("  %d. %s %s%s\n", i+1, op.Method, op.Path, status)
		if i < len(p.Result) && (p.Result[i].Status < 200 || p.Result[i].Status >= 300) {
			fmt.Printf("     answered: %s\n", strings.TrimSpace(p.Result[i].Body))
		}
	}
	if !p.Sync {
		fmt.Println("  no sync follows")
	}
}

func proposalShow(c *client, args []string) error {
	fs := flag.NewFlagSet("proposal show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the proposal as JSON")
	pos, err := positional(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("%s", proposalUsage)
	}
	p, err := getProposal(c, pos[0])
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(p)
	}
	printProposal(p)
	return nil
}

// proposalWaitPoll is a variable so a test need not sleep.
var proposalWaitPoll = 10 * time.Second

func proposalWait(c *client, args []string) error {
	fs := flag.NewFlagSet("proposal wait", flag.ContinueOnError)
	timeout := fs.Duration("timeout", time.Hour, "give up after this long")
	pos, err := positional(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("%s", proposalUsage)
	}
	deadline := time.Now().Add(*timeout)
	for {
		p, err := getProposal(c, pos[0])
		if err != nil {
			return err
		}
		switch p.State {
		case "applied":
			printProposal(p)
			return nil
		case "rejected", "failed":
			printProposal(p)
			return fmt.Errorf("proposal %s was %s", p.ID, p.State)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("proposal %s is still %s after %s", p.ID, p.State, *timeout)
		}
		time.Sleep(proposalWaitPoll)
	}
}

func proposalApprove(c *client, args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("%s", proposalUsage)
	}
	code := strings.TrimSpace(os.Getenv("OTP"))
	if code == "" {
		return fmt.Errorf("approving needs your current code: OTP=<code> hz proposal approve %s", args[0])
	}
	var out apitypes.ProposalResp
	if err := c.do(http.MethodPost, apitypes.ProposalsPath+"/"+url.PathEscape(args[0])+"/approve",
		apitypes.ProposalApproveRequest{Code: code}, &out); err != nil {
		return err
	}
	filed(c)
	printProposal(out)
	if out.State == "failed" {
		return fmt.Errorf("proposal %s failed: %s", out.ID, out.Note)
	}
	if out.SyncStarted {
		fmt.Println("  sync started")
	}
	return nil
}

func proposalReject(c *client, args []string) error {
	fs := flag.NewFlagSet("proposal reject", flag.ContinueOnError)
	note := fs.String("note", "", "why, for the proposer")
	pos, err := positional(fs, args)
	if err != nil {
		return err
	}
	if len(pos) != 1 {
		return fmt.Errorf("%s", proposalUsage)
	}
	var out apitypes.ProposalResp
	if err := c.do(http.MethodPost, apitypes.ProposalsPath+"/"+url.PathEscape(pos[0])+"/reject",
		apitypes.ProposalRejectRequest{Note: *note}, &out); err != nil {
		return err
	}
	filed(c)
	printProposal(out)
	return nil
}

func proposerToken(c *client, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("%s", proposalUsage)
	}
	switch args[0] {
	case "create":
		if len(args) != 2 {
			return fmt.Errorf("%s", proposalUsage)
		}
		var out apitypes.ProposerTokenCreateResp
		if err := c.do(http.MethodPost, apitypes.ProposerTokensPath, apitypes.ProposerTokenCreateRequest{Name: args[1]}, &out); err != nil {
			return err
		}
		filed(c)
		fmt.Println(out.Token)
		fmt.Fprintf(os.Stderr, "Proposer token %q, shown once. It can file proposals and read its own; nothing else.\n", out.Meta.Name)
		return nil
	case "ls", "list":
		var out apitypes.ProposerTokenListResp
		if err := c.do(http.MethodGet, apitypes.ProposerTokensPath, nil, &out); err != nil {
			return err
		}
		if len(out.Tokens) == 0 {
			fmt.Println("No proposer tokens. `hz proposal token create <name>` mints one.")
			return nil
		}
		for _, t := range out.Tokens {
			state := "live"
			if t.RevokedAt != "" {
				state = "revoked " + t.RevokedAt
			}
			used := "never used"
			if t.LastUsedAt != "" {
				used = "used " + t.LastUsedAt
			}
			fmt.Printf("%-28s %-16s by %-12s %s, %s\n", t.ID, t.Name, t.CreatedBy, state, used)
		}
		return nil
	case "revoke":
		if len(args) != 2 {
			return fmt.Errorf("%s", proposalUsage)
		}
		if err := c.do(http.MethodPost, apitypes.ProposerTokensPath+"/revoke", apitypes.ProposerTokenRevokeRequest{ID: args[1]}, nil); err != nil {
			return err
		}
		filed(c)
		fmt.Printf("Proposer token %s revoked\n", args[1])
		return nil
	default:
		return fmt.Errorf("unknown proposal token subcommand: %s\n%s", args[0], proposalUsage)
	}
}
