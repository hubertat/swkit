package swkit

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/app"
)

// Scheduler tests for CHG-002 step 6. Names carry the acceptance criterion
// and case letter (AC7a … AC7r, AC8, AC9, AC10, AC11, AC12, AC17). The
// clock is fake; the loop is driven by calling tick directly (except in the
// loop test). Real time is used only to wait for worker goroutines, never to
// decide an outcome.

// schedClock is a settable fake wall clock.
type schedClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *schedClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *schedClock) set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

// logCapture is a goroutine-safe log sink.
type logCapture struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logCapture) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logCapture) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Split(strings.TrimSpace(l.buf.String()), "\n")
}

// matching returns the lines containing every substring.
func (l *logCapture) matching(subs ...string) []string {
	var out []string
	for _, line := range l.lines() {
		ok := true
		for _, s := range subs {
			if !strings.Contains(line, s) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, line)
		}
	}
	return out
}

func (l *logCapture) count(subs ...string) int { return len(l.matching(subs...)) }

func (l *logCapture) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *logCapture) logger() *log.Logger {
	return log.NewWithOptions(l, log.Options{Level: log.DebugLevel, Formatter: log.LogfmtFormatter})
}

// Log line selectors (logfmt).
const (
	lnSelected = `msg="scheduled scene state selected"`
	lnError    = `msg="scheduled scene activation returned an error"`
	lnSkipped  = `msg="scheduled scene state skipped`
	lnDropped  = `msg="scheduled scene state dropped"`
	lnSkipSpan = `msg="scene schedules: clock jumped`
	lnAbsent   = `msg="scene schedule has no occurrence today"`
	lnRewind   = `msg="clock went back: no scene schedule fires`
	lnRewind25 = `msg="clock went back more than 25 h`
)

func reason(r string) string {
	if strings.ContainsAny(r, " ()") {
		return fmt.Sprintf("reason=%q", r)
	}
	return "reason=" + r
}

// day0 is the default test date; ts parses "15:04" or "15:04:05" on it, or
// a full "2006-01-02 15:04[:05]" in UTC.
var day0 = time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)

func ts(s string) time.Time {
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04", "15:04:05", "15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			if t.Year() == 0 {
				return day0.Add(time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second)
			}
			return t
		}
	}
	panic("bad time " + s)
}

// schedHarness drives one scheduler with a fake clock and a captured log.
type schedHarness struct {
	t    *testing.T
	clk  *schedClock
	logs *logCapture
	s    *sceneScheduler

	mu        sync.Mutex
	done      int
	gate      func(it *scheduleItem) bool // true: pause this take
	taken     chan *scheduleItem
	releaseCh chan struct{}
}

type harnessOpt struct {
	loc  *time.Location
	site *app.Location
	clk  *schedClock
	logs *logCapture
}

func newSchedHarness(t *testing.T, start time.Time, opt harnessOpt, rules ...sceneScheduleRule) *schedHarness {
	t.Helper()
	if opt.loc == nil {
		opt.loc = time.UTC
	}
	if opt.clk == nil {
		opt.clk = &schedClock{}
	}
	if opt.logs == nil {
		opt.logs = &logCapture{}
	}
	opt.clk.set(start)
	h := &schedHarness{t: t, clk: opt.clk, logs: opt.logs, taken: make(chan *scheduleItem, 64), releaseCh: make(chan struct{})}
	h.s = newSceneScheduler(rules, opt.loc, opt.site, opt.logs.logger())
	h.s.now = opt.clk.now
	h.s.hookTaken = func(it *scheduleItem) {
		h.mu.Lock()
		g := h.gate
		h.mu.Unlock()
		if g != nil && g(it) {
			h.taken <- it
			<-h.releaseCh
		}
	}
	h.s.hookDone = func(*scheduleItem) {
		h.mu.Lock()
		h.done++
		h.mu.Unlock()
	}
	t.Cleanup(func() {
		h.s.Stop()
		select {
		case <-h.releaseCh:
		default:
			close(h.releaseCh)
		}
	})
	return h
}

// begin starts the scheduler without its loop goroutine; tests call tick.
func (h *schedHarness) begin(inherited *scheduleClockState) {
	if !h.s.begin(inherited) {
		h.t.Fatal("begin failed")
	}
	h.s.startWorkers()
}

// pauseTakes makes the worker pause after taking items for which pause
// returns true; awaitTaken returns such an item, release lets one go.
func (h *schedHarness) pauseTakes(pause func(it *scheduleItem) bool) {
	h.mu.Lock()
	h.gate = pause
	h.mu.Unlock()
}

func pauseAll(*scheduleItem) bool { return true }

func (h *schedHarness) awaitTaken() *scheduleItem {
	h.t.Helper()
	select {
	case it := <-h.taken:
		return it
	case <-time.After(5 * time.Second):
		h.t.Fatal("worker never took an item")
		return nil
	}
}

func (h *schedHarness) release() { h.releaseCh <- struct{}{} }

func (h *schedHarness) tickAt(s string) time.Duration {
	h.clk.set(ts(s))
	return h.s.tick()
}

func (h *schedHarness) waitDone(n int) {
	h.t.Helper()
	waitUntil(h.t, fmt.Sprintf("%d processed occurrences", n), func() bool {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.done >= n
	})
}

func (h *schedHarness) doneCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.done
}

func (h *schedHarness) handed() int {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return h.s.handed
}

func (h *schedHarness) clockState() scheduleClockState {
	h.s.mu.Lock()
	defer h.s.mu.Unlock()
	return scheduleClockState{h.s.mark, h.s.waiting}
}

// expect checks the number of log lines matching subs.
func (h *schedHarness) expect(n int, subs ...string) {
	h.t.Helper()
	if got := h.logs.count(subs...); got != n {
		h.t.Errorf("%d log lines matching %q, want %d; log:\n%s", got, subs, n, h.logs)
	}
}

// newSchedScene builds a scene on device dev with states "Off" (off), "On"
// (on) and "Two" (brightness:20), or the given states.
func newSchedScene(t *testing.T, name string, devs []Controllable, states ...SceneStateConfig) *Scene {
	t.Helper()
	if len(states) == 0 {
		d := devs[0].Name()
		states = []SceneStateConfig{
			{Name: "Off", Actions: []string{"off:" + d}},
			{Name: "On", Actions: []string{"on:" + d}},
			{Name: "Two", Actions: []string{"brightness:20:" + d}},
		}
	}
	var names []string
	for _, d := range devs {
		names = append(names, d.Name())
	}
	sc, err := NewScene(SceneConfig{Name: name, Devices: names, States: states}, resolverFrom(devs...), log.New(nil))
	if err != nil {
		t.Fatalf("NewScene: %v", err)
	}
	return sc
}

func srule(t *testing.T, sc *Scene, state, entry int, e app.ScheduleEntry) sceneScheduleRule {
	t.Helper()
	return newSceneScheduleRule(sc, state, entry, mustRule(t, e))
}

func at(s string) app.ScheduleEntry { return app.ScheduleEntry{At: s} }

// ---------------------------------------------------------------- AC7

func TestSchedulerAC7a_OnTimeAttemptedOnce(t *testing.T) {
	dev := newRecordingDevice("A")
	sc := newSchedScene(t, "P", []Controllable{dev})
	h := newSchedHarness(t, ts("07:59:50"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
	h.begin(nil)
	if d := h.tickAt("07:59:50"); d != 10*time.Second {
		t.Errorf("sleep = %v, want 10s (time to the occurrence)", d)
	}
	if d := h.tickAt("07:59:00"); d != scheduleMaxSleep {
		t.Errorf("sleep while rewound = %v, want %v", d, scheduleMaxSleep)
	}
	h.tickAt("08:00:00")
	h.waitDone(1)
	h.tickAt("08:00:15")
	h.tickAt("08:01")
	if h.handed() != 1 {
		t.Errorf("handed %d occurrences, want 1", h.handed())
	}
	h.expect(1, lnSelected, "scene=P", "state=On", `entry="#1 08:00"`, "due=2026-11-30T08:00:00Z")
	if _, calls := dev.state(); fmt.Sprint(calls) != "[on]" {
		t.Errorf("device calls %v, want [on]", calls)
	}
	if sc.CurrentState() != 1 {
		t.Errorf("CurrentState = %d, want 1", sc.CurrentState())
	}
}

func TestSchedulerAC7b_GraceAtSelection(t *testing.T) {
	cases := []struct {
		second   string
		attempts bool
	}{
		{"08:02", true},
		{"08:05:00", true},
		{"08:05:01", false},
	}
	for _, c := range cases {
		t.Run(c.second, func(t *testing.T) {
			dev := newRecordingDevice("A")
			sc := newSchedScene(t, "P", []Controllable{dev})
			h := newSchedHarness(t, ts("07:50"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
			h.begin(nil)
			h.tickAt(c.second)
			if c.attempts {
				h.waitDone(1)
				h.expect(1, lnSelected)
			} else {
				if h.handed() != 0 {
					t.Errorf("an occurrence 5m01s old was handed over")
				}
				h.expect(0, lnSelected)
			}
			h.expect(1, lnSkipSpan, "from=2026-11-30T07:50:00Z")
		})
	}
}

func TestSchedulerAC7c_NothingDueEarlierIsFired(t *testing.T) {
	t.Run("process start", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("08:00:30"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin(nil)
		h.tickAt("08:00:45")
		h.tickAt("08:01")
		if h.handed() != 0 {
			t.Error("an occurrence due before the start was handed over")
		}
	})
	t.Run("reload", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		clk := &schedClock{}
		r := srule(t, sc, 1, 0, at("08:00"))
		old := newSchedHarness(t, ts("07:59"), harnessOpt{clk: clk}, r)
		old.begin(nil)
		old.tickAt("07:59:59")
		st := old.s.Stop()
		if !st.Mark.Equal(ts("07:59:59")) || st.Waiting {
			t.Fatalf("handed-over state %+v", st)
		}
		clk.set(ts("08:00:30"))
		nu := newSchedHarness(t, ts("08:00:30"), harnessOpt{clk: clk}, r)
		nu.begin(&st)
		nu.tickAt("08:00:45")
		nu.tickAt("08:02")
		if old.handed()+nu.handed() != 0 {
			t.Error("an occurrence due before the reload was handed over")
		}
	})
	t.Run("clock becomes plausible", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("2025-06-01 08:00"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin(nil)
		if s := h.s.Status(); s != ScheduleStatusWaitingForClock {
			t.Fatalf("status %q", s)
		}
		h.tickAt("08:00:30")
		h.tickAt("08:00:45")
		h.tickAt("08:01")
		if h.handed() != 0 {
			t.Error("an occurrence due before the clock became plausible was handed over")
		}
		if s := h.s.Status(); s != "" {
			t.Errorf("status %q, want empty", s)
		}
	})
}

func TestSchedulerAC7d_YearJumpScansOnlyGraceWindow(t *testing.T) {
	dev := newRecordingDevice("A")
	sc := newSchedScene(t, "P", []Controllable{dev})
	h := newSchedHarness(t, ts("10:00"), harnessOpt{},
		srule(t, sc, 1, 0, at("08:00")),
		srule(t, sc, 2, 0, at("10:00")))
	h.begin(nil)
	h.tickAt("2027-11-30 10:03")
	h.waitDone(1)
	if h.handed() != 1 {
		t.Errorf("handed %d, want 1 (only the 5-minute window)", h.handed())
	}
	h.expect(1, lnSelected, "state=Two", "due=2027-11-30T10:00:00Z")
	h.expect(1, lnSkipSpan)
}

// rewindScenario runs AC7(e) from mark Dec 1 00:10 on h: the clock goes back
// 20 h; nothing fires until it passes the mark; 00:12 fires afterwards.
func rewindScenario(t *testing.T, h *schedHarness, handedBefore int) {
	t.Helper()
	h.tickAt("2026-11-30 04:10")
	if s := h.s.Status(); s != ScheduleStatusClockWentBack {
		t.Errorf("status %q, want %q", s, ScheduleStatusClockWentBack)
	}
	for _, s := range []string{"2026-11-30 22:00", "2026-11-30 22:01", "2026-11-30 23:00", "2026-11-30 23:30", "2026-11-30 23:31", "2026-12-01 00:05", "2026-12-01 00:10"} {
		h.tickAt(s)
	}
	if got := h.handed(); got != handedBefore {
		t.Errorf("handed %d occurrences in the re-lived span", got-handedBefore)
	}
	h.tickAt("2026-12-01 00:12")
	if got := h.handed(); got != handedBefore+1 {
		t.Errorf("after passing the mark handed %d, want 1", got-handedBefore)
	}
	h.expect(1, lnRewind)
}

func rewindRules(t *testing.T, sc *Scene) []sceneScheduleRule {
	return []sceneScheduleRule{
		srule(t, sc, 1, 0, at("22:00")),
		srule(t, sc, 1, 1, at("23:00")),
		srule(t, sc, 1, 2, at("23:30")),
		srule(t, sc, 1, 3, at("00:12")),
	}
}

// rewindPrefix brings h from Nov 30 21:00 to mark Dec 1 00:10 with 22:00
// and 23:00 attempted and 23:30 dropped as too late at admission.
func rewindPrefix(t *testing.T, h *schedHarness) {
	t.Helper()
	h.begin(nil)
	h.tickAt("22:00")
	h.waitDone(1)
	h.tickAt("23:00")
	h.waitDone(2)
	h.pauseTakes(pauseAll)
	h.tickAt("23:31")
	h.awaitTaken()
	h.clk.set(ts("23:40"))
	h.pauseTakes(nil)
	h.release()
	h.waitDone(3)
	h.tickAt("2026-12-01 00:10")
	h.expect(2, lnSelected)
	h.expect(1, lnDropped, reason(dropTooLate), `entry="#3 23:30"`)
}

func TestSchedulerAC7e_RewindTwentyHours(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("21:00"), harnessOpt{}, rewindRules(t, sc)...)
	rewindPrefix(t, h)
	rewindScenario(t, h, 3)
	h.waitDone(4)
	h.expect(3, lnSelected)
	h.expect(1, lnSelected, "due=2026-12-01T00:12:00Z")
}

func TestSchedulerAC7f_RewindAfterUnchangedReload(t *testing.T) {
	t.Run("reload then rewind", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		clk := &schedClock{}
		rules := rewindRules(t, sc)
		old := newSchedHarness(t, ts("21:00"), harnessOpt{clk: clk}, rules...)
		rewindPrefix(t, old)
		st := old.s.Stop()
		nu := newSchedHarness(t, ts("2026-12-01 00:10"), harnessOpt{clk: clk}, rules...)
		nu.begin(&st)
		rewindScenario(t, nu, 0)
		nu.waitDone(1)
		nu.expect(1, lnSelected, "due=2026-12-01T00:12:00Z")
	})
	t.Run("reload during rewind", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		clk := &schedClock{}
		rules := rewindRules(t, sc)
		old := newSchedHarness(t, ts("21:00"), harnessOpt{clk: clk}, rules...)
		rewindPrefix(t, old)
		st := old.s.Stop()
		nu := newSchedHarness(t, ts("2026-11-30 04:10"), harnessOpt{clk: clk}, rules...)
		nu.begin(&st) // its first sample is a rewind: the mark is kept
		if cs := nu.clockState(); !cs.Mark.Equal(ts("2026-12-01 00:10")) {
			t.Fatalf("mark %v after a rewound start, want the inherited mark", cs.Mark)
		}
		rewindScenario(t, nu, 0)
	})
}

func TestSchedulerAC7g_LongRewindResetsMark(t *testing.T) {
	t.Run("two days back", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("2026-12-01 08:00"), harnessOpt{}, srule(t, sc, 1, 0, at("08:05")))
		h.begin(nil)
		h.tickAt("2026-11-29 08:00")
		h.expect(1, lnRewind25, "level=warn")
		if cs := h.clockState(); !cs.Mark.Equal(ts("2026-11-29 08:00")) {
			t.Errorf("mark = %v, want reset to now", cs.Mark)
		}
		if s := h.s.Status(); s != "" {
			t.Errorf("status %q after reset, want empty", s)
		}
		h.tickAt("2026-11-29 08:05")
		h.waitDone(1)
		h.expect(1, lnSelected, "due=2026-11-29T08:05:00Z")
	})
	t.Run("equal samples change nothing", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:58"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin(nil)
		h.pauseTakes(pauseAll)
		h.tickAt("08:02")
		h.awaitTaken()
		before := h.clockState()
		h.s.mu.Lock()
		epoch := h.s.epoch
		h.s.mu.Unlock()
		h.tickAt("08:02")
		h.s.mu.Lock()
		if h.s.epoch != epoch || h.s.mark != before.Mark {
			t.Error("an equal sample changed the clock state")
		}
		h.s.mu.Unlock()
		h.pauseTakes(nil)
		h.release()
		h.waitDone(1)
		h.expect(1, lnSelected)
	})
}

func TestSchedulerAC7h_DueOrderAndTies(t *testing.T) {
	t.Run("same due instant runs in config order", func(t *testing.T) {
		dev := newRecordingDevice("A")
		sc := newSchedScene(t, "P", []Controllable{dev},
			SceneStateConfig{Name: "Off", Actions: []string{"off:A"}},
			SceneStateConfig{Name: "One", Actions: []string{"brightness:10:A"}},
			SceneStateConfig{Name: "Two", Actions: []string{"brightness:20:A"}})
		// Rules listed in reverse: the tie is broken by state index.
		h := newSchedHarness(t, ts("07:59"), harnessOpt{},
			srule(t, sc, 2, 0, at("08:00")),
			srule(t, sc, 1, 0, at("08:00")))
		h.begin(nil)
		h.tickAt("08:00")
		h.waitDone(2)
		if _, calls := dev.state(); fmt.Sprint(calls) != "[brightness:10 brightness:20]" {
			t.Errorf("calls %v, want state One then Two", calls)
		}
		if sc.CurrentState() != 2 {
			t.Errorf("CurrentState %d, want 2", sc.CurrentState())
		}
	})
	t.Run("late unconditional then OnlyFromOff", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:50"), harnessOpt{},
			srule(t, sc, 2, 0, app.ScheduleEntry{At: "08:00", OnlyFromOff: true}),
			srule(t, sc, 1, 0, at("07:58")))
		h.begin(nil)
		h.tickAt("08:02")
		h.waitDone(2)
		lines := h.logs.matching("due=2026-11-30T")
		if len(lines) != 2 || !strings.Contains(lines[0], lnSelected) || !strings.Contains(lines[0], "07:58") || !strings.Contains(lines[1], lnSkipped) {
			t.Errorf("want 07:58 selected then 08:00 skipped; log:\n%s", h.logs)
		}
		if sc.CurrentState() != 1 {
			t.Errorf("CurrentState %d, want 1", sc.CurrentState())
		}
	})
	t.Run("late OnlyFromOff then unconditional", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:50"), harnessOpt{},
			srule(t, sc, 2, 0, app.ScheduleEntry{At: "07:58", OnlyFromOff: true}),
			srule(t, sc, 1, 0, at("08:00")))
		h.begin(nil)
		h.tickAt("08:02")
		h.waitDone(2)
		h.expect(2, lnSelected)
		if sc.CurrentState() != 1 {
			t.Errorf("CurrentState %d, want 1 (Two from off, then On)", sc.CurrentState())
		}
	})
}

func TestSchedulerAC7i_DuplicatesAndSameNamedStates(t *testing.T) {
	errs := app.ValidateSchedules([]app.ScheduleScene{{Name: "P", States: []app.ScheduleState{
		{Name: "On", Schedules: []app.ScheduleEntry{at("08:00"), at("08:00")}},
	}}}, nil)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "same time and days") {
		t.Errorf("identical entries in one state: %v", errs)
	}

	dev := newRecordingDevice("A")
	sc := newSchedScene(t, "P", []Controllable{dev},
		SceneStateConfig{Name: "Off", Actions: []string{"off:A"}},
		SceneStateConfig{Name: "On", Actions: []string{"brightness:10:A"}},
		SceneStateConfig{Name: "On", Actions: []string{"brightness:20:A"}})
	h := newSchedHarness(t, ts("07:59"), harnessOpt{},
		srule(t, sc, 1, 0, at("08:00")),
		srule(t, sc, 2, 0, at("08:00")))
	h.begin(nil)
	h.tickAt("08:00")
	h.waitDone(2)
	h.expect(2, lnSelected, "state=On")
	if _, calls := dev.state(); len(calls) != 2 {
		t.Errorf("calls %v, want both states applied", calls)
	}
}

func TestSchedulerAC7j_AbsentEventLoggedOncePerDate(t *testing.T) {
	t.Run("dst gap", func(t *testing.T) {
		waw := mustZone(t, "Europe/Warsaw")
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, time.Date(2026, 3, 29, 0, 30, 0, 0, waw), harnessOpt{loc: waw}, srule(t, sc, 1, 0, at("02:30")))
		h.begin(nil)
		for _, hh := range []int{1, 3, 4, 23} {
			h.clk.set(time.Date(2026, 3, 29, hh, 0, 0, 0, waw))
			h.s.tick()
		}
		h.expect(1, lnAbsent, "scene=P", "state=On", `entry="#1 02:30"`, "date=2026-03-29", `reason="dst gap"`)
		h.clk.set(time.Date(2026, 3, 30, 0, 1, 0, 0, waw))
		h.s.tick()
		h.expect(1, lnAbsent)
	})
	t.Run("no sunset", func(t *testing.T) {
		osl := mustZone(t, "Europe/Oslo")
		tromso := &app.Location{Latitude: ptr(69.6496), Longitude: ptr(18.956)}
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, time.Date(2026, 6, 21, 10, 0, 0, 0, osl), harnessOpt{loc: osl, site: tromso}, srule(t, sc, 1, 0, at("sunset")))
		h.begin(nil)
		for _, hh := range []int{12, 18, 23} {
			h.clk.set(time.Date(2026, 6, 21, hh, 0, 0, 0, osl))
			h.s.tick()
		}
		h.expect(1, lnAbsent, "date=2026-06-21", `reason="no sunset on that date"`)
	})
}

// AC7(k): an occurrence queued behind a blocked activation, and one already
// taken by the worker, are dropped once the clock went back (or became
// implausible) after they were found.
func TestSchedulerAC7k_EpochDropsQueuedAndTakenWork(t *testing.T) {
	for _, mode := range []struct {
		name   string
		jump   string
		reason string
	}{
		{"rewind", "07:59", dropClockBack},
		{"implausible", "2025-06-01 07:59", dropClock},
	} {
		t.Run(mode.name+"/queued behind blocked activation", func(t *testing.T) {
			dev := newRecordingDevice("A")
			sc := newSchedScene(t, "P", []Controllable{dev})
			h := newSchedHarness(t, ts("07:58:30"), harnessOpt{},
				srule(t, sc, 1, 0, at("07:59")),
				srule(t, sc, 2, 0, at("08:00")))
			h.begin(nil)
			dev.mu.Lock()
			dev.blockOn = "on"
			dev.mu.Unlock()
			h.tickAt("07:59")
			<-dev.entered
			h.tickAt("08:00") // queued behind the blocked activation
			h.tickAt("08:02")
			h.tickAt(mode.jump)
			h.clk.set(ts("08:01"))
			close(dev.release)
			h.waitDone(2)
			h.expect(1, lnSelected, "due=2026-11-30T07:59:00Z")
			h.expect(1, lnDropped, "due=2026-11-30T08:00:00Z", reason(mode.reason))
			if _, calls := dev.state(); fmt.Sprint(calls) != "[on]" {
				t.Errorf("calls %v, want [on]", calls)
			}
		})
		t.Run(mode.name+"/taken not selected", func(t *testing.T) {
			sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
			h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
			h.begin(nil)
			h.pauseTakes(pauseAll)
			h.tickAt("08:00")
			h.awaitTaken()
			h.tickAt("08:02")
			h.tickAt(mode.jump)
			h.clk.set(ts("08:01"))
			h.release()
			h.waitDone(1)
			h.expect(1, lnDropped, reason(mode.reason))
			h.expect(0, lnSelected)
			if sc.CurrentState() != 0 {
				t.Error("a dropped occurrence selected its state")
			}
		})
	}
}

func TestSchedulerAC7l_WorkerSeesRewindBeforeLoop(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:58"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
	h.begin(nil)
	h.pauseTakes(pauseAll)
	h.tickAt("08:02")
	h.awaitTaken()
	h.clk.set(ts("08:01"))
	h.release()
	h.waitDone(1)
	h.expect(1, lnDropped, reason(dropClockBack))
	if s := h.s.Status(); s != ScheduleStatusClockWentBack {
		t.Errorf("status %q", s)
	}
	if sc.CurrentState() != 0 {
		t.Error("dropped occurrence selected")
	}
}

func TestSchedulerAC7m_WorkerRecordedRewindAndNormalAdvance(t *testing.T) {
	t.Run("old epoch after the clock returned to the mark", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:58"), harnessOpt{},
			srule(t, sc, 1, 0, at("08:00")),
			srule(t, sc, 2, 0, at("08:00")))
		h.begin(nil)
		h.pauseTakes(pauseAll)
		h.tickAt("08:02")
		h.awaitTaken()
		h.clk.set(ts("08:01"))
		h.release()
		h.awaitTaken()
		h.clk.set(ts("08:02"))
		h.release()
		h.waitDone(2)
		h.expect(2, lnDropped, reason(dropClockBack))
		h.expect(0, lnSelected)
	})
	t.Run("mark advances while worker is between dequeue and admission", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin(nil)
		h.pauseTakes(pauseAll)
		h.tickAt("08:00")
		h.awaitTaken()
		h.tickAt("08:00:15")
		h.release()
		h.waitDone(1)
		h.expect(1, lnSelected)
	})
}

func TestSchedulerAC7n_WorkerSeesImplausibleClockThenRecovery(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:58"), harnessOpt{},
		srule(t, sc, 1, 0, at("08:00")),
		srule(t, sc, 2, 0, at("08:03")),
		srule(t, sc, 1, 1, at("08:06")))
	h.begin(nil)
	h.pauseTakes(pauseAll)
	h.tickAt("08:02")
	h.awaitTaken()
	h.pauseTakes(nil)
	h.clk.set(ts("2025-06-01 08:02"))
	h.release()
	h.waitDone(1)
	h.expect(1, lnDropped, reason(dropClock))
	if cs := h.clockState(); !cs.Waiting {
		t.Fatal("the worker's implausible sample did not enter the waiting state")
	}
	h.tickAt("08:04")
	if cs := h.clockState(); cs.Waiting || !cs.Mark.Equal(ts("08:04")) {
		t.Errorf("after recovery state %+v, want mark 08:04 not waiting", cs)
	}
	if h.handed() != 1 {
		t.Error("the 08:03 rule was handed over after recovery")
	}
	h.tickAt("08:06")
	h.waitDone(2)
	h.expect(1, lnSelected, "due=2026-11-30T08:06:00Z")
	h.expect(0, lnSelected, "08:03")
}

func TestSchedulerAC7o_ReloadInheritsWaiting(t *testing.T) {
	t.Run("clock recovered below the old mark", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		clk := &schedClock{}
		rules := []sceneScheduleRule{srule(t, sc, 1, 0, at("08:00")), srule(t, sc, 2, 0, at("07:58"))}
		old := newSchedHarness(t, ts("08:01"), harnessOpt{clk: clk}, rules...)
		old.begin(nil)
		old.tickAt("08:02")
		old.tickAt("2025-06-01 08:02")
		clk.set(ts("07:59"))
		st := old.s.Stop()
		if !st.Waiting || !st.Mark.Equal(ts("08:02")) {
			t.Fatalf("handed-over state %+v", st)
		}
		nu := newSchedHarness(t, ts("07:59"), harnessOpt{clk: clk}, rules...)
		nu.begin(&st)
		if s := nu.s.Status(); s != "" {
			t.Errorf("status %q, want empty", s)
		}
		nu.tickAt("08:00")
		nu.waitDone(1)
		nu.expect(1, lnSelected, "due=2026-11-30T08:00:00Z")
		nu.expect(0, lnSelected, "07:58")
	})
	t.Run("clock still implausible at the reload", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		clk := &schedClock{}
		r := srule(t, sc, 1, 0, at("08:00"))
		old := newSchedHarness(t, ts("08:01"), harnessOpt{clk: clk}, r)
		old.begin(nil)
		old.tickAt("2025-06-01 08:02")
		st := old.s.Stop()
		nu := newSchedHarness(t, ts("2025-06-01 08:03"), harnessOpt{clk: clk}, r)
		nu.begin(&st)
		if s := nu.s.Status(); s != ScheduleStatusWaitingForClock {
			t.Errorf("status %q, want waiting", s)
		}
		if n := nu.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusWaitingForClock {
			t.Errorf("Next = %+v", n)
		}
	})
}

func TestSchedulerAC7p_StopDropsTakenItem(t *testing.T) {
	dev := newRecordingDevice("A")
	sc := newSchedScene(t, "P", []Controllable{dev})
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
	h.begin(nil)
	h.pauseTakes(pauseAll)
	h.tickAt("08:00")
	h.awaitTaken()
	st := h.s.Stop() // Scene.Close is held back
	h.expect(1, lnDropped, reason(dropStillInHand), "level=warn")
	h.clk.set(ts("2025-06-01 08:00")) // a late sample would change the clock state
	h.release()
	h.waitDone(1)
	if cs := h.clockState(); cs != st {
		t.Errorf("clock state changed after Stop: %+v -> %+v", st, cs)
	}
	if sc.CurrentState() != 0 {
		t.Error("a state was published after Stop")
	}
	if _, calls := dev.state(); len(calls) != 0 {
		t.Errorf("device written after Stop: %v", calls)
	}
	h.expect(1, lnDropped) // logged once, by Stop
	h.expect(0, lnSelected)
}

func TestSchedulerAC7q_OneTimeEntryLateWithinGrace(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:50"), harnessOpt{}, srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", Date: "2026-11-30"}))
	h.begin(nil)
	h.tickAt("08:02")
	h.waitDone(1)
	h.expect(1, lnSelected, `entry="#1 08:00 on 2026-11-30"`)
}

func TestSchedulerAC7r_StopWaitsForAdmittedCommit(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	admitted := make(chan struct{})
	proceed := make(chan struct{})
	sc.hookAdmitted = func() {
		close(admitted)
		<-proceed
	}
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
	h.begin(nil)
	h.tickAt("08:00")
	<-admitted
	stopped := make(chan scheduleClockState)
	go func() { stopped <- h.s.Stop() }()
	select {
	case <-stopped:
		t.Fatal("Stop returned between admission and commit")
	case <-time.After(50 * time.Millisecond):
	}
	close(proceed)
	<-stopped
	if sc.CurrentState() != 1 {
		t.Error("the admitted activation was not committed")
	}
	h.waitDone(1)
	h.expect(1, lnSelected)
	h.expect(0, lnDropped)
}

// ---------------------------------------------------------------- AC8

func TestSchedulerAC8_ManualToggleBeforeLateOnlyFromOff(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:58"), harnessOpt{}, srule(t, sc, 2, 0, app.ScheduleEntry{At: "08:00", OnlyFromOff: true}))
	h.begin(nil)
	h.pauseTakes(pauseAll)
	h.tickAt("08:02")
	h.awaitTaken()
	sc.Toggle() // manual, between the due time and the late activation
	h.release()
	h.waitDone(1)
	h.expect(1, lnSkipped, "level=info")
	if sc.CurrentState() != 1 {
		t.Errorf("CurrentState %d, want 1 (the manual toggle)", sc.CurrentState())
	}
}

func TestSchedulerAC8_SelectedBehindBlockedManualWorkAppliesLate(t *testing.T) {
	dev := newRecordingDevice("A")
	sc := newSchedScene(t, "P", []Controllable{dev})
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 2, 0, at("08:00")))
	h.begin(nil)
	dev.mu.Lock()
	dev.blockOn = "on"
	dev.mu.Unlock()
	manual := make(chan struct{})
	go func() { sc.Activate(1); close(manual) }()
	<-dev.entered
	h.tickAt("08:00")
	waitUntil(t, "selected line", func() bool { return h.logs.count(lnSelected) == 1 })
	if sc.CurrentState() != 2 {
		t.Errorf("CurrentState %d, want 2 (selected while the manual work blocks)", sc.CurrentState())
	}
	h.clk.set(ts("08:30"))
	close(dev.release)
	<-manual
	h.waitDone(1)
	if _, calls := dev.state(); fmt.Sprint(calls) != "[on brightness:20]" {
		t.Errorf("calls %v, want the scheduled step applied after the manual one", calls)
	}
}

func TestSchedulerAC8_EligibilityTooLateAtSelection(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	before := snapScene(sc)
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
	h.begin(nil)
	h.pauseTakes(pauseAll)
	h.tickAt("08:00")
	h.awaitTaken()
	h.tickAt("08:05:01")
	h.release()
	h.waitDone(1)
	h.expect(1, lnDropped, reason(dropTooLate))
	if after := snapScene(sc); after != before {
		t.Errorf("a late drop changed the scene: %+v -> %+v", before, after)
	}
}

// ---------------------------------------------------------------- AC9

func TestSchedulerAC9a_TeardownWithBlockedDevice(t *testing.T) {
	a := newRecordingDevice("A")
	b := newRecordingDevice("B")
	sc := newSchedScene(t, "P", []Controllable{a, b},
		SceneStateConfig{Name: "Off", Actions: []string{"off:A", "off:B"}},
		SceneStateConfig{Name: "On", Actions: []string{"on:A", "on:B"}})
	h := newSchedHarness(t, ts("07:58"), harnessOpt{},
		srule(t, sc, 1, 0, at("07:59")),
		srule(t, sc, 0, 0, at("08:00")))
	h.begin(nil)
	a.mu.Lock()
	a.blockOn = "on"
	a.mu.Unlock()
	h.tickAt("07:59")
	<-a.entered
	h.tickAt("08:00") // queued behind the blocked one
	// AC17: the blocked activation's selected line is already logged.
	h.expect(1, lnSelected, "due=2026-11-30T07:59:00Z")

	done := make(chan struct{})
	go func() {
		h.s.Stop()
		sc.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop/Close waited for the blocked device call")
	}
	// AC17: Stop logged the queued occurrence once, without waiting.
	h.expect(1, lnDropped, "due=2026-11-30T08:00:00Z", reason(dropStillQueued))

	close(a.release)
	h.waitDone(1)
	if _, calls := a.state(); fmt.Sprint(calls) != "[on]" {
		t.Errorf("A calls %v, want [on]", calls)
	}
	if _, calls := b.state(); len(calls) != 0 {
		t.Errorf("B calls %v: a step started after Close", calls)
	}
	h.expect(1, lnDropped)
	if h.doneCount() != 1 {
		t.Errorf("worker processed %d items, want 1 (the queued one does nothing)", h.doneCount())
	}
}

func TestSchedulerAC9b_NestedChildWaitingForTicketAtClose(t *testing.T) {
	x := newRecordingDevice("X")
	child := newSchedScene(t, "Child", []Controllable{x},
		SceneStateConfig{Name: "Off", Actions: []string{"off:X"}},
		SceneStateConfig{Name: "On", Actions: []string{"on:X"}})
	parent := newSchedScene(t, "Parent", []Controllable{child},
		SceneStateConfig{Name: "Off", Actions: []string{"off:Child"}},
		SceneStateConfig{Name: "On", Actions: []string{"on:Child"}})
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, parent, 1, 0, at("08:00")))
	h.begin(nil)
	x.mu.Lock()
	x.blockOn = "on"
	x.mu.Unlock()
	manual := make(chan struct{})
	go func() { child.Activate(1); close(manual) }()
	<-x.entered
	h.tickAt("08:00")
	waitTicket(t, child, 2) // the parent's nested call waits for its ticket

	h.s.Stop()
	parent.Close()
	child.Close()
	close(x.release)
	<-manual
	h.waitDone(1)
	if _, calls := x.state(); fmt.Sprint(calls) != "[on]" {
		t.Errorf("X calls %v, want only the manual [on]", calls)
	}
	child.applyMu.Lock()
	serving := child.serving
	child.applyMu.Unlock()
	if serving != 2 {
		t.Errorf("child serving = %d, want 2 (ticket queue advanced)", serving)
	}
}

func TestSchedulerAC9d_QueueCap(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	var rules []sceneScheduleRule
	for i := 0; i < scheduleQueueCap+4; i++ {
		rules = append(rules, srule(t, sc, 1, i, at("08:00")))
	}
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, rules...)
	h.begin(nil)
	h.pauseTakes(pauseAll)
	h.tickAt("08:00")
	h.s.mu.Lock()
	n := len(h.s.queues[sc].items)
	h.s.mu.Unlock()
	if n > scheduleQueueCap {
		t.Errorf("queue length %d exceeds the cap %d", n, scheduleQueueCap)
	}
	h.expect(4, lnDropped, reason(dropOverflow), "level=warn")
	// The oldest (first four in due/config order) were dropped.
	h.expect(1, lnDropped, reason(dropOverflow), `entry="#1 08:00"`)
	h.expect(0, lnDropped, reason(dropOverflow), `entry="#5 08:00"`)
}

// ---------------------------------------------------------------- AC10

func TestSchedulerAC10_BlockedSceneDoesNotDelayOthers(t *testing.T) {
	a := newRecordingDevice("A")
	b := newRecordingDevice("B")
	x := newSchedScene(t, "X", []Controllable{a})
	y := newSchedScene(t, "Y", []Controllable{b})
	h := newSchedHarness(t, ts("07:58"), harnessOpt{},
		srule(t, x, 1, 0, at("07:59")),
		srule(t, y, 1, 0, at("08:00")))
	h.begin(nil)
	a.mu.Lock()
	a.blockOn = "on"
	a.mu.Unlock()
	h.tickAt("07:59")
	<-a.entered
	h.tickAt("08:00")
	h.waitDone(1) // Y, while X is still blocked
	if _, calls := b.state(); fmt.Sprint(calls) != "[on]" {
		t.Errorf("Y's device calls %v", calls)
	}
	close(a.release)
	h.waitDone(2)
}

func TestSchedulerAC10_SharedOutputLastWriteWins(t *testing.T) {
	l := newRecordingDevice("L")
	x := newSchedScene(t, "X", []Controllable{l},
		SceneStateConfig{Name: "Off", Actions: []string{"off:L"}},
		SceneStateConfig{Name: "On", Actions: []string{"brightness:10:L"}})
	y := newSchedScene(t, "Y", []Controllable{l},
		SceneStateConfig{Name: "Off", Actions: []string{"off:L"}},
		SceneStateConfig{Name: "On", Actions: []string{"brightness:20:L"}})
	h := newSchedHarness(t, ts("07:59"), harnessOpt{},
		srule(t, x, 1, 0, at("08:00")),
		srule(t, y, 1, 0, at("08:00")),
		srule(t, x, 0, 0, at("08:01")))
	h.begin(nil)
	h.tickAt("08:00")
	h.waitDone(2)
	_, calls := l.state()
	bri, _ := l.GetBrightness()
	if len(calls) != 2 || calls[1] != fmt.Sprintf("brightness:%d", bri) {
		t.Errorf("calls %v brightness %d: the last write must win", calls, bri)
	}
	h.tickAt("08:01") // the loop keeps dispatching
	h.waitDone(3)
	if _, calls := l.state(); calls[len(calls)-1] != "off" {
		t.Errorf("calls %v, want a final off", calls)
	}
}

// ---------------------------------------------------------------- AC11

func TestSchedulerAC11_ImplausibleClock(t *testing.T) {
	t.Run("at start", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("2025-12-31 23:00"), harnessOpt{}, srule(t, sc, 1, 0, at("23:30")))
		h.begin(nil)
		if s := h.s.Status(); s != ScheduleStatusWaitingForClock {
			t.Errorf("status %q", s)
		}
		for _, s := range []string{"2025-12-31 23:30", "2025-12-31 23:31"} {
			h.tickAt(s)
			if n := h.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusWaitingForClock {
				t.Errorf("Next = %+v", n)
			}
		}
		if h.handed() != 0 {
			t.Error("an occurrence was handed over with an implausible clock")
		}
	})
	t.Run("steps below the threshold while running", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin(nil)
		h.tickAt("2025-11-30 07:59")
		h.tickAt("2025-11-30 08:00")
		if s := h.s.Status(); s != ScheduleStatusWaitingForClock {
			t.Errorf("status %q", s)
		}
		if n := h.s.Next(sc); !n.At.IsZero() {
			t.Errorf("Next = %+v, want none", n)
		}
		if h.handed() != 0 {
			t.Error("an occurrence was handed over with an implausible clock")
		}
		h.expect(1, `msg="scene schedules waiting for the clock`, "level=warn")
	})
}

// ---------------------------------------------------------------- AC12

func TestSchedulerAC12_NextAfterRewindIsAfterMark(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("09:59"), harnessOpt{},
		srule(t, sc, 1, 0, at("08:00")),
		srule(t, sc, 2, 0, at("10:30")))
	h.begin(nil)
	h.tickAt("10:00")
	h.clk.set(ts("07:00")) // read before the loop samples
	n := h.s.Next(sc)
	if !n.At.Equal(ts("10:30")) || n.StateIndex != 2 || n.Status != ScheduleStatusClockWentBack {
		t.Errorf("Next = %+v, want 10:30 state 2 with the rewind status", n)
	}
	h.s.tick()
	if n2 := h.s.Next(sc); !n2.At.Equal(ts("10:30")) {
		t.Errorf("Next after the loop's sample = %+v", n2)
	}
}

func TestSchedulerAC12_NextReportsFarOneTimeAndOnlyFromOff(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("10:00"), harnessOpt{},
		srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", Date: "2028-06-01"}))
	h.begin(nil)
	if n := h.s.Next(sc); !n.At.Equal(ts("2028-06-01 08:00")) {
		t.Errorf("one-time date beyond 366 days: Next = %+v", n)
	}
	sc2 := newSchedScene(t, "Q", []Controllable{newRecordingDevice("B")})
	h2 := newSchedHarness(t, ts("10:00"), harnessOpt{},
		srule(t, sc2, 1, 0, app.ScheduleEntry{At: "11:00", OnlyFromOff: true}))
	h2.begin(nil)
	if n := h2.s.Next(sc2); !n.At.Equal(ts("11:00")) || n.Status != "" {
		t.Errorf("OnlyFromOff entry: Next = %+v", n)
	}
	if n := h2.s.Next(sc); !n.At.IsZero() {
		t.Errorf("a scene without rules: Next = %+v", n)
	}
}

func TestSchedulerAC12_DueNotYetHandedOverIsReported(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:50"), harnessOpt{}, srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", Date: "2026-11-30"}))
	h.begin(nil)
	h.clk.set(ts("08:02")) // the loop has not woken since 07:50
	if n := h.s.Next(sc); !n.At.Equal(ts("08:00")) || n.Status != "" {
		t.Errorf("Next = %+v, want 08:00", n)
	}
	h.clk.set(ts("08:05:00")) // exactly 5 min old: still attempted
	if n := h.s.Next(sc); !n.At.Equal(ts("08:00")) {
		t.Errorf("Next at the grace edge = %+v, want 08:00", n)
	}
	h.clk.set(ts("08:05:01"))
	if n := h.s.Next(sc); !n.At.IsZero() {
		t.Errorf("Next past grace = %+v, want none", n)
	}
}

func TestSchedulerAC12_QueuedBehindBlockedWhileEligible(t *testing.T) {
	setup := func(t *testing.T) (*schedHarness, *Scene, *recordingDevice) {
		dev := newRecordingDevice("A")
		sc := newSchedScene(t, "P", []Controllable{dev})
		h := newSchedHarness(t, ts("07:58:30"), harnessOpt{},
			srule(t, sc, 1, 0, at("07:59")),
			srule(t, sc, 2, 0, at("08:00")),
			srule(t, sc, 2, 1, at("09:00")))
		h.begin(nil)
		dev.mu.Lock()
		dev.blockOn = "on"
		dev.mu.Unlock()
		h.tickAt("07:59")
		<-dev.entered
		h.tickAt("08:00")
		h.tickAt("08:02")
		if n := h.s.Next(sc); !n.At.Equal(ts("08:00")) {
			t.Fatalf("Next while eligible = %+v, want the queued 08:00", n)
		}
		t.Cleanup(func() { close(dev.release) })
		return h, sc, dev
	}
	t.Run("after a rewind", func(t *testing.T) {
		h, sc, _ := setup(t)
		h.tickAt("07:59")
		h.clk.set(ts("08:02"))
		if n := h.s.Next(sc); !n.At.Equal(ts("09:00")) {
			t.Errorf("Next = %+v, want 09:00 (the queued one is of an old epoch)", n)
		}
	})
	t.Run("after its grace", func(t *testing.T) {
		h, sc, _ := setup(t)
		h.clk.set(ts("08:05:01"))
		if n := h.s.Next(sc); !n.At.Equal(ts("09:00")) {
			t.Errorf("Next = %+v, want 09:00", n)
		}
	})
	t.Run("after an implausible clock", func(t *testing.T) {
		h, sc, _ := setup(t)
		h.tickAt("2025-06-01 08:00")
		h.clk.set(ts("08:03"))
		if n := h.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusWaitingForClock {
			t.Errorf("Next = %+v, want none, waiting", n)
		}
	})
}

func TestSchedulerAC12_WaitingRecordedByWorker(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:58"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")), srule(t, sc, 1, 1, at("09:00")))
	h.begin(nil)
	h.pauseTakes(pauseAll)
	h.tickAt("08:02")
	h.awaitTaken()
	h.clk.set(ts("2025-06-01 08:02"))
	h.release()
	h.waitDone(1)
	h.clk.set(ts("08:04"))
	if n := h.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusWaitingForClock {
		t.Errorf("Next = %+v, want none, waiting for clock", n)
	}
	if s := h.s.Status(); s != ScheduleStatusWaitingForClock {
		t.Errorf("Status = %q", s)
	}
}

func TestSchedulerAC12_ReadOverlappingScan(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
	h.begin(nil)
	h.pauseTakes(pauseAll)
	h.s.mu.Lock()
	got := make(chan sceneNextAttempt)
	go func() { got <- h.s.Next(sc) }()
	time.Sleep(10 * time.Millisecond) // let the read queue on the mutex
	h.clk.set(ts("08:02"))
	h.s.tickLocked() // the loop queues 08:00 and advances the mark
	h.s.mu.Unlock()
	n := <-got
	if !n.At.Equal(ts("08:00")) || n.Status != "" {
		t.Errorf("Next = %+v, want 08:00 and no rewind", n)
	}
	h.awaitTaken()
}

func TestSchedulerAC12_LongRewindReadBeforeAndAfterLoop(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("08:01"), harnessOpt{}, srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", Date: "2026-11-28"}))
	h.begin(nil)
	h.tickAt("08:02")
	h.clk.set(ts("2026-11-28 07:59"))
	if n := h.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusClockWentBack {
		t.Errorf("before the loop: Next = %+v, want none with the rewind status", n)
	}
	h.s.tick()
	if n := h.s.Next(sc); !n.At.Equal(ts("2026-11-28 08:00")) || n.Status != "" {
		t.Errorf("after the loop: Next = %+v, want 28 Nov 08:00", n)
	}
}

func TestSchedulerAC12_NotRunningAndWaitingStatus(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	r := srule(t, sc, 1, 0, at("08:00"))
	h := newSchedHarness(t, ts("07:00"), harnessOpt{}, r)
	if n := h.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusNotRunning {
		t.Errorf("before start: %+v", n)
	}
	h.begin(nil)
	if n := h.s.Next(sc); !n.At.Equal(ts("08:00")) || n.Status != "" {
		t.Errorf("running: %+v", n)
	}
	st := h.s.Stop()
	if n := h.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusNotRunning {
		t.Errorf("after stop: %+v", n)
	}
	if s := h.s.Status(); s != ScheduleStatusNotRunning {
		t.Errorf("Status after stop %q", s)
	}
	// Implausible first sample, fresh and inherited.
	h2 := newSchedHarness(t, ts("2025-01-01 07:00"), harnessOpt{}, r)
	h2.begin(nil)
	if n := h2.s.Next(sc); n.Status != ScheduleStatusWaitingForClock || !n.At.IsZero() {
		t.Errorf("implausible start: %+v", n)
	}
	st.Waiting = true
	h3 := newSchedHarness(t, ts("2025-01-01 07:00"), harnessOpt{}, r)
	h3.begin(&st)
	if n := h3.s.Next(sc); n.Status != ScheduleStatusWaitingForClock || !n.At.IsZero() {
		t.Errorf("inherited waiting: %+v", n)
	}
	var nilSched *sceneScheduler
	if n := nilSched.Next(sc); n != (sceneNextAttempt{}) || nilSched.Status() != "" {
		t.Error("a nil scheduler must report nothing")
	}
}

func TestSchedulerAC12_ForecastIgnoresMarkAndPhase(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	s := newSceneScheduler([]sceneScheduleRule{
		srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", OnlyFromOff: true}),
		srule(t, sc, 2, 0, at("07:00")),
	}, time.UTC, nil, log.New(nil))
	f := s.Forecast(sc, ts("07:30"))
	if !f.At.Equal(ts("08:00")) || f.StateIndex != 1 || f.Entry != 0 {
		t.Errorf("Forecast = %+v", f)
	}
	f = s.Forecast(sc, ts("08:00"))
	if !f.At.Equal(ts("2026-12-01 07:00")) || f.StateIndex != 2 {
		t.Errorf("Forecast = %+v", f)
	}
	times, note := scheduleForecast(time.UTC, nil, mustRule(t, app.ScheduleEntry{At: "08:00", Date: "2026-11-29"}), ts("07:00"), 3)
	if len(times) != 0 || note != noteExpired {
		t.Errorf("expired one-time: %v %q", times, note)
	}
}

// ---------------------------------------------------------------- AC17

func TestSchedulerAC17_LogLinesLevelsAndFields(t *testing.T) {
	fields := func(state, entry, due string) []string {
		return []string{"scene=P", "state=" + state, fmt.Sprintf("entry=%q", entry), "due=" + due}
	}
	t.Run("selected and error", func(t *testing.T) {
		d := &failingDimmer{name: "D"}
		sc := newSchedScene(t, "P", []Controllable{d},
			SceneStateConfig{Name: "Off", Actions: []string{"off:D"}},
			SceneStateConfig{Name: "Up", Actions: []string{"brightness_up:10:D"}})
		h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", Days: []string{"Mon"}}))
		h.begin(nil)
		h.tickAt("08:00")
		h.waitDone(1)
		f := fields("Up", "#1 08:00 Mon", "2026-11-30T08:00:00Z")
		h.expect(1, append([]string{lnSelected, "level=info"}, f...)...)
		h.expect(1, append([]string{lnError, "level=warn", "read failed"}, f...)...)
		lines := h.logs.matching("due=2026-11-30T08:00:00Z")
		if len(lines) != 2 || !strings.Contains(lines[0], lnSelected) {
			t.Errorf("the selected line must precede the error line:\n%s", h.logs)
		}
	})
	t.Run("skipped", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		sc.Activate(1)
		h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 2, 0, app.ScheduleEntry{At: "08:00", OnlyFromOff: true}))
		h.begin(nil)
		h.tickAt("08:00")
		h.waitDone(1)
		h.expect(1, append([]string{lnSkipped, "level=info"}, fields("Two", "#1 08:00", "2026-11-30T08:00:00Z")...)...)
	})
	for _, c := range []struct {
		reason string
		jump   string // clock at admission
	}{
		{dropTooLate, "08:05:01"},
		{dropClock, "2025-06-01 08:00"},
		{dropClockBack, "08:01"},
	} {
		t.Run("dropped "+c.reason, func(t *testing.T) {
			sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
			h := newSchedHarness(t, ts("07:58"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
			h.begin(nil)
			h.pauseTakes(pauseAll)
			h.tickAt("08:02")
			h.awaitTaken()
			h.clk.set(ts(c.jump))
			h.release()
			h.waitDone(1)
			h.expect(1, append([]string{lnDropped, "level=warn", reason(c.reason)}, fields("On", "#1 08:00", "2026-11-30T08:00:00Z")...)...)
			h.expect(1, lnDropped)
		})
	}
	t.Run("dropped stopped (queued and taken)", func(t *testing.T) {
		dev := newRecordingDevice("A")
		sc := newSchedScene(t, "P", []Controllable{dev})
		h := newSchedHarness(t, ts("07:58"), harnessOpt{},
			srule(t, sc, 1, 0, at("08:00")),
			srule(t, sc, 2, 0, at("08:00")))
		h.begin(nil)
		h.pauseTakes(pauseAll)
		h.tickAt("08:00")
		h.awaitTaken() // state 1 in hand; state 2 queued
		h.s.Stop()
		h.expect(1, append([]string{lnDropped, "level=warn", reason(dropStillInHand)}, fields("On", "#1 08:00", "2026-11-30T08:00:00Z")...)...)
		h.expect(1, append([]string{lnDropped, "level=warn", reason(dropStillQueued)}, fields("Two", "#1 08:00", "2026-11-30T08:00:00Z")...)...)
		h.release()
		h.waitDone(1)
		h.expect(2, lnDropped) // the released worker logs nothing more
	})
	t.Run("dropped scene closed", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin(nil)
		h.pauseTakes(pauseAll)
		h.tickAt("08:00")
		h.awaitTaken()
		sc.Close()
		h.release()
		h.waitDone(1)
		h.expect(1, lnDropped, "level=warn", reason(dropSceneClosed))
	})
}

// ---------------------------------------------------------------- loop

// The loop goroutine sleeps min(time to the next occurrence, 15 s) on the
// injected timer, re-samples the clock when it fires, and stops with its
// context.
func TestSchedulerLoopTimerAndContext(t *testing.T) {
	dev := newRecordingDevice("A")
	sc := newSchedScene(t, "P", []Controllable{dev})
	logs := &logCapture{}
	clk := &schedClock{}
	clk.set(ts("07:59:50"))
	s := newSceneScheduler([]sceneScheduleRule{srule(t, sc, 1, 0, at("08:00"))}, time.UTC, nil, logs.logger())
	s.now = clk.now
	type timer struct {
		d time.Duration
		f func()
	}
	timers := make(chan timer, 16)
	s.afterFunc = func(d time.Duration, f func()) func() {
		timers <- timer{d, f}
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.Start(ctx, nil)
	if st := s.Status(); st != "" {
		t.Errorf("status after Start %q", st)
	}
	tm := <-timers
	if tm.d != 10*time.Second {
		t.Errorf("first sleep %v, want 10s", tm.d)
	}
	clk.set(ts("08:00:00"))
	tm.f()
	tm = <-timers
	if tm.d != scheduleMaxSleep {
		t.Errorf("sleep with nothing near %v, want %v", tm.d, scheduleMaxSleep)
	}
	waitUntil(t, "selection", func() bool { return logs.count(lnSelected) == 1 })
	cancel()
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("loop did not exit on context cancel")
	}
	if st := s.Status(); st != ScheduleStatusNotRunning {
		t.Errorf("status after cancel %q", st)
	}

	// No rules: no goroutine, Done closes at Stop.
	empty := newSceneScheduler(nil, time.UTC, nil, log.New(nil))
	empty.now = clk.now
	empty.Start(context.Background(), nil)
	if empty.Status() != "" {
		t.Errorf("empty scheduler status %q", empty.Status())
	}
	empty.Stop()
	<-empty.Done()
}
