package agent_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/erlidev/eika/internal/provider"
	"github.com/erlidev/eika/internal/provider/providertest"
	"github.com/erlidev/eika/internal/tool"
)

// callLog records when the tools of a test started and ended.
type callLog struct {
	mu     sync.Mutex
	events []string
}

func (l *callLog) add(e string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

func (l *callLog) at(e string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Index(l.events, e)
}

// latch opens once n callers have arrived, which only happens when they run
// at the same time.
type latch struct {
	left atomic.Int32
	open chan struct{}
}

func newLatch(n int) *latch {
	l := &latch{open: make(chan struct{})}
	l.left.Store(int32(n))
	return l
}

func (l *latch) meet(ctx context.Context) error {
	if l.left.Add(-1) == 0 {
		close(l.open)
	}
	select {
	case <-l.open:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(3 * time.Second):
		return errors.New("the calls did not overlap")
	}
}

// probe is a tool that logs when it runs and then does what a test says.
type probe struct {
	name     string
	readOnly bool
	log      *callLog
	run      func(ctx context.Context) error
}

func (p probe) Name() string        { return p.name }
func (p probe) Description() string { return "test tool " + p.name }
func (p probe) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{}}`)
}
func (p probe) ReadOnly() bool { return p.readOnly }
func (p probe) Call(ctx context.Context, _ tool.CallContext, _ json.RawMessage) (tool.Result, error) {
	p.log.add("start " + p.name)
	if p.run != nil {
		if err := p.run(ctx); err != nil {
			return tool.Result{}, err
		}
	}
	p.log.add("end " + p.name)
	return tool.Text("result of " + p.name), nil
}

func TestReadOnlyToolCallsRunTogetherAndStoreInCallOrder(t *testing.T) {
	cases := []struct {
		name  string
		tools func(l *callLog, cancel context.CancelFunc) []tool.Tool
		// ended is the number of calls that finish with a result of their own.
		ended int
		check func(t *testing.T, l *callLog, results map[string]provider.Message)
	}{
		{
			name: "read-only calls overlap and the slow first one is stored first",
			tools: func(l *callLog, _ context.CancelFunc) []tool.Tool {
				meet, last := newLatch(3), make(chan struct{})
				wait := func(ctx context.Context) error { return meet.meet(ctx) }
				return []tool.Tool{
					probe{name: "t1", readOnly: true, log: l, run: func(ctx context.Context) error {
						if err := wait(ctx); err != nil {
							return err
						}
						<-last
						return nil
					}},
					probe{name: "t2", readOnly: true, log: l, run: wait},
					probe{name: "t3", readOnly: true, log: l, run: func(ctx context.Context) error {
						defer close(last)
						return wait(ctx)
					}},
					probe{name: "t4", log: l},
				}
			},
			ended: 4,
			check: func(t *testing.T, l *callLog, _ map[string]provider.Message) {
				if l.at("end t3") > l.at("end t1") {
					t.Error("the slow first call finished before the others; the test proved nothing about order")
				}
			},
		},
		{
			name: "a side-effecting call waits for the calls before it and holds back the ones after it",
			tools: func(l *callLog, _ context.CancelFunc) []tool.Tool {
				before, after := newLatch(2), newLatch(2)
				return []tool.Tool{
					probe{name: "t1", readOnly: true, log: l, run: before.meet},
					probe{name: "t2", readOnly: true, log: l, run: before.meet},
					probe{name: "t3", log: l},
					probe{name: "t4", readOnly: true, log: l, run: after.meet},
					probe{name: "t5", readOnly: true, log: l, run: after.meet},
				}
			},
			ended: 5,
			check: func(t *testing.T, l *callLog, _ map[string]provider.Message) {
				for _, c := range [][2]string{{"end t1", "start t3"}, {"end t2", "start t3"}, {"end t3", "start t4"}, {"end t3", "start t5"}} {
					if l.at(c[0]) < 0 || l.at(c[0]) > l.at(c[1]) {
						t.Errorf("%q did not come before %q", c[0], c[1])
					}
				}
			},
		},
		{
			name: "a cancelled run keeps the finished results and abandons the rest once",
			tools: func(l *callLog, cancel context.CancelFunc) []tool.Tool {
				started := newLatch(2)
				stuck := func(ctx context.Context) error {
					_ = started.meet(ctx)
					<-ctx.Done()
					return ctx.Err()
				}
				return []tool.Tool{
					probe{name: "t1", readOnly: true, log: l},
					probe{name: "t2", readOnly: true, log: l, run: stuck},
					probe{name: "t3", readOnly: true, log: l, run: func(ctx context.Context) error {
						_ = started.meet(ctx)
						cancel()
						<-ctx.Done()
						return ctx.Err()
					}},
				}
			},
			ended: 1,
			check: func(t *testing.T, _ *callLog, results map[string]provider.Message) {
				if results["c1"].IsError {
					t.Errorf("the finished call lost its result: %+v", results["c1"])
				}
				for _, id := range []string{"c2", "c3"} {
					if !results[id].IsError {
						t.Errorf("%s = %+v, want an abandoned result", id, results[id])
					}
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			l := &callLog{}
			tools := tc.tools(l, cancel)
			var calls []provider.ToolCall
			for i, tl := range tools {
				calls = append(calls, providertest.Call("c"+string(rune('1'+i)), tl.Name(), map[string]any{}))
			}
			f := newFixture(t, []providertest.Step{providertest.Calls("", calls...), providertest.Text("done")}, tools...)
			err := f.agent.Run(ctx, f.session, provider.UserMessage("go"))
			if tc.ended == len(tools) && err != nil {
				t.Fatalf("Run: %v", err)
			}
			if tc.ended < len(tools) && !errors.Is(err, context.Canceled) {
				t.Fatalf("Run error = %v, want context.Canceled", err)
			}

			stored := f.store.Messages("session-1")
			assistant := stored[1]
			var order []string
			for _, m := range stored {
				if m.Role == provider.RoleTool {
					order = append(order, m.ToolCallID)
				}
			}
			var want []string
			for _, c := range assistant.ToolCalls {
				want = append(want, c.ID)
			}
			if !slices.Equal(order, want) {
				t.Errorf("results are stored as %v, want one per call in call order %v", order, want)
			}
			tc.check(t, l, resultsByBackendID(stored))
		})
	}
}
