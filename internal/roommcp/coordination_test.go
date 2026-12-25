package roommcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/conflicthq/scuttlebot/internal/bots/bridge"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestCoordinationEndToEnd(t *testing.T) {
	store, err := OpenStore(filepath.Join(t.TempDir(), "rooms.sqlite"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()

	var mu sync.Mutex
	var posted []bridge.Message

	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/agents/register", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"registered": true})
	})
	mux.HandleFunc("POST /v1/channels/{channel}/presence", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	})
	mux.HandleFunc("GET /v1/channels/{channel}/messages", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": posted})
	})
	mux.HandleFunc("POST /v1/channels/{channel}/messages", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Nick string `json:"nick"`
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		msg := bridge.Message{
			Channel: "#" + r.PathValue("channel"),
			Nick:    body.Nick,
			Text:    body.Text,
			At:      time.Now().UTC(),
		}
		mu.Lock()
		posted = append(posted, msg)
		mu.Unlock()
		_ = store.Record(msg)
		_ = json.NewEncoder(w).Encode(map[string]any{"sent": true})
	})

	var srv *httptest.Server
	svc := &Service{
		Store: store,
		Resolve: func(*mcp.CallToolRequest) (Access, error) {
			return Access{
				Owner:   "test-owner",
				Backend: &HTTPBackend{URL: srv.URL, Token: "tok"},
			}, nil
		},
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return svc.Server()
	}, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux.Handle("/mcp", mcpHandler)

	srv = httptest.NewServer(mux)
	defer srv.Close()

	ctx := context.Background()
	remote, err := ConnectRemote(ctx, srv.URL, "tok")
	if err != nil {
		t.Fatalf("connect remote: %v", err)
	}
	defer remote.Close()

	// Two concurrent sessions join #dev
	s1, err := remote.Open(ctx, SessionInput{Session: "claude-api", Channel: "#dev"})
	if err != nil {
		t.Fatalf("open s1: %v", err)
	}
	s2, err := remote.Open(ctx, SessionInput{Session: "codex-ui", Channel: "#dev"})
	if err != nil {
		t.Fatalf("open s2: %v", err)
	}

	// 1. Create a task
	var task Task
	if err := remote.call(ctx, "create_task", CreateTaskInput{
		SessionInput: SessionInput{Session: s1.Session, Channel: "#dev"},
		Title:        "Build AHP connector",
		Description:  "Support 0.9.0 and 1.0.0",
	}, &task); err != nil {
		t.Fatalf("create_task: %v", err)
	}
	if task.ID == "" || task.Status != "open" {
		t.Fatalf("unexpected task: %+v", task)
	}

	// 2. Atomic claim: s2 claims it, s1 claiming the same task must fail
	var claimed Task
	if err := remote.call(ctx, "claim_task", ClaimTaskInput{
		SessionInput: SessionInput{Session: s2.Session, Channel: "#dev"},
		TaskID:       task.ID,
	}, &claimed); err != nil {
		t.Fatalf("claim_task s2: %v", err)
	}
	if claimed.Status != "claimed" || claimed.OwnerNick != s2.Nick {
		t.Fatalf("unexpected claimed task: %+v", claimed)
	}
	var doubleClaim Task
	if err := remote.call(ctx, "claim_task", ClaimTaskInput{
		SessionInput: SessionInput{Session: s1.Session, Channel: "#dev"},
		TaskID:       task.ID,
	}, &doubleClaim); err == nil {
		t.Fatalf("expected double-claim to fail, got %+v", doubleClaim)
	}

	// 3. Post artifact, raise & resolve blocker, handoff, complete task
	var art Artifact
	if err := remote.call(ctx, "post_artifact", PostArtifactInput{
		SessionInput: SessionInput{Session: s2.Session, Channel: "#dev"},
		Kind:         "diff",
		Title:        "AHP handshake patch",
		Content:      "+func Connect() {}",
	}, &art); err != nil {
		t.Fatalf("post_artifact: %v", err)
	}

	var blk Blocker
	if err := remote.call(ctx, "raise_blocker", RaiseBlockerInput{
		SessionInput: SessionInput{Session: s2.Session, Channel: "#dev"},
		TaskID:       task.ID,
		Summary:      "Need Hub tap URL",
	}, &blk); err != nil {
		t.Fatalf("raise_blocker: %v", err)
	}

	var resolved Blocker
	if err := remote.call(ctx, "resolve_blocker", ResolveBlockerInput{
		SessionInput: SessionInput{Session: s1.Session, Channel: "#dev"},
		BlockerID:    blk.ID,
		Resolution:   "Use /agent-host/status",
	}, &resolved); err != nil {
		t.Fatalf("resolve_blocker: %v", err)
	}
	if resolved.Status != "resolved" {
		t.Fatalf("expected resolved blocker, got %+v", resolved)
	}

	var hnd Handoff
	if err := remote.call(ctx, "handoff", HandoffInput{
		SessionInput: SessionInput{Session: s2.Session, Channel: "#dev"},
		To:           s1.Session,
		Summary:      "Handshake ready for review",
		Files:        []string{"internal/ahp/client.go"},
	}, &hnd); err != nil {
		t.Fatalf("handoff: %v", err)
	}

	// 4. Room briefing + FTS5 message search
	var briefing RoomBriefing
	if err := remote.call(ctx, "get_room_briefing", BriefingInput{
		SessionInput: SessionInput{Session: s1.Session, Channel: "#dev"},
	}, &briefing); err != nil {
		t.Fatalf("get_room_briefing: %v", err)
	}
	if len(briefing.ActiveTasks) != 1 || len(briefing.RecentHandoffs) != 1 || len(briefing.RecentArtifact) != 1 {
		t.Fatalf("unexpected briefing counts: tasks=%d handoffs=%d artifacts=%d",
			len(briefing.ActiveTasks), len(briefing.RecentHandoffs), len(briefing.RecentArtifact))
	}

	var searchRes struct {
		Matches []Message `json:"matches"`
	}
	if err := remote.call(ctx, "search_messages", SearchMessagesInput{
		SessionInput: SessionInput{Session: s1.Session, Channel: "#dev"},
		Query:        "Handshake ready",
	}, &searchRes); err != nil {
		t.Fatalf("search_messages: %v", err)
	}
	if len(searchRes.Matches) == 0 || !strings.Contains(searchRes.Matches[0].Text, "HANDOFF") {
		t.Fatalf("expected FTS5 match on handoff notice, got %+v", searchRes.Matches)
	}

	// 5. Complete task
	var done Task
	if err := remote.call(ctx, "complete_task", CompleteTaskInput{
		SessionInput: SessionInput{Session: s2.Session, Channel: "#dev"},
		TaskID:       task.ID,
		Summary:      "Shipped",
	}, &done); err != nil {
		t.Fatalf("complete_task: %v", err)
	}
	if done.Status != "done" {
		t.Fatalf("expected done, got %+v", done)
	}
}
