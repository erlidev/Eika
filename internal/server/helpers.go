package server

import (
	"context"
	"sync"
	"time"

	"github.com/erlidev/eika/internal/computer"
)

// The private computers, the memory computer and the skills installer, are
// not rows in computers, so the idle sweep over rows never sees them. They are
// kept by leases instead: each operation in one holds a lease on it, starting
// it if it is stopped, and the sweep stops a helper that holds no lease and
// has gone unused for the idle timeout. The next operation starts it again.

// helperLeases records which private computers are held and which are known
// to be running, by computer id.
type helperLeases struct {
	mu sync.Mutex
	// held counts the operations in progress in each computer.
	held map[string]int
	// up is set for a computer once an operation has made sure it runs, and
	// cleared when the sweep stops it, so that an operation in a computer that
	// is up does not ask Docker first.
	up map[string]bool
}

func (l *helperLeases) hold(id string, n int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.held == nil {
		l.held = make(map[string]int)
	}
	l.held[id] += n
}

func (l *helperLeases) holders(id string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.held[id]
}

func (l *helperLeases) isUp(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.up[id]
}

func (l *helperLeases) setUp(id string, up bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.up == nil {
		l.up = make(map[string]bool)
	}
	l.up[id] = up
}

// leaseHelper holds a private computer for one operation and returns what
// ends it. ensure makes the computer exist and run; it is called only when
// the computer is not known to be up. The computer's lock orders the lease
// against the sweep's stop: a stop that saw no lease completes before this
// lease starts the computer again.
func (s *Server) leaseHelper(ctx context.Context, id string, ensure func(context.Context) error) (func(), error) {
	defer s.computerLocks.lock(id)()
	if !s.helpers.isUp(id) {
		if err := ensure(ctx); err != nil {
			return nil, err
		}
		s.helpers.setUp(id, true)
	}
	s.helpers.hold(id, 1)
	return func() {
		s.idle.used(id, time.Now())
		s.helpers.hold(id, -1)
	}, nil
}

// leaseMemory holds the memory computer for one operation.
func (s *Server) leaseMemory(ctx context.Context) (func(), error) {
	id := s.memoryID.Load()
	if id == nil {
		rec, err := s.deps.Store.EnsureMemoryComputerID(ctx)
		if err != nil {
			return nil, err
		}
		s.memoryID.Store(&rec)
		id = &rec
	}
	return s.leaseHelper(ctx, *id, s.EnsureMemory)
}

// leaseSkills holds the skills installer for one operation.
func (s *Server) leaseSkills(ctx context.Context) (func(), error) {
	id := s.skillsID.Load()
	if id == nil {
		rec, err := s.deps.Store.EnsureSkillsComputerID(ctx)
		if err != nil {
			return nil, err
		}
		s.skillsID.Store(&rec)
		id = &rec
	}
	return s.leaseHelper(ctx, *id, s.EnsureSkillsInstaller)
}

// sweepHelpers stops each private computer that holds no lease and was last
// used at least timeout before now. One seen running for the first time counts
// as used now.
func (i *idleComputers) sweepHelpers(ctx context.Context, now time.Time, timeout time.Duration) {
	s := i.server
	for _, h := range []struct {
		name string
		id   *string
	}{{"memory", s.memoryID.Load()}, {"skills installer", s.skillsID.Load()}} {
		if h.id == nil {
			continue
		}
		id := *h.id
		// Under the lock no operation can take a lease, so a computer seen
		// unheld and unused stays that way until it is stopped.
		unlock := s.computerLocks.lock(id)
		if s.helpers.holders(id) > 0 {
			unlock()
			i.used(id, now)
			continue
		}
		host, err := s.deps.Computers.Inspect(ctx, id)
		if err != nil || host.State != computer.StateRunning {
			s.helpers.setUp(id, false)
			i.forget(id)
			unlock()
			continue
		}
		if at, seen := i.lastUse(id); !seen || now.Sub(at) < timeout {
			if !seen {
				i.used(id, now)
			}
			unlock()
			continue
		}
		err = s.deps.Computers.Stop(ctx, &host)
		if err == nil {
			s.helpers.setUp(id, false)
		}
		unlock()
		if err != nil {
			s.log.Error("stop idle helper computer", "helper", h.name, "error", err)
			continue
		}
		s.log.Info("idle helper computer stopped", "helper", h.name, "idle_timeout", timeout.String())
	}
}
