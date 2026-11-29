package server

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/erlidev/eika/internal/agent"
	"github.com/erlidev/eika/internal/eikad"
	"github.com/erlidev/eika/internal/event"
	"github.com/erlidev/eika/internal/executor"
	"github.com/erlidev/eika/internal/inference"
	"github.com/erlidev/eika/internal/provider"
	"github.com/erlidev/eika/internal/sentry"
	"github.com/erlidev/eika/internal/session"
	"github.com/erlidev/eika/internal/store"
)

// finishTimeout bounds the database write that records how a run ended, which
// happens after the request that started the run is long gone.
const finishTimeout = 30 * time.Second

const finishRetryBackoff = 100 * time.Millisecond

// job is what a run does: answer a message, or compact the conversation and
// stop.
type job struct {
	// message is the user message the run answers.
	message provider.Message
	// compact makes the run a compaction, which instructions focus.
	compact      bool
	instructions string
	// priority is the run's inference priority. The zero value is
	// interactive: a person is waiting on the answer.
	priority inference.Priority
	wakeupID string
	// notify makes the run a background turn that delivers a home
	// session's waiting notices: its message is empty, and its <context>
	// block carries them.
	notify   bool
	idle     bool
	idleFill int
	idleFor  time.Duration
}

type queuedMessages struct {
	steering  []provider.Message
	followUps []provider.Message
}

// finishRetries owns final run-state writes that outlive their foreground
// retry window. It cancels and joins every retry before the store closes.
type finishRetries struct {
	wg sync.WaitGroup

	mu      sync.Mutex
	stopped bool
	nextID  uint64
	cancels map[uint64]context.CancelFunc
}

func newFinishRetries() *finishRetries {
	return &finishRetries{cancels: make(map[uint64]context.CancelFunc)}
}

// run retries in the foreground first. If that context ends, it continues
// the same idempotent write in an owned background goroutine.
func (r *finishRetries) run(ctx context.Context, backoff time.Duration, finish func(context.Context) error, complete func(error)) error {
	err := retryFinish(ctx, backoff, finish)
	if err == nil {
		return nil
	}
	r.start(backoff, finish, complete)
	return err
}

func (r *finishRetries) start(backoff time.Duration, finish func(context.Context) error, complete func(error)) bool {
	ctx, cancel := context.WithCancel(context.Background())
	r.mu.Lock()
	if r.stopped {
		r.mu.Unlock()
		cancel()
		return false
	}
	id := r.nextID
	r.nextID++
	r.cancels[id] = cancel
	r.wg.Add(1)
	r.mu.Unlock()

	go func() {
		defer r.wg.Done()
		err := retryFinish(ctx, backoff, finish)
		if complete != nil {
			complete(err)
		}
		cancel()
		r.mu.Lock()
		delete(r.cancels, id)
		r.mu.Unlock()
	}()
	return true
}

func (r *finishRetries) stop() {
	r.mu.Lock()
	if !r.stopped {
		r.stopped = true
		for _, cancel := range r.cancels {
			cancel()
		}
	}
	r.mu.Unlock()
	r.wg.Wait()
}

// runs owns the agent runs that are going right now: one goroutine each, one
// run per session at a time. A run outlives the request that started it, so
// it has its own context, cancelled by an abort or by shutdown.
type runs struct {
	server   *Server
	finishes *finishRetries
	// counters keeps each session's token counter across its runs.
	counters *sessionCounters
	// titles names untitled sessions after their first message.
	titles *titles
	// released, when a test sets it before any run starts, is called once
	// a finished run has released its session.
	released func(sessionID string)

	mu        sync.Mutex
	stopped   bool
	bySession map[string]*activeRun
	byID      map[string]*activeRun
	// pending keeps accepted messages from a run that stopped before it
	// delivered them. The next run on the session receives them.
	pending       map[string]queuedMessages
	lastImportant time.Time
	nextSeq       uint64
}

// activeRun is one execution of the agent loop, from the moment its session
// is claimed. Building a run takes a database read and a command in the
// computer, so the claim exists before the run row and the loop do; runID
// and loop report empty until they are there.
type activeRun struct {
	sessionID  string
	computerID string
	// seq orders runs by when they were claimed.
	seq      uint64
	borrowed map[string]int
	cancel   context.CancelFunc
	done     chan struct{}
	released chan struct{}
	// ready closes once the run has its row and loop, or has ended without
	// them.
	ready chan struct{}
	// notify is set for a background turn that delivers notices, which a
	// message the user posts joins instead of waiting for it to end.
	notify          bool
	idle            bool
	priorityAtStart inference.Priority
	// releaseCounter ends the run's use of its session's token counter routes,
	// which carry the provider's key. Set before the run starts and called on
	// every way out of it; nil until the run has a counter.
	releaseCounter func()
	// checkpoint takes the run's checkpoints of its project tree; nil for a
	// run that has none. Set before the run starts.
	checkpoint checkpointer

	mu    sync.Mutex
	id    string
	agent *agent.Agent
	// rank is the run's inference priority, which delegation reads.
	rank *inference.Rank
	// err is how the loop ended, set before done closes.
	err error
	// model is the run's model, whose image input decides whether a
	// steering or follow-up message may carry images.
	model store.Model
	// aborted separates a run the user stopped from one that failed; both
	// end with a cancelled context.
	aborted bool
}

// newRuns returns an empty run manager for the server.
func newRuns(s *Server) *runs {
	return &runs{
		server:        s,
		bySession:     make(map[string]*activeRun),
		byID:          make(map[string]*activeRun),
		pending:       make(map[string]queuedMessages),
		finishes:      newFinishRetries(),
		counters:      newSessionCounters(),
		titles:        newTitles(s),
		lastImportant: time.Now(),
	}
}

// joinAttempts bounds how often a posted message tries to start a run or join
// the background turn in its way, which ends between the two.
const joinAttempts = 3

// start begins a run on a session and returns its row. A session that is
// already running one is a conflict: the message belongs in a queue instead.
// The exception is a background turn that delivers notices, which the user
// did not start and the client may not know of yet: the message steers it, as
// a message sent while the client shows a run does.
func (r *runs) start(ctx context.Context, sessionID string, message provider.Message, model string) (store.Run, error) {
	var row store.Run
	var err error
	for range joinAttempts {
		row, err = r.begin(ctx, sessionID, model, job{message: message})
		if !isConflict(err) {
			return row, err
		}
		active := r.active(sessionID)
		if active != nil && active.idle {
			active.cancel()
			select {
			case <-active.released:
			case <-ctx.Done():
				return store.Run{}, ctx.Err()
			}
			continue
		}
		if active == nil {
			continue
		}
		if !active.notify {
			return row, err
		}
		select {
		case <-active.ready:
		case <-ctx.Done():
			return store.Run{}, ctx.Err()
		}
		if active.loop() != nil {
			if row, err = r.enqueue(ctx, sessionID, message, modeSteer); err == nil {
				return row, nil
			}
		}
		// The turn ended before it took the message; start one of its own.
		select {
		case <-active.done:
		case <-ctx.Done():
			return store.Run{}, ctx.Err()
		}
	}
	return row, err
}

// compact begins a run that compacts a session's conversation and does
// nothing else. A conversation with nothing old enough to summarize is
// agent.ErrNothingToCompact, and no run starts.
func (r *runs) compact(ctx context.Context, sessionID, instructions, model string) (store.Run, error) {
	return r.begin(ctx, sessionID, model, job{compact: true, instructions: instructions})
}

// begin builds a run and starts its goroutine. The run outlives the request
// that asked for it and is stopped by an abort alone.
func (r *runs) begin(ctx context.Context, sessionID, model string, work job) (store.Run, error) {
	row, _, err := r.launch(ctx, sessionID, model, work)
	return row, err
}

// launch is begin that also returns the run, whose done channel closes once
// it has ended and recorded how.
func (r *runs) launch(ctx context.Context, sessionID, model string, work job) (store.Run, *activeRun, error) {
	s := r.server
	sess, err := s.deps.Store.Session(ctx, sessionID)
	if err != nil {
		return store.Run{}, nil, err
	}

	active, runCtx, err := r.claim(ctx, sess, work)
	if err != nil {
		return store.Run{}, nil, err
	}
	if work.idle {
		ctx = runCtx
	}
	home := sess.Kind == store.SessionHome
	// Building a run reads the database and runs a command in the computer.
	// Until that is done and the loop is running, the reservation is what
	// holds the session, and every way out of here releases it. A notice
	// that arrived meanwhile found the session busy, so a run that never
	// started wakes it again; a background turn that could not start does
	// not, or it would try again for as long as it fails.
	started := false
	defer func() {
		if !started {
			r.abandon(active)
			if home && !work.notify && s.notices.waiting(sessionID) {
				s.notices.wake(sessionID)
			}
		}
	}()
	if home {
		if err := s.notices.load(ctx, sessionID); err != nil {
			return store.Run{}, nil, err
		}
		if work.notify && !s.notices.waiting(sessionID) {
			return store.Run{}, nil, errNothingToDeliver
		}
	}

	built, err := r.assemble(ctx, active, sess, model, work)
	if err != nil {
		return store.Run{}, nil, err
	}

	row, err := r.spawn(ctx, runCtx, active, sess, built, work)
	if err != nil {
		return store.Run{}, nil, err
	}
	started = true
	return row, active, nil
}

// claim reserves a session for a run and makes the context the run lives in.
// The run is not bound to the request: the client gets its answer as soon as
// the run starts and follows the rest on the event stream. Only an idle
// compaction, which is not a client's, ends with the context it was given.
func (r *runs) claim(ctx context.Context, sess store.Session, work job) (*activeRun, context.Context, error) {
	parent := context.WithoutCancel(ctx)
	if work.idle {
		parent = ctx
	}
	runCtx, cancel := context.WithCancel(parent)
	unlock := r.server.fleet.locks.lock(sess.ComputerID)
	active, err := r.reserve(sess.ID, sess.ComputerID, work, cancel)
	unlock()
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return active, runCtx, nil
}

// spawn records the run's row and starts its goroutine: the last step of
// launching, after which the reservation belongs to the run and ends with it.
// What the user queued while the run was being built is handed to its loop.
func (r *runs) spawn(ctx, runCtx context.Context, active *activeRun, sess store.Session, built builtRun, work job) (store.Run, error) {
	s := r.server
	sessionID := sess.ID
	cfg, ag, loaded := built.cfg, built.agent, built.loaded
	row, err := s.deps.Store.StartRun(ctx, sessionID)
	if err != nil {
		return store.Run{}, err
	}
	// A compaction delivers no messages, so what is queued waits for the
	// next run that does.
	if !work.compact {
		queued := r.takePending(sessionID)
		for _, message := range queued.steering {
			ag.Steer(message)
		}
		for _, message := range queued.followUps {
			ag.FollowUp(message)
		}
	}
	if !work.compact && !work.idle {
		active.checkpoint = built.checkpoint
	}
	active.begin(row.ID, ag, cfg.model, built.rank)
	r.mu.Lock()
	r.byID[row.ID] = active
	r.mu.Unlock()

	// The title comes from the conversation as it stood before the run, so
	// it is read before the loop starts adding to it.
	if sess.Untitled && !work.compact {
		if first := firstMessage(loaded.Conversation.Messages(), work.message.Content); first != "" {
			r.titles.start(sess, first)
		}
	}
	go r.drive(runCtx, active, loaded, work)
	s.log.Info("run started", "run_id", row.ID, "session_id", sessionID, "model", cfg.model.Name)
	return row, nil
}

// builtRun is everything a run needs before its row exists: the
// configuration it resolved, the agent that will run it, the conversation as
// it stood, and the project checkpointer if the session has one.
type builtRun struct {
	cfg        runConfig
	agent      *agent.Agent
	loaded     *agent.Session
	rank       *inference.Rank
	checkpoint checkpointer
}

// assemble builds the agent a claimed session runs: its configuration, its
// executor, the model endpoint and token counter, and the conversation to
// continue. It reads and starts nothing that outlives the reservation, so a
// failure leaves only the reservation to release.
func (r *runs) assemble(ctx context.Context, active *activeRun, sess store.Session, model string, work job) (builtRun, error) {
	s := r.server
	sessionID := sess.ID
	home := sess.Kind == store.SessionHome
	cfg, err := s.configure(ctx, sess, model)
	if err != nil {
		return builtRun{}, err
	}
	sessionStore := session.NewStore(s.tree)
	if home {
		sessionStore.SetChannel("web")
	}
	// Starting the computer, building the provider and loading the session
	// do not depend on each other, and each can take a while: they run
	// together. Their errors are taken in the order the steps would have run
	// one after another, so a run fails with the same error as before.
	var (
		wg         sync.WaitGroup
		ex         executor.Executor
		checkpoint checkpointer
		ep         endpoint
		loaded     *agent.Session
		exErr      error
		epErr      error
		loadErr    error
	)
	wg.Go(func() { ex, checkpoint, exErr = r.computerFor(ctx, sess) })
	wg.Go(func() { ep, epErr = s.endpointFor(ctx, cfg) })
	wg.Go(func() { loaded, loadErr = sessionStore.Load(ctx, sessionID) })
	wg.Wait()
	if exErr != nil {
		return builtRun{}, exErr
	}
	if len(work.message.Images) > 0 && !cfg.model.ImageInput {
		return builtRun{}, noImageInput(cfg.model.Name)
	}
	if epErr != nil {
		return builtRun{}, epErr
	}
	cfg = cfg.withProbe(ep.row)
	// The counter keeps what it learned from run to run; its routes, which
	// carry the key, are attached until this run ends, whichever way.
	counted, releaseRoutes := r.counters.forRun(sessionID, ep, cfg.model)
	active.releaseCounter = releaseRoutes
	var runStore agent.Store = sessionStore
	if work.wakeupID != "" {
		runStore = &wakeupStore{Store: runStore, db: s.deps.Store, id: work.wakeupID, channel: sess.Kind == store.SessionHome}
	}
	var takeNotices func() []agent.Notice
	if home {
		runStore = noticeStore{Store: runStore, notices: s.notices, notifyReply: work.notify}
		takeNotices = func() []agent.Notice {
			// Memory changes since the snapshot ride with this message.
			s.notices.collectMemoryChanges(sessionID)
			return s.notices.take(sessionID)
		}
	}
	if loadErr != nil {
		return builtRun{}, loadErr
	}
	if err := s.ensurePreamble(ctx, sess, loaded, cfg, counted); err != nil {
		return builtRun{}, err
	}
	if home {
		s.notices.setSnapshotSeq(sessionID, loaded.Memory.ChangeSeq)
	}
	// An agent session runs on its snapshot's prompt and tools, which only a
	// compaction replaces.
	cfg = cfg.withSnapshot(loaded)
	var refresh func(context.Context, string, func(agent.Snapshot) agent.Compaction) (agent.Snapshot, error)
	if sess.Agent != "" {
		refresh = s.refreshSnapshot
	}
	// The run uses the tools pinned by the agent snapshot.
	rank := inference.NewRank(work.priority)
	ag := s.newAgent(ep.client, sess, cfg, ex, nil, agent.Options{
		Run:      active.runID,
		Location: agent.PreambleLocation(loaded.Preamble),
		Refresh: agent.Refresh{
			Snapshot: refresh,
			Notices:  takeNotices,
			Message: func(m provider.Message) provider.Message {
				if home {
					return s.notices.refresh(sessionID, m)
				}
				return m
			},
		},
		Emitter:    s.deps.Bus,
		Store:      runStore,
		Logger:     s.log,
		Recorder:   callRecorder{store: s.deps.Store, run: active, config: cfg, endpoint: ep.row.Name},
		Counter:    counted,
		Compaction: s.compaction(ctx, cfg.model),
		// A run, and the compaction a user asks for, answers a person who is
		// waiting; a subagent's run is foreground or background.
		Inference: agent.Inference{
			Queue:    s.inference.queue(ctx),
			Pool:     ep.row.PoolName(),
			Endpoint: ep.row.Name,
			Rank:     rank,
			// The speed the endpoint has read prompts at, which says how
			// long a call may be silent before its first token.
			PrefillRate: s.prefillRate(ctx, ep.row.Name),
		},
	})
	if work.idle && !ag.IdleCompactable(ctx, loaded, work.idleFill) {
		return builtRun{}, agent.ErrNothingToCompact
	}
	if work.compact && !ag.Compactable(loaded) {
		return builtRun{}, conflictf("%v", agent.ErrNothingToCompact)
	}
	return builtRun{cfg: cfg, agent: ag, loaded: loaded, rank: rank, checkpoint: checkpoint}, nil

}

// computerFor returns the executor a session's run acts through, and the
// checkpointer of the project tree it works in. A session that uses no
// computer gets neither.
func (r *runs) computerFor(ctx context.Context, sess store.Session) (executor.Executor, checkpointer, error) {
	s := r.server
	if !s.usesComputer(sess) {
		return nil, nil, nil
	}
	ex, err := s.fleet.runExecutor(ctx, sess.ComputerID)
	if err != nil {
		return nil, nil, err
	}
	if (sess.Kind == store.SessionSubagent || sess.Kind == store.SessionRoutine) && sess.ProjectID != "" {
		if ex, err = s.projectWorkdir(ctx, sess.ProjectID, ex); err != nil {
			return nil, nil, err
		}
		return ex, s.projectCheckpointer(sess, ex), nil
	}
	return ex, nil, nil
}

// reserve claims a session for a run that is about to start. Claiming under
// the lock that reads the check is what makes one run per session true:
// building a run takes long enough that two requests would otherwise both get
// past a check that only looked at the runs already going.
func (r *runs) reserve(sessionID, computerID string, work job, cancel context.CancelFunc) (*activeRun, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return nil, conflictf("the harness is shutting down")
	}
	if r.server != nil && r.server.gate != nil && r.server.gate.Halted().Halted {
		return nil, conflictf("Eika is halted: resume it to start a run")
	}
	if work.idle {
		if len(r.bySession) != 0 || time.Since(r.lastImportant) < work.idleFor {
			return nil, conflictf("core is not idle")
		}
	} else if work.priority != inference.Maintenance {
		r.lastImportant = time.Now()
		for _, active := range r.bySession {
			if active.idle {
				active.cancel()
			}
		}
	}
	if _, running := r.bySession[sessionID]; running {
		return nil, conflictf("session %s already has a run in progress", sessionID)
	}
	r.nextSeq++
	active := &activeRun{
		seq:             r.nextSeq,
		sessionID:       sessionID,
		computerID:      computerID,
		cancel:          cancel,
		done:            make(chan struct{}),
		released:        make(chan struct{}),
		ready:           make(chan struct{}),
		notify:          work.notify,
		idle:            work.idle,
		priorityAtStart: work.priority,
	}
	r.bySession[sessionID] = active
	return active, nil
}

// abandon releases a reservation whose run never began, which frees the
// session and releases whoever is waiting on it.
func (r *runs) abandon(active *activeRun) {
	active.releaseCounterRoutes()
	r.forget(active)
	if active.idle {
		close(active.released)
	}
	active.cancel()
	close(active.ready)
	close(active.done)
}

// drive runs the agent loop, or the compaction the run is, and records how it
// ended.
func (r *runs) drive(ctx context.Context, active *activeRun, loaded *agent.Session, work job) {
	defer active.releaseCounterRoutes()
	defer close(active.done)
	defer active.cancel()
	runID := active.runID()
	loop := active.loop()
	if active.checkpoint != nil {
		active.checkpoint(ctx, runID, eikad.CheckpointStart)
	}
	var err error
	switch {
	case work.idle:
		err = loop.CompactIdle(ctx, loaded)
	case work.compact:
		err = loop.Compact(ctx, loaded, work.instructions)
	default:
		err = loop.Run(ctx, loaded, work.message)
	}
	active.end(err)
	if active.checkpoint != nil {
		// An aborted run is checkpointed too: its files are what the user
		// may want to go back from.
		active.checkpoint(context.WithoutCancel(ctx), runID, eikad.CheckpointEnd)
	}
	r.server.gate.Observe(context.WithoutCancel(ctx), sentry.Observation{Kind: sentry.ObserveRunEnd, Run: runID})
	if work.idle {
		r.releaseIdle(active)
	}

	state, message := store.RunDone, ""
	switch {
	case err != nil && active.wasAborted():
		state = store.RunAborted
	case err != nil:
		state, message = store.RunError, err.Error()
	}
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), finishTimeout)
	defer cancel()
	finish := func(ctx context.Context) error {
		return r.server.deps.Store.FinishRun(ctx, runID, state, message)
	}
	if err := r.finishes.run(finishCtx, finishRetryBackoff, finish, func(err error) {
		if err != nil {
			r.server.log.Error("record finished run in background", "run_id", runID, "error", err)
			return
		}
		r.server.log.Info("finished run state recorded in background", "run_id", runID, "state", state)
	}); err != nil {
		r.server.log.Warn("record finished run in foreground; continuing in background", "run_id", runID, "error", err)
	}
	queued := queuedMessages{
		steering:  loop.PendingSteering(),
		followUps: loop.PendingFollowUps(),
	}
	// The notices the run took go back before the session is released:
	// once it is, the next run takes notices of its own, which settling
	// would wrongly return.
	if !work.idle {
		r.server.notices.settle(active.sessionID, queued)
	}
	r.finish(active, queued)
	// Notify the session after release so a client can reconcile a lost turn.end.
	if e, err := event.New(event.TypeSessionUpdated, event.SessionTopic(active.sessionID), event.SessionUpdated{SessionID: active.sessionID}); err == nil {
		r.server.deps.Bus.Emit(finishCtx, e)
	}
	r.server.log.Info("run finished", "run_id", runID, "session_id", active.sessionID, "state", state)
	if r.released != nil {
		r.released(active.sessionID)
	}
	// Notices that arrived during the run and that no message of it took
	// start a background turn now that the session is free. A run the user
	// stopped leaves them for the next message, and so does a background
	// turn that failed, so that a failing model is not asked again and again.
	if (state == store.RunDone || (state == store.RunError && !work.notify)) &&
		r.server.notices.waiting(active.sessionID) {
		r.server.notices.wake(active.sessionID)
	}
}

// enqueue delivers a steering or follow-up message to the run in progress. A
// run that is still being built has no queue to take it yet, so it counts as
// no run: the client retries once the run it started reports itself.
func (r *runs) enqueue(ctx context.Context, sessionID string, message provider.Message, mode string) (store.Run, error) {
	active := r.active(sessionID)
	if active != nil && active.idle {
		return r.start(ctx, sessionID, message, "")
	}
	var loop *agent.Agent
	if active != nil {
		loop = active.loop()
	}
	if loop == nil {
		if _, err := r.server.deps.Store.Session(ctx, sessionID); err != nil {
			return store.Run{}, err
		}
		return store.Run{}, conflictf("session %s has no run in progress to %s", sessionID, mode)
	}
	if model := active.runModel(); len(message.Images) > 0 && !model.ImageInput {
		return store.Run{}, noImageInput(model.Name)
	}
	row, err := r.server.deps.Store.Run(ctx, active.runID())
	if err != nil {
		return store.Run{}, err
	}
	accepted := false
	if mode == modeSteer {
		accepted = loop.Steer(message)
	} else {
		accepted = loop.FollowUp(message)
	}
	if !accepted {
		return store.Run{}, conflictf("session %s has no run in progress to %s", sessionID, mode)
	}
	// A person is now waiting on the run, whatever started it: its next model
	// call goes in as interactive.
	active.raise()
	return row, nil
}

// abort stops a run and waits for its goroutine to finish, so that the row it
// returns is the final one.
func (r *runs) abort(ctx context.Context, runID string) (store.Run, error) {
	r.mu.Lock()
	active, ok := r.byID[runID]
	r.mu.Unlock()
	if !ok {
		row, err := r.server.deps.Store.Run(ctx, runID)
		if err != nil {
			return store.Run{}, err
		}
		if row.State == store.RunRunning {
			// A row left running by a harness restart has no goroutine to
			// stop; record that it is over.
			if err := r.server.deps.Store.FinishRun(ctx, runID, store.RunAborted, ""); err != nil {
				return store.Run{}, err
			}
			return r.server.deps.Store.Run(ctx, runID)
		}
		return store.Run{}, conflictf("run %s is already %s", runID, row.State)
	}
	active.abort()
	select {
	case <-active.done:
	case <-ctx.Done():
		return store.Run{}, ctx.Err()
	}
	return r.server.deps.Store.Run(ctx, runID)
}

// stop aborts the run of one session, if it has one, and waits for it.
func (r *runs) stop(ctx context.Context, sessionID string) {
	active := r.active(sessionID)
	if active == nil {
		return
	}
	active.abort()
	select {
	case <-active.done:
	case <-ctx.Done():
	}
}

// stopSessionsOf aborts every run in a computer, which is what stopping or
// deleting that computer has to do first: the runs reach it through an
// executor that is about to go away.
func (r *runs) stopSessionsOf(ctx context.Context, st *store.Store, computerID string) {
	sessions, err := st.Sessions(ctx, computerID)
	if err != nil {
		r.server.log.Error("list sessions of computer", "computer_id", computerID, "error", err)
		return
	}
	for _, sess := range sessions {
		r.stop(ctx, sess.ID)
	}
}

// abortAll aborts every run going now, home and subagent alike, and waits for
// each to end. Unlike stopAll it leaves the manager open: halt refuses new
// runs by its own state, and resume lets them start again.
func (r *runs) abortAll() {
	r.mu.Lock()
	active := make([]*activeRun, 0, len(r.byID)+len(r.bySession))
	seen := make(map[*activeRun]bool)
	for _, a := range r.bySession {
		active, seen[a] = append(active, a), true
	}
	for _, a := range r.byID {
		if !seen[a] {
			active = append(active, a)
		}
	}
	r.mu.Unlock()
	for _, a := range active {
		a.abort()
		<-a.done
	}
}

// stopAll aborts every run, which is what a shutting down harness does before
// its database pool closes. No run starts after it: the session a late
// request claims would outlive the pool it writes to.
func (r *runs) stopAll() {
	r.mu.Lock()
	r.stopped = true
	active := make([]*activeRun, 0, len(r.bySession))
	seen := make(map[*activeRun]bool)
	for _, a := range r.bySession {
		active = append(active, a)
		seen[a] = true
	}
	for _, a := range r.byID {
		if !seen[a] {
			active = append(active, a)
		}
	}
	r.mu.Unlock()
	for _, a := range active {
		a.abort()
		<-a.done
	}
	r.finishes.stop()
}

// active returns the run of a session, or nil when it has none.
func (r *runs) active(sessionID string) *activeRun {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bySession[sessionID]
}

// computersInUse reports the computers that have a run going, or one being
// built, which the idle stopper leaves running.
func (r *runs) computersInUse() map[string]bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	inUse := make(map[string]bool, len(r.bySession))
	for _, a := range r.bySession {
		if a.computerID != "" {
			inUse[a.computerID] = true
		}
		for id := range a.borrowed {
			inUse[id] = true
		}
	}
	return inUse
}

// onComputer names the session and run a computer is on now, which is how an
// egress connection finds its run. Several runs can use one computer (a
// worker and its parent); the latest claimed wins. Empty when none has a run.
func (r *runs) onComputer(computerID string) (session, run string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var best *activeRun
	for _, a := range r.bySession {
		if a.computerID != computerID && a.borrowed[computerID] == 0 {
			continue
		}
		if a.runID() != "" && (best == nil || a.seq > best.seq) {
			best = a
		}
	}
	if best == nil {
		return "", ""
	}
	return best.sessionID, best.runID()
}

// borrowComputer adds a computer to an active run until the caller releases it.
func (r *runs) borrowComputer(sessionID, computerID string) (func(), error) {
	r.mu.Lock()
	a := r.bySession[sessionID]
	if a == nil {
		r.mu.Unlock()
		return nil, conflictf("session %s has no active run", sessionID)
	}
	if a.borrowed == nil {
		a.borrowed = make(map[string]int)
	}
	a.borrowed[computerID]++
	r.mu.Unlock()
	return func() {
		r.server.fleet.idle.used(computerID, time.Now())
		r.mu.Lock()
		a.borrowed[computerID]--
		if a.borrowed[computerID] == 0 {
			delete(a.borrowed, computerID)
		}
		r.mu.Unlock()
	}, nil
}

// forget drops a finished run.
func (r *runs) forget(a *activeRun) {
	r.server.fleet.idle.used(a.computerID, time.Now())
	id := a.runID()
	r.mu.Lock()
	defer r.mu.Unlock()
	if a.priorityAtStart != inference.Maintenance || a.idle {
		r.lastImportant = time.Now()
	}
	if current, ok := r.bySession[a.sessionID]; ok && current == a {
		delete(r.bySession, a.sessionID)
	}
	if id != "" {
		delete(r.byID, id)
	}
}

// releaseIdle frees the session after compaction has stopped changing it.
// The run stays in byID until its final state is recorded.
func (r *runs) releaseIdle(a *activeRun) {
	r.mu.Lock()
	if r.bySession[a.sessionID] == a {
		delete(r.bySession, a.sessionID)
	}
	r.mu.Unlock()
	close(a.released)
}

// finish keeps undelivered accepted messages for the next run and drops the
// active run under one lock.
func (r *runs) finish(a *activeRun, queued queuedMessages) {
	// A run shorter than the idle stopper's sweep is never seen going, so
	// its end is what counts as the computer's last use.
	r.server.fleet.idle.used(a.computerID, time.Now())
	id := a.runID()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(queued.steering) != 0 || len(queued.followUps) != 0 {
		r.pending[a.sessionID] = queued
	}
	if a.priorityAtStart != inference.Maintenance || a.idle {
		r.lastImportant = time.Now()
	}
	if current, ok := r.bySession[a.sessionID]; ok && current == a {
		delete(r.bySession, a.sessionID)
	}
	delete(r.byID, id)
}

// pendingFor returns accepted messages that wait for the next run.
func (r *runs) pendingFor(sessionID string) queuedMessages {
	r.mu.Lock()
	defer r.mu.Unlock()
	queued := r.pending[sessionID]
	queued.steering = append([]provider.Message(nil), queued.steering...)
	queued.followUps = append([]provider.Message(nil), queued.followUps...)
	return queued
}

// takePending transfers accepted messages to a new run.
func (r *runs) takePending(sessionID string) queuedMessages {
	r.mu.Lock()
	defer r.mu.Unlock()
	queued := r.pending[sessionID]
	delete(r.pending, sessionID)
	return queued
}

// retryFinish retries a final run-state write until it succeeds or its
// bounded context ends. The write is idempotent.
func retryFinish(ctx context.Context, backoff time.Duration, finish func(context.Context) error) error {
	var err error
	for {
		if err = finish(ctx); err == nil {
			return nil
		}
		timer := time.NewTimer(backoff)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return errors.Join(err, ctx.Err())
		}
	}
}

// releaseCounterRoutes ends the run's use of its counter's routes, if it has
// any. It is safe to call more than once.
func (a *activeRun) releaseCounterRoutes() {
	if a.releaseCounter != nil {
		a.releaseCounter()
	}
}

// begin records the run row, the loop, and its model on a reservation, which
// is what turns it into a run the other handlers can report on and steer.
func (a *activeRun) begin(id string, loop *agent.Agent, model store.Model, rank *inference.Rank) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.id, a.agent, a.model, a.rank = id, loop, model, rank
	close(a.ready)
}

// raise makes the run's next model calls interactive.
func (a *activeRun) raise() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rank.Raise(inference.Interactive)
}

// priority returns the run's current inference priority; a run still being
// built has the interactive priority every run starts with unless told
// otherwise.
func (a *activeRun) priority() inference.Priority {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.rank.Priority()
}

// end records how the loop ended.
func (a *activeRun) end(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.err = err
}

// outcome returns how the loop ended, once done has closed.
func (a *activeRun) outcome() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.err
}

// runModel returns the model of the run, the zero model while it is still
// being built.
func (a *activeRun) runModel() store.Model {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.model
}

// runID returns the id of the run's row, empty while it is still being built.
func (a *activeRun) runID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.id
}

// loop returns the agent driving the run, nil while it is still being built.
func (a *activeRun) loop() *agent.Agent {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.agent
}

// abort cancels the run and records that the stop was asked for.
func (a *activeRun) abort() {
	a.mu.Lock()
	a.aborted = true
	a.mu.Unlock()
	a.cancel()
}

// wasAborted reports whether the run was stopped on purpose.
func (a *activeRun) wasAborted() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.aborted
}
