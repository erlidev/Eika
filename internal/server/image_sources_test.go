package server

import (
	"context"
	"testing"

	"github.com/erlidev/eika/internal/sentry"
)

type fakeDestinations struct {
	sentry.DestinationLog
	known map[string]sentry.DestSource
}

func (f fakeDestinations) DestinationSource(_ context.Context, _, host string) (sentry.DestSource, bool, error) {
	src, ok := f.known[host]
	return src, ok, nil
}

// An image whose host the model made up, or that is no host at all, is
// reported as `model`, which the UI never loads.
func TestImageSourcesDefaultToModel(t *testing.T) {
	log := fakeDestinations{known: map[string]sentry.DestSource{"cdn.example": sentry.DestSearch}}
	got, err := imageSources(t.Context(), log, "s1", []string{"CDN.example", "attacker.example", "not a host"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"CDN.example": "search", "attacker.example": "model", "not a host": "model"}
	for h, src := range want {
		if got[h] != src {
			t.Errorf("source of %q = %q, want %q", h, got[h], src)
		}
	}
}
