package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
)

const mcpProtocolVersion = "2025-06-18"

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type mcpTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type mcpTextContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type mcpToolResult struct {
	Content []mcpTextContent `json:"content"`
	IsError bool             `json:"isError,omitempty"`
}

func cmdMCP(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configTarget := fs.String("config", "", "Print client config snippet for claude, codex, or antigravity")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *configTarget != "" {
		snippet, err := mcpConfigSnippet(*configTarget)
		if err != nil {
			fmt.Fprintln(stderr, "error:", err)
			return 2
		}
		fmt.Fprintln(stdout, snippet)
		return 0
	}

	client, err := newClient()
	if err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}

	if err := serveMCP(client, stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "error:", err)
		return 1
	}
	return 0
}

func mcpConfigSnippet(target string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(target)) {
	case "claude", "antigravity":
		return `{
  "mcpServers": {
    "sendy": {
      "command": "sendy",
      "args": ["mcp"]
    }
  }
}`, nil
	case "codex":
		return `[mcp_servers.sendy]
command = "sendy"
args = ["mcp"]`, nil
	default:
		return "", fmt.Errorf("unknown --config target %q (expected: claude, codex, antigravity)", target)
	}
}

func mcpTools() []mcpTool {
	return []mcpTool{
		{
			Name:        "sendy_create_paste",
			Description: "Create a cleaned Markdown paste on sendy.md and return its slug and shareable URL.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"content": map[string]any{
						"type":        "string",
						"description": "Raw text or Markdown content to clean and publish.",
					},
					"password": map[string]any{
						"type":        "string",
						"description": "Optional password to protect the paste.",
					},
					"user_key": map[string]any{
						"type":        "string",
						"description": "Optional anonymous user_key override when not signed in.",
					},
				},
				"required":             []string{"content"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "sendy_get_paste",
			Description: "Retrieve a paste's Markdown content by slug.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"slug": map[string]any{
						"type":        "string",
						"description": "The paste slug to retrieve.",
					},
					"password": map[string]any{
						"type":        "string",
						"description": "Optional password sent via X-Paste-Password header for protected pastes.",
					},
				},
				"required":             []string{"slug"},
				"additionalProperties": false,
			},
		},
		{
			Name:        "sendy_list_pastes",
			Description: "List recent pastes for the authenticated Sendy account or configured user_key.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of pastes to return (default 20).",
					},
					"offset": map[string]any{
						"type":        "integer",
						"description": "Pagination offset (default 0).",
					},
					"search": map[string]any{
						"type":        "string",
						"description": "Optional case-insensitive substring filter over paste content.",
					},
					"user_key": map[string]any{
						"type":        "string",
						"description": "Optional anonymous user_key override when not signed in.",
					},
				},
				"additionalProperties": false,
			},
		},
	}
}

func serveMCP(client *Client, stdin io.Reader, stdout io.Writer) error {
	scanner := bufio.NewScanner(stdin)
	// Support pastes up to 10 MiB over stdio.
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}

		// JSON-RPC notifications omit `id` and expect no reply.
		if len(req.ID) == 0 {
			continue
		}

		resp := handleMCPRequest(client, req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func handleMCPRequest(client *Client, req rpcRequest) rpcResponse {
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{
						"listChanged": false,
					},
				},
				"serverInfo": map[string]any{
					"name":    "sendy",
					"version": normalizeVersion(version),
				},
			},
		}
	case "ping":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": mcpTools(),
			},
		}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid tools/call params"},
			}
		}
		result, rpcErr := dispatchMCPTool(client, params.Name, params.Arguments)
		if rpcErr != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   rpcErr,
			}
		}
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  result,
		}
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found"},
		}
	}
}

func dispatchMCPTool(client *Client, name string, rawArgs json.RawMessage) (*mcpToolResult, *rpcError) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}

	switch name {
	case "sendy_create_paste":
		var args struct {
			Content  string `json:"content"`
			Password string `json:"password"`
			UserKey  string `json:"user_key"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments for sendy_create_paste"}
		}
		if strings.TrimSpace(args.Content) == "" {
			return mcpErrorResult("content must not be empty"), nil
		}
		resp, err := client.Create(CreateReq{
			Content:  args.Content,
			Password: args.Password,
			UserKey:  args.UserKey,
		})
		if err != nil {
			return mcpErrorResult(err.Error()), nil
		}
		return mcpJSONResult(resp), nil

	case "sendy_get_paste":
		var args struct {
			Slug     string `json:"slug"`
			Password string `json:"password"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments for sendy_get_paste"}
		}
		slug := strings.TrimSpace(args.Slug)
		if slug == "" {
			return mcpErrorResult("slug must not be empty"), nil
		}
		resp, err := client.Fetch(slug, args.Password)
		if err != nil {
			return mcpErrorResult(err.Error()), nil
		}
		return mcpJSONResult(map[string]any{
			"slug":       slug,
			"content":    resp.Content,
			"created_at": resp.CreatedAt,
			"protected":  resp.Protected,
		}), nil

	case "sendy_list_pastes":
		var args struct {
			Limit   int    `json:"limit"`
			Offset  int    `json:"offset"`
			Search  string `json:"search"`
			UserKey string `json:"user_key"`
		}
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid arguments for sendy_list_pastes"}
		}
		limit := args.Limit
		if limit <= 0 {
			limit = 20
		}
		offset := args.Offset
		if offset < 0 {
			offset = 0
		}
		callClient := *client
		if args.UserKey != "" {
			callClient.userKey = args.UserKey
		}
		resp, err := callClient.List(limit, offset, args.Search != "")
		if err != nil {
			return mcpErrorResult(err.Error()), nil
		}
		pastes := resp.Pastes
		if args.Search != "" {
			pastes = filterPastes(pastes, args.Search)
		}
		if pastes == nil {
			pastes = []ListItem{}
		}
		return mcpJSONResult(map[string]any{
			"pastes":   pastes,
			"total":    resp.Total,
			"filtered": len(pastes),
		}), nil

	default:
		return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool: %s", name)}
	}
}

func mcpJSONResult(v any) *mcpToolResult {
	raw, err := json.Marshal(v)
	if err != nil {
		return mcpErrorResult(err.Error())
	}
	return &mcpToolResult{
		Content: []mcpTextContent{{Type: "text", Text: string(raw)}},
	}
}

func mcpErrorResult(msg string) *mcpToolResult {
	return &mcpToolResult{
		Content: []mcpTextContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}
