package builtin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/erlidev/eika/internal/tool"
)

// PluginTool is one tool of one plugin, as plugin_find shows it.
type PluginTool struct {
	Plugin      string
	Name        string
	Description string
	Schema      json.RawMessage
}

// Plugins is what plugin_find and plugin_call reach: the server, which owns
// the MCP pool and the gate.
type Plugins interface {
	// PluginTools returns the tools of the enabled plugins, in plugin and
	// tool order.
	PluginTools(ctx context.Context) ([]PluginTool, error)
	// CallPlugin decides a call through the gate, runs it and returns the
	// result. A result whose SourceURL is set came from the plugin, and the
	// loop ingests it.
	CallPlugin(ctx context.Context, cc tool.CallContext, plugin, name string, args json.RawMessage) (tool.Result, error)
}

const maxPluginMatches = 10

// pluginFindTool is plugin_find: a tool's description and input schema reach
// the model as text in a result, never in the tools array, so connecting a
// plugin never changes a session's tools.
type pluginFindTool struct{ plugins Plugins }

func (pluginFindTool) Name() string   { return "plugin_find" }
func (pluginFindTool) Standalone()    {}
func (pluginFindTool) AgentOnly()     {}
func (pluginFindTool) ReadOnly() bool { return true }
func (pluginFindTool) Description() string {
	return "Show plugin tools with their descriptions and input schemas, to learn the arguments before plugin_call. Give plugin to list its tools, query to search names and descriptions, or both."
}

func (pluginFindTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"plugin":{"type":"string","description":"Plugin name, as the plugin catalog lists it."},` +
		`"query":{"type":"string","description":"Words to find in tool names and descriptions; up to 10 matches."}},` +
		`"additionalProperties":false}`)
}

func (t pluginFindTool) Call(ctx context.Context, _ tool.CallContext, raw json.RawMessage) (tool.Result, error) {
	if t.plugins == nil {
		return tool.Errorf("plugin_find: plugins unavailable"), nil
	}
	var args struct {
		Plugin string `json:"plugin"`
		Query  string `json:"query"`
	}
	if len(raw) > 0 && json.Unmarshal(raw, &args) != nil {
		return tool.Errorf("plugin_find: the arguments must be an object with optional plugin and query strings"), nil
	}
	tools, err := t.plugins.PluginTools(ctx)
	if err != nil {
		return tool.Result{}, err
	}
	q := strings.ToLower(strings.TrimSpace(args.Query))
	var b strings.Builder
	n := 0
	for _, pt := range tools {
		if args.Plugin != "" && pt.Plugin != args.Plugin {
			continue
		}
		if q != "" && !strings.Contains(strings.ToLower(pt.Name), q) && !strings.Contains(strings.ToLower(pt.Description), q) {
			continue
		}
		if n == maxPluginMatches {
			b.WriteString("(more tools match; narrow the query)\n")
			break
		}
		n++
		fmt.Fprintf(&b, "## %s %s\n%s\nArguments schema: %s\n\n", pt.Plugin, pt.Name, strings.TrimSpace(pt.Description), compactJSON(pt.Schema))
	}
	if n == 0 {
		return tool.Errorf("plugin_find: no plugin tool matches"), nil
	}
	return tool.Text(strings.TrimSpace(b.String())), nil
}

// compactJSON returns raw without insignificant space, or "{}" when it is
// not JSON.
func compactJSON(raw json.RawMessage) string {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return "{}"
	}
	return b.String()
}

// pluginCallTool is plugin_call.
type pluginCallTool struct{ plugins Plugins }

func (pluginCallTool) Name() string { return "plugin_call" }
func (pluginCallTool) Standalone()  {}
func (pluginCallTool) AgentOnly()   {}
func (pluginCallTool) Description() string {
	return "Call a plugin tool with its arguments, as plugin_find shows them."
}

func (pluginCallTool) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"plugin":{"type":"string","description":"Plugin name."},` +
		`"tool":{"type":"string","description":"Tool name."},` +
		`"arguments":{"type":"object","description":"The tool's arguments."}},` +
		`"required":["plugin","tool"],"additionalProperties":false}`)
}

func (t pluginCallTool) Call(ctx context.Context, cc tool.CallContext, raw json.RawMessage) (tool.Result, error) {
	if t.plugins == nil {
		return tool.Errorf("plugin_call: plugins unavailable"), nil
	}
	var args struct {
		Plugin    string          `json:"plugin"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(raw, &args) != nil || args.Plugin == "" || args.Tool == "" {
		return tool.Errorf("plugin_call needs plugin and tool, and arguments as an object"), nil
	}
	if len(args.Arguments) == 0 || string(args.Arguments) == "null" {
		args.Arguments = json.RawMessage(`{}`)
	}
	if args.Arguments[0] != '{' {
		return tool.Errorf("plugin_call: arguments must be an object"), nil
	}
	return t.plugins.CallPlugin(ctx, cc, args.Plugin, args.Tool, args.Arguments)
}
