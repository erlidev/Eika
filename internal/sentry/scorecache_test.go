package sentry_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/erlidev/eika/internal/sentry"
	"github.com/erlidev/eika/internal/sentry/screen"
)

// The gate remembers the guard's scores, not its decisions: the same text does
// not reach the guard twice, another text does, a failed call is retried, and
// a changed threshold still applies to the remembered score.
func TestScoresAreCachedPerTextAndNotOnFailure(t *testing.T) {
	var calls atomic.Int32
	var down atomic.Bool
	guard := screenFunc(func(_ context.Context, texts []string) ([][]screen.Window, error) {
		calls.Add(1)
		if down.Load() {
			return nil, errors.New("guard down")
		}
		out := make([][]screen.Window, len(texts))
		for i, text := range texts {
			out[i] = []screen.Window{{Start: 0, End: len(text), Score: 0.7}}
		}
		return out, nil
	})
	var threshold atomic.Value
	threshold.Store(0.9)
	gate := sentry.New(sentry.Options{Audit: &records{}, Screen: guard,
		ScreenSettings: func(context.Context) (float64, bool, error) { return threshold.Load().(float64), false, nil }})
	ingest := func(text string) sentry.Ingested {
		t.Helper()
		out, err := gate.Ingest(t.Context(), []sentry.Segment{{Source: fetchSource, Text: text}})
		if err != nil || len(out) != 1 {
			t.Fatalf("ingest %q: %+v, %v", text, out, err)
		}
		return out[0]
	}

	ingest("first page")
	ingest("first page")
	if calls.Load() != 1 {
		t.Fatalf("the same text reached the guard %d times, want 1", calls.Load())
	}
	ingest("second page")
	if calls.Load() != 2 {
		t.Fatalf("a different text must reach the guard: %d calls", calls.Load())
	}

	threshold.Store(0.5)
	if got := ingest("first page"); got.Removed != 1 || calls.Load() != 2 {
		t.Fatalf("a lower threshold must remove from the remembered score without a call: %+v, %d calls", got, calls.Load())
	}

	down.Store(true)
	for range 2 {
		if got := ingest("third page"); got.Removed != 0 {
			t.Fatalf("an unscored text cannot be removed: %+v", got)
		}
	}
	if calls.Load() != 4 {
		t.Fatalf("a failed screen must not be remembered: %d calls, want 4", calls.Load())
	}
}
