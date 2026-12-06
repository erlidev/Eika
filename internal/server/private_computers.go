package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/erlidev/eika/internal/computer"
	"github.com/erlidev/eika/internal/executor"
	"github.com/erlidev/eika/internal/memory"
	"github.com/erlidev/eika/internal/memory/repo"
	"github.com/erlidev/eika/internal/skill"
	"github.com/erlidev/eika/internal/skill/volume"
)

// privateComputer is one of the computers that have no row in computers and
// that no agent run is given: the memory computer, the skills installer and
// the plugin computer. Each has an id generated once per install and recorded
// in the store, which names its container and volume, and sits on the internal
// sandbox network with one core and 256 processes. The memory computer and the
// installer have 256 MiB and egress none; the plugin computer has more memory
// and public egress through the proxy (EgressPolicy).
// The type owns how such a computer is made and found; what runs in it is
// its host's business.
type privateComputer struct {
	fleet *computerFleet
	// noun names the computer in errors and logs.
	noun string
	// role is its container's eika.role label and root where its volume is
	// mounted.
	role, root string
	// ensureID returns the recorded id, recording a new one the first time,
	// and lookupID returns it without recording.
	ensureID, lookupID func(context.Context) (string, error)
	// memory is the computer's memory limit in bytes; zero means 256 MiB.
	memory int64

	// mu makes ensure take turns.
	mu sync.Mutex
	// id caches the recorded id once known.
	id atomic.Pointer[string]

	// leaseMu guards the lease state. held counts the operations in progress
	// in the computer, and up is set once an operation has made sure it
	// runs and cleared when the idle sweep stops it, so that an operation in
	// a computer that is up does not ask Docker first.
	leaseMu sync.Mutex
	held    int
	up      bool
}

// The private computers are not rows in computers, so the idle sweep over rows
// never sees them. They are kept by leases instead: each operation in one
// holds a lease on it, starting it if it is stopped, and the sweep stops one
// that holds no lease and has gone unused for the idle timeout. The next
// operation starts it again.

// lease holds the computer for one operation and returns what ends it. ensure
// makes the computer exist and run; it is called only when the computer is not
// known to be up. The computer's lock orders the lease against the sweep's
// stop: a stop that saw no lease completes before this lease starts the
// computer again.
func (p *privateComputer) lease(ctx context.Context, ensure func(context.Context) error) (func(), error) {
	f := p.fleet
	id := p.id.Load()
	if id == nil {
		rec, err := p.ensureID(ctx)
		if err != nil {
			return nil, err
		}
		p.id.Store(&rec)
		id = &rec
	}
	defer f.locks.lock(*id)()
	p.leaseMu.Lock()
	up := p.up
	p.leaseMu.Unlock()
	if !up {
		if err := ensure(ctx); err != nil {
			return nil, err
		}
		p.setUp(true)
	}
	p.leaseMu.Lock()
	p.held++
	p.leaseMu.Unlock()
	return func() {
		f.idle.used(*id, time.Now())
		p.leaseMu.Lock()
		p.held--
		p.leaseMu.Unlock()
	}, nil
}

func (p *privateComputer) setUp(up bool) {
	p.leaseMu.Lock()
	defer p.leaseMu.Unlock()
	p.up = up
}

func (p *privateComputer) holders() int {
	p.leaseMu.Lock()
	defer p.leaseMu.Unlock()
	return p.held
}

// sweepIdle stops the computer if it holds no lease and was last used at
// least timeout before now. One seen running for the first time counts as used
// now.
func (p *privateComputer) sweepIdle(ctx context.Context, now time.Time, timeout time.Duration) {
	f := p.fleet
	idp := p.id.Load()
	if idp == nil {
		return
	}
	id := *idp
	// Under the lock no operation can take a lease, so a computer seen
	// unheld and unused stays that way until it is stopped.
	unlock := f.locks.lock(id)
	if p.holders() > 0 {
		unlock()
		f.idle.used(id, now)
		return
	}
	host, err := f.deps.Computers.Inspect(ctx, id)
	if err != nil || host.State != computer.StateRunning {
		p.setUp(false)
		f.idle.forget(id)
		unlock()
		return
	}
	if at, seen := f.idle.lastUse(id); !seen || now.Sub(at) < timeout {
		if !seen {
			f.idle.used(id, now)
		}
		unlock()
		return
	}
	err = f.deps.Computers.Stop(ctx, &host)
	if err == nil {
		p.setUp(false)
	}
	unlock()
	if err != nil {
		f.log.Error("stop idle helper computer", "helper", p.noun, "error", err)
		return
	}
	f.log.Info("idle helper computer stopped", "helper", p.noun, "idle_timeout", timeout.String())
}

// ensure makes the computer exist and run, and returns it. Calling it again
// changes nothing. A host that cannot give a computer an internal network
// cannot give it no way out either, so it returns computer.ErrNoEgressControl
// rather than run one with a route out.
func (p *privateComputer) ensure(ctx context.Context) (computer.Computer, error) {
	f := p.fleet
	p.mu.Lock()
	defer p.mu.Unlock()

	id, err := p.ensureID(ctx)
	if err != nil {
		return computer.Computer{}, err
	}
	p.id.Store(&id)
	host, err := f.deps.Computers.Inspect(ctx, id)
	switch {
	case err == nil:
	case errors.Is(err, computer.ErrNoComputer):
		if host, err = f.deps.Computers.Create(ctx, computer.Spec{
			ID:    id,
			Image: f.sandboxImage(ctx),
			Root:  p.root,
			Role:  p.role,
			Confinement: computer.Confinement{
				Limits:  computer.Limits{CPUs: 1, MemoryBytes: cmp.Or(p.memory, 256<<20), PIDs: 256},
				Proxied: true,
			},
		}); err != nil {
			return computer.Computer{}, fmt.Errorf("create the %s: %w", p.noun, err)
		}
		f.forgetEgress(id)
		f.log.Info(p.noun + " created")
	default:
		return computer.Computer{}, err
	}
	if host.State != computer.StateRunning {
		if err := f.deps.Computers.Start(ctx, &host); err != nil {
			return computer.Computer{}, fmt.Errorf("start the %s: %w", p.noun, err)
		}
	}
	return host, nil
}

// executor returns an executor for the computer as it is now. The caller has
// ensured it.
func (p *privateComputer) executor(ctx context.Context) (executor.Executor, error) {
	id, err := p.lookupID(ctx)
	if err != nil {
		return nil, err
	}
	host, err := p.fleet.deps.Computers.Inspect(ctx, id)
	if err != nil {
		return nil, err
	}
	return p.fleet.deps.Computers.Executor(host)
}

// is reports whether id is the computer's. It reads the store once, and only
// a recorded id can match, so a lookup never records one.
func (p *privateComputer) is(ctx context.Context, id string) bool {
	if known := p.id.Load(); known != nil {
		return *known == id
	}
	rec, err := p.lookupID(ctx)
	if err != nil {
		return false
	}
	p.id.Store(&rec)
	return rec == id
}

// memoryHost is the private memory computer. It holds the memory repository
// and is how Core reads, writes and runs git on it without touching files
// itself.
type memoryHost struct {
	computer *privateComputer
	// writer is set once the memory index has been reconciled: it is the only
	// place the writer is made available.
	writer atomic.Pointer[memory.Writer]
}

func newMemoryHost(f *computerFleet) *memoryHost {
	return &memoryHost{computer: &privateComputer{
		fleet: f, noun: "memory computer", role: memoryRole, root: memoryRoot,
		ensureID: f.deps.Store.EnsureMemoryComputerID, lookupID: f.deps.Store.MemoryComputerID,
	}}
}

// ensure makes the memory computer exist and run, and the repository in it
// initialised. Calling it again changes nothing.
func (m *memoryHost) ensure(ctx context.Context) error {
	host, err := m.computer.ensure(ctx)
	if err != nil {
		return err
	}
	ex, err := m.computer.fleet.deps.Computers.Executor(host)
	if err != nil {
		return err
	}
	if err := repo.NewRepository(ex).Init(ctx); err != nil {
		return fmt.Errorf("initialise the memory repository: %w", err)
	}
	return nil
}

// repository returns the memory repository, starting the memory computer if
// it is stopped. It is for Core's memory writer alone.
func (m *memoryHost) repository(ctx context.Context) (*repo.Repository, error) {
	if err := m.ensure(ctx); err != nil {
		return nil, err
	}
	ex, err := m.computer.executor(ctx)
	if err != nil {
		return nil, err
	}
	return repo.NewRepository(ex), nil
}

// lease holds the memory computer for one operation.
func (m *memoryHost) lease(ctx context.Context) (func(), error) {
	return m.computer.lease(ctx, m.ensure)
}

// current returns Core's memory writer, or nil until recovery has finished.
// Nothing may serve or write memory before then: the index can be behind the
// files after a crash, and files can have been edited outside Eika.
func (m *memoryHost) current() *memory.Writer { return m.writer.Load() }

// skillsHost is the private skills installer computer. It mounts the skills
// volume and is how Core stages, swaps, removes and hashes skill directories
// without writing the volume itself.
type skillsHost struct {
	computer *privateComputer
	// installer is set once the skills rows have been reconciled with the
	// volume.
	installer atomic.Pointer[skill.Installer]
}

func newSkillsHost(f *computerFleet) *skillsHost {
	return &skillsHost{computer: &privateComputer{
		fleet: f, noun: "skills installer", role: skillsRole, root: volume.Root,
		ensureID: f.deps.Store.EnsureSkillsComputerID, lookupID: f.deps.Store.SkillsComputerID,
	}}
}

// ensure makes the installer computer exist and run. Calling it again
// changes nothing.
func (h *skillsHost) ensure(ctx context.Context) error {
	_, err := h.computer.ensure(ctx)
	return err
}

// lease holds the skills installer for one operation.
func (h *skillsHost) lease(ctx context.Context) (func(), error) {
	return h.computer.lease(ctx, h.ensure)
}

// volume returns the skills volume's operations, starting the installer if it
// is stopped. It is for Core's skill installer alone.
func (h *skillsHost) volume(ctx context.Context) (*volume.Volume, error) {
	if err := h.ensure(ctx); err != nil {
		return nil, err
	}
	return h.running(ctx)
}

// running returns the operations of the skills volume in the installer, which
// must be running.
func (h *skillsHost) running(ctx context.Context) (*volume.Volume, error) {
	ex, err := h.computer.executor(ctx)
	if err != nil {
		return nil, err
	}
	return volume.New(ex), nil
}

// current returns Core's skill installer, or nil until the skills rows have
// been reconciled with the volume. Nothing may install or load a skill before
// then.
func (h *skillsHost) current() *skill.Installer { return h.installer.Load() }

// mounts is the read-only mount that gives a computer /skills: the
// installer's volume, made sure of first so that Docker never makes an empty
// one under that name. A host that cannot run the installer, or an installer
// that will not come up, gives none; the computer is still made, and a
// computer without the mount is recreated at its next start once there is one.
func (h *skillsHost) mounts(ctx context.Context) []computer.ReadOnlyMount {
	f := h.computer.fleet
	if err := h.ensure(ctx); err != nil {
		if !errors.Is(err, computer.ErrNoEgressControl) {
			f.log.Warn("computer made without /skills: the skills installer is not up", "error", err)
		}
		return nil
	}
	id, err := h.computer.lookupID(ctx)
	if err != nil {
		return nil
	}
	return []computer.ReadOnlyMount{{Volume: computer.VolumeName(id), Target: skillsMountPath}}
}

// keepTrying calls step, which ensures a private computer and recovers what
// runs in it, until it succeeds or ctx is cancelled, waiting delay after a
// failure and longer ones up to longestHomeRetry. A host that cannot give the
// computer an internal network is logged once and not asked again.
func keepTrying(ctx context.Context, log *slog.Logger, what string, delay time.Duration, step func(context.Context) error) {
	for {
		err := step(ctx)
		if err == nil || ctx.Err() != nil {
			return
		}
		if errors.Is(err, computer.ErrNoEgressControl) {
			log.Warn(what+" not started: it needs the internal sandbox network", "error", err)
			return
		}
		log.Error("ensure "+what, "error", err, "retry_in", delay.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, longestHomeRetry)
	}
}
