package server

import (
	"context"
	"errors"
	"io"

	"github.com/erlidev/eika/internal/executor/sandbox"
	"github.com/erlidev/eika/internal/mcp"
)

// pluginRole is the plugin computer's eika.role label, and pluginRoot where
// its volume is mounted.
const (
	pluginRole = "plugin"
	pluginRoot = "/home/eika"
)

// pluginHost is the plugin computer: one private computer, shared by every
// session, where stdio MCP servers run. No agent run is given it and no tool
// can name it, so a server's environment, which commonly holds a token, is
// readable from no computer an agent can reach. It is not stopped for being
// idle: the servers in it hold connections the pool keeps open.
type pluginHost struct {
	computer *privateComputer
}

func newPluginHost(f *computerFleet) *pluginHost {
	return &pluginHost{computer: &privateComputer{
		fleet: f, noun: "plugin computer", role: pluginRole, root: pluginRoot,
		ensureID: f.deps.Store.EnsurePluginComputerID, lookupID: f.deps.Store.PluginComputerID,
		// Enough for a few node or python servers; the host has little to spare.
		memory: 512 << 20,
	}}
}

// launch starts cmd in the plugin computer, starting the computer first.
func (h *pluginHost) launch(ctx context.Context, cmd mcp.Command, stderr func(string)) (io.ReadWriteCloser, error) {
	f := h.computer.fleet
	if f.deps.Computers == nil {
		return nil, errors.New("this harness has no computers to start stdio servers in")
	}
	cx, err := h.computer.ensure(ctx)
	if err != nil {
		return nil, err
	}
	return f.deps.Computers.Process(ctx, cx, sandbox.ProcessSpec{Command: cmd.Name, Args: cmd.Args, Env: cmd.Env}, stderr)
}
