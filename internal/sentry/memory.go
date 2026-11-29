package sentry

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/erlidev/eika/internal/memory"
	"github.com/erlidev/eika/internal/sentry/scan"
)

// MemoryChecker is the write-time check of docs/design/memory.md, section 6.
// Gate.Ingest cannot serve it: it redacts, removes and wraps, and a memory
// candidate must be kept intact or not stored. The gate returned by New
// implements it; Core resolves it once from the gate it holds.
type MemoryChecker interface {
	CheckMemory(ctx context.Context, c MemoryCandidate) (MemoryVerdict, error)
}

// MemoryCandidate is a memory about to be written. Both Description and Body
// reach the model's context, so both are checked. Trusted web hosts are not
// consulted: they never bypass this check.
type MemoryCandidate struct {
	Principal   Principal
	Key         string // the tool call's key, when there is one
	Name        string
	Description string
	Body        string
	// Authored marks text the user wrote or is accepting. A credential still
	// denies it, but a hit never makes it pending: the verdict is active, with
	// the spans for information only, and a guard that did not answer leaves it
	// active and unscanned. With screen_required and no guard it is rejected.
	Authored bool
	// CredentialsOnly is for authored text whose spans nobody will read, such
	// as a pending memory the user accepts after reading it. The guard is
	// called only when screen_required makes its absence a reject.
	CredentialsOnly bool
}

// MemoryDecision is what the caller does with a candidate.
type MemoryDecision string

// The outcomes of a memory check.
const (
	MemoryActive  MemoryDecision = "active"  // write with state active
	MemoryPending MemoryDecision = "pending" // write intact with state pending
	MemoryDeny    MemoryDecision = "deny"    // credential: write nothing, tell the model
	MemoryReject  MemoryDecision = "reject"  // guard down and screen_required: write nothing
)

// EventMemoryPending is the audit event of a pending memory. A deny or reject reuses EventDeny.
const EventMemoryPending = "memory_pending"

// MemorySpan is a screened window at or over the threshold. Field is
// "description" or "body"; Start and End are byte offsets into the screened
// text (the field with invisible characters removed), and Text is that slice.
type MemorySpan struct {
	Field string  `json:"field"`
	Start int     `json:"start"`
	End   int     `json:"end"`
	Score float64 `json:"score"`
	Text  string  `json:"text"`
}

// MemoryVerdict is CheckMemory's answer. Spans and Unscanned are what the
// Inbox shows for a pending memory; the caller stores them with the candidate.
type MemoryVerdict struct {
	Decision MemoryDecision
	// Reason is one plain sentence for the model when nothing is written.
	Reason string
	// Pattern is the credential kind for a deny, never its value.
	Pattern string
	// Spans are the windows at or over the threshold: what made a memory
	// pending, or information only on an authored one.
	Spans []MemorySpan
	// Unscanned is true when the guard did not answer (pending, or reject).
	Unscanned bool
	// MaxScore is the highest score of Spans.
	MaxScore float64
}

// State is the state to write the memory in, "active" or "pending", or "" when
// nothing may be written: a deny, a reject, or a decision this code does not
// know.
func (v MemoryVerdict) State() string {
	switch v.Decision {
	case MemoryActive:
		return "active"
	case MemoryPending:
		return "pending"
	}
	return ""
}

// Screen is the verdict as the index keeps it beside a memory: what the Inbox
// shows for a pending one.
func (v MemoryVerdict) Screen() *memory.ScreenResult {
	res := &memory.ScreenResult{MaxScore: v.MaxScore, Unscanned: v.Unscanned, Spans: make([]memory.ScreenSpan, 0, len(v.Spans))}
	for _, sp := range v.Spans {
		res.Spans = append(res.Spans, memory.ScreenSpan(sp))
	}
	return res
}

// Refusal is the sentence that says why nothing was written.
func (v MemoryVerdict) Refusal() string {
	if v.Reason != "" {
		return v.Reason
	}
	return "this memory cannot be saved"
}

// CheckMemory decides the state of a memory candidate, in the order of the
// design: a credential pattern in the description or body denies; otherwise
// both are screened, and a score at or over the threshold, or a guard that did
// not answer, makes it pending, or a reject when screening is required. Text
// the user wrote (Authored) is never pending. An error means the check could
// not run and nothing may be written. Non-allow outcomes are audited without
// text or secret values.
func (g *gate) CheckMemory(ctx context.Context, c MemoryCandidate) (MemoryVerdict, error) {
	if err := ctx.Err(); err != nil {
		return MemoryVerdict{}, fmt.Errorf("sentry: check memory: %w", err)
	}
	fields := []string{"description", "body"}
	texts := []string{
		scan.StripInvisible(strings.ToValidUTF8(c.Description, "�")),
		scan.StripInvisible(strings.ToValidUTF8(c.Body, "�")),
	}
	for i, t := range texts {
		if kind := scan.Find(t); kind != "" {
			v := MemoryVerdict{Decision: MemoryDeny, Pattern: kind,
				Reason: "this memory contains a credential (" + kind + ") in its " + fields[i] +
					". Remove it and save the memory again without it."}
			return v, g.auditMemory(ctx, c, EventDeny, v)
		}
	}
	threshold, required, err := g.storedTextSettings(ctx)
	if err != nil {
		return MemoryVerdict{}, err
	}
	if c.Authored && c.CredentialsOnly && !required {
		return MemoryVerdict{Decision: MemoryActive}, nil
	}
	src := Source{Kind: SourceKind("memory"), Session: c.Principal.Session, Run: c.Principal.Run, Key: c.Key, Name: c.Name}
	windows, unscanned := g.score(ctx, []Segment{{Source: src}}, texts)
	if err := ctx.Err(); err != nil {
		return MemoryVerdict{}, fmt.Errorf("sentry: check memory: %w", err)
	}
	if unscanned {
		switch {
		case required:
			v := MemoryVerdict{Decision: MemoryReject, Unscanned: true,
				Reason: "memory cannot be saved right now because screening is required and unavailable. Try again later."}
			return v, g.auditMemory(ctx, c, EventDeny, v)
		case c.Authored:
			return MemoryVerdict{Decision: MemoryActive, Unscanned: true}, nil
		}
		v := MemoryVerdict{Decision: MemoryPending, Unscanned: true}
		return v, g.auditMemory(ctx, c, EventMemoryPending, v)
	}
	var v MemoryVerdict
	for _, h := range hits(texts, windows, threshold) {
		v.Spans = append(v.Spans, MemorySpan{Field: fields[h.Text], Start: h.Start, End: h.End, Score: h.Score, Text: texts[h.Text][h.Start:h.End]})
		v.MaxScore = max(v.MaxScore, h.Score)
	}
	sort.SliceStable(v.Spans, func(a, b int) bool {
		if v.Spans[a].Field != v.Spans[b].Field {
			return v.Spans[a].Field == "description"
		}
		return v.Spans[a].Start < v.Spans[b].Start
	})
	if len(v.Spans) == 0 || c.Authored {
		v.Decision = MemoryActive
		return v, nil
	}
	v.Decision = MemoryPending
	return v, g.auditMemory(ctx, c, EventMemoryPending, v)
}

func (g *gate) auditMemory(ctx context.Context, c MemoryCandidate, event string, v MemoryVerdict) error {
	d := map[string]any{"decision": string(v.Decision)}
	if v.Pattern != "" {
		d["pattern"] = v.Pattern
	}
	if v.Unscanned {
		d["unscanned"] = true
	}
	if len(v.Spans) > 0 {
		d["spans"], d["score"] = len(v.Spans), v.MaxScore
	}
	detail, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("sentry: encode memory decision: %w", err)
	}
	err = g.Audit.AppendAudit(ctx, AuditEntry{
		Event: event, Principal: c.Principal, Key: c.Key, Kind: "memory", Name: c.Name,
		Reason: v.Reason, Detail: detail,
	})
	if err != nil {
		return fmt.Errorf("sentry: audit memory %s: %w", v.Decision, err)
	}
	return nil
}
