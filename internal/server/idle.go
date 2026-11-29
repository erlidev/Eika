package server

import (
	"context"
	"errors"

	"sync"
	"time"

	"github.com/erlidev/eika/internal/agent"
	"github.com/erlidev/eika/internal/inference"

	"github.com/erlidev/eika/internal/computer"
	"github.com/erlidev/eika/internal/store"
)

// idleSweepInterval is how often the harness looks for running computers
// that have gone unused for the idle timeout. It bounds how late a stop is.
const idleSweepInterval = time.Minute

// idleComputers stops the running computers no run has used for the
// computer_idle_minutes setting, so an unattended sandbox gives its memory
// and CPU back. A computer is in use while a run is going or being built in
// it or in a worktree it holds; nothing else counts.
//
// What it knows lives in memory: after a restart every running computer
// gets the whole timeout again, which errs on the side of leaving one up.
type idleComputers struct {
	fleet *computerFleet

	mu sync.Mutex
	// lastUsed is when each computer was last seen in use, by computer id.
	lastUsed map[string]time.Time
}

// newIdleComputers returns the idle stopper of a fleet.
func newIdleComputers(f *computerFleet) *idleComputers {
	return &idleComputers{fleet: f, lastUsed: make(map[string]time.Time)}
}

// used records that a computer was in use at the given time. A chat, which
// has no computer, passes the empty id and is ignored.
func (i *idleComputers) used(computerID string, at time.Time) {
	if computerID == "" {
		return
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if at.After(i.lastUsed[computerID]) {
		i.lastUsed[computerID] = at
	}
}

// lastUse returns when a computer was last seen in use, and false when it has
// not been seen.
func (i *idleComputers) lastUse(computerID string) (time.Time, bool) {
	i.mu.Lock()
	defer i.mu.Unlock()
	at, seen := i.lastUsed[computerID]
	return at, seen && !at.IsZero()
}

// forget drops what is known of a computer's use.
func (i *idleComputers) forget(computerID string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	delete(i.lastUsed, computerID)
}

// watch sweeps once a minute until ctx is cancelled.
func (i *idleComputers) watch(ctx context.Context) {
	ticker := time.NewTicker(idleSweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			i.sweep(ctx, now)
		}
	}
}

// sweep stops every running computer whose last use is at least the idle
// timeout before now. A computer it sees running for the first time counts
// as used now.
func (i *idleComputers) sweep(ctx context.Context, now time.Time) {
	f := i.fleet
	timeout := f.idleTimeout(ctx)
	if timeout == 0 {
		return
	}
	if f.memory != nil {
		f.memory.computer.sweepIdle(ctx, now, timeout)
		f.skills.computer.sweepIdle(ctx, now, timeout)
	}
	all, err := f.deps.Store.Computers(ctx)
	if err != nil {
		f.log.Error("list computers for the idle sweep", "error", err)
		return
	}
	for id := range f.runs.computersInUse() {
		i.used(id, now)
	}
	for _, cx := range i.idle(all, now, timeout) {
		// Serialize the last check and stop with a project read acquiring its lease.
		unlock := f.locks.lock(cx.ID)
		if i.inUse(cx) {
			unlock()
			continue
		}
		_, err := f.changeState(ctx, cx, f.stopComputer)
		unlock()
		if err != nil {
			f.log.Error("stop idle computer", "computer_id", cx.ID, "error", err)
			continue
		}
		f.log.Info("idle computer stopped", "computer_id", cx.ID, "idle_timeout", timeout.String())
	}
}

// idle returns the running computers among all whose last use is at least
// timeout before now. It forgets
// the computers that are not running, so that one started again begins
// from its start and not from a use before it stopped.
func (i *idleComputers) idle(all []store.Computer, now time.Time, timeout time.Duration) []store.Computer {
	i.mu.Lock()
	defer i.mu.Unlock()
	var out []store.Computer
	for _, cx := range all {
		if cx.State != string(computer.StateRunning) {
			delete(i.lastUsed, cx.ID)
			continue
		}
		at, seen := i.lastUsed[cx.ID]
		if !seen || at.IsZero() {
			i.lastUsed[cx.ID] = now
			continue
		}
		if now.Sub(at) >= timeout {
			out = append(out, cx)
		}
	}
	return out
}

// inUse reports whether a run is going in the computer.
func (i *idleComputers) inUse(cx store.Computer) bool {
	return i.fleet.runs.computersInUse()[cx.ID]
}

// idleCheck names what an idle compaction check looked at: the home session's
// head entry and the fill the check measured against.
type idleCheck struct {
	head string
	fill int
}

// watchIdleCompaction checks the home session after Core has been idle. A
// check builds a whole run to measure the conversation, so one that found
// nothing to compact is not repeated until the conversation moves on: the
// session's head entry changes, or the fill setting does. A change of model,
// and with it of the context window, waits for the next entry like that.
func (s *Server) watchIdleCompaction(ctx context.Context) {
	ticker := time.NewTicker(idleSweepInterval)
	defer ticker.Stop()
	var nothing idleCheck
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			fill, idleFor := s.idleCompactionSettings(ctx)
			s.runs.mu.Lock()
			idle := len(s.runs.bySession) == 0 && time.Since(s.runs.lastImportant) >= idleFor
			s.runs.mu.Unlock()
			if !idle {
				continue
			}
			home, err := s.deps.Store.HomeSession(ctx, store.LocalOwner, "home")
			if err != nil {
				continue
			}
			check := idleCheck{head: home.HeadEntryID, fill: fill}
			if check == nothing {
				continue
			}
			_, _, err = s.runs.launch(ctx, home.ID, "", job{compact: true, idle: true, priority: inference.Maintenance, idleFill: fill, idleFor: idleFor})
			switch {
			case errors.Is(err, agent.ErrNothingToCompact):
				nothing = check
			case err != nil && !isConflict(err) && ctx.Err() == nil:
				s.log.Warn("start idle compaction", "error", err)
			}
		}
	}
}
