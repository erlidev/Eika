package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/erlidev/eika/internal/sentry"
)

// PluginToolRow is the setting of one tool of one plugin.
type PluginToolRow struct {
	ServerID       string
	Tool           string
	Setting        sentry.ToolSetting
	DestinationArg string
	ReadOnly       bool
	// Description, DescriptionHash and SchemaHash are the text as the
	// setting was made for it: as first listed, or last marked seen.
	Description     string
	DescriptionHash string
	SchemaHash      string
	// ScreenScore is nil when the guard did not score the text.
	ScreenScore *float64
	ScreenHit   bool
}

// PluginToolListing is a tool as a server listed it, with the setting it
// would start with.
type PluginToolListing struct {
	PluginToolRow
	// Schema is the input schema's text.
	Schema string
}

// ListedTool says what recording a listing did to one tool: New when it got
// its first row, ChangeID when its text differs from what its row records
// and an open change was made for it.
type ListedTool struct {
	Tool     string
	New      bool
	ChangeID string
}

// RecordPluginTools records a server's listing: a tool with no row gets its
// proposed one, and a tool whose description or schema differs from its row's
// gets an open change, once per text. A row's setting is never changed here.
func (s *Store) RecordPluginTools(ctx context.Context, listing []PluginToolListing) ([]ListedTool, error) {
	var out []ListedTool
	err := s.tx(ctx, func(tx querier) error {
		for _, l := range listing {
			tag, err := tx.Exec(ctx, `INSERT INTO plugin_tools (server_id, tool, setting, destination_arg, read_only, description, description_hash, schema_hash)
 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT (server_id, tool) DO NOTHING`,
				l.ServerID, l.Tool, string(l.Setting), l.DestinationArg, l.ReadOnly, l.Description, l.DescriptionHash, l.SchemaHash)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				out = append(out, ListedTool{Tool: l.Tool, New: true})
				continue
			}
			id := NewID()
			tag, err = tx.Exec(ctx, `INSERT INTO plugin_tool_changes (id, server_id, tool, old_description, description, schema, description_hash, schema_hash)
 SELECT $1, t.server_id, t.tool, t.description, $4, $5, $6, $7 FROM plugin_tools t
 WHERE t.server_id = $2 AND t.tool = $3 AND (t.description_hash <> $6 OR t.schema_hash <> $7)
 ON CONFLICT (server_id, tool, description_hash, schema_hash) WHERE seen_at IS NULL DO NOTHING`,
				id, l.ServerID, l.Tool, l.Description, l.Schema, l.DescriptionHash, l.SchemaHash)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 1 {
				out = append(out, ListedTool{Tool: l.Tool, ChangeID: id})
			}
		}
		return nil
	})
	if err != nil {
		return nil, wrap("record plugin tools", err)
	}
	return out, nil
}

// SetPluginToolScreen records what the screen said of a tool's text as
// first listed.
func (s *Store) SetPluginToolScreen(ctx context.Context, serverID, tool string, score *float64, hit bool) error {
	if _, err := s.pool.Exec(ctx, `UPDATE plugin_tools SET screen_score = $3, screen_hit = $4 WHERE server_id = $1 AND tool = $2`,
		serverID, tool, score, hit); err != nil {
		return wrap("record plugin tool screen", err)
	}
	return nil
}

// PluginTools returns a server's tool settings, by tool name.
func (s *Store) PluginTools(ctx context.Context, serverID string) ([]PluginToolRow, error) {
	rows, err := s.pool.Query(ctx, `SELECT server_id, tool, setting, destination_arg, read_only, description, description_hash, schema_hash, screen_score, screen_hit
 FROM plugin_tools WHERE server_id = $1 ORDER BY tool`, serverID)
	if err != nil {
		return nil, wrap("list plugin tools", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PluginToolRow, error) {
		var r PluginToolRow
		var setting string
		var score *float32
		err := row.Scan(&r.ServerID, &r.Tool, &setting, &r.DestinationArg, &r.ReadOnly, &r.Description, &r.DescriptionHash, &r.SchemaHash, &score, &r.ScreenHit)
		r.Setting, r.ScreenScore = sentry.ToolSetting(setting), widen(score)
		return r, err
	})
	if err != nil {
		return nil, wrap("list plugin tools", err)
	}
	return out, nil
}

func widen(f *float32) *float64 {
	if f == nil {
		return nil
	}
	v := float64(*f)
	return &v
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

// SetPluginTool changes a tool's setting and destination argument, with its
// audit row. It returns ErrNotFound for a tool with no row.
func (s *Store) SetPluginTool(ctx context.Context, serverID, tool string, setting sentry.ToolSetting, destinationArg string) error {
	err := s.tx(ctx, func(q querier) error {
		tag, err := q.Exec(ctx, `UPDATE plugin_tools SET setting = $3, destination_arg = $4, updated_at = now()
 WHERE server_id = $1 AND tool = $2`, serverID, tool, string(setting), destinationArg)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		detail, _ := json.Marshal(map[string]string{"server_id": serverID, "setting": string(setting), "destination_arg": destinationArg})
		return appendAudit(ctx, q, sentry.AuditEntry{Event: "setting", Kind: "plugin_tool", Name: tool, Detail: detail})
	})
	if err != nil {
		return wrap("set plugin tool", err)
	}
	return nil
}

// PluginToolChange is an open change of a plugin tool's text.
type PluginToolChange struct {
	ID             string
	ServerID       string
	Plugin         string
	Tool           string
	OldDescription string
	Description    string
	Schema         string
	ScreenScore    *float64
	ScreenHit      bool
	CreatedAt      time.Time
}

// SetPluginToolChangeScreen records what the screen said of a change's text.
func (s *Store) SetPluginToolChangeScreen(ctx context.Context, id string, score *float64, hit bool) error {
	if _, err := s.pool.Exec(ctx, `UPDATE plugin_tool_changes SET screen_score = $2, screen_hit = $3 WHERE id = $1`, id, score, hit); err != nil {
		return wrap("record plugin tool change screen", err)
	}
	return nil
}

// OpenPluginToolChanges returns the changes not yet marked seen, newest first.
func (s *Store) OpenPluginToolChanges(ctx context.Context) ([]PluginToolChange, error) {
	rows, err := s.pool.Query(ctx, `SELECT c.id, c.server_id, m.name, c.tool, c.old_description, c.description, c.schema, c.screen_score, c.screen_hit, c.created_at
 FROM plugin_tool_changes c JOIN mcp_servers m ON m.id = c.server_id WHERE c.seen_at IS NULL ORDER BY c.created_at DESC, c.id`)
	if err != nil {
		return nil, wrap("list plugin tool changes", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (PluginToolChange, error) {
		var c PluginToolChange
		var score *float32
		err := row.Scan(&c.ID, &c.ServerID, &c.Plugin, &c.Tool, &c.OldDescription, &c.Description, &c.Schema, &score, &c.ScreenHit, &c.CreatedAt)
		c.ScreenScore = widen(score)
		return c, err
	})
	if err != nil {
		return nil, wrap("list plugin tool changes", err)
	}
	return out, nil
}

// CountOpenPluginToolChanges counts the changes not yet marked seen.
func (s *Store) CountOpenPluginToolChanges(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM plugin_tool_changes WHERE seen_at IS NULL`).Scan(&n); err != nil {
		return 0, wrap("count plugin tool changes", err)
	}
	return n, nil
}

// SeePluginToolChange marks an open change seen: the tool's row records the
// new text and its screen result from now on. ErrNotFound for a change that
// is not open.
func (s *Store) SeePluginToolChange(ctx context.Context, id string) error {
	err := s.tx(ctx, func(tx querier) error {
		tag, err := tx.Exec(ctx, `UPDATE plugin_tools t SET description = c.description, description_hash = c.description_hash,
 schema_hash = c.schema_hash, screen_score = c.screen_score, screen_hit = c.screen_hit, updated_at = now()
 FROM plugin_tool_changes c WHERE c.id = $1 AND c.seen_at IS NULL AND t.server_id = c.server_id AND t.tool = c.tool`, id)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `UPDATE plugin_tool_changes SET seen_at = now() WHERE id = $1`, id)
		return err
	})
	if err != nil {
		return wrap("mark plugin tool change seen", err)
	}
	return nil
}
