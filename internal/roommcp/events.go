package roommcp

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// SyncEvent is a monotonic event emitted by rooms, tasks, blockers, and AHP gates
// for resumable mobile/web sync (/v1/sync and /v1/stream).
type SyncEvent struct {
	Seq       int64           `json:"seq"`
	Kind      string          `json:"kind"`
	Channel   string          `json:"channel,omitempty"`
	Actor     string          `json:"actor,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	CreatedAt string          `json:"created_at"`
}

// PushDevice represents a registered mobile/web push notification target (APNs/FCM/WebPush).
type PushDevice struct {
	ID        string   `json:"id"`
	Owner     string   `json:"owner"`
	Platform  string   `json:"platform"` // ios | android | web
	Token     string   `json:"token,omitempty"`
	Events    []string `json:"events"`
	CreatedAt string   `json:"created_at"`
}

func initSyncSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS room_events (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			kind TEXT NOT NULL,
			channel TEXT NOT NULL DEFAULT '',
			actor TEXT NOT NULL DEFAULT '',
			payload TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS room_events_seq ON room_events(seq)`,
		`CREATE TABLE IF NOT EXISTS push_devices (
			id TEXT PRIMARY KEY,
			owner TEXT NOT NULL,
			platform TEXT NOT NULL,
			token TEXT NOT NULL,
			events_json TEXT NOT NULL DEFAULT '["gate","blocker","mention"]',
			created_at TEXT NOT NULL,
			deleted_at TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS push_devices_owner ON push_devices(owner)`,
		`CREATE TABLE IF NOT EXISTS idempotency_keys (
			key TEXT PRIMARY KEY,
			owner TEXT NOT NULL,
			status INTEGER NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("room sync schema: %w", err)
		}
	}
	return nil
}

// AppendEvent records a monotonic sync event and returns the persisted SyncEvent.
func (s *Store) AppendEvent(kind, channel, actor string, payload any) (SyncEvent, error) {
	raw := []byte("{}")
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return SyncEvent{}, err
		}
		raw = b
	}
	now := nowISO()
	res, err := s.db.Exec(
		`INSERT INTO room_events(kind,channel,actor,payload,created_at) VALUES(?,?,?,?,?)`,
		kind, channel, actor, string(raw), now,
	)
	if err != nil {
		return SyncEvent{}, err
	}
	seq, err := res.LastInsertId()
	if err != nil {
		return SyncEvent{}, err
	}
	return SyncEvent{
		Seq:       seq,
		Kind:      kind,
		Channel:   channel,
		Actor:     actor,
		Payload:   raw,
		CreatedAt: now,
	}, nil
}

// SyncEvents returns monotonic events strictly after sinceSeq.
func (s *Store) SyncEvents(sinceSeq int64, limit int) ([]SyncEvent, int64, bool, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.Query(
		`SELECT seq,kind,channel,actor,payload,created_at FROM room_events WHERE seq>? ORDER BY seq ASC LIMIT ?`,
		sinceSeq, limit+1,
	)
	if err != nil {
		return nil, sinceSeq, false, err
	}
	defer rows.Close()
	out := []SyncEvent{}
	for rows.Next() {
		var ev SyncEvent
		var payloadStr string
		if err := rows.Scan(&ev.Seq, &ev.Kind, &ev.Channel, &ev.Actor, &payloadStr, &ev.CreatedAt); err != nil {
			return nil, sinceSeq, false, err
		}
		ev.Payload = json.RawMessage(payloadStr)
		out = append(out, ev)
	}
	if err := rows.Err(); err != nil {
		return nil, sinceSeq, false, err
	}
	more := len(out) > limit
	if more {
		out = out[:limit]
	}
	nextCursor := sinceSeq
	if len(out) > 0 {
		nextCursor = out[len(out)-1].Seq
	}
	return out, nextCursor, more, nil
}

// ListAllOpenBlockers returns open blockers across all rooms for the attention inbox.
func (s *Store) ListAllOpenBlockers(limit int) ([]Blocker, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT id,channel,nick,task_id,summary,status,resolved_by,resolution,created_at,resolved_at
		 FROM room_blockers WHERE status='open' ORDER BY created_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Blocker{}
	for rows.Next() {
		var b Blocker
		if err := rows.Scan(&b.ID, &b.Channel, &b.Nick, &b.TaskID, &b.Summary, &b.Status, &b.ResolvedBy, &b.Resolution, &b.CreatedAt, &b.ResolvedAt); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListAllActiveTasks returns non-done, non-deleted tasks across all rooms.
func (s *Store) ListAllActiveTasks(limit int) ([]Task, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT id,channel,title,description,status,owner_nick,created_by,depends_on,notes,created_at,updated_at
		 FROM room_tasks WHERE status<>'done' AND deleted_at IS NULL ORDER BY updated_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Task{}
	for rows.Next() {
		var t Task
		if err := rows.Scan(&t.ID, &t.Channel, &t.Title, &t.Description, &t.Status, &t.OwnerNick, &t.CreatedBy, &t.DependsOn, &t.Notes, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RegisterDevice stores a push notification device token for mobile/web alerts.
func (s *Store) RegisterDevice(owner, platform, token string, events []string) (PushDevice, error) {
	p := strings.ToLower(strings.TrimSpace(platform))
	if p != "ios" && p != "android" && p != "web" {
		return PushDevice{}, fmt.Errorf("platform must be ios, android, or web")
	}
	if strings.TrimSpace(token) == "" {
		return PushDevice{}, fmt.Errorf("device token is required")
	}
	if len(events) == 0 {
		events = []string{"gate", "blocker", "mention"}
	}
	evJSON, err := json.Marshal(events)
	if err != nil {
		return PushDevice{}, err
	}
	dev := PushDevice{
		ID:        newShortID("dev"),
		Owner:     owner,
		Platform:  p,
		Events:    events,
		CreatedAt: nowISO(),
	}
	_, err = s.db.Exec(
		`INSERT INTO push_devices(id,owner,platform,token,events_json,created_at) VALUES(?,?,?,?,?,?)`,
		dev.ID, dev.Owner, dev.Platform, strings.TrimSpace(token), string(evJSON), dev.CreatedAt,
	)
	return dev, err
}

// ListDevices lists active (non-deleted) push devices for an owner (without returning raw push tokens).
func (s *Store) ListDevices(owner string) ([]PushDevice, error) {
	rows, err := s.db.Query(
		`SELECT id,owner,platform,events_json,created_at FROM push_devices WHERE owner=? AND deleted_at IS NULL ORDER BY created_at DESC`,
		owner,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PushDevice{}
	for rows.Next() {
		var d PushDevice
		var evJSON string
		if err := rows.Scan(&d.ID, &d.Owner, &d.Platform, &evJSON, &d.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(evJSON), &d.Events)
		out = append(out, d)
	}
	return out, rows.Err()
}

// DeleteDevice soft-deletes a registered push device.
func (s *Store) DeleteDevice(owner, deviceID string) error {
	res, err := s.db.Exec(
		`UPDATE push_devices SET deleted_at=? WHERE id=? AND owner=? AND deleted_at IS NULL`,
		nowISO(), deviceID, owner,
	)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("device %q not found", deviceID)
	}
	return nil
}

// LookupIdempotency returns a cached response for an Idempotency-Key if present.
func (s *Store) LookupIdempotency(owner, key string) (int, []byte, bool, error) {
	var status int
	var body string
	err := s.db.QueryRow(`SELECT status, body FROM idempotency_keys WHERE key=? AND owner=?`, key, owner).Scan(&status, &body)
	if err == sql.ErrNoRows {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, err
	}
	return status, []byte(body), true, nil
}

// SaveIdempotency records a response for an Idempotency-Key.
func (s *Store) SaveIdempotency(owner, key string, status int, body []byte) error {
	_, err := s.db.Exec(
		`INSERT OR IGNORE INTO idempotency_keys(key,owner,status,body,created_at) VALUES(?,?,?,?,?)`,
		key, owner, status, string(body), nowISO(),
	)
	return err
}
