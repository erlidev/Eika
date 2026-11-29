package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/erlidev/eika/internal/computer"
	"github.com/erlidev/eika/internal/event"
	"github.com/erlidev/eika/internal/executor"
	"github.com/erlidev/eika/internal/store"
)

// homeName is the name the home computer is created with.
const homeName = "home"

// Bounds on how soon EnsureHome tries again after it failed, which it does
// until it succeeds: the first retry comes soon, since the usual cause is a
// sandbox image still being built, and later ones settle at the maximum.
const (
	firstHomeRetry   = 5 * time.Second
	longestHomeRetry = time.Minute
)

// EnsureHome makes the home computer exist and run: the one computer that
// holds the user's durable files. It finds the home row, or records it, and
// then creates the container when there is none and starts it when it is
// stopped. Calling it again changes nothing, so the harness calls it on
// every start and a run calls it when the container has gone missing.
//
// The row comes first and the database allows one home, so two calls at once
// and two starts of the harness agree on one id, and with it one container
// and one volume. A volume that outlived its container is reattached: the
// files in it are the point of the computer. A failure leaves the row as it
// was and the container, if it got that far, in place for the next call.
func (f *computerFleet) EnsureHome(ctx context.Context) error {
	f.homeMu.Lock()
	defer f.homeMu.Unlock()

	sandbox, err := f.homeSandbox(ctx)
	if err != nil {
		return fmt.Errorf("choose the home computer's sandbox: %w", err)
	}
	row, created, err := f.deps.Store.EnsureHomeComputer(ctx, store.Computer{
		ID:      store.NewID(),
		Name:    homeName,
		Image:   f.sandboxImage(ctx),
		State:   string(computer.StateCreating),
		Sandbox: sandbox,
	})
	if err != nil {
		return err
	}
	if created {
		f.log.Info("home computer recorded", "computer_id", row.ID)
		f.announceHome(ctx, row.ID, row.State)
	}

	host, err := f.deps.Computers.Inspect(ctx, row.ID)
	switch {
	case err == nil:
	case errors.Is(err, computer.ErrNoComputer):
		if host, err = f.deps.Computers.Create(ctx, computer.Spec{
			ID:          row.ID,
			Image:       row.Image,
			Confinement: f.confinement(row.Sandbox),
			ReadOnly:    f.skills.mounts(ctx),
		}); err != nil {
			return fmt.Errorf("create the home computer: %w", err)
		}
		// The new container has a proxy token of its own, and the harness
		// may hold the old container's under this same id.
		f.forgetEgress(row.ID)
		f.log.Info("home computer created", "computer_id", row.ID)
	default:
		return err
	}

	if host.State != computer.StateRunning {
		startErr := f.startComputer(ctx, row, &host)
		// The container exists even if it would not start, and the row says
		// so; the next call starts it.
		if startErr != nil {
			host.State = computer.StateStopped
		}
		if err := f.record(ctx, row.ID, host); err != nil {
			return err
		}
		if startErr != nil {
			return fmt.Errorf("start the home computer: %w", startErr)
		}
		f.idle.used(row.ID, time.Now())
		return nil
	}
	// A computer that is already up, as one is after the harness restarts or
	// on an install that predates the canary, gets it now rather than at its
	// next start.
	if err := f.deps.Computers.Refresh(ctx, host); err != nil {
		return fmt.Errorf("set the home computer's environment: %w", err)
	}
	return f.record(ctx, row.ID, host)
}

// applyHomeSandbox makes the home computer follow the sandbox settings: it
// records the limits and egress they now give on the home row and applies them
// to the container, running or stopped, without restarting it. This is the one
// way an existing computer's sandbox changes. The settings are saved before
// this runs, and the row before the container is touched, so a container that
// took only part of the change gets the rest when it next starts. The image is
// not part of it: it applies when the container is created.
//
// While no home row exists the settings are all there is to do: EnsureHome
// reads them when it records the row. While the row exists but the container
// does not, the row alone is updated, and EnsureHome creates the container
// from it.
func (f *computerFleet) applyHomeSandbox(ctx context.Context) error {
	// The same order runExecutor takes them in.
	f.startMu.Lock()
	defer f.startMu.Unlock()
	f.homeMu.Lock()
	defer f.homeMu.Unlock()

	home, err := f.deps.Store.HomeComputer(ctx)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	sandbox, err := f.homeSandbox(ctx)
	if err != nil {
		return err
	}
	if home, err = f.deps.Store.SetComputerSandbox(ctx, home.ID, sandbox); err != nil {
		return err
	}
	host, err := f.deps.Computers.Inspect(ctx, home.ID)
	if errors.Is(err, computer.ErrNoComputer) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := f.deps.Computers.Confine(ctx, &host, f.confinement(sandbox)); err != nil {
		return err
	}
	f.computerState(ctx, home.ID, home.State)
	f.log.Info("home computer sandbox set", "computer_id", home.ID, "cpus", sandbox.CPUs,
		"memory_mb", sandbox.MemoryMB, "pids", sandbox.PIDs, "egress", egressMode(sandbox))
	return nil
}

// record writes the state a computer's container is in and announces it. The
// home computer's is announced on the global topic too: a client learns that
// it exists, and that it is ready, without asking again.
func (f *computerFleet) record(ctx context.Context, id string, host computer.Computer) error {
	if err := f.deps.Store.SetComputerState(ctx, id, string(host.State), host.ContainerID); err != nil {
		return err
	}
	f.computerState(ctx, id, string(host.State))
	f.announceHome(ctx, id, string(host.State))
	return nil
}

// announceHome publishes the home computer's state on the global topic.
func (f *computerFleet) announceHome(ctx context.Context, id, state string) {
	e, err := event.New(event.TypeComputerState, event.TopicGlobal, event.ComputerState{ComputerID: id, State: state})
	if err != nil {
		f.log.Error("encode home computer state event", "computer_id", id, "error", err)
		return
	}
	f.deps.Bus.Emit(ctx, e)
}

// keepHome ensures the home computer, and tries again after delay, then after
// longer ones up to longestHomeRetry, until that works or ctx is cancelled. It
// runs beside the server, never in front of it: a Docker daemon that is not
// there yet, or a sandbox image that is still being built, must not keep the
// API from serving. What the user sees meanwhile is the home computer listed
// as creating, and in Settings the system check naming what is missing.
func (f *computerFleet) keepHome(ctx context.Context, delay time.Duration) {
	for {
		err := f.EnsureHome(ctx)
		if err == nil {
			return
		}
		if ctx.Err() != nil {
			return
		}
		f.log.Error("ensure home computer", "error", err, "retry_in", delay.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, longestHomeRetry)
	}
}

// startComputer starts a stopped computer's container, held to the sandbox
// its row records: a change that reached the container only in part before it
// stopped is completed here.
func (f *computerFleet) startComputer(ctx context.Context, cx store.Computer, host *computer.Computer) error {
	if err := f.mountSkills(ctx, cx, host); err != nil {
		return err
	}
	if err := f.deps.Computers.Confine(ctx, host, f.confinement(cx.Sandbox)); err != nil {
		return err
	}
	return f.deps.Computers.Start(ctx, host)
}

// runExecutor returns the executor a run in a computer acts through. The
// computer may be stopped, since the idle stopper stops it and nothing else
// starts it, so a run starts it; and the home computer's container may be
// gone, so a run makes it again over the volume. A computer that cannot be
// started refuses the run, saying why.
func (f *computerFleet) runExecutor(ctx context.Context, id string) (executor.Executor, error) {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	cx, err := f.deps.Store.Computer(ctx, id)
	if err != nil {
		return nil, err
	}
	host, err := f.deps.Computers.Inspect(ctx, cx.ID)
	if errors.Is(err, computer.ErrNoComputer) && cx.Home {
		if err := f.EnsureHome(ctx); err != nil {
			return nil, err
		}
		host, err = f.deps.Computers.Inspect(ctx, cx.ID)
	}
	if err != nil {
		return nil, err
	}
	if host.State == computer.StateStopped {
		if cx, err = f.changeState(ctx, cx, func(ctx context.Context, cx store.Computer, host *computer.Computer) error {
			return f.startComputer(ctx, cx, host)
		}); err != nil {
			f.log.Error("start computer for a run", "computer_id", id, "error", err)
			return nil, conflictf("computer %s could not be started: %v", id, err)
		}
		f.idle.used(cx.ID, time.Now())
		if host, err = f.deps.Computers.Inspect(ctx, cx.ID); err != nil {
			return nil, err
		}
	}
	if host.State != computer.StateRunning {
		return nil, notRunning(cx, host.State)
	}
	return f.deps.Computers.Executor(host)
}

// projectExecutor holds the home computer in use until the status read ends.
func (f *computerFleet) projectExecutor(ctx context.Context, sessionID string) (executor.Executor, func(), error) {
	home, err := f.deps.Store.HomeComputer(ctx)
	if err != nil {
		return nil, nil, err
	}
	f.startMu.Lock()
	release, err := f.runs.borrowComputer(sessionID, home.ID)
	f.startMu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	ex, err := f.runExecutor(ctx, home.ID)
	if err != nil {
		release()
		return nil, nil, err
	}
	return ex, release, nil
}
