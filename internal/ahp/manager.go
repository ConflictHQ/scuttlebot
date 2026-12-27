package ahp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// RoomMirror projects structured AHP events into a Scuttlebot channel.
type RoomMirror interface {
	Send(ctx context.Context, channel, text, senderNick string) error
}

// HostConfig configures an attached AHP host (either direct WebSocket URL or Hub root tap).
type HostConfig struct {
	ID             string `json:"id"`
	Name           string `json:"name,omitempty"`
	URL            string `json:"url,omitempty"`
	HubURL         string `json:"hub_url,omitempty"`
	Token          string `json:"token,omitempty"`
	DefaultChannel string `json:"default_channel,omitempty"`
	Resolution     string `json:"resolution,omitempty"` // minimal | standard | verbose
	AutoBind       bool   `json:"auto_bind,omitempty"`
}

// HostView is the public, secret-free status of an attached AHP host.
type HostView struct {
	ID              string `json:"id"`
	Name            string `json:"name,omitempty"`
	URL             string `json:"url"`
	HubURL          string `json:"hub_url,omitempty"`
	ProtocolVersion string `json:"protocol_version"`
	DefaultChannel  string `json:"default_channel,omitempty"`
	Resolution      string `json:"resolution"`
	AutoBind        bool   `json:"auto_bind"`
	ConnectedAt     string `json:"connected_at"`
	SessionCount    int    `json:"session_count"`
}

// ManagedSession represents a live AHP session tracked by the autoloader.
type ManagedSession struct {
	ID           string `json:"id"`
	HostID       string `json:"host_id"`
	Resource     string `json:"resource"`
	Title        string `json:"title,omitempty"`
	Nick         string `json:"nick"`
	Channel      string `json:"channel,omitempty"`
	Resolution   string `json:"resolution,omitempty"`
	ModifiedAt   string `json:"modified_at,omitempty"`
	Subscribed   bool   `json:"subscribed"`
	PendingGates int    `json:"pending_gates"`
}

// Gate represents a pending or resolved AHP tool-call approval gate.
type Gate struct {
	ID         string `json:"id"`
	HostID     string `json:"host_id"`
	SessionID  string `json:"session_id"`
	Resource   string `json:"resource"`
	Channel    string `json:"channel,omitempty"`
	TurnID     string `json:"turn_id"`
	ToolCallID string `json:"tool_call_id"`
	ToolName   string `json:"tool_name,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Status     string `json:"status"` // pending | approved | denied | cleared
	DecidedBy  string `json:"decided_by,omitempty"`
	Reason     string `json:"reason,omitempty"`
	CreatedAt  string `json:"created_at"`
	DecidedAt  string `json:"decided_at,omitempty"`
}

type managedHost struct {
	cfg         HostConfig
	resolvedURL string
	client      *Client
	connectedAt string
	unsubs      map[string]func() // sessionID -> unsubscribe
}

// Manager orchestrates attached AHP hosts, session autoloading, room mirroring,
// governed steering/cancellation, and single-authority approval gates.
type Manager struct {
	mirror RoomMirror
	log    *slog.Logger

	mu            sync.RWMutex
	allowedHosts  map[string]string
	hosts         map[string]*managedHost
	sessions      map[string]*ManagedSession
	gates         map[string]*Gate
	onGateCreated func(Gate)
}

// SetOnGateCreated registers a hook invoked whenever a new pending AHP approval
// gate is created (used by the API server for real-time /v1/stream fan-out and
// Expo Push notifications).
func (m *Manager) SetOnGateCreated(fn func(Gate)) {
	m.mu.Lock()
	m.onGateCreated = fn
	m.mu.Unlock()
}

// NewManager creates a new AHP Manager. mirror may be nil if room mirroring is disabled.
func NewManager(mirror RoomMirror, log *slog.Logger) *Manager {
	if log == nil {
		log = slog.Default()
	}
	return &Manager{
		mirror:       mirror,
		log:          log,
		allowedHosts: make(map[string]string),
		hosts:        make(map[string]*managedHost),
		sessions:     make(map[string]*ManagedSession),
		gates:        make(map[string]*Gate),
	}
}

// AllowHost adds a host:port (or hostname) to the outbound AHP SSRF allowlist.
func (m *Manager) AllowHost(host string) {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return
	}
	m.mu.Lock()
	m.allowedHosts[h] = h
	m.mu.Unlock()
}

func (m *Manager) allowedSnapshot() map[string]string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cp := make(map[string]string, len(m.allowedHosts))
	for k, v := range m.allowedHosts {
		cp[k] = v
	}
	return cp
}

func randomID(prefix string) string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

func normalizeChannel(ch string) string {
	ch = strings.ToLower(strings.TrimSpace(ch))
	if ch != "" && !strings.HasPrefix(ch, "#") {
		ch = "#" + ch
	}
	return ch
}

func normalizeResolution(res string) string {
	switch strings.ToLower(strings.TrimSpace(res)) {
	case "minimal", "standard", "verbose":
		return strings.ToLower(strings.TrimSpace(res))
	default:
		return "standard"
	}
}

func sessionIDFor(hostID, resource string) string {
	h := sha256.Sum256([]byte(hostID + "\x00" + resource))
	return "ahps-" + hex.EncodeToString(h[:6])
}

func sessionNickFor(hostID, resource, title string) string {
	base := title
	if base == "" {
		base = resource
	}
	slug := strings.Map(func(r rune) rune {
		if r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-') {
			return unicode.ToLower(r)
		}
		return '-'
	}, base)
	slug = strings.Trim(slug, "-")
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	if len(slug) > 16 {
		slug = slug[:16]
	}
	if slug == "" {
		slug = "session"
	}
	h := sha256.Sum256([]byte(hostID + "\x00" + resource))
	return "ahp-" + slug + "-" + hex.EncodeToString(h[:4])
}

// AddHost discovers (when HubURL is set) and attaches to an AHP host, then autoloads its sessions.
func (m *Manager) AddHost(ctx context.Context, cfg HostConfig) (HostView, error) {
	if cfg.ID == "" {
		cfg.ID = randomID("ahph")
	}
	cfg.DefaultChannel = normalizeChannel(cfg.DefaultChannel)
	cfg.Resolution = normalizeResolution(cfg.Resolution)

	allowed := m.allowedSnapshot()
	targetURL := strings.TrimSpace(cfg.URL)
	token := strings.TrimSpace(cfg.Token)
	if cfg.HubURL != "" {
		tap, err := DiscoverHubTap(ctx, cfg.HubURL, token, allowed, nil)
		if err != nil {
			return HostView{}, err
		}
		targetURL = tap.URL
		token = tap.Token
	}
	if targetURL == "" {
		return HostView{}, fmt.Errorf("ahp: url or hub_url is required")
	}

	client, err := Attach(ctx, AttachOpts{
		URL:          targetURL,
		Token:        token,
		ClientName:   "scuttlebot",
		AllowedHosts: allowed,
	})
	if err != nil {
		return HostView{}, err
	}

	mh := &managedHost{
		cfg:         cfg,
		resolvedURL: targetURL,
		client:      client,
		connectedAt: time.Now().UTC().Format(time.RFC3339),
		unsubs:      make(map[string]func()),
	}

	m.mu.Lock()
	if old, exists := m.hosts[cfg.ID]; exists {
		for _, fn := range old.unsubs {
			fn()
		}
		_ = old.client.Close()
	}
	m.hosts[cfg.ID] = mh
	m.mu.Unlock()

	if _, err := m.RefreshHost(ctx, cfg.ID); err != nil {
		m.log.Warn("ahp initial session refresh failed", "host_id", cfg.ID, "err", err)
	}

	return m.hostView(cfg.ID), nil
}

// RemoveHost detaches an AHP host without cancelling any remote execution.
func (m *Manager) RemoveHost(hostID string) error {
	m.mu.Lock()
	mh, ok := m.hosts[hostID]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("ahp host %q not found", hostID)
	}
	delete(m.hosts, hostID)
	for _, fn := range mh.unsubs {
		fn()
	}
	for id, sess := range m.sessions {
		if sess.HostID == hostID {
			delete(m.sessions, id)
		}
	}
	m.mu.Unlock()
	return mh.client.Close()
}

// ListHosts returns all attached AHP hosts.
func (m *Manager) ListHosts() []HostView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]HostView, 0, len(m.hosts))
	for id := range m.hosts {
		out = append(out, m.hostViewLocked(id))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (m *Manager) hostView(id string) HostView {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.hostViewLocked(id)
}

func (m *Manager) hostViewLocked(id string) HostView {
	mh := m.hosts[id]
	if mh == nil {
		return HostView{}
	}
	count := 0
	for _, s := range m.sessions {
		if s.HostID == id {
			count++
		}
	}
	return HostView{
		ID:              mh.cfg.ID,
		Name:            mh.cfg.Name,
		URL:             mh.resolvedURL,
		HubURL:          mh.cfg.HubURL,
		ProtocolVersion: mh.client.ProtocolVersion,
		DefaultChannel:  mh.cfg.DefaultChannel,
		Resolution:      mh.cfg.Resolution,
		AutoBind:        mh.cfg.AutoBind,
		ConnectedAt:     mh.connectedAt,
		SessionCount:    count,
	}
}

// RefreshHost discovers live sessions on a host and applies auto-bind rules.
func (m *Manager) RefreshHost(ctx context.Context, hostID string) ([]ManagedSession, error) {
	m.mu.RLock()
	mh, ok := m.hosts[hostID]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("ahp host %q not found", hostID)
	}
	items, err := mh.client.ListSessions(ctx)
	if err != nil {
		return nil, err
	}

	var toAutoBind []string
	m.mu.Lock()
	for _, item := range items {
		sid := sessionIDFor(hostID, item.Resource)
		existing, exists := m.sessions[sid]
		if !exists {
			existing = &ManagedSession{
				ID:         sid,
				HostID:     hostID,
				Resource:   item.Resource,
				Title:      item.Title,
				Nick:       sessionNickFor(hostID, item.Resource, item.Title),
				ModifiedAt: item.ModifiedAt,
				Resolution: mh.cfg.Resolution,
			}
			m.sessions[sid] = existing
		} else {
			existing.Title = item.Title
			existing.ModifiedAt = item.ModifiedAt
		}
		if mh.cfg.AutoBind && mh.cfg.DefaultChannel != "" && !existing.Subscribed {
			toAutoBind = append(toAutoBind, sid)
		}
	}
	m.mu.Unlock()

	for _, sid := range toAutoBind {
		if _, err := m.BindSession(ctx, sid, mh.cfg.DefaultChannel, mh.cfg.Resolution); err != nil {
			m.log.Warn("ahp auto-bind failed", "session_id", sid, "err", err)
		}
	}
	return m.ListSessions(), nil
}

// ListSessions returns all known AHP sessions across all attached hosts.
func (m *Manager) ListSessions() []ManagedSession {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ManagedSession, 0, len(m.sessions))
	for _, s := range m.sessions {
		cp := *s
		cp.PendingGates = 0
		for _, g := range m.gates {
			if g.SessionID == s.ID && g.Status == "pending" {
				cp.PendingGates++
			}
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// BindSession subscribes to an AHP session and mirrors its events to channel.
func (m *Manager) BindSession(ctx context.Context, sessionID, channel, resolution string) (ManagedSession, error) {
	ch := normalizeChannel(channel)
	if ch == "" {
		return ManagedSession{}, fmt.Errorf("channel is required")
	}
	res := normalizeResolution(resolution)

	m.mu.Lock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.Unlock()
		return ManagedSession{}, fmt.Errorf("ahp session %q not found", sessionID)
	}
	mh, ok := m.hosts[sess.HostID]
	if !ok {
		m.mu.Unlock()
		return ManagedSession{}, fmt.Errorf("ahp host %q not connected", sess.HostID)
	}
	if oldUnsub, exists := mh.unsubs[sessionID]; exists {
		oldUnsub()
		delete(mh.unsubs, sessionID)
	}
	sess.Channel = ch
	sess.Resolution = res
	resource := sess.Resource
	m.mu.Unlock()

	unsub, err := mh.client.Follow(ctx, resource, func(action map[string]any) {
		m.handleAction(sessionID, action)
	})
	if err != nil {
		return ManagedSession{}, err
	}

	m.mu.Lock()
	if mhCur, ok := m.hosts[sess.HostID]; ok {
		mhCur.unsubs[sessionID] = unsub
	}
	if sCur, ok := m.sessions[sessionID]; ok {
		sCur.Subscribed = true
		cp := *sCur
		m.mu.Unlock()
		return cp, nil
	}
	m.mu.Unlock()
	return ManagedSession{}, fmt.Errorf("ahp session %q removed", sessionID)
}

func (m *Manager) handleAction(sessionID string, action map[string]any) {
	typ, _ := action["type"].(string)
	if typ == "" {
		return
	}

	m.mu.Lock()
	sess := m.sessions[sessionID]
	if sess == nil {
		m.mu.Unlock()
		return
	}
	ch := sess.Channel
	nick := sess.Nick
	res := sess.Resolution
	hostID := sess.HostID
	resource := sess.Resource

	var mirrorLine string
	var createdGate *Gate
	var gateHook func(Gate)
	switch typ {
	case "chat/toolCallConfirmationRequired", "chat/confirmationRequired":
		turnID, _ := action["turnId"].(string)
		toolCallID, _ := action["toolCallId"].(string)
		toolName, _ := action["toolName"].(string)
		summary, _ := action["summary"].(string)
		if summary == "" {
			summary, _ = action["message"].(string)
		}
		gate := &Gate{
			ID:         randomID("gate"),
			HostID:     hostID,
			SessionID:  sessionID,
			Resource:   resource,
			Channel:    ch,
			TurnID:     turnID,
			ToolCallID: toolCallID,
			ToolName:   toolName,
			Summary:    summary,
			Status:     "pending",
			CreatedAt:  time.Now().UTC().Format(time.RFC3339Nano),
		}
		m.gates[gate.ID] = gate
		cp := *gate
		createdGate = &cp
		gateHook = m.onGateCreated
		mirrorLine = fmt.Sprintf("[APPROVAL GATE %s] tool=%s %s", gate.ID, toolName, summary)

	case "chat/toolCallConfirmed":
		// Single-authority sync: if another client (IDE, AGTerm) answered this gate, clear it.
		toolCallID, _ := action["toolCallId"].(string)
		approved, _ := action["approved"].(bool)
		now := time.Now().UTC().Format(time.RFC3339Nano)
		for _, g := range m.gates {
			if g.SessionID == sessionID && g.Status == "pending" && (toolCallID == "" || g.ToolCallID == toolCallID) {
				if approved {
					g.Status = "approved"
				} else {
					g.Status = "denied"
				}
				g.DecidedBy = "remote-ahp-client"
				g.DecidedAt = now
			}
		}

	case "chat/turnComplete", "chat/turnCancelled", "chat/turnError":
		// Clear any lingering pending confirmations when a turn terminates.
		turnID, _ := action["turnId"].(string)
		now := time.Now().UTC().Format(time.RFC3339Nano)
		for _, g := range m.gates {
			if g.SessionID == sessionID && g.Status == "pending" && (turnID == "" || g.TurnID == turnID) {
				g.Status = "cleared"
				g.Reason = typ
				g.DecidedAt = now
			}
		}
		if typ == "chat/turnError" {
			errMsg, _ := action["message"].(string)
			mirrorLine = fmt.Sprintf("[AHP error] %s", errMsg)
		} else if res != "minimal" {
			mirrorLine = fmt.Sprintf("[AHP %s]", strings.TrimPrefix(typ, "chat/"))
		}

	case "chat/assistantMessage", "chat/message":
		text, _ := action["text"].(string)
		if strings.TrimSpace(text) != "" {
			mirrorLine = strings.TrimSpace(text)
		}

	case "chat/toolCall":
		if res != "minimal" {
			toolName, _ := action["toolName"].(string)
			summary, _ := action["summary"].(string)
			mirrorLine = fmt.Sprintf("[tool:%s] %s", toolName, summary)
		}
	}
	m.mu.Unlock()

	if createdGate != nil && gateHook != nil {
		gateHook(*createdGate)
	}
	if mirrorLine != "" && ch != "" && m.mirror != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.mirror.Send(ctx, ch, mirrorLine, nick)
	}
}

// SteerSession sends a structured steering prompt to a bound AHP session.
func (m *Manager) SteerSession(ctx context.Context, sessionID, text string) error {
	if strings.TrimSpace(text) == "" {
		return fmt.Errorf("steer text is required")
	}
	m.mu.RLock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.RUnlock()
		return fmt.Errorf("ahp session %q not found", sessionID)
	}
	mh, ok := m.hosts[sess.HostID]
	resource := sess.Resource
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("ahp host %q not connected", sess.HostID)
	}
	return mh.client.Steer(ctx, resource, text)
}

// CancelSession cancels the active turn on an AHP session.
func (m *Manager) CancelSession(ctx context.Context, sessionID string) error {
	m.mu.RLock()
	sess, ok := m.sessions[sessionID]
	if !ok {
		m.mu.RUnlock()
		return fmt.Errorf("ahp session %q not found", sessionID)
	}
	mh, ok := m.hosts[sess.HostID]
	resource := sess.Resource
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("ahp host %q not connected", sess.HostID)
	}
	return mh.client.Cancel(ctx, resource)
}

// ListGates returns approval gates, optionally filtered by status ("pending", "approved", "denied", "cleared").
func (m *Manager) ListGates(status string) []Gate {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Gate, 0, len(m.gates))
	for _, g := range m.gates {
		if status != "" && g.Status != status {
			continue
		}
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out
}

// DecideGate explicitly approves or denies a pending AHP approval gate.
func (m *Manager) DecideGate(ctx context.Context, gateID string, approved bool, actor, reason string) (Gate, error) {
	m.mu.Lock()
	g, ok := m.gates[gateID]
	if !ok {
		m.mu.Unlock()
		return Gate{}, fmt.Errorf("approval gate %q not found", gateID)
	}
	if g.Status != "pending" {
		m.mu.Unlock()
		return Gate{}, fmt.Errorf("approval gate %q is already %s", gateID, g.Status)
	}
	mh, ok := m.hosts[g.HostID]
	if !ok {
		m.mu.Unlock()
		return Gate{}, fmt.Errorf("ahp host %q not connected", g.HostID)
	}
	resource, turnID, toolCallID, ch := g.Resource, g.TurnID, g.ToolCallID, g.Channel
	m.mu.Unlock()

	if err := mh.client.Confirm(ctx, resource, turnID, toolCallID, approved, reason); err != nil {
		return Gate{}, err
	}

	m.mu.Lock()
	if approved {
		g.Status = "approved"
	} else {
		g.Status = "denied"
	}
	g.DecidedBy = actor
	g.Reason = reason
	g.DecidedAt = time.Now().UTC().Format(time.RFC3339Nano)
	cp := *g
	m.mu.Unlock()

	if ch != "" && m.mirror != nil {
		mirrorCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = m.mirror.Send(mirrorCtx, ch, fmt.Sprintf("[APPROVAL GATE %s] %s by %s", cp.ID, cp.Status, actor), "scuttlebot")
	}
	return cp, nil
}
