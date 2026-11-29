package sentry

import (
	"context"
	"fmt"

	"github.com/erlidev/eika/internal/sentry/screen"
)

// screenSettings returns the threshold for content ingested from outside and
// whether screening is required: the runtime settings when Core supplies them,
// else the deployment's threshold with screening optional.
func (g *gate) screenSettings(ctx context.Context) (threshold float64, required bool, err error) {
	if g.ScreenSettings == nil {
		return g.Threshold, false, nil
	}
	if threshold, required, err = g.ScreenSettings(ctx); err != nil {
		return 0, false, fmt.Errorf("sentry: read screen settings: %w", err)
	}
	return threshold, required, nil
}

// storedTextSettings returns the same for text that is kept and later reaches
// the model's context as it is (a memory, a skill, a routine prompt): the
// memory threshold replaces the ingest one when it is set.
//
// Only a memory write acts on required, because only it is an agent's action
// that must not leave unscreened text behind: with the guard down it is
// rejected. A skill install and a routine prompt are the user's own; the check
// warns and never blocks, so CheckSkill and CheckRoutine ignore required.
func (g *gate) storedTextSettings(ctx context.Context) (threshold float64, required bool, err error) {
	if threshold, required, err = g.screenSettings(ctx); err != nil {
		return 0, false, err
	}
	if g.MemoryThreshold != nil {
		if threshold, err = g.MemoryThreshold(ctx); err != nil {
			return 0, false, fmt.Errorf("sentry: read memory threshold: %w", err)
		}
	}
	return threshold, required, nil
}

// hit is a window at or over the threshold, as a byte range of texts[Text]
// that starts and ends on character boundaries.
type hit struct {
	Text       int
	Start, End int
	Score      float64
}

// hits returns every window of windows[i] at or over threshold, clamped to
// texts[i] and moved to character boundaries; a window that is empty after
// that is skipped. They come in the order given.
func hits(texts []string, windows [][]screen.Window, threshold float64) []hit {
	var out []hit
	for i, ws := range windows {
		for _, w := range ws {
			if w.Score < threshold {
				continue
			}
			start, end := runeStart(texts[i], max(w.Start, 0)), runeStart(texts[i], min(w.End, len(texts[i])))
			if start < end {
				out = append(out, hit{Text: i, Start: start, End: end, Score: w.Score})
			}
		}
	}
	return out
}
