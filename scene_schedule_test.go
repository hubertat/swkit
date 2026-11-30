package swkit

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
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
	n  int // samples taken
}

func (c *schedClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.n++
	return c.t
}

func (c *schedClock) samples() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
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

	ctx       context.Context
	mu        sync.Mutex
	done      int
	gate      func(it *scheduleItem) bool // true: pause this take
	taken     chan *scheduleItem
	releaseCh chan struct{}
}

type harnessOpt struct {
	loc       *time.Location
	site      *app.Location
	clk       *schedClock
	logs      *logCapture
	inherited *scheduleClockState
	ctx       context.Context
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
	h.s = newSceneScheduler(rules, opt.loc, opt.site, opt.logs.logger(), opt.inherited)
	h.s.now = opt.clk.now
	h.ctx = opt.ctx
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
func (h *schedHarness) begin() {
	if !h.s.begin(h.ctx) {
		h.t.Fatal("begin failed")
	}
	h.s.startWorkers()
}

// tick runs one loop wake at the clock's current reading.
func (h *schedHarness) tick() time.Duration {
	d, _, _ := h.s.tick()
	return d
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
	return h.tick()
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
	h.begin()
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
			h.begin()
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
		h.begin()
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
		old.begin()
		old.tickAt("07:59:59")
		st := old.s.Stop()
		if !st.Mark.Equal(ts("07:59:59")) || st.Waiting {
			t.Fatalf("handed-over state %+v", st)
		}
		clk.set(ts("08:00:30"))
		nu := newSchedHarness(t, ts("08:00:30"), harnessOpt{clk: clk, inherited: &st}, r)
		nu.begin()
		nu.tickAt("08:00:45")
		nu.tickAt("08:02")
		if old.handed()+nu.handed() != 0 {
			t.Error("an occurrence due before the reload was handed over")
		}
	})
	t.Run("clock becomes plausible", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("2025-06-01 08:00"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin()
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
	h.begin()
	var resolved []civilDate
	h.s.res.trace = func(d civilDate) { resolved = append(resolved, d) }
	h.tickAt("2027-11-30 10:03")
	h.s.res.trace = nil
	h.waitDone(1)
	// Only dates near the new time are resolved: the scan's window (with
	// the offset reach and a date on each side), today's absent check and
	// the sleep. A scan from the old mark would resolve a year of dates.
	lo, hi := civilDate{2027, 11, 28}, civilDate{2027, 12, 2}
	for _, d := range resolved {
		if d.before(lo) || hi.before(d) {
			t.Errorf("resolved anchor date %s outside the window around the new time", d)
			break
		}
	}
	if len(resolved) == 0 || len(resolved) > 30 {
		t.Errorf("resolved %d anchor dates, want a handful", len(resolved))
	}
	if h.handed() != 1 {
		t.Errorf("handed %d, want 1 (only the 5-minute window)", h.handed())
	}
	h.expect(1, lnSelected, "state=Two", "due=2027-11-30T10:00:00Z")
	h.expect(1, lnSkipSpan)
}

// AC7(d), the strict bound of plan step 3: the scan after a jump resolves
// exactly the anchor dates whose instants, shifted by the rule's offset, can
// fall in the 5-minute grace window, and keeps exactly the occurrences that
// do. The window is intersected with each date's intervals, not their hull
// (review 2, finding 6): in America/Goose_Bay on 2009-11-01 the clock fell
// back across midnight, so the re-lived 23:01-23:59 of 31 October lies
// between the two pieces of 1 November, and a window there resolves only
// 31 October. Cases: an ordinary window, one across midnight, a DST fold, a
// DST gap, a date the zone skipped and that split date. The trace is compared exactly (an empty one
// fails), and the occurrences kept are checked against every anchor date
// around the window resolved without the filter.
func TestSchedulerAC7d_ScanResolvesOnlyAnchorsOfTheWindow(t *testing.T) {
	waw := mustZone(t, "Europe/Warsaw")
	gb := mustZone(t, "America/Goose_Bay")
	wawSite := &app.Location{Latitude: ptr(52.2297), Longitude: ptr(21.0122)}
	gbSite := &app.Location{Latitude: ptr(53.3), Longitude: ptr(-60.4)}
	type rule struct {
		at    string
		trace []civilDate // the anchors that can reach the window, in order
		kept  int         // occurrences in the window
	}
	for _, tc := range []struct {
		name  string
		loc   *time.Location
		site  *app.Location
		now   time.Time
		rules []rule
	}{
		{"ordinary", waw, wawSite, time.Date(2027, 11, 30, 10, 3, 0, 0, waw), []rule{
			{"08:00", []civilDate{{2027, 11, 30}}, 0},
			{"10:00", []civilDate{{2027, 11, 30}}, 1},
			// Only the 29th's day shifted by 12 h covers 10:00 on the 30th.
			{"sunrise+12h", []civilDate{{2027, 11, 29}}, 0},
			// Only the 30th's day shifted back 12 h covers it.
			{"sunset-12h", []civilDate{{2027, 11, 30}}, 0},
		}},
		{"across midnight", waw, wawSite, time.Date(2027, 12, 1, 0, 2, 0, 0, waw), []rule{
			{"23:58", []civilDate{{2027, 11, 30}, {2027, 12, 1}}, 1},
		}},
		// 2027-10-31 03:00 CEST -> 02:00 CET; the window is in the second
		// 02:28-02:33. A repeated time fires once, at the first instant.
		{"DST fold", waw, wawSite, time.Date(2027, 10, 31, 1, 33, 0, 0, time.UTC), []rule{
			{"02:30", []civilDate{{2027, 10, 31}}, 0},
			{"sunset-12h", []civilDate{{2027, 10, 31}}, 0},
		}},
		// 2027-03-28 02:00 CET -> 03:00 CEST; the window is 01:57 CET to
		// 03:02 CEST.
		{"DST gap", waw, wawSite, time.Date(2027, 3, 28, 1, 2, 0, 0, time.UTC), []rule{
			{"02:30", []civilDate{{2027, 3, 28}}, 0},
			{"03:00", []civilDate{{2027, 3, 28}}, 1},
			{"01:58", []civilDate{{2027, 3, 28}}, 1},
		}},
		// Pacific/Apia skipped 2011-12-30 (23:59:59 on the 29th at UTC-10,
		// then 00:00 on the 31st at UTC+14): it is never resolved here.
		{"skipped date", mustZone(t, "Pacific/Apia"), &app.Location{Latitude: ptr(-13.83), Longitude: ptr(-171.76)},
			time.Date(2011, 12, 30, 10, 2, 0, 0, time.UTC), []rule{
				{"23:58", []civilDate{{2011, 12, 29}, {2011, 12, 31}}, 1},
				{"00:01", []civilDate{{2011, 12, 29}, {2011, 12, 31}}, 1},
			}},
		// The second 23:02-23:07 AST of 31 October, between the pieces of
		// 1 November.
		{"split date", gb, gbSite, time.Date(2009, 11, 1, 3, 7, 0, 0, time.UTC), []rule{
			{"23:05", []civilDate{{2009, 10, 31}}, 0},
			{"00:00", []civilDate{{2009, 10, 31}}, 0},
			{"sunrise", []civilDate{{2009, 10, 31}}, 0},
			{"sunset+6h", []civilDate{{2009, 10, 31}}, 0},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lo := tc.now.Add(-scheduleGrace)
			for _, rc := range tc.rules {
				r := mustRule(t, app.ScheduleEntry{At: rc.at})
				res := newScheduleResolver(tc.loc, tc.site)
				var traced []civilDate
				res.trace = func(d civilDate) { traced = append(traced, d) }
				got := res.occurrencesInClosed(r, lo, tc.now) // exactly the scan's call after a jump
				if !slices.Equal(traced, rc.trace) {
					t.Errorf("%s: resolved anchors %v, want exactly %v", rc.at, traced, rc.trace)
				}
				// Every occurrence in the window, from all anchors around it.
				var want []scheduleOccurrence
				plain := newScheduleResolver(tc.loc, tc.site)
				for d := dateOf(lo, tc.loc).addDays(-3); !dateOf(tc.now, tc.loc).addDays(3).before(d); d = d.addDays(1) {
					if at, ok, _ := plain.occurrence(r, d); ok && !at.Before(lo) && !at.After(tc.now) {
						want = append(want, scheduleOccurrence{at: at, anchor: d})
					}
				}
				if len(want) != rc.kept {
					t.Fatalf("%s: test premise: %d occurrences in the window %s..%s (%v), want %d", rc.at, len(want), lo.In(tc.loc), tc.now.In(tc.loc), want, rc.kept)
				}
				if !slices.EqualFunc(got, want, func(a, b scheduleOccurrence) bool { return a.at.Equal(b.at) && a.anchor == b.anchor }) {
					t.Errorf("%s: kept %v, want %v", rc.at, got, want)
				}
			}
		})
	}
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
	h.begin()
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
		nu := newSchedHarness(t, ts("2026-12-01 00:10"), harnessOpt{clk: clk, inherited: &st}, rules...)
		nu.begin()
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
		nu := newSchedHarness(t, ts("2026-11-30 04:10"), harnessOpt{clk: clk, inherited: &st}, rules...)
		nu.begin() // its first sample is a rewind: the mark is kept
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
		h.begin()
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
	t.Run("strict 25 h boundary", func(t *testing.T) {
		for _, c := range []struct {
			back  time.Duration
			reset bool
		}{
			{scheduleRewindReset, false},
			{scheduleRewindReset + time.Second, true},
		} {
			sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
			h := newSchedHarness(t, ts("2026-12-01 08:00"), harnessOpt{}, srule(t, sc, 1, 0, at("08:05")))
			h.begin()
			h.clk.set(ts("2026-12-01 08:00").Add(-c.back))
			h.tick()
			cs := h.clockState()
			if c.reset {
				h.expect(1, lnRewind25, "level=warn")
				h.expect(0, lnRewind)
				if !cs.Mark.Equal(h.clk.now()) {
					t.Errorf("back %v: mark %v, want reset to now", c.back, cs.Mark)
				}
			} else {
				h.expect(0, lnRewind25)
				h.expect(1, lnRewind, "level=info")
				if !cs.Mark.Equal(ts("2026-12-01 08:00")) {
					t.Errorf("back %v: mark %v, want kept", c.back, cs.Mark)
				}
			}
		}
	})
	t.Run("short rewind logged once until a strictly later sample", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("08:00"), harnessOpt{}, srule(t, sc, 1, 0, at("09:00")))
		h.begin()
		h.tickAt("08:02")
		for _, s := range []string{"08:01", "08:02", "08:01", "08:01:30", "08:02"} {
			h.tickAt(s)
		}
		h.expect(1, lnRewind) // the equal samples did not re-arm the guard
		h.tickAt("08:03")
		h.tickAt("08:01")
		h.expect(2, lnRewind) // a strictly later sample did
	})
	t.Run("equal samples change nothing", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:58"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin()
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
		h.begin()
		h.tickAt("08:00")
		h.waitDone(2)
		if _, calls := dev.state(); fmt.Sprint(calls) != "[brightness:10 brightness:20]" {
			t.Errorf("calls %v, want state One then Two", calls)
		}
		if sc.CurrentState() != 2 {
			t.Errorf("CurrentState %d, want 2", sc.CurrentState())
		}
	})
	t.Run("same state ties run in entry order", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		// Entries of one state listed in reverse: the tie is broken by entry
		// index, for dispatch and for Next.
		h := newSchedHarness(t, ts("07:59"), harnessOpt{},
			srule(t, sc, 1, 1, app.ScheduleEntry{At: "08:00", Days: []string{"Mon"}}),
			srule(t, sc, 1, 0, at("08:00")))
		h.begin()
		if n := h.s.Next(sc); n.StateIndex != 1 || n.Entry != 0 {
			t.Errorf("Next = %+v, want state 1 entry 0", n)
		}
		h.tickAt("08:00")
		h.waitDone(2)
		lines := h.logs.matching(lnSelected)
		if len(lines) != 2 || !strings.Contains(lines[0], `entry="#1 08:00"`) || !strings.Contains(lines[1], `entry="#2 08:00 Mon"`) {
			t.Errorf("want entry #1 then #2; log:\n%s", h.logs)
		}
	})
	t.Run("Next breaks a tie as dispatch does", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:59"), harnessOpt{},
			srule(t, sc, 2, 0, at("08:00")),
			srule(t, sc, 1, 0, at("08:00")))
		h.begin()
		if n := h.s.Next(sc); !n.At.Equal(ts("08:00")) || n.StateIndex != 1 {
			t.Errorf("Next = %+v, want 08:00 state 1 (dispatched first)", n)
		}
		if f := h.s.Forecast(sc, ts("07:59")); f.StateIndex != 1 {
			t.Errorf("Forecast = %+v, want state 1", f)
		}
		h.pauseTakes(pauseAll)
		h.tickAt("08:00")
		if it := h.awaitTaken(); h.s.rules[it.rule].state != 1 {
			t.Errorf("dispatched state %d first, want 1", h.s.rules[it.rule].state)
		}
		h.pauseTakes(nil)
		h.release()
		h.waitDone(2)
	})
	t.Run("late unconditional then OnlyFromOff", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:50"), harnessOpt{},
			srule(t, sc, 2, 0, app.ScheduleEntry{At: "08:00", OnlyFromOff: true}),
			srule(t, sc, 1, 0, at("07:58")))
		h.begin()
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
		h.begin()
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
	h.begin()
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
		h.begin()
		for _, hh := range []int{1, 3, 4, 23} {
			h.clk.set(time.Date(2026, 3, 29, hh, 0, 0, 0, waw))
			h.tick()
		}
		h.expect(1, lnAbsent, "scene=P", "state=On", `entry="#1 02:30"`, "date=2026-03-29", `reason="dst gap"`)
		h.clk.set(time.Date(2026, 3, 30, 0, 1, 0, 0, waw))
		h.tick()
		h.expect(1, lnAbsent)
	})
	t.Run("no sunset", func(t *testing.T) {
		osl := mustZone(t, "Europe/Oslo")
		tromso := &app.Location{Latitude: ptr(69.6496), Longitude: ptr(18.956)}
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, time.Date(2026, 6, 21, 10, 0, 0, 0, osl), harnessOpt{loc: osl, site: tromso}, srule(t, sc, 1, 0, at("sunset")))
		h.begin()
		for _, hh := range []int{12, 18, 23} {
			h.clk.set(time.Date(2026, 6, 21, hh, 0, 0, 0, osl))
			h.tick()
		}
		h.expect(1, lnAbsent, "level=info", "scene=P", "state=On", `entry="#1 sunset"`, "date=2026-06-21", `reason="no sunset on that date"`)
		h.expect(1, lnAbsent)
		// The next date, then the clock back to the first one (a short
		// rewind) and forward again: each date is logged once.
		for _, c := range [][2]int{{22, 1}, {22, 12}, {21, 20}, {21, 23}, {22, 13}, {23, 1}} {
			h.clk.set(time.Date(2026, 6, c[0], c[1], 0, 0, 0, osl))
			h.tick()
		}
		for _, d := range []string{"2026-06-21", "2026-06-22", "2026-06-23"} {
			h.expect(1, lnAbsent, "date="+d)
		}
		h.expect(3, lnAbsent)
	})
	t.Run("date seen again after a long rewind is not logged twice", func(t *testing.T) {
		osl := mustZone(t, "Europe/Oslo")
		tromso := &app.Location{Latitude: ptr(69.6496), Longitude: ptr(18.956)}
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, time.Date(2026, 6, 21, 10, 0, 0, 0, osl), harnessOpt{loc: osl, site: tromso}, srule(t, sc, 1, 0, at("sunset")))
		h.begin()
		for _, c := range []time.Time{
			time.Date(2026, 6, 22, 10, 0, 0, 0, osl),
			time.Date(2026, 6, 21, 8, 59, 0, 0, osl), // back 25 h 1 min: mark reset
			time.Date(2026, 6, 21, 8, 59, 15, 0, osl),
		} {
			h.clk.set(c)
			h.tick()
		}
		h.expect(1, lnRewind25)
		h.expect(1, lnAbsent, "date=2026-06-21")
		h.expect(1, lnAbsent, "date=2026-06-22")
	})
	// Review finding 6: Tromsø sunset on 21 June and the eight following
	// dates, then the clock back to 21 June: no second line for it.
	t.Run("nine dates then back to the first", func(t *testing.T) {
		osl := mustZone(t, "Europe/Oslo")
		tromso := &app.Location{Latitude: ptr(69.6496), Longitude: ptr(18.956)}
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, time.Date(2026, 6, 21, 10, 0, 0, 0, osl), harnessOpt{loc: osl, site: tromso}, srule(t, sc, 1, 0, at("sunset")))
		h.begin()
		for d := 21; d <= 29; d++ {
			h.clk.set(time.Date(2026, 6, d, 12, 0, 0, 0, osl))
			h.tick()
		}
		h.expect(9, lnAbsent)
		h.clk.set(time.Date(2026, 6, 21, 12, 0, 0, 0, osl)) // back 8 days: a reset
		h.tick()
		h.clk.set(time.Date(2026, 6, 21, 12, 0, 15, 0, osl))
		h.tick()
		h.expect(1, lnAbsent, "date=2026-06-21")
		h.expect(9, lnAbsent)
	})
	// The remembered dates are bounded (more than a year), oldest dropped.
	t.Run("memory bound", func(t *testing.T) {
		var ds []civilDate
		start := civilDate{2026, time.January, 1}
		for i := 0; i < scheduleAbsentLogged+5; i++ {
			ds = appendBounded(ds, start.addDays(i), scheduleAbsentLogged)
		}
		if len(ds) != scheduleAbsentLogged || ds[0] != start.addDays(5) || scheduleAbsentLogged < 366 {
			t.Errorf("%d dates from %v (cap %d)", len(ds), ds[0], scheduleAbsentLogged)
		}
	})
	t.Run("date first seen during a short rewind is logged", func(t *testing.T) {
		osl := mustZone(t, "Europe/Oslo")
		tromso := &app.Location{Latitude: ptr(69.6496), Longitude: ptr(18.956)}
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, time.Date(2026, 6, 22, 0, 10, 0, 0, osl), harnessOpt{loc: osl, site: tromso},
			srule(t, sc, 1, 0, app.ScheduleEntry{At: "sunset", Date: "2026-06-21"}))
		h.begin()
		h.expect(0, lnAbsent) // 22 June: the rule does not select it
		for _, hh := range []int{0, 6, 12, 23} {
			h.clk.set(time.Date(2026, 6, 21, hh, 0, 0, 0, osl)) // back 24 h 10 min and less
			h.tick()
		}
		h.expect(1, lnRewind)
		h.expect(1, lnAbsent, "date=2026-06-21", `entry="#1 sunset on 2026-06-21"`)
		h.expect(1, lnAbsent)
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
			h.begin()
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
			h.begin()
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
	h.begin()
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
		h.begin()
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
		h.begin()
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
	h.begin()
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
		old.begin()
		old.tickAt("08:02")
		old.tickAt("2025-06-01 08:02")
		clk.set(ts("07:59"))
		st := old.s.Stop()
		if !st.Waiting || !st.Mark.Equal(ts("08:02")) {
			t.Fatalf("handed-over state %+v", st)
		}
		nu := newSchedHarness(t, ts("07:59"), harnessOpt{clk: clk, inherited: &st}, rules...)
		nu.begin()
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
		old.begin()
		old.tickAt("2025-06-01 08:02")
		st := old.s.Stop()
		nu := newSchedHarness(t, ts("2025-06-01 08:03"), harnessOpt{clk: clk, inherited: &st}, r)
		nu.begin()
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
	h.begin()
	h.pauseTakes(pauseAll)
	h.tickAt("08:00")
	h.awaitTaken()
	st := h.s.Stop() // Scene.Close is held back
	h.expect(1, lnDropped, reason(dropStillInHand), "level=warn")
	h.clk.set(ts("2025-06-01 08:00")) // a late sample would change the clock state
	samples := h.clk.samples()
	h.release()
	h.waitDone(1)
	if n := h.clk.samples() - samples; n != 0 {
		t.Errorf("the worker took %d clock samples after Stop, want none", n)
	}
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
	h.begin()
	h.tickAt("08:02")
	h.waitDone(1)
	h.expect(1, lnSelected, `entry="#1 08:00 on 2026-11-30"`)
}

func TestSchedulerAC7r_StopWaitsForAdmittedCommit(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
	stopEntered := make(chan struct{})
	h.s.hookStopLocked = func() {
		// Runs once Stop holds the scheduler mutex, which admit released only
		// after the commit: the selection is visible here.
		if sc.current != 1 {
			t.Errorf("Stop acquired the scheduler mutex before the commit (current %d)", sc.current)
		}
	}
	sc.hookAdmitted = func() {
		// Between admission and commit the scheduler mutex is held.
		if h.s.mu.TryLock() {
			h.s.mu.Unlock()
			t.Error("the scheduler mutex is not held between admission and commit")
		}
		go func() {
			close(stopEntered)
			h.s.Stop()
		}()
		<-stopEntered
	}
	h.begin()
	h.tickAt("08:00")
	h.waitDone(1)
	waitUntil(t, "stopped", func() bool { return h.s.Status() == ScheduleStatusNotRunning })
	if sc.CurrentState() != 1 {
		t.Error("the admitted activation was not committed")
	}
	h.expect(1, lnSelected)
	h.expect(0, lnDropped)
}

// ---------------------------------------------------------------- AC8

func TestSchedulerAC8_ManualToggleBeforeLateOnlyFromOff(t *testing.T) {
	dev := newRecordingDevice("A")
	sc := newSchedScene(t, "P", []Controllable{dev},
		SceneStateConfig{Name: "Off", Actions: []string{"off:A"}},
		SceneStateConfig{Name: "On", Actions: []string{"on:A", "after:1m:off:A"}},
		SceneStateConfig{Name: "Two", Actions: []string{"brightness:20:A", "after:2m:off:A"}})
	ft := &fakeSceneTimers{}
	ft.install(sc)
	h := newSchedHarness(t, ts("07:58"), harnessOpt{}, srule(t, sc, 2, 0, app.ScheduleEntry{At: "08:00", OnlyFromOff: true}))
	h.begin()
	h.pauseTakes(pauseAll)
	h.tickAt("08:02")
	h.awaitTaken()
	sc.Toggle() // manual, between the due time and the late activation
	before := snapScene(sc)
	h.release()
	h.waitDone(1)
	h.expect(1, lnSkipped, "level=info")
	h.expect(0, lnSelected)
	if sc.CurrentState() != 1 {
		t.Errorf("CurrentState %d, want 1 (the manual toggle)", sc.CurrentState())
	}
	if after := snapScene(sc); after != before {
		t.Errorf("the skip changed the scene: %+v -> %+v", before, after)
	}
	if _, calls := dev.state(); fmt.Sprint(calls) != "[on]" {
		t.Errorf("device calls %v, want only the manual [on]", calls)
	}
	if len(ft.timers) != 1 || ft.timers[0].d != time.Minute || ft.timers[0].cancelled {
		t.Errorf("timers %d, want only the manual state's 1m step, still pending", len(ft.timers))
	}
}

// AC8: an occurrence in a worker's hand whose admission sample is plausible
// but before its due instant is dropped with no side effects; one in hand
// when Stop is called is dropped by Stop and the worker samples nothing.
func TestSchedulerAC8_InHandBeforeDueInstant(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(map[bool]string{false: "worker samples before due", true: "stopped in hand"}[stop], func(t *testing.T) {
			dev := newRecordingDevice("A")
			sc := newSchedScene(t, "P", []Controllable{dev},
				SceneStateConfig{Name: "Off", Actions: []string{"off:A"}},
				SceneStateConfig{Name: "On", Actions: []string{"on:A", "after:1m:off:A"}})
			ft := &fakeSceneTimers{}
			ft.install(sc)
			h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
			h.begin()
			h.pauseTakes(pauseAll)
			h.tickAt("08:00")
			h.awaitTaken()
			before := snapScene(sc)
			h.clk.set(ts("07:59:30")) // plausible, before the due instant
			want := dropClockBack
			if stop {
				h.s.Stop()
				want = dropStillInHand
			}
			samples := h.clk.samples()
			h.release()
			h.waitDone(1)
			h.expect(1, lnDropped, reason(want), "level=warn", "due=2026-11-30T08:00:00Z")
			h.expect(1, lnDropped)
			h.expect(0, lnSelected)
			if after := snapScene(sc); after != before {
				t.Errorf("state, timers or ticket changed: %+v -> %+v", before, after)
			}
			if len(ft.timers) != 0 {
				t.Errorf("%d delayed steps scheduled", len(ft.timers))
			}
			if _, calls := dev.state(); len(calls) != 0 {
				t.Errorf("device calls %v", calls)
			}
			if n := h.clk.samples() - samples; (stop && n != 0) || (!stop && n != 1) {
				t.Errorf("worker took %d samples", n)
			}
		})
	}
}

func TestSchedulerAC8_SelectedBehindBlockedManualWorkAppliesLate(t *testing.T) {
	dev := newRecordingDevice("A")
	sc := newSchedScene(t, "P", []Controllable{dev})
	h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 2, 0, at("08:00")))
	h.begin()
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
	h.begin()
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
	for _, cancelled := range []bool{false, true} {
		t.Run(map[bool]string{false: "Stop", true: "context cancelled"}[cancelled], func(t *testing.T) {
			testTeardownWithBlockedDevice(t, cancelled)
		})
	}
}

func testTeardownWithBlockedDevice(t *testing.T, cancelled bool) {
	a := newRecordingDevice("A")
	b := newRecordingDevice("B")
	sc := newSchedScene(t, "P", []Controllable{a, b},
		SceneStateConfig{Name: "Off", Actions: []string{"off:A", "off:B"}},
		SceneStateConfig{Name: "On", Actions: []string{"on:A", "on:B"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h := newSchedHarness(t, ts("07:58"), harnessOpt{ctx: ctx},
		srule(t, sc, 1, 0, at("07:59")),
		srule(t, sc, 0, 0, at("08:00")))
	h.begin()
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
		if cancelled {
			cancel()
			<-h.s.Done() // the context's stop has entered the stopped phase
		} else {
			h.s.Stop()
		}
		sc.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Stop/Close waited for the blocked device call")
	}
	if cancelled {
		// No caller waits for a cancellation's stop; its line follows.
		waitUntil(t, "the stop's drop line", func() bool { return h.logs.count(lnDropped) == 1 })
	}
	// AC17: Stop logged the queued occurrence once, without waiting.
	h.expect(1, lnDropped, "due=2026-11-30T08:00:00Z", reason(dropStillQueued))

	close(a.release)
	// Join the worker: it has exited, so nothing more can be processed.
	joined := make(chan struct{})
	go func() { h.s.workers.Wait(); close(joined) }()
	select {
	case <-joined:
	case <-time.After(5 * time.Second):
		t.Fatal("the worker did not exit after the blocked call returned")
	}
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
	h.begin()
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
	h.begin()
	h.pauseTakes(pauseAll)
	h.tickAt("08:00")
	h.s.mu.Lock()
	n := len(h.s.queues[sc].items)
	h.s.mu.Unlock()
	if n > scheduleQueueCap {
		t.Errorf("queue length %d exceeds the cap %d", n, scheduleQueueCap)
	}
	h.expect(4, lnDropped, reason(dropOverflow), "level=warn")
	// The oldest (first four in due/config order) were dropped, each once.
	for i := 1; i <= scheduleQueueCap+4; i++ {
		want := 0
		if i <= 4 {
			want = 1
		}
		h.expect(want, lnDropped, reason(dropOverflow), fmt.Sprintf(`entry="#%d 08:00"`, i), "scene=P", "state=On", "due=2026-11-30T08:00:00Z")
	}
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
	h.begin()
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
	h.begin()
	h.tickAt("08:00")
	h.waitDone(2)
	_, calls := l.state()
	bri, _ := l.GetBrightness()
	if len(calls) != 2 || calls[1] != fmt.Sprintf("brightness:%d", bri) {
		t.Errorf("calls %v brightness %d: the last write must win", calls, bri)
	}
	for _, w := range []string{"brightness:10", "brightness:20"} {
		if n := strings.Count(fmt.Sprint(calls), w); n != 1 {
			t.Errorf("calls %v: %s written %d times, want once", calls, w, n)
		}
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
		h.begin()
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
		h.begin()
		h.tickAt("2025-11-30 07:59")
		h.tickAt("2025-11-30 08:00")
		if s := h.s.Status(); s != ScheduleStatusWaitingForClock {
			t.Errorf("status %q", s)
		}
		if n := h.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusWaitingForClock {
			t.Errorf("Next = %+v, want none, waiting for clock", n)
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
	h.begin()
	h.tickAt("10:00")
	h.clk.set(ts("07:00")) // read before the loop samples
	n := h.s.Next(sc)
	if !n.At.Equal(ts("10:30")) || n.StateIndex != 2 || n.Status != ScheduleStatusClockWentBack {
		t.Errorf("Next = %+v, want 10:30 state 2 with the rewind status", n)
	}
	h.tick()
	if n2 := h.s.Next(sc); !n2.At.Equal(ts("10:30")) {
		t.Errorf("Next after the loop's sample = %+v", n2)
	}
}

func TestSchedulerAC12_NextReportsFarOneTimeAndOnlyFromOff(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("10:00"), harnessOpt{},
		srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", Date: "2028-06-01"}))
	h.begin()
	if n := h.s.Next(sc); !n.At.Equal(ts("2028-06-01 08:00")) {
		t.Errorf("one-time date beyond 366 days: Next = %+v", n)
	}
	sc2 := newSchedScene(t, "Q", []Controllable{newRecordingDevice("B")})
	sc2.Activate(1) // not at state 0: the entry is still the next attempt
	h2 := newSchedHarness(t, ts("10:00"), harnessOpt{},
		srule(t, sc2, 2, 0, app.ScheduleEntry{At: "11:00", OnlyFromOff: true}),
		srule(t, sc2, 1, 0, at("12:00")))
	h2.begin()
	if n := h2.s.Next(sc2); !n.At.Equal(ts("11:00")) || n.StateIndex != 2 || n.Status != "" {
		t.Errorf("OnlyFromOff entry: Next = %+v", n)
	}
	// Taken by a paused worker: still reported, while eligible.
	h2.pauseTakes(pauseAll)
	h2.tickAt("11:00")
	h2.awaitTaken()
	h2.clk.set(ts("11:03"))
	if n := h2.s.Next(sc2); !n.At.Equal(ts("11:00")) || n.StateIndex != 2 {
		t.Errorf("in hand: Next = %+v, want 11:00 state 2", n)
	}
	h2.pauseTakes(nil)
	h2.release()
	h2.waitDone(1)
	h2.expect(1, lnSkipped)
	if n := h2.s.Next(sc2); !n.At.Equal(ts("12:00")) {
		t.Errorf("after the skip: Next = %+v, want 12:00", n)
	}
	if n := h2.s.Next(sc); !n.At.IsZero() {
		t.Errorf("a scene without rules: Next = %+v", n)
	}
}

func TestSchedulerAC12_DueNotYetHandedOverIsReported(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("07:50"), harnessOpt{}, srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", Date: "2026-11-30"}))
	h.begin()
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
		h.begin()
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
	h.begin()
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
	h.begin()
	h.pauseTakes(pauseAll)
	// Review item 14 and review 2: the read's clock sample must be taken with
	// the scheduler mutex held by the read itself: after Next has taken it
	// (hookNextLocked), and with the mutex held. Every sample outside the
	// loop's scan is checked, with no sleeps: the hooks order the read
	// against the scan.
	var readLocked, inScan atomic.Bool
	var readSamples, badSamples atomic.Int32
	h.s.now = func() time.Time {
		if !inScan.Load() {
			readSamples.Add(1)
			held := !h.s.mu.TryLock()
			if !held {
				h.s.mu.Unlock()
			}
			if !readLocked.Load() || !held {
				badSamples.Add(1)
			}
		}
		return h.clk.now()
	}
	h.s.hookNextLocked = func() { readLocked.Store(true) }

	// Uncontended: nobody else holds the mutex, so a sample taken without
	// it would see it free.
	h.clk.set(ts("07:59:30"))
	if n := h.s.Next(sc); !n.At.Equal(ts("08:00")) || n.Status != "" {
		t.Errorf("uncontended Next = %+v, want 08:00", n)
	}
	if readSamples.Load() != 1 || badSamples.Load() != 0 {
		t.Errorf("uncontended read: %d samples, %d of them without the read holding the mutex", readSamples.Load(), badSamples.Load())
	}

	// Overlapping the loop's scan: the read starts (hookNextLock) while the
	// loop holds the mutex, before the loop's 08:02 sample.
	readLocked.Store(false)
	readSamples.Store(0)
	h.clk.set(ts("08:01:59"))
	h.s.mu.Lock() // the loop holds the mutex for its scan
	atLock := make(chan struct{})
	h.s.hookNextLock = func() { close(atLock) }
	got := make(chan sceneNextAttempt)
	go func() { got <- h.s.Next(sc) }()
	<-atLock // the read has started and is about to take the mutex
	if readLocked.Load() {
		t.Error("the read took the mutex while the loop held it")
	}
	before := h.clk.samples()
	h.clk.set(ts("08:02"))
	inScan.Store(true)
	h.s.tickLocked(h.s.now().Round(0)) // queues 08:00 and advances the mark
	inScan.Store(false)
	h.s.unlockAndWrite()
	n := <-got
	if readSamples.Load() != 1 || badSamples.Load() != 0 {
		t.Errorf("read samples %d, %d of them without the read holding the mutex", readSamples.Load(), badSamples.Load())
	}
	if !n.At.Equal(ts("08:00")) || n.Status != "" {
		t.Errorf("Next = %+v, want 08:00 and no rewind (the read sampled before locking?)", n)
	}
	if h.clk.samples() != before+2 {
		t.Errorf("%d samples, want the scan's and the read's", h.clk.samples()-before)
	}
	h.awaitTaken()
}

func TestSchedulerAC12_LongRewindReadBeforeAndAfterLoop(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	h := newSchedHarness(t, ts("08:01"), harnessOpt{}, srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", Date: "2026-11-28"}))
	h.begin()
	h.tickAt("08:02")
	h.clk.set(ts("2026-11-28 07:59"))
	if n := h.s.Next(sc); !n.At.IsZero() || n.Status != ScheduleStatusClockWentBack {
		t.Errorf("before the loop: Next = %+v, want none with the rewind status", n)
	}
	h.tick()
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
	h.begin()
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
	h2.begin()
	if n := h2.s.Next(sc); n.Status != ScheduleStatusWaitingForClock || !n.At.IsZero() {
		t.Errorf("implausible start: %+v", n)
	}
	st.Waiting = true
	h3 := newSchedHarness(t, ts("2025-01-01 07:00"), harnessOpt{inherited: &st}, r)
	h3.begin()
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
	}, time.UTC, nil, log.New(nil), nil)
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
		h.begin()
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
		h.begin()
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
			h.begin()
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
		h.begin()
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
		h.begin()
		h.pauseTakes(pauseAll)
		h.tickAt("08:00")
		h.awaitTaken()
		sc.Close()
		h.release()
		h.waitDone(1)
		h.expect(1, append([]string{lnDropped, "level=warn", reason(dropSceneClosed)}, fields("On", "#1 08:00", "2026-11-30T08:00:00Z")...)...)
		h.expect(1, lnDropped)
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
	s := newSceneScheduler([]sceneScheduleRule{srule(t, sc, 1, 0, at("08:00"))}, time.UTC, nil, logs.logger(), nil)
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
	s.Start(ctx)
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
	empty := newSceneScheduler(nil, time.UTC, nil, log.New(nil), nil)
	empty.now = clk.now
	empty.Start(context.Background())
	if empty.Status() != "" {
		t.Errorf("empty scheduler status %q", empty.Status())
	}
	empty.Stop()
	<-empty.Done()
}

// ---------------------------------------------------------------- review

// Finding 1: the inherited clock state is installed at construction, so a
// generation stopped before it started hands it on unchanged.
func TestSchedulerReloadStoppedBeforeStart(t *testing.T) {
	t.Run("mark", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		clk := &schedClock{}
		r := srule(t, sc, 1, 0, at("08:00"))
		a := newSchedHarness(t, ts("07:59"), harnessOpt{clk: clk}, r)
		a.begin()
		a.tickAt("08:00")
		a.waitDone(1)
		a.tickAt("08:02")
		stA := a.s.Stop()
		if !stA.Mark.Equal(ts("08:02")) {
			t.Fatalf("A's mark %v", stA.Mark)
		}
		clk.set(ts("07:59")) // the clock goes back
		b := newSchedHarness(t, ts("07:59"), harnessOpt{clk: clk, inherited: &stA}, r)
		stB := b.s.Stop() // reloaded again before B started
		if stB != stA {
			t.Fatalf("B, stopped before Start, returned %+v, want the inherited %+v", stB, stA)
		}
		b.s.Start(context.Background()) // a late Start is a no-op
		c := newSchedHarness(t, ts("07:59"), harnessOpt{clk: clk, inherited: &stB}, r)
		c.begin()
		for _, s := range []string{"08:00", "08:01", "08:02"} {
			c.tickAt(s)
		}
		if c.handed() != 0 || b.handed() != 0 {
			t.Errorf("08:00 handed over again after the chained reload (B %d, C %d)", b.handed(), c.handed())
		}
		if got := a.logs.count(lnSelected) + b.logs.count(lnSelected) + c.logs.count(lnSelected); got != 1 {
			t.Errorf("%d selections across the generations, want 1", got)
		}
	})
	t.Run("waiting", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		clk := &schedClock{}
		rules := []sceneScheduleRule{srule(t, sc, 1, 0, at("08:00")), srule(t, sc, 2, 0, at("07:58"))}
		a := newSchedHarness(t, ts("08:01"), harnessOpt{clk: clk}, rules...)
		a.begin()
		a.tickAt("08:02")
		a.tickAt("2025-06-01 08:02")
		stA := a.s.Stop()
		if !stA.Waiting {
			t.Fatalf("A's state %+v", stA)
		}
		b := newSchedHarness(t, ts("2025-06-01 08:02"), harnessOpt{clk: clk, inherited: &stA}, rules...)
		if stB := b.s.Stop(); stB != stA {
			t.Fatalf("B returned %+v, want %+v", stB, stA)
		}
		// Still implausible: C keeps waiting.
		c := newSchedHarness(t, ts("2025-06-01 08:03"), harnessOpt{clk: clk, inherited: &stA}, rules...)
		c.begin()
		if s := c.s.Status(); s != ScheduleStatusWaitingForClock {
			t.Errorf("C status %q, want waiting", s)
		}
		stC := c.s.Stop()
		// Recovered below the old mark: D starts from now (waiting wins).
		d := newSchedHarness(t, ts("07:59"), harnessOpt{clk: clk, inherited: &stC}, rules...)
		d.begin()
		d.tickAt("08:00")
		d.waitDone(1)
		d.expect(1, lnSelected, "due=2026-11-30T08:00:00Z")
		d.expect(0, lnSelected, "07:58")
	})
	t.Run("nothing inherited, never started", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		r := srule(t, sc, 1, 0, at("08:00"))
		a := newSchedHarness(t, ts("07:00"), harnessOpt{}, r)
		st := a.s.Stop()
		if st != (scheduleClockState{}) {
			t.Fatalf("never started: %+v, want the zero state", st)
		}
		// The zero state is "no baseline": the next one starts from now.
		b := newSchedHarness(t, ts("08:00:30"), harnessOpt{inherited: &st}, r)
		b.begin()
		if cs := b.clockState(); !cs.Mark.Equal(ts("08:00:30")) || cs.Waiting {
			t.Errorf("after the zero state: %+v, want mark now", cs)
		}
		b.tickAt("08:01")
		if b.handed() != 0 {
			t.Error("an occurrence before the start was handed over")
		}
	})
}

// Finding 2: a cancelled context is a Stop, checked before the first sample,
// before every scan and at admission.
func TestSchedulerCancelledContext(t *testing.T) {
	noAfterCtx := func(h *schedHarness) {
		// Only the inline checks: the AfterFunc never fires.
		h.s.afterCtx = func(context.Context, func()) func() bool { return func() bool { return true } }
	}
	t.Run("already cancelled at Start", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		logs := &logCapture{}
		clk := &schedClock{}
		clk.set(ts("07:59"))
		s := newSceneScheduler([]sceneScheduleRule{srule(t, sc, 1, 0, at("08:00"))}, time.UTC, nil, logs.logger(), nil)
		s.now = clk.now
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		s.Start(ctx)
		if n := clk.samples(); n != 0 {
			t.Errorf("%d clock samples after a cancelled Start", n)
		}
		if st := s.Status(); st != ScheduleStatusNotRunning {
			t.Errorf("status %q", st)
		}
		select {
		case <-s.Done():
		default:
			t.Error("Done not closed")
		}
		if logs.count(`msg="scene scheduler stopped"`) != 1 {
			t.Errorf("no stop line:\n%s", logs)
		}
	})
	t.Run("cancelled before a scan", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		ctx, cancel := context.WithCancel(context.Background())
		h := newSchedHarness(t, ts("07:59"), harnessOpt{ctx: ctx}, srule(t, sc, 1, 0, at("08:00")))
		noAfterCtx(h)
		h.begin()
		cancel()
		samples := h.clk.samples()
		h.clk.set(ts("08:00"))
		if _, _, ok := h.s.tick(); ok {
			t.Error("tick ran after the cancellation")
		}
		if h.clk.samples() != samples || h.handed() != 0 {
			t.Errorf("samples %d, handed %d after the cancellation", h.clk.samples()-samples, h.handed())
		}
		if st := h.s.Status(); st != ScheduleStatusNotRunning {
			t.Errorf("status %q", st)
		}
		h.expect(1, `msg="scene scheduler stopped"`)
	})
	t.Run("admission refuses once cancelled", func(t *testing.T) {
		dev := newRecordingDevice("A")
		sc := newSchedScene(t, "P", []Controllable{dev})
		ctx, cancel := context.WithCancel(context.Background())
		h := newSchedHarness(t, ts("07:59"), harnessOpt{ctx: ctx},
			srule(t, sc, 1, 0, at("08:00")),
			srule(t, sc, 2, 0, at("08:00")))
		noAfterCtx(h)
		h.begin()
		h.pauseTakes(pauseAll)
		h.tickAt("08:00")
		h.awaitTaken()
		cancel()
		samples := h.clk.samples()
		h.release()
		h.waitDone(1)
		h.expect(1, lnDropped, reason(dropStillInHand), "state=On")
		h.expect(1, lnDropped, reason(dropStillQueued), "state=Two")
		h.expect(2, lnDropped)
		h.expect(0, lnSelected)
		if h.clk.samples() != samples || sc.CurrentState() != 0 {
			t.Errorf("admission sampled (%d) or selected (%d) after the cancellation", h.clk.samples()-samples, sc.CurrentState())
		}
		if _, calls := dev.state(); len(calls) != 0 {
			t.Errorf("device calls %v", calls)
		}
		if st := h.s.Status(); st != ScheduleStatusNotRunning {
			t.Errorf("status %q", st)
		}
		h.s.Stop()
		h.expect(2, lnDropped) // a later Stop logs nothing more
		h.expect(1, `msg="scene scheduler stopped"`)
	})
	t.Run("loop: cancellation with a wake ready", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		logs := &logCapture{}
		clk := &schedClock{}
		clk.set(ts("07:59"))
		s := newSceneScheduler([]sceneScheduleRule{srule(t, sc, 1, 0, at("08:00"))}, time.UTC, nil, logs.logger(), nil)
		s.now = clk.now
		s.afterCtx = func(context.Context, func()) func() bool { return func() bool { return true } }
		timers := make(chan func(), 4)
		s.afterFunc = func(d time.Duration, f func()) func() {
			timers <- f
			return func() {}
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.Start(ctx)
		f := <-timers
		cancel()
		clk.set(ts("08:00"))
		f() // the wake is ready together with the cancellation
		select {
		case <-s.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("the loop did not stop")
		}
		if logs.count(lnSelected) != 0 || s.handed != 0 {
			t.Errorf("an occurrence was handed over after the cancellation:\n%s", logs)
		}
	})
	t.Run("no rules", func(t *testing.T) {
		s := newSceneScheduler(nil, time.UTC, nil, log.New(nil), nil)
		ctx, cancel := context.WithCancel(context.Background())
		s.Start(ctx)
		if st := s.Status(); st != "" {
			t.Errorf("status %q", st)
		}
		cancel()
		select {
		case <-s.Done():
		case <-time.After(5 * time.Second):
			t.Fatal("a scheduler without rules did not stop on cancellation")
		}
		waitUntil(t, "stopped", func() bool { return s.Status() == ScheduleStatusNotRunning })
	})
}

// Finding 3: an outcome a worker decided before its FIFO wait is logged
// before Stop returns, exactly once, even when the worker is paused between
// the decision and its line.
func TestSchedulerStopWaitsForDecidedOutcome(t *testing.T) {
	cases := []struct {
		kind  string
		line  []string
		setup func(h *schedHarness, sc *Scene)
	}{
		{outcomeSelected, []string{lnSelected}, func(*schedHarness, *Scene) {}},
		{outcomeSkipped, []string{lnSkipped}, func(_ *schedHarness, sc *Scene) { sc.Activate(2) }},
		{outcomeDropped, []string{lnDropped, reason(dropTooLate)}, func(h *schedHarness, _ *Scene) { h.clk.set(ts("08:06")) }},
		{outcomeClosed, []string{lnDropped, reason(dropSceneClosed)}, func(_ *schedHarness, sc *Scene) { sc.Close() }},
	}
	for _, c := range cases {
		t.Run(c.kind, func(t *testing.T) {
			dev := newRecordingDevice("A")
			sc := newSchedScene(t, "P", []Controllable{dev})
			h := newSchedHarness(t, ts("07:59"), harnessOpt{}, srule(t, sc, 1, 0, app.ScheduleEntry{At: "08:00", OnlyFromOff: true}))
			decided := make(chan string, 1)
			proceed := make(chan struct{})
			h.s.hookBeforeLog = func(_ *scheduleItem, kind string) {
				decided <- kind
				<-proceed
			}
			stopWaiting := make(chan struct{})
			h.s.hookStopWait = func() { close(stopWaiting) }
			h.begin()
			h.pauseTakes(pauseAll)
			h.tickAt("08:00")
			h.awaitTaken()
			c.setup(h, sc)
			h.pauseTakes(nil)
			h.release()
			if kind := <-decided; kind != c.kind {
				t.Fatalf("decided %q, want %q", kind, c.kind)
			}
			h.expect(0, c.line...) // paused before its line
			stopped := make(chan struct{})
			var linesAtReturn int
			go func() {
				h.s.Stop()
				linesAtReturn = h.logs.count(c.line...)
				close(stopped)
			}()
			select {
			case <-stopWaiting: // Stop is waiting for the decided line
			case <-stopped:
				t.Fatalf("Stop returned while a decided outcome was not yet logged (%d lines)", linesAtReturn)
			}
			close(proceed)
			<-stopped
			if linesAtReturn != 1 {
				t.Errorf("%d %s lines when Stop returned, want 1", linesAtReturn, c.kind)
			}
			h.waitDone(1)
			h.expect(1, c.line...)
			drops := 0
			if c.line[0] == lnDropped {
				drops = 1
			}
			h.expect(drops, lnDropped) // the worker's line only; Stop added none
			h.expect(0, lnDropped, reason(dropStillInHand))
		})
	}
}

// Finding 9: the sleep after a reset is computed from the new mark; during a
// short rewind it targets the first occurrence after the old mark; the loop
// subtracts its processing time when arming.
func TestSchedulerTimerAroundRewinds(t *testing.T) {
	t.Run("after a reset", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("08:00:30"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin()
		h.tickAt("08:01")
		if d := h.tickAt("2026-11-28 07:59:59"); d != time.Second {
			t.Errorf("sleep after the reset %v, want 1s (08:00 after the new mark)", d)
		}
		h.expect(1, lnRewind25)
	})
	t.Run("short rewind, occurrence after the old mark is near", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:59:00"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")))
		h.begin()
		h.tickAt("07:59:55")
		if d := h.tickAt("07:59:50"); d != 10*time.Second {
			t.Errorf("sleep during a short rewind %v, want 10s", d)
		}
	})
	t.Run("short rewind, occurrence before the old mark is skipped", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, ts("07:59:00"), harnessOpt{}, srule(t, sc, 1, 0, at("08:00")), srule(t, sc, 1, 1, at("08:01")))
		h.begin()
		h.tickAt("08:00:05")
		h.waitDone(1)
		if d := h.tickAt("07:59:58"); d != scheduleMaxSleep {
			t.Errorf("sleep %v, want %v: 08:00 is at or before the mark and 08:01 is beyond the cap", d, scheduleMaxSleep)
		}
		if d := h.tickAt("08:00:50"); d != 10*time.Second {
			t.Errorf("sleep %v, want 10s to 08:01 (after the mark)", d)
		}
	})
	t.Run("processing time is subtracted", func(t *testing.T) {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		s := newSceneScheduler([]sceneScheduleRule{srule(t, sc, 1, 0, at("08:00"))}, time.UTC, nil, log.New(nil), nil)
		var mu sync.Mutex
		calls := 0
		s.now = func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			calls++
			if calls <= 2 { // the start's and the first wake's samples
				return ts("07:59:50")
			}
			return ts("07:59:53") // read when arming: 3 s went by
		}
		armed := make(chan time.Duration, 4)
		s.afterFunc = func(d time.Duration, f func()) func() {
			armed <- d
			return func() {}
		}
		s.Start(context.Background())
		defer s.Stop()
		if d := <-armed; d != 7*time.Second {
			t.Errorf("armed %v, want 7s (10s minus 3s of processing)", d)
		}
	})
}

// Finding 13: the plausibility threshold is the absolute instant
// 2026-01-01T00:00:00Z, whatever the controller's zone.
func TestSchedulerPlausibleFromIsAbsolute(t *testing.T) {
	waw := mustZone(t, "Europe/Warsaw")
	for _, c := range []struct {
		local     time.Time
		plausible bool
	}{
		{time.Date(2026, 1, 1, 0, 30, 0, 0, waw), false}, // 2025-12-31 23:30 UTC
		{time.Date(2026, 1, 1, 1, 0, 0, 0, waw), true},   // 2026-01-01 00:00 UTC
	} {
		sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
		h := newSchedHarness(t, c.local, harnessOpt{loc: waw}, srule(t, sc, 1, 0, at("08:00")))
		h.begin()
		want := ScheduleStatusWaitingForClock
		if c.plausible {
			want = ""
		}
		if st := h.s.Status(); st != want {
			t.Errorf("%s: status %q, want %q", c.local, st, want)
		}
	}
}

// Review finding 5: with only the context cancelled (no Stop), a worker
// that notices the cancellation stops the scheduler and owns the drop line
// of its item; Done must not close before that line is written, even when
// the loop exits first. So cancel plus waiting for Done is the same audit
// barrier as Stop.
func TestSchedulerDoneAfterCancellationDropsWritten(t *testing.T) {
	sc := newSchedScene(t, "P", []Controllable{newRecordingDevice("A")})
	logs := &logCapture{}
	clk := &schedClock{}
	clk.set(ts("07:59"))
	s := newSceneScheduler([]sceneScheduleRule{
		srule(t, sc, 1, 0, at("08:00")),
		srule(t, sc, 2, 0, at("08:00")),
	}, time.UTC, nil, logs.logger(), nil)
	s.now = clk.now
	// The context callback is gated: it never calls Stop, so only the
	// worker's own check notices the cancellation.
	s.afterCtx = func(context.Context, func()) func() bool { return func() bool { return true } }
	timers := make(chan func(), 16)
	s.afterFunc = func(d time.Duration, f func()) func() {
		timers <- f
		return func() {}
	}
	taken := make(chan struct{})
	releaseTaken := make(chan struct{})
	s.hookTaken = func(*scheduleItem) {
		close(taken)
		<-releaseTaken
	}
	decided := make(chan string, 1)
	releaseLog := make(chan struct{})
	s.hookBeforeLog = func(_ *scheduleItem, kind string) {
		decided <- kind
		<-releaseLog
	}
	ctx, cancel := context.WithCancel(context.Background())
	s.Start(ctx)
	t.Cleanup(func() { s.Stop() })
	f := <-timers
	clk.set(ts("08:00"))
	f()
	<-taken
	cancel()
	close(releaseTaken)
	if kind := <-decided; kind != outcomeDropped {
		t.Fatalf("decided %q, want %q", kind, outcomeDropped)
	}
	// The worker is paused before its line; the loop can exit now.
	select {
	case <-s.Done():
		t.Errorf("Done closed before the stop drops were written:\n%s", logs)
	case <-time.After(200 * time.Millisecond):
	}
	close(releaseLog)
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done did not close after the drops were written")
	}
	if n := logs.count(lnDropped, reason(dropStillInHand)); n != 1 {
		t.Errorf("%d in-hand drop lines when Done closed, want 1:\n%s", n, logs)
	}
	if n := logs.count(lnDropped, reason(dropStillQueued)); n != 1 {
		t.Errorf("%d queued drop lines when Done closed, want 1:\n%s", n, logs)
	}
	if n := logs.count(`msg="scene scheduler stopped"`); n != 1 {
		t.Errorf("%d stop lines, want 1", n)
	}
}
