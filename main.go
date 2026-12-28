// sendy — CLI for sendy.md. Paste terminal output, get a markdown link.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

// version is overridden at build time via `-ldflags "-X main.version=<tag>"`.
// See .github/workflows/release.yml.
var version = "0.1.1-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	// Backwards compat: `sendy FILE`, `sendy -`, `command | sendy`
	// still creates a paste — same as the old bash script. If the first
	// positional arg is not a known subcommand, fall through to create.
	if len(args) == 0 {
		return cmdCreate(args, stdin, stdout, stderr)
	}

	switch args[0] {
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	case "-v", "--version", "version":
		return cmdVersion(args[1:], stdout, stderr)
	case "create":
		return cmdCreate(args[1:], stdin, stdout, stderr)
	case "list", "ls":
		return cmdList(args[1:], stdout, stderr)
	case "view", "cat":
		return cmdView(args[1:], stdout, stderr)
	case "raw":
		return cmdRaw(args[1:], stdout, stderr)
	case "claim":
		return cmdClaim(args[1:], stdout, stderr)
	case "whoami":
		return cmdWhoami(args[1:], stdout, stderr)
	case "status":
		return cmdStatus(args[1:], stdout, stderr)
	case "mcp":
		return cmdMCP(args[1:], stdin, stdout, stderr)
	case "login":
		return cmdLogin(args[1:], stdout, stderr)
	case "logout":
		return cmdLogout(args[1:], stdout, stderr)
	case "completions":
		return cmdCompletions(args[1:], stdout, stderr)
	}

	// Fallback: treat unknown first arg as a file path for create, matching
	// the old bash CLI's ergonomics (`sendy path/to/file`).
	return cmdCreate(args, stdin, stdout, stderr)
}

func cmdVersion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "Output version as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *jsonOut {
		return writeJSON(stdout, map[string]string{
			"version": normalizeVersion(version),
		})
	}
	fmt.Fprintln(stdout, version)
	return 0
}

const usage = `sendy — paste to sendy.md, get a markdown link

Usage:
  sendy [FILE|-]              Create paste from file, stdin, or ` + "`-`" + `
  sendy create [FILE|-]       Explicit create (--json, --no-copy)
  sendy list [--limit N] [--search Q] [--json]   List your pastes
  sendy view <slug> [--json]  Print a paste's content
  sendy raw <slug>            Print raw text of a paste
  sendy status [--json]       Check API health, auth, and Sendy.app version alignment
  sendy mcp [--config TARGET] Run MCP stdio server (or print claude|codex|antigravity config)
  sendy login                 Open a browser to sign in (stores token in OS keyring)
  sendy logout                Remove the stored session token
  sendy claim [--user-key K]  Claim anonymous pastes under the signed-in account
  sendy whoami [--json]       Show configured identity
  sendy completions SHELL     Print completion script for bash, zsh, or fish
  sendy help                  Show this help
  sendy version [--json]      Print version

Flags (create):
  --password PASS             Password-protect the paste
  --user-key KEY              Override the user_key for this paste
  --no-copy                   Do not copy created URL to clipboard
  --json                      Output result as JSON

Flags (view):
  --password PASS             Unlock a password-protected paste
  --json                      Output result as JSON

Global env:
  SENDY_URL            API base URL (default: https://sendy.md)
  SENDY_USER_KEY       Identifier for anonymous history scoping (before login)
  SENDY_SESSION_TOKEN  Overrides the keyring token (useful for CI / scripts)

Examples:
  echo hi | sendy
  echo hi | sendy --json --no-copy
  sendy status --json
  sendy mcp --config claude
  sendy login
  sendy list --limit 10 --json
  sendy view abc123 --json
  sendy claim --user-key myalice
  sendy completions zsh > ~/.zsh/completions/_sendy
`

func printUsage(w io.Writer) {
	fmt.Fprint(w, usage)
}
