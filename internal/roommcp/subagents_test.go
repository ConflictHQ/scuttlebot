package roommcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSubagentLineageAndReporting(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "rooms.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/agents/register", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"registered": true})
	})
	mux.HandleFunc("POST /v1/channels/{channel}/presence", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /v1/channels/{channel}/messages", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": []any{}})
	})
	mux.HandleFunc("POST /v1/channels/{channel}/messages", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"sent": true})
	})

	var srv *httptest.Server
	svc := &Service{
		Store: store,
		Resolve: func(*mcp.CallToolRequest) (Access, error) {
			return Access{Owner: "owner-1", Backend: &HTTPBackend{URL: srv.URL, Token: "tok"}}, nil
		},
	}
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return svc.Server()
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true}))
	srv = httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	remote, err := ConnectRemote(ctx, srv.URL, "tok")
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer remote.Close()

	// 1. Parent session joins #dev
	if _, err := remote.Open(ctx, SessionInput{Session: "claude-main", Channel: "#dev", Role: "lead"}); err != nil {
		t.Fatalf("open parent: %v", err)
	}
	// 2. MCP-connected subagent joins with parent_session
	if _, err := remote.Open(ctx, SessionInput{Session: "claude-researcher-1", Channel: "#dev", ParentSession: "claude-main", Role: "researcher"}); err != nil {
		t.Fatalf("open child: %v", err)
	}
	// 3. Parent reports an isolated/sandboxed subagent via report_subagent
	var run SubagentRun
	if err := remote.call(ctx, "report_subagent", ReportSubagentInput{
		SessionInput: SessionInput{Session: "claude-main", Channel: "#dev"},
		SubagentName: "sandbox-tester",
		Role:         "tester",
		Runtime:      "claude",
		Status:       "completed",
		Summary:      "All 42 unit tests passed",
	}, &run); err != nil {
		t.Fatalf("report_subagent: %v", err)
	}
	if run.Status != "completed" || run.ParentSession != "claude-main" {
		t.Fatalf("unexpected run: %+v", run)
	}

	// 4. list_subagents returns both child runs under claude-main
	var listed struct {
		Subagents []SubagentRun `json:"subagents"`
	}
	if err := remote.call(ctx, "list_subagents", ListSubagentsInput{
		SessionInput:  SessionInput{Session: "claude-main", Channel: "#dev"},
		ParentSession: "claude-main",
	}, &listed); err != nil {
		t.Fatalf("list_subagents: %v", err)
	}
	if len(listed.Subagents) != 2 {
		t.Fatalf("want 2 subagents under claude-main, got %d: %+v", len(listed.Subagents), listed.Subagents)
	}
}
