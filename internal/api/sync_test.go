package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/conflicthq/scuttlebot/internal/ahp"
	"github.com/conflicthq/scuttlebot/internal/auth"
	"github.com/conflicthq/scuttlebot/internal/roommcp"
)

func newSyncTestServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	apiKeys, err := auth.NewAPIKeyStore(filepath.Join(dir, "keys.json"))
	if err != nil {
		t.Fatalf("apikey store: %v", err)
	}
	tok, _, err := apiKeys.Create("admin", []auth.Scope{auth.ScopeAdmin}, time.Time{}, "")
	if err != nil {
		t.Fatalf("create key: %v", err)
	}
	roomStore, err := roommcp.OpenStore(filepath.Join(dir, "rooms.sqlite"))
	if err != nil {
		t.Fatalf("room store: %v", err)
	}
	t.Cleanup(func() { _ = roomStore.Close() })

	srv := New(nil, apiKeys, nil, nil, nil, nil, nil, nil, nil, "", false, false, nil)
	srv.SetRoomStore(roomStore)
	srv.SetAHPManager(ahp.NewManager(nil, nil))

	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close)
	return srv, ts, tok
}

func TestSyncStreamInboxDevicesAndIdempotency(t *testing.T) {
	srv, ts, tok := newSyncTestServer(t)

	// 1. Seed a task, blocker, and sync event
	if _, err := srv.roomStore.CreateTask("#dev", "Ship mobile sync", "", "", "claude-1"); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := srv.roomStore.RaiseBlocker("#dev", "claude-1", "", "Need APNs key"); err != nil {
		t.Fatalf("RaiseBlocker: %v", err)
	}
	srv.EmitSyncEvent("blocker.raised", "#dev", "claude-1", map[string]string{"summary": "Need APNs key"})

	// 2. Check /v1/inbox aggregates active tasks & open blockers
	req, _ := http.NewRequest("GET", ts.URL+"/v1/inbox", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/inbox: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("inbox status=%d", resp.StatusCode)
	}
	var inbox struct {
		OpenBlockers []roommcp.Blocker `json:"open_blockers"`
		ActiveTasks  []roommcp.Task    `json:"active_tasks"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&inbox); err != nil {
		t.Fatalf("decode inbox: %v", err)
	}
	if len(inbox.OpenBlockers) != 1 || len(inbox.ActiveTasks) != 1 {
		t.Fatalf("unexpected inbox: blockers=%d tasks=%d", len(inbox.OpenBlockers), len(inbox.ActiveTasks))
	}

	// 3. Check /v1/sync cursor replay
	req, _ = http.NewRequest("GET", ts.URL+"/v1/sync?since=0", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	syncResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /v1/sync: %v", err)
	}
	defer syncResp.Body.Close()
	var syncBody struct {
		Events     []roommcp.SyncEvent `json:"events"`
		NextCursor int64               `json:"next_cursor"`
	}
	if err := json.NewDecoder(syncResp.Body).Decode(&syncBody); err != nil {
		t.Fatalf("decode sync: %v", err)
	}
	if len(syncBody.Events) != 1 || syncBody.NextCursor != 1 {
		t.Fatalf("unexpected sync: %+v", syncBody)
	}

	// 4. Multiplexed WebSocket /v1/stream receives live published events
	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/v1/stream?since=1"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": []string{"Bearer " + tok}},
	})
	if err != nil {
		t.Fatalf("dial /v1/stream: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")

	go func() {
		time.Sleep(40 * time.Millisecond)
		srv.EmitSyncEvent("task.updated", "#dev", "codex-1", map[string]string{"status": "done"})
	}()

	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read /v1/stream: %v", err)
	}
	var gotEv roommcp.SyncEvent
	if err := json.Unmarshal(raw, &gotEv); err != nil {
		t.Fatalf("unmarshal event: %v", err)
	}
	if gotEv.Kind != "task.updated" || gotEv.Seq != 2 {
		t.Fatalf("unexpected streamed event: %+v", gotEv)
	}

	// 5. Device registration + idempotency replay + soft delete
	payload := `{"platform":"ios","token":"apns-tok-123","events":["gate","blocker"]}`
	req1, _ := http.NewRequest("POST", ts.URL+"/v1/devices", bytes.NewBufferString(payload))
	req1.Header.Set("Authorization", "Bearer "+tok)
	req1.Header.Set("Idempotency-Key", "idem-dev-1")
	r1, err := http.DefaultClient.Do(req1)
	if err != nil {
		t.Fatalf("POST /v1/devices #1: %v", err)
	}
	defer r1.Body.Close()
	if r1.StatusCode != http.StatusCreated {
		t.Fatalf("want 201, got %d", r1.StatusCode)
	}
	var dev1 roommcp.PushDevice
	_ = json.NewDecoder(r1.Body).Decode(&dev1)

	req2, _ := http.NewRequest("POST", ts.URL+"/v1/devices", bytes.NewBufferString(payload))
	req2.Header.Set("Authorization", "Bearer "+tok)
	req2.Header.Set("Idempotency-Key", "idem-dev-1")
	r2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatalf("POST /v1/devices #2: %v", err)
	}
	defer r2.Body.Close()
	if r2.Header.Get("X-Idempotency-Replayed") != "true" {
		t.Fatalf("expected X-Idempotency-Replayed=true, got %q", r2.Header.Get("X-Idempotency-Replayed"))
	}
	var dev2 roommcp.PushDevice
	_ = json.NewDecoder(r2.Body).Decode(&dev2)
	if dev1.ID != dev2.ID {
		t.Fatalf("idempotency mismatch: %s vs %s", dev1.ID, dev2.ID)
	}

	delReq, _ := http.NewRequest("DELETE", ts.URL+"/v1/devices/"+dev1.ID, nil)
	delReq.Header.Set("Authorization", "Bearer "+tok)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil {
		t.Fatalf("DELETE /v1/devices: %v", err)
	}
	delResp.Body.Close()
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete status=%d", delResp.StatusCode)
	}
}
