package server

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/erlidev/eika/internal/config"
	"github.com/erlidev/eika/internal/event"
	"github.com/erlidev/eika/internal/mcp"
	"github.com/erlidev/eika/internal/secret"
	"github.com/erlidev/eika/internal/store"
)

// mcpLauncher starts stdio MCP servers in the plugin computer. The server
// that owns it is read at each launch, since the pool is made before it.
type mcpLauncher struct {
	server func() *Server
}

// Launch starts cmd in the plugin computer.
func (l mcpLauncher) Launch(ctx context.Context, cmd mcp.Command, stderr func(string)) (io.ReadWriteCloser, error) {
	s := l.server()
	if s == nil || s.fleet == nil || s.fleet.plugins == nil {
		return nil, errors.New("this harness cannot start stdio servers")
	}
	return s.fleet.plugins.launch(ctx, cmd, stderr)
}

// mcpClient is how Eika introduces itself to an MCP server: by name, and
// by the version the build recorded.
func mcpClient() mcp.Implementation {
	version := "devel"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		version = info.Main.Version
	}
	return mcp.Implementation{Name: "eika", Title: "Eika", Version: version}
}

// NewMCP builds the MCP pool over the servers st holds, their secrets
// sealed by secrets, starting stdio servers in the plugin computer of the
// server that srv returns once it exists, and announcing every change on
// bus. The caller starts the pool and closes it after the server that uses
// it.
func NewMCP(cfg config.Config, st *store.Store, secrets *secret.Box, srv func() *Server, bus event.Emitter, log *slog.Logger) *mcp.Pool {
	backend := mcpStore{store: st, secrets: secrets, log: log}
	opts := mcp.Options{
		Store:   backend,
		Emitter: bus,
		// No overall timeout: an event stream stays open as long as its
		// connection. Every request carries a deadline of its own.
		HTTPClient: &http.Client{},
		Client:     mcpClient(),
		PublicURL:  cfg.PublicURL,
		Logger:     log,
	}
	if srv != nil {
		opts.Launcher = mcpLauncher{server: srv}
	}
	return mcp.NewPool(opts)
}
