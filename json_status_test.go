package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeMockAppBundle(t *testing.T, shortVer, buildVer string) string {
	t.Helper()
	dir := t.TempDir()
	appDir := filepath.Join(dir, "Sendy.app")
	contentsDir := filepath.Join(appDir, "Contents")
	if err := os.MkdirAll(contentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleName</key>
	<string>Sendy</string>
	<key>CFBundleShortVersionString</key>
	<string>` + shortVer + `</string>
	<key>CFBundleVersion</key>
	<string>` + buildVer + `</string>
</dict>
</plist>
`
	if err := os.WriteFile(filepath.Join(contentsDir, "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return appDir
}

func TestCreateJSON(t *testing.T) {
	var gotBody CreateReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/api/pastes" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(404)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode body: %v", err)
		}
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(CreateResp{
			Slug:      "abc123",
			URL:       "https://sendy.md/abc123",
			Protected: gotBody.Password != "",
		})
	}))
	defer srv.Close()

	t.Setenv("SENDY_URL", srv.URL)
	t.Setenv("SENDY_SESSION_TOKEN", "test-session-token")

	var stdout, stderr bytes.Buffer
	code := run([]string{"create", "--json", "--no-copy"}, strings.NewReader("# hello\n"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}
	var resp CreateResp
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		t.Fatalf("stdout is not valid JSON: %v (raw=%q)", err, stdout.String())
	}
	if resp.Slug != "abc123" || resp.URL != "https://sendy.md/abc123" || resp.Protected {
		t.Fatalf("unexpected create response: %+v", resp)
	}
	if strings.Contains(stdout.String(), "copied to clipboard") {
		t.Fatalf("JSON stdout polluted with clipboard note: %q", stdout.String())
	}
}

func TestListJSON(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/pastes" {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(ListResp{
			Pastes: []ListItem{
				{Slug: "s1", Preview: "deploy incident notes", CreatedAt: now, Protected: false},
				{Slug: "s2", Preview: "other content", CreatedAt: now, Protected: true},
			},
			Total: 2,
		})
	}))
	defer srv.Close()

	t.Setenv("SENDY_URL", srv.URL)
	t.Setenv("SENDY_SESSION_TOKEN", "test-session-token")

	var stdout, stderr bytes.Buffer
	code := run([]string{"list", "--search", "incident", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}
	var out struct {
		Pastes   []ListItem `json:"pastes"`
		Total    int        `json:"total"`
		Filtered int        `json:"filtered"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v (%q)", err, stdout.String())
	}
	if out.Total != 2 || out.Filtered != 1 || len(out.Pastes) != 1 || out.Pastes[0].Slug != "s1" {
		t.Fatalf("unexpected list JSON: %+v", out)
	}

	// Empty filter match must serialize pastes as [] not null.
	stdout.Reset()
	code = run([]string{"list", "--search", "nomatch", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d", code)
	}
	if !strings.Contains(stdout.String(), `"pastes": []`) {
		t.Fatalf("expected empty JSON array for pastes, got %q", stdout.String())
	}
}

func TestViewJSONAndHeaderOnlyPassword(t *testing.T) {
	now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
	var gotHeader, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHeader = r.Header.Get("X-Paste-Password")
		gotQuery = r.URL.RawQuery
		_ = json.NewEncoder(w).Encode(PasteResp{
			Content:   "secret markdown",
			CreatedAt: now,
			Protected: true,
		})
	}))
	defer srv.Close()

	t.Setenv("SENDY_URL", srv.URL)
	t.Setenv("SENDY_SESSION_TOKEN", "test-session-token")

	var stdout, stderr bytes.Buffer
	// Pass flags AFTER slug to prove flag reordering works.
	code := run([]string{"view", "xyz999", "--password", "s3cr3t", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}
	if gotHeader != "s3cr3t" {
		t.Fatalf("expected X-Paste-Password header, got %q", gotHeader)
	}
	if gotQuery != "" {
		t.Fatalf("password must never be sent in query string, got %q", gotQuery)
	}
	var out struct {
		Slug      string `json:"slug"`
		Content   string `json:"content"`
		Protected bool   `json:"protected"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v (%q)", err, stdout.String())
	}
	if out.Slug != "xyz999" || out.Content != "secret markdown" || !out.Protected {
		t.Fatalf("unexpected view JSON: %+v", out)
	}
}

func TestWhoamiJSONNeverLeaksToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/auth/get-session" {
			w.WriteHeader(404)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"user": map[string]string{
				"id":    "u_123",
				"email": "alice@example.com",
				"name":  "Alice",
			},
		})
	}))
	defer srv.Close()

	secretToken := "super-secret-session-token-do-not-print"
	t.Setenv("SENDY_URL", srv.URL)
	t.Setenv("SENDY_SESSION_TOKEN", secretToken)

	var stdout, stderr bytes.Buffer
	code := run([]string{"whoami", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}
	if strings.Contains(stdout.String(), secretToken) || strings.Contains(stderr.String(), secretToken) {
		t.Fatal("session token leaked in output")
	}
	var report whoamiReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v (%q)", err, stdout.String())
	}
	if !report.Authenticated || report.User == nil || report.User.Email != "alice@example.com" {
		t.Fatalf("unexpected whoami JSON: %+v", report)
	}
}

func TestStatusJSONAlignmentAndHealth(t *testing.T) {
	oldVersion := version
	version = "1.0.38"
	t.Cleanup(func() { version = oldVersion })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/health":
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
		case "/api/auth/get-session":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"user": map[string]string{"id": "u1", "email": "dev@achronon.dev"},
			})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	appDir := writeMockAppBundle(t, "1.0.38", "2026122801")
	t.Setenv("SENDY_URL", srv.URL)
	t.Setenv("SENDY_SESSION_TOKEN", "tok-123")
	t.Setenv("SENDY_APP_BUNDLE", appDir)

	var stdout, stderr bytes.Buffer
	code := run([]string{"status", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}
	var report statusReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v (%q)", err, stdout.String())
	}
	if !report.OK || !report.Health.OK || report.Health.HTTPStatus != 200 {
		t.Fatalf("expected healthy status, got %+v", report)
	}
	if !report.Auth.Authenticated || report.Auth.UserEmail != "dev@achronon.dev" {
		t.Fatalf("expected authenticated user, got %+v", report.Auth)
	}
	if !report.App.Installed || report.App.Version != "1.0.38" || !report.App.VersionAligned {
		t.Fatalf("expected aligned app version, got %+v", report.App)
	}

	// Mismatched app version must set version_aligned=false.
	mismatchDir := writeMockAppBundle(t, "1.0.37", "99")
	t.Setenv("SENDY_APP_BUNDLE", mismatchDir)
	stdout.Reset()
	code = run([]string{"status", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d", code)
	}
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if !report.App.Installed || report.App.VersionAligned {
		t.Fatalf("expected version_aligned=false for 1.0.37 vs 1.0.38, got %+v", report.App)
	}
}

func TestStatusUnhealthyExitsNonZero(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(503)
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "error", "error": "db down"})
	}))
	defer srv.Close()

	t.Setenv("SENDY_URL", srv.URL)
	t.Setenv("SENDY_SESSION_TOKEN", "")
	t.Setenv("SENDY_APP_BUNDLE", filepath.Join(t.TempDir(), "Missing.app"))

	var stdout, stderr bytes.Buffer
	code := run([]string{"status", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected non-zero exit when health is 503")
	}
	var report statusReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if report.OK || report.Health.OK || report.Health.HTTPStatus != 503 {
		t.Fatalf("unexpected unhealthy report: %+v", report)
	}
}

func TestStatusHTMLHealthFailsClosed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html><body><h1>Sign In</h1></body></html>"))
	}))
	defer srv.Close()

	t.Setenv("SENDY_URL", srv.URL)
	t.Setenv("SENDY_SESSION_TOKEN", "")
	t.Setenv("SENDY_APP_BUNDLE", filepath.Join(t.TempDir(), "Missing.app"))

	var stdout, stderr bytes.Buffer
	code := run([]string{"status", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected non-zero exit for HTTP 200 HTML health response, stdout=%q", stdout.String())
	}
	var report statusReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v (%q)", err, stdout.String())
	}
	if report.OK || report.Health.OK {
		t.Fatalf("expected ok=false for HTML health response, got %+v", report)
	}
	if report.Health.HTTPStatus != http.StatusOK {
		t.Fatalf("expected http_status=200, got %d", report.Health.HTTPStatus)
	}
	if report.Health.Error == "" {
		t.Fatalf("expected non-empty health error for HTML response, got %+v", report.Health)
	}

	// Human-readable output must also fail closed with non-zero exit.
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"status"}, strings.NewReader(""), &stdout, &stderr)
	if code == 0 {
		t.Fatalf("expected non-zero exit in text mode for HTML health response, stdout=%q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "unhealthy") {
		t.Fatalf("expected unhealthy status line, got %q", stdout.String())
	}
}

func TestStatusEmptyOrUnexpectedHealthJSONFailsClosed(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{name: "empty object", body: `{}`},
		{name: "degraded status", body: `{"status":"degraded"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			t.Setenv("SENDY_URL", srv.URL)
			t.Setenv("SENDY_SESSION_TOKEN", "")
			t.Setenv("SENDY_APP_BUNDLE", filepath.Join(t.TempDir(), "Missing.app"))

			var stdout, stderr bytes.Buffer
			code := run([]string{"status", "--json"}, strings.NewReader(""), &stdout, &stderr)
			if code == 0 {
				t.Fatalf("expected non-zero exit for %s, stdout=%q", tc.name, stdout.String())
			}
			var report statusReport
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
				t.Fatalf("invalid JSON: %v (%q)", err, stdout.String())
			}
			if report.OK || report.Health.OK {
				t.Fatalf("expected ok=false for %s, got %+v", tc.name, report)
			}
			if report.Health.Error == "" || report.Health.Error == "OK" {
				t.Fatalf("expected descriptive error for %s, got %q", tc.name, report.Health.Error)
			}
		})
	}
}

func TestVersionJSON(t *testing.T) {
	oldVersion := version
	version = "v1.2.3"
	t.Cleanup(func() { version = oldVersion })

	var stdout, stderr bytes.Buffer
	code := run([]string{"version", "--json"}, strings.NewReader(""), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d", code)
	}
	var out map[string]string
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("invalid JSON: %v (%q)", err, stdout.String())
	}
	if out["version"] != "1.2.3" {
		t.Fatalf("expected version 1.2.3, got %q", out["version"])
	}
}
