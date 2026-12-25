package ahp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

type fakeMirror struct {
	mu   sync.Mutex
	msgs []string
}

func (f *fakeMirror) Send(_ context.Context, channel, text, senderNick string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.msgs = append(f.msgs, channel+"|"+senderNick+"|"+text)
	return nil
}

func (f *fakeMirror) all() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.msgs))
	copy(out, f.msgs)
	return out
}

type fakeAHPServer struct {
	srv        *httptest.Server
	version    string
	mu         sync.Mutex
	dispatched []map[string]any
	sendAction func(channel string, action map[string]any)
}

func newFakeAHPServer(t *testing.T, version string) *fakeAHPServer {
	t.Helper()
	f := &fakeAHPServer{version: version}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent-host/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token hub-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"enabled":          true,
			"endpoint":         "/agent-host/",
			"protocolVersions": []string{version},
		})
	})
	mux.HandleFunc("/agent-host/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "token hub-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")

		var writeMu sync.Mutex
		f.mu.Lock()
		f.sendAction = func(channel string, action map[string]any) {
			b, _ := json.Marshal(map[string]any{
				"jsonrpc": "2.0",
				"method":  "action",
				"params":  map[string]any{"channel": channel, "action": action},
			})
			writeMu.Lock()
			_ = conn.Write(context.Background(), websocket.MessageText, b)
			writeMu.Unlock()
		}
		f.mu.Unlock()

		for {
			_, raw, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var msg struct {
				ID     *int64         `json:"id"`
				Method string         `json:"method"`
				Params map[string]any `json:"params"`
			}
			if err := json.Unmarshal(raw, &msg); err != nil {
				continue
			}
			switch msg.Method {
			case "initialize":
				resp, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"protocolVersion": version},
				})
				writeMu.Lock()
				_ = conn.Write(r.Context(), websocket.MessageText, resp)
				writeMu.Unlock()
			case "listSessions":
				resp, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"items": []map[string]any{
							{"resource": "ahp-session://ws/alpha", "title": "Alpha Build", "modifiedAt": "2026-12-25T16:00:00Z"},
						},
					},
				})
				writeMu.Lock()
				_ = conn.Write(r.Context(), websocket.MessageText, resp)
				writeMu.Unlock()
			case "subscribe":
				resp, _ := json.Marshal(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result":  map[string]any{"subscribed": true},
				})
				writeMu.Lock()
				_ = conn.Write(r.Context(), websocket.MessageText, resp)
				writeMu.Unlock()
			case "dispatchAction":
				f.mu.Lock()
				f.dispatched = append(f.dispatched, msg.Params)
				f.mu.Unlock()
			}
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func TestAHPManagerAutoloadMirrorSteerAndGates(t *testing.T) {
	for _, ver := range []string{"0.9.0", "1.0.0"} {
		t.Run("ahp-"+ver, func(t *testing.T) {
			fake := newFakeAHPServer(t, ver)
			mirror := &fakeMirror{}
			mgr := NewManager(mirror, nil)
			u, _ := url.Parse(fake.srv.URL)
			mgr.AllowHost(u.Host)

			ctx := context.Background()
			view, err := mgr.AddHost(ctx, HostConfig{
				ID:             "hub-1",
				Name:           "Test Hub",
				HubURL:         fake.srv.URL,
				Token:          "hub-secret",
				DefaultChannel: "#fleet",
				Resolution:     "standard",
				AutoBind:       true,
			})
			if err != nil {
				t.Fatalf("AddHost: %v", err)
			}
			if view.ProtocolVersion != ver || view.SessionCount != 1 {
				t.Fatalf("unexpected host view: %+v", view)
			}

			sessions := mgr.ListSessions()
			if len(sessions) != 1 || !sessions[0].Subscribed || sessions[0].Channel != "#fleet" {
				t.Fatalf("expected 1 auto-bound session, got %+v", sessions)
			}
			sess := sessions[0]
			chatURI := DefaultChatURI(sess.Resource)

			// Emit assistant message and approval gate from the AHP host
			fake.sendAction(chatURI, map[string]any{"type": "chat/assistantMessage", "text": "Ready to deploy"})
			fake.sendAction(chatURI, map[string]any{
				"type":       "chat/toolCallConfirmationRequired",
				"turnId":     "turn-1",
				"toolCallId": "tc-1",
				"toolName":   "run_command",
				"summary":    "systemctl restart scuttlebot",
			})

			// Wait briefly for async WebSocket delivery
			deadline := time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if len(mgr.ListGates("pending")) == 1 {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			gates := mgr.ListGates("pending")
			if len(gates) != 1 {
				t.Fatalf("expected 1 pending gate, got %+v", gates)
			}

			// Decide gate via Manager
			decided, err := mgr.DecideGate(ctx, gates[0].ID, true, "operator-1", "")
			if err != nil {
				t.Fatalf("DecideGate: %v", err)
			}
			if decided.Status != "approved" {
				t.Fatalf("expected approved gate, got %+v", decided)
			}

			// Steer and cancel
			if err := mgr.SteerSession(ctx, sess.ID, "focus on tests"); err != nil {
				t.Fatalf("SteerSession: %v", err)
			}
			if err := mgr.CancelSession(ctx, sess.ID); err != nil {
				t.Fatalf("CancelSession: %v", err)
			}

			// Emit a second gate and verify single-authority auto-clear when turn errors
			fake.sendAction(chatURI, map[string]any{
				"type":       "chat/toolCallConfirmationRequired",
				"turnId":     "turn-2",
				"toolCallId": "tc-2",
				"toolName":   "write_file",
				"summary":    "edit config",
			})
			fake.sendAction(chatURI, map[string]any{
				"type":    "chat/turnError",
				"turnId":  "turn-2",
				"message": "provider timeout",
			})
			deadline = time.Now().Add(2 * time.Second)
			for time.Now().Before(deadline) {
				if len(mgr.ListGates("cleared")) == 1 {
					break
				}
				time.Sleep(15 * time.Millisecond)
			}
			if len(mgr.ListGates("pending")) != 0 || len(mgr.ListGates("cleared")) != 1 {
				t.Fatalf("expected pending=0 cleared=1, got %+v", mgr.ListGates(""))
			}

			// Verify room mirror received assistant message and gate notice
			joined := strings.Join(mirror.all(), "\n")
			if !strings.Contains(joined, "Ready to deploy") || !strings.Contains(joined, "[APPROVAL GATE") {
				t.Fatalf("mirror missing expected lines:\n%s", joined)
			}

			if err := mgr.RemoveHost("hub-1"); err != nil {
				t.Fatalf("RemoveHost: %v", err)
			}
		})
	}
}

func TestDiscoverHubTapRefusalAuth(t *testing.T) {
	fake := newFakeAHPServer(t, "1.0.0")
	u, _ := url.Parse(fake.srv.URL)
	allowed := map[string]string{strings.ToLower(u.Host): strings.ToLower(u.Host)}
	_, err := DiscoverHubTap(context.Background(), fake.srv.URL, "wrong-token", allowed, nil)
	var refusal *RefusalError
	if !errors.As(err, &refusal) || refusal.Reason != ReasonAuth {
		t.Fatalf("expected auth RefusalError, got %v", err)
	}
}

func TestValidateEndpointBlocksUnallowlistedAndMetadata(t *testing.T) {
	_, err := ValidateEndpoint("http://169.254.169.254/latest/meta-data", []string{"http", "https"}, map[string]string{"169.254.169.254": "169.254.169.254"})
	if err == nil {
		t.Fatal("expected metadata IP to be blocked")
	}
	_, err = ValidateEndpoint("https://evil.example.com/agent-host/", []string{"https"}, map[string]string{"hub.internal": "hub.internal"})
	var refusal *RefusalError
	if !errors.As(err, &refusal) || refusal.Reason != ReasonUnentitled {
		t.Fatalf("expected unentitled RefusalError for non-allowlisted host, got %v", err)
	}
}
