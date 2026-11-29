// Package wait is the one place a run stops to wait for a person. A caller
// registers a wait under an id, announces it however it likes, and blocks on
// it; whoever holds the answer delivers it by id. The ask_user tool, a
// subagent's question to Eika and an MCP server's elicitation are all waits.
//
// How long a wait lasts, and what it yields when nobody answers, is decided in
// one place: the broker's Policy. The zero Policy waits until the answer comes
// or the run ends.
package wait

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"
)

// ErrNotWaiting reports that nothing waits under the id: it was answered, or
// its run ended.
var ErrNotWaiting = errors.New("nothing is waiting for an answer")

// ErrTimedOut is what a wait yields when its Policy gave it a time limit and
// no fallback.
var ErrTimedOut = errors.New("no answer arrived in time")

// Terms say how one wait ends when nobody answers it.
type Terms[A any] struct {
	// Timeout is how long to wait for an answer. Zero waits until the answer
	// comes or the wait's context ends.
	Timeout time.Duration
	// OnTimeout returns the result of a wait that timed out, such as a
	// default answer so the run carries on. Nil fails the wait with
	// ErrTimedOut. A wait whose context ended always returns that error.
	OnTimeout func() (A, error)
}

// Policy chooses the terms of a wait from what is being asked.
type Policy[Q, A any] func(info Q) Terms[A]

// Broker holds the waits of one kind: Q describes what is asked, A is the
// answer. The zero value is ready to use and waits forever. It is safe for
// concurrent use and must not be copied.
type Broker[Q, A any] struct {
	// Policy decides how each wait ends without an answer. Nil never times a
	// wait out. Set it before the first wait.
	Policy Policy[Q, A]

	mu      sync.Mutex
	seq     uint64
	pending map[string]*entry[Q, A]
}

type entry[Q, A any] struct {
	info   Q
	seq    uint64
	ctx    context.Context
	accept func(A) error
	answer chan A
}

// Wait is one registered wait. Use it from the goroutine that registered it.
type Wait[Q, A any] struct {
	b  *Broker[Q, A]
	id string
	e  *entry[Q, A]
}

// Register records a wait for id, so that Answer can reach it, and returns it
// for the caller to announce and block on. info is what Pending reports. accept,
// when set, checks an answer before it is delivered: a non-nil error rejects it
// and the wait stays pending. ctx is the run's: once it ends the wait takes no
// answers. The caller must Close the wait.
func (b *Broker[Q, A]) Register(ctx context.Context, id string, info Q, accept func(A) error) (*Wait[Q, A], error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, taken := b.pending[id]; taken {
		return nil, fmt.Errorf("register wait %s: already waiting", id)
	}
	if b.pending == nil {
		b.pending = map[string]*entry[Q, A]{}
	}
	b.seq++
	e := &entry[Q, A]{info: info, seq: b.seq, ctx: ctx, accept: accept, answer: make(chan A, 1)}
	b.pending[id] = e
	return &Wait[Q, A]{b: b, id: id, e: e}, nil
}

// Wait blocks until the answer arrives, the Policy's timeout passes or the
// registering context ends.
func (w *Wait[Q, A]) Wait() (A, error) {
	var zero A
	var terms Terms[A]
	if w.b.Policy != nil {
		terms = w.b.Policy(w.e.info)
	}
	ctx := w.e.ctx
	if terms.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, terms.Timeout)
		defer cancel()
	}
	select {
	case a := <-w.e.answer:
		return a, nil
	case <-ctx.Done():
	}
	// Answer takes a wait out of the broker before it sends, so a wait that is
	// already gone has its answer in the channel: deliver it rather than lose it.
	if !w.b.drop(w.id, w.e) {
		return <-w.e.answer, nil
	}
	if err := w.e.ctx.Err(); err != nil {
		return zero, err
	}
	if terms.OnTimeout != nil {
		return terms.OnTimeout()
	}
	return zero, ErrTimedOut
}

// Close forgets the wait. It is harmless after an answer.
func (w *Wait[Q, A]) Close() { w.b.drop(w.id, w.e) }

// drop removes e and reports whether it was still pending.
func (b *Broker[Q, A]) drop(id string, e *entry[Q, A]) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending[id] != e {
		return false
	}
	delete(b.pending, id)
	return true
}

// Answer delivers a to the wait under id. It returns ErrNotWaiting when
// nothing waits, or the error the wait's accept check gave, leaving the wait
// as it was.
func (b *Broker[Q, A]) Answer(id string, a A) error { return b.AnswerThen(id, a, nil) }

// AnswerThen is Answer with a step between accepting the answer and delivering
// it, for a caller that must record the wait as over first. commit runs with
// the broker locked, so it must not call the broker; if it fails the answer is
// not delivered.
func (b *Broker[Q, A]) AnswerThen(id string, a A, commit func() error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.pending[id]
	if !ok || e.ctx.Err() != nil {
		return ErrNotWaiting
	}
	if e.accept != nil {
		if err := e.accept(a); err != nil {
			return err
		}
	}
	if commit != nil {
		if err := commit(); err != nil {
			return err
		}
	}
	delete(b.pending, id)
	// The channel is buffered and the wait is out of the map, so exactly one
	// answer is delivered and no answerer blocks.
	e.answer <- a
	return nil
}

// Has reports whether a wait under id can still take an answer.
func (b *Broker[Q, A]) Has(id string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	e, ok := b.pending[id]
	return ok && e.ctx.Err() == nil
}

// Pending describes the waits that can still take an answer, oldest first.
func (b *Broker[Q, A]) Pending() []Q {
	b.mu.Lock()
	defer b.mu.Unlock()
	live := make([]*entry[Q, A], 0, len(b.pending))
	for _, e := range b.pending {
		if e.ctx.Err() == nil {
			live = append(live, e)
		}
	}
	slices.SortFunc(live, func(x, y *entry[Q, A]) int { return cmp.Compare(x.seq, y.seq) })
	out := make([]Q, len(live))
	for i, e := range live {
		out[i] = e.info
	}
	return out
}
