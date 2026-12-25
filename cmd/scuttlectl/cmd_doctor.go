package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/conflicthq/scuttlebot/internal/roommcp"
)

type doctorCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	MS     int64  `json:"ms"`
}

type doctorReport struct {
	URL    string        `json:"url"`
	OK     bool          `json:"ok"`
	Checks []doctorCheck `json:"checks"`
}

func cmdDoctor(args []string, baseURL, token string, explicitURL, jsonOut bool) error {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	fs := flag.NewFlagSet("scuttlectl doctor", flag.ContinueOnError)
	profilePath := fs.String("profile", filepath.Join(configDir, "scuttlebot", "client.json"), "native connection profile")
	timeout := fs.Duration("timeout", 15*time.Second, "per-check timeout")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}

	var profile nativeProfile
	if data, err := os.ReadFile(*profilePath); err == nil {
		if err := json.Unmarshal(data, &profile); err != nil {
			return fmt.Errorf("invalid connection profile: %w", err)
		}
	}
	if explicitURL || profile.URL == "" {
		profile.URL = baseURL
	}
	if token != "" {
		profile.Token = token
	}
	profile.URL = strings.TrimRight(profile.URL, "/")
	if profile.Token == "" {
		return fmt.Errorf("API token required (run `scuttlectl --url https://your-server connect` or set SCUTTLEBOT_TOKEN)")
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	report := runDoctor(ctx, profile.URL, profile.Token)

	if jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return err
		}
	} else {
		fmt.Printf("Scuttlebot Doctor — %s\n", report.URL)
		for _, c := range report.Checks {
			mark := "OK"
			if !c.OK {
				mark = "FAIL"
			}
			fmt.Printf("  [%-4s] %-16s (%dms) %s\n", mark, c.Name, c.MS, c.Detail)
		}
	}
	if !report.OK {
		return fmt.Errorf("one or more doctor checks failed")
	}
	return nil
}

func runDoctor(ctx context.Context, baseURL, token string) doctorReport {
	report := doctorReport{URL: baseURL, OK: true}
	backend := &roommcp.HTTPBackend{URL: baseURL, Token: token}

	// 1. Daemon status
	start := time.Now()
	var status struct {
		Status string `json:"status"`
		Uptime string `json:"uptime"`
		Agents int    `json:"agents"`
	}
	if err := backend.Call(ctx, "GET", "/v1/status", nil, &status); err != nil {
		report.Checks = append(report.Checks, doctorCheck{Name: "api.status", OK: false, Detail: err.Error(), MS: time.Since(start).Milliseconds()})
		report.OK = false
	} else {
		report.Checks = append(report.Checks, doctorCheck{
			Name:   "api.status",
			OK:     true,
			Detail: fmt.Sprintf("status=%s uptime=%s agents=%d", status.Status, status.Uptime, status.Agents),
			MS:     time.Since(start).Milliseconds(),
		})
	}

	// 2. Channels API
	start = time.Now()
	var chResp struct {
		Channels []string `json:"channels"`
	}
	if err := backend.Call(ctx, "GET", "/v1/channels", nil, &chResp); err != nil {
		report.Checks = append(report.Checks, doctorCheck{Name: "api.channels", OK: false, Detail: err.Error(), MS: time.Since(start).Milliseconds()})
		report.OK = false
	} else {
		report.Checks = append(report.Checks, doctorCheck{
			Name:   "api.channels",
			OK:     true,
			Detail: fmt.Sprintf("%d channels accessible", len(chResp.Channels)),
			MS:     time.Since(start).Milliseconds(),
		})
	}

	// 3. Streamable HTTP /mcp handshake + list_rooms
	start = time.Now()
	remote, err := roommcp.ConnectRemote(ctx, baseURL, token)
	if err != nil {
		report.Checks = append(report.Checks, doctorCheck{Name: "mcp.streamable", OK: false, Detail: err.Error(), MS: time.Since(start).Milliseconds()})
		report.OK = false
	} else {
		rooms, listErr := remote.ListRooms(ctx)
		_ = remote.Close()
		if listErr != nil {
			report.Checks = append(report.Checks, doctorCheck{Name: "mcp.streamable", OK: false, Detail: listErr.Error(), MS: time.Since(start).Milliseconds()})
			report.OK = false
		} else {
			report.Checks = append(report.Checks, doctorCheck{
				Name:   "mcp.streamable",
				OK:     true,
				Detail: fmt.Sprintf("connected to /mcp (%d rooms visible)", len(rooms)),
				MS:     time.Since(start).Milliseconds(),
			})
		}
	}

	return report
}
