// Package push dispatches real mobile push notifications via the Expo Push API
// (supporting both iOS APNs and Android FCM through ExponentPushToken[...]).
package push

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
)

const defaultExpoEndpoint = "https://exp.host/--/api/v2/push/send"

// Target is a registered push device token with its subscribed event categories.
type Target struct {
	ID       string
	Platform string
	Token    string
	Events   []string
}

// DeviceLister fetches active push targets from storage.
type DeviceLister interface {
	ListAllPushTargets() ([]Target, error)
}

// Notification is a high-signal alert pushed to mobile/tablet operators.
type Notification struct {
	Category  string // gate | question | blocker | mention | test
	Title     string
	Body      string
	ChannelID string         // Android notification channel: approvals | questions | escalations | mentions
	Priority  string         // high | default
	Data      map[string]any // deep-link routing payload
}

// Dispatcher sends Expo Push notifications asynchronously.
type Dispatcher struct {
	endpoint string
	client   *http.Client
	lister   DeviceLister
	log      *slog.Logger
}

// NewDispatcher creates a Dispatcher backed by lister.
func NewDispatcher(lister DeviceLister, log *slog.Logger) *Dispatcher {
	if log == nil {
		log = slog.Default()
	}
	return &Dispatcher{
		endpoint: defaultExpoEndpoint,
		client:   &http.Client{Timeout: 10 * time.Second},
		lister:   lister,
		log:      log,
	}
}

// SetEndpoint overrides the Expo Push API URL (used in tests).
func (d *Dispatcher) SetEndpoint(endpoint string) {
	if strings.TrimSpace(endpoint) != "" {
		d.endpoint = endpoint
	}
}

type expoMessage struct {
	To        string         `json:"to"`
	Title     string         `json:"title"`
	Body      string         `json:"body"`
	Sound     string         `json:"sound,omitempty"`
	Priority  string         `json:"priority,omitempty"`
	ChannelID string         `json:"channelId,omitempty"`
	Data      map[string]any `json:"data,omitempty"`
}

// NotifyAsync fans out a Notification in the background without blocking request handlers.
func (d *Dispatcher) NotifyAsync(n Notification) {
	if d == nil || d.lister == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		if _, err := d.Notify(ctx, n); err != nil {
			d.log.Warn("expo push dispatch failed", "category", n.Category, "err", err)
		}
	}()
}

// Notify sends a Notification to all matching registered push tokens and returns
// the count of messages accepted for delivery.
func (d *Dispatcher) Notify(ctx context.Context, n Notification) (int, error) {
	if d == nil || d.lister == nil {
		return 0, nil
	}
	targets, err := d.lister.ListAllPushTargets()
	if err != nil {
		return 0, err
	}
	var msgs []expoMessage
	for _, t := range targets {
		if strings.TrimSpace(t.Token) == "" {
			continue
		}
		if n.Category != "test" && len(t.Events) > 0 && !slices.Contains(t.Events, n.Category) {
			continue
		}
		prio := n.Priority
		if prio == "" {
			prio = "high"
		}
		chID := n.ChannelID
		if chID == "" {
			switch n.Category {
			case "gate":
				chID = "approvals"
			case "question":
				chID = "questions"
			case "blocker":
				chID = "escalations"
			default:
				chID = "mentions"
			}
		}
		msgs = append(msgs, expoMessage{
			To:        t.Token,
			Title:     n.Title,
			Body:      n.Body,
			Sound:     "default",
			Priority:  prio,
			ChannelID: chID,
			Data:      n.Data,
		})
	}
	if len(msgs) == 0 {
		return 0, nil
	}

	payload, err := json.Marshal(msgs)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := d.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("expo push returned HTTP %d", resp.StatusCode)
	}
	return len(msgs), nil
}
