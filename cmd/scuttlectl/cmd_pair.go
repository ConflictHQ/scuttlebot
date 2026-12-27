package main

import (
	"context"
	"flag"
	"fmt"
	"strings"

	"github.com/conflicthq/scuttlebot/internal/roommcp"
)

func cmdPair(args []string, baseURL, token string, jsonOut bool) error {
	fs := flag.NewFlagSet("scuttlectl pair", flag.ContinueOnError)
	name := fs.String("name", "", "label for the minted mobile API key")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cleanURL := strings.TrimRight(baseURL, "/")
	backend := &roommcp.HTTPBackend{URL: cleanURL, Token: token}
	var resp struct {
		KeyID    string `json:"key_id"`
		Name     string `json:"name"`
		URL      string `json:"url"`
		Token    string `json:"token"`
		DeepLink string `json:"deep_link"`
	}
	if err := backend.Call(context.Background(), "POST", "/v1/pair", map[string]string{
		"name":       *name,
		"public_url": cleanURL,
	}, &resp); err != nil {
		return err
	}
	if jsonOut {
		return encodeStdout(resp)
	}
	fmt.Printf("Paired mobile key: %s (%s)\n", resp.Name, resp.KeyID)
	fmt.Printf("Server URL:        %s\n", resp.URL)
	fmt.Printf("Deep link:         %s\n", resp.DeepLink)
	return nil
}
