package server

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/erlidev/eika/internal/memory"
	"github.com/erlidev/eika/internal/sentry"
)

// memoryRescreen runs the re-screen of pending memories one pass at a time. A
// trigger that arrives during a pass asks for one more after it, so a guard
// that goes down and up again while a pass runs is neither missed nor run twice
// at once. It owns its goroutine and the context that bounds it, which close
// cancels.
type memoryRescreen struct {
	pass   func(context.Context)
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	mu      sync.Mutex
	running bool
	again   bool
}

func newMemoryRescreen(pass func(context.Context)) *memoryRescreen {
	ctx, cancel := context.WithCancel(context.Background())
	return &memoryRescreen{pass: pass, ctx: ctx, cancel: cancel}
}

// trigger starts a pass in the background, or asks the running one to go round
// again. It never blocks, and a nil memoryRescreen does nothing.
func (r *memoryRescreen) trigger() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ctx.Err() != nil {
		return
	}
	if r.running {
		r.again = true
		return
	}
	r.running = true
	r.wg.Go(r.loop)
}

func (r *memoryRescreen) loop() {
	for {
		r.pass(r.ctx)
		r.mu.Lock()
		if !r.again || r.ctx.Err() != nil {
			r.running = false
			r.mu.Unlock()
			return
		}
		r.again = false
		r.mu.Unlock()
	}
}

// close stops the running pass and waits for it.
func (r *memoryRescreen) close() {
	if r == nil {
		return
	}
	r.cancel()
	r.wg.Wait()
}

// rescreenPendingMemories gives a second look to the memories that went
// pending only because the guard did not answer: they carry a screen verdict
// that is unscanned and has no spans. One that screens clean now is made
// active. A memory that was pending for a hit, or for any other reason (a file
// edited outside Eika carries no verdict), is left as it is, and so is one the
// user answered or edited since it was read: the writer's content_sha check
// refuses the change. The pass ends at the first answer that says the guard is
// still unavailable.
func (s *Server) rescreenPendingMemories(ctx context.Context) {
	mw := s.memory.current()
	if mw == nil {
		return
	}
	q := memory.ListQuery{State: "pending", Limit: memory.MaxListLimit}
	for {
		page, err := mw.List(ctx, q)
		if err != nil {
			if ctx.Err() == nil {
				s.log.Warn("list pending memories to screen again", "error", err)
			}
			return
		}
		for _, m := range page {
			if stop := s.rescreenMemory(ctx, mw, m.Name); stop {
				return
			}
		}
		if len(page) < q.Limit {
			return
		}
		last := page[len(page)-1]
		at, err := time.Parse(time.RFC3339, last.Updated)
		if err != nil {
			return
		}
		q.AfterUpdated, q.AfterName = at, last.Name
	}
}

// rescreenMemory screens one pending memory again and reports whether the
// pass should stop.
func (s *Server) rescreenMemory(ctx context.Context, mw *memory.Writer, name string) (stop bool) {
	rec, err := mw.Get(ctx, name)
	if errors.Is(err, memory.ErrNotFound) {
		return false
	}
	if err != nil {
		s.log.Warn("read pending memory to screen again", "memory", name, "error", err)
		return true
	}
	if rec.State != "pending" || rec.Screen == nil || !rec.Screen.Unscanned || len(rec.Screen.Spans) > 0 {
		return false
	}
	v, err := s.checkMemory(ctx, sentry.MemoryCandidate{Name: name, Description: rec.Description, Body: rec.Body})
	if err != nil || v.Decision != sentry.MemoryActive {
		// A hit, an unavailable guard, a credential or an error: the memory
		// stays pending. Only a guard that is still down ends the pass.
		if err != nil && ctx.Err() == nil {
			s.log.Warn("screen pending memory again", "memory", name, "error", err)
		}
		return err != nil || v.Unscanned
	}
	_, err = mw.Accept(ctx, memory.Edit{Name: name, IfSHA: rec.ContentSHA,
		Description: rec.Description, Type: rec.Type, Body: rec.Body, Expires: rec.Expires})
	switch {
	case errors.Is(err, memory.ErrStale), errors.Is(err, memory.ErrNotPending), errors.Is(err, memory.ErrNotFound):
		return false // the user got there first
	case err != nil:
		s.log.Warn("accept screened memory", "memory", name, "error", err)
		return true
	}
	s.auditMemory(ctx, name, "rescreen_accept", nil)
	return false
}
