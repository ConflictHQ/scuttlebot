package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/conflicthq/scuttlebot/internal/roommcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestRunDoctorAllPass(t *testing.T) {
	store, err := roommcp.OpenStore(filepath.Join(t.TempDir(), "rooms.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	var srv *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "uptime": "1m", "agents": 3})
	})
	mux.HandleFunc("GET /v1/channels", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"channels": []string{"#general", "#ops"}})
	})
	svc := &roommcp.Service{
		Store: store,
		Resolve: func(*mcp.CallToolRequest) (roommcp.Access, error) {
			return roommcp.Access{
				Owner:   "test-owner",
				Backend: &roommcp.HTTPBackend{URL: srv.URL, Token: "test-tok"},
			}, nil
		},
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return svc.Server()
	}, &mcp.StreamableHTTPOptions{Stateless: true})
	mux.Handle("/mcp", mcpHandler)

	srv = httptest.NewServer(mux)
	defer srv.Close()

	report := runDoctor(context.Background(), srv.URL, "test-tok")
	if !report.OK {
		t.Fatalf("expected doctor OK, got %+v", report)
	}
	if len(report.Checks) != 3 {
		t.Fatalf("expected 3 checks, got %d", len(report.Checks))
	}
	for _, c := range report.Checks {
		if !c.OK {
			t.Errorf("check %s failed: %s", c.Name, c.Detail)
		}
	}
}

func TestRunDoctorUnauthorizedFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	report := runDoctor(context.Background(), srv.URL, "bad-tok")
	if report.OK {
		t.Fatalf("expected doctor failure on 401, got OK: %+v", report)
	}
}
