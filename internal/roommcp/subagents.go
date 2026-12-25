package roommcp

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// SubagentRun tracks a child/subagent execution linked to a parent session.
// Works both for MCP-connected subagents (joining via open_session with
// parent_session) and for isolated/sandboxed subagents reported by their parent
// via report_subagent.
type SubagentRun struct {
	ID            string `json:"id"`
	Channel       string `json:"channel"`
	ParentSession string `json:"parent_session"`
	ParentNick    string `json:"parent_nick"`
	SubagentName  string `json:"subagent_name"`
	Role          string `json:"role"`
	Runtime       string `json:"runtime,omitempty"`
	Status        string `json:"status"` // running | completed | failed | cancelled
	Summary       string `json:"summary,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

func initSubagentSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS room_subagents (
			id TEXT PRIMARY KEY,
			channel TEXT NOT NULL,
			parent_session TEXT NOT NULL,
			parent_nick TEXT NOT NULL,
			subagent_name TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT 'subagent',
			runtime TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'running',
			summary TEXT NOT NULL DEFAULT '',
			task_id TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			UNIQUE(channel, parent_session, subagent_name)
		)`,
		`CREATE INDEX IF NOT EXISTS room_subagents_channel_status ON room_subagents(channel, status)`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("room subagent schema: %w", err)
		}
	}
	return nil
}

func normalizeSubagentStatus(st string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "", "started", "running", "progress":
		return "running", nil
	case "completed", "done":
		return "completed", nil
	case "failed", "error":
		return "failed", nil
	case "cancelled", "canceled":
		return "cancelled", nil
	default:
		return "", fmt.Errorf("invalid subagent status %q (want running|completed|failed|cancelled)", st)
	}
}

// UpsertSubagent creates or updates a parent->child subagent record.
func (s *Store) UpsertSubagent(channel, parentSession, parentNick, subagentName, role, runtime, status, summary, taskID string) (SubagentRun, error) {
	st, err := normalizeSubagentStatus(status)
	if err != nil {
		return SubagentRun{}, err
	}
	if strings.TrimSpace(parentSession) == "" || strings.TrimSpace(subagentName) == "" {
		return SubagentRun{}, fmt.Errorf("parent_session and subagent_name are required")
	}
	role = strings.TrimSpace(role)
	if role == "" {
		role = "subagent"
	}
	now := nowISO()
	id := newShortID("sub")
	_, err = s.db.Exec(
		`INSERT INTO room_subagents(id,channel,parent_session,parent_nick,subagent_name,role,runtime,status,summary,task_id,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?,?,?,?)
		 ON CONFLICT(channel,parent_session,subagent_name) DO UPDATE SET
		   parent_nick=excluded.parent_nick,
		   role=CASE WHEN excluded.role<>'' THEN excluded.role ELSE room_subagents.role END,
		   runtime=CASE WHEN excluded.runtime<>'' THEN excluded.runtime ELSE room_subagents.runtime END,
		   status=excluded.status,
		   summary=CASE WHEN excluded.summary<>'' THEN excluded.summary ELSE room_subagents.summary END,
		   task_id=CASE WHEN excluded.task_id<>'' THEN excluded.task_id ELSE room_subagents.task_id END,
		   updated_at=excluded.updated_at`,
		id, channel, strings.TrimSpace(parentSession), parentNick, strings.TrimSpace(subagentName),
		role, strings.TrimSpace(runtime), st, strings.TrimSpace(summary), strings.TrimSpace(taskID), now, now,
	)
	if err != nil {
		return SubagentRun{}, err
	}
	var out SubagentRun
	err = s.db.QueryRow(
		`SELECT id,channel,parent_session,parent_nick,subagent_name,role,runtime,status,summary,task_id,created_at,updated_at
		 FROM room_subagents WHERE channel=? AND parent_session=? AND subagent_name=?`,
		channel, strings.TrimSpace(parentSession), strings.TrimSpace(subagentName),
	).Scan(&out.ID, &out.Channel, &out.ParentSession, &out.ParentNick, &out.SubagentName, &out.Role, &out.Runtime, &out.Status, &out.Summary, &out.TaskID, &out.CreatedAt, &out.UpdatedAt)
	return out, err
}

// ListSubagents lists subagent runs in a room, optionally filtered by parent_session or status.
func (s *Store) ListSubagents(channel, parentSession, status string) ([]SubagentRun, error) {
	q := `SELECT id,channel,parent_session,parent_nick,subagent_name,role,runtime,status,summary,task_id,created_at,updated_at
	      FROM room_subagents WHERE channel=?`
	args := []any{channel}
	if parentSession != "" {
		q += ` AND parent_session=?`
		args = append(args, parentSession)
	}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	q += ` ORDER BY updated_at DESC LIMIT 100`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SubagentRun{}
	for rows.Next() {
		var r SubagentRun
		if err := rows.Scan(&r.ID, &r.Channel, &r.ParentSession, &r.ParentNick, &r.SubagentName, &r.Role, &r.Runtime, &r.Status, &r.Summary, &r.TaskID, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListAllActiveSubagents lists running (or recent) subagents across all rooms for Mission Control & Mobile.
func (s *Store) ListAllActiveSubagents(limit int) ([]SubagentRun, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	rows, err := s.db.Query(
		`SELECT id,channel,parent_session,parent_nick,subagent_name,role,runtime,status,summary,task_id,created_at,updated_at
		 FROM room_subagents ORDER BY CASE WHEN status='running' THEN 0 ELSE 1 END, updated_at DESC LIMIT ?`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SubagentRun{}
	for rows.Next() {
		var r SubagentRun
		if err := rows.Scan(&r.ID, &r.Channel, &r.ParentSession, &r.ParentNick, &r.SubagentName, &r.Role, &r.Runtime, &r.Status, &r.Summary, &r.TaskID, &r.CreatedAt, &r.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// --- MCP tools for subagent lineage & reporting ---

type ReportSubagentInput struct {
	SessionInput
	SubagentName string `json:"subagent_name" jsonschema:"Child subagent name or identifier (e.g. researcher-1, test-runner)."`
	Role         string `json:"role,omitempty" jsonschema:"Subagent role (e.g. researcher, worker, reviewer, tester)."`
	Runtime      string `json:"runtime,omitempty" jsonschema:"Harness runtime (e.g. claude, codex, antigravity, calliope)."`
	Status       string `json:"status" jsonschema:"Lifecycle state: running (or started/progress), completed, failed, or cancelled."`
	Summary      string `json:"summary,omitempty" jsonschema:"Concise update or result from the subagent."`
	TaskID       string `json:"task_id,omitempty" jsonschema:"Optional related room task ID."`
}

type ListSubagentsInput struct {
	SessionInput
	ParentSession string `json:"parent_session,omitempty" jsonschema:"Optional filter by parent session name."`
	Status        string `json:"status,omitempty" jsonschema:"Optional filter: running, completed, failed, cancelled."`
}

func registerSubagentTools(server *mcp.Server, s *Service) {
	write := &mcp.ToolAnnotations{DestructiveHint: new(bool)}
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "report_subagent",
		Description: "Report a child subagent's lifecycle (started/running, progress, completed, failed, cancelled) under this parent session so operators see the full agent tree, including isolated/sandboxed subagents without direct MCP access.",
		Annotations: write,
	}, s.reportSubagent)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_subagents",
		Description: "List parent->child subagent runs in a joined room.",
		Annotations: readOnly,
	}, s.listSubagents)
}

func (s *Service) reportSubagent(ctx context.Context, req *mcp.CallToolRequest, in ReportSubagentInput) (*mcp.CallToolResult, SubagentRun, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, SubagentRun{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, SubagentRun{}, err
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, SubagentRun{}, err
	}
	run, err := s.Store.UpsertSubagent(ch, v.Name, v.Nick, in.SubagentName, in.Role, in.Runtime, in.Status, in.Summary, in.TaskID)
	if err != nil {
		return nil, SubagentRun{}, err
	}
	notice := fmt.Sprintf("[SUBAGENT %s→%s] (%s) status=%s", v.Name, run.SubagentName, run.Role, run.Status)
	if run.Summary != "" {
		notice += " — " + run.Summary
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, notice)
	return nil, run, nil
}

func (s *Service) listSubagents(ctx context.Context, req *mcp.CallToolRequest, in ListSubagentsInput) (*mcp.CallToolResult, map[string]any, error) {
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
	runs, err := s.Store.ListSubagents(ch, in.ParentSession, in.Status)
	if err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{"channel": ch, "subagents": runs}, nil
}
