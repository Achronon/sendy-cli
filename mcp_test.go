package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestMCPToolNamesMatchRegex(t *testing.T) {
	re := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	tools := mcpTools()
	if len(tools) != 3 {
		t.Fatalf("expected 3 MCP tools, got %d", len(tools))
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		if !re.MatchString(tool.Name) {
			t.Errorf("tool name %q fails regex %s", tool.Name, re.String())
		}
		seen[tool.Name] = true
	}
	for _, want := range []string{"sendy_create_paste", "sendy_get_paste", "sendy_list_pastes"} {
		if !seen[want] {
			t.Errorf("missing expected tool %q", want)
		}
	}
}

func TestMCPConfigSnippetsNeverLeakTokens(t *testing.T) {
	secret := "ultra-secret-token-xyz"
	t.Setenv("SENDY_SESSION_TOKEN", secret)

	for _, target := range []string{"claude", "codex", "antigravity"} {
		var stdout, stderr bytes.Buffer
		code := run([]string{"mcp", "--config", target}, strings.NewReader(""), &stdout, &stderr)
		if code != 0 {
			t.Fatalf("mcp --config %s failed: code=%d stderr=%q", target, code, stderr.String())
		}
		out := stdout.String()
		if strings.Contains(out, secret) || strings.Contains(stderr.String(), secret) {
			t.Fatalf("mcp --config %s leaked session token", target)
		}
		if !strings.Contains(out, "sendy") || !strings.Contains(out, "mcp") {
			t.Fatalf("mcp --config %s missing command/args: %q", target, out)
		}
		if target == "claude" || target == "antigravity" {
			var parsed map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
				t.Fatalf("mcp --config %s did not emit valid JSON: %v (%q)", target, err, out)
			}
		}
	}

	var stdout, stderr bytes.Buffer
	code := run([]string{"mcp", "--config", "unknown"}, strings.NewReader(""), &stdout, &stderr)
	if code == 0 {
		t.Fatal("expected non-zero exit for unknown --config target")
	}
}

func TestMCPStdioRoundTripAndPrivacy(t *testing.T) {
	now := time.Date(2026, 12, 28, 15, 30, 0, 0, time.UTC)
	const (
		sessionSecret = "mcp-secret-session-token"
		pastePassword = "mcp-paste-password-42"
	)

	var gotGetHeader, gotGetQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/pastes":
			var req CreateReq
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(CreateResp{
				Slug:      "new123",
				URL:       "https://sendy.md/new123",
				Protected: req.Password != "",
			})
		case r.Method == "GET" && r.URL.Path == "/api/pastes/priv99":
			gotGetHeader = r.Header.Get("X-Paste-Password")
			gotGetQuery = r.URL.RawQuery
			_ = json.NewEncoder(w).Encode(PasteResp{
				Content:   "# Protected body",
				CreatedAt: now,
				Protected: true,
			})
		case r.Method == "GET" && r.URL.Path == "/api/pastes":
			_ = json.NewEncoder(w).Encode(ListResp{
				Pastes: []ListItem{
					{Slug: "p1", Preview: "alpha notes", CreatedAt: now, Protected: false},
					{Slug: "p2", Preview: "beta logs", CreatedAt: now, Protected: false},
				},
				Total: 2,
			})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()

	t.Setenv("SENDY_URL", srv.URL)
	t.Setenv("SENDY_SESSION_TOKEN", sessionSecret)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"sendy_create_paste","arguments":{"content":"   "}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"sendy_create_paste","arguments":{"content":"# hello","password":"` + pastePassword + `"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"sendy_get_paste","arguments":{"slug":"priv99","password":"` + pastePassword + `"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"sendy_list_pastes","arguments":{"search":"alpha"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"ping"}`,
	}, "\n") + "\n"

	var stdout, stderr bytes.Buffer
	code := run([]string{"mcp"}, strings.NewReader(input), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", code, stderr.String())
	}

	// Ensure neither password nor session token appears in stdout or stderr.
	if strings.Contains(stdout.String(), pastePassword) || strings.Contains(stderr.String(), pastePassword) {
		t.Fatal("paste password leaked in MCP stdout/stderr")
	}
	if strings.Contains(stdout.String(), sessionSecret) || strings.Contains(stderr.String(), sessionSecret) {
		t.Fatal("session token leaked in MCP stdout/stderr")
	}
	if gotGetHeader != pastePassword {
		t.Fatalf("expected X-Paste-Password header %q, got %q", pastePassword, gotGetHeader)
	}
	if gotGetQuery != "" {
		t.Fatalf("password must never be passed in query string, got %q", gotGetQuery)
	}

	lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
	// 8 input lines minus 1 notification = 7 JSON-RPC responses.
	if len(lines) != 7 {
		t.Fatalf("expected 7 JSON-RPC responses, got %d:\n%s", len(lines), stdout.String())
	}

	// 1. initialize
	var r1 struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatal(err)
	}
	if r1.Result.ProtocolVersion != mcpProtocolVersion || r1.Result.ServerInfo.Name != "sendy" {
		t.Fatalf("unexpected initialize result: %s", lines[0])
	}

	// 2. tools/list
	var r2 struct {
		Result struct {
			Tools []mcpTool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	if len(r2.Result.Tools) != 3 {
		t.Fatalf("expected 3 tools, got %d", len(r2.Result.Tools))
	}
	for _, tool := range r2.Result.Tools {
		if !re.MatchString(tool.Name) {
			t.Fatalf("invalid tool name %q", tool.Name)
		}
	}

	// 3. empty-content rejection (fail-closed)
	var r3 struct {
		Result mcpToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &r3); err != nil {
		t.Fatal(err)
	}
	if !r3.Result.IsError || len(r3.Result.Content) == 0 || !strings.Contains(r3.Result.Content[0].Text, "empty") {
		t.Fatalf("expected fail-closed empty content error, got %s", lines[2])
	}

	// 4. create paste
	var r4 struct {
		Result mcpToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &r4); err != nil {
		t.Fatal(err)
	}
	if r4.Result.IsError || !strings.Contains(r4.Result.Content[0].Text, `"slug":"new123"`) {
		t.Fatalf("unexpected create result: %s", lines[3])
	}

	// 5. get paste
	var r5 struct {
		Result mcpToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[4]), &r5); err != nil {
		t.Fatal(err)
	}
	if r5.Result.IsError || !strings.Contains(r5.Result.Content[0].Text, "# Protected body") {
		t.Fatalf("unexpected get result: %s", lines[4])
	}

	// 6. list pastes with search filter
	var r6 struct {
		Result mcpToolResult `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[5]), &r6); err != nil {
		t.Fatal(err)
	}
	if r6.Result.IsError || !strings.Contains(r6.Result.Content[0].Text, `"filtered":1`) {
		t.Fatalf("unexpected list result: %s", lines[5])
	}
}
