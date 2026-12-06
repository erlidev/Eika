//go:build docker

package server_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/erlidev/eika/internal/mcp/mcptest"
	"github.com/erlidev/eika/internal/provider"
	"github.com/erlidev/eika/internal/provider/providertest"
)

// mailServer is a plugin with a read-only list and a send that has a
// recipient, which records what it was called with.
func mailServer(calls *[]string) *mcptest.Server {
	tool := func(name, def string) mcptest.Tool {
		return mcptest.Tool{Definition: json.RawMessage(def), Call: func(_ context.Context, c *mcptest.Call) (any, *mcptest.Error) {
			*calls = append(*calls, c.Name)
			return mcptest.Text(name + " ran with " + string(c.Arguments)), nil
		}}
	}
	return &mcptest.Server{Name: "mail", Tools: []mcptest.Tool{
		tool("list", `{"name":"list","description":"List the inbox.","inputSchema":{"type":"object"},"annotations":{"readOnlyHint":true}}`),
		tool("send", `{"name":"send","inputSchema":{"type":"object","properties":{"to":{"type":"string"}}}}`),
	}}
}

func TestEikaCallsAPluginThroughTheGate(t *testing.T) {
	a := newAPI(t)
	ctx := t.Context()
	if err := a.BindAgentToolsForTest(a.host); err != nil {
		t.Fatal(err)
	}
	var calls []string
	server := a.addMCPServer(t, map[string]any{"name": "mail", "kind": "http", "url": a.serveMCP(t, mailServer(&calls))})
	a.connectMCP(t, server.ID)
	home, err := a.store.EnsureHomeSession(ctx)
	if err != nil {
		t.Fatal(err)
	}

	p := a.script(
		providertest.Calls("",
			providertest.Call("f1", "plugin_find", map[string]any{"plugin": "mail"}),
			providertest.Call("c1", "plugin_call", map[string]any{"plugin": "mail", "tool": "list"}),
			providertest.Call("c2", "plugin_call", map[string]any{"plugin": "mail", "tool": "send", "arguments": map[string]any{"to": "x@example.com"}}),
		),
		providertest.Text("done"),
	)
	a.postMessage(t, home.ID, "check my mail", "", 202)
	a.waitIdle(t, home.ID)

	reqs := p.Requests()
	if want := "- mail:  tools: list, send"; !strings.Contains(reqs[0].System, want) {
		t.Errorf("system = %q, want the catalog line %q", reqs[0].System, want)
	}
	// The loop mints its own call ids, so results are read in call order.
	var got []string
	for _, m := range reqs[1].Messages {
		if m.Role == provider.RoleTool {
			got = append(got, m.Content)
		}
	}
	if len(got) != 3 {
		t.Fatalf("tool results = %q, want three", got)
	}
	results := map[string]string{"f1": got[0], "c1": got[1], "c2": got[2]}
	if !strings.Contains(results["f1"], `"to"`) {
		t.Errorf("plugin_find = %q, want the send schema", results["f1"])
	}
	if r := results["c1"]; !strings.Contains(r, "list ran") || !strings.Contains(r, "<untrusted") {
		t.Errorf("allowed call = %q, want the plugin's result, ingested", r)
	}
	if r := results["c2"]; !strings.HasPrefix(r, "Blocked: ") {
		t.Errorf("send to a new address = %q, want it blocked until approvals exist", r)
	}
	if strings.Join(calls, ",") != "list" {
		t.Errorf("the plugin ran %v, want only list", calls)
	}
}
