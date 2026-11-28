package server

import (
	"context"
	"net/http"

	"github.com/erlidev/eika/internal/sentry"
)

// maxImageHosts bounds one lookup: a message holds a handful of images.
const maxImageHosts = 50

// imageSourcesResponse is the body of GET /api/sessions/{id}/image-sources.
// Sources is keyed by the hosts as the client sent them.
type imageSourcesResponse struct {
	SessionID string            `json:"session_id"`
	Sources   map[string]string `json:"sources"`
}

// handleImageSources says where each host first appeared in a session, so the
// UI loads a remote image only when the model did not make up its URL
// (docs/design/sentry.md, section 5, "What the UI renders").
func (s *Server) handleImageSources(w http.ResponseWriter, r *http.Request) {
	sess, err := s.deps.Store.Session(r.Context(), r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	hosts := r.URL.Query()["host"]
	if len(hosts) > maxImageHosts {
		s.fail(w, r, invalidf("at most %d hosts", maxImageHosts))
		return
	}
	sources, err := imageSources(r.Context(), s.deps.Store, sess.ID, hosts)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, s.log, http.StatusOK, imageSourcesResponse{SessionID: sess.ID, Sources: sources})
}

// imageSources looks each host up in the session's destination index. A host
// with no record, or one that is not a valid host, is `model`.
func imageSources(ctx context.Context, log sentry.DestinationLog, session string, hosts []string) (map[string]string, error) {
	out := make(map[string]string, len(hosts))
	for _, h := range hosts {
		src := sentry.DestModel
		if c := sentry.CanonicalHost(h); c != "" {
			got, ok, err := log.DestinationSource(ctx, session, c)
			if err != nil {
				return nil, err
			}
			if ok {
				src = got
			}
		}
		out[h] = string(src)
	}
	return out, nil
}
