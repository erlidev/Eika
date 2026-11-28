package eikad

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// commitPattern is a full commit id. A name such as a branch or a tag is not
// one, so a restore cannot be pointed at a ref a tool has moved.
var commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// handleRestore puts a project tree back as a checkpoint commit had it. The
// tree is checkpointed first and the restore is committed, so it can be undone
// by restoring the commit taken first.
func (d *Daemon) handleRestore(w http.ResponseWriter, r *http.Request) {
	var req RestoreRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCheckpointRequest)).Decode(&req); err != nil {
		writeError(w, d.log, http.StatusBadRequest, fmt.Errorf("decode restore request: %w", err))
		return
	}
	if !runPattern.MatchString(req.Run) {
		writeError(w, d.log, http.StatusBadRequest, errors.New("restore run id is not a plain id"))
		return
	}
	if !commitPattern.MatchString(req.Commit) {
		writeError(w, d.log, http.StatusBadRequest, errors.New("restore commit is not a full commit id"))
		return
	}
	tree, err := d.projectTree(req.Dir)
	if err != nil {
		writeError(w, d.log, statusFor(err), err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), checkpointTimeout)
	defer cancel()
	resp, err := d.restore(ctx, tree, req)
	switch {
	case errors.Is(err, errNoCommit):
		writeError(w, d.log, http.StatusNotFound, err)
	case err != nil:
		d.log.Error("restore", "dir", req.Dir, "run", req.Run, "error", err)
		writeError(w, d.log, http.StatusInternalServerError, err)
	default:
		writeJSON(w, d.log, http.StatusOK, resp)
	}
}

var errNoCommit = errors.New("the shadow repository has no such checkpoint commit")

// restore checkpoints the tree, then makes every path that differs from the
// target commit match it, and commits the result. Only paths the shadow
// repository holds are touched, so a file a checkpoint left out (over 10 MB,
// ignored, in a package-manager directory or a nested repository) stays as it is.
func (d *Daemon) restore(ctx context.Context, tree string, req RestoreRequest) (RestoreResponse, error) {
	repo := d.repo(d.shadowDir(tree))
	repo.mu.Lock()
	defer repo.mu.Unlock()
	g := gitRunner{gitDir: d.shadowDir(tree), tree: tree}
	if err := d.prepareRepo(ctx, g, repo); err != nil {
		return RestoreResponse{}, err
	}
	if _, err := g.run(ctx, nil, "cat-file", "-e", req.Commit+"^{commit}"); err != nil {
		return RestoreResponse{}, errNoCommit
	}
	began := time.Now()
	before, err := d.commitTree(ctx, g, repo, CheckpointRequest{Run: req.Run, Label: "before-restore"}, began)
	if err != nil {
		return RestoreResponse{}, err
	}
	// Every path that differs between the tree just recorded and the target.
	out, err := g.run(ctx, nil, "diff", "--name-status", "-z", "--no-renames", before.Commit, req.Commit)
	if err != nil {
		return RestoreResponse{}, err
	}
	var put, remove pathList
	fields := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	for i := 0; i+1 < len(fields); i += 2 {
		// D: only the tree has it. A and M: the target has it, or differs.
		if fields[i] == "D" {
			remove = append(remove, fields[i+1])
		} else {
			put = append(put, fields[i+1])
		}
	}
	// A path only the tree has goes; one the target has comes back or reverts.
	if len(remove) > 0 {
		if _, err := g.run(ctx, bytes.NewReader(remove.nul()), "rm", "-q", "--cached", "--ignore-unmatch", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return RestoreResponse{}, err
		}
		for _, p := range remove {
			if err := os.Remove(filepath.Join(tree, p)); err != nil && !os.IsNotExist(err) {
				return RestoreResponse{}, fmt.Errorf("remove %s: %w", p, err)
			}
		}
	}
	if len(put) > 0 {
		if _, err := g.run(ctx, bytes.NewReader(put.nul()), "checkout", req.Commit, "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return RestoreResponse{}, err
		}
	}
	if _, err := g.run(ctx, nil, "commit", "-q", "--allow-empty", "-m", fmt.Sprintf("run %s restore to %s", req.Run, req.Commit[:12])); err != nil {
		return RestoreResponse{}, err
	}
	head, err := g.run(ctx, nil, "rev-parse", "HEAD")
	if err != nil {
		return RestoreResponse{}, err
	}
	return RestoreResponse{Before: before, Restored: CheckpointResponse{
		Commit: strings.TrimSpace(string(head)), Files: len(put) + len(remove), TookMS: time.Since(began).Milliseconds(),
	}}, nil
}

// handlePrune drops the history of every shadow repository older than a
// time, and the objects only it reached.
func (d *Daemon) handlePrune(w http.ResponseWriter, r *http.Request) {
	var req PruneRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxCheckpointRequest)).Decode(&req); err != nil || req.Before <= 0 {
		writeError(w, d.log, http.StatusBadRequest, errors.New("prune needs a time"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), checkpointTimeout)
	defer cancel()
	repos, err := filepath.Glob(filepath.Join(d.ckptDir, "*.git"))
	if err != nil {
		writeError(w, d.log, http.StatusInternalServerError, err)
		return
	}
	for _, gitDir := range repos {
		if err := d.prune(ctx, gitDir, req.Before); err != nil {
			d.log.Error("prune checkpoints", "repository", gitDir, "error", err)
			writeError(w, d.log, http.StatusInternalServerError, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// prune makes the oldest commit at or after the cutoff the root of one
// repository's history (git's shallow file does that without changing any
// commit id, so the harness's rows stay true), then lets gc delete what is
// no longer reachable. It keeps the newest commit when all are older, so the
// tree still has a baseline.
func (d *Daemon) prune(ctx context.Context, gitDir string, before int64) error {
	repo := d.repo(gitDir)
	repo.mu.Lock()
	defer repo.mu.Unlock()
	g := gitRunner{gitDir: gitDir, tree: d.ckptDir}
	out, err := g.run(ctx, nil, "rev-list", "main", "--max-age="+strconv.FormatInt(before, 10))
	if err != nil {
		return err
	}
	newer := strings.Fields(string(out))
	root := ""
	if len(newer) > 0 {
		root = newer[len(newer)-1]
	} else if head, err := g.run(ctx, nil, "rev-parse", "main"); err == nil {
		root = strings.TrimSpace(string(head))
	} else {
		return err
	}
	if err := os.WriteFile(filepath.Join(gitDir, "shallow"), []byte(root+"\n"), 0o600); err != nil {
		return fmt.Errorf("write shallow file: %w", err)
	}
	if _, err := g.run(ctx, nil, "reflog", "expire", "--expire=now", "--all"); err != nil {
		return err
	}
	_, err = g.run(ctx, nil, "gc", "-q", "--prune=now")
	return err
}
