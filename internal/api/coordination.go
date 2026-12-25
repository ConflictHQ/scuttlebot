package api

import (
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
