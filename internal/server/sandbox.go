package server

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/erlidev/eika/internal/computer"
	"github.com/erlidev/eika/internal/egress"
	"github.com/erlidev/eika/internal/store"
)

// Bounds on a computer's sandbox. The limits' upper bounds are the Docker
// host's own, read when a value is checked.
const (
	// minCPUs is the smallest share of a core Docker accepts.
	minCPUs = 0.01
	// minMemoryMB is the smallest memory limit worth setting: the daemon, a
	// shell, and git need about this much.
	minMemoryMB = 64
	// minPIDs is the smallest process limit the daemon and a shell fit in.
	minPIDs = 32
	// maxPIDs is the kernel's own ceiling on process ids.
	maxPIDs = 4194304
	// defaultPIDs is the process limit the home computer gets until the user
	// sets another: a fork bomb stops there, a parallel build does not.
	defaultPIDs = 4096
	// defaultCPUs and defaultMemoryMB are the CPU and memory limits it gets
	// until the user sets others: room for a build and a test run, and a
	// runaway process cannot take the whole host.
	defaultCPUs     = 2
	defaultMemoryMB = 4096
)

// sandboxBody is what a computer's container may consume and reach.
type sandboxBody struct {
	Limits limitsBody `json:"limits"`
	Egress egressBody `json:"egress"`
}

// limitsBody bounds a container's resources. Zero is no limit.
type limitsBody struct {
	// CPUs is how many cores the container may use, as a fraction.
	CPUs float64 `json:"cpus"`
	// MemoryMB is its memory in MiB, with no swap beyond it.
	MemoryMB int64 `json:"memory_mb"`
	// PIDs is how many processes and threads it may have.
	PIDs int64 `json:"pids"`
}

// egressBody is what a container may reach on the network.
type egressBody struct {
	// Mode is public, allowlist, or none.
	Mode string `json:"mode"`
	// Allow is the host patterns an allowlist admits, such as github.com or
	// *.githubusercontent.com. It is kept whatever the mode, so switching
	// back to allowlist finds it as it was.
	Allow []string `json:"allow"`
}

// sandboxDefaults are the limits and egress the home computer gets until the
// user sets others.
type sandboxDefaults struct {
	Limits limitsBody `json:"limits"`
	Egress egressBody `json:"egress"`
}

// EgressPolicy is what the egress proxy asks on every request a sandbox
// sends it: the computer's token, mode, and allowlist. A computer is known
// by its proxy token, which lives in its container's configuration, so the
// first request of each computer reads it from there.
func (f *computerFleet) EgressPolicy(ctx context.Context, id string) (egress.Policy, error) {
	if f.memory.computer.is(ctx, id) || f.skills.computer.is(ctx, id) {
		// The private computers have no row; they never reach out.
		token, err := f.proxyToken(ctx, id)
		if err != nil {
			return egress.Policy{}, err
		}
		return egress.Policy{Token: token, Mode: egress.ModeNone}, nil
	}
	if f.plugins != nil && f.plugins.computer.is(ctx, id) {
		// Stdio plugins reach their services and package registries, through
		// the proxy, so netguard and the blocklist still apply.
		token, err := f.proxyToken(ctx, id)
		if err != nil {
			return egress.Policy{}, err
		}
		return egress.Policy{Token: token, Mode: egress.ModePublic}, nil
	}
	cx, err := f.deps.Store.Computer(ctx, id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return egress.Policy{}, egress.ErrUnknownComputer
		}
		return egress.Policy{}, err
	}
	token, err := f.proxyToken(ctx, id)
	if err != nil {
		return egress.Policy{}, err
	}
	return egress.Policy{Token: token, Mode: egressMode(cx.Sandbox), Allow: cx.Sandbox.Allow}, nil
}

// proxyTokens holds the egress proxy token of each computer the proxy was
// asked about.
type proxyTokens struct {
	mu         sync.Mutex
	byComputer map[string]string
}

// proxyToken returns the token a computer presents to the egress proxy.
// A container's proxy token never changes, so a token once read stays right
// until the container is replaced, which forgetEgress is called for.
func (f *computerFleet) proxyToken(ctx context.Context, id string) (string, error) {
	f.proxyTokens.mu.Lock()
	token, ok := f.proxyTokens.byComputer[id]
	f.proxyTokens.mu.Unlock()
	if ok {
		return token, nil
	}
	host, err := f.deps.Computers.Inspect(ctx, id)
	if err != nil {
		if errors.Is(err, computer.ErrNoComputer) {
			return "", egress.ErrUnknownComputer
		}
		return "", err
	}
	f.proxyTokens.mu.Lock()
	defer f.proxyTokens.mu.Unlock()
	if f.proxyTokens.byComputer == nil {
		f.proxyTokens.byComputer = map[string]string{}
	}
	f.proxyTokens.byComputer[id] = host.ProxyToken
	return host.ProxyToken, nil
}

// forgetEgress drops what the harness holds about a computer's network access
// when its container is replaced or destroyed.
func (f *computerFleet) forgetEgress(id string) {
	f.proxyTokens.mu.Lock()
	delete(f.proxyTokens.byComputer, id)
	f.proxyTokens.mu.Unlock()
	if f.deps.Egress != nil {
		f.deps.Egress.Forget(id)
	}
}

// homeSandbox is the sandbox the home computer has: what the settings say,
// or the harness's own defaults. The settings were checked when they were
// written. A host without egress control gives computers direct routes.
func (f *computerFleet) homeSandbox(ctx context.Context) (store.ComputerSandbox, error) {
	sandbox := fromBody(sandboxBody(f.sandboxDefaults(ctx)))
	return sandbox, nil
}

// checkLimits validates limits against the Docker host's capacity. A host
// that cannot be asked is not checked against: Docker refuses what it cannot
// give when the limits are applied.
func (f *computerFleet) checkLimits(ctx context.Context, l limitsBody) error {
	capacity, err := f.deps.Computers.Capacity(ctx)
	if err != nil {
		f.log.Warn("read docker host capacity", "error", err)
		capacity = computer.Capacity{CPUs: math.MaxInt32, MemoryBytes: math.MaxInt64}
	}
	switch {
	case l.CPUs != 0 && (math.IsNaN(l.CPUs) || l.CPUs < minCPUs || l.CPUs > float64(capacity.CPUs)):
		return invalidf("cpus must be 0 for no limit, or from %.2f to the host's %d cores", minCPUs, capacity.CPUs)
	case l.MemoryMB != 0 && (l.MemoryMB < minMemoryMB || l.MemoryMB > capacity.MemoryBytes>>20):
		return invalidf("memory_mb must be 0 for no limit, or from %d to the host's %d MiB", minMemoryMB, capacity.MemoryBytes>>20)
	case l.PIDs != 0 && (l.PIDs < minPIDs || l.PIDs > maxPIDs):
		return invalidf("pids must be 0 for no limit, or from %d to %d", minPIDs, maxPIDs)
	}
	return nil
}

// checkEgress validates an egress mode and allowlist, and returns the
// allowlist in the form it is stored: lowercase, trimmed, and without
// repeats.
func checkEgress(e egressBody) ([]string, error) {
	if _, err := egress.ParseMode(e.Mode); err != nil {
		return nil, invalidf("%v", err)
	}
	if len(e.Allow) > egress.MaxPatterns {
		return nil, invalidf("an allowlist holds at most %d hosts", egress.MaxPatterns)
	}
	allow := make([]string, 0, len(e.Allow))
	for _, p := range e.Allow {
		p = strings.ToLower(strings.TrimSpace(p))
		if err := egress.ValidPattern(p); err != nil {
			return nil, invalidf("%v", err)
		}
		if !slices.Contains(allow, p) {
			allow = append(allow, p)
		}
	}
	return allow, nil
}

// sandboxDefaults returns the limits and egress the home computer gets: the
// settings' choice, or the harness's own.
func (f *computerFleet) sandboxDefaults(ctx context.Context) sandboxDefaults {
	out := f.builtinSandbox(ctx)
	var limits limitsBody
	if readSetting(ctx, f.deps.Store, f.log, settingSandboxLimits, &limits) {
		out.Limits = limits
	}
	var e egressBody
	if readSetting(ctx, f.deps.Store, f.log, settingSandboxEgress, &e) {
		if allow, err := checkEgress(e); err == nil {
			out.Egress = egressBody{Mode: e.Mode, Allow: allow}
		}
	}
	if out.Egress.Allow == nil {
		out.Egress.Allow = []string{}
	}
	return out
}

// builtinSandboxDefaults are the sandbox defaults until the user sets
// others: two CPUs, 4 GiB of memory and a process limit, and public egress with
// the suggested allowlist ready for when it is turned on. A computer made
// before these limits existed keeps the limits its row records.
func builtinSandboxDefaults() sandboxDefaults {
	return sandboxDefaults{
		Limits: limitsBody{CPUs: defaultCPUs, MemoryMB: defaultMemoryMB, PIDs: defaultPIDs},
		Egress: egressBody{Mode: string(egress.ModePublic), Allow: slices.Clone(egress.DefaultAllowlist)},
	}
}

// builtinSandbox is builtinSandboxDefaults held to what the Docker host has,
// since Docker refuses a CPU limit above its core count. A host that cannot
// be asked keeps the defaults.
func (f *computerFleet) builtinSandbox(ctx context.Context) sandboxDefaults {
	out := builtinSandboxDefaults()
	if f.deps.Computers == nil {
		return out
	}
	capacity, err := f.deps.Computers.Capacity(ctx)
	if err != nil {
		return out
	}
	if capacity.CPUs > 0 {
		out.Limits.CPUs = min(out.Limits.CPUs, float64(capacity.CPUs))
	}
	if capacity.MemoryBytes > 0 {
		out.Limits.MemoryMB = min(out.Limits.MemoryMB, capacity.MemoryBytes>>20)
	}
	return out
}

// confinement is what a computer's container is created and confined with.
func (f *computerFleet) confinement(sb store.ComputerSandbox) computer.Confinement {
	return computer.Confinement{
		Limits: computer.Limits{
			CPUs:        sb.CPUs,
			MemoryBytes: sb.MemoryMB << 20,
			PIDs:        sb.PIDs,
		},
		Proxied: f.deps.Computers.EgressControl(),
	}
}

// egressMode is a stored sandbox's egress mode; a computer from before the
// modes is public.
func egressMode(sb store.ComputerSandbox) egress.Mode {
	if sb.Egress == "" {
		return egress.ModePublic
	}
	return egress.Mode(sb.Egress)
}

// fromBody is a checked sandbox in its stored form.
func fromBody(b sandboxBody) store.ComputerSandbox {
	sb := store.ComputerSandbox{
		CPUs:     b.Limits.CPUs,
		MemoryMB: b.Limits.MemoryMB,
		PIDs:     b.Limits.PIDs,
		Egress:   b.Egress.Mode,
		Allow:    slices.Clone(b.Egress.Allow),
	}
	return sb
}

// asSandbox renders a stored sandbox on the wire.
func asSandbox(sb store.ComputerSandbox) sandboxBody {
	b := sandboxBody{
		Limits: limitsBody{CPUs: sb.CPUs, MemoryMB: sb.MemoryMB, PIDs: sb.PIDs},
		Egress: egressBody{Mode: string(egressMode(sb)), Allow: slices.Clone(sb.Allow)},
	}
	if b.Egress.Allow == nil {
		b.Egress.Allow = []string{}
	}
	return b
}
