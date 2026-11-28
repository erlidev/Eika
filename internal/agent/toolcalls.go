package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/erlidev/eika/internal/provider"
	"github.com/erlidev/eika/internal/tool"
)

// maxParallelToolCalls bounds how many read-only calls of one reply run at the
// same time.
const maxParallelToolCalls = 4

// runToolCalls runs the calls of one reply and appends their results in the
// order of the calls. Consecutive calls whose tools are read-only run
// together, up to maxParallelToolCalls at a time; any other call runs alone
// and is a barrier, so nothing that follows it starts before it has finished,
// and it starts after everything before it has. A call that fails ends the
// reply: it and the calls that did not finish are answered as abandoned, so
// that every call has exactly one result, and the calls that did finish keep
// theirs.
func (a *Agent) runToolCalls(ctx context.Context, s *Session, runID string, g *guard, calls []provider.ToolCall) error {
	for i := 0; i < len(calls); {
		n := a.readOnlyRun(calls[i:])
		var err error
		if n < 2 {
			n = 1
			err = a.runToolCall(ctx, s, runID, g, calls[i])
			if err != nil {
				return errors.Join(err, a.abandonToolCalls(ctx, s, runID, calls[i:], err))
			}
		} else if err = a.runReadOnlyCalls(ctx, s, runID, g, calls[i:i+n]); err != nil {
			return errors.Join(err, a.abandonToolCalls(ctx, s, runID, calls[i+n:], err))
		}
		i += n
	}
	return nil
}

// readOnlyRun counts the calls at the start of calls whose tools are known and
// read-only. An unknown tool answers at once and is not worth a goroutine.
func (a *Agent) readOnlyRun(calls []provider.ToolCall) int {
	tools := a.registry()
	if tools == nil {
		return 0
	}
	n := 0
	for _, c := range calls {
		if t, ok := tools.Get(c.Name); !ok || tool.SideEffecting(t) {
			break
		}
		n++
	}
	return n
}

// runToolCall runs one tool call and records its result.
func (a *Agent) runToolCall(ctx context.Context, s *Session, runID string, g *guard, call provider.ToolCall) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("run turn: %w", err)
	}
	result, err := a.callTool(ctx, s, runID, call, g.repeated(call))
	if err != nil {
		return err
	}
	return a.appendTerminal(ctx, s, runID, result)
}

// toolOutcome is what one call of a parallel run came to.
type toolOutcome struct {
	result provider.Message
	// err is why the call has no result: it failed, or it never started.
	err error
}

// runReadOnlyCalls runs calls together and appends each result as soon as it
// and the results before it are in. It returns once every call has finished,
// and has answered the calls that have no result of their own as abandoned.
func (a *Agent) runReadOnlyCalls(ctx context.Context, s *Session, runID string, g *guard, calls []provider.ToolCall) error {
	// The guard counts repeats in the order of the calls, which a goroutine
	// cannot know.
	repeats := make([]int, len(calls))
	for i, c := range calls {
		repeats[i] = g.repeated(c)
	}
	batchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	outcomes := make([]chan toolOutcome, len(calls))
	slots := make(chan struct{}, maxParallelToolCalls)
	var wg sync.WaitGroup
	for i, c := range calls {
		outcomes[i] = make(chan toolOutcome, 1)
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-batchCtx.Done():
				outcomes[i] <- toolOutcome{err: fmt.Errorf("run turn: %w", batchCtx.Err())}
				return
			}
			result, err := a.callTool(batchCtx, s, runID, c, repeats[i])
			outcomes[i] <- toolOutcome{result: result, err: err}
		})
	}
	defer wg.Wait()

	var failure error
	var joined error
	for i, c := range calls {
		out := <-outcomes[i]
		if out.err == nil {
			if out.err = a.appendTerminal(ctx, s, runID, out.result); out.err == nil {
				continue
			}
		}
		if failure == nil {
			failure = out.err
			cancel()
		}
		joined = errors.Join(joined, a.abandonToolCalls(ctx, s, runID, []provider.ToolCall{c}, failure))
	}
	return errors.Join(failure, joined)
}
