package store

import (
	"context"
)

// PluginComputerID returns the id recorded for the plugin computer, or ErrNotFound while none is.
func (s *Store) PluginComputerID(ctx context.Context) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT id FROM plugin_computer`).Scan(&id)
	if err != nil {
		return "", wrap("read the plugin computer id", err)
	}
	return id, nil
}

// EnsurePluginComputerID returns the plugin computer's recorded id,
// recording a new one first if there is none. Callers racing record one id
// between them.
func (s *Store) EnsurePluginComputerID(ctx context.Context) (string, error) {
	if _, err := s.pool.Exec(ctx,
		`INSERT INTO plugin_computer (id) VALUES ($1) ON CONFLICT (singleton) DO NOTHING`, NewID()); err != nil {
		return "", wrap("record the plugin computer id", err)
	}
	return s.PluginComputerID(ctx)
}
