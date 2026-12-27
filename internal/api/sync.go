package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/conflicthq/scuttlebot/internal/ahp"
	"github.com/conflicthq/scuttlebot/internal/auth"
	"github.com/conflicthq/scuttlebot/internal/push"
	"github.com/conflicthq/scuttlebot/internal/roommcp"
)

// eventBus fans out persisted SyncEvents to all connected /v1/stream WebSocket clients.
type eventBus struct {
	mu   sync.RWMutex
	subs map[chan roommcp.SyncEvent]struct{}
}

func newEventBus() *eventBus {
	return &eventBus{subs: make(map[chan roommcp.SyncEvent]struct{})}
}

func (b *eventBus) subscribe() (chan roommcp.SyncEvent, func()) {
	ch := make(chan roommcp.SyncEvent, 64)
	b.mu.Lock()
	b.subs[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		b.mu.Lock()
		delete(b.subs, ch)
		b.mu.Unlock()
	}
}

func (b *eventBus) publish(ev roommcp.SyncEvent) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	for ch := range b.subs {
		select {
		case ch <- ev:
		default:
			// Slow consumer drops live frame and catches up via /v1/sync?since=.
		}
	}
}

// EmitSyncEvent persists a monotonic SyncEvent and fans it out to live /v1/stream subscribers.
func (s *Server) EmitSyncEvent(kind, channel, actor string, payload any) {
	if s.roomStore == nil {
		return
	}
	ev, err := s.roomStore.AppendEvent(kind, channel, actor, payload)
	if err != nil {
		return
	}
	if s.events != nil {
		s.events.publish(ev)
	}
}

// handleSync returns monotonic events strictly after ?since=<seq> for mobile/web catch-up.
func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "sync store not enabled")
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, nextCursor, more, err := s.roomStore.SyncEvents(since, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"events":      events,
		"next_cursor": nextCursor,
		"more":        more,
	})
}

// handleStream serves a multiplexed WebSocket stream of SyncEvents with optional
// initial catch-up via ?since=<seq>. Authenticates via standard Authorization header
// or Sec-WebSocket-Protocol bearer subprotocol (avoiding ?token= query leaks).
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil || s.events == nil {
		writeError(w, http.StatusServiceUnavailable, "sync stream not enabled")
		return
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: false,
	})
	if err != nil {
		return
	}
	defer conn.Close(websocket.StatusNormalClosure, "stream closed")

	sub, unsub := s.events.subscribe()
	defer unsub()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Drain client frames so close/ping frames are handled properly.
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				return
			}
		}
	}()

	// Replay missed events if since > 0 (or initial snapshot cursor).
	var lastSent int64 = since
	if since > 0 {
		missed, nextCursor, _, err := s.roomStore.SyncEvents(since, 200)
		if err == nil {
			for _, ev := range missed {
				data, _ := json.Marshal(ev)
				if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
					return
				}
			}
			lastSent = nextCursor
		}
	}

	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()

	for {
		select {
		case ev := <-sub:
			if ev.Seq <= lastSent {
				continue
			}
			data, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
				return
			}
			lastSent = ev.Seq
		case <-ping.C:
			if err := conn.Ping(ctx); err != nil {
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

// handleInbox returns the server-curated human attention feed for Web Mission Control and Mobile.
func (s *Server) handleInbox(w http.ResponseWriter, r *http.Request) {
	pendingGates := []ahp.Gate{}
	ahpSessions := []ahp.ManagedSession{}
	if s.ahpMgr != nil {
		pendingGates = s.ahpMgr.ListGates("pending")
		ahpSessions = s.ahpMgr.ListSessions()
	}
	openBlockers := []roommcp.Blocker{}
	openQuestions := []roommcp.Question{}
	activeTasks := []roommcp.Task{}
	subagents := []roommcp.SubagentRun{}
	var latestSeq int64
	if s.roomStore != nil {
		if b, err := s.roomStore.ListAllOpenBlockers(50); err == nil {
			openBlockers = b
		}
		if q, err := s.roomStore.ListQuestions("", "open", 50); err == nil {
			openQuestions = q
		}
		if t, err := s.roomStore.ListAllActiveTasks(50); err == nil {
			activeTasks = t
		}
		if sub, err := s.roomStore.ListAllActiveSubagents(50); err == nil {
			subagents = sub
		}
		if _, seq, _, err := s.roomStore.SyncEvents(0, 1); err == nil {
			latestSeq = seq
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pending_gates":  pendingGates,
		"open_blockers":  openBlockers,
		"open_questions": openQuestions,
		"active_tasks":   activeTasks,
		"ahp_sessions":   ahpSessions,
		"subagents":      subagents,
		"latest_seq":     latestSeq,
	})
}

func (s *Server) callerOwner(r *http.Request) string {
	if key := s.apiKeys.Lookup(bearerToken(r)); key != nil && key.ID != "" {
		return key.ID
	}
	return "admin"
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "device store not enabled")
		return
	}
	devs, err := s.roomStore.ListDevices(s.callerOwner(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": devs})
}

func (s *Server) handleRegisterDevice(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "device store not enabled")
		return
	}
	var body struct {
		Platform string   `json:"platform"`
		Token    string   `json:"token"`
		Events   []string `json:"events"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	dev, err := s.roomStore.RegisterDevice(s.callerOwner(r), body.Platform, body.Token, body.Events)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, dev)
}

func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "device store not enabled")
		return
	}
	if err := s.roomStore.DeleteDevice(s.callerOwner(r), r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"deleted": true})
}

func (s *Server) handleListQuestions(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "question store not enabled")
		return
	}
	ch := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("channel")))
	if ch != "" && !strings.HasPrefix(ch, "#") {
		ch = "#" + ch
	}
	qs, err := s.roomStore.ListQuestions(ch, r.URL.Query().Get("status"), 50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"questions": qs})
}

func (s *Server) handleAnswerQuestion(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "question store not enabled")
		return
	}
	var body struct {
		Answer string `json:"answer"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Answer) == "" {
		writeError(w, http.StatusBadRequest, "answer is required")
		return
	}
	actor := s.callerOwner(r)
	q, err := s.roomStore.AnswerQuestion(r.PathValue("id"), body.Answer, actor)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.bridge != nil && q.Channel != "" {
		_ = s.bridge.Send(r.Context(), q.Channel, "@"+q.Nick+": [ANSWER "+q.ID+"] "+q.Answer, actor)
	}
	s.EmitSyncEvent("question.answered", q.Channel, actor, q)
	writeJSON(w, http.StatusOK, q)
}

func (s *Server) handleTestPush(w http.ResponseWriter, r *http.Request) {
	if s.pusher == nil {
		writeError(w, http.StatusServiceUnavailable, "push dispatcher not enabled")
		return
	}
	sent, err := s.pusher.Notify(r.Context(), push.Notification{
		Category:  "test",
		Title:     "Scuttlebot Push Connected",
		Body:      "Alerts, AHP approval gates, and agent questions are live on this device.",
		ChannelID: "approvals",
		Data:      map[string]any{"type": "test"},
	})
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sent": sent})
}

func (s *Server) handleCreateChannelQuestion(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "question store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	var body struct {
		Prompt  string   `json:"prompt"`
		Options []string `json:"options"`
		Urgency string   `json:"urgency"`
		Nick    string   `json:"nick"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Prompt) == "" {
		writeError(w, http.StatusBadRequest, "prompt is required")
		return
	}
	nick := strings.TrimSpace(body.Nick)
	if nick == "" {
		nick = s.callerOwner(r)
	}
	q, err := s.roomStore.CreateQuestion(ch, nick, body.Prompt, body.Options, body.Urgency)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if s.bridge != nil {
		notice := "[QUESTION " + q.ID + "][" + q.Urgency + "] " + q.Prompt
		if len(q.Options) > 0 {
			notice += " | options: " + strings.Join(q.Options, " / ")
		}
		_ = s.bridge.Send(r.Context(), ch, notice, nick)
	}
	s.EmitSyncEvent("question.created", ch, nick, q)
	if s.pusher != nil {
		s.pusher.NotifyAsync(push.Notification{
			Category:  "question",
			Title:     "Question in " + ch + " (" + q.Urgency + ")",
			Body:      q.Prompt,
			ChannelID: "questions",
			Data:      map[string]any{"type": "question", "id": q.ID, "channel": ch},
		})
	}
	writeJSON(w, http.StatusCreated, q)
}

func (s *Server) handleCreateChannelBlocker(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	var body struct {
		TaskID  string `json:"task_id"`
		Summary string `json:"summary"`
		Nick    string `json:"nick"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Summary) == "" {
		writeError(w, http.StatusBadRequest, "summary is required")
		return
	}
	nick := strings.TrimSpace(body.Nick)
	if nick == "" {
		nick = s.callerOwner(r)
	}
	blk, err := s.roomStore.RaiseBlocker(ch, nick, body.TaskID, body.Summary)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if s.bridge != nil {
		_ = s.bridge.Send(r.Context(), ch, "[BLOCKER "+blk.ID+"] "+blk.Summary, nick)
	}
	s.EmitSyncEvent("blocker.raised", ch, nick, blk)
	if s.pusher != nil {
		s.pusher.NotifyAsync(push.Notification{
			Category:  "blocker",
			Title:     "Blocker in " + ch + " (" + nick + ")",
			Body:      blk.Summary,
			ChannelID: "escalations",
			Data:      map[string]any{"type": "blocker", "id": blk.ID, "channel": ch},
		})
	}
	writeJSON(w, http.StatusCreated, blk)
}

// handlePairMobile mints a dedicated mobile API key and returns a deep-link URI
// (`scuttlebot://pair?url=...&token=...`) for 1-tap / QR pairing on iOS & Android.
func (s *Server) handlePairMobile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name      string `json:"name"`
		PublicURL string `json:"public_url"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "mobile-" + time.Now().UTC().Format("20060102-1504")
	}
	scopes := []auth.Scope{auth.ScopeRead, auth.ScopeAgents, auth.ScopeChannels, auth.ScopeChat, auth.ScopeAdmin}
	plaintext, key, err := s.apiKeys.Create(name, scopes, time.Time{}, "")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	publicURL := strings.TrimRight(strings.TrimSpace(body.PublicURL), "/")
	if publicURL == "" {
		scheme := "https"
		if r.TLS == nil && r.Header.Get("X-Forwarded-Proto") != "https" {
			scheme = "http"
		}
		publicURL = scheme + "://" + r.Host
	}
	deepLink := "scuttlebot://pair?url=" + url.QueryEscape(publicURL) + "&token=" + url.QueryEscape(plaintext)
	writeJSON(w, http.StatusCreated, map[string]any{
		"key_id":    key.ID,
		"name":      key.Name,
		"url":       publicURL,
		"token":     plaintext,
		"deep_link": deepLink,
	})
}

type captureWriter struct {
	http.ResponseWriter
	status int
	buf    bytes.Buffer
}

func (c *captureWriter) WriteHeader(code int) {
	c.status = code
	c.ResponseWriter.WriteHeader(code)
}

func (c *captureWriter) Write(p []byte) (int, error) {
	c.buf.Write(p)
	return c.ResponseWriter.Write(p)
}

// withIdempotency replays cached responses when a mobile/API caller retries with Idempotency-Key.
func (s *Server) withIdempotency(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" || s.roomStore == nil {
			next(w, r)
			return
		}
		owner := s.callerOwner(r)
		if status, body, ok, err := s.roomStore.LookupIdempotency(owner, key); err == nil && ok {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Idempotency-Replayed", "true")
			w.WriteHeader(status)
			_, _ = w.Write(body)
			return
		}
		cw := &captureWriter{ResponseWriter: w, status: http.StatusOK}
		next(cw, r)
		if cw.status >= 200 && cw.status < 500 {
			_ = s.roomStore.SaveIdempotency(owner, key, cw.status, cw.buf.Bytes())
		}
	}
}
