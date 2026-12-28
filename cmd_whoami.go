package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

type whoamiUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name,omitempty"`
}

type whoamiReport struct {
	API           string      `json:"api"`
	Authenticated bool        `json:"authenticated"`
	User          *whoamiUser `json:"user,omitempty"`
	UserKey       string      `json:"user_key,omitempty"`
	AuthError     string      `json:"auth_error,omitempty"`
}

func cmdWhoami(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("whoami", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	client, err := newClient()
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	report := whoamiReport{
		API:     apiBaseURL(),
		UserKey: os.Getenv("SENDY_USER_KEY"),
	}

	if client.isAuthenticated() {
		user, err := client.GetSession()
		if err != nil {
			report.AuthError = err.Error()
		} else if user == nil {
			report.AuthError = "token present but server rejected it"
		} else {
			report.Authenticated = true
			report.User = &whoamiUser{
				ID:    user.ID,
				Email: user.Email,
				Name:  user.Name,
			}
		}
	}

	if *jsonOut {
		return writeJSON(stdout, report)
	}

	fmt.Fprintf(stdout, "api:       %s\n", report.API)
	switch {
	case report.Authenticated && report.User != nil:
		fmt.Fprintf(stdout, "auth:      signed in as %s\n", report.User.Email)
	case report.AuthError != "" && client.isAuthenticated():
		if report.AuthError == "token present but server rejected it" {
			fmt.Fprintln(stdout, "auth:      token present but server rejected it — run `sendy logout` then `sendy login`")
		} else {
			fmt.Fprintln(stdout, "auth:      token present but session check failed —", report.AuthError)
		}
		return 0
	default:
		fmt.Fprintln(stdout, "auth:      not signed in (run `sendy login`)")
	}

	if report.UserKey != "" {
		fmt.Fprintf(stdout, "user_key:  %s (from env)\n", report.UserKey)
	} else if !client.isAuthenticated() {
		fmt.Fprintln(stdout, "user_key:  (unset — list will fail)")
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
