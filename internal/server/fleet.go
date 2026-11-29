package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/erlidev/eika/internal/computer"
	"github.com/erlidev/eika/internal/event"
	"github.com/erlidev/eika/internal/store"
)

// computerFleet is every computer the harness runs for the user: the home
// computer it makes itself, and the rows' lifecycle (start for a run, stop
// when idle, confine to the sandbox settings, reconcile after a restart). It
// owns the locks that keep those transitions from interleaving with runs
// reserving a computer, and the egress proxy tokens it has read. The private
// memory and skills computers have no rows; they are memoryHost and
// skillsHost, which make their containers through it.
type computerFleet struct {
	deps *Deps
	log  *slog.Logger
	// image is the deployment's default sandbox image, which a setting
	// overrides.
	image         string
	runs          *runs
	notifications *notifications
	memory        *memoryHost
	skills        *skillsHost
	// idle stops the running computers no run has used for a while.
	idle *idleComputers

	// startMu serializes computer use reservations, idle stops and starts
	// for runs. homeMu makes EnsureHome take turns; where both are held,
	// startMu comes first.
	startMu sync.Mutex
	homeMu  sync.Mutex
	// proxyTokens caches each computer's egress proxy token, read from its
	// container the first time the proxy is asked about it.
	proxyTokens proxyTokens
}

// newComputerFleet returns the fleet of a server. Its runs, notifications and
// skills host are set by the caller once they exist, since they refer back to
// it.
func newComputerFleet(deps *Deps, log *slog.Logger, image string) *computerFleet {
	f := &computerFleet{deps: deps, log: log, image: image}
	f.idle = newIdleComputers(f)
	return f
}

// serialize runs fn while no computer is being started or stopped for a run,
// which is what makes a run's claim on its computer and an idle stop of that
// computer agree on who came first.
func (f *computerFleet) serialize(fn func()) {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	fn()
}

// reconcileComputers brings the recorded states of the computers in line with
// Docker, and confines the running ones to their sandbox settings.
func (f *computerFleet) reconcileComputers(ctx context.Context) error {
	if f.deps.Computers == nil {
		return nil
	}
	if !f.deps.Computers.EgressControl() {
		f.log.Warn("computer egress is uncontrolled; computers have direct network routes")
	}
	recorded, err := f.deps.Store.Computers(ctx)
	if err != nil {
		return err
	}
	type observedComputer struct {
		state       computer.State
		containerID string
	}
	observed := make(map[string]observedComputer, len(recorded))
	var reconcileErr error
	for _, w := range recorded {
		host, err := f.deps.Computers.Inspect(ctx, w.ID)
		if err == nil {
			if host.State == computer.StateRunning {
				if err := f.deps.Computers.Confine(ctx, &host, f.confinement(w.Sandbox)); err != nil {
					f.log.Error("confine computer; stopping it", "computer_id", w.ID, "error", err)
					f.notifications.send("A computer could not be confined; Eika is stopping it")
					if stopErr := f.deps.Computers.Stop(ctx, &host); stopErr != nil {
						f.log.Error("stop unconfined computer", "computer_id", w.ID, "error", stopErr)
						reconcileErr = errors.Join(reconcileErr, fmt.Errorf("stop unconfined computer %s: %w", w.ID, stopErr))
						continue
					}
				}
			}
			observed[w.ID] = observedComputer{state: host.State, containerID: host.ContainerID}
			continue
		}
		if errors.Is(err, computer.ErrNoComputer) {
			observed[w.ID] = observedComputer{state: computer.StateGone}
			continue
		}
		reconcileErr = errors.Join(reconcileErr, fmt.Errorf("reconcile computer %s: %w", w.ID, err))
	}
	for _, w := range recorded {
		actual, ok := observed[w.ID]
		if !ok {
			continue
		}
		state := string(actual.state)
		if state == w.State {
			continue
		}
		if err := f.deps.Store.SetComputerState(ctx, w.ID, state, actual.containerID); err != nil {
			return err
		}
		f.computerState(ctx, w.ID, state)
		f.log.Info("computer state reconciled", "computer_id", w.ID, "was", w.State, "state", state)
	}
	return reconcileErr
}

// computerState reports a computer lifecycle transition to the clients
// watching that computer.
func (f *computerFleet) computerState(ctx context.Context, computerID, state string) {
	e, err := event.New(event.TypeComputerState, event.ComputerTopic(computerID), event.ComputerState{
		ComputerID: computerID,
		State:      state,
	})
	if err != nil {
		f.log.Error("encode computer state event", "computer_id", computerID, "error", err)
		return
	}
	f.deps.Bus.Emit(ctx, e)
}

// sandboxImage returns the image the home computer's container is created
// from: the settings' choice, or the deployment's default.
func (f *computerFleet) sandboxImage(ctx context.Context) string {
	var image string
	if readSetting(ctx, f.deps.Store, f.log, settingSandboxImage, &image) && image != "" {
		return image
	}
	return f.image
}

// idleTimeout returns how long a running computer may go without a run
// before the harness stops it, and 0 when the settings say never.
func (f *computerFleet) idleTimeout(ctx context.Context) time.Duration {
	minutes := defaultIdleMinutes
	var n int
	if readSetting(ctx, f.deps.Store, f.log, settingIdleMinutes, &n) && n >= 0 {
		minutes = min(n, maxIdleMinutes)
	}
	return time.Duration(minutes) * time.Minute
}

// mountSkills replaces a stopped computer's container with one that has
// /skills, because Docker cannot add a mount to a container that exists. The
// data volume is kept, so every file in it is still there; only the container
// and its tokens change. Called before a start, it leaves a running computer
// alone.
func (f *computerFleet) mountSkills(ctx context.Context, cx store.Computer, host *computer.Computer) error {
	if host.HasMount(skillsMountPath) || host.State == computer.StateRunning {
		return nil
	}
	mounts := f.skills.mounts(ctx)
	if len(mounts) == 0 {
		return nil
	}
	fresh, err := f.deps.Computers.Recreate(ctx, *host, computer.Spec{
		ID:          cx.ID,
		Image:       host.Image,
		Confinement: f.confinement(cx.Sandbox),
		ReadOnly:    mounts,
	})
	if err != nil {
		return fmt.Errorf("add /skills to computer %s: %w", cx.ID, err)
	}
	f.forgetEgress(cx.ID)
	f.log.Info("computer recreated to mount /skills", "computer_id", cx.ID)
	*host = fresh
	return nil
}
