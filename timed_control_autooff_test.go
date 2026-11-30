package swkit

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

// AC8: timed control and auto-off. A = auto-off period, T = set_for duration.

func TestAutoOffAC8_History(t *testing.T) {
	type call struct {
		at    time.Duration
		state bool
		d     time.Duration
	}
	for _, tt := range []struct {
		name    string
		initial bool
		a       time.Duration
		calls   []call
		want    string
	}{
		{"off, set_for(on), T<A", false, 20 * sec, []call{{0, true, 10 * sec}}, "on@0s off@10s"},
		{"off, set_for(on), A<T", false, 10 * sec, []call{{0, true, 20 * sec}}, "on@0s off@10s"},
		{"on, set_for(on), A<T: revert to on cancelled", true, 10 * sec, []call{{0, true, 20 * sec}}, "on@0s off@10s"},
		{"on, set_for(on), T<A: revert restarts the period", true, 20 * sec, []call{{0, true, 10 * sec}}, "on@0s on@10s off@30s"},
		{"on, set_for(off), A>T", true, 20 * sec, []call{{0, false, 10 * sec}}, "off@0s on@10s off@30s"},
		{"on, set_for(off), A<T", true, 5 * sec, []call{{0, false, 10 * sec}}, "off@0s on@10s off@15s"},
		{"off, set_for(on) twice, T<A", false, 20 * sec, []call{{0, true, 10 * sec}, {4 * sec, true, 10 * sec}}, "on@0s on@4s off@14s"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newAOHarness(t, true)
			m := h.digital("Fan", "fake|d_out|1", tt.initial)
			h.setEntries(dspec(m, tt.a))
			for _, c := range tt.calls {
				h.clk.AdvanceTo(h.clk.At(c.at))
				if err := h.tc.SetValueFor(m, c.state, c.d); err != nil {
					t.Fatal(err)
				}
			}
			h.clk.Advance(5 * time.Minute)
			if got := h.dhist(m); got != tt.want {
				t.Fatalf("writes = %q, want %q", got, tt.want)
			}
			if n := h.clk.Pending(); n != 0 {
				t.Fatalf("%d timers left", n)
			}
		})
	}
}

func TestAutoOffAC8_SameInstant(t *testing.T) {
	for _, revertFirst := range []bool{true, false} {
		name := "expiry first"
		if revertFirst {
			name = "revert first"
		}
		t.Run(name, func(t *testing.T) {
			h := newAOHarness(t, true)
			m := h.digital("Fan", "fake|d_out|1", false)
			h.setEntries(dspec(m, 10*sec))
			if err := h.tc.SetValueFor(m, true, 10*sec); err != nil {
				t.Fatal(err)
			}
			fs := h.clk.TakeDue(10 * sec)
			if len(fs) != 2 {
				t.Fatalf("%d callbacks due, want expiry and revert", len(fs))
			}
			expiry, revert := fs[0], fs[1] // the expiry timer was armed first
			if revertFirst {
				revert()
				expiry()
			} else {
				expiry()
				revert()
			}
			if got, want := h.dhist(m), "on@0s off@10s"; got != want {
				t.Fatalf("writes = %q, want %q (off once)", got, want)
			}
			h.wantDeadline(m, -1)
		})
	}
}

func TestAutoOffAC8_RevertAtBarrierWhileExpiryRuns(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	if err := h.tc.SetValueFor(m, true, 10*sec); err != nil {
		t.Fatal(err)
	}
	gate := m.out.BlockNextWrite()
	fs := h.clk.TakeDue(10 * sec)
	done := make(chan struct{})
	go func() { fs[0](); close(done) }() // expiry, inside its write
	<-gate.Entered()
	rev := make(chan struct{})
	go func() { fs[1](); close(rev) }() // revert, waiting for the slot
	gate.Release()
	<-done
	<-rev
	if got, want := h.dhist(m), "on@0s off@10s"; got != want {
		t.Fatalf("writes = %q, want %q (the revert writes nothing)", got, want)
	}
}

func TestAutoOffAC8_SetForWhileExpiryHoldsSlot(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	m.SetValue(true)

	gate := m.out.BlockNextWrite()
	fs := h.clk.TakeDue(10 * sec)
	go fs[0]()
	<-gate.Entered()
	res := make(chan error, 1)
	go func() { res <- h.tc.SetValueFor(m, true, 5*sec) }()
	gate.Release()
	if err := recv(t, "set_for", res); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(time.Minute)
	if got, want := h.dhist(m), "on@0s off@10s on@10s off@15s"; got != want {
		t.Fatalf("writes = %q, want %q (set_for runs after the expiry, revert at T)", got, want)
	}
}

func TestAutoOffAC8_LaggingDriverCapturesTrustedOn(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	m.out.SetLag(time.Minute)
	h.setEntries(dspec(m, time.Hour))
	m.SetValue(true)
	h.clk.Advance(1 * sec)
	if err := h.tc.SetValueFor(m, false, 10*sec); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(10 * sec)
	if got, want := h.dhist(m), "on@0s off@1s on@11s"; got != want {
		t.Fatalf("writes = %q, want %q (restores the trusted on)", got, want)
	}
}

func TestAutoOffAC8_UnknownPriorStateFails(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, time.Minute))
	m.out.SetReadError(errors.New("unreadable"))
	if err := h.tc.SetValueFor(m, false, 10*sec); err == nil {
		t.Fatal("set_for with an unknown prior state succeeded")
	}
	if n := m.out.Calls(); n != 0 {
		t.Fatalf("%d writes", n)
	}
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers", n)
	}
}

func TestAutoOffAC8_RevertSurvivesRejectedExpiry(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 5*sec))
	if err := h.tc.SetValueFor(m, true, 6*sec); err != nil {
		t.Fatal(err)
	}
	m.out.SetWriteError(errors.New("rejected"))
	h.clk.Advance(5 * sec) // expiry rejected, revert kept
	m.out.SetWriteError(nil)
	h.clk.Advance(1 * sec)
	if m.out.Hardware() {
		t.Fatal("revert at 6s did not switch off")
	}
	h.clk.Advance(time.Minute)
	if got, want := h.dhist(m), "on@0s off@6s"; got != want {
		t.Fatalf("writes = %q, want %q", got, want)
	}
}

func TestAutoOffAC8_RejectedSetFor(t *testing.T) {
	t.Run("first registers no revert", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", false)
		h.setEntries(dspec(m, time.Minute))
		m.out.SetWriteError(errors.New("rejected"))
		if err := h.tc.SetValueFor(m, true, 10*sec); err == nil {
			t.Fatal("rejected set_for returned no error")
		}
		if h.c.pendingRevertOf(h.entry(m)) != nil || h.clk.Pending() != 0 {
			t.Fatal("revert registered for a rejected write")
		}
	})
	t.Run("replacement keeps the earlier revert", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", false)
		h.setEntries(dspec(m, time.Minute))
		if err := h.tc.SetValueFor(m, true, 10*sec); err != nil {
			t.Fatal(err)
		}
		h.clk.Advance(2 * sec)
		m.out.SetWriteError(errors.New("rejected"))
		if err := h.tc.SetValueFor(m, true, 30*sec); err == nil {
			t.Fatal("rejected replacement returned no error")
		}
		m.out.SetWriteError(nil)
		h.clk.Advance(8 * sec)
		if got, want := h.dhist(m), "on@0s off@10s"; got != want {
			t.Fatalf("writes = %q, want %q (earlier revert at 10s)", got, want)
		}
	})
}

func TestAutoOffAC8_SharedOutputExpiryRemovesRevert(t *testing.T) {
	h := newAOHarness(t, true)
	a := h.digital("A", "fake|d_out|1", true)
	b := h.digitalOn("B", a.out)
	h.setEntries(dspec(a, 5*sec), dspec(b, 0))
	if err := h.tc.SetValueFor(a, false, 10*sec); err != nil { // revert to on at 10
		t.Fatal(err)
	}
	h.clk.Advance(2 * sec)
	b.SetValue(true) // deadline 7
	h.clk.Advance(time.Minute)
	if got, want := h.dhist(a), "off@0s on@2s off@7s"; got != want {
		t.Fatalf("writes = %q, want %q (no revert switches the load back on)", got, want)
	}
}

func TestAutoOffAC8_BlockedSetForDoesNotBlockOtherOutput(t *testing.T) {
	h := newAOHarness(t, true)
	a := h.digital("A", "fake|d_out|1", false)
	b := h.digital("B", "fake|d_out|2", false)
	h.setEntries(dspec(a, time.Minute), dspec(b, time.Minute))
	gate := a.out.BlockNextWrite()
	resA := make(chan error, 1)
	go func() { resA <- h.tc.SetValueFor(a, true, 10*sec) }()
	<-gate.Entered()
	resB := make(chan error, 1)
	go func() { resB <- h.tc.SetValueFor(b, true, 10*sec) }()
	if err := recv(t, "set_for on the other output", resB); err != nil {
		t.Fatal(err)
	}
	gate.Release()
	if err := recv(t, "blocked set_for", resA); err != nil {
		t.Fatal(err)
	}
}

// Unmanaged devices (no entry, or the controller not enabled): a timed off
// overlapping a timed on still in its driver write waits for it and inherits
// its revert target, as before.
func TestAutoOffAC8_UnmanagedOverlapWaitsAndInherits(t *testing.T) {
	for _, tt := range []struct {
		name    string
		enabled bool
		period  time.Duration
	}{
		{"no entry", true, 0},
		{"controller not enabled", false, 10 * sec},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newAOHarness(t, tt.enabled)
			m := h.digital("Fan", "fake|d_out|1", false)
			h.setEntries(dspec(m, tt.period))

			gate := m.out.BlockNextWrite()
			first := make(chan error, 1)
			go func() { first <- h.tc.SetValueFor(m, true, 10*sec) }()
			recv(t, "first write", gate.Entered())
			// Barrier: the second request has reached the device lock.
			atLock := make(chan struct{})
			h.tc.testHookBeforeDeviceLock = func() { close(atLock) }
			readGate := m.out.BlockNextRead()
			second := make(chan error, 1)
			go func() { second <- h.tc.SetValueFor(m, false, 10*sec) }()
			recv(t, "second at the device lock", atLock)
			// The second cannot pass the device lock while the first writes:
			// past it, it would read the prior state (no revert registered
			// yet) and write.
			select {
			case <-readGate.Entered():
				t.Fatal("the second request read the state while the first was writing")
			case <-time.After(50 * time.Millisecond):
			}
			if n := m.out.Calls(); n != 1 {
				t.Fatalf("%d setter calls while the first write is held", n)
			}
			readGate.Release()
			gate.Release()
			recv(t, "first", first)
			recv(t, "second", second)
			h.tc.mu.Lock()
			p := h.tc.pending[m]
			h.tc.mu.Unlock()
			if p == nil || p.revertTo != false {
				t.Fatalf("revert = %+v, want inherited target off", p)
			}
			h.clk.Advance(10 * sec)
			if got, want := h.dhist(m), "on@0s off@0s off@10s"; got != want {
				t.Fatalf("writes = %q, want %q", got, want)
			}
		})
	}
}

// ---- AC9: timed control at teardown ----

func TestAutoOffAC9_SetForPausedBeforeRegisterThenClose(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, time.Minute))

	paused := make(chan struct{})
	proceed := make(chan struct{})
	h.tc.testHookBeforeRegister = func() {
		close(paused)
		<-proceed
	}
	res := make(chan error, 1)
	go func() { res <- h.tc.SetValueFor(m, true, 10*sec) }()
	<-paused // write result published (deadline armed), revert not yet registered
	closed := make(chan struct{})
	go func() { h.c.Close(); h.tc.Close(); close(closed) }()
	waitFor(t, "closed", h.isClosed)
	close(proceed)
	recv(t, "set_for", res)
	recv(t, "Close", closed)
	if h.c.pendingRevertOf(h.entry(m)) != nil {
		t.Fatal("revert registered after Close")
	}
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers left", n)
	}
}

func TestAutoOffAC9_UnmanagedTimedHeldInWriteRegistersNothing(t *testing.T) {
	for _, tt := range []struct {
		name    string
		enabled bool
		period  time.Duration
	}{
		{"no entry", true, 0},
		{"controller not enabled", false, 10 * sec},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := newAOHarness(t, tt.enabled)
			m := h.digital("Fan", "fake|d_out|1", false)
			h.setEntries(dspec(m, tt.period))

			gate := m.out.BlockNextWrite()
			res := make(chan error, 1)
			go func() { res <- h.tc.SetValueFor(m, true, 10*sec) }()
			<-gate.Entered()
			h.c.Close()
			h.tc.Close()
			gate.Release()
			recv(t, "set_for", res)
			h.tc.mu.Lock()
			n := len(h.tc.pending)
			h.tc.mu.Unlock()
			if n != 0 || h.clk.Pending() != 0 {
				t.Fatalf("revert registered after Close (pending %d, timers %d)", n, h.clk.Pending())
			}
		})
	}
}

// A set_for paused after its write result and before revert registration,
// with only one of the two controllers closed in between: registration
// checks both closed flags, so neither alone lets a revert through. The
// write stands, and the refusal is logged at Warn.
func TestAutoOffAC9_SetForPausedBeforeRegisterCloseOne(t *testing.T) {
	for _, closeController := range []bool{true, false} {
		name := "timed controller only"
		if closeController {
			name = "auto-off controller only"
		}
		t.Run(name, func(t *testing.T) {
			h := newAOHarness(t, true)
			m := h.digital("Fan", "fake|d_out|1", false)
			h.setEntries(dspec(m, time.Minute))

			paused := make(chan struct{})
			proceed := make(chan struct{})
			h.tc.testHookBeforeRegister = func() {
				close(paused)
				<-proceed
			}
			res := make(chan error, 1)
			go func() { res <- h.tc.SetValueFor(m, true, 10*sec) }()
			recv(t, "paused", paused)
			closed := make(chan struct{})
			if closeController {
				go func() { h.c.Close(); close(closed) }() // waits for the slot holder
				waitFor(t, "closed", h.isClosed)
			} else {
				h.tc.Close()
				close(closed)
			}
			close(proceed)
			if err := recv(t, "set_for", res); err != nil {
				t.Fatalf("set_for: %v (the write landed)", err)
			}
			recv(t, "Close", closed)
			if h.c.pendingRevertOf(h.entry(m)) != nil {
				t.Fatal("revert registered after Close")
			}
			if n := h.warnCount("no revert registered"); n != 1 {
				t.Fatalf("%d warnings, want 1", n)
			}
			if closeController {
				if n := h.clk.Pending(); n != 0 {
					t.Fatalf("%d timers left", n)
				}
				return
			}
			// Only the deadline of the accepted on remains; nothing at T.
			if n := h.clk.Pending(); n != 1 {
				t.Fatalf("%d timers, want only the auto-off deadline", n)
			}
			h.clk.Advance(30 * sec)
			if got, want := h.dhist(m), "on@0s"; got != want {
				t.Fatalf("writes = %q, want %q (no revert)", got, want)
			}
		})
	}
}

// Closing either controller cancels an already registered managed revert.
func TestAutoOffAC9_CloseCancelsRegisteredRevert(t *testing.T) {
	for _, closeController := range []bool{true, false} {
		name := "timed controller only"
		if closeController {
			name = "auto-off controller only"
		}
		t.Run(name, func(t *testing.T) {
			h := newAOHarness(t, true)
			m := h.digital("Fan", "fake|d_out|1", false)
			h.setEntries(dspec(m, time.Minute))
			if err := h.tc.SetValueFor(m, true, 10*sec); err != nil {
				t.Fatal(err)
			}
			if closeController {
				h.c.Close()
			} else {
				h.tc.Close()
			}
			if h.c.pendingRevertOf(h.entry(m)) != nil {
				t.Fatal("revert kept after Close")
			}
			want := 1 // the auto-off deadline
			if closeController {
				want = 0
			}
			if n := h.clk.Pending(); n != want {
				t.Fatalf("%d timers, want %d", n, want)
			}
			h.clk.Advance(30 * sec)
			if got, want := h.dhist(m), "on@0s"; got != want {
				t.Fatalf("writes = %q, want %q (no revert)", got, want)
			}
		})
	}
}

// A plain off command keeps the pending timed revert (only an expiry's
// accepted off removes it).
func TestAutoOffAC8_PlainOffKeepsRevert(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, time.Minute))
	if err := h.tc.SetValueFor(m, true, 10*sec); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(2 * sec)
	m.SetValue(false)
	if h.c.pendingRevertOf(h.entry(m)) == nil {
		t.Fatal("off command removed the revert")
	}
	h.clk.Advance(8 * sec)
	if got, want := h.dhist(m), "on@0s off@2s off@10s"; got != want {
		t.Fatalf("writes = %q, want %q", got, want)
	}
}

// A revert callback whose token was replaced writes nothing. The fake clock
// removes cancelled timers, so the stale callback is driven explicitly.
func TestAutoOffAC8_StaleRevertTokenWritesNothing(t *testing.T) {
	t.Run("managed", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", false)
		h.setEntries(dspec(m, time.Minute))
		e := h.entry(m)
		if err := h.tc.SetValueFor(m, true, 10*sec); err != nil {
			t.Fatal(err)
		}
		stale := h.c.pendingRevertOf(e).token
		h.clk.Advance(2 * sec)
		if err := h.tc.SetValueFor(m, true, 10*sec); err != nil {
			t.Fatal(err)
		}
		calls := m.out.Calls()
		h.tc.fireManagedRevert(e, stale)
		if m.out.Calls() != calls {
			t.Fatal("a stale revert wrote")
		}
		if r := h.c.pendingRevertOf(e); r == nil || r.token == stale {
			t.Fatal("a stale revert removed the current one")
		}
		h.clk.Advance(10 * sec)
		if got, want := h.dhist(m), "on@0s on@2s off@12s"; got != want {
			t.Fatalf("writes = %q, want %q", got, want)
		}
	})
	t.Run("unmanaged", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", false)
		h.setEntries(dspec(m, 0)) // no entry
		pendingToken := func() uint64 {
			h.tc.mu.Lock()
			defer h.tc.mu.Unlock()
			if p := h.tc.pending[m]; p != nil {
				return p.token
			}
			return 0
		}
		h.tc.SetValueFor(m, true, 10*sec)
		stale := pendingToken()
		h.clk.Advance(2 * sec)
		h.tc.SetValueFor(m, true, 10*sec)
		calls := m.out.Calls()
		h.tc.fireDeviceRevert(m, timedKey(m), stale)
		if m.out.Calls() != calls {
			t.Fatal("a stale revert wrote")
		}
		if tok := pendingToken(); tok == 0 || tok == stale {
			t.Fatal("a stale revert removed the current one")
		}
		h.clk.Advance(10 * sec)
		if got, want := h.dhist(m), "on@0s on@2s off@12s"; got != want {
			t.Fatalf("writes = %q, want %q", got, want)
		}
	})
}

// CHG-001 full review finding 4: timed control on an analog-only dimmer
// without an auto-off entry. The device reads its level (under cmdMu) before
// it writes; a request held in that read while the timed controller closes
// makes no setter call when the read returns, for a replacement request
// (which inherits the revert target, so it makes no prior-state read of its
// own) and for a revert.
func TestAutoOffFullReview4_UnmanagedAnalogTimedHeldInRead(t *testing.T) {
	for _, revert := range []bool{false, true} {
		name := "replacement request"
		if revert {
			name = "revert"
		}
		t.Run(name, func(t *testing.T) {
			r := newAORig(t)
			r.setup(&SwKit{DimmableLights: []DimmableLightConfig{
				{Name: "A", AnalogOutName: "fake|a_out|1"},
			}}, true)
			dl := r.device("A").(*DimmableLight)
			out := r.fd.Analog("1")
			tc := r.sw.timed
			if err := tc.SetValueFor(dl, true, 10*sec); err != nil {
				t.Fatal(err)
			}
			writes := out.Calls()

			gate := out.BlockNextRead()
			defer gate.Release()
			res := make(chan error, 1)
			if revert {
				go func() { r.clk.Advance(10 * sec); res <- nil }()
			} else {
				go func() { res <- tc.SetValueFor(dl, false, 10*sec) }()
			}
			recv(t, "level read", gate.Entered())
			tc.Close()
			gate.Release()
			err := recv(t, "request", res)
			if !revert && !errors.Is(err, errTimedClosed) {
				t.Errorf("SetValueFor = %v, want errTimedClosed", err)
			}
			if n := out.Calls() - writes; n != 0 {
				t.Fatalf("%d setter calls after Close (history %q)", n, r.ahist("1"))
			}
			tc.mu.Lock()
			n := len(tc.pending)
			tc.mu.Unlock()
			if n != 0 {
				t.Fatalf("%d reverts registered after Close", n)
			}
		})
	}
}

// sliceControllable is an external, value-type Controllable backed by a
// slice: valid for the interface, but not hashable as a map key.
type sliceControllable struct {
	name string
	log  *[]bool
	tags []string
}

func (s sliceControllable) SetValue(v bool) { *s.log = append(*s.log, v) }
func (s sliceControllable) Toggle()         {}
func (s sliceControllable) Name() string    { return s.name }

// CHG-001 full review finding 8: the public SetDeviceValueFor accepts an
// uncomparable custom Controllable again (keyed by name, as before CHG-001):
// no panic, the write and the revert happen, and a replacement keeps the
// original revert target. The device is not Stateful, so each request's own
// target is the opposite of its state: the replacement (off) would compute
// on, and inheriting the first request's off is what the final write shows.
func TestAutoOffFullReview8_UncomparableControllable(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("enabled=%v", enabled), func(t *testing.T) {
			r := newAORig(t)
			r.setup(&SwKit{Lights: []LightConfig{{Name: "L", DigitalOutName: "fake|d_out|1", AutoOffSeconds: 10}}}, enabled)
			var writes []bool
			dev := sliceControllable{name: "ext", log: &writes, tags: []string{"x"}}
			if err := r.sw.SetDeviceValueFor(dev, true, 5*sec); err != nil {
				t.Fatal(err)
			}
			r.clk.Advance(2 * sec)
			if err := r.sw.SetDeviceValueFor(dev, false, 5*sec); err != nil {
				t.Fatal(err)
			}
			r.clk.Advance(5 * sec)
			if got, want := fmt.Sprint(writes), "[true false false]"; got != want {
				t.Fatalf("writes = %s, want %s", got, want)
			}
		})
	}
}
