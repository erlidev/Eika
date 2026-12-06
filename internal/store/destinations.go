package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/erlidev/eika/internal/sentry"
)

// RecordDestinations notes where hosts, URLs and addresses appeared in a
// session. The first record of a value stays; a user record replaces any other.
func (s *Store) RecordDestinations(ctx context.Context, session string, dests []sentry.Dest, src sentry.DestSource, name string) error {
	values := make([]string, len(dests))
	contents := make([]string, len(dests))
	scores := make([]*float64, len(dests))
	for i, d := range dests {
		values[i], contents[i], scores[i] = d.Value, d.ContentID, d.Score
	}
	_, err := s.pool.Exec(ctx, `INSERT INTO destinations (session_id, destination, source, source_name, content_id, score, at)
 SELECT DISTINCT ON (d) $1, d, $3, $4, c, sc, $5 FROM unnest($2::text[], $6::text[], $7::real[]) AS u(d, c, sc)
 ON CONFLICT (session_id, destination) DO UPDATE SET source = EXCLUDED.source, source_name = EXCLUDED.source_name,
 content_id = EXCLUDED.content_id, score = EXCLUDED.score, at = EXCLUDED.at
 WHERE EXCLUDED.source = 'user' AND destinations.source <> 'user'`,
		session, values, string(src), name, time.Now(), contents, scores)
	if err != nil {
		return wrap("record destinations", err)
	}
	return nil
}

// DestinationSource returns a value's source in a session.
func (s *Store) DestinationSource(ctx context.Context, session, value string) (sentry.DestSource, bool, error) {
	var src string
	err := s.pool.QueryRow(ctx, `SELECT source FROM destinations WHERE session_id = $1 AND destination = $2`, session, value).Scan(&src)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", false, nil
		}
		return "", false, wrap("read destination", err)
	}
	return sentry.DestSource(src), true, nil
}

// InheritDestinations copies a session's records to a child.
func (s *Store) InheritDestinations(ctx context.Context, parent, child string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO destinations (session_id, destination, source, source_name, content_id, score, at)
 SELECT $2, destination, source, source_name, content_id, score, at FROM destinations WHERE session_id = $1
 ON CONFLICT DO NOTHING`, parent, child)
	if err != nil {
		return wrap("inherit destinations", err)
	}
	return nil
}

// KnownHost reports whether a host is known to every computer or to this one.
func (s *Store) KnownHost(ctx context.Context, computer, host string) (bool, error) {
	var known bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM known_hosts
 WHERE host = $2 AND computer_id IN ('', $1))`, computer, host).Scan(&known)
	if err != nil {
		return false, wrap("read known host", err)
	}
	return known, nil
}

// MarkKnown makes a host known to one computer, or to all when computer is empty.
func (s *Store) MarkKnown(ctx context.Context, computer, host, reason string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO known_hosts (computer_id, host, reason, at)
 VALUES ($1, $2, $3, $4) ON CONFLICT DO NOTHING`, computer, host, reason, time.Now())
	if err != nil {
		return wrap("mark host known", err)
	}
	return nil
}

// KnownPluginDestination reports whether a destination is known for a tool of
// the plugin named plugin.
func (s *Store) KnownPluginDestination(ctx context.Context, plugin, tool, destination string) (bool, error) {
	var known bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_destinations d JOIN mcp_servers m ON m.id = d.server_id
 WHERE m.name = $1 AND d.tool = $2 AND d.destination = $3)`, plugin, tool, destination).Scan(&known)
	if err != nil {
		return false, wrap("read known plugin destination", err)
	}
	return known, nil
}

// MarkPluginDestination makes a destination known for a tool; approval is the
// approval that did, "" for none. A plugin that no longer exists marks nothing.
func (s *Store) MarkPluginDestination(ctx context.Context, plugin, tool, destination, approval string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO plugin_destinations (server_id, tool, destination, approval_id)
 SELECT id, $2, $3, $4 FROM mcp_servers WHERE name = $1 ON CONFLICT DO NOTHING`, plugin, tool, destination, approval)
	if err != nil {
		return wrap("mark plugin destination", err)
	}
	return nil
}

// PluginGrants returns the grants of a tool of the plugin named plugin.
func (s *Store) PluginGrants(ctx context.Context, plugin, tool string) ([]sentry.Grant, error) {
	rows, err := s.pool.Query(ctx, `SELECT g.argument, g.value FROM plugin_grants g JOIN mcp_servers m ON m.id = g.server_id
 WHERE m.name = $1 AND g.tool = $2 ORDER BY g.argument, g.value`, plugin, tool)
	if err != nil {
		return nil, wrap("list plugin grants", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (sentry.Grant, error) {
		var g sentry.Grant
		return g, r.Scan(&g.Argument, &g.Value)
	})
	if err != nil {
		return nil, wrap("list plugin grants", err)
	}
	return out, nil
}

// AddPluginGrant adds a grant to a tool; approval is the approval that did.
func (s *Store) AddPluginGrant(ctx context.Context, plugin, tool string, g sentry.Grant, approval string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO plugin_grants (server_id, tool, argument, value, approval_id)
 SELECT id, $2, $3, $4, $5 FROM mcp_servers WHERE name = $1 ON CONFLICT DO NOTHING`, plugin, tool, g.Argument, g.Value, approval)
	if err != nil {
		return wrap("add plugin grant", err)
	}
	return nil
}
