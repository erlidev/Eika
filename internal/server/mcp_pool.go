package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"

	"github.com/erlidev/eika/internal/config"
	"github.com/erlidev/eika/internal/event"
	"github.com/erlidev/eika/internal/mcp"
	"github.com/erlidev/eika/internal/secret"
	"github.com/erlidev/eika/internal/sentry"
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
		opts.Listed = func(ctx context.Context, id string, tools []mcp.Tool) error {
			if s := srv(); s != nil {
				return s.recordPluginTools(ctx, id, tools)
			}
			return nil
		}
	}
	return mcp.NewPool(opts)
}

// toolListing is a server's listed tools with the setting each would start
// with and the hashes of its description and schema.
func toolListing(serverID string, tools []mcp.Tool) []store.PluginToolListing {
	out := make([]store.PluginToolListing, 0, len(tools))
	for _, t := range tools {
		hints := sentry.ToolHints{Schema: t.InputSchema}
		if a := t.Annotations; a != nil {
			hints.ReadOnly, hints.Destructive, hints.OpenWorld = a.ReadOnlyHint, a.DestructiveHint, a.OpenWorldHint
		}
		p := sentry.ProposeTool(hints)
		out = append(out, store.PluginToolListing{Schema: string(t.InputSchema), PluginToolRow: store.PluginToolRow{
			ServerID: serverID, Tool: t.Name, Setting: p.Setting, DestinationArg: p.DestinationArg, ReadOnly: p.ReadOnly,
			Description: t.Description, DescriptionHash: textHash(t.Description), SchemaHash: textHash(string(t.InputSchema)),
		}})
	}
	return out
}

// textHash is the hex SHA-256 of text.
func textHash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}
