package server

import (
	"context"
	"net/http"
	"time"
)

// systemCheckTimeout bounds how long GET /api/system waits for the Docker
// daemon, so a socket that hangs shows up as a failed check rather than a
// request that never ends.
const systemCheckTimeout = 5 * time.Second

// systemResponse is the body of GET /api/system: what the setup screens check
// before the first computer is made.
type systemResponse struct {
	Docker       dockerStatus `json:"docker"`
	SandboxImage imageStatus  `json:"sandbox_image"`
	Sandbox      sandboxHost  `json:"sandbox"`
	Providers    int          `json:"providers"`
	Models       int          `json:"models"`
}

// dockerStatus says whether the harness can use the Docker socket.
type dockerStatus struct {
	Reachable bool `json:"reachable"`
	// Error is the daemon client's reason when it is not reachable.
	Error string `json:"error,omitempty"`
}

// sandboxHost is what the Docker host can give a sandbox, which bounds the
// limits the UI offers, and whether a sandbox's egress can be restricted.
type sandboxHost struct {
	// CPUs and MemoryBytes are the host's; zero when Docker cannot be asked.
	CPUs        int   `json:"cpus"`
	MemoryBytes int64 `json:"memory_bytes"`
	// EgressControl is false for a harness outside the compose stack, which
	// has no internal network to put a restricted sandbox on.
	EgressControl bool `json:"egress_control"`
}

// imageStatus says whether the sandbox image new computers run is there.
type imageStatus struct {
	Name    string `json:"name"`
	Present bool   `json:"present"`
}

// handleSystem reports whether the harness is ready to run computers and how
// much of it the user has set up.
func (s *Server) handleSystem(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	body := systemResponse{SandboxImage: imageStatus{Name: s.fleet.sandboxImage(ctx)}}

	checkCtx, cancel := context.WithTimeout(ctx, systemCheckTimeout)
	present, err := s.deps.Computers.HasImage(checkCtx, body.SandboxImage.Name)
	cancel()
	if err != nil {
		body.Docker.Error = err.Error()
	} else {
		body.Docker.Reachable = true
		body.SandboxImage.Present = present
	}
	body.Sandbox.EgressControl = s.deps.Computers.EgressControl()
	if body.Docker.Reachable {
		checkCtx, cancel := context.WithTimeout(ctx, systemCheckTimeout)
		capacity, err := s.deps.Computers.Capacity(checkCtx)
		cancel()
		if err == nil {
			body.Sandbox.CPUs, body.Sandbox.MemoryBytes = capacity.CPUs, capacity.MemoryBytes
		}
	}

	providers, err := s.deps.Store.Providers(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	models, err := s.deps.Store.Models(ctx)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// Setup needs a model a conversation can run on.
	body.Providers = len(providers)
	body.Models = len(chatModels(models))
	writeJSON(w, s.log, http.StatusOK, body)
}
