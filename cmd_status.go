package main

import (
	"bytes"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type statusAuth struct {
	Authenticated bool   `json:"authenticated"`
	UserEmail     string `json:"user_email,omitempty"`
	UserKeySet    bool   `json:"user_key_set"`
	Error         string `json:"error,omitempty"`
}

type statusApp struct {
	Installed      bool   `json:"installed"`
	Path           string `json:"path,omitempty"`
	Version        string `json:"version,omitempty"`
	Build          string `json:"build,omitempty"`
	VersionAligned bool   `json:"version_aligned"`
}

type statusReport struct {
	OK         bool       `json:"ok"`
	CLIVersion string     `json:"cli_version"`
	API        string     `json:"api"`
	Health     HealthResp `json:"health"`
	Auth       statusAuth `json:"auth"`
	App        statusApp  `json:"app"`
}

func cmdStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	jsonOut := fs.Bool("json", false, "Output status as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	client, err := newClient()
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	cliVersion := normalizeVersion(version)
	health := client.Health()

	auth := statusAuth{
		UserKeySet: client.userKey != "",
	}
	if client.isAuthenticated() {
		user, err := client.GetSession()
		if err != nil {
			auth.Error = err.Error()
		} else if user == nil {
			auth.Error = "token present but server rejected it"
		} else {
			auth.Authenticated = true
			auth.UserEmail = user.Email
		}
	}

	app := inspectAppBundle(cliVersion)
	report := statusReport{
		OK:         health.OK,
		CLIVersion: cliVersion,
		API:        apiBaseURL(),
		Health:     health,
		Auth:       auth,
		App:        app,
	}

	if *jsonOut {
		if code := writeJSON(stdout, report); code != 0 {
			return code
		}
		if !report.OK {
			return 1
		}
		return 0
	}

	fmt.Fprintf(stdout, "cli:       %s\n", report.CLIVersion)
	fmt.Fprintf(stdout, "api:       %s\n", report.API)
	if health.OK {
		fmt.Fprintf(stdout, "health:    ok (HTTP %d)\n", health.HTTPStatus)
	} else if health.HTTPStatus != 0 {
		fmt.Fprintf(stdout, "health:    unhealthy (HTTP %d: %s)\n", health.HTTPStatus, health.Error)
	} else {
		fmt.Fprintf(stdout, "health:    unreachable (%s)\n", health.Error)
	}

	switch {
	case auth.Authenticated:
		fmt.Fprintf(stdout, "auth:      signed in as %s\n", auth.UserEmail)
	case auth.Error != "":
		fmt.Fprintf(stdout, "auth:      %s\n", auth.Error)
	case auth.UserKeySet:
		fmt.Fprintln(stdout, "auth:      anonymous (SENDY_USER_KEY set)")
	default:
		fmt.Fprintln(stdout, "auth:      not signed in (run `sendy login`)")
	}

	if app.Installed {
		alignment := "mismatch"
		if app.VersionAligned {
			alignment = "aligned"
		}
		if app.Build != "" {
			fmt.Fprintf(stdout, "app:       %s (%s, build %s — %s)\n", app.Path, app.Version, app.Build, alignment)
		} else {
			fmt.Fprintf(stdout, "app:       %s (%s — %s)\n", app.Path, app.Version, alignment)
		}
	} else {
		fmt.Fprintln(stdout, "app:       not installed")
	}

	if !report.OK {
		return 1
	}
	return 0
}

func inspectAppBundle(cliVersion string) statusApp {
	candidates := appBundleCandidates()
	for _, bundlePath := range candidates {
		plistPath := filepath.Join(bundlePath, "Contents", "Info.plist")
		shortVer, buildVer, ok := readPlistVersions(plistPath)
		if !ok {
			continue
		}
		normApp := normalizeVersion(shortVer)
		return statusApp{
			Installed:      true,
			Path:           bundlePath,
			Version:        normApp,
			Build:          strings.TrimSpace(buildVer),
			VersionAligned: normApp != "" && normApp == normalizeVersion(cliVersion),
		}
	}
	return statusApp{Installed: false}
}

func appBundleCandidates() []string {
	if env := strings.TrimSpace(os.Getenv("SENDY_APP_BUNDLE")); env != "" {
		return []string{env}
	}
	candidates := []string{"/Applications/Sendy.app"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, "Applications", "Sendy.app"))
	}
	return candidates
}

// readPlistVersions reads CFBundleShortVersionString and CFBundleVersion from
// a macOS XML Info.plist (falling back to plutil on macOS for binary plists).
func readPlistVersions(plistPath string) (string, string, bool) {
	raw, err := os.ReadFile(plistPath)
	if err != nil {
		return "", "", false
	}
	if bytes.HasPrefix(raw, []byte("bplist")) && runtime.GOOS == "darwin" {
		converted, err := exec.Command("plutil", "-convert", "xml1", "-o", "-", plistPath).Output()
		if err != nil {
			return "", "", false
		}
		raw = converted
	}
	kv, err := parseXMLPlistStrings(raw)
	if err != nil {
		return "", "", false
	}
	shortVer := kv["CFBundleShortVersionString"]
	buildVer := kv["CFBundleVersion"]
	if shortVer == "" && buildVer == "" {
		return "", "", false
	}
	return shortVer, buildVer, true
}

func parseXMLPlistStrings(raw []byte) (map[string]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	result := map[string]string{}
	depth := 0
	var currentKey string

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "dict":
				depth++
			case "key":
				if depth == 1 {
					var k string
					if err := dec.DecodeElement(&k, &t); err == nil {
						currentKey = k
					}
				}
			case "string", "integer":
				if depth == 1 && currentKey != "" {
					var v string
					if err := dec.DecodeElement(&v, &t); err == nil {
						result[currentKey] = v
					}
					currentKey = ""
				}
			default:
				if depth == 1 && currentKey != "" && t.Name.Local != "plist" {
					currentKey = ""
				}
			}
		case xml.EndElement:
			if t.Name.Local == "dict" && depth > 0 {
				depth--
			}
		}
	}
	return result, nil
}
