package wait_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/erlidev/eika/internal/wait"
)

type result struct {
	answer string
	err    error
}

func start(t *testing.T, w *wait.Wait[string, string]) <-chan result {
	t.Helper()
	out := make(chan result, 1)
	go func() {
		a, err := w.Wait()
		out <- result{a, err}
	}()
	return out
}

func TestAnswerReachesTheWaiterAndRejectedAnswersLeaveItPending(t *testing.T) {
	var b wait.Broker[string, string]
	errNo := errors.New("no")
	w, err := b.Register(t.Context(), "a", "first", func(a string) error {
		if a == "bad" {
			return errNo
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	got := start(t, w)

	if err := b.Answer("a", "bad"); !errors.Is(err, errNo) || !b.Has("a") {
		t.Fatalf("a rejected answer = %v, pending %v; want the check's error and the wait kept", err, b.Has("a"))
	}
	if p := b.Pending(); len(p) != 1 || p[0] != "first" {
		t.Fatalf("pending = %v", p)
	}
	if err := b.Answer("a", "yes"); err != nil {
		t.Fatal(err)
	}
	if r := <-got; r.err != nil || r.answer != "yes" {
		t.Fatalf("wait = %+v", r)
	}
	if err := b.Answer("a", "again"); !errors.Is(err, wait.ErrNotWaiting) {
		t.Fatalf("a second answer = %v, want ErrNotWaiting", err)
	}
}

func TestCancellingTheRunReleasesTheWaiterAndTheWait(t *testing.T) {
	var b wait.Broker[string, string]
	ctx, cancel := context.WithCancel(t.Context())
	w, _ := b.Register(ctx, "a", "q", nil)
	got := start(t, w)
	cancel()
	if r := <-got; !errors.Is(r.err, context.Canceled) {
		t.Fatalf("wait = %+v, want the context's error", r)
	}
	if err := b.Answer("a", "late"); !errors.Is(err, wait.ErrNotWaiting) {
		t.Fatalf("answering a cancelled wait = %v, want ErrNotWaiting", err)
	}
	w.Close()
	if len(b.Pending()) != 0 {
		t.Fatal("a closed wait is still listed")
	}
}

func TestThePolicyDecidesWhatAnUnansweredWaitReturns(t *testing.T) {
	b := wait.Broker[string, string]{Policy: func(q string) wait.Terms[string] {
		if q == "fails" {
			return wait.Terms[string]{Timeout: time.Millisecond}
		}
		return wait.Terms[string]{Timeout: time.Millisecond, OnTimeout: func() (string, error) { return "assume " + q, nil }}
	}}
	w, _ := b.Register(t.Context(), "a", "yes", nil)
	if a, err := w.Wait(); err != nil || a != "assume yes" {
		t.Fatalf("wait = %q, %v; want the policy's fallback", a, err)
	}
	w, _ = b.Register(t.Context(), "b", "fails", nil)
	if _, err := w.Wait(); !errors.Is(err, wait.ErrTimedOut) {
		t.Fatalf("wait = %v, want ErrTimedOut", err)
	}
}
