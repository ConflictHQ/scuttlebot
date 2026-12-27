package roommcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/conflicthq/scuttlebot/internal/push"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Question represents a structured agent question or escalation awaiting human input.
type Question struct {
	ID         string   `json:"id"`
	Channel    string   `json:"channel"`
	Nick       string   `json:"nick"`
	Prompt     string   `json:"prompt"`
	Options    []string `json:"options,omitempty"`
	Urgency    string   `json:"urgency"` // normal | high | critical
	Status     string   `json:"status"`  // open | answered | dismissed
	Answer     string   `json:"answer,omitempty"`
	AnsweredBy string   `json:"answered_by,omitempty"`
	CreatedAt  string   `json:"created_at"`
	AnsweredAt string   `json:"answered_at,omitempty"`
}

func initQuestionSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS room_questions (
			id TEXT PRIMARY KEY,
			channel TEXT NOT NULL,
			nick TEXT NOT NULL,
			prompt TEXT NOT NULL,
			options_json TEXT NOT NULL DEFAULT '[]',
			urgency TEXT NOT NULL DEFAULT 'normal',
			status TEXT NOT NULL DEFAULT 'open',
			answer TEXT NOT NULL DEFAULT '',
			answered_by TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			answered_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS room_questions_status ON room_questions(status, created_at DESC)`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			return fmt.Errorf("room question schema: %w", err)
		}
	}
	return nil
}

func normalizeUrgency(u string) string {
	switch strings.ToLower(strings.TrimSpace(u)) {
	case "high", "critical":
		return strings.ToLower(strings.TrimSpace(u))
	default:
		return "normal"
	}
}

// CreateQuestion records a structured question/escalation from an agent.
func (s *Store) CreateQuestion(channel, nick, prompt string, options []string, urgency string) (Question, error) {
	if strings.TrimSpace(prompt) == "" {
		return Question{}, fmt.Errorf("prompt is required")
	}
	if options == nil {
		options = []string{}
	}
	optJSON, err := json.Marshal(options)
	if err != nil {
		return Question{}, err
	}
	q := Question{
		ID:        newShortID("qst"),
		Channel:   channel,
		Nick:      nick,
		Prompt:    strings.TrimSpace(prompt),
		Options:   options,
		Urgency:   normalizeUrgency(urgency),
		Status:    "open",
		CreatedAt: nowISO(),
	}
	_, err = s.db.Exec(
		`INSERT INTO room_questions(id,channel,nick,prompt,options_json,urgency,status,created_at)
		 VALUES(?,?,?,?,?,?,'open',?)`,
		q.ID, q.Channel, q.Nick, q.Prompt, string(optJSON), q.Urgency, q.CreatedAt,
	)
	return q, err
}

// AnswerQuestion resolves an open question with the operator's chosen option or free-text answer.
func (s *Store) AnswerQuestion(questionID, answer, answeredBy string) (Question, error) {
	if strings.TrimSpace(answer) == "" {
		return Question{}, fmt.Errorf("answer is required")
	}
	now := nowISO()
	res, err := s.db.Exec(
		`UPDATE room_questions SET status='answered', answer=?, answered_by=?, answered_at=?
		 WHERE id=? AND status='open'`,
		strings.TrimSpace(answer), answeredBy, now, questionID,
	)
	if err != nil {
		return Question{}, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return Question{}, err
	}
	if n != 1 {
		return Question{}, fmt.Errorf("open question %q not found", questionID)
	}
	var q Question
	var optJSON string
	err = s.db.QueryRow(
		`SELECT id,channel,nick,prompt,options_json,urgency,status,answer,answered_by,created_at,answered_at
		 FROM room_questions WHERE id=?`,
		questionID,
	).Scan(&q.ID, &q.Channel, &q.Nick, &q.Prompt, &optJSON, &q.Urgency, &q.Status, &q.Answer, &q.AnsweredBy, &q.CreatedAt, &q.AnsweredAt)
	_ = json.Unmarshal([]byte(optJSON), &q.Options)
	return q, err
}

// ListQuestions returns questions, optionally filtered by channel and/or status.
func (s *Store) ListQuestions(channel, status string, limit int) ([]Question, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	q := `SELECT id,channel,nick,prompt,options_json,urgency,status,answer,answered_by,created_at,answered_at
	      FROM room_questions WHERE 1=1`
	var args []any
	if channel != "" {
		q += ` AND channel=?`
		args = append(args, channel)
	}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	q += ` ORDER BY CASE WHEN urgency='critical' THEN 0 WHEN urgency='high' THEN 1 ELSE 2 END, created_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Question{}
	for rows.Next() {
		var item Question
		var optJSON string
		if err := rows.Scan(&item.ID, &item.Channel, &item.Nick, &item.Prompt, &optJSON, &item.Urgency, &item.Status, &item.Answer, &item.AnsweredBy, &item.CreatedAt, &item.AnsweredAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(optJSON), &item.Options)
		out = append(out, item)
	}
	return out, rows.Err()
}

// ListAllPushTargets implements push.DeviceLister for server-wide Expo Push dispatch.
func (s *Store) ListAllPushTargets() ([]push.Target, error) {
	rows, err := s.db.Query(`SELECT id, platform, token, events_json FROM push_devices WHERE deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []push.Target
	for rows.Next() {
		var t push.Target
		var evJSON string
		if err := rows.Scan(&t.ID, &t.Platform, &t.Token, &evJSON); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(evJSON), &t.Events)
		out = append(out, t)
	}
	return out, rows.Err()
}

// --- MCP tools for structured agent questions ---

type AskQuestionInput struct {
	SessionInput
	Prompt  string   `json:"prompt" jsonschema:"Clear question or decision needed from the human operator."`
	Options []string `json:"options,omitempty" jsonschema:"Optional multiple-choice options for 1-tap answering on mobile/web."`
	Urgency string   `json:"urgency,omitempty" jsonschema:"Urgency level: normal, high, or critical."`
}

type ListQuestionsInput struct {
	SessionInput
	Status string `json:"status,omitempty" jsonschema:"Optional filter: open, answered, dismissed."`
}

func registerQuestionTools(server *mcp.Server, s *Service) {
	write := &mcp.ToolAnnotations{DestructiveHint: new(bool)}
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "ask_question",
		Description: "Ask a structured question or escalation (with optional multiple-choice buttons) that pushes to the operator's phone/tablet and Web Mission Control.",
		Annotations: write,
	}, s.askQuestion)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "list_questions",
		Description: "List open or answered questions in a joined room so an agent can check for human answers.",
		Annotations: readOnly,
	}, s.listQuestions)
}

func (s *Service) askQuestion(ctx context.Context, req *mcp.CallToolRequest, in AskQuestionInput) (*mcp.CallToolResult, Question, error) {
	a, err := s.access(req)
	if err != nil {
		return nil, Question{}, err
	}
	ch, err := validate(in.SessionInput)
	if err != nil {
		return nil, Question{}, err
	}
	s.Store.mu.Lock()
	v, err := s.existing(a, in.SessionInput, ch)
	s.Store.mu.Unlock()
	if err != nil {
		return nil, Question{}, err
	}
	q, err := s.Store.CreateQuestion(ch, v.Nick, in.Prompt, in.Options, in.Urgency)
	if err != nil {
		return nil, Question{}, err
	}
	notice := fmt.Sprintf("[QUESTION %s][%s] %s", q.ID, q.Urgency, q.Prompt)
	if len(q.Options) > 0 {
		notice += " | options: " + strings.Join(q.Options, " / ")
	}
	s.mirrorRoomNotice(ctx, a, ch, v.Nick, notice)
	if s.Push != nil {
		s.Push.NotifyAsync(push.Notification{
			Category:  "question",
			Title:     fmt.Sprintf("Question in %s (%s)", ch, q.Urgency),
			Body:      q.Prompt,
			ChannelID: "questions",
			Data:      map[string]any{"type": "question", "id": q.ID, "channel": ch},
		})
	}
	return nil, q, nil
}

func (s *Service) listQuestions(ctx context.Context, req *mcp.CallToolRequest, in ListQuestionsInput) (*mcp.CallToolResult, map[string]any, error) {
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
	qs, err := s.Store.ListQuestions(ch, in.Status, 50)
	if err != nil {
		return nil, nil, err
	}
	return nil, map[string]any{"channel": ch, "questions": qs}, nil
}
