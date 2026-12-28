package main

import (
	"flag"
	"fmt"
	"io"
	"time"
)

func cmdView(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("view", flag.ContinueOnError)
	fs.SetOutput(stderr)
	password := fs.String("password", "", "Unlock a password-protected paste")
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	reordered := reorderFlags(args, map[string]bool{
		"password": true,
	})
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprintln(stderr, "error: slug required")
		return 1
	}

	client, err := newClient()
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	slug := rest[0]
	resp, err := client.Fetch(slug, *password)
	if err != nil {
		if apiErr, ok := err.(*APIError); ok && apiErr.Code == "PASSWORD_REQUIRED" {
			fmt.Fprintln(stderr, "error: paste is password-protected — pass --password PASS")
			return 1
		}
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	if *jsonOut {
		return writeJSON(stdout, struct {
			Slug      string    `json:"slug"`
			Content   string    `json:"content"`
			CreatedAt time.Time `json:"created_at"`
			Protected bool      `json:"protected"`
		}{
			Slug:      slug,
			Content:   resp.Content,
			CreatedAt: resp.CreatedAt,
			Protected: resp.Protected,
		})
	}
	fmt.Fprintln(stdout, resp.Content)
	return 0
}
