package api

import (
	"encoding/json"
	"net/http"

	"github.com/conflicthq/scuttlebot/internal/ahp"
)

func (s *Server) handleListAHPHosts(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"hosts": s.ahpMgr.ListHosts()})
}

func (s *Server) handleAddAHPHost(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	var cfg ahp.HostConfig
	if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	view, err := s.ahpMgr.AddHost(r.Context(), cfg)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

func (s *Server) handleDeleteAHPHost(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	if err := s.ahpMgr.RemoveHost(r.PathValue("id")); err != nil {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"detached": true})
}

func (s *Server) handleRefreshAHPHost(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	sessions, err := s.ahpMgr.RefreshHost(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions})
}

func (s *Server) handleListAHPSessions(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": s.ahpMgr.ListSessions()})
}

func (s *Server) handleBindAHPSession(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	var body struct {
		Channel    string `json:"channel"`
		Resolution string `json:"resolution"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	sess, err := s.ahpMgr.BindSession(r.Context(), r.PathValue("id"), body.Channel, body.Resolution)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sess)
}

func (s *Server) handleSteerAHPSession(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if err := s.ahpMgr.SteerSession(r.Context(), r.PathValue("id"), body.Text); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"steered": true})
}

func (s *Server) handleCancelAHPSession(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	if err := s.ahpMgr.CancelSession(r.Context(), r.PathValue("id")); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": true})
}

func (s *Server) handleListAHPGates(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"gates": s.ahpMgr.ListGates(r.URL.Query().Get("status"))})
}

func (s *Server) handleDecideAHPGate(w http.ResponseWriter, r *http.Request) {
	if s.ahpMgr == nil {
		writeError(w, http.StatusServiceUnavailable, "ahp manager not enabled")
		return
	}
	var body struct {
		Approved bool   `json:"approved"`
		Reason   string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	actor := "operator"
	if key := s.apiKeys.Lookup(bearerToken(r)); key != nil && key.Name != "" {
		actor = key.Name
	}
	gate, err := s.ahpMgr.DecideGate(r.Context(), r.PathValue("id"), body.Approved, actor, body.Reason)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.EmitSyncEvent("ahp.gate.decided", gate.Channel, actor, gate)
	writeJSON(w, http.StatusOK, gate)
}
