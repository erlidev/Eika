package server

import (
	"context"
	"net/http"
	"time"

	"github.com/erlidev/eika/internal/computer"
	"github.com/erlidev/eika/internal/eikad"
	"github.com/erlidev/eika/internal/store"
)

// checkpointRetention is how long checkpoints are kept (design/sentry.md,
// section 7), like marks.
const checkpointRetention = 30 * 24 * time.Hour

// Labels of the checkpoints a restore adds to its run: the tree as it was, and
// the restore itself. Neither is what a later restore goes back to.
const (
	labelBeforeRestore = "before-restore"
	labelRestore       = "restore"
)

// restoreClient is what a sandbox's client offers to restore and prune.
type restoreClient interface {
	Restore(ctx context.Context, req eikad.RestoreRequest) (eikad.RestoreResponse, error)
	PruneCheckpoints(ctx context.Context, before time.Time) error
}

// checkpointBody is one checkpoint of a run on the wire.
type checkpointBody struct {
	Label   string    `json:"label"`
	At      time.Time `json:"at"`
	Files   int       `json:"files"`
	Skipped int       `json:"skipped"`
	TookMS  int64     `json:"took_ms"`
}

// runCheckpointsResponse is the body of GET /api/runs/{id}/checkpoints.
type runCheckpointsResponse struct {
	Checkpoints []checkpointBody `json:"checkpoints"`
	// Restorable says the run has a start checkpoint to restore to.
	Restorable bool `json:"restorable"`
	// Undoable says the run was restored and that restore can be undone.
	Undoable bool `json:"undoable"`
}

// The two things a restore goes back to.
const (
	// restoreStart is the tree as it was when the run started.
	restoreStart = "start"
	// restoreUndo is the tree as it was before the run's latest restore.
	restoreUndo = "undo"
)

// restoreRequest is the body of POST /api/runs/{id}/restore. It names a
// moment, never a commit: the commit comes from the run's checkpoint rows.
type restoreRequest struct {
	// Target is "start" or "undo".
	Target string `json:"target"`
}

// restoreResponse is the body of POST /api/runs/{id}/restore.
type restoreResponse struct {
	// Files is how many paths the restore changed.
	Files int `json:"files"`
}

// restoreTarget is the checkpoint a restore goes back to, from the run's rows
// (oldest first): the one taken when the run started, or the newest one taken
// before a restore. Its commit comes from the recorded row, never from the
// request.
func restoreTarget(rows []store.Checkpoint, target string) (store.Checkpoint, bool) {
	label := eikad.CheckpointStart
	if target == restoreUndo {
		label = labelBeforeRestore
	}
	var found store.Checkpoint
	ok := false
	for _, c := range rows {
		if c.Label == label && (!ok || label == labelBeforeRestore) {
			found, ok = c, true
		}
	}
	return found, ok
}

func (s *Server) handleRunCheckpoints(w http.ResponseWriter, r *http.Request) {
	rows, err := s.deps.Store.RunCheckpoints(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	out := runCheckpointsResponse{Checkpoints: []checkpointBody{}}
	for _, c := range rows {
		out.Checkpoints = append(out.Checkpoints, checkpointBody{Label: c.Label, At: c.At, Files: c.Files, Skipped: c.Skipped, TookMS: c.Took.Milliseconds()})
	}
	_, out.Restorable = restoreTarget(rows, restoreStart)
	_, out.Undoable = restoreTarget(rows, restoreUndo)
	writeJSON(w, s.log, http.StatusOK, out)
}

// handleRestoreRun puts the run's project tree back as it was when the run
// started. The tree is checkpointed first and the restore is committed, so a
// restore can be undone from the same card.
func (s *Server) handleRestoreRun(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	req, err := decodeJSON[restoreRequest](r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if req.Target != restoreStart && req.Target != restoreUndo {
		s.fail(w, r, invalidf("target must be %q or %q", restoreStart, restoreUndo))
		return
	}
	run, err := s.deps.Store.Run(ctx, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if run.State == store.RunRunning || s.runs.active(run.SessionID) != nil {
		s.fail(w, r, conflictf("run %s is still going: stop it before restoring files", run.ID))
		return
	}
	rows, err := s.deps.Store.RunCheckpoints(ctx, run.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	start, ok := restoreTarget(rows, req.Target)
	if !ok {
		s.fail(w, r, notFoundf("run %s has no checkpoint to restore to", run.ID))
		return
	}
	ex, err := s.fleet.runExecutor(ctx, start.ComputerID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	client, ok := ex.(restoreClient)
	if !ok {
		s.fail(w, r, conflictf("this computer cannot restore files"))
		return
	}
	ctx, cancel := context.WithTimeout(ctx, checkpointTimeout)
	defer cancel()
	resp, err := client.Restore(ctx, eikad.RestoreRequest{Dir: start.Dir, Run: run.ID, Commit: start.Commit})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	for label, c := range map[string]eikad.CheckpointResponse{labelBeforeRestore: resp.Before, labelRestore: resp.Restored} {
		err := s.deps.Store.AddCheckpoint(ctx, store.Checkpoint{
			SessionID: run.SessionID, RunID: run.ID, ComputerID: start.ComputerID, Dir: start.Dir, Label: label,
			Commit: c.Commit, Files: c.Files, Skipped: c.Skipped, Took: time.Duration(c.TookMS) * time.Millisecond,
		})
		if err != nil {
			s.log.Warn("record restore checkpoint failed", "run_id", run.ID, "label", label, "error", err)
		}
	}
	s.log.Info("restored files", "run_id", run.ID, "dir", start.Dir, "files", resp.Restored.Files)
	writeJSON(w, s.log, http.StatusOK, restoreResponse{Files: resp.Restored.Files})
}

// watchCheckpointPruning drops checkpoints older than the retention at start
// and once a day: their rows, and the history behind them in each computer's
// shadow repositories. A computer that is not running keeps its history until
// a later sweep finds an expired row for it.
func (s *Server) watchCheckpointPruning(ctx context.Context) {
	for {
		s.pruneCheckpoints(ctx, time.Now().Add(-checkpointRetention))
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

func (s *Server) pruneCheckpoints(ctx context.Context, before time.Time) {
	computers, err := s.deps.Store.PruneCheckpoints(ctx, before)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("prune checkpoints", "error", err)
		}
		return
	}
	if s.deps.Computers == nil {
		return
	}
	for _, id := range computers {
		host, err := s.deps.Computers.Inspect(ctx, id)
		if err != nil || host.State != computer.StateRunning {
			continue
		}
		ex, err := s.deps.Computers.Executor(host)
		if err != nil {
			continue
		}
		if client, ok := ex.(restoreClient); ok {
			if err := client.PruneCheckpoints(ctx, before); err != nil {
				s.log.Warn("prune shadow repositories", "computer_id", id, "error", err)
			}
		}
	}
}
