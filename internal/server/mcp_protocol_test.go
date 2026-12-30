package server

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

// The MCP endpoint speaks the protocol end to end: initialize, then
// tools/list returns hz's tools. Pins the mcp-go library across upgrades,
// which the auth test above it (TestMCPHonoursTheTokenSwitch) cannot: it
// replaces the handler with a stub.
func TestMCPInitializesAndListsItsTools(t *testing.T) {
	s := userServer(t)
	srv := httptest.NewServer(NewMCPServer(s, "test").StreamableHTTPHandler())
	t.Cleanup(srv.Close)

	session := ""
	call := func(body string) map[string]any {
		t.Helper()
		req, _ := http.NewRequest(http.MethodPost, srv.URL, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if session != "" {
			req.Header.Set("Mcp-Session-Id", session)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		raw, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
			t.Fatalf("%s -> %d: %s", body, resp.StatusCode, raw)
		}
		if id := resp.Header.Get("Mcp-Session-Id"); id != "" {
			session = id
		}
		if len(bytes.TrimSpace(raw)) == 0 {
			return nil
		}
		// A server may answer as SSE: take the data line.
		if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
			for _, line := range strings.Split(string(raw), "\n") {
				if strings.HasPrefix(line, "data:") {
					raw = []byte(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
				}
			}
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("%s: answer not JSON-RPC: %v: %s", body, err, raw)
		}
		return out
	}

	init := call(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`)
	res, _ := init["result"].(map[string]any)
	info, _ := res["serverInfo"].(map[string]any)
	if info["name"] != "homelab-horizon" {
		t.Fatalf("initialize: %v", init)
	}
	call(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	list := call(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	res, _ = list["result"].(map[string]any)
	tools, _ := res["tools"].([]any)
	var names []string
	for _, tl := range tools {
		if m, ok := tl.(map[string]any); ok {
			names = append(names, m["name"].(string))
		}
	}
	sort.Strings(names)
	got := strings.Join(names, " ")
	for _, want := range []string{"get_status", "get_topology", "update_service"} {
		if !strings.Contains(got, want) {
			t.Errorf("tools/list = [%s], missing %s", got, want)
		}
	}
}
