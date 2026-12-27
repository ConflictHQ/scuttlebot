package roommcp

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/conflicthq/scuttlebot/internal/push"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Task represents a unit of work tracked inside a Scuttlebot room.
type Task struct {
	ID          string `json:"id"`
	Channel     string `json:"channel"`
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Status      string `json:"status"` // open | claimed | blocked | review | done
	OwnerNick   string `json:"owner_nick,omitempty"`
	CreatedBy   string `json:"created_by"`
	DependsOn   string `json:"depends_on,omitempty"`
	Notes       string `json:"notes,omitempty"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// Handoff records a structured work handoff between agents in a room.
type Handoff struct {
	ID            string   `json:"id"`
	Channel       string   `json:"channel"`
	FromNick      string   `json:"from_nick"`
	ToTarget      string   `json:"to"`
	Summary       string   `json:"summary"`
	Files         []string `json:"files,omitempty"`
	RefURL        string   `json:"ref_url,omitempty"`
	OpenQuestions string   `json:"open_questions,omitempty"`
	CreatedAt     string   `json:"created_at"`
}

// Artifact stores a typed artifact (diff, file, test_result, link, note) in a room.
type Artifact struct {
	ID        string `json:"id"`
	Channel   string `json:"channel"`
	Nick      string `json:"nick"`
	Kind      string `json:"kind"` // diff | file | test_result | link | note
	Title     string `json:"title"`
	Content   string `json:"content,omitempty"`
	RefURL    string `json:"ref_url,omitempty"`
	CreatedAt string `json:"created_at"`
}

// Blocker records an active or resolved escalation in a room.
type Blocker struct {
	ID         string `json:"id"`
	Channel    string `json:"channel"`
	Nick       string `json:"nick"`
	TaskID     string `json:"task_id,omitempty"`
	Summary    string `json:"summary"`
	Status     string `json:"status"` // open | resolved
	ResolvedBy string `json:"resolved_by,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	CreatedAt  string `json:"created_at"`
	ResolvedAt string `json:"resolved_at,omitempty"`
}

// RoomBriefing is a single-call situational snapshot for a room.
type RoomBriefing struct {
	Channel        string     `json:"channel"`
	ActiveTasks    []Task     `json:"active_tasks"`
	OpenBlockers   []Blocker  `json:"open_blockers"`
	RecentHandoffs []Handoff  `json:"recent_handoffs"`
	RecentArtifact []Artifact `json:"recent_artifacts"`
	RecentMessages []Message  `json:"recent_messages"`
}

func initCoordinationSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS room_tasks (
			id TEXT PRIMARY KEY,
			channel TEXT NOT NULL,
			title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'open',
			owner_nick TEXT NOT NULL DEFAULT '',
			created_by TEXT NOT NULL,
			depends_on TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			deleted_at TEXT
		)`,
		`CREATE INDEX IF NOT EXISTS room_tasks_channel_status ON room_tasks(channel, status)`,
		`CREATE TABLE IF NOT EXISTS room_handoffs (
			id TEXT PRIMARY KEY,
			channel TEXT NOT NULL,
			from_nick TEXT NOT NULL,
			to_target TEXT NOT NULL,
			summary TEXT NOT NULL,
			files_json TEXT NOT NULL DEFAULT '[]',
			ref_url TEXT NOT NULL DEFAULT '',
			open_questions TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS room_handoffs_channel ON room_handoffs(channel, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS room_artifacts (
			id TEXT PRIMARY KEY,
			channel TEXT NOT NULL,
			nick TEXT NOT NULL,
			kind TEXT NOT NULL,
			title TEXT NOT NULL,
			content TEXT NOT NULL DEFAULT '',
			ref_url TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS room_artifacts_channel ON room_artifacts(channel, created_at DESC)`,
		`CREATE TABLE IF NOT EXISTS room_blockers (
			id TEXT PRIMARY KEY,
			channel TEXT NOT NULL,
			nick TEXT NOT NULL,
			task_id TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'open',
			resolved_by TEXT NOT NULL DEFAULT '',
			resolution TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			resolved_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS room_blockers_channel_status ON room_blockers(channel, status)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS room_messages_fts USING fts5(
			text,
			nick,
			content='room_messages',
			content_rowid='seq'
		)`,
		`CREATE TRIGGER IF NOT EXISTS room_messages_ai AFTER INSERT ON room_messages BEGIN
			INSERT INTO room_messages_fts(rowid, text, nick) VALUES (new.seq, new.text, new.nick);
		END`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("room coordination schema: %w", err)
		}
	}
	return nil
}

func newShortID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func nowISO() string {
	return time.Now().UTC().Format(time.RFC3339Nano)
}

func validTaskStatus(st string) bool {
	switch st {
	case "open", "claimed", "blocked", "review", "done":
		return true
	default:
		return false
	}
}

func validArtifactKind(k string) bool {
	switch k {
	case "diff", "file", "test_result", "link", "note":
		return true
	default:
		return false
	}
}

// CreateTask inserts a new open task into a room.
func (s *Store) CreateTask(channel, title, description, dependsOn, createdBy string) (Task, error) {
	now := nowISO()
	t := Task{
		ID:          newShortID("tsk"),
		Channel:     channel,
		Title:       strings.TrimSpace(title),
		Description: strings.TrimSpace(description),
		Status:      "open",
		CreatedBy:   createdBy,
		DependsOn:   strings.TrimSpace(dependsOn),
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	_, err := s.db.Exec(
		`INSERT INTO room_tasks(id,channel,title,description,status,owner_nick,created_by,depends_on,notes,created_at,updated_at)
		 VALUES(?,?,?,?,?,'',?,?, '', ?,?)`,
		t.ID, t.Channel, t.Title, t.Description, t.Status, t.CreatedBy, t.DependsOn, t.CreatedAt, t.UpdatedAt,
	)
	return t, err
}

// ListTasks returns non-deleted tasks in a room, optionally filtered by status or owner.
func (s *Store) ListTasks(channel, status, owner string) ([]Task, error) {
	q := `SELECT id,channel,title,description,status,owner_nick,created_by,depends_on,notes,created_at,updated_at
	      FROM room_tasks WHERE channel=? AND deleted_at IS NULL`
	args := []any{channel}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	if owner != "" {
		q += ` AND owner_nick=?`
		args = append(args, owner)
	}
	q += ` ORDER BY created_at DESC LIMIT 100`
	rows, err := s.db.Query(q, args...)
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

// ClaimTask atomically claims an open task for ownerNick.
func (s *Store) ClaimTask(channel, taskID, ownerNick string) (Task, error) {
	now := nowISO()
	res, err := s.db.Exec(
		`UPDATE room_tasks SET status='claimed', owner_nick=?, updated_at=?
		 WHERE id=? AND channel=? AND status='open' AND deleted_at IS NULL`,
		ownerNick, now, taskID, channel,
	)
	if err != nil {
		return Task{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Task{}, err
	}
	if n != 1 {
		return Task{}, fmt.Errorf("task %s is not open or does not exist in %s", taskID, channel)
	}
	return s.getTask(channel, taskID)
}

// UpdateTask updates status and optional notes for a task in a room.
func (s *Store) UpdateTask(channel, taskID, status, notes, actorNick string) (Task, error) {
	if !validTaskStatus(status) {
		return Task{}, fmt.Errorf("invalid task status %q", status)
	}
	now := nowISO()
	var res sql.Result
	var err error
	if status == "open" {
		res, err = s.db.Exec(
			`UPDATE room_tasks SET status=?, owner_nick='', notes=CASE WHEN ?<>'' THEN ? ELSE notes END, updated_at=?
			 WHERE id=? AND channel=? AND deleted_at IS NULL`,
			status, notes, notes, now, taskID, channel,
		)
	} else {
		res, err = s.db.Exec(
			`UPDATE room_tasks SET status=?, owner_nick=CASE WHEN owner_nick='' THEN ? ELSE owner_nick END, notes=CASE WHEN ?<>'' THEN ? ELSE notes END, updated_at=?
			 WHERE id=? AND channel=? AND deleted_at IS NULL`,
			status, actorNick, notes, notes, now, taskID, channel,
		)
	}
	if err != nil {
		return Task{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Task{}, err
	}
	if n != 1 {
		return Task{}, fmt.Errorf("task %s not found in %s", taskID, channel)
	}
	return s.getTask(channel, taskID)
}

func (s *Store) getTask(channel, taskID string) (Task, error) {
	var t Task
	err := s.db.QueryRow(
		`SELECT id,channel,title,description,status,owner_nick,created_by,depends_on,notes,created_at,updated_at
		 FROM room_tasks WHERE id=? AND channel=? AND deleted_at IS NULL`,
		taskID, channel,
	).Scan(&t.ID, &t.Channel, &t.Title, &t.Description, &t.Status, &t.OwnerNick, &t.CreatedBy, &t.DependsOn, &t.Notes, &t.CreatedAt, &t.UpdatedAt)
	return t, err
}

// CreateHandoff records a structured handoff in a room.
func (s *Store) CreateHandoff(channel, fromNick, toTarget, summary string, files []string, refURL, openQuestions string) (Handoff, error) {
	if files == nil {
		files = []string{}
	}
	filesJSON, err := json.Marshal(files)
	if err != nil {
		return Handoff{}, err
	}
	h := Handoff{
		ID:            newShortID("hnd"),
		Channel:       channel,
		FromNick:      fromNick,
		ToTarget:      strings.TrimPrefix(strings.TrimSpace(toTarget), "@"),
		Summary:       strings.TrimSpace(summary),
		Files:         files,
		RefURL:        strings.TrimSpace(refURL),
		OpenQuestions: strings.TrimSpace(openQuestions),
		CreatedAt:     nowISO(),
	}
	_, err = s.db.Exec(
		`INSERT INTO room_handoffs(id,channel,from_nick,to_target,summary,files_json,ref_url,open_questions,created_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		h.ID, h.Channel, h.FromNick, h.ToTarget, h.Summary, string(filesJSON), h.RefURL, h.OpenQuestions, h.CreatedAt,
	)
	return h, err
}

// ListHandoffs returns recent handoffs in a room.
func (s *Store) ListHandoffs(channel string, limit int) ([]Handoff, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	rows, err := s.db.Query(
		`SELECT id,channel,from_nick,to_target,summary,files_json,ref_url,open_questions,created_at
		 FROM room_handoffs WHERE channel=? ORDER BY created_at DESC LIMIT ?`,
		channel, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Handoff{}
	for rows.Next() {
		var h Handoff
		var filesJSON string
		if err := rows.Scan(&h.ID, &h.Channel, &h.FromNick, &h.ToTarget, &h.Summary, &filesJSON, &h.RefURL, &h.OpenQuestions, &h.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(filesJSON), &h.Files)
		out = append(out, h)
	}
	return out, rows.Err()
}

// CreateArtifact stores a typed artifact in a room.
func (s *Store) CreateArtifact(channel, nick, kind, title, content, refURL string) (Artifact, error) {
	if !validArtifactKind(kind) {
		return Artifact{}, fmt.Errorf("invalid artifact kind %q (want diff|file|test_result|link|note)", kind)
	}
	a := Artifact{
		ID:        newShortID("art"),
		Channel:   channel,
		Nick:      nick,
		Kind:      kind,
		Title:     strings.TrimSpace(title),
		Content:   content,
		RefURL:    strings.TrimSpace(refURL),
		CreatedAt: nowISO(),
	}
	_, err := s.db.Exec(
		`INSERT INTO room_artifacts(id,channel,nick,kind,title,content,ref_url,created_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		a.ID, a.Channel, a.Nick, a.Kind, a.Title, a.Content, a.RefURL, a.CreatedAt,
	)
	return a, err
}

// ListArtifacts returns recent artifacts in a room.
func (s *Store) ListArtifacts(channel string, limit int) ([]Artifact, error) {
	if limit <= 0 || limit > 50 {
		limit = 20
	}
	rows, err := s.db.Query(
		`SELECT id,channel,nick,kind,title,content,ref_url,created_at
		 FROM room_artifacts WHERE channel=? ORDER BY created_at DESC LIMIT ?`,
		channel, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Artifact{}
	for rows.Next() {
		var a Artifact
		if err := rows.Scan(&a.ID, &a.Channel, &a.Nick, &a.Kind, &a.Title, &a.Content, &a.RefURL, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// RaiseBlocker records a new open blocker in a room.
func (s *Store) RaiseBlocker(channel, nick, taskID, summary string) (Blocker, error) {
	b := Blocker{
		ID:        newShortID("blk"),
		Channel:   channel,
		Nick:      nick,
		TaskID:    strings.TrimSpace(taskID),
		Summary:   strings.TrimSpace(summary),
		Status:    "open",
		CreatedAt: nowISO(),
	}
	_, err := s.db.Exec(
		`INSERT INTO room_blockers(id,channel,nick,task_id,summary,status,created_at)
		 VALUES(?,?,?,?,?,'open',?)`,
		b.ID, b.Channel, b.Nick, b.TaskID, b.Summary, b.CreatedAt,
	)
	return b, err
}

// ResolveBlocker marks an open blocker as resolved.
func (s *Store) ResolveBlocker(channel, blockerID, resolvedBy, resolution string) (Blocker, error) {
	now := nowISO()
	res, err := s.db.Exec(
		`UPDATE room_blockers SET status='resolved', resolved_by=?, resolution=?, resolved_at=?
		 WHERE id=? AND channel=? AND status='open'`,
		resolvedBy, strings.TrimSpace(resolution), now, blockerID, channel,
	)
	if err != nil {
		return Blocker{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Blocker{}, err
	}
	if n != 1 {
		return Blocker{}, fmt.Errorf("open blocker %s not found in %s", blockerID, channel)
	}
	var b Blocker
	err = s.db.QueryRow(
		`SELECT id,channel,nick,task_id,summary,status,resolved_by,resolution,created_at,resolved_at
		 FROM room_blockers WHERE id=? AND channel=?`,
		blockerID, channel,
	).Scan(&b.ID, &b.Channel, &b.Nick, &b.TaskID, &b.Summary, &b.Status, &b.ResolvedBy, &b.Resolution, &b.CreatedAt, &b.ResolvedAt)
	return b, err
}

// ListBlockers returns blockers in a room, optionally filtered by status.
func (s *Store) ListBlockers(channel, status string) ([]Blocker, error) {
	q := `SELECT id,channel,nick,task_id,summary,status,resolved_by,resolution,created_at,resolved_at
	      FROM room_blockers WHERE channel=?`
	args := []any{channel}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	q += ` ORDER BY created_at DESC LIMIT 50`
	rows, err := s.db.Query(q, args...)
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

// Briefing builds a compact situational catch-up snapshot for a room.
func (s *Store) Briefing(channel string, messageLimit int) (RoomBriefing, error) {
	if messageLimit <= 0 || messageLimit > 50 {
		messageLimit = 15
	}
	allTasks, err := s.ListTasks(channel, "", "")
	if err != nil {
		return RoomBriefing{}, err
	}
	activeTasks := make([]Task, 0, len(allTasks))
	for _, t := range allTasks {
		if t.Status != "done" {
			activeTasks = append(activeTasks, t)
		}
	}
	blockers, err := s.ListBlockers(channel, "open")
	if err != nil {
		return RoomBriefing{}, err
	}
	handoffs, err := s.ListHandoffs(channel, 10)
	if err != nil {
		return RoomBriefing{}, err
	}
	artifacts, err := s.ListArtifacts(channel, 10)
	if err != nil {
		return RoomBriefing{}, err
	}
	rows, err := s.db.Query(
		`SELECT seq,at,nick,text FROM room_messages WHERE channel=? ORDER BY seq DESC LIMIT ?`,
		channel, messageLimit,
	)
	if err != nil {
		return RoomBriefing{}, err
	}
	defer rows.Close()
	recent := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.Cursor, &m.At, &m.Nick, &m.Text); err != nil {
			return RoomBriefing{}, err
		}
		recent = append(recent, m)
	}
	if err := rows.Err(); err != nil {
		return RoomBriefing{}, err
	}
	// Reverse to chronological order.
	for i, j := 0, len(recent)-1; i < j; i, j = i+1, j-1 {
		recent[i], recent[j] = recent[j], recent[i]
	}
	return RoomBriefing{
		Channel:        channel,
		ActiveTasks:    activeTasks,
		OpenBlockers:   blockers,
		RecentHandoffs: handoffs,
		RecentArtifact: artifacts,
		RecentMessages: recent,
	}, nil
}

// SearchMessages searches observed messages in a room using SQLite FTS5.
func (s *Store) SearchMessages(channel, query string, limit int) ([]Message, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, fmt.Errorf("search query is required")
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	// Quote user terms as an FTS5 phrase to prevent syntax errors on punctuation.
	escaped := `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
	rows, err := s.db.Query(
		`SELECT m.seq, m.at, m.nick, m.text
		 FROM room_messages_fts f
		 JOIN room_messages m ON m.seq = f.rowid
		 WHERE m.channel = ? AND room_messages_fts MATCH ?
		 ORDER BY m.seq DESC LIMIT ?`,
		channel, escaped, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.Cursor, &m.At, &m.Nick, &m.Text); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// --- MCP tool input structs & handlers ---

type CreateTaskInput struct {
	SessionInput
	Title       string `json:"title" jsonschema:"Short imperative task title."`
	Description string `json:"description,omitempty" jsonschema:"Optional details or acceptance criteria."`
	DependsOn   string `json:"depends_on,omitempty" jsonschema:"Optional parent or prerequisite task ID."`
}

type ListTasksInput struct {
	SessionInput
	Status string `json:"status,omitempty" jsonschema:"Optional filter: open, claimed, blocked, review, done."`
	Owner  string `json:"owner_nick,omitempty" jsonschema:"Optional filter by owner nick."`
}

type ClaimTaskInput struct {
	SessionInput
	TaskID string `json:"task_id" jsonschema:"Task ID to claim atomically."`
}

type UpdateTaskInput struct {
	SessionInput
	TaskID string `json:"task_id" jsonschema:"Task ID to update."`
	Status string `json:"status" jsonschema:"New status: open, claimed, blocked, review, or done."`
	Notes  string `json:"notes,omitempty" jsonschema:"Optional progress or completion notes."`
}

type CompleteTaskInput struct {
	SessionInput
	TaskID  string `json:"task_id" jsonschema:"Task ID to mark done."`
	Summary string `json:"summary,omitempty" jsonschema:"Optional completion summary."`
}

type HandoffInput struct {
	SessionInput
	To            string   `json:"to" jsonschema:"Target session name, nick, or group (e.g. codex-ui or @claude)."`
	Summary       string   `json:"summary" jsonschema:"Concise summary of completed work and next action."`
	Files         []string `json:"files,omitempty" jsonschema:"Key modified or relevant file paths."`
	RefURL        string   `json:"ref_url,omitempty" jsonschema:"Optional PR, commit, or issue URL."`
	OpenQuestions string   `json:"open_questions,omitempty" jsonschema:"Optional unresolved decisions or risks."`
}

type PostArtifactInput struct {
	SessionInput
	Kind    string `json:"kind" jsonschema:"Artifact type: diff, file, test_result, link, or note."`
	Title   string `json:"title" jsonschema:"Short artifact title."`
	Content string `json:"content,omitempty" jsonschema:"Artifact body (diff, log snippet, or note)."`
	RefURL  string `json:"ref_url,omitempty" jsonschema:"Optional URL or file reference."`
}

type RaiseBlockerInput struct {
	SessionInput
	TaskID  string `json:"task_id,omitempty" jsonschema:"Optional related task ID."`
	Summary string `json:"summary" jsonschema:"What is blocked and what unblocks it."`
}

type ResolveBlockerInput struct {
	SessionInput
	BlockerID  string `json:"blocker_id" jsonschema:"Blocker ID to resolve."`
	Resolution string `json:"resolution,omitempty" jsonschema:"How the blocker was resolved."`
}

type BriefingInput struct {
	SessionInput
	MessageLimit int `json:"message_limit,omitempty" jsonschema:"Recent messages to include (default 15, max 50)."`
}

type SearchMessagesInput struct {
	SessionInput
	Query string `json:"query" jsonschema:"Text phrase to search in observed room history."`
	Limit int    `json:"limit,omitempty" jsonschema:"Maximum matches (default 20, max 100)."`
}

func registerCoordinationTools(server *mcp.Server, s *Service) {
	write := &mcp.ToolAnnotations{DestructiveHint: new(bool)}
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(server, &mcp.Tool{Name: "create_task", Description: "Create a shared task in a joined room.", Annotations: write}, s.createTask)
	mcp.AddTool(server, &mcp.Tool{Name: "list_tasks", Description: "List tasks in a joined room, optionally filtered by status or owner.", Annotations: readOnly}, s.listTasks)
	mcp.AddTool(server, &mcp.Tool{Name: "claim_task", Description: "Atomically claim an open task so concurrent agents do not duplicate work.", Annotations: write}, s.claimTask)
	mcp.AddTool(server, &mcp.Tool{Name: "update_task", Description: "Update a task's status (open|claimed|blocked|review|done) and notes.", Annotations: write}, s.updateTask)
	mcp.AddTool(server, &mcp.Tool{Name: "complete_task", Description: "Mark a task done with an optional completion summary.", Annotations: write}, s.completeTask)
	mcp.AddTool(server, &mcp.Tool{Name: "handoff", Description: "Record a structured handoff to another agent/group and post an addressed room notice.", Annotations: write}, s.handoff)
	mcp.AddTool(server, &mcp.Tool{Name: "post_artifact", Description: "Post a typed artifact (diff, file, test_result, link, note) to a room.", Annotations: write}, s.postArtifact)
	mcp.AddTool(server, &mcp.Tool{Name: "raise_blocker", Description: "Raise an escalation blocker in a room so operators or lead agents can intervene.", Annotations: write}, s.raiseBlocker)
	mcp.AddTool(server, &mcp.Tool{Name: "resolve_blocker", Description: "Resolve an open blocker in a room.", Annotations: write}, s.resolveBlocker)
	mcp.AddTool(server, &mcp.Tool{Name: "get_room_briefing", Description: "Get a one-call situational catch-up snapshot: active tasks, open blockers, recent handoffs, artifacts, and messages.", Annotations: readOnly}, s.getRoomBriefing)
	mcp.AddTool(server, &mcp.Tool{Name: "search_messages", Description: "Search observed room history using full-text search.", Annotations: readOnly}, s.searchMessages)
}

func (s *Service) mirrorRoomNotice(ctx context.Context, a Access, ch, nick, text string) {
	_ = a.Backend.Call(ctx, "POST", channelPath(ch)+"/messages", map[string]string{"nick": nick, "text": text}, nil)
}

func (s *Service) createTask(ctx context.Context, req *mcp.CallToolRequest, in CreateTaskInput) (*mcp.CallToolResult, Task, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, Task{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, Task{}, err
	}
	if strings.TrimSpace(in.Title) == "" {
		return nil, Task{}, fmt.Errorf("title is required")
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, Task{}, err
	}
	task, err := s.Store.CreateTask(ch, in.Title, in.Description, in.DependsOn, v.Nick)
	if err != nil {
		return nil, Task{}, err
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, fmt.Sprintf("[TASK %s] created: %s", task.ID, task.Title))
	return nil, task, nil
}

func (s *Service) listTasks(ctx context.Context, req *mcp.CallToolRequest, in ListTasksInput) (*mcp.CallToolResult, map[string]any, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, nil, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, nil, err
	}
	s.Store.mu.Lock()
	_, err = s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	tasks, err := s.Store.ListTasks(ch, in.Status, in.Owner)
	if err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{"channel": ch, "tasks": tasks}, nil
}

func (s *Service) claimTask(ctx context.Context, req *mcp.CallToolRequest, in ClaimTaskInput) (*mcp.CallToolResult, Task, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, Task{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, Task{}, err
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, Task{}, err
	}
	task, err := s.Store.ClaimTask(ch, in.TaskID, v.Nick)
	if err != nil {
		return nil, Task{}, err
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, fmt.Sprintf("[TASK %s] claimed by %s: %s", task.ID, v.Nick, task.Title))
	return nil, task, nil
}

func (s *Service) updateTask(ctx context.Context, req *mcp.CallToolRequest, in UpdateTaskInput) (*mcp.CallToolResult, Task, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, Task{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, Task{}, err
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, Task{}, err
	}
	task, err := s.Store.UpdateTask(ch, in.TaskID, in.Status, in.Notes, v.Nick)
	if err != nil {
		return nil, Task{}, err
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, fmt.Sprintf("[TASK %s] status=%s (%s)", task.ID, task.Status, task.Title))
	return nil, task, nil
}

func (s *Service) completeTask(ctx context.Context, req *mcp.CallToolRequest, in CompleteTaskInput) (*mcp.CallToolResult, Task, error) {
	return s.updateTask(ctx, req, UpdateTaskInput{
		SessionInput: in.SessionInput,
		TaskID:       in.TaskID,
		Status:       "done",
		Notes:        in.Summary,
	})
}

func (s *Service) handoff(ctx context.Context, req *mcp.CallToolRequest, in HandoffInput) (*mcp.CallToolResult, Handoff, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, Handoff{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, Handoff{}, err
	}
	if strings.TrimSpace(in.To) == "" || strings.TrimSpace(in.Summary) == "" {
		return nil, Handoff{}, fmt.Errorf("to and summary are required")
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, Handoff{}, err
	}
	h, err := s.Store.CreateHandoff(ch, v.Nick, in.To, in.Summary, in.Files, in.RefURL, in.OpenQuestions)
	if err != nil {
		return nil, Handoff{}, err
	}
	// Leading @recipient triggers addressed wake-up listeners in the target session.
	notice := fmt.Sprintf("@%s: [HANDOFF %s] %s", h.ToTarget, h.ID, h.Summary)
	if h.RefURL != "" {
		notice += " (" + h.RefURL + ")"
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, notice)
	return nil, h, nil
}

func (s *Service) postArtifact(ctx context.Context, req *mcp.CallToolRequest, in PostArtifactInput) (*mcp.CallToolResult, Artifact, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, Artifact{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, Artifact{}, err
	}
	if strings.TrimSpace(in.Title) == "" {
		return nil, Artifact{}, fmt.Errorf("title is required")
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, Artifact{}, err
	}
	art, err := s.Store.CreateArtifact(ch, v.Nick, in.Kind, in.Title, in.Content, in.RefURL)
	if err != nil {
		return nil, Artifact{}, err
	}
	notice := fmt.Sprintf("[ARTIFACT %s:%s] %s", art.Kind, art.ID, art.Title)
	if art.RefURL != "" {
		notice += " — " + art.RefURL
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, notice)
	return nil, art, nil
}

func (s *Service) raiseBlocker(ctx context.Context, req *mcp.CallToolRequest, in RaiseBlockerInput) (*mcp.CallToolResult, Blocker, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, Blocker{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, Blocker{}, err
	}
	if strings.TrimSpace(in.Summary) == "" {
		return nil, Blocker{}, fmt.Errorf("summary is required")
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, Blocker{}, err
	}
	blk, err := s.Store.RaiseBlocker(ch, v.Nick, in.TaskID, in.Summary)
	if err != nil {
		return nil, Blocker{}, err
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, fmt.Sprintf("[BLOCKER %s] %s", blk.ID, blk.Summary))
	if s.Push != nil {
		s.Push.NotifyAsync(push.Notification{
			Category:  "blocker",
			Title:     fmt.Sprintf("Blocker in %s (%s)", ch, v.Nick),
			Body:      blk.Summary,
			ChannelID: "escalations",
			Data:      map[string]any{"type": "blocker", "id": blk.ID, "channel": ch},
		})
	}
	return nil, blk, nil
}

func (s *Service) resolveBlocker(ctx context.Context, req *mcp.CallToolRequest, in ResolveBlockerInput) (*mcp.CallToolResult, Blocker, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, Blocker{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, Blocker{}, err
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, Blocker{}, err
	}
	blk, err := s.Store.ResolveBlocker(ch, in.BlockerID, v.Nick, in.Resolution)
	if err != nil {
		return nil, Blocker{}, err
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, fmt.Sprintf("[BLOCKER %s] resolved by %s", blk.ID, v.Nick))
	return nil, blk, nil
}

func (s *Service) getRoomBriefing(ctx context.Context, req *mcp.CallToolRequest, in BriefingInput) (*mcp.CallToolResult, RoomBriefing, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, RoomBriefing{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, RoomBriefing{}, err
	}
	s.Store.mu.Lock()
	_, err = s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, RoomBriefing{}, err
	}
	briefing, err := s.Store.Briefing(ch, in.MessageLimit)
	return nil, briefing, err
}

func (s *Service) searchMessages(ctx context.Context, req *mcp.CallToolRequest, in SearchMessagesInput) (*mcp.CallToolResult, map[string]any, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, nil, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, nil, err
	}
	s.Store.mu.Lock()
	_, err = s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	matches, err := s.Store.SearchMessages(ch, in.Query, in.Limit)
	if err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{"channel": ch, "query": in.Query, "matches": matches}, nil
}
