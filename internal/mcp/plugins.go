package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/erlidev/eika/internal/tool"
)

// ErrNoPlugin reports a plugin name no enabled server has.
var ErrNoPlugin = errors.New("no plugin has that name")

// ErrNoPluginTool reports a tool the plugin did not list.
var ErrNoPluginTool = errors.New("the plugin has no tool by that name")

// Plugin is an enabled server as a catalog shows it: its name, what it said
// about itself and the tools it last listed, without those the user turned
// off.
type Plugin struct {
	ID    string
	Name  string
	Title string
	Tools []Tool
}

// Plugins returns the enabled servers in name order, with what each listed
// last, without connecting to any.
func (p *Pool) Plugins() []Plugin {
	p.mu.Lock()
	servers := make([]*server, 0, len(p.servers))
	for _, s := range p.servers {
		servers = append(servers, s)
	}
	p.mu.Unlock()
	var out []Plugin
	for _, s := range servers {
		s.mu.Lock()
		if s.enabled {
			pl := Plugin{ID: s.id, Name: s.name, Title: s.catalog.Info.Server.Title}
			for _, t := range s.catalog.Tools {
				if !slices.Contains(s.disabled, t.Name) {
					pl.Tools = append(pl.Tools, t)
				}
			}
			out = append(out, pl)
		}
		s.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b Plugin) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// CallPlugin calls a tool of the enabled server named plugin with args,
// connecting first when it is not connected. A server that is down or
// refuses is a tool result for the model; an unknown plugin or tool is an
// error.
func (p *Pool) CallPlugin(ctx context.Context, cc tool.CallContext, plugin, name string, args json.RawMessage) (tool.Result, error) {
	id := ""
	for _, pl := range p.Plugins() {
		if pl.Name == plugin {
			id = pl.ID
		}
	}
	if id == "" {
		return tool.Result{}, ErrNoPlugin
	}
	c, err := p.connection(ctx, id, false)
	if err != nil {
		return tool.Errorf("The plugin %s is unavailable: %v", plugin, err), nil
	}
	lists := p.listsOf(id, c)
	i := slices.IndexFunc(lists.Tools, func(t Tool) bool { return t.Name == name })
	p.mu.Lock()
	s := p.servers[id]
	p.mu.Unlock()
	s.mu.Lock()
	off := slices.Contains(s.disabled, name)
	s.mu.Unlock()
	if i < 0 || off {
		return tool.Result{}, ErrNoPluginTool
	}
	t := lists.Tools[i]
	params, _ := headerParams(t.InputSchema)
	st := &serverTool{pool: p, serverID: id, server: plugin, name: name, tool: t, headers: params}
	return p.call(ctx, st, cc, args), nil
}
