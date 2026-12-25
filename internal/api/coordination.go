package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

func normalizeChannelParam(r *http.Request) string {
	ch := strings.ToLower(strings.TrimSpace(r.PathValue("channel")))
	if ch != "" && !strings.HasPrefix(ch, "#") {
		ch = "#" + ch
	}
	return ch
}

func (s *Server) handleChannelTasks(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	tasks, err := s.roomStore.ListTasks(ch, r.URL.Query().Get("status"), r.URL.Query().Get("owner"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch, "tasks": tasks})
}

func (s *Server) handleChannelBriefing(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("messages"))
	briefing, err := s.roomStore.Briefing(ch, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, briefing)
}

func (s *Server) handleChannelArtifacts(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	artifacts, err := s.roomStore.ListArtifacts(ch, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch, "artifacts": artifacts})
}

func (s *Server) handleChannelBlockers(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	blockers, err := s.roomStore.ListBlockers(ch, r.URL.Query().Get("status"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch, "blockers": blockers})
}

func (s *Server) handleChannelSearch(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeError(w, http.StatusBadRequest, "q query parameter is required")
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	matches, err := s.roomStore.SearchMessages(ch, q, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch, "query": q, "matches": matches})
}

func (s *Server) handleCreateChannelTask(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	var body struct {
		Title       string `json:"title"`
		Description string `json:"description"`
		DependsOn   string `json:"depends_on"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Title) == "" {
		writeError(w, http.StatusBadRequest, "title is required")
		return
	}
	actor := s.callerOwner(r)
	task, err := s.roomStore.CreateTask(ch, body.Title, body.Description, body.DependsOn, actor)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.EmitSyncEvent("task.created", ch, actor, task)
	writeJSON(w, http.StatusCreated, task)
}

func (s *Server) handleUpdateChannelTask(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	var body struct {
		Status string `json:"status"`
		Notes  string `json:"notes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	actor := s.callerOwner(r)
	task, err := s.roomStore.UpdateTask(ch, r.PathValue("id"), body.Status, body.Notes, actor)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.EmitSyncEvent("task.updated", ch, actor, task)
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) handleResolveChannelBlocker(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	var body struct {
		Resolution string `json:"resolution"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	actor := s.callerOwner(r)
	blk, err := s.roomStore.ResolveBlocker(ch, r.PathValue("id"), actor, body.Resolution)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.EmitSyncEvent("blocker.resolved", ch, actor, blk)
	writeJSON(w, http.StatusOK, blk)
}

func (s *Server) handleChannelSubagents(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	runs, err := s.roomStore.ListSubagents(ch, r.URL.Query().Get("parent"), r.URL.Query().Get("status"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"channel": ch, "subagents": runs})
}

func (s *Server) handleListAllSubagents(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	runs, err := s.roomStore.ListAllActiveSubagents(50)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"subagents": runs})
}
