package swkit

import (
	"bytes"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/log"
)

// ---- fake clock: injectable now and afterFunc ----

// aoClock is a manual clock whose AfterFunc timers fire only when the test
// advances it. Advance runs due callbacks synchronously, in due order, with
// the clock set to each one's due time; TakeDue advances and hands the due
// callbacks to the test instead, to run (or hold at a barrier) as it likes.
type aoClock struct {
	mu     sync.Mutex
	now    time.Time
	start  time.Time
	seq    int
	timers []*aoTimer
}

type aoTimer struct {
	at  time.Time
	seq int
	f   func()
}

func newAOClock() *aoClock {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return &aoClock{now: t0, start: t0}
}

func (c *aoClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Since is the time since the clock's start.
func (c *aoClock) Since() time.Duration { return c.Now().Sub(c.start) }

// At returns the absolute time of offset d from the clock's start.
func (c *aoClock) At(d time.Duration) time.Time { return c.start.Add(d) }

func (c *aoClock) AfterFunc(d time.Duration, f func()) func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	t := &aoTimer{at: c.now.Add(d), seq: c.seq, f: f}
	c.timers = append(c.timers, t)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		for i, x := range c.timers {
			if x == t {
				c.timers = append(c.timers[:i], c.timers[i+1:]...)
				return
			}
		}
	}
}

// popDueLocked removes and returns the earliest timer due at or before t.
func (c *aoClock) popDueLocked(t time.Time) *aoTimer {
	best := -1
	for i, x := range c.timers {
		if x.at.After(t) {
			continue
		}
		if best < 0 || x.at.Before(c.timers[best].at) || (x.at.Equal(c.timers[best].at) && x.seq < c.timers[best].seq) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	x := c.timers[best]
	c.timers = append(c.timers[:best], c.timers[best+1:]...)
	return x
}

// Advance moves the clock by d, firing due timers synchronously in order.
func (c *aoClock) Advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	c.AdvanceTo(target)
}

// AdvanceTo moves the clock to t (absolute), firing due timers.
func (c *aoClock) AdvanceTo(target time.Time) {
	for {
		c.mu.Lock()
		x := c.popDueLocked(target)
		if x == nil {
			if target.After(c.now) {
				c.now = target
			}
			c.mu.Unlock()
			return
		}
		if x.at.After(c.now) {
			c.now = x.at
		}
		c.mu.Unlock()
		x.f()
	}
}

// TakeDue moves the clock by d and returns the callbacks now due, in due
// order, without running them.
func (c *aoClock) TakeDue(d time.Duration) []func() {
	c.mu.Lock()
	defer c.mu.Unlock()
	target := c.now.Add(d)
	var fs []func()
	for x := c.popDueLocked(target); x != nil; x = c.popDueLocked(target) {
		fs = append(fs, x.f)
	}
	c.now = target
	return fs
}

// NextDue is the due time of the earliest scheduled timer (false if none).
func (c *aoClock) NextDue() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var best time.Time
	for i, x := range c.timers {
		if i == 0 || x.at.Before(best) {
			best = x.at
		}
	}
	return best, len(c.timers) > 0
}

// HasTimerAt reports whether a timer is scheduled exactly at t.
func (c *aoClock) HasTimerAt(t time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, x := range c.timers {
		if x.at.Equal(t) {
			return true
		}
	}
	return false
}

// Pending counts scheduled timers.
func (c *aoClock) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// waitFor polls cond until it holds; it fails the test after 5 s of real
// time. It only synchronises with goroutines; no result depends on timing.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(200 * time.Microsecond)
	}
}

// recv waits for a value on ch (bounded by 5 s real time).
func recv[T any](t *testing.T, what string, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
		var zero T
		return zero
	}
}

// notReturned fails the test if ch is closed within a short real-time wait.
// It shows that a call is blocked; it cannot make a passing test fail by
// timing, only miss a bug on a heavily loaded machine.
func notReturned(t *testing.T, what string, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
		t.Fatalf("%s returned early", what)
	case <-time.After(50 * time.Millisecond):
	}
}

// ---- thread-safe log buffer ----

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// ---- harness ----

type aoHarness struct {
	t   *testing.T
	clk *aoClock
	c   *autoOffController
	tc  *timedController
	log *syncBuffer
}

func newAOHarness(t *testing.T, enabled bool) *aoHarness {
	t.Helper()
	buf := &syncBuffer{}
	logger := log.New(buf)
	clk := newAOClock()
	c := newAutoOffController(logger, enabled)
	c.now = clk.Now
	c.afterFunc = clk.AfterFunc
	tc := newTimedController(logger)
	tc.afterFunc = clk.AfterFunc
	tc.autoOff = c
	return &aoHarness{t: t, clk: clk, c: c, tc: tc, log: buf}
}

// digital returns a member on a new fake digital output.
func (h *aoHarness) digital(name, output string, initial bool) *testPowerMember {
	out := newFakeDigitalOutput(output, initial)
	out.SetClock(h.clk.Now)
	return &testPowerMember{name: name, out: out, c: h.c}
}

// digitalOn returns a member sharing out.
func (h *aoHarness) digitalOn(name string, out *fakeDigitalOutput) *testPowerMember {
	return &testPowerMember{name: name, out: out, c: h.c}
}

// analog returns an analog-only member on a new 0-100 fake analog output.
func (h *aoHarness) analog(name, output string, initial int) *testLevelMember {
	out := newFakeAnalogOutput(output, 0, 100, initial)
	out.SetClock(h.clk.Now)
	return &testLevelMember{name: name, out: out, c: h.c, onLevel: 100}
}

func (h *aoHarness) analogOn(name string, out *fakeAnalogOutput) *testLevelMember {
	return &testLevelMember{name: name, out: out, c: h.c, onLevel: 100}
}

func dspec(m *testPowerMember, period time.Duration) autoOffMemberSpec {
	return autoOffMemberSpec{Member: m, Period: period, PowerOutput: m.out.String(), Driver: "fake"}
}

func aspec(m *testLevelMember, period time.Duration) autoOffMemberSpec {
	return autoOffMemberSpec{Member: m, Period: period, PowerOutput: m.out.String(), Driver: "fake", AnalogOnly: true}
}

func (h *aoHarness) setEntries(specs ...autoOffMemberSpec) []string {
	return h.c.setEntries(specs)
}

// entry returns m's entry (whether or not enabled).
func (h *aoHarness) entry(m autoOffMember) *autoOffEntry {
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	return h.c.byMember[m]
}

// deadlineIn is the running deadline of m's output relative to the clock's
// start, or -1 if none.
func (h *aoHarness) deadlineIn(m autoOffMember) time.Duration {
	at, ok := h.c.deadlineOf(m)
	if !ok {
		return -1
	}
	return at.Sub(h.clk.start)
}

func (h *aoHarness) wantDeadline(m autoOffMember, want time.Duration) {
	h.t.Helper()
	if got := h.deadlineIn(m); got != want {
		h.t.Fatalf("deadline of %s = %v, want %v (-1 = none) at t=%v", m.Name(), got, want, h.clk.Since())
	}
}

// observe runs one observation read of m's entry, as the reader would.
func (h *aoHarness) observe(m autoOffMember) {
	h.c.observe(h.t.Context(), h.entry(m))
}

// isClosed reports the controller's closed flag.
func (h *aoHarness) isClosed() bool {
	h.c.mu.Lock()
	defer h.c.mu.Unlock()
	return h.c.closed
}

func (h *aoHarness) warnCount(substr string) int {
	n := 0
	for _, line := range strings.Split(h.log.String(), "\n") {
		if strings.Contains(line, "WARN") && strings.Contains(line, substr) {
			n++
		}
	}
	return n
}

// history formats writes as "on@0s off@10s" relative to the clock's start.
func history[T comparable](clk *aoClock, ws []fakeWrite[T], format func(T) string) string {
	parts := make([]string, 0, len(ws))
	for _, w := range ws {
		parts = append(parts, fmt.Sprintf("%s@%v", format(w.Value), w.At.Sub(clk.start)))
	}
	return strings.Join(parts, " ")
}

func onOff(v bool) string {
	if v {
		return "on"
	}
	return "off"
}

func (h *aoHarness) dhist(m *testPowerMember) string {
	return history(h.clk, m.out.Writes(), onOff)
}

func (h *aoHarness) ahist(m *testLevelMember) string {
	return history(h.clk, m.out.Writes(), func(v int) string { return fmt.Sprint(v) })
}

// ---- member test doubles (what step 5 builds on the real devices) ----

// testPowerMember is a digital member device: Controllable and Stateful,
// routing SetValue/Toggle through the controller when managed, as the real
// devices will.
type testPowerMember struct {
	name string
	out  *fakeDigitalOutput
	c    *autoOffController

	reading    atomic.Int32 // concurrent rawPowerState calls in progress
	maxReading atomic.Int32
	// shared, when set, also counts rawPowerState calls across members (to
	// see two devices of one driver read at the same time).
	shared *readConcurrency
}

// readConcurrency counts concurrent reads and their maximum.
type readConcurrency struct {
	cur, max atomic.Int32
}

func (r *readConcurrency) enter() {
	n := r.cur.Add(1)
	for {
		mx := r.max.Load()
		if n <= mx || r.max.CompareAndSwap(mx, n) {
			return
		}
	}
}

func (r *readConcurrency) leave() { r.cur.Add(-1) }

var (
	_ autoOffMember = (*testPowerMember)(nil)
	_ Controllable  = (*testPowerMember)(nil)
	_ Stateful      = (*testPowerMember)(nil)
)

func (m *testPowerMember) Name() string             { return m.name }
func (m *testPowerMember) powerWrite(on bool) error { return m.out.Set(on) }
func (m *testPowerMember) rawPowerState() (bool, error) {
	n := m.reading.Add(1)
	for {
		mx := m.maxReading.Load()
		if n <= mx || m.maxReading.CompareAndSwap(mx, n) {
			break
		}
	}
	defer m.reading.Add(-1)
	if m.shared != nil {
		m.shared.enter()
		defer m.shared.leave()
	}
	return m.out.GetState()
}
func (m *testPowerMember) GetState() (bool, error) { return m.out.GetState() }

// SetValue is the step-5 routing: through the controller when managed,
// straight to the output otherwise.
func (m *testPowerMember) SetValue(on bool) {
	if handled, _ := m.c.setPower(m, on); !handled {
		_ = m.out.Set(on)
	}
}

func (m *testPowerMember) Toggle() {
	if handled, _ := m.c.toggle(m); handled {
		return
	}
	if v, err := m.out.GetState(); err == nil {
		_ = m.out.Set(!v)
	}
}

// testLevelMember is an analog-only member device (level is power).
type testLevelMember struct {
	name string
	out  *fakeAnalogOutput
	c    *autoOffController

	mu      sync.Mutex
	last    int
	hasLast bool
	onLevel int
}

var (
	_ autoOffLevelMember = (*testLevelMember)(nil)
	_ Controllable       = (*testLevelMember)(nil)
)

func (m *testLevelMember) Name() string { return m.name }
func (m *testLevelMember) powerWrite(on bool) error {
	if on {
		return m.out.Set(m.restoreLevel())
	}
	return m.out.Set(m.out.min)
}
func (m *testLevelMember) rawPowerState() (bool, error) {
	v, err := m.out.GetState()
	return v > m.out.min, err
}
func (m *testLevelMember) rawLevel() (int, error) { return m.out.GetState() }
func (m *testLevelMember) levelRange() (int, int) { return m.out.GetMinMax() }
func (m *testLevelMember) writeLevel(native int, remember bool) error {
	if remember {
		m.rememberLevel(native)
	}
	return m.out.Set(native)
}
func (m *testLevelMember) restoreLevel() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.hasLast {
		return m.last
	}
	return m.onLevel
}
func (m *testLevelMember) rememberLevel(native int) {
	if native <= m.out.min {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.last, m.hasLast = native, true
}
func (m *testLevelMember) SetValue(on bool) { _, _ = m.c.setPower(m, on) }
func (m *testLevelMember) Toggle()          { _, _ = m.c.toggle(m) }

// sorted returns a sorted copy (for warning comparisons).
func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}
