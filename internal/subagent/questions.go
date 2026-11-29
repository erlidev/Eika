package subagent

import (
	"context"
	"fmt"

	"github.com/erlidev/eika/internal/store"
	"github.com/erlidev/eika/internal/wait"
)

// Ask parks the active child with reason until Message supplies an accepted
// answer or ctx ends. Notify runs after the question can take an answer,
// outside the service lock. The caller owns validation and notice delivery.
func (s *Service) Ask(ctx context.Context, id, questionID, reason string, accept func(string) error, notify func(context.Context, store.Session)) (string, error) {
	if err := validText("question id", questionID, 128); err != nil {
		return "", err
	}
	if err := validText("question", reason, 16384); err != nil {
		return "", err
	}
	s.mu.Lock()
	child, err := s.store.Session(ctx, id)
	active := s.active[id]
	if err == nil && (active == nil || active.cancelled || active.question != "" || ctx.Err() != nil) {
		err = fmt.Errorf("subagent has no active run available for a question")
	}
	var pending *wait.Wait[struct{}, string]
	if err == nil {
		pending, err = s.questions.Register(ctx, questionID, struct{}{}, accept)
	}
	if err == nil {
		child, err = s.state(ctx, child, store.SessionWaiting, reason)
		if err != nil {
			pending.Close()
		}
	}
	if err != nil {
		s.mu.Unlock()
		return "", err
	}
	active.question = questionID
	s.mu.Unlock()
	defer func() {
		pending.Close()
		s.mu.Lock()
		if active.question == questionID {
			active.question = ""
		}
		s.mu.Unlock()
	}()
	notify(ctx, child)
	return pending.Wait()
}

// PendingQuestion reports whether the question is still waiting for an answer.
func (s *Service) PendingQuestion(id string) bool { return s.questions.Has(id) }
