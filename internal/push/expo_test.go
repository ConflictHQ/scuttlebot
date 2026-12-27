package push

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type staticLister []Target

func (s staticLister) ListAllPushTargets() ([]Target, error) { return s, nil }

func TestDispatcherFiltersAndSendsExpoPush(t *testing.T) {
	var received []expoMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&received)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"data":[{"status":"ok"}]}`))
	}))
	defer srv.Close()

	d := NewDispatcher(staticLister{
		{ID: "d1", Platform: "ios", Token: "ExponentPushToken[ios-1]", Events: []string{"gate", "question"}},
		{ID: "d2", Platform: "android", Token: "ExponentPushToken[and-2]", Events: []string{"mention"}},
	}, nil)
	d.SetEndpoint(srv.URL)

	sent, err := d.Notify(context.Background(), Notification{
		Category: "question",
		Title:    "Agent Question in #dev",
		Body:     "Deploy to prod?",
		Data:     map[string]any{"type": "question", "id": "q-1"},
	})
	if err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if sent != 1 || len(received) != 1 {
		t.Fatalf("want 1 message sent, got sent=%d received=%d", sent, len(received))
	}
	if received[0].To != "ExponentPushToken[ios-1]" || received[0].ChannelID != "questions" {
		t.Fatalf("unexpected payload: %+v", received[0])
	}
}
