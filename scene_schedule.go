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
//     admission, by the start on hand-over) is taken under the scheduler
//     mutex and passed through observeClockLocked, so samples and mark
//     updates are totally ordered. An implausible sample (before 2026-01-01)
//     or a sample below mark bumps epoch; every queued occurrence carries the
//     epoch it was found in, so one such observation invalidates all work
//     not yet selected.
//   - Occurrences go to a per-scene queue (cap 16, overflow drops the oldest)
//     served by one worker per scene. Whether an occurrence is carried out is
//     decided once, at selection, by admit: scheduler running, not waiting for
//     the clock, current epoch, and 0 <= now - due <= 5 min.
//   - Phases: not started, running, stopped. Stop is synchronous, logs every
//     occurrence not yet admitted (queued or in a worker's hand) exactly once,
//     and returns the clock state (mark, waiting) for the next generation.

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
)

// schedulePlausibleFrom: a clock reading before it is taken to be unset
// (e.g. a Raspberry Pi without RTC before NTP) and nothing is scheduled.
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
// the next generation's scheduler on reload.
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

// scheduleItem is one occurrence handed to a scene's queue.
type scheduleItem struct {
	rule  int // index into sceneScheduler.rules
	due   time.Time
	epoch uint64
	// reported is set, under the scheduler mutex, once the item's drop has
	// been logged (by Stop or by the worker), so it is logged only once.
	reported bool
}

// sceneQueue is one scene's queue and its worker's item in hand (taken from
// the queue, not yet at admission). Guarded by sceneScheduler.mu.
type sceneQueue struct {
	scene  *Scene
	rules  []int              // rule indices of this scene, in config order
	sched  []app.ScheduleRule // the same rules, for nextOccurrence
	items  []*scheduleItem
	inHand *scheduleItem
	wake   chan struct{} // buffered 1: items were queued
}

// scheduleDrop is the error admit returns when it refuses an occurrence.
type scheduleDrop struct {
	reason string
	// silent: the drop was already logged by Stop.
	silent bool
}

func (d *scheduleDrop) Error() string { return "scheduled activation dropped: " + d.reason }

// sceneScheduler runs a generation's schedule rules. Build it with
// newSceneScheduler, start it with Start, stop it with Stop.
type sceneScheduler struct {
	// Immutable after construction.
	rules  []sceneScheduleRule
	names  [][2]string // per rule: scene name, state name
	res    scheduleResolver
	logger *log.Logger
	order  []*sceneQueue // queues in first-rule order (deterministic logs)

	// now is the wall clock; afterFunc schedules f after d and returns a
	// cancel func. Injectable for tests, as in Scene.
	now       func() time.Time
	afterFunc func(d time.Duration, f func()) (cancel func())
	// hookTaken, when set (tests only), runs in the worker right after it
	// took an item from its queue, before the scene is called.
	hookTaken func(it *scheduleItem)
	// hookDone, when set (tests only), runs in the worker after an item's
	// outcome has been logged.
	hookDone func(it *scheduleItem)

	stopCh   chan struct{} // closed by Stop
	loopDone chan struct{} // closed when the loop has exited (or never ran)

	mu           sync.Mutex
	phase        schedulePhase
	loopStarted  bool
	mark         time.Time
	waiting      bool   // waiting for a plausible clock
	epoch        uint64 // bumped by every implausible or rewound sample
	epochReason  string // drop reason for an item of an older epoch
	rewindLogged bool   // the current short rewind has been logged
	queues       map[*Scene]*sceneQueue
	absentDate   civilDate // last local date checked for absent events
	absentDone   bool
	handed       int // occurrences handed to queues so far (diagnostics, tests)
}

// newSceneScheduler builds a scheduler for an immutable set of rules, in zone
// loc (nil: time.Local) at site (nil: clock rules only; validation requires a
// site for sun rules). The rules slice is copied. Ties between occurrences
// with the same due instant are broken by state index, then entry index, then
// position in rules.
func newSceneScheduler(rules []sceneScheduleRule, loc *time.Location, site *app.Location, logger *log.Logger) *sceneScheduler {
	s := &sceneScheduler{
		rules:  slices.Clone(rules),
		res:    newScheduleResolver(loc, site),
		logger: logger,
		now:    time.Now,
		afterFunc: func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		},
		stopCh:   make(chan struct{}),
		loopDone: make(chan struct{}),
		queues:   make(map[*Scene]*sceneQueue),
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
		q.sched = append(q.sched, r.rule)
	}
	return s
}

// Start makes the scheduler running and starts its loop and one worker per
// scheduled scene. inherited is the clock state returned by the previous
// generation's Stop (nil on process start). The first act is a clock sample
// through observeClock on that state; unless it was a rewind, mark becomes
// now. So nothing due before a start, a reload or a clock rewind is fired,
// and a generation that inherits "waiting" keeps waiting until the clock is
// plausible. Start returns once the scheduler is running (its status is
// meaningful); it is a no-op if called twice or after Stop. Cancelling ctx
// stops the scheduler like Stop. With no rules no goroutine is started.
func (s *sceneScheduler) Start(ctx context.Context, inherited *scheduleClockState) {
	if !s.begin(inherited) {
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
	go s.loop(ctx)
}

// begin performs the start's first clock sample and enters the running
// phase. It reports false if the scheduler was already started or stopped.
func (s *sceneScheduler) begin(inherited *scheduleClockState) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != schedulePhaseNotStarted {
		return false
	}
	if inherited != nil {
		s.mark, s.waiting = inherited.Mark, inherited.Waiting
	}
	now := s.now().Round(0)
	rewind := s.observeClockLocked(now)
	if !s.waiting && !rewind {
		s.mark = now
	}
	s.phase = schedulePhaseRunning
	if !s.waiting {
		s.logAbsentLocked(now)
	}
	s.logger.Info("scene scheduler started", "rules", len(s.rules), "mark", fmtScheduleTime(s.mark), "waiting_for_clock", s.waiting)
	return true
}

func (s *sceneScheduler) startWorkers() {
	for _, q := range s.order {
		go s.worker(q)
	}
}

// Stop stops the scheduler synchronously and returns its clock state for the
// next generation. Every occurrence not yet admitted (still queued, or taken
// by a worker that has not reached admission) is logged as dropped before Stop
// returns, without waiting for any worker; a worker that reaches admission
// later finds the scheduler stopped and logs nothing. An admission in
// progress holds the scheduler mutex until its scene has committed the
// selection, so Stop returns either before an admission (the occurrence is
// then dropped) or after the commit (the activation then runs on, like a
// manual one in progress, until Scene.Close). Stop is idempotent. Stopping a
// scheduler that never started returns the zero state.
func (s *sceneScheduler) Stop() scheduleClockState {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := scheduleClockState{Mark: s.mark, Waiting: s.waiting}
	if s.phase == schedulePhaseStopped {
		return st
	}
	s.phase = schedulePhaseStopped
	close(s.stopCh)
	if !s.loopStarted {
		close(s.loopDone)
	}
	for _, q := range s.order {
		if q.inHand != nil && !q.inHand.reported {
			q.inHand.reported = true
			s.logDrop(q.inHand, dropStillInHand)
		}
		for _, it := range q.items {
			if !it.reported {
				it.reported = true
				s.logDrop(it, dropStillQueued)
			}
		}
		q.items = nil
	}
	s.logger.Info("scene scheduler stopped", "mark", fmtScheduleTime(s.mark), "waiting_for_clock", s.waiting)
	return st
}

// Done is closed when the loop goroutine has exited (immediately after Stop
// when it never ran). The loop does no device I/O, so waiting for it after
// Stop is immediate. Workers are not joined.
func (s *sceneScheduler) Done() <-chan struct{} { return s.loopDone }

func (s *sceneScheduler) loop(ctx context.Context) {
	defer close(s.loopDone)
	wake := make(chan struct{}, 1)
	for {
		d := s.tick()
		cancel := s.afterFunc(d, func() {
			select {
			case wake <- struct{}{}:
			default:
			}
		})
		select {
		case <-ctx.Done():
			cancel()
			s.Stop()
			return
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
//  1. implausible (before 2026-01-01): enter the waiting state, bump epoch;
//  2. plausible while waiting: leave it, mark = now (fresh baseline);
//  3. below mark: a rewind; bump epoch; if mark - now > 25 h the earlier
//     clock was wrong: log at Warn and mark = now; otherwise log once and
//     wait until the clock passes mark again;
//  4. otherwise nothing.
//
// It reports whether the sample was a rewind (case 3).
func (s *sceneScheduler) observeClockLocked(now time.Time) (rewind bool) {
	switch {
	case now.Before(schedulePlausibleFrom):
		if !s.waiting {
			s.logger.Warn("scene schedules waiting for the clock: it reads before 2026-01-01", "now", fmtScheduleTime(now))
		}
		s.waiting = true
		s.bumpEpochLocked(dropClock)
	case s.waiting:
		s.waiting = false
		s.rewindLogged = false
		s.mark = now
		s.logger.Info("clock is plausible: scene schedules start from now, nothing earlier is fired", "now", fmtScheduleTime(now))
	case now.Before(s.mark):
		s.bumpEpochLocked(dropClockBack)
		if back := s.mark.Sub(now); back > scheduleRewindReset {
			s.logger.Warn("clock went back more than 25 h: taking the earlier clock as wrong, scene schedules continue from now", "now", fmtScheduleTime(now), "previous", fmtScheduleTime(s.mark))
			s.mark = now
			s.rewindLogged = false
		} else if !s.rewindLogged {
			s.rewindLogged = true
			s.logger.Info("clock went back: no scene schedule fires until it passes the point already reached", "now", fmtScheduleTime(now), "until", fmtScheduleTime(s.mark), "back", back)
		}
		return true
	default:
		s.rewindLogged = false
	}
	return false
}

func (s *sceneScheduler) bumpEpochLocked(reason string) {
	s.epoch++
	s.epochReason = reason
}

// tick is one wake of the loop. It returns how long to sleep.
func (s *sceneScheduler) tick() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tickLocked()
}

func (s *sceneScheduler) tickLocked() time.Duration {
	if s.phase != schedulePhaseRunning {
		return scheduleMaxSleep
	}
	now := s.now().Round(0)
	wasWaiting := s.waiting
	if s.observeClockLocked(now) || s.waiting {
		// Rewound (nothing is due until the clock passes mark again, or the
		// mark was just reset) or waiting for the clock.
		return scheduleMaxSleep
	}
	s.logAbsentLocked(now)
	if wasWaiting {
		// The fresh baseline was just set to now; scanning continues at the
		// next wake.
		return s.sleepLocked(now)
	}
	if now.After(s.mark) {
		s.scanLocked(now)
		s.mark = now
	}
	return s.sleepLocked(now)
}

// scanLocked hands every occurrence due in (mark, now] and not older than
// the grace to the scenes' queues, in due order (ties: state index, entry
// index, rule position). Only anchor dates that can produce such an instant
// are examined, however far the clock jumped.
func (s *sceneScheduler) scanLocked(now time.Time) {
	graceStart := now.Add(-scheduleGrace)
	skipped := s.mark.Before(graceStart)
	if skipped {
		s.logger.Warn("scene schedules: clock jumped, occurrences due in the skipped span are not fired", "from", fmtScheduleTime(s.mark), "to", fmtScheduleTime(graceStart), "now", fmtScheduleTime(now))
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
	slices.SortStableFunc(found, func(a, b *scheduleItem) int {
		if c := a.due.Compare(b.due); c != 0 {
			return c
		}
		ra, rb := s.rules[a.rule], s.rules[b.rule]
		if ra.state != rb.state {
			return ra.state - rb.state
		}
		if ra.entry != rb.entry {
			return ra.entry - rb.entry
		}
		return a.rule - b.rule
	})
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
		s.logDrop(old, dropOverflow)
	}
	q.items = append(q.items, it)
	s.handed++
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// sleepLocked returns the time to the next occurrence after now, at most
// scheduleMaxSleep.
func (s *sceneScheduler) sleepLocked(now time.Time) time.Duration {
	d := scheduleMaxSleep
	for _, r := range s.rules {
		for _, o := range s.res.occurrencesIn(r.rule, now, now.Add(scheduleMaxSleep)) {
			if w := o.at.Sub(now); w < d {
				d = w
			}
		}
	}
	return d
}

// logAbsentLocked logs, once per local date, every rule whose date filter
// selects that date but which has no occurrence on it (DST gap, no sun
// event).
func (s *sceneScheduler) logAbsentLocked(now time.Time) {
	today := dateOf(now, s.res.loc)
	if s.absentDone && today == s.absentDate {
		return
	}
	s.absentDate, s.absentDone = today, true
	for i, r := range s.rules {
		if _, ok, reason := s.res.occurrence(r.rule, today); !ok && reason != "" {
			s.logger.Info("scene schedule has no occurrence today", "scene", s.names[i][0], "state", s.names[i][1], "entry", s.entryLabel(i), "date", today.String(), "reason", reason)
		}
	}
}

// worker serves one scene's queue until the scheduler stops.
func (s *sceneScheduler) worker(q *sceneQueue) {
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
// reporting table in the plan).
func (s *sceneScheduler) run(q *sceneQueue, it *scheduleItem) {
	r := s.rules[it.rule]
	selected := false
	_, err := r.scene.ActivateScheduled(r.state, r.rule.OnlyFromOff,
		func() (func(), error) { return s.admit(q, it) },
		func(int) {
			selected = true
			s.logger.Info("scheduled scene state selected", s.fields(it)...)
		})
	var drop *scheduleDrop
	switch {
	case selected:
		if err != nil {
			s.logger.Warn("scheduled scene activation returned an error", append(s.fields(it), "err", err)...)
		}
	case errors.As(err, &drop):
		if !drop.silent {
			s.logDrop(it, drop.reason)
		}
	case errors.Is(err, errSceneNotFromOff):
		s.logger.Info("scheduled scene state skipped: scene not at state 0 (OnlyFromOff)", s.fields(it)...)
	case errors.Is(err, ErrSceneClosed):
		// Refused before admission: the item is still in hand.
		s.mu.Lock()
		if q.inHand == it {
			q.inHand = nil
		}
		silent := it.reported
		it.reported = true
		s.mu.Unlock()
		if !silent {
			s.logDrop(it, dropSceneClosed)
		}
	default:
		s.logger.Warn("scheduled scene state dropped", append(s.fields(it), "reason", dropInvalidState, "err", err)...)
	}
}

// admit is called by Scene.ActivateScheduled inside sc.mu. It decides, once,
// whether the occurrence is still to be carried out: the scheduler is
// running (checked first, before the clock sample), not waiting for the
// clock, the occurrence's epoch is current, and 0 <= now - due <= 5 min,
// with now sampled here and passed through observeClockLocked. When it
// admits it returns with s.mu still held and a release func the scene calls
// after committing the selection.
func (s *sceneScheduler) admit(q *sceneQueue, it *scheduleItem) (func(), error) {
	s.mu.Lock()
	if q.inHand == it {
		q.inHand = nil
	}
	if s.phase != schedulePhaseRunning {
		silent := it.reported
		it.reported = true
		s.mu.Unlock()
		return nil, &scheduleDrop{reason: dropStopped, silent: silent}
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
	if reason != "" {
		it.reported = true
		s.mu.Unlock()
		return nil, &scheduleDrop{reason: reason}
	}
	return s.mu.Unlock, nil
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
// OnlyFromOff entries are reported (it is the next attempt). A nil scheduler
// or a scene without rules reports no attempt.
func (s *sceneScheduler) Next(sc *Scene) sceneNextAttempt {
	if s == nil {
		return sceneNextAttempt{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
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
		next := s.nextAfterLocked(q, s.mark)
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
		if best == nil || it.due.Before(best.due) {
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
	return s.nextAfterLocked(q, after)
}

// nextAfterLocked returns the scene's earliest occurrence strictly after
// `after`.
func (s *sceneScheduler) nextAfterLocked(q *sceneQueue, after time.Time) sceneNextAttempt {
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
	q := s.queues[sc] // immutable after construction except items/inHand
	if q == nil {
		return sceneNextAttempt{}
	}
	at, i, ok := s.res.nextOccurrence(q.sched, after)
	if !ok {
		return sceneNextAttempt{}
	}
	r := s.rules[q.rules[i]]
	return sceneNextAttempt{At: at, StateIndex: r.state, Entry: r.entry}
}

// Resolver returns the scheduler's resolver (its zone and the active
// location), for the schedule preview: resolver.forecast(rule, now, 3).
func (s *sceneScheduler) Resolver() scheduleResolver { return s.res }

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

func (s *sceneScheduler) logDrop(it *scheduleItem, reason string) {
	s.logger.Warn("scheduled scene state dropped", append(s.fields(it), "reason", reason)...)
}

func fmtScheduleTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
