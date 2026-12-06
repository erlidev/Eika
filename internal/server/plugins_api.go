package server

import (
	"net/http"

	"github.com/erlidev/eika/internal/sentry"
	"github.com/erlidev/eika/internal/store"
)

// handleUpdatePluginTool changes how Sentry decides one plugin tool.
func (s *Server) handleUpdatePluginTool(w http.ResponseWriter, r *http.Request) {
	req, err := decodeJSON[updatePluginToolRequest](r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	setting := sentry.ToolSetting(req.Setting)
	if !setting.Valid() {
		s.fail(w, r, invalidf("setting must be allow, known, ask or block"))
		return
	}
	if len(req.DestinationArg) > maxMCPToolName {
		s.fail(w, r, invalidf("destination_arg must be at most %d bytes", maxMCPToolName))
		return
	}
	id, tool := r.PathValue("id"), r.PathValue("tool")
	if err := s.deps.Store.SetPluginTool(r.Context(), id, tool, setting, req.DestinationArg); err != nil {
		s.fail(w, r, err)
		return
	}
	rows, err := s.deps.Store.PluginTools(r.Context(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for _, row := range rows {
		if row.Tool == tool {
			writeJSON(w, s.log, http.StatusOK, asPluginToolSetting(row))
			return
		}
	}
	s.fail(w, r, store.ErrNotFound)
}

// handlePluginChanges lists the plugin tools whose text changed and that the
// user has not marked seen, newest first.
func (s *Server) handlePluginChanges(w http.ResponseWriter, r *http.Request) {
	changes, err := s.deps.Store.OpenPluginToolChanges(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := pluginChangesResponse{Changes: make([]pluginChangeBody, 0, len(changes))}
	for _, c := range changes {
		out.Changes = append(out.Changes, pluginChangeBody{
			ID: c.ID, ServerID: c.ServerID, Plugin: c.Plugin, Tool: c.Tool, OldDescription: c.OldDescription,
			Description: c.Description, Schema: c.Schema, ScreenScore: c.ScreenScore, ScreenHit: c.ScreenHit, CreatedAt: c.CreatedAt,
		})
	}
	writeJSON(w, s.log, http.StatusOK, out)
}

// handleSeePluginChange marks a change seen: the tool's record takes the new
// text, and the entry leaves the Inbox.
func (s *Server) handleSeePluginChange(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.SeePluginToolChange(r.Context(), r.PathValue("id")); err != nil {
		s.fail(w, r, err)
		return
	}
	s.publishInboxCount(r.Context())
	w.WriteHeader(http.StatusNoContent)
}
