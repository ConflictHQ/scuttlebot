package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/conflicthq/scuttlebot/internal/llm"
	"github.com/conflicthq/scuttlebot/internal/roommcp"
)

// handleChannelSummarize generates an AI-synthesized room briefing using the
// configured LLM gateway, falling back cleanly to a deterministic summary when
// no LLM backend is configured.
func (s *Server) handleChannelSummarize(w http.ResponseWriter, r *http.Request) {
	if s.roomStore == nil {
		writeError(w, http.StatusServiceUnavailable, "coordination store not enabled")
		return
	}
	ch := normalizeChannelParam(r)
	if !s.requireScopedChannel(w, r, ch) {
		return
	}
	briefing, err := s.roomStore.Briefing(ch, 25)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}

	summary, source, model := s.synthesizeBriefing(r.Context(), briefing)
	writeJSON(w, http.StatusOK, map[string]any{
		"channel":  ch,
		"summary":  summary,
		"source":   source,
		"model":    model,
		"briefing": briefing,
	})
}

func (s *Server) synthesizeBriefing(ctx context.Context, b roommcp.RoomBriefing) (summary, source, model string) {
	if s.llmCfg != nil && len(s.llmCfg.Backends) > 0 {
		// Pick the first configured backend with an API key (or ollama).
		for _, bc := range s.llmCfg.Backends {
			if bc.APIKey == "" && bc.Backend != "ollama" {
				continue
			}
			prov, err := llm.New(llm.BackendConfig{
				Backend: bc.Backend,
				APIKey:  bc.APIKey,
				Model:   bc.Model,
				BaseURL: bc.BaseURL,
			})
			if err != nil {
				continue
			}
			prompt := buildBriefingPrompt(b)
			llmCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			text, err := prov.Summarize(llmCtx, prompt)
			cancel()
			if err == nil && strings.TrimSpace(text) != "" {
				return strings.TrimSpace(text), "llm:" + bc.Backend, bc.Model
			}
		}
	}
	return deterministicBriefing(b), "deterministic", ""
}

func buildBriefingPrompt(b roommcp.RoomBriefing) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "You are Scuttlebot Oracle. Produce a concise 4-bullet executive briefing for room %s covering: (1) Current Focus, (2) Active Tasks, (3) Open Blockers/Risks, (4) Recommended Next Action.\n\n", b.Channel)
	fmt.Fprintf(&sb, "Active tasks (%d):\n", len(b.ActiveTasks))
	for _, t := range b.ActiveTasks {
		fmt.Fprintf(&sb, "- [%s] %s (owner=%s)\n", t.Status, t.Title, t.OwnerNick)
	}
	fmt.Fprintf(&sb, "\nOpen blockers (%d):\n", len(b.OpenBlockers))
	for _, blk := range b.OpenBlockers {
		fmt.Fprintf(&sb, "- %s: %s\n", blk.Nick, blk.Summary)
	}
	fmt.Fprintf(&sb, "\nRecent handoffs (%d):\n", len(b.RecentHandoffs))
	for _, h := range b.RecentHandoffs {
		fmt.Fprintf(&sb, "- %s -> %s: %s\n", h.FromNick, h.ToTarget, h.Summary)
	}
	fmt.Fprintf(&sb, "\nRecent messages (%d):\n", len(b.RecentMessages))
	for _, m := range b.RecentMessages {
		fmt.Fprintf(&sb, "- <%s> %s\n", m.Nick, m.Text)
	}
	return sb.String()
}

func deterministicBriefing(b roommcp.RoomBriefing) string {
	var lines []string
	lines = append(lines, fmt.Sprintf("Room %s: %d active task(s), %d open blocker(s), %d recent handoff(s), %d artifact(s).",
		b.Channel, len(b.ActiveTasks), len(b.OpenBlockers), len(b.RecentHandoffs), len(b.RecentArtifact)))
	if len(b.OpenBlockers) > 0 {
		lines = append(lines, "Top blocker: "+b.OpenBlockers[0].Summary+" ("+b.OpenBlockers[0].Nick+")")
	}
	if len(b.ActiveTasks) > 0 {
		t := b.ActiveTasks[0]
		lines = append(lines, fmt.Sprintf("Latest active task: [%s] %s", t.Status, t.Title))
	}
	if len(b.RecentHandoffs) > 0 {
		h := b.RecentHandoffs[0]
		lines = append(lines, fmt.Sprintf("Latest handoff: %s -> %s: %s", h.FromNick, h.ToTarget, h.Summary))
	}
	return strings.Join(lines, "\n")
}
