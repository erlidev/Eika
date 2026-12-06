package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/erlidev/eika/internal/mcp"
	"github.com/erlidev/eika/internal/sentry"
	"github.com/erlidev/eika/internal/store"
	"github.com/erlidev/eika/internal/tool"
	"github.com/erlidev/eika/internal/tool/builtin"
)

var errNoPlugins = errors.New("plugins unavailable")

// pluginCatalogHeading starts the plugin catalog in eika's preamble.
const pluginCatalogHeading = "## Plugins (plugin_find to see a tool's arguments, plugin_call to use it)"

// maxCatalogTools is how many tool names a plugin's catalog line lists.
const maxCatalogTools = 8

// pluginService gives plugin_find and plugin_call the MCP pool and the gate.
type pluginService struct{ server func() *Server }

func (p pluginService) ready() (*Server, error) {
	s := p.server()
	if s == nil || s.deps.MCP == nil || s.deps.Store == nil || s.gate == nil {
		return nil, errNoPlugins
	}
	return s, nil
}

// PluginTools lists the tools of the enabled plugins, except those the user
// blocked.
func (p pluginService) PluginTools(ctx context.Context) ([]builtin.PluginTool, error) {
	s, err := p.ready()
	if err != nil {
		return nil, err
	}
	var out []builtin.PluginTool
	for _, pl := range s.deps.MCP.Plugins() {
		blocked, err := s.blockedTools(ctx, pl.ID)
		if err != nil {
			return nil, err
		}
		for _, t := range pl.Tools {
			if !blocked[t.Name] {
				out = append(out, builtin.PluginTool{Plugin: pl.Name, Name: t.Name, Description: t.Description, Schema: t.InputSchema})
			}
		}
	}
	return out, nil
}

// blockedTools returns the tools of a server the user set to block.
func (s *Server) blockedTools(ctx context.Context, serverID string) (map[string]bool, error) {
	rows, err := s.deps.Store.PluginTools(ctx, serverID)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, r := range rows {
		if r.Setting == sentry.ToolBlock {
			out[r.Tool] = true
		}
	}
	return out, nil
}

// CallPlugin decides a plugin call through the gate and runs it. The result
// names the plugin tool as its source, so the loop ingests it.
func (p pluginService) CallPlugin(ctx context.Context, cc tool.CallContext, plugin, name string, args json.RawMessage) (tool.Result, error) {
	s, err := p.ready()
	if err != nil {
		return tool.Errorf("plugin_call: plugins unavailable"), nil
	}
	plugins := s.deps.MCP.Plugins()
	i := slices.IndexFunc(plugins, func(pl mcp.Plugin) bool { return pl.Name == plugin })
	if i < 0 {
		names := make([]string, 0, len(plugins))
		for _, pl := range plugins {
			names = append(names, pl.Name)
		}
		return tool.Errorf("plugin_call: no plugin is named %q; the plugins are: %s", plugin, strings.Join(names, ", ")), nil
	}
	if !slices.ContainsFunc(plugins[i].Tools, func(t mcp.Tool) bool { return t.Name == name }) {
		return tool.Errorf("plugin_call: %s has no tool %q; plugin_find lists its tools", plugin, name), nil
	}
	setting, _, err := s.deps.Store.PluginTool(ctx, plugin, name)
	if err != nil {
		return tool.Result{}, err
	}
	v, err := s.gate.Decide(ctx, sentry.Action{
		Key:         cc.SessionID + ":" + cc.CallID,
		Principal:   sentry.Principal{Session: cc.SessionID, Run: cc.GateRunID, Computer: cc.ComputerID},
		Kind:        sentry.KindPlugin,
		Name:        plugin + "/" + name,
		Args:        args,
		Destination: destinationOf(args, setting.DestinationArg),
	})
	if err != nil {
		s.log.Error("gate could not decide a plugin call", "plugin", plugin, "tool", name, "error", err)
		return tool.Errorf("Blocked: this is not available right now"), nil
	}
	if v.Decision != sentry.Allow {
		return tool.Errorf("Blocked: %s", cmpReason(v.Reason)), nil
	}
	res, err := s.deps.MCP.CallPlugin(ctx, cc, plugin, name, args)
	switch {
	case errors.Is(err, mcp.ErrNoPlugin), errors.Is(err, mcp.ErrNoPluginTool):
		return tool.Errorf("plugin_call: %s %s is not available now", plugin, name), nil
	case err != nil:
		return tool.Result{}, err
	}
	res.SourceURL = "plugin:" + plugin + "/" + name
	return res, nil
}

// cmpReason is a verdict's reason, or the generic one.
func cmpReason(reason string) string {
	if reason == "" {
		return "this is not available right now"
	}
	return reason
}

// destinationOf returns the value of a call's destination argument as text:
// a string, or the strings of a list joined by commas. Empty when the tool
// has none or the call does not give it.
func destinationOf(args json.RawMessage, arg string) string {
	if arg == "" {
		return ""
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(args, &m) != nil {
		return ""
	}
	raw, ok := m[arg]
	if !ok {
		return ""
	}
	var one string
	if json.Unmarshal(raw, &one) == nil {
		return one
	}
	var many []string
	if json.Unmarshal(raw, &many) == nil {
		return strings.Join(many, ",")
	}
	return ""
}

// pluginCatalog is the plugin section of eika's preamble: one line per
// enabled plugin with tools, naming up to eight of them and counting the
// rest. Descriptions stay out; plugin_find shows them. Empty when there is
// no plugin with a tool.
func (s *Server) pluginCatalog(ctx context.Context) (string, error) {
	if s.deps.MCP == nil {
		return "", nil
	}
	var lines []string
	for _, pl := range s.deps.MCP.Plugins() {
		blocked, err := s.blockedTools(ctx, pl.ID)
		if err != nil {
			return "", err
		}
		var names []string
		for _, t := range pl.Tools {
			if !blocked[t.Name] {
				names = append(names, t.Name)
			}
		}
		if len(names) == 0 {
			continue
		}
		line := "- " + pl.Name + ":"
		if pl.Title != "" {
			line += " " + strings.TrimSuffix(pl.Title, ".") + "."
		}
		shown := names[:min(len(names), maxCatalogTools)]
		line += "  tools: " + strings.Join(shown, ", ")
		if extra := len(names) - len(shown); extra > 0 {
			line += fmt.Sprintf(" (+%d)", extra)
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return "", nil
	}
	return pluginCatalogHeading + "\n" + strings.Join(lines, "\n"), nil
}

// pluginScreenTimeout bounds the screening of one listing's new text.
const pluginScreenTimeout = time.Minute

// recordPluginTools records a server's listing: new tools get their proposed
// setting, and a tool whose text changed gets an Inbox entry while it keeps
// working. The new text is screened in the background, so a guard that is
// slow never holds up the connection.
func (s *Server) recordPluginTools(ctx context.Context, serverID string, tools []mcp.Tool) error {
	if s.deps.Store == nil {
		return nil
	}
	listing := toolListing(serverID, tools)
	got, err := s.deps.Store.RecordPluginTools(ctx, listing)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(got, func(l store.ListedTool) bool { return l.ChangeID != "" }) {
		s.publishInboxCount(ctx)
	}
	if len(got) > 0 {
		go s.screenPluginTools(listing, got)
	}
	return nil
}

// screenPluginTools screens the text of the tools a listing added or
// changed, and records each result.
func (s *Server) screenPluginTools(listing []store.PluginToolListing, got []store.ListedTool) {
	checker, ok := s.gate.(sentry.RoutineChecker)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), pluginScreenTimeout)
	defer cancel()
	byTool := map[string]store.PluginToolListing{}
	for _, l := range listing {
		byTool[l.Tool] = l
	}
	for _, g := range got {
		l := byTool[g.Tool]
		// The screen that checks stored prompts checks this text too: it is
		// kept, and reaches the model as it is through plugin_find.
		w, err := checker.CheckRoutine(ctx, l.Description+"\n\n"+l.Schema)
		if err != nil {
			s.log.Warn("screen a plugin tool", "server_id", l.ServerID, "tool", l.Tool, "error", err)
			continue
		}
		var score *float64
		if !w.Unscanned {
			score = &w.MaxScore
		}
		hit := len(w.Spans) > 0
		if g.New {
			err = s.deps.Store.SetPluginToolScreen(ctx, l.ServerID, l.Tool, score, hit)
		} else {
			err = s.deps.Store.SetPluginToolChangeScreen(ctx, g.ChangeID, score, hit)
		}
		if err != nil {
			s.log.Warn("record a plugin tool screen", "server_id", l.ServerID, "tool", l.Tool, "error", err)
		}
	}
}
