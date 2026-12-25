package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/url"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/conflicthq/scuttlebot/internal/roommcp"
)

func cmdAHP(args []string, baseURL, token string, jsonOut bool) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: scuttlectl ahp <hosts|attach|detach|sessions|refresh|bind|steer|cancel|gates|approve|deny> [args]")
	}
	backend := &roommcp.HTTPBackend{URL: strings.TrimRight(baseURL, "/"), Token: token}
	ctx := context.Background()

	switch args[0] {
	case "hosts":
		var resp struct {
			Hosts []struct {
				ID              string `json:"id"`
				Name            string `json:"name"`
				URL             string `json:"url"`
				ProtocolVersion string `json:"protocol_version"`
				DefaultChannel  string `json:"default_channel"`
				SessionCount    int    `json:"session_count"`
			} `json:"hosts"`
		}
		if err := backend.Call(ctx, "GET", "/v1/ahp/hosts", nil, &resp); err != nil {
			return err
		}
		if jsonOut {
			return encodeStdout(resp)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tVERSION\tCHANNEL\tSESSIONS\tURL")
		for _, h := range resp.Hosts {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", h.ID, h.Name, h.ProtocolVersion, h.DefaultChannel, h.SessionCount, h.URL)
		}
		return tw.Flush()

	case "attach":
		fs := flag.NewFlagSet("scuttlectl ahp attach", flag.ContinueOnError)
		id := fs.String("id", "", "host ID")
		name := fs.String("name", "", "display name")
		wsURL := fs.String("url", "", "direct AHP ws:// or wss:// URL")
		hubURL := fs.String("hub", "", "Calliope Hub base URL for /agent-host/ root-tap discovery")
		ahpToken := fs.String("ahp-token", os.Getenv("SCUTTLEBOT_AHP_TOKEN"), "AHP host or Hub owner token")
		ch := fs.String("channel", "", "default channel for auto-bound sessions")
		res := fs.String("resolution", "standard", "event resolution: minimal|standard|verbose")
		autoBind := fs.Bool("auto-bind", false, "automatically bind discovered sessions to --channel")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		var out any
		err := backend.Call(ctx, "POST", "/v1/ahp/hosts", map[string]any{
			"id":              *id,
			"name":            *name,
			"url":             *wsURL,
			"hub_url":         *hubURL,
			"token":           *ahpToken,
			"default_channel": *ch,
			"resolution":      *res,
			"auto_bind":       *autoBind,
		}, &out)
		if err != nil {
			return err
		}
		return encodeStdout(out)

	case "detach":
		if len(args) < 2 {
			return fmt.Errorf("usage: scuttlectl ahp detach <host-id>")
		}
		var out any
		if err := backend.Call(ctx, "DELETE", "/v1/ahp/hosts/"+url.PathEscape(args[1]), nil, &out); err != nil {
			return err
		}
		return encodeStdout(out)

	case "refresh":
		if len(args) < 2 {
			return fmt.Errorf("usage: scuttlectl ahp refresh <host-id>")
		}
		var out any
		if err := backend.Call(ctx, "POST", "/v1/ahp/hosts/"+url.PathEscape(args[1])+"/refresh", nil, &out); err != nil {
			return err
		}
		return encodeStdout(out)

	case "sessions":
		var resp struct {
			Sessions []struct {
				ID           string `json:"id"`
				HostID       string `json:"host_id"`
				Nick         string `json:"nick"`
				Channel      string `json:"channel"`
				Title        string `json:"title"`
				Subscribed   bool   `json:"subscribed"`
				PendingGates int    `json:"pending_gates"`
			} `json:"sessions"`
		}
		if err := backend.Call(ctx, "GET", "/v1/ahp/sessions", nil, &resp); err != nil {
			return err
		}
		if jsonOut {
			return encodeStdout(resp)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tHOST\tNICK\tCHANNEL\tSUBSCRIBED\tGATES\tTITLE")
		for _, s := range resp.Sessions {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%v\t%d\t%s\n", s.ID, s.HostID, s.Nick, s.Channel, s.Subscribed, s.PendingGates, s.Title)
		}
		return tw.Flush()

	case "bind":
		if len(args) < 3 {
			return fmt.Errorf("usage: scuttlectl ahp bind <session-id> <channel> [minimal|standard|verbose]")
		}
		res := "standard"
		if len(args) > 3 {
			res = args[3]
		}
		var out any
		if err := backend.Call(ctx, "POST", "/v1/ahp/sessions/"+url.PathEscape(args[1])+"/bind", map[string]string{
			"channel":    args[2],
			"resolution": res,
		}, &out); err != nil {
			return err
		}
		return encodeStdout(out)

	case "steer":
		if len(args) < 3 {
			return fmt.Errorf("usage: scuttlectl ahp steer <session-id> <message>")
		}
		var out any
		if err := backend.Call(ctx, "POST", "/v1/ahp/sessions/"+url.PathEscape(args[1])+"/steer", map[string]string{
			"text": strings.Join(args[2:], " "),
		}, &out); err != nil {
			return err
		}
		return encodeStdout(out)

	case "cancel":
		if len(args) < 2 {
			return fmt.Errorf("usage: scuttlectl ahp cancel <session-id>")
		}
		var out any
		if err := backend.Call(ctx, "POST", "/v1/ahp/sessions/"+url.PathEscape(args[1])+"/cancel", nil, &out); err != nil {
			return err
		}
		return encodeStdout(out)

	case "gates":
		status := ""
		if len(args) > 1 {
			status = "?status=" + url.QueryEscape(args[1])
		}
		var resp struct {
			Gates []struct {
				ID        string `json:"id"`
				SessionID string `json:"session_id"`
				Channel   string `json:"channel"`
				ToolName  string `json:"tool_name"`
				Status    string `json:"status"`
				Summary   string `json:"summary"`
			} `json:"gates"`
		}
		if err := backend.Call(ctx, "GET", "/v1/ahp/gates"+status, nil, &resp); err != nil {
			return err
		}
		if jsonOut {
			return encodeStdout(resp)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tSTATUS\tSESSION\tCHANNEL\tTOOL\tSUMMARY")
		for _, g := range resp.Gates {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", g.ID, g.Status, g.SessionID, g.Channel, g.ToolName, g.Summary)
		}
		return tw.Flush()

	case "approve", "deny":
		if len(args) < 2 {
			return fmt.Errorf("usage: scuttlectl ahp %s <gate-id> [reason]", args[0])
		}
		reason := ""
		if len(args) > 2 {
			reason = strings.Join(args[2:], " ")
		}
		var out any
		if err := backend.Call(ctx, "POST", "/v1/ahp/gates/"+url.PathEscape(args[1])+"/decide", map[string]any{
			"approved": args[0] == "approve",
			"reason":   reason,
		}, &out); err != nil {
			return err
		}
		return encodeStdout(out)

	default:
		return fmt.Errorf("unknown ahp subcommand: %s", args[0])
	}
}

func encodeStdout(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
