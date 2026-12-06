package store

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/erlidev/eika/internal/sentry"
)

// PluginToolRow is the setting of one tool of one plugin.
type PluginToolRow struct {
	ServerID        string
	Tool            string
	Setting         sentry.ToolSetting
	DestinationArg  string
	ReadOnly        bool
	DescriptionHash string
	SchemaHash      string
}

// ProposePluginTools records the proposed setting of each tool that has none
// yet. A tool that has one keeps it: the user may have changed it.
func (s *Store) ProposePluginTools(ctx context.Context, rows []PluginToolRow) error {
	batch := &pgx.Batch{}
	for _, r := range rows {
		batch.Queue(`INSERT INTO plugin_tools (server_id, tool, setting, destination_arg, read_only, description_hash, schema_hash)
 VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (server_id, tool) DO NOTHING`,
			r.ServerID, r.Tool, string(r.Setting), r.DestinationArg, r.ReadOnly, r.DescriptionHash, r.SchemaHash)
	}
	if err := s.pool.SendBatch(ctx, batch).Close(); err != nil {
		return wrap("propose plugin tools", err)
	}
	return nil
}

// PluginTools returns a server's tool settings, by tool name.
func (s *Store) PluginTools(ctx context.Context, serverID string) ([]PluginToolRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT server_id, tool, setting, destination_arg, read_only, description_hash, schema_hash
 FROM plugin_tools WHERE server_id = $1 ORDER BY tool`, serverID)
	if err != nil {
		return nil, wrap("list plugin tools", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PluginToolRow, error) {
		var r PluginToolRow
		var setting string
		err := row.Scan(&r.ServerID, &r.Tool, &setting, &r.DestinationArg, &r.ReadOnly, &r.DescriptionHash, &r.SchemaHash)
		r.Setting = sentry.ToolSetting(setting)
		return r, err
	})
	if err != nil {
		return nil, wrap("list plugin tools", err)
	}
	return out, nil
}

// PluginTool returns the setting of a tool of the plugin named plugin.
func (s *Store) PluginTool(ctx context.Context, plugin, tool string) (sentry.PluginTool, bool, error) {
	var t sentry.PluginTool
	var setting string
	err := s.pool.QueryRow(ctx, `SELECT t.setting, t.destination_arg, t.read_only
 FROM plugin_tools t JOIN mcp_servers m ON m.id = t.server_id WHERE m.name = $1 AND t.tool = $2`, plugin, tool).
		Scan(&setting, &t.DestinationArg, &t.ReadOnly)
	if errors.Is(err, pgx.ErrNoRows) {
		return sentry.PluginTool{}, false, nil
	}
	if err != nil {
		return sentry.PluginTool{}, false, wrap("read plugin tool", err)
	}
	t.Setting = sentry.ToolSetting(setting)
	return t, true, nil
}

// SetPluginTool changes a tool's setting and destination argument. It
// returns ErrNotFound for a tool with no row.
func (s *Store) SetPluginTool(ctx context.Context, serverID, tool string, setting sentry.ToolSetting, destinationArg string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE plugin_tools SET setting = $3, destination_arg = $4, updated_at = now()
 WHERE server_id = $1 AND tool = $2`, serverID, tool, string(setting), destinationArg)
	if err != nil {
		return wrap("set plugin tool", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
