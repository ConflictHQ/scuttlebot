// Package ahp implements an Agent Host Protocol (AHP 0.9.0 / 1.0.0 / 0.6.0)
// WebSocket JSON-RPC 2.0 client, Hub root-tap discovery, session autoloader,
// room mirror, and single-authority approval gate manager.
package ahp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// SupportedVersions lists AHP wire generations supported by this client,
// ordered by preference.
var SupportedVersions = []string{"0.9.0", "1.0.0", "0.6.0"}

// RootChannel is the AHP root subscription channel for session listing.
const RootChannel = "ahp-root://"

// FallbackReason categorizes explicit AHP refusal/unavailable outcomes.
type FallbackReason string

const (
	ReasonDisabled    FallbackReason = "disabled"
	ReasonAuth        FallbackReason = "auth"
	ReasonVersion     FallbackReason = "version"
	ReasonUnreachable FallbackReason = "unreachable"
	ReasonUnentitled  FallbackReason = "unentitled"
)

// RefusalError represents a structured, fail-closed AHP refusal.
type RefusalError struct {
	Reason FallbackReason `json:"reason"`
	Detail string         `json:"detail"`
}

func (e *RefusalError) Error() string {
	return fmt.Sprintf("ahp %s: %s", e.Reason, e.Detail)
}

// IsDisabled reports whether AHP is explicitly disabled via CALLIOPE_AHP.
func IsDisabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("CALLIOPE_AHP")))
	return v == "off" || v == "0" || v == "false" || v == "disabled"
}

// DefaultChatURI returns the canonical AHP default chat channel URI for a session.
func DefaultChatURI(session string) string {
	return "ahp-chat://default/" + base64.RawURLEncoding.EncodeToString([]byte(session))
}

// HubTap describes a discovered Calliope Hub AHP root tap.
type HubTap struct {
	URL                 string `json:"url"`
	Token               string `json:"token,omitempty"`
	ProtocolVersion     string `json:"protocol_version,omitempty"`
	ProtocolNegotiation string `json:"protocol_negotiation,omitempty"`
}

// ValidateEndpoint parses rawURL, enforces allowedSchemes, rejects credentials
// and cloud metadata addresses, and (when allowedHosts is non-empty) requires
// the host to match an explicitly allowlisted host entry, returning a
// server-constructed URL using the allowlisted host string.
func ValidateEndpoint(rawURL string, allowedSchemes []string, allowedHosts map[string]string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" || u.User != nil {
		return "", &RefusalError{Reason: ReasonUnreachable, Detail: "invalid endpoint URL"}
	}
	scheme := strings.ToLower(u.Scheme)
	var cleanScheme string
	for _, s := range allowedSchemes {
		if scheme == s {
			cleanScheme = s
			break
		}
	}
	if cleanScheme == "" {
		return "", &RefusalError{Reason: ReasonUnreachable, Detail: "unsupported URL scheme"}
	}
	hostname := strings.ToLower(u.Hostname())
	if strings.HasPrefix(hostname, "169.254.") || strings.HasPrefix(hostname, "fe80:") || hostname == "metadata.google.internal" {
		return "", &RefusalError{Reason: ReasonUnreachable, Detail: "link-local/metadata host blocked"}
	}
	if len(allowedHosts) == 0 {
		return "", &RefusalError{Reason: ReasonUnentitled, Detail: "no AHP hosts allowlisted (configure SCUTTLEBOT_AHP_ALLOWED_HOSTS)"}
	}
	canonicalHost, ok := allowedHosts[strings.ToLower(u.Host)]
	if !ok {
		return "", &RefusalError{Reason: ReasonUnentitled, Detail: fmt.Sprintf("host %q is not in AHP allowlist", u.Host)}
	}
	clean := url.URL{
		Scheme: cleanScheme,
		Host:   canonicalHost,
		Path:   u.Path,
	}
	return clean.String(), nil
}

// DiscoverHubTap queries GET /agent-host/status on an allowlisted Hub without spawning a host.
func DiscoverHubTap(ctx context.Context, hubURL, token string, allowedHosts map[string]string, httpClient *http.Client) (*HubTap, error) {
	if IsDisabled() {
		return nil, &RefusalError{Reason: ReasonDisabled, Detail: "CALLIOPE_AHP is off"}
	}
	if strings.TrimSpace(hubURL) == "" || strings.TrimSpace(token) == "" {
		return nil, &RefusalError{Reason: ReasonAuth, Detail: "Hub URL and owner token are required"}
	}
	cleanBase, err := ValidateEndpoint(hubURL, []string{"https", "http"}, allowedHosts)
	if err != nil {
		return nil, err
	}
	root, _ := url.Parse(cleanBase)
	root.Path = "/agent-host/"
	statusURL := (&url.URL{Scheme: root.Scheme, Host: root.Host, Path: "/agent-host/status"}).String()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, statusURL, nil)
	if err != nil {
		return nil, &RefusalError{Reason: ReasonUnreachable, Detail: err.Error()}
	}
	req.Header.Set("Authorization", "token "+token)

	cli := httpClient
	if cli == nil {
		cli = &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	resp, err := cli.Do(req)
	if err != nil {
		return nil, &RefusalError{Reason: ReasonUnreachable, Detail: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, &RefusalError{Reason: ReasonAuth, Detail: "Hub refused the credential"}
	}
	var body struct {
		Enabled             bool     `json:"enabled"`
		Endpoint            string   `json:"endpoint"`
		Reason              string   `json:"reason"`
		ProtocolVersions    []string `json:"protocolVersions"`
		ProtocolNegotiation string   `json:"protocolNegotiation"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if resp.StatusCode != http.StatusOK || !body.Enabled || body.Endpoint != "/agent-host/" {
		reason := ReasonUnreachable
		switch FallbackReason(body.Reason) {
		case ReasonDisabled, ReasonUnentitled, ReasonAuth:
			reason = FallbackReason(body.Reason)
		default:
			if resp.StatusCode == http.StatusForbidden {
				reason = ReasonAuth
			}
		}
		return nil, &RefusalError{Reason: reason, Detail: fmt.Sprintf("Hub tap answered HTTP %d", resp.StatusCode)}
	}

	if root.Scheme == "https" {
		root.Scheme = "wss"
	} else {
		root.Scheme = "ws"
	}
	if body.ProtocolNegotiation == "upstream" {
		return &HubTap{
			URL:                 root.String(),
			Token:               token,
			ProtocolNegotiation: "upstream",
		}, nil
	}
	var chosen string
	for _, v := range SupportedVersions {
		if slices.Contains(body.ProtocolVersions, v) {
			chosen = v
			break
		}
	}
	if chosen == "" {
		return nil, &RefusalError{Reason: ReasonVersion, Detail: "Hub tap offers no supported AHP version"}
	}
	return &HubTap{
		URL:             root.String(),
		Token:           token,
		ProtocolVersion: chosen,
	}, nil
}

// SessionSummary is a session item returned by AHP listSessions.
type SessionSummary struct {
	Resource   string `json:"resource"`
	Title      string `json:"title,omitempty"`
	ModifiedAt string `json:"modifiedAt,omitempty"`
}

// ActionHandler receives structured AHP chat/session actions.
type ActionHandler func(action map[string]any, channel string)

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc,omitempty"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// AttachOpts configures an outbound AHP WebSocket attachment.
type AttachOpts struct {
	URL          string
	Token        string
	ClientName   string
	Timeout      time.Duration
	AllowedHosts map[string]string
}

// Client is a live AHP JSON-RPC 2.0 WebSocket client.
type Client struct {
	ProtocolVersion string

	conn    *websocket.Conn
	writeMu sync.Mutex
	nextID  atomic.Int64
	seq     atomic.Int64

	pendingMu sync.Mutex
	pending   map[int64]chan rpcMessage

	listMu    sync.RWMutex
	listeners map[int64]ActionHandler
	nextLisID atomic.Int64

	done      chan struct{}
	closeOnce sync.Once
}

// Attach connects to an AHP WebSocket endpoint and performs version negotiation.
func Attach(ctx context.Context, opts AttachOpts) (*Client, error) {
	if IsDisabled() {
		return nil, &RefusalError{Reason: ReasonDisabled, Detail: "CALLIOPE_AHP is off"}
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cleanURL, err := ValidateEndpoint(opts.URL, []string{"wss", "ws"}, opts.AllowedHosts)
	if err != nil {
		return nil, err
	}
	var headers http.Header
	if opts.Token != "" {
		headers = http.Header{"Authorization": []string{"token " + opts.Token}}
	}
	conn, resp, err := websocket.Dial(dialCtx, cleanURL, &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		if resp != nil && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) {
			return nil, &RefusalError{Reason: ReasonAuth, Detail: fmt.Sprintf("HTTP %d", resp.StatusCode)}
		}
		return nil, &RefusalError{Reason: ReasonUnreachable, Detail: err.Error()}
	}
	conn.SetReadLimit(4 << 20) // 4 MiB for diffs/tool payloads

	clientName := opts.ClientName
	if clientName == "" {
		clientName = "scuttlebot"
	}
	initID := int64(0)
	initPayload, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      initID,
		"method":  "initialize",
		"params": map[string]any{
			"channel":              RootChannel,
			"protocolVersions":     SupportedVersions,
			"clientId":             fmt.Sprintf("%s-%d-%d", clientName, os.Getpid(), time.Now().UnixMilli()),
			"clientInfo":           map[string]string{"name": clientName, "version": "2.0.0"},
			"initialSubscriptions": []string{RootChannel},
		},
	})
	if err := conn.Write(dialCtx, websocket.MessageText, initPayload); err != nil {
		_ = conn.Close(websocket.StatusInternalError, "init write failed")
		return nil, &RefusalError{Reason: ReasonUnreachable, Detail: err.Error()}
	}
	_, raw, err := conn.Read(dialCtx)
	if err != nil {
		_ = conn.Close(websocket.StatusInternalError, "init read failed")
		return nil, &RefusalError{Reason: ReasonUnreachable, Detail: err.Error()}
	}
	var initResp rpcMessage
	if err := json.Unmarshal(raw, &initResp); err != nil {
		_ = conn.Close(websocket.StatusProtocolError, "invalid init json")
		return nil, &RefusalError{Reason: ReasonUnreachable, Detail: err.Error()}
	}
	if initResp.Error != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "init error")
		if initResp.Error.Code == -32005 {
			return nil, &RefusalError{Reason: ReasonVersion, Detail: initResp.Error.Message}
		}
		return nil, &RefusalError{Reason: ReasonUnreachable, Detail: initResp.Error.Message}
	}
	var res struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(initResp.Result, &res)
	if !slices.Contains(SupportedVersions, res.ProtocolVersion) {
		_ = conn.Close(websocket.StatusNormalClosure, "unsupported version")
		return nil, &RefusalError{Reason: ReasonVersion, Detail: fmt.Sprintf("host answered %q", res.ProtocolVersion)}
	}

	c := &Client{
		ProtocolVersion: res.ProtocolVersion,
		conn:            conn,
		pending:         make(map[int64]chan rpcMessage),
		listeners:       make(map[int64]ActionHandler),
		done:            make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

func (c *Client) readLoop() {
	defer func() {
		close(c.done)
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
	}()
	for {
		_, raw, err := c.conn.Read(context.Background())
		if err != nil {
			return
		}
		var msg rpcMessage
		if err := json.Unmarshal(raw, &msg); err != nil {
			continue
		}
		if msg.ID != nil {
			c.pendingMu.Lock()
			ch, ok := c.pending[*msg.ID]
			if ok {
				delete(c.pending, *msg.ID)
			}
			c.pendingMu.Unlock()
			if ok {
				ch <- msg
				close(ch)
			}
			continue
		}
		if msg.Method == "action" && len(msg.Params) > 0 {
			var p struct {
				Channel string         `json:"channel"`
				Action  map[string]any `json:"action"`
			}
			if err := json.Unmarshal(msg.Params, &p); err == nil && p.Action != nil {
				c.listMu.RLock()
				for _, fn := range c.listeners {
					fn(p.Action, p.Channel)
				}
				c.listMu.RUnlock()
			}
		}
	}
}

// Call sends a JSON-RPC request and waits for the matching response.
func (c *Client) Call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcMessage, 1)
	c.pendingMu.Lock()
	c.pending[id] = ch
	c.pendingMu.Unlock()

	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return nil, err
	}
	c.writeMu.Lock()
	err = c.conn.Write(ctx, websocket.MessageText, payload)
	c.writeMu.Unlock()
	if err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("ahp: connection closed")
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("ahp %s: %s", method, strings.SplitN(resp.Error.Message, "\n", 2)[0])
		}
		return resp.Result, nil
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		return nil, errors.New("ahp: connection closed")
	}
}

// Dispatch sends a fire-and-forget dispatchAction notification to a channel.
func (c *Client) Dispatch(ctx context.Context, channel string, action map[string]any) error {
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "dispatchAction",
		"params": map[string]any{
			"channel":   channel,
			"clientSeq": c.seq.Add(1),
			"action":    action,
		},
	})
	if err != nil {
		return err
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.conn.Write(ctx, websocket.MessageText, payload)
}

// ListSessions lists live sessions on the AHP host.
func (c *Client) ListSessions(ctx context.Context) ([]SessionSummary, error) {
	raw, err := c.Call(ctx, "listSessions", map[string]any{"channel": RootChannel})
	if err != nil {
		return nil, err
	}
	var out struct {
		Items []SessionSummary `json:"items"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// Follow subscribes to a session and its default chat channel.
func (c *Client) Follow(ctx context.Context, session string, onAction func(action map[string]any)) (func(), error) {
	chat := DefaultChatURI(session)
	lisID := c.nextLisID.Add(1)
	c.listMu.Lock()
	c.listeners[lisID] = func(action map[string]any, channel string) {
		if channel == chat || channel == session {
			onAction(action)
		}
	}
	c.listMu.Unlock()

	if _, err := c.Call(ctx, "subscribe", map[string]any{"channel": session}); err != nil {
		c.removeListener(lisID)
		return nil, err
	}
	if _, err := c.Call(ctx, "subscribe", map[string]any{"channel": chat}); err != nil {
		c.removeListener(lisID)
		return nil, err
	}
	return func() { c.removeListener(lisID) }, nil
}

func (c *Client) removeListener(id int64) {
	c.listMu.Lock()
	delete(c.listeners, id)
	c.listMu.Unlock()
}

// Confirm dispatches an explicit tool-call confirmation decision.
func (c *Client) Confirm(ctx context.Context, session, turnID, toolCallID string, approved bool, reason string) error {
	action := map[string]any{
		"type":       "chat/toolCallConfirmed",
		"turnId":     turnID,
		"toolCallId": toolCallID,
		"approved":   approved,
	}
	if approved {
		action["confirmed"] = "user-action"
	} else {
		if reason == "" {
			reason = "denied"
		}
		action["reason"] = reason
	}
	return c.Dispatch(ctx, DefaultChatURI(session), action)
}

// Steer sends a structured operator instruction to an AHP session.
func (c *Client) Steer(ctx context.Context, session, text string) error {
	return c.Dispatch(ctx, DefaultChatURI(session), map[string]any{
		"type": "chat/sendMessage",
		"text": text,
	})
}

// Cancel cancels the currently active turn in an AHP session.
func (c *Client) Cancel(ctx context.Context, session string) error {
	return c.Dispatch(ctx, DefaultChatURI(session), map[string]any{
		"type": "chat/cancelTurn",
	})
}

// Close closes the underlying WebSocket connection.
func (c *Client) Close() error {
	var err error
	c.closeOnce.Do(func() {
		err = c.conn.Close(websocket.StatusNormalClosure, "client closing")
	})
	return err
}
