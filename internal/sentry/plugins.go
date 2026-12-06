package sentry

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ToolSetting is how the gate decides a plugin tool (docs/design/sentry.md,
// section 5).
type ToolSetting string

// The tool settings.
const (
	// ToolAllow runs the tool.
	ToolAllow ToolSetting = "allow"
	// ToolKnown runs the tool when its destination is anchored, and asks
	// otherwise.
	ToolKnown ToolSetting = "known"
	// ToolAsk asks every time.
	ToolAsk ToolSetting = "ask"
	// ToolBlock never runs the tool.
	ToolBlock ToolSetting = "block"
)

// Valid reports whether s is one of the four settings.
func (s ToolSetting) Valid() bool {
	return s == ToolAllow || s == ToolKnown || s == ToolAsk || s == ToolBlock
}

// PluginTool is what the gate knows of one plugin tool.
type PluginTool struct {
	Setting ToolSetting
	// DestinationArg names the argument that says where the tool reaches,
	// such as a recipient; empty when it has none.
	DestinationArg string
	// ReadOnly is the server's readOnlyHint, as it was when the tool was
	// first listed.
	ReadOnly bool
}

// PluginTools reads the plugin tool settings. Core supplies it (store.Store
// implements it).
type PluginTools interface {
	// PluginTool returns a tool of the plugin named plugin, and false when
	// the tool has no setting yet.
	PluginTool(ctx context.Context, plugin, tool string) (PluginTool, bool, error)
	// KnownPluginDestination reports whether a destination is known for a
	// tool: a send to it was approved, or allowed because the user named it.
	// The destination is canonical (CanonicalDestination).
	KnownPluginDestination(ctx context.Context, plugin, tool, destination string) (bool, error)
	// MarkPluginDestination makes a destination known for a tool; approval
	// is the approval that did, "" for a send the user named.
	MarkPluginDestination(ctx context.Context, plugin, tool, destination, approval string) error
	// PluginGrants returns a tool's grants.
	PluginGrants(ctx context.Context, plugin, tool string) ([]Grant, error)
}

// Grant stands in for an answer to a tool's asks while one of the call's
// arguments has a value: "always when calendar is work" (docs/design/sentry.md,
// section 7).
type Grant struct {
	Argument, Value string
}

// ToolHints are what a server says about a tool: its MCP annotations, which
// are untrusted hints, and its input schema.
type ToolHints struct {
	ReadOnly, Destructive, OpenWorld *bool
	Schema                           json.RawMessage
}

// destinationArgs are the argument names that say where a tool reaches, in
// the order they are preferred.
var destinationArgs = []string{
	"to", "recipient", "recipients", "email", "address", "channel", "channel_id",
	"chat_id", "repo", "repository", "url", "webhook_url", "phone", "number",
}

// ProposeTool returns the setting and destination argument a tool starts with
// (docs/design/sentry.md, section 5, "What asks"). The user sees both when
// the plugin is added and can change them.
func ProposeTool(h ToolHints) PluginTool {
	dest := DestinationArgOf(h.Schema)
	switch {
	case isTrue(h.Destructive):
		return PluginTool{Setting: ToolAsk, DestinationArg: dest}
	case isTrue(h.ReadOnly):
		return PluginTool{Setting: ToolAllow, DestinationArg: dest, ReadOnly: true}
	case dest != "":
		return PluginTool{Setting: ToolKnown, DestinationArg: dest}
	case h.OpenWorld != nil && !*h.OpenWorld:
		return PluginTool{Setting: ToolAllow}
	}
	return PluginTool{Setting: ToolAsk}
}

func isTrue(b *bool) bool { return b != nil && *b }

// DestinationArgOf returns the top-level property of an input schema whose
// name says where the tool reaches, or "" for none.
func DestinationArgOf(schema json.RawMessage) string {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return ""
	}
	for _, name := range destinationArgs {
		for prop := range s.Properties {
			if strings.EqualFold(prop, name) {
				return prop
			}
		}
	}
	return ""
}

// pluginName splits an action's name, plugin/tool, at its first slash.
func pluginName(name string) (plugin, tool string, ok bool) {
	return strings.Cut(name, "/")
}

// pluginPolicy is the rule for a plugin call: the tool's setting, then for
// what would ask, a known destination or a matching grant (docs/design/sentry.md,
// sections 4 and 5). A `known` tool also runs for a destination the user
// named in the session, which becomes known. A tool with no setting asks.
func (g *gate) pluginPolicy(ctx context.Context, a Action) (Verdict, error) {
	plugin, tool, ok := pluginName(a.Name)
	if !ok || g.PluginTools == nil {
		return Verdict{Decision: Ask, Reason: askReason}, nil
	}
	t, found, err := g.PluginTools.PluginTool(ctx, plugin, tool)
	if err != nil {
		return Verdict{}, fmt.Errorf("sentry: read plugin tool setting: %w", err)
	}
	if found {
		switch t.Setting {
		case ToolAllow:
			return Verdict{Decision: Allow}, nil
		case ToolBlock:
			return Verdict{Decision: Deny, Reason: "the user turned this off"}, nil
		}
	}
	dest := CanonicalDestination(a.Destination)
	if dest != "" {
		known, err := g.PluginTools.KnownPluginDestination(ctx, plugin, tool, dest)
		if err != nil {
			return Verdict{}, fmt.Errorf("sentry: read known plugin destination: %w", err)
		}
		if known {
			return Verdict{Decision: Allow}, nil
		}
	}
	grants, err := g.PluginTools.PluginGrants(ctx, plugin, tool)
	if err != nil {
		return Verdict{}, fmt.Errorf("sentry: read plugin grants: %w", err)
	}
	if granted(grants, a.Args) {
		return Verdict{Decision: Allow}, nil
	}
	if found && t.Setting == ToolKnown && dest != "" && g.Destinations != nil && a.Principal.Session != "" {
		src, ok, err := g.Destinations.DestinationSource(ctx, a.Principal.Session, dest)
		if err != nil {
			return Verdict{}, fmt.Errorf("sentry: read destination source: %w", err)
		}
		if ok && src == DestUser {
			if err := g.PluginTools.MarkPluginDestination(ctx, plugin, tool, dest, ""); err != nil {
				return Verdict{}, fmt.Errorf("sentry: mark plugin destination: %w", err)
			}
			return Verdict{Decision: Allow}, nil
		}
	}
	return Verdict{Decision: Ask, Reason: askReason}, nil
}

// granted reports whether a grant's argument has its value in the call's
// top-level arguments, compared exactly.
func granted(grants []Grant, args json.RawMessage) bool {
	if len(grants) == 0 {
		return false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return false
	}
	for _, gr := range grants {
		var v string
		if raw, ok := m[gr.Argument]; ok && json.Unmarshal(raw, &v) == nil && v == gr.Value {
			return true
		}
	}
	return false
}

// askReason is the reason an ask gives while no approval can answer it.
const askReason = "this is not available right now"
