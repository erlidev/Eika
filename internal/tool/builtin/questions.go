package builtin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/erlidev/eika/internal/wait"
)

// ErrNoQuestion reports that no run is waiting for an answer to the given
// question, because it was answered already or its run ended.
var ErrNoQuestion = errors.New("question not found")

// ErrBadAnswer reports an answer a question does not accept, such as free
// text for a question that only offers options.
var ErrBadAnswer = errors.New("invalid answer")

// Questions holds the questions runs are waiting on, as one wait.Broker. The
// ask_user tool registers one and blocks; the server answers it from an HTTP
// request. One broker is shared by every run: a question id names a question
// anywhere.
type Questions struct {
	waits wait.Broker[Question, string]
}

// NewQuestions returns an empty broker.
func NewQuestions() *Questions { return &Questions{} }

// Question is one unanswered question, as the API reports it.
type Question struct {
	ID            string    `json:"id"`
	SessionID     string    `json:"session_id"`
	RunID         string    `json:"run_id"`
	CallID        string    `json:"call_id"`
	Text          string    `json:"question"`
	Options       []string  `json:"options,omitempty"`
	AllowFreeText bool      `json:"allow_free_text"`
	AskedAt       time.Time `json:"asked_at"`
}

// Answer delivers the answer to a waiting question. It reports ErrNoQuestion
// when nothing is waiting and ErrBadAnswer when the question does not accept
// this answer.
func (q *Questions) Answer(id, answer string) error {
	err := q.waits.Answer(id, answer)
	if errors.Is(err, wait.ErrNotWaiting) {
		return fmt.Errorf("answer question %s: %w", id, ErrNoQuestion)
	}
	return err
}

// Pending returns the questions waiting for an answer, oldest first.
func (q *Questions) Pending() []Question { return q.waits.Pending() }

// ask registers a question; the caller announces it and waits on the result.
func (q *Questions) ask(ctx context.Context, asked Question) (*wait.Wait[Question, string], error) {
	return q.waits.Register(ctx, asked.ID, asked, asked.ValidateAnswer)
}

// ValidateAnswer reports whether the question takes this answer.
func (q Question) ValidateAnswer(answer string) error {
	if answer == "" {
		return fmt.Errorf("answer question %s: %w: the answer is empty", q.ID, ErrBadAnswer)
	}
	if len(q.Options) == 0 || q.AllowFreeText {
		return nil
	}
	for _, o := range q.Options {
		if o == answer {
			return nil
		}
	}
	return fmt.Errorf("answer question %s: %w: %q is not one of the options", q.ID, ErrBadAnswer, answer)
}

// newQuestionID returns an identifier for one question.
func newQuestionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("q-%d", time.Now().UnixNano())
	}
	return "q-" + hex.EncodeToString(b[:])
}
