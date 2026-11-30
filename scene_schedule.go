package swkit

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/app"
)

// sceneScheduler fires scene states at their scheduled times (CHG-002).
//
// LOCK ORDER (hard rule):
//
//	Scene.applyMu -> Scene.mu -> sceneScheduler.mu
//
// The scheduler mutex is a leaf: while holding it the scheduler never calls
// into a scene (no Scene method, no device), and it is never held across a
// driver call or a scene FIFO wait. The only place it is taken inside sc.mu is
// admit, called by Scene.ActivateScheduled; when admit admits, the mutex stays
// held until the scene has committed the selection and is released by the
// scene before any FIFO wait or driver call. Scene.mu is likewise never held
// across a driver call or a FIFO wait.
//
// Model (plan "Scheduler: sceneScheduler"):
//
//   - One loop goroutine with one timer. It sleeps min(time to the next
//     occurrence, 15 s) and re-reads the wall clock (time.Now().Round(0)),
//     because Go timers follow the monotonic clock, not wall-clock steps or
//     suspend.
//   - mark is a high-water instant: every occurrence due at or before it has
//     been handed over or dropped and is never considered again. There is no
//     per-rule history.
//   - Every clock sample used for a decision (by the loop, by a worker at
//     admission, by the start) is taken under the scheduler mutex and passed
//     through observeClockLocked, so samples and mark updates are totally
//     ordered. An implausible sample (before schedulePlausibleFrom) or a
//     sample below mark bumps epoch; every queued occurrence carries the
//     epoch it was found in, so one such observation invalidates all work
//     not yet selected.
//   - Occurrences go to a per-scene queue (cap 16, overflow drops the oldest)
//     served by one worker per scene. Whether an occurrence is carried out is
//     decided once, at selection, by admit: scheduler running, not waiting for
//     the clock, current epoch, and 0 <= now - due <= 5 min.
//   - Phases: not started, running, stopped. The clock state inherited from
//     the previous generation is installed at construction, so a scheduler
//     stopped before it ever started returns it unchanged. Stop, and the
//     cancellation of Start's context (which goes through the same path), is
//     synchronous, logs every occurrence not yet admitted (queued or in a
//     worker's hand) exactly once, and returns the clock state (mark,
//     waiting) for the next generation.
//   - Logging: lines decided under the mutex are buffered and written after
//     it is released (Stop's own lines excepted). A batch taken from the
//     buffer, and every outcome a worker decides before its FIFO wait
//     (dropped at admission, scene closed, selected, skipped by OnlyFromOff),
//     counts as in flight until its line is written, and Stop waits for those
//     before it returns. Between such a decision and its line there is no
//     driver call and no FIFO wait, so the wait is short; Stop never waits
//     for a device or a FIFO.

const (
	// scheduleGrace is how late an occurrence may still be selected.
	scheduleGrace = 5 * time.Minute
	// scheduleMaxSleep caps the loop's sleep so wall-clock steps and suspend
	// are noticed.
	scheduleMaxSleep = 15 * time.Second
	// scheduleRewindReset: a clock that went back more than this is taken to
	// have been wrong before, and the mark is reset to it.
	scheduleRewindReset = 25 * time.Hour
	// scheduleQueueCap bounds each scene's queue of occurrences.
	scheduleQueueCap = 16
	// scheduleAbsentLogged bounds the local dates remembered, per
	// generation, as having had an absent-event line (oldest forgotten
	// first). The memory is a deliberate finite window: a date is logged
	// once among the most recent 400 logged dates, so it can be logged
	// again only after 400 other dates with a line, then a clock change
	// back to it, in one generation.
	scheduleAbsentLogged = 400
	// scheduleAbsentQuiet bounds the recently checked dates that had no
	// absent event (a cache only: checking such a date again logs nothing).
	scheduleAbsentQuiet = 8
)

// schedulePlausibleFrom: a clock reading before it is taken to be unset
// (e.g. a Raspberry Pi without RTC before NTP) and nothing is scheduled.
//
// It is a fixed absolute instant, 2026-01-01T00:00:00Z, not a calendar date
// in the controller's zone: east of UTC the first local hours of 1 January
// 2026 still read as implausible (Warsaw 00:30 CET is 23:30 UTC on
// 31 December), west of UTC the last local hours of 31 December 2025 already
// read as plausible. The guard only has to tell an unset clock (1970 or the
// image build date) from a set one, so the zone does not matter.
var schedulePlausibleFrom = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// Scheduler status values, as shown in app.AppState.ScheduleStatus. Empty
// means normal operation.
const (
	ScheduleStatusWaitingForClock  = "waiting for clock"
	ScheduleStatusClockWentBack    = "waiting: clock went back"
	ScheduleStatusNotRunning       = "not running"
	ScheduleStatusNotInThisProgram = "not running in this program"
)

// Reasons an occurrence is dropped (logged at Warn).
const (
	dropStopped      = "stopped"
	dropClock        = "clock"
	dropTooLate      = "too late"
	dropClockBack    = "clock went back"
	dropSceneClosed  = "scene closed"
	dropOverflow     = "queue overflow"
	dropStillQueued  = "stopped (still queued)"
	dropStillInHand  = "stopped (taken, not yet selected)"
	dropInvalidState = "invalid state"
)

// Outcome kinds a worker decides before its FIFO wait (hookBeforeLog).
const (
	outcomeSelected = "selected"
	outcomeSkipped  = "skipped"
	outcomeDropped  = "dropped"
	outcomeClosed   = "scene closed"
	outcomeInvalid  = "invalid state"
)

// sceneScheduleRule is one parsed schedule entry bound to its scene and
// state. The scheduler holds an immutable slice of them, built by Setup from
// the validated config; nothing reads the mutable config afterwards.
type sceneScheduleRule struct {
	scene *Scene
	// state is the index of the state the entry activates; entry is the
	// entry's 0-based index in that state's Schedules.
	state int
	entry int
	rule  app.ScheduleRule
}

// newSceneScheduleRule binds a parsed entry to its scene and state.
func newSceneScheduleRule(sc *Scene, stateIndex, entryIndex int, rule app.ScheduleRule) sceneScheduleRule {
	return sceneScheduleRule{scene: sc, state: stateIndex, entry: entryIndex, rule: rule}
}

// scheduleClockState is the clock state handed from a stopped scheduler to
// the next generation's scheduler on reload. The zero value means "no
// baseline": the scheduler that inherits it starts from its first sample.
type scheduleClockState struct {
	Mark    time.Time
	Waiting bool
}

// sceneNextAttempt is a scene's next scheduled attempt (Next) or forecast
// (Forecast). At is zero when there is none.
type sceneNextAttempt struct {
	At         time.Time
	StateIndex int
	Entry      int // 0-based entry index within the state
	// Status is the scheduler-wide status (ScheduleStatus*); Next only.
	Status string
}

type schedulePhase int

const (
	schedulePhaseNotStarted schedulePhase = iota
	schedulePhaseRunning
	schedulePhaseStopped
)

// clockObservation is what observeClockLocked made of a sample.
type clockObservation int

const (
	clockNormal      clockObservation = iota // at or after mark
	clockImplausible                         // before schedulePlausibleFrom: waiting
	clockBaseline                            // plausible again after waiting: mark = now
	clockRewind                              // below mark by at most 25 h: mark kept
	clockReset                               // below mark by more than 25 h: mark = now
)

// scheduleItem is one occurrence handed to a scene's queue.
type scheduleItem struct {
	rule  int // index into sceneScheduler.rules
	due   time.Time
	epoch uint64
	// reported is set, under the scheduler mutex, once the item's outcome
	// line is owned by someone (Stop, the scheduler or the worker), so it is
	// written only once.
	reported bool
}

// sceneQueue is one scene's queue and its worker's item in hand (taken from
// the queue, not yet at admission). Guarded by sceneScheduler.mu.
type sceneQueue struct {
	scene  *Scene
	rules  []int              // rule indices of this scene, in tie order (state, entry, position)
	sched  []app.ScheduleRule // the same rules, for nextOccurrence
	items  []*scheduleItem
	inHand *scheduleItem
	wake   chan struct{} // buffered 1: items were queued
}

// scheduleDrop is the error admit returns when it refuses an occurrence.
type scheduleDrop struct{ reason string }

func (d *scheduleDrop) Error() string { return "scheduled activation dropped: " + d.reason }

// scheduleLogLine is a log line decided under the scheduler mutex and
// written after it is released.
type scheduleLogLine struct {
	level log.Level
	msg   string
	kv    []any
}

// sceneScheduler runs a generation's schedule rules. Build it with
// newSceneScheduler, start it with Start, stop it with Stop or by cancelling
// Start's context.
type sceneScheduler struct {
	// Immutable after construction.
	rules  []sceneScheduleRule
	names  [][2]string // per rule: scene name, state name
	res    scheduleResolver
	logger *log.Logger
	order  []*sceneQueue // queues in first-rule order (deterministic logs)

	// now is the wall clock; afterFunc schedules f after d and returns a
	// cancel func; afterCtx runs f once ctx is done (context.AfterFunc).
	// Injectable for tests, as in Scene.
	now       func() time.Time
	afterFunc func(d time.Duration, f func()) (cancel func())
	afterCtx  func(ctx context.Context, f func()) (stop func() bool)

	// Test hooks (nil in production):
	//   hookTaken: in the worker right after it took an item from its queue,
	//     before the scene is called;
	//   hookDone: in the worker after an item's outcome has been logged;
	//   hookBeforeLog: in the worker after it decided an outcome before the
	//     FIFO wait (outcome* kinds), before writing its line;
	//   hookStopLocked: in Stop right after it acquired the mutex;
	//   hookStopWait: in Stop, under the mutex, before it waits for lines in
	//     flight (only when there are some);
	//   hookNextLock: in Next right before it takes the mutex;
	//   hookNextLocked: in Next right after it took the mutex, before it
	//     reads the clock.
	hookTaken      func(it *scheduleItem)
	hookDone       func(it *scheduleItem)
	hookBeforeLog  func(it *scheduleItem, kind string)
	hookStopLocked func()
	hookStopWait   func()
	hookNextLock   func()
	hookNextLocked func()

	stopCh    chan struct{} // closed by Stop
	loopDone  chan struct{} // see Done
	closeDone func()        // closes loopDone once
	workers   sync.WaitGroup

	mu           sync.Mutex
	emitDone     *sync.Cond // on mu; broadcast when emitting drops to 0
	phase        schedulePhase
	loopStarted  bool
	ctx          context.Context // Start's context; nil before Start
	stopCtx      func() bool     // unregisters the context's AfterFunc
	mark         time.Time
	waiting      bool   // waiting for a plausible clock
	epoch        uint64 // bumped by every implausible or rewound sample
	epochReason  string // drop reason for an item of an older epoch
	rewindLogged bool   // the current short rewind has been logged
	queues       map[*Scene]*sceneQueue
	absentLogged []civilDate // local dates that had an absent-event line, oldest first
	absentQuiet  []civilDate // recently checked dates with no absent event, oldest first
	handed       int         // occurrences handed to queues so far (diagnostics, tests)
	out          []scheduleLogLine
	emitting     int // batches of lines or decided outcomes not yet written
}

// newSceneScheduler builds a scheduler for an immutable set of rules, in zone
// loc (nil: time.Local) at site (nil: clock rules only; validation requires a
// site for sun rules). The rules slice is copied. Ties between occurrences
// with the same due instant are broken by state index, then entry index, then
// position in rules, for dispatch and for Next alike.
//
// inherited is the clock state returned by the previous generation's Stop
// (nil on process start). It is installed here, not at Start, so a scheduler
// that is stopped before it ever started hands it on unchanged.
func newSceneScheduler(rules []sceneScheduleRule, loc *time.Location, site *app.Location, logger *log.Logger, inherited *scheduleClockState) *sceneScheduler {
	s := &sceneScheduler{
		rules:  slices.Clone(rules),
		res:    newScheduleResolver(loc, site),
		logger: logger,
		now:    time.Now,
		afterFunc: func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		},
		afterCtx: context.AfterFunc,
		stopCh:   make(chan struct{}),
		loopDone: make(chan struct{}),
		queues:   make(map[*Scene]*sceneQueue),
	}
	s.emitDone = sync.NewCond(&s.mu)
	s.closeDone = sync.OnceFunc(func() { close(s.loopDone) })
	if inherited != nil {
		s.mark, s.waiting = inherited.Mark, inherited.Waiting
	}
	for i, r := range s.rules {
		stateName := ""
		if names := r.scene.StateNames(); r.state >= 0 && r.state < len(names) {
			stateName = names[r.state]
		}
		s.names = append(s.names, [2]string{r.scene.Name(), stateName})
		q := s.queues[r.scene]
		if q == nil {
			q = &sceneQueue{scene: r.scene, wake: make(chan struct{}, 1)}
			s.queues[r.scene] = q
			s.order = append(s.order, q)
		}
		q.rules = append(q.rules, i)
	}
	for _, q := range s.order {
		slices.SortStableFunc(q.rules, s.ruleCmp)
		for _, i := range q.rules {
			q.sched = append(q.sched, s.rules[i].rule)
		}
	}
	return s
}

// ruleCmp orders rules for ties: state index, entry index, position.
func (s *sceneScheduler) ruleCmp(a, b int) int {
	ra, rb := s.rules[a], s.rules[b]
	if ra.state != rb.state {
		return ra.state - rb.state
	}
	if ra.entry != rb.entry {
		return ra.entry - rb.entry
	}
	return a - b
}

// itemCmp is the dispatch order: due instant, then ruleCmp.
func (s *sceneScheduler) itemCmp(a, b *scheduleItem) int {
	if c := a.due.Compare(b.due); c != 0 {
		return c
	}
	return s.ruleCmp(a.rule, b.rule)
}

// Start makes the scheduler running and starts its loop and one worker per
// scheduled scene. The first act is a clock sample through observeClock on
// the state inherited at construction; unless it was a rewind, mark becomes
// now. So nothing due before a start, a reload or a clock rewind is fired,
// and a generation that inherits "waiting" keeps waiting until the clock is
// plausible. Start returns once the scheduler is running (its status is
// meaningful); it is a no-op if called twice or after Stop.
//
// Cancelling ctx stops the scheduler exactly as Stop does. A context that is
// already cancelled stops it without any clock sample; the loop also checks
// it before every scan and admission refuses once it is cancelled. With no
// rules no goroutine is started (the context is watched with
// context.AfterFunc).
func (s *sceneScheduler) Start(ctx context.Context) {
	if !s.begin(ctx) {
		return
	}
	if len(s.rules) == 0 {
		return
	}
	s.startWorkers()
	s.mu.Lock()
	if s.phase != schedulePhaseRunning {
		s.mu.Unlock()
		return
	}
	s.loopStarted = true
	s.mu.Unlock()
	go s.loop()
}

// begin performs the start's first clock sample and enters the running
// phase. It reports false if the scheduler was already started or stopped,
// or if ctx is already cancelled (the scheduler is then stopped).
func (s *sceneScheduler) begin(ctx context.Context) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.phase != schedulePhaseNotStarted {
		s.mu.Unlock()
		return false
	}
	if ctx.Err() != nil {
		s.mu.Unlock()
		s.Stop()
		return false
	}
	s.ctx = ctx
	now := s.now().Round(0)
	if obs := s.observeClockLocked(now); obs == clockNormal {
		s.mark = now
	}
	s.phase = schedulePhaseRunning
	if !s.waiting {
		s.logAbsentLocked(now)
	}
	s.logLocked(log.InfoLevel, "scene scheduler started", "rules", len(s.rules), "mark", fmtScheduleTime(s.mark), "waiting_for_clock", s.waiting)
	s.stopCtx = s.afterCtx(ctx, func() { s.Stop() })
	s.unlockAndWrite()
	return true
}

func (s *sceneScheduler) startWorkers() {
	s.workers.Add(len(s.order))
	for _, q := range s.order {
		go s.worker(q)
	}
}

// Stop stops the scheduler synchronously and returns its clock state for the
// next generation. Every occurrence not yet admitted (still queued, or taken
// by a worker that has not reached admission) is logged as dropped before Stop
// returns, without waiting for any worker; a worker that reaches admission
// later finds the scheduler stopped and logs nothing. Every outcome a worker
// decided before Stop (selected, skipped, dropped at admission, scene closed)
// has its line written before Stop returns: Stop waits for those lines, which
// involve no driver call and no FIFO wait. An admission in progress holds the
// scheduler mutex until its scene has committed the selection, so Stop
// returns either before an admission (the occurrence is then dropped) or
// after the commit (the activation then runs on, like a manual one in
// progress, until Scene.Close). Stop is idempotent. Stopping a scheduler that
// never started returns the state it inherited at construction.
func (s *sceneScheduler) Stop() scheduleClockState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hookStopLocked != nil {
		s.hookStopLocked()
	}
	st := s.stopLocked()
	// Stop's own lines are written under the mutex, so a concurrent Stop
	// cannot return before them.
	s.write(s.out)
	s.out = nil
	if s.emitting > 0 && s.hookStopWait != nil {
		s.hookStopWait()
	}
	s.drainLocked()
	if !s.loopStarted {
		s.closeDone()
	}
	return st
}

// drainLocked waits (releasing s.mu while it waits) until every line
// buffered or in flight has been written: stop drops, decided outcomes and
// clock lines. Once the scheduler is stopped nothing new is decided, so
// after a drain in the stopped phase the log is complete.
func (s *sceneScheduler) drainLocked() {
	for s.emitting > 0 || len(s.out) > 0 {
		if len(s.out) > 0 {
			lines := s.takeLocked()
			s.mu.Unlock()
			s.write(lines)
			s.doneEmitting()
			s.mu.Lock()
			continue
		}
		s.emitDone.Wait()
	}
}

// finishDone closes Done once every line of the stopped scheduler has been
// written (the loop's exit, or a stop of a scheduler whose loop never ran).
func (s *sceneScheduler) finishDone() {
	s.mu.Lock()
	s.drainLocked()
	s.mu.Unlock()
	s.closeDone()
}

// stopLocked enters the stopped phase (once) and buffers a drop line for
// every occurrence not yet admitted. It does not wait for lines in flight.
func (s *sceneScheduler) stopLocked() scheduleClockState {
	st := scheduleClockState{Mark: s.mark, Waiting: s.waiting}
	if s.phase == schedulePhaseStopped {
		return st
	}
	s.phase = schedulePhaseStopped
	close(s.stopCh)
	if s.stopCtx != nil {
		s.stopCtx()
	}
	if !s.loopStarted {
		// No loop to close Done: close it once the stop lines (and any
		// outcome in flight) are written. Stop does that synchronously;
		// this covers a stop by a cancellation another goroutine noticed.
		go s.finishDone()
	}
	for _, q := range s.order {
		if q.inHand != nil && !q.inHand.reported {
			q.inHand.reported = true
			s.logDropLocked(q.inHand, dropStillInHand)
		}
		for _, it := range q.items {
			if !it.reported {
				it.reported = true
				s.logDropLocked(it, dropStillQueued)
			}
		}
		q.items = nil
	}
	s.logLocked(log.InfoLevel, "scene scheduler stopped", "mark", fmtScheduleTime(s.mark), "waiting_for_clock", s.waiting)
	return st
}

// cancelledLocked stops the scheduler if Start's context is done, exactly as
// Stop would (without waiting), and reports whether it is now stopped.
func (s *sceneScheduler) cancelledLocked() bool {
	if s.phase == schedulePhaseRunning && s.ctx != nil && s.ctx.Err() != nil {
		s.stopLocked()
	}
	return s.phase != schedulePhaseRunning
}

// Done is closed once the scheduler has stopped (by Stop or by cancelling
// Start's context), its loop goroutine has exited (or never ran), and every
// line decided up to the stop has been written: the drops of occurrences
// still queued or in hand and the outcomes workers decided before their FIFO
// wait. So cancelling the context and waiting for Done is equivalent to
// Stop as an audit barrier. None of this waits for device I/O. Workers are
// not joined.
func (s *sceneScheduler) Done() <-chan struct{} { return s.loopDone }

func (s *sceneScheduler) loop() {
	defer s.finishDone()
	wake := make(chan struct{}, 1)
	for {
		d, sampled, ok := s.tick()
		if !ok {
			return
		}
		// Arm from now, not from the sample: subtract the processing time.
		if elapsed := s.now().Sub(sampled); elapsed > 0 {
			d = max(d-elapsed, 0)
		}
		cancel := s.afterFunc(d, func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		select {
		case <-s.stopCh:
			cancel()
			return
		case <-wake:
		}
	}
}

// observeClockLocked applies one clock sample (taken under s.mu by the
// caller) to the clock state, in this order:
//
//  1. implausible (before schedulePlausibleFrom): enter the waiting state,
//     bump epoch;
//  2. plausible while waiting: leave it, mark = now (fresh baseline);
//  3. below mark: a rewind; bump epoch; if mark - now > 25 h the earlier
//     clock was wrong: log at Warn and mark = now; otherwise log once and
//     wait until the clock passes mark again;
//  4. otherwise nothing, except that a sample strictly after mark ends a
//     short rewind (its next occurrence is logged again). A sample equal to
//     mark has no effect.
func (s *sceneScheduler) observeClockLocked(now time.Time) clockObservation {
	switch {
	case now.Before(schedulePlausibleFrom):
		if !s.waiting {
			s.logLocked(log.WarnLevel, "scene schedules waiting for the clock: it reads before 2026-01-01T00:00:00Z", "now", fmtScheduleTime(now))
		}
		s.waiting = true
		s.bumpEpochLocked(dropClock)
		return clockImplausible
	case s.waiting:
		s.waiting = false
		s.rewindLogged = false
		s.mark = now
		s.logLocked(log.InfoLevel, "clock is plausible: scene schedules start from now, nothing earlier is fired", "now", fmtScheduleTime(now))
		return clockBaseline
	case now.Before(s.mark):
		s.bumpEpochLocked(dropClockBack)
		if back := s.mark.Sub(now); back > scheduleRewindReset {
			s.logLocked(log.WarnLevel, "clock went back more than 25 h: taking the earlier clock as wrong, scene schedules continue from now", "now", fmtScheduleTime(now), "previous", fmtScheduleTime(s.mark))
			s.mark = now
			s.rewindLogged = false
			return clockReset
		} else if !s.rewindLogged {
			s.rewindLogged = true
			s.logLocked(log.InfoLevel, "clock went back: no scene schedule fires until it passes the point already reached", "now", fmtScheduleTime(now), "until", fmtScheduleTime(s.mark), "back", back)
		}
		return clockRewind
	case now.After(s.mark):
		s.rewindLogged = false
	}
	return clockNormal
}

func (s *sceneScheduler) bumpEpochLocked(reason string) {
	s.epoch++
	s.epochReason = reason
}

// tick is one wake of the loop. It returns how long to sleep and the raw
// clock reading it was computed from; ok is false once the scheduler is not
// running (including when it found Start's context cancelled, which stops it
// before any sample).
func (s *sceneScheduler) tick() (d time.Duration, sampled time.Time, ok bool) {
	s.mu.Lock()
	defer s.unlockAndWrite()
	if s.cancelledLocked() {
		return 0, time.Time{}, false
	}
	sampled = s.now()
	return s.tickLocked(sampled.Round(0)), sampled, true
}

// tickLocked runs one wake at sample now (a running scheduler, s.mu held).
func (s *sceneScheduler) tickLocked(now time.Time) time.Duration {
	obs := s.observeClockLocked(now)
	if obs == clockImplausible {
		return scheduleMaxSleep
	}
	// Every plausible date the loop sees is checked for absent events, also
	// while the clock is behind mark.
	s.logAbsentLocked(now)
	switch obs {
	case clockRewind:
		// Nothing is due until the clock passes mark again: wake for the
		// first occurrence after mark if it is near.
		return s.sleepLocked(now, s.mark)
	case clockReset, clockBaseline:
		// A fresh mark at now; scanning continues at the next wake.
		return s.sleepLocked(now, now)
	}
	if now.After(s.mark) {
		s.scanLocked(now)
		s.mark = now
	}
	return s.sleepLocked(now, now)
}

// scanLocked hands every occurrence due in (mark, now] and not older than
// the grace to the scenes' queues, in due order (ties: state index, entry
// index, rule position). Only anchor dates that can produce such an instant
// are examined, however far the clock jumped.
func (s *sceneScheduler) scanLocked(now time.Time) {
	graceStart := now.Add(-scheduleGrace)
	skipped := s.mark.Before(graceStart)
	if skipped {
		s.logLocked(log.WarnLevel, "scene schedules: clock jumped, occurrences due in the skipped span are not fired", "from", fmtScheduleTime(s.mark), "to", fmtScheduleTime(graceStart), "now", fmtScheduleTime(now))
	}
	var found []*scheduleItem
	for i, r := range s.rules {
		var occ []scheduleOccurrence
		if skipped {
			occ = s.res.occurrencesInClosed(r.rule, graceStart, now)
		} else {
			occ = s.res.occurrencesIn(r.rule, s.mark, now)
		}
		for _, o := range occ {
			found = append(found, &scheduleItem{rule: i, due: o.at, epoch: s.epoch})
		}
	}
	slices.SortStableFunc(found, s.itemCmp)
	for _, it := range found {
		s.enqueueLocked(it)
	}
}

func (s *sceneScheduler) enqueueLocked(it *scheduleItem) {
	q := s.queues[s.rules[it.rule].scene]
	if len(q.items) >= scheduleQueueCap {
		old := q.items[0]
		q.items[0] = nil
		q.items = q.items[1:]
		old.reported = true
		s.logDropLocked(old, dropOverflow)
	}
	q.items = append(q.items, it)
	s.handed++
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// sleepLocked returns the time from now to the first occurrence after
// `from` (now, or mark during a short rewind), at most scheduleMaxSleep.
func (s *sceneScheduler) sleepLocked(now, from time.Time) time.Duration {
	d := scheduleMaxSleep
	from = maxTime(from, now)
	for _, r := range s.rules {
		for _, o := range s.res.occurrencesIn(r.rule, from, now.Add(scheduleMaxSleep)) {
			if w := o.at.Sub(now); w < d {
				d = w
			}
		}
	}
	return d
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

// logAbsentLocked logs, once per local date in this generation (for the most
// recent scheduleAbsentLogged logged dates), every rule whose date filter
// selects that date but which has no occurrence on it (DST gap, no sun
// event). The dates on which lines were written are remembered, the last
// scheduleAbsentLogged of them, so a date seen again after a clock change is
// not logged twice unless more than that many other dates were logged in
// between (an accepted, finite window).
// A date with nothing to log is only cached (the result is the same when it
// is checked again).
func (s *sceneScheduler) logAbsentLocked(now time.Time) {
	today := dateOf(now, s.res.loc)
	if slices.Contains(s.absentLogged, today) || slices.Contains(s.absentQuiet, today) {
		return
	}
	logged := false
	for i, r := range s.rules {
		if _, ok, reason := s.res.occurrence(r.rule, today); !ok && reason != "" {
			s.logLocked(log.InfoLevel, "scene schedule has no occurrence today", "scene", s.names[i][0], "state", s.names[i][1], "entry", s.entryLabel(i), "date", today.String(), "reason", reason)
			logged = true
		}
	}
	if logged {
		s.absentLogged = appendBounded(s.absentLogged, today, scheduleAbsentLogged)
	} else {
		s.absentQuiet = appendBounded(s.absentQuiet, today, scheduleAbsentQuiet)
	}
}

// appendBounded appends d, dropping the oldest entries beyond max.
func appendBounded(ds []civilDate, d civilDate, max int) []civilDate {
	if len(ds) >= max {
		ds = slices.Delete(ds, 0, len(ds)-max+1)
	}
	return append(ds, d)
}

// worker serves one scene's queue until the scheduler stops.
func (s *sceneScheduler) worker(q *sceneQueue) {
	defer s.workers.Done()
	for {
		s.mu.Lock()
		for s.phase == schedulePhaseRunning && len(q.items) == 0 {
			s.mu.Unlock()
			select {
			case <-q.wake:
			case <-s.stopCh:
			}
			s.mu.Lock()
		}
		if s.phase != schedulePhaseRunning {
			s.mu.Unlock()
			return
		}
		it := q.items[0]
		q.items[0] = nil
		q.items = q.items[1:]
		q.inHand = it
		s.mu.Unlock()

		if s.hookTaken != nil {
			s.hookTaken(it)
		}
		s.run(q, it)
		if s.hookDone != nil {
			s.hookDone(it)
		}
	}
}

// run carries one occurrence to its scene and logs the outcome (see the
// reporting table in the plan). Every outcome decided before the FIFO wait is
// owned by this worker as an emission in flight (Stop waits for it) and
// written by finishOutcome before the activation waits for anything.
func (s *sceneScheduler) run(q *sceneQueue, it *scheduleItem) {
	r := s.rules[it.rule]
	var (
		pend     []scheduleLogLine // admission's lines, owned when owned is set
		owned    bool
		admitted bool
		selected bool
	)
	_, err := r.scene.ActivateScheduled(r.state, r.rule.OnlyFromOff,
		func() (func(), error) {
			release, lines, own, err := s.admit(q, it)
			pend, owned, admitted = lines, own, err == nil
			return release, err
		},
		func(int) {
			selected = true
			s.finishOutcome(it, outcomeSelected, append(pend, scheduleLogLine{log.InfoLevel, "scheduled scene state selected", s.fields(it)}))
		})
	var drop *scheduleDrop
	switch {
	case selected:
		// The selected line was written before the FIFO wait. An error now
		// comes from the steps applied after it.
		if err != nil {
			s.logger.Warn("scheduled scene activation returned an error", append(s.fields(it), "err", err)...)
		}
	case admitted:
		// Admitted, then not selected: the pick refused.
		if errors.Is(err, errSceneNotFromOff) {
			s.finishOutcome(it, outcomeSkipped, append(pend, scheduleLogLine{log.InfoLevel, "scheduled scene state skipped: scene not at state 0 (OnlyFromOff)", s.fields(it)}))
		} else {
			s.finishOutcome(it, outcomeInvalid, append(pend, scheduleLogLine{log.WarnLevel, "scheduled scene state dropped", append(s.fields(it), "reason", dropInvalidState, "err", err)}))
		}
	case errors.As(err, &drop):
		if owned {
			s.finishOutcome(it, outcomeDropped, pend)
		}
	case errors.Is(err, ErrSceneClosed):
		// Refused before admission: the item is still in hand, and Stop may
		// already have logged it.
		s.mu.Lock()
		if q.inHand == it {
			q.inHand = nil
		}
		own := !it.reported
		if own {
			it.reported = true
			s.emitting++
		}
		s.mu.Unlock()
		if own {
			s.finishOutcome(it, outcomeClosed, []scheduleLogLine{{log.WarnLevel, "scheduled scene state dropped", append(s.fields(it), "reason", dropSceneClosed)}})
		}
	default:
		s.logger.Warn("scheduled scene state dropped", append(s.fields(it), "reason", dropInvalidState, "err", err)...)
	}
}

// finishOutcome writes the lines of an outcome this worker owns and ends its
// emission in flight.
func (s *sceneScheduler) finishOutcome(it *scheduleItem, kind string, lines []scheduleLogLine) {
	if s.hookBeforeLog != nil {
		s.hookBeforeLog(it, kind)
	}
	s.write(lines)
	s.doneEmitting()
}

// admit is called by Scene.ActivateScheduled inside sc.mu. It decides, once,
// whether the occurrence is still to be carried out: the scheduler is
// running (checked first, before the clock sample; a cancelled context stops
// it here), not waiting for the clock, the occurrence's epoch is current, and
// 0 <= now - due <= 5 min, with now sampled here and passed through
// observeClockLocked.
//
// When it refuses, it returns the error and the lines to write (the drop and
// any clock observation); owned reports that the caller owns them as an
// emission in flight. When it admits, it returns with s.mu still held and a
// release func the scene calls after committing the selection (or after its
// pick refused); the caller then owns one emission in flight for the outcome
// line (selected, skipped or invalid state), plus the returned lines.
func (s *sceneScheduler) admit(q *sceneQueue, it *scheduleItem) (release func(), lines []scheduleLogLine, owned bool, err error) {
	s.mu.Lock()
	// Before inHand is cleared: a cancellation found here is a Stop, which
	// logs this item as still in hand.
	s.cancelledLocked()
	if q.inHand == it {
		q.inHand = nil
	}
	if s.phase != schedulePhaseRunning {
		if !it.reported {
			// Not reachable: Stop reports every queued and in-hand item.
			it.reported = true
			s.logDropLocked(it, dropStopped)
		}
		lines = s.takeLocked()
		s.mu.Unlock()
		return nil, lines, len(lines) > 0, &scheduleDrop{reason: dropStopped}
	}
	now := s.now().Round(0)
	s.observeClockLocked(now)
	reason := ""
	switch {
	case s.waiting:
		reason = dropClock
	case it.epoch != s.epoch:
		reason = s.epochReason
	case now.Before(it.due):
		reason = dropClockBack
	case now.Sub(it.due) > scheduleGrace:
		reason = dropTooLate
	}
	it.reported = true
	if reason != "" {
		s.logDropLocked(it, reason)
		lines = s.takeLocked()
		s.mu.Unlock()
		return nil, lines, true, &scheduleDrop{reason: reason}
	}
	lines, s.out = s.out, nil
	s.emitting++ // the outcome line, written by the worker before any FIFO wait
	return s.mu.Unlock, lines, true, nil
}

// logLocked buffers a line; it is written once the mutex is released.
func (s *sceneScheduler) logLocked(level log.Level, msg string, kv ...any) {
	s.out = append(s.out, scheduleLogLine{level, msg, kv})
}

// takeLocked removes the buffered lines and, if there are any, counts them as
// in flight; the caller writes them after unlocking and calls doneEmitting.
func (s *sceneScheduler) takeLocked() []scheduleLogLine {
	lines := s.out
	s.out = nil
	if len(lines) > 0 {
		s.emitting++
	}
	return lines
}

// unlockAndWrite releases s.mu and writes the lines buffered under it.
func (s *sceneScheduler) unlockAndWrite() {
	lines := s.takeLocked()
	s.mu.Unlock()
	if len(lines) > 0 {
		s.write(lines)
		s.doneEmitting()
	}
}

func (s *sceneScheduler) doneEmitting() {
	s.mu.Lock()
	s.emitting--
	if s.emitting == 0 {
		s.emitDone.Broadcast()
	}
	s.mu.Unlock()
}

func (s *sceneScheduler) write(lines []scheduleLogLine) {
	for _, l := range lines {
		s.logger.Log(l.level, l.msg, l.kv...)
	}
}

// eligibleLocked reports whether a queued item would pass admit at now,
// without changing any state (for Next).
func (s *sceneScheduler) eligibleLocked(it *scheduleItem, now time.Time) bool {
	age := now.Sub(it.due)
	return it.epoch == s.epoch && age >= 0 && age <= scheduleGrace
}

// statusLocked is the scheduler-wide status at a sample now, for a running
// scheduler.
func (s *sceneScheduler) statusLocked(now time.Time) string {
	switch {
	case s.waiting || now.Before(schedulePlausibleFrom):
		return ScheduleStatusWaitingForClock
	case now.Before(s.mark):
		return ScheduleStatusClockWentBack
	}
	return ""
}

// Status returns the scheduler-wide status: ScheduleStatusNotRunning before
// Start and after Stop, ScheduleStatusWaitingForClock, ScheduleStatusClockWentBack,
// or "". It samples the clock under the mutex and changes nothing. A nil
// scheduler (no schedules) reports "".
func (s *sceneScheduler) Status() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != schedulePhaseRunning {
		return ScheduleStatusNotRunning
	}
	return s.statusLocked(s.now().Round(0))
}

// Next returns the scene's next scheduled attempt and the scheduler status.
// The clock is sampled here, after taking the mutex, and nothing is changed.
// Rules, in order:
//
//  0. not running (before Start, after Stop): no attempt, ScheduleStatusNotRunning;
//  1. waiting for the clock (recorded, or the clock now implausible): no
//     attempt; clock behind mark: ScheduleStatusClockWentBack, and the
//     first occurrence after mark when behind by at most 25 h, none beyond;
//  2. the earliest occurrence queued or in a worker's hand that would still
//     pass admission (current epoch, within the grace);
//  3. the earliest occurrence after mark not more than 5 min past due at
//     now (including one due but not yet handed over).
//
// Ties are broken as in dispatch (state index, entry index, position).
// OnlyFromOff entries are reported (it is the next attempt). A nil scheduler
// or a scene without rules reports no attempt.
func (s *sceneScheduler) Next(sc *Scene) sceneNextAttempt {
	if s == nil {
		return sceneNextAttempt{}
	}
	if s.hookNextLock != nil {
		s.hookNextLock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hookNextLocked != nil {
		s.hookNextLocked()
	}
	if s.phase != schedulePhaseRunning {
		return sceneNextAttempt{Status: ScheduleStatusNotRunning}
	}
	now := s.now().Round(0)
	status := s.statusLocked(now)
	q := s.queues[sc]
	switch status {
	case ScheduleStatusWaitingForClock:
		return sceneNextAttempt{Status: status}
	case ScheduleStatusClockWentBack:
		if s.mark.Sub(now) > scheduleRewindReset || q == nil {
			return sceneNextAttempt{Status: status}
		}
		next := s.nextAfter(q, s.mark)
		next.Status = status
		return next
	}
	if q == nil {
		return sceneNextAttempt{}
	}
	var best *scheduleItem
	consider := func(it *scheduleItem) {
		if it == nil || !s.eligibleLocked(it, now) {
			return
		}
		if best == nil || s.itemCmp(it, best) < 0 {
			best = it
		}
	}
	consider(q.inHand)
	for _, it := range q.items {
		consider(it)
	}
	if best != nil {
		r := s.rules[best.rule]
		return sceneNextAttempt{At: best.due, StateIndex: r.state, Entry: r.entry}
	}
	after := s.mark
	if graceStart := now.Add(-scheduleGrace); after.Before(graceStart) {
		// Inclusive at graceStart: an occurrence exactly 5 min old is
		// still attempted.
		after = graceStart.Add(-time.Nanosecond)
	}
	return s.nextAfter(q, after)
}

// nextAfter returns the scene's earliest occurrence strictly after `after`.
func (s *sceneScheduler) nextAfter(q *sceneQueue, after time.Time) sceneNextAttempt {
	at, i, ok := s.res.nextOccurrence(q.sched, after)
	if !ok {
		return sceneNextAttempt{}
	}
	r := s.rules[q.rules[i]]
	return sceneNextAttempt{At: at, StateIndex: r.state, Entry: r.entry}
}

// Forecast returns the scene's earliest occurrence strictly after `after`,
// ignoring mark, the clock guard, OnlyFromOff and the phase: what the
// standalone TUI shows (labelled as a forecast, status
// ScheduleStatusNotInThisProgram). It needs no Start. Status is empty.
func (s *sceneScheduler) Forecast(sc *Scene, after time.Time) sceneNextAttempt {
	if s == nil {
		return sceneNextAttempt{}
	}
	q := s.queues[sc] // the map and q.rules/q.sched are immutable after construction
	if q == nil {
		return sceneNextAttempt{}
	}
	return s.nextAfter(q, after)
}

// Resolver returns the scheduler's resolver (its zone and the active
// location), for the schedule preview: resolver.forecast(rule, now, 3).
func (s *sceneScheduler) Resolver() scheduleResolver { return s.res }

// SceneSchedules returns sc's schedule entries per state index, in their
// canonical config form, from the immutable rules (never the mutable
// config); nil when sc has none. A new slice on every call.
func (s *sceneScheduler) SceneSchedules(sc *Scene) [][]app.ScheduleEntry {
	var out [][]app.ScheduleEntry
	for _, r := range s.rules {
		if r.scene != sc {
			continue
		}
		if out == nil {
			out = make([][]app.ScheduleEntry, len(sc.StateNames()))
		}
		if r.state >= 0 && r.state < len(out) {
			out[r.state] = append(out[r.state], r.rule.Entry())
		}
	}
	return out
}

// scheduleForecast is the preview's forecast for one entry: up to n instants
// strictly after `after` and a note when there are none (see
// scheduleResolver.forecast). site nil uses no location; the caller passes
// the active location or the editor's draft.
func scheduleForecast(loc *time.Location, site *app.Location, rule app.ScheduleRule, after time.Time, n int) ([]time.Time, string) {
	return newScheduleResolver(loc, site).forecast(rule, after, n)
}

func (s *sceneScheduler) entryLabel(rule int) string {
	r := s.rules[rule]
	return fmt.Sprintf("#%d %s", r.entry+1, r.rule.String())
}

// fields are the log fields naming an occurrence: scene, state, entry (its
// At and day or date filter) and due time.
func (s *sceneScheduler) fields(it *scheduleItem) []any {
	return []any{"scene", s.names[it.rule][0], "state", s.names[it.rule][1], "entry", s.entryLabel(it.rule), "due", fmtScheduleTime(it.due)}
}

func (s *sceneScheduler) logDropLocked(it *scheduleItem, reason string) {
	s.logLocked(log.WarnLevel, "scheduled scene state dropped", append(s.fields(it), "reason", reason)...)
}

func fmtScheduleTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
