package swkit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	drivers "github.com/hubertat/swkit/drivers"
)

const sec = time.Second

// ---- AC3: switch-on arms, switch-off cancels ----

func TestAutoOffAC3_OnSwitchesOffAfterPeriod(t *testing.T) {
	t.Run("digital", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", false)
		h.setEntries(dspec(m, 10*sec))

		m.SetValue(true)
		h.wantDeadline(m, 10*sec)
		h.clk.Advance(9 * sec)
		if !m.out.Hardware() {
			t.Fatal("switched off before the period")
		}
		h.clk.Advance(1 * sec)
		if got, want := h.dhist(m), "on@0s off@10s"; got != want {
			t.Fatalf("writes = %q, want %q", got, want)
		}
		h.wantDeadline(m, -1)
	})
	t.Run("analog-only", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.analog("Lamp", "fake|a_out|1", 0)
		h.setEntries(aspec(m, 10*sec))

		m.SetValue(true)
		h.clk.Advance(10 * sec)
		if got, want := h.ahist(m), "100@0s 0@10s"; got != want {
			t.Fatalf("writes = %q, want %q", got, want)
		}
		h.wantDeadline(m, -1)
	})
}

func TestAutoOffAC3_OffBeforeExpiryCancels(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))

	m.SetValue(true)
	h.clk.Advance(4 * sec)
	m.SetValue(false)
	h.wantDeadline(m, -1)
	h.clk.Advance(time.Minute)
	if got, want := h.dhist(m), "on@0s off@4s"; got != want {
		t.Fatalf("writes = %q, want %q (nothing at the old deadline)", got, want)
	}
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers left", n)
	}
}

// ---- AC4: renewal ----

func TestAutoOffAC4_OnAgainRestartsPeriod(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))

	m.SetValue(true)
	h.clk.Advance(6 * sec)
	m.SetValue(true)
	h.wantDeadline(m, 16*sec)
	h.clk.Advance(5 * sec) // t=11, past the first deadline
	if !m.out.Hardware() {
		t.Fatal("first deadline still fired")
	}
	h.clk.Advance(5 * sec)
	if got, want := h.dhist(m), "on@0s on@6s off@16s"; got != want {
		t.Fatalf("writes = %q, want %q", got, want)
	}
}

func TestAutoOffAC4_AnalogNoopOnRenewsWithoutTrust(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 60) // already on, not yet observed
	h.setEntries(aspec(m, 10*sec))

	h.observe(m) // first sight: deadline 10
	h.wantDeadline(m, 10*sec)
	h.clk.Advance(5 * sec)
	m.SetValue(true) // already on: no write, but a full period
	if n := m.out.Calls(); n != 0 {
		t.Fatalf("no-op on wrote %d times", n)
	}
	h.wantDeadline(m, 15*sec)

	// No trust window: an outside switch-off read right after is applied.
	m.out.SetHardware(0)
	h.observe(m)
	h.wantDeadline(m, -1)
}

func TestAutoOffAC4_AnalogOnWrittenAgainWhileReadingStaysOff(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 0)
	m.out.SetDropWrites(true) // accepted, the light never carries it out
	h.setEntries(aspec(m, time.Minute))

	m.SetValue(true)
	h.clk.Advance(10 * sec) // inside the trust window of the accepted on
	m.SetValue(true)
	if n := m.out.Calls(); n != 2 {
		t.Fatalf("setter calls = %d, want 2 (a trusted on is not evidence)", n)
	}
}

func TestAutoOffAC4_AnalogOnAfterOtherMemberLevel(t *testing.T) {
	for _, readFails := range []bool{false, true} {
		name := "pending level keeps it"
		if readFails {
			name = "read fails: written"
		}
		t.Run(name, func(t *testing.T) {
			h := newAOHarness(t, true)
			a := h.analog("A", "fake|a_out|1", 0)
			b := h.analogOn("B", a.out)
			a.out.SetLag(time.Minute) // the reading stays at the old level
			h.setEntries(aspec(a, time.Minute), aspec(b, 0))

			if handled, err := h.c.setLevelPct(a, 40); !handled || err != nil {
				t.Fatalf("setLevelPct: %v %v", handled, err)
			}
			h.clk.Advance(1 * sec)
			if readFails {
				a.out.SetReadError(errors.New("unreadable"))
			}
			b.SetValue(true)
			want := "40@0s"
			if readFails {
				want = "40@0s 40@1s" // written, at the entry's remembered 40
			}
			if got := h.ahist(a); got != want {
				t.Fatalf("writes = %q, want %q", got, want)
			}
			h.wantDeadline(a, 61*sec)
		})
	}
}

func TestAutoOffAC4_AnalogOnInsideOffTrustWindow(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 60)
	m.out.SetLag(time.Minute) // still reads 60 after the off
	h.setEntries(aspec(m, time.Minute))

	m.SetValue(false)
	h.clk.Advance(5 * sec)
	m.SetValue(true)
	if got, want := h.ahist(m), "0@0s 60@5s"; got != want {
		t.Fatalf("writes = %q, want %q (the on must not be swallowed; restores the remembered 60)", got, want)
	}
}

func TestAutoOffAC4_TouchSeparateOutput(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Dim", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))

	// No deadline: nothing.
	if handled, err := h.c.touch(m); !handled || err != nil {
		t.Fatalf("touch: %v %v", handled, err)
	}
	h.wantDeadline(m, -1)

	m.SetValue(true)
	h.clk.Advance(7 * sec)
	h.c.touch(m)
	h.wantDeadline(m, 17*sec)
	if n := m.out.Calls(); n != 1 {
		t.Fatalf("touch wrote to the power output (%d calls)", n)
	}
}

func TestAutoOffAC4_BlockedBrightnessDoesNotDelayExpiry(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Dim", "wago|d_out|1", false)
	bri := newFakeAnalogOutput("shelly|a_out|1", 0, 100, 0) // another driver
	h.setEntries(dspec(m, 10*sec))

	m.SetValue(true)
	gate := bri.BlockNextWrite()
	done := make(chan error, 1)
	go func() {
		// The device's brightness path: level write outside the slot, then touch.
		if err := bri.Set(50); err != nil {
			done <- err
			return
		}
		_, err := h.c.touch(m)
		done <- err
	}()
	<-gate.Entered()
	h.clk.Advance(10 * sec) // expiry runs to completion while the brightness write is stuck
	if got, want := h.dhist(m), "on@0s off@10s"; got != want {
		t.Fatalf("writes = %q, want %q", got, want)
	}
	gate.Release()
	if err := recv(t, "brightness", done); err != nil {
		t.Fatal(err)
	}
	h.wantDeadline(m, -1) // the expiry got there first: nothing to renew
}

func TestAutoOffAC4_AnalogDimDownVsExpiry(t *testing.T) {
	t.Run("expiry takes the slot first", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.analog("Lamp", "fake|a_out|1", 0)
		m.out.SetLag(time.Minute)
		h.setEntries(aspec(m, 10*sec))
		h.c.setLevelPct(m, 60)

		gate := m.out.BlockNextWrite()
		fs := h.clk.TakeDue(10 * sec)
		go fs[0]() // expiry: holds the slot inside its write
		<-gate.Entered()
		done := make(chan error, 1)
		go func() { _, err := h.c.adjustLevelPct(m, -10); done <- err }()
		gate.Release()
		if err := recv(t, "dim", done); err != nil {
			t.Fatal(err)
		}
		if got, want := h.ahist(m), "60@0s 0@10s 0@10s"; got != want {
			t.Fatalf("writes = %q, want %q (dim-down starts from off)", got, want)
		}
		if m.out.Hardware() != 0 {
			t.Fatal("light switched back on")
		}
		h.wantDeadline(m, -1)
	})
	t.Run("dim takes the slot first", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.analog("Lamp", "fake|a_out|1", 0)
		h.setEntries(aspec(m, 10*sec))
		h.c.setLevelPct(m, 60)

		fs := h.clk.TakeDue(10 * sec) // expiry held before the slot
		if _, err := h.c.adjustLevelPct(m, -10); err != nil {
			t.Fatal(err)
		}
		h.wantDeadline(m, 20*sec)
		fs[0]() // superseded
		if got, want := h.ahist(m), "60@0s 50@10s"; got != want {
			t.Fatalf("writes = %q, want %q", got, want)
		}
	})
}

func TestAutoOffAC4_AnalogLevelIsPower(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 0)
	h.setEntries(aspec(m, 10*sec))

	h.c.setLevelPct(m, 30)
	h.wantDeadline(m, 10*sec)
	h.clk.Advance(4 * sec)
	h.c.setLevelPct(m, 80) // any accepted positive level: full period
	h.wantDeadline(m, 14*sec)
	h.c.setLevelPct(m, 0) // the minimum clears it
	h.wantDeadline(m, -1)
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers left", n)
	}
}

// A wall switch-off and an off reading overlapping a positive level write:
// the reading is discarded and the deadline from the write stands. A read
// that started before an accepted write is discarded by two rules at once:
// writeSeq changed, and the read did not start after the write's trust
// window (it started before the write, so before trustUntil whatever the
// window's length). The writeSeq rule on its own is pinned by
// TestAutoOffAC5_WriteSeq*, with writes that set no trust window.
func TestAutoOffAC4_ReadingOverlappingLevelWriteDiscarded(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 60)
	h.setEntries(aspec(m, 10*sec))

	m.out.SetHardware(0) // wall switch-off
	gate := m.out.BlockNextRead()
	done := make(chan struct{})
	go func() { h.observe(m); close(done) }()
	<-gate.Entered() // the read sampled "off"
	h.c.setLevelPct(m, 70)
	h.clk.Advance(time.Millisecond)
	gate.Release()
	<-done
	h.wantDeadline(m, 10*sec)
}

func TestAutoOffAC4_OnBeforeFirstReadGetsDeadlineAtNextPass(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true)
	h.setEntries(dspec(m, 10*sec))
	h.wantDeadline(m, -1)
	h.clk.Advance(500 * time.Millisecond)
	h.observe(m)
	h.wantDeadline(m, 10*sec+500*time.Millisecond)
}

func TestAutoOffAC4_TwoAnalogMembersOffThenOn(t *testing.T) {
	h := newAOHarness(t, true)
	a := h.analog("A", "fake|a_out|1", 60)
	b := h.analogOn("B", a.out)
	a.out.SetLag(time.Minute)
	h.setEntries(aspec(a, time.Minute), aspec(b, time.Minute))

	a.SetValue(false)
	h.clk.Advance(1 * sec)
	b.SetValue(true) // restores the level remembered by A's off (the entry's)
	if got, want := h.ahist(a), "0@0s 60@1s"; got != want {
		t.Fatalf("writes = %q, want %q", got, want)
	}
}

func TestAutoOffAC4_ToggleAfterExpiryActsOnNewState(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	m.out.SetLag(time.Minute) // still reads on after the expiry
	h.setEntries(dspec(m, 10*sec))
	m.SetValue(true)

	gate := m.out.BlockNextWrite()
	fs := h.clk.TakeDue(10 * sec)
	go fs[0]()
	<-gate.Entered()
	done := make(chan struct{})
	go func() { m.Toggle(); close(done) }()
	gate.Release()
	<-done
	if got, want := h.dhist(m), "on@0s off@10s on@10s"; got != want {
		t.Fatalf("writes = %q, want %q (toggle acts on the state after the expiry)", got, want)
	}
	h.wantDeadline(m, 20*sec)
}

// ---- AC5: ordering ----

func TestAutoOffAC5_NewerCommandBeatsHeldExpiry(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(onOff(on), func(t *testing.T) {
			h := newAOHarness(t, true)
			m := h.digital("Fan", "fake|d_out|1", false)
			h.setEntries(dspec(m, 10*sec))
			m.SetValue(true)

			fs := h.clk.TakeDue(10 * sec) // expiry at its barrier, before the slot
			if len(fs) != 1 {
				t.Fatalf("%d due callbacks", len(fs))
			}
			m.SetValue(on)
			fs[0]()
			if got := m.out.Hardware(); got != on {
				t.Fatalf("hardware = %v, want %v", got, on)
			}
			want := "on@0s " + onOff(on) + "@10s"
			if got := h.dhist(m); got != want {
				t.Fatalf("writes = %q, want %q (the held expiry writes nothing)", got, want)
			}
			if on {
				h.wantDeadline(m, 20*sec)
			} else {
				h.wantDeadline(m, -1)
			}
		})
	}
}

func TestAutoOffAC5_RejectedCommandKeepsDeadline(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	m.SetValue(true)
	h.clk.Advance(3 * sec)
	m.out.SetWriteError(errors.New("rejected"))
	for _, on := range []bool{true, false} {
		if handled, err := h.c.setPower(m, on); !handled || err == nil {
			t.Fatalf("setPower(%v) = %v, %v; want the driver error", on, handled, err)
		}
	}
	h.wantDeadline(m, 10*sec)
}

func TestAutoOffAC5_ReadSpanningWriteDiscarded(t *testing.T) {
	t.Run("read starts before the write", func(t *testing.T) {
		// Discarded by both the writeSeq and the trust rule (see
		// TestAutoOffAC4_ReadingOverlappingLevelWriteDiscarded).
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", false)
		h.setEntries(dspec(m, 10*sec))

		m.out.SetHardware(true) // outside on, sampled by the read
		gate := m.out.BlockNextRead()
		done := make(chan struct{})
		go func() { h.observe(m); close(done) }()
		<-gate.Entered()
		m.SetValue(false)
		h.clk.Advance(time.Millisecond)
		gate.Release()
		<-done
		h.wantDeadline(m, -1)
	})
	t.Run("read during the write", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", true)
		h.setEntries(dspec(m, 10*sec))
		h.entry(m).trust = time.Nanosecond

		gate := m.out.BlockNextWrite()
		done := make(chan struct{})
		go func() { m.SetValue(false); close(done) }()
		<-gate.Entered()
		reads := m.out.Reads()
		h.observe(m) // hardware still on, no deadline: would arm one
		if m.out.Reads() != reads {
			t.Fatal("observer read during a write")
		}
		h.wantDeadline(m, -1)
		gate.Release()
		<-done
		h.wantDeadline(m, -1)
	})
}

func TestAutoOffAC5_NoReadingBetweenAdmissionAndWrite(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	m.SetValue(true)
	h.entry(m).trust = time.Nanosecond

	m.out.SetWriteError(errors.New("rejected"))
	gate := m.out.BlockNextWrite()
	fs := h.clk.TakeDue(10 * sec)
	done := make(chan struct{})
	go func() { fs[0](); close(done) }()
	<-gate.Entered() // the expiry is admitted and inside its write
	m.out.SetHardware(false)
	e := h.entry(m)
	h.c.mu.Lock()
	gen := e.timerGen
	h.c.mu.Unlock()
	h.observe(m) // an off reading would clear the deadline
	h.c.mu.Lock()
	same := e.timerGen == gen && !e.deadline.IsZero()
	h.c.mu.Unlock()
	if !same {
		t.Fatal("a reading was applied between the expiry's admission and its write")
	}
	gate.Release()
	<-done
	h.wantDeadline(m, 20*sec) // rejected expiry: retry after min(N, 60s)
}

// ---- AC6: observation ----

func TestAutoOffAC6_OutsideSwitchOnAndOff(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))

	h.observe(m)
	h.wantDeadline(m, -1)
	h.clk.Advance(1 * sec)
	m.out.SetHardware(true)
	h.observe(m)
	h.wantDeadline(m, 11*sec)
	h.clk.Advance(3 * sec)
	h.observe(m) // still on: unchanged
	h.wantDeadline(m, 11*sec)
	m.out.SetHardware(false)
	h.observe(m)
	h.wantDeadline(m, -1)
	h.clk.Advance(time.Minute)
	if n := m.out.Calls(); n != 0 {
		t.Fatalf("%d writes after an outside switch-off", n)
	}
}

func TestAutoOffAC6_ReadsInsideTrustWindowIgnored(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true)
	h.setEntries(dspec(m, time.Hour))

	m.SetValue(false) // trusted off until 30s
	h.clk.Advance(5 * sec)
	m.out.SetHardware(true) // outside on inside the window
	for h.clk.Since() < 30*sec {
		h.observe(m)
		h.wantDeadline(m, -1)
		h.clk.Advance(500 * time.Millisecond)
	}
	h.observe(m) // started at 30s: not after the window
	h.wantDeadline(m, -1)
	h.clk.Advance(500 * time.Millisecond)
	h.observe(m)
	h.wantDeadline(m, 30*sec+500*time.Millisecond+time.Hour)
}

func TestAutoOffAC6_OffOnBetweenReadingsKeepsDeadline(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true)
	h.setEntries(dspec(m, 10*sec))
	h.observe(m)
	h.wantDeadline(m, 10*sec)
	h.clk.Advance(200 * time.Millisecond)
	m.out.SetHardware(false)
	h.clk.Advance(200 * time.Millisecond)
	m.out.SetHardware(true)
	h.clk.Advance(100 * time.Millisecond)
	h.observe(m)
	h.wantDeadline(m, 10*sec)
}

func TestAutoOffAC6_WagoPolling(t *testing.T) {
	window := autoOffTrustWindowFor(&drivers.WagoIO{PollIntervalMs: 20000})
	if window != 40*sec {
		t.Fatalf("window = %v, want 40s", window)
	}
	run := func(t *testing.T, skip func(d time.Duration) bool) (*aoHarness, *testPowerMember) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "wago|d_out|1", true)
		m.out.SetPolling(h.clk.At(0), 20*sec, 1*sec)
		spec := dspec(m, time.Hour)
		spec.TrustWindow = window
		h.setEntries(spec)

		h.clk.Advance(200 * time.Millisecond)
		m.SetValue(false) // trusted off until 40.2s
		h.clk.Advance(4800 * time.Millisecond)
		m.out.SetHardware(true) // outside switch-on at 5s
		for h.clk.Since() <= 70*sec {
			if !skip(h.clk.Since()) {
				h.observe(m)
				if h.deadlineIn(m) >= 0 {
					return h, m
				}
			}
			h.clk.Advance(500 * time.Millisecond)
		}
		t.Fatal("outside switch-on never picked up")
		return nil, nil
	}
	t.Run("first poll after the window", func(t *testing.T) {
		h, m := run(t, func(time.Duration) bool { return false })
		h.wantDeadline(m, 40*sec+500*time.Millisecond+time.Hour)
	})
	t.Run("scan delayed past validity", func(t *testing.T) {
		// A concurrent write holds the driver lock from the poll at 40s
		// until after its one-second validity.
		h, m := run(t, func(d time.Duration) bool { return d >= 40*sec && d < 41*sec+500*time.Millisecond })
		h.wantDeadline(m, 60*sec+time.Hour)
	})
}

func TestAutoOffTrustWindowFor(t *testing.T) {
	for _, tt := range []struct {
		name string
		drv  drivers.IoDriver
		want time.Duration
	}{
		{"non-wago", newFakeIoDriver("fake"), 30 * sec},
		{"wago fast poll", &drivers.WagoIO{PollIntervalMs: 10}, 30 * sec},
		{"wago slow poll", &drivers.WagoIO{PollIntervalMs: 25000}, 50 * sec},
	} {
		if got := autoOffTrustWindowFor(tt.drv); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}

// ---- AC7: off delivery ----

func TestAutoOffAC7a_RejectedExpiryRetries(t *testing.T) {
	for _, tt := range []struct {
		period, retry time.Duration
	}{
		{5 * sec, 5 * sec},
		{2 * time.Minute, time.Minute},
	} {
		t.Run(tt.period.String(), func(t *testing.T) {
			h := newAOHarness(t, true)
			m := h.digital("Fan", "fake|d_out|1", false)
			h.setEntries(dspec(m, tt.period))
			m.SetValue(true)
			m.out.SetWriteError(errors.New("rejected"))

			h.clk.Advance(tt.period)
			for i := 1; i <= 4; i++ {
				h.wantDeadline(m, tt.period+time.Duration(i)*tt.retry)
				h.clk.Advance(tt.retry)
			}
			if n := m.out.Calls(); n != 1+5 {
				t.Fatalf("setter calls = %d, want 6 (one on, five offs)", n)
			}
			if n := h.warnCount("could not switch off"); n != 1 {
				t.Fatalf("%d warnings, want 1", n)
			}
			m.out.SetWriteError(nil)
			h.clk.Advance(tt.retry)
			if m.out.Hardware() {
				t.Fatal("retry never switched off")
			}
			h.wantDeadline(m, -1)
		})
	}
}

func TestAutoOffAC7a_WarnAgainAfterTenMinutes(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, time.Minute))
	m.SetValue(true)
	m.out.SetWriteError(errors.New("rejected"))
	h.clk.Advance(time.Minute + 10*time.Minute)
	if n := h.warnCount("could not switch off"); n != 2 {
		t.Fatalf("%d warnings in 10 minutes of retries, want 2", n)
	}
}

func TestAutoOffAC7a_NewerCommandSupersedesRetry(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 5*sec))
	m.SetValue(true)
	m.out.SetWriteError(errors.New("rejected"))
	h.clk.Advance(5 * sec) // rejected, retry at 10s
	m.out.SetWriteError(nil)
	h.clk.Advance(2 * sec)
	m.SetValue(true) // full new period
	h.wantDeadline(m, 12*sec)
	h.clk.Advance(3 * sec) // t=10: the retry is gone
	if !m.out.Hardware() {
		t.Fatal("superseded retry switched off")
	}
}

func TestAutoOffAC7a_OffReadingClearsRetry(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, time.Minute))
	m.SetValue(true)
	m.out.SetWriteError(errors.New("rejected"))
	h.clk.Advance(time.Minute)
	calls := m.out.Calls()
	m.out.SetHardware(false) // switched off at the wall
	h.observe(m)
	h.wantDeadline(m, -1)
	h.clk.Advance(5 * time.Minute)
	if m.out.Calls() != calls {
		t.Fatal("an off was written after the off reading")
	}
}

func TestAutoOffAC7b_AcceptedOffNotCarriedOut(t *testing.T) {
	// Observe every 500 ms until the deadline is re-armed or `until`.
	observeUntilArmed := func(h *aoHarness, m autoOffMember, until time.Duration) {
		for h.clk.Since() < until {
			h.observe(m)
			if h.deadlineIn(m) >= 0 {
				return
			}
			h.clk.Advance(500 * time.Millisecond)
		}
	}
	t.Run("lost off", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", false)
		h.setEntries(dspec(m, 10*sec))
		m.SetValue(true)
		m.out.SetDropWrites(true)
		h.clk.Advance(10 * sec) // accepted, not carried out; trusted off until 40s
		m.out.SetDropWrites(false)
		observeUntilArmed(h, m, 2*time.Minute)
		h.wantDeadline(m, 40*sec+500*time.Millisecond+10*sec)
		h.clk.Advance(10 * sec)
		if m.out.Hardware() {
			t.Fatal("second off not written")
		}
	})
	t.Run("grenton skips write equal to stale cache", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "grenton|d_out|1", false)
		m.out.SetLag(20 * sec)
		m.out.SetSkipEqualToReading(true)
		h.setEntries(dspec(m, 10*sec))
		m.SetValue(true)
		h.clk.Advance(10 * sec) // cache still says off: skipped
		if !m.out.Hardware() {
			t.Fatal("expected the first off to be skipped")
		}
		observeUntilArmed(h, m, 2*time.Minute)
		h.wantDeadline(m, 40*sec+500*time.Millisecond+10*sec)
		h.clk.Advance(10 * sec)
		if m.out.Hardware() {
			t.Fatal("second off not written")
		}
	})
	t.Run("reads fail after the off", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", false)
		h.setEntries(dspec(m, 10*sec))
		m.SetValue(true)
		m.out.SetDropWrites(true)
		h.clk.Advance(10 * sec)
		m.out.SetDropWrites(false)
		m.out.SetReadError(errors.New("stale"))
		for h.clk.Since() < 70*sec {
			h.observe(m)
			h.wantDeadline(m, -1)
			h.clk.Advance(500 * time.Millisecond)
		}
		m.out.SetReadError(nil)
		h.observe(m)
		h.wantDeadline(m, 80*sec)
	})
}

func TestAutoOffAC7c_OutsideOnInsideTrustWindow(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	m.SetValue(true)
	h.clk.Advance(10 * sec) // off accepted, trusted until 40s
	h.clk.Advance(5 * sec)
	m.out.SetHardware(true)
	for h.clk.Since() < 40*sec+500*time.Millisecond {
		h.observe(m)
		h.clk.Advance(500 * time.Millisecond)
	}
	h.observe(m)
	h.wantDeadline(m, 40*sec+500*time.Millisecond+10*sec)
	if got, want := h.dhist(m), "on@0s off@10s"; got != want {
		t.Fatalf("writes = %q, want %q (no off before the window ends)", got, want)
	}
}

// ---- AC9: teardown (controller level) ----

func TestAutoOffAC9_CloseDrainsAndRefusesQueued(t *testing.T) {
	h := newAOHarness(t, true)
	a := h.digital("A", "fake|d_out|1", false)
	b := h.digital("B", "fake|d_out|2", false)
	h.setEntries(dspec(a, 10*sec), dspec(b, 10*sec))
	a.SetValue(true)

	// a: expiry off in its write; b: ordinary on in its write.
	ga := a.out.BlockNextWrite()
	fs := h.clk.TakeDue(10 * sec)
	go fs[0]()
	<-ga.Entered()
	gb := b.out.BlockNextWrite()
	go b.SetValue(true)
	<-gb.Entered()

	// Queued behind each.
	qa := make(chan error, 1)
	qb := make(chan error, 1)
	go func() { _, err := h.c.setPower(a, true); qa <- err }()
	go func() { _, err := h.c.toggle(b); qb <- err }()

	closed := make(chan struct{})
	go func() { h.c.Close(); close(closed) }()
	waitFor(t, "closed", h.isClosed)
	ga.Release()
	gb.Release()
	recv(t, "Close", closed)

	for _, ch := range []chan error{qa, qb} {
		if err := recv(t, "queued command", ch); !errors.Is(err, errAutoOffClosed) {
			t.Fatalf("queued command: %v, want errAutoOffClosed", err)
		}
	}
	if got, want := h.dhist(a), "on@0s off@10s"; got != want {
		t.Fatalf("a writes = %q, want %q", got, want)
	}
	if got, want := h.dhist(b), "on@10s"; got != want {
		t.Fatalf("b writes = %q, want %q", got, want)
	}
	if _, err := h.c.setPower(a, true); !errors.Is(err, errAutoOffClosed) {
		t.Fatalf("command after Close: %v", err)
	}
	h.wantDeadline(a, -1)
	h.wantDeadline(b, -1)
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers left after Close", n)
	}

	// The new instance shares the outputs and finds b on: full period.
	h2 := newAOHarness(t, true)
	h2.clk = h.clk
	h2.c.now, h2.c.afterFunc = h.clk.Now, h.clk.AfterFunc
	b2 := h2.digitalOn("B", b.out)
	b2.c = h2.c
	h2.setEntries(dspec(b2, 10*sec))
	h2.observe(b2)
	h2.wantDeadline(b2, 20*sec)
}

func TestAutoOffAC9_CloseBoundedWhenWritesWedged(t *testing.T) {
	h := newAOHarness(t, true)
	a := h.digital("A", "fake|d_out|1", false)
	b := h.digital("B", "fake|d_out|2", false)
	h.setEntries(dspec(a, 10*sec), dspec(b, 10*sec))
	a.SetValue(true)

	ga := a.out.BlockNextWrite()
	fs := h.clk.TakeDue(10 * sec)
	doneA := make(chan struct{})
	go func() { fs[0](); close(doneA) }()
	<-ga.Entered()
	gb := b.out.BlockNextWrite()
	doneB := make(chan error, 1)
	go func() { doneB <- h.tc.SetValueFor(b, true, time.Minute) }()
	<-gb.Entered()

	closed := make(chan struct{})
	go func() { h.c.Close(); h.tc.Close(); close(closed) }()
	waitFor(t, "close wait timer", func() bool { return h.clk.Pending() == 1 })
	h.clk.Advance(autoOffCloseWait)
	recv(t, "Close at its bound", closed)

	ga.Release()
	gb.Release()
	<-doneA
	if err := recv(t, "set_for", doneB); err != nil {
		t.Fatalf("set_for: %v", err)
	}
	if got, want := h.dhist(a), "on@0s off@20s"; got != want {
		t.Fatalf("a writes = %q, want %q", got, want)
	}
	if got, want := h.dhist(b), "on@20s"; got != want {
		t.Fatalf("b writes = %q, want %q", got, want)
	}
	h.wantDeadline(a, -1)
	h.wantDeadline(b, -1)
	if r := h.c.pendingRevertOf(h.entry(b)); r != nil {
		t.Fatal("a revert was registered after Close")
	}
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers left", n)
	}
}

func TestAutoOffAC9_ReadingAppliedAfterCloseCreatesNothing(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true)
	h.setEntries(dspec(m, 10*sec))

	returned := make(chan struct{})
	proceed := make(chan struct{})
	h.c.testHookAfterRead = func(*autoOffEntry) {
		close(returned)
		<-proceed
	}
	done := make(chan struct{})
	go func() { h.observe(m); close(done) }()
	<-returned // the driver returned "on"
	closed := make(chan struct{})
	go func() { h.c.Close(); close(closed) }()
	waitFor(t, "closed", h.isClosed)
	close(proceed)
	<-done
	recv(t, "Close", closed)
	h.wantDeadline(m, -1)
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers created by a reading after Close", n)
	}
}

func TestAutoOffAC9_QueuedToggleAndSetForMakeNoDriverCall(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))

	gate := m.out.BlockNextWrite()
	go m.SetValue(true)
	<-gate.Entered()
	reads, calls := m.out.Reads(), m.out.Calls()

	tog := make(chan error, 1)
	sf := make(chan error, 1)
	go func() { _, err := h.c.toggle(m); tog <- err }()
	go func() { sf <- h.tc.SetValueFor(m, false, time.Minute) }()
	closed := make(chan struct{})
	go func() { h.c.Close(); close(closed) }()
	waitFor(t, "closed", h.isClosed)
	gate.Release()
	recv(t, "Close", closed)
	if err := recv(t, "toggle", tog); !errors.Is(err, errAutoOffClosed) {
		t.Fatalf("toggle: %v", err)
	}
	if err := recv(t, "set_for", sf); !errors.Is(err, errAutoOffClosed) {
		t.Fatalf("set_for: %v", err)
	}
	if m.out.Reads() != reads || m.out.Calls() != calls {
		t.Fatalf("driver calls after Close: reads %d→%d, writes %d→%d", reads, m.out.Reads(), calls, m.out.Calls())
	}
}

func TestAutoOffAC9_AnalogCommandHeldInReadMakesNoSetterCall(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 0)
	h.setEntries(aspec(m, 10*sec))

	gate := m.out.BlockNextRead()
	res := make(chan error, 1)
	go func() { _, err := h.c.setPower(m, true); res <- err }()
	<-gate.Entered() // preliminary level read
	closed := make(chan struct{})
	go func() { h.c.Close(); close(closed) }()
	waitFor(t, "closed", h.isClosed)
	gate.Release()
	if err := recv(t, "command", res); !errors.Is(err, errAutoOffClosed) {
		t.Fatalf("command: %v, want errAutoOffClosed", err)
	}
	recv(t, "Close", closed)
	if n := m.out.Calls(); n != 0 {
		t.Fatalf("%d setter calls after Close", n)
	}
}

func TestAutoOffAC9_ReadStateRefusedWhenClosed(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true)
	h.setEntries(dspec(m, 10*sec))

	handled, on, err := h.c.readState(m, m.GetState)
	if !handled || err != nil || !on {
		t.Fatalf("readState open: %v %v %v", handled, on, err)
	}
	h.c.Close()
	reads := m.out.Reads()
	handled, _, err = h.c.readState(m, m.GetState)
	if !handled || !errors.Is(err, errAutoOffClosed) {
		t.Fatalf("readState closed: %v %v", handled, err)
	}
	if m.out.Reads() != reads {
		t.Fatal("readState read the driver after Close")
	}
	// An unmanaged device is not handled.
	other := h.digital("Other", "fake|d_out|9", false)
	if handled, _, _ := h.c.readState(other, other.GetState); handled {
		t.Fatal("unmanaged device handled")
	}
}

// ---- AC10: readers ----

func TestAutoOffAC10_BlockedReadOnOneDriverIndependent(t *testing.T) {
	h := newAOHarness(t, true)
	slow := h.digital("Slow", "grenton|d_out|1", false)
	fast := h.digital("Fast", "shelly|d_out|1", false)
	s1, s2 := dspec(slow, 10*sec), dspec(fast, 10*sec)
	s1.Driver, s2.Driver = "grenton", "shelly"
	h.setEntries(s1, s2)

	gate := slow.out.BlockNextRead()
	h.c.Start(t.Context())
	<-gate.Entered() // the slow driver's reader is stuck

	fast.out.SetHardware(true)
	waitFor(t, "fast output observed", func() bool {
		if h.deadlineIn(fast) >= 0 {
			return true
		}
		h.clk.Advance(500 * time.Millisecond)
		return false
	})
	at := h.deadlineIn(fast)
	h.clk.AdvanceTo(h.clk.At(at))
	if fast.out.Hardware() {
		t.Fatal("expiry on the other driver did not run")
	}

	// The blocked read is counted in flight: Close waits for it, and returns
	// at its bound, not before.
	closed := make(chan struct{})
	bound := h.clk.Now().Add(autoOffCloseWait)
	go func() { h.c.Close(); close(closed) }()
	waitFor(t, "close wait timer", func() bool { return h.isClosed() && h.clk.HasTimerAt(bound) })
	notReturned(t, "Close", closed)
	h.clk.Advance(autoOffCloseWait - time.Millisecond)
	notReturned(t, "Close before its bound", closed)
	h.clk.Advance(time.Millisecond)
	recv(t, "Close at its bound", closed)
	gate.Release()
}

func TestAutoOffAC10_SameDriverReadOneAtATime(t *testing.T) {
	h := newAOHarness(t, true)
	var ms []*testPowerMember
	var specs []autoOffMemberSpec
	for i, name := range []string{"A", "B", "C"} {
		m := h.digital(name, "fake|d_out|"+string(rune('1'+i)), false)
		ms = append(ms, m)
		specs = append(specs, dspec(m, 10*sec))
	}
	h.setEntries(specs...)
	// One counter across the members: two devices of the driver read at the
	// same time show up as 2.
	shared := &readConcurrency{}
	for _, m := range ms {
		m.shared = shared
	}
	// Hold A's read so B and C would overlap with it if read concurrently.
	gate := ms[0].out.BlockNextRead()
	h.c.Start(t.Context())
	recv(t, "A's read", gate.Entered())
	// A reader per entry would read B and C right away; give it the chance.
	deadline := time.Now().Add(100 * time.Millisecond)
	for time.Now().Before(deadline) {
		if ms[1].out.Reads() != 0 || ms[2].out.Reads() != 0 || shared.max.Load() > 1 {
			t.Fatal("another device on the same driver was read while one read was in progress")
		}
		time.Sleep(time.Millisecond)
	}
	gate.Release()
	waitFor(t, "several passes", func() bool {
		if ms[2].out.Reads() >= 3 {
			return true
		}
		h.clk.Advance(500 * time.Millisecond)
		return false
	})
	for _, m := range ms {
		if n := m.maxReading.Load(); n > 1 {
			t.Fatalf("%s read %d at a time", m.name, n)
		}
	}
	if n := shared.max.Load(); n > 1 {
		t.Fatalf("%d reads on one driver at a time", n)
	}
	h.c.Close()
}

// ---- AC11: identity ----

func TestAutoOffAC11_SameNameDifferentOutputsIndependent(t *testing.T) {
	h := newAOHarness(t, true)
	a := h.digital("Lamp", "fake|d_out|1", false)
	b := h.digital("Lamp", "fake|d_out|2", false)
	if w := h.setEntries(dspec(a, 10*sec), dspec(b, 20*sec)); len(w) != 0 {
		t.Fatalf("warnings: %v", w)
	}
	a.SetValue(true)
	h.clk.Advance(5 * sec)
	b.SetValue(true)
	h.wantDeadline(a, 10*sec)
	h.wantDeadline(b, 25*sec)
	if h.c.periodOf(a) != 10*sec || h.c.periodOf(b) != 20*sec {
		t.Fatal("periods mixed up")
	}
	h.clk.Advance(5 * sec)
	if a.out.Hardware() || !b.out.Hardware() {
		t.Fatal("timers not independent")
	}
}

func TestAutoOffAC11_SharedOutput(t *testing.T) {
	for _, tt := range []struct {
		name       string
		pA, pB     time.Duration
		wantPeriod time.Duration
	}{
		{"one configured", 0, 20 * sec, 20 * sec},
		{"both, different periods", 30 * sec, 20 * sec, 20 * sec},
	} {
		for _, through := range []string{"A", "B"} {
			t.Run(tt.name+"/on through "+through, func(t *testing.T) {
				h := newAOHarness(t, true)
				a := h.digital("A", "fake|d_out|1", false)
				b := h.digitalOn("B", a.out)
				w := h.setEntries(dspec(a, tt.pA), dspec(b, tt.pB))
				if len(w) != 1 || !strings.Contains(w[0], "fake|d_out|1") || !strings.Contains(w[0], "A, B") {
					t.Fatalf("warnings = %v, want one naming the output and both devices", w)
				}
				dev := a
				if through == "B" {
					dev = b
				}
				dev.SetValue(true)
				h.wantDeadline(a, tt.wantPeriod)
				h.wantDeadline(b, tt.wantPeriod)
				if h.c.periodOf(a) != tt.pA || h.c.periodOf(b) != tt.pB {
					t.Fatal("each device reports its own period")
				}
			})
		}
	}
}

func TestAutoOffAC11_MixedRoleWarning(t *testing.T) {
	h := newAOHarness(t, true)
	analogOnly := h.analog("Strip", "fake|a_out|1", 0)
	withPower := h.digital("Spot", "fake|d_out|1", false)
	spot := dspec(withPower, 0)
	spot.LevelOutput = analogOnly.out.String()
	w := h.setEntries(aspec(analogOnly, 10*sec), spot)
	if len(w) != 1 || !strings.Contains(w[0], "brightness for Spot and power for Strip") {
		t.Fatalf("warnings = %v", w)
	}
	// No auto-off on the analog output: no warning.
	h2 := newAOHarness(t, true)
	analogOnly2 := h2.analog("Strip", "fake|a_out|1", 0)
	if w := h2.setEntries(aspec(analogOnly2, 0), spot); len(w) != 0 {
		t.Fatalf("warnings without auto-off: %v", w)
	}
}

// ---- not enabled (cmd/tui): periods for display only ----

func TestAutoOffNotEnabledHoldsPeriodsOnly(t *testing.T) {
	h := newAOHarness(t, false)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 5*sec))
	if h.c.periodOf(m) != 5*sec {
		t.Fatal("period not held for display")
	}
	if handled, _ := h.c.setPower(m, true); handled {
		t.Fatal("command handled by a controller that is not enabled")
	}
	m.SetValue(true)
	h.c.Start(t.Context())
	h.clk.Advance(time.Hour)
	if !m.out.Hardware() {
		t.Fatal("switched off by a controller that is not enabled")
	}
	h.wantDeadline(m, -1)

	// set_for(on, 60s) with a 5 s period keeps it on 60 s, then reverts (AC14).
	m.out.SetHardware(false)
	start := h.clk.Since()
	if err := h.tc.SetValueFor(m, true, time.Minute); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(59 * sec)
	if !m.out.Hardware() {
		t.Fatal("switched off before the timed period")
	}
	h.clk.Advance(1 * sec)
	if m.out.Hardware() {
		t.Fatal("not reverted")
	}
	if got, want := h.dhist(m), "on@0s on@"+start.String()+" off@"+(start+time.Minute).String(); got != want {
		t.Fatalf("writes = %q, want %q", got, want)
	}
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers", n)
	}
}

func TestAutoOffCloseIdempotentAndNil(t *testing.T) {
	var nilC *autoOffController
	nilC.Close()
	if nilC.Enabled() {
		t.Fatal("nil controller enabled")
	}
	h := newAOHarness(t, true)
	h.c.Close()
	h.c.Close()
}

// ---- code review fixes ----

// An analog-only "on" that writes nothing still invalidates every
// overlapping reading (the rule at noopOnLocked: it bumps writeSeq as a
// write does): here a read that sampled "off" before the outside switch-on
// and is applied after the no-op must not clear the fresh deadline. The rule
// also discards an off sampled after the no-op's own read; see
// TestAutoOffAC4_AnalogNoopOnDiscardsEveryOverlappingReadUntilNextPass.
func TestAutoOffAC4_AnalogNoopOnInvalidatesEveryOverlappingRead(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 0)
	h.setEntries(aspec(m, 10*sec))

	gate := m.out.BlockNextRead()
	done := make(chan struct{})
	go func() { h.observe(m); close(done) }()
	<-gate.Entered()      // the read sampled "off"
	m.out.SetHardware(60) // outside switch-on to a positive level
	h.clk.Advance(1 * sec)
	m.SetValue(true) // already on: no write, deadline set
	if n := m.out.Calls(); n != 0 {
		t.Fatalf("no-op on wrote %d times", n)
	}
	h.wantDeadline(m, 11*sec)
	gate.Release()
	recv(t, "observe", done)
	h.wantDeadline(m, 11*sec)
}

// A second Close waits for the first one's bounded drain instead of
// returning while a write is still inside the driver.
func TestAutoOffCloseSecondCallWaitsForDrain(t *testing.T) {
	for _, bound := range []bool{false, true} {
		name := "write released"
		if bound {
			name = "bound expires"
		}
		t.Run(name, func(t *testing.T) {
			h := newAOHarness(t, true)
			m := h.digital("Fan", "fake|d_out|1", false)
			h.setEntries(dspec(m, 10*sec))

			gate := m.out.BlockNextWrite()
			go m.SetValue(true)
			recv(t, "write", gate.Entered())

			first, second := make(chan struct{}), make(chan struct{})
			go func() { h.c.Close(); close(first) }()
			waitFor(t, "close wait timer", func() bool { return h.clk.Pending() == 1 })
			go func() { h.c.Close(); close(second) }()
			for _, ch := range []chan struct{}{first, second} {
				select {
				case <-ch:
					t.Fatal("Close returned while a write is in flight")
				case <-time.After(50 * time.Millisecond):
				}
			}
			if bound {
				h.clk.Advance(autoOffCloseWait)
			} else {
				gate.Release()
			}
			recv(t, "first Close", first)
			recv(t, "second Close", second)
			gate.Release()
		})
	}
}

// An analog-only expiry reads nothing: it writes the minimum as soon as it
// has the slot. The level the next on restores is kept current without that
// read: a level set from outside (wall dimmer) is remembered by the
// observation pass that reads it, one set through another member by its
// write.
func TestAutoOffAnalogExpiryRemembersLevel(t *testing.T) {
	t.Run("outside level, via an observation pass", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.analog("Lamp", "fake|a_out|1", 0)
		h.setEntries(aspec(m, 10*sec))
		m.SetValue(true) // 100
		h.clk.Advance(5 * sec)
		m.out.SetHardware(40) // wall dimmer
		h.observe(m)          // reads 40 (pending 100 timed out): remembered
		reads := m.out.Reads()
		h.clk.Advance(5 * sec) // expiry: no read
		if m.out.Reads() != reads {
			t.Fatal("the expiry read the level")
		}
		h.clk.Advance(1 * sec)
		m.SetValue(true)
		if got, want := h.ahist(m), "100@0s 0@10s 40@11s"; got != want {
			t.Fatalf("writes = %q, want %q (restores the outside level)", got, want)
		}
	})
	t.Run("other member", func(t *testing.T) {
		h := newAOHarness(t, true)
		a := h.analog("A", "fake|a_out|1", 0)
		b := h.analogOn("B", a.out)
		h.setEntries(aspec(a, 10*sec), aspec(b, 0))
		h.c.setLevelPct(b, 50)
		h.clk.Advance(11 * sec)
		a.SetValue(true)
		if got, want := h.ahist(a), "50@0s 0@10s 50@11s"; got != want {
			t.Fatalf("writes = %q, want %q", got, want)
		}
	})
	t.Run("read error ignored", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.analog("Lamp", "fake|a_out|1", 0)
		h.setEntries(aspec(m, 10*sec))
		m.SetValue(true)
		m.out.SetReadError(errors.New("unreadable"))
		h.clk.Advance(10 * sec)
		if got, want := h.ahist(m), "100@0s 0@10s"; got != want {
			t.Fatalf("writes = %q, want %q", got, want)
		}
	})
	t.Run("superseded expiry reads nothing", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.analog("Lamp", "fake|a_out|1", 0)
		h.setEntries(aspec(m, 10*sec))
		m.SetValue(true)
		fs := h.clk.TakeDue(10 * sec) // expiry held before the slot
		m.SetValue(true)              // renewal: the held expiry is superseded
		reads := m.out.Reads()
		fs[0]()
		if m.out.Reads() != reads {
			t.Fatal("a superseded expiry read the level")
		}
	})
}

// ---- review: rules each pinned by a focused test ----

func TestAutoOffAC3_OffBeforeExpiryCancelsAnalog(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 0)
	h.setEntries(aspec(m, 10*sec))

	m.SetValue(true)
	h.clk.Advance(4 * sec)
	m.SetValue(false)
	h.wantDeadline(m, -1)
	h.clk.Advance(time.Minute)
	if got, want := h.ahist(m), "100@0s 0@4s"; got != want {
		t.Fatalf("writes = %q, want %q (nothing at the old deadline)", got, want)
	}
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers left", n)
	}
}

// writeSeq rule on its own: a rejected command sets no trust window, so only
// writeSeq can keep out a reading whose read started before it. Deadline
// from a first sighting (no trust window); a read samples "off" and is held;
// the light is switched on from outside; a command is rejected; the held
// "off" reading must not clear the deadline.
func TestAutoOffAC5_WriteSeqRejectedCommandInvalidatesRead(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true)
	h.setEntries(dspec(m, 10*sec))
	h.observe(m)
	h.wantDeadline(m, 10*sec)

	m.out.SetHardware(false)
	gate := m.out.BlockNextRead()
	done := make(chan struct{})
	go func() { h.observe(m); close(done) }()
	recv(t, "read", gate.Entered()) // sampled "off"
	m.out.SetHardware(true)
	m.out.SetWriteError(errors.New("rejected"))
	if _, err := h.c.setPower(m, true); err == nil {
		t.Fatal("command not rejected")
	}
	gate.Release()
	recv(t, "observe", done)
	h.wantDeadline(m, 10*sec)
}

// AC5: a read that started before a write and returns while the write is
// still inside the driver is discarded.
func TestAutoOffAC5_ReadReturningDuringWriteDiscarded(t *testing.T) {
	t.Run("rejected write", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", true)
		h.setEntries(dspec(m, 10*sec))
		h.observe(m) // deadline 10, no trust window
		m.out.SetHardware(false)

		rg := m.out.BlockNextRead()
		done := make(chan struct{})
		go func() { h.observe(m); close(done) }()
		recv(t, "read", rg.Entered()) // sampled "off"
		m.out.SetWriteError(errors.New("rejected"))
		wg := m.out.BlockNextWrite()
		cmd := make(chan error, 1)
		go func() { _, err := h.c.setPower(m, true); cmd <- err }()
		recv(t, "write", wg.Entered())
		rg.Release()
		recv(t, "observe", done) // returned during the write
		h.wantDeadline(m, 10*sec)
		wg.Release()
		if err := recv(t, "command", cmd); err == nil {
			t.Fatal("command not rejected")
		}
		h.wantDeadline(m, 10*sec)
	})
	t.Run("accepted write", func(t *testing.T) {
		h := newAOHarness(t, true)
		m := h.digital("Fan", "fake|d_out|1", true) // on, not yet observed

		h.setEntries(dspec(m, 10*sec))
		rg := m.out.BlockNextRead()
		done := make(chan struct{})
		go func() { h.observe(m); close(done) }()
		recv(t, "read", rg.Entered()) // sampled "on"
		wg := m.out.BlockNextWrite()
		cmd := make(chan error, 1)
		go func() { _, err := h.c.setPower(m, false); cmd <- err }()
		recv(t, "write", wg.Entered())
		rg.Release()
		recv(t, "observe", done)
		h.wantDeadline(m, -1) // the "on" reading armed nothing
		wg.Release()
		if err := recv(t, "command", cmd); err != nil {
			t.Fatal(err)
		}
		h.wantDeadline(m, -1)
		if n := h.clk.Pending(); n != 0 {
			t.Fatalf("%d timers", n)
		}
	})
}

func TestAutoOffObserveDiscardsReadAfterCancel(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true) // on, no deadline yet
	h.setEntries(dspec(m, 10*sec))

	ctx, cancel := context.WithCancel(t.Context())
	gate := m.out.BlockNextRead()
	done := make(chan struct{})
	go func() { h.c.observe(ctx, h.entry(m)); close(done) }()
	recv(t, "read", gate.Entered())
	cancel()
	gate.Release()
	recv(t, "observe", done)
	h.wantDeadline(m, -1)
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers from a cancelled read", n)
	}
}

// The no-op path of an analog-only "on" checks closed after its
// preliminary read: Close during that read arms no timer.
func TestAutoOffAC9_AnalogNoopOnAfterCloseArmsNothing(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 60) // already on: the on is a no-op
	h.setEntries(aspec(m, 10*sec))

	gate := m.out.BlockNextRead()
	res := make(chan error, 1)
	go func() { _, err := h.c.setPower(m, true); res <- err }()
	recv(t, "preliminary read", gate.Entered())
	closed := make(chan struct{})
	go func() { h.c.Close(); close(closed) }()
	waitFor(t, "closed", h.isClosed)
	gate.Release()
	if err := recv(t, "command", res); !errors.Is(err, errAutoOffClosed) {
		t.Fatalf("command: %v, want errAutoOffClosed", err)
	}
	recv(t, "Close", closed)
	h.wantDeadline(m, -1)
	if n := h.clk.Pending(); n != 0 {
		t.Fatalf("%d timers armed after Close", n)
	}
}

// Relative brightness inside the trust window of an accepted off starts
// from off, although the reading still shows the old level.
func TestAutoOffAC4_RelativeBrightnessFromTrustedOff(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 60)
	m.out.SetLag(time.Minute) // still reads 60 after the off
	h.setEntries(aspec(m, time.Minute))

	m.SetValue(false)
	h.clk.Advance(5 * sec) // past the pending-level window, inside the trust window
	if _, err := h.c.adjustLevelPct(m, 10); err != nil {
		t.Fatal(err)
	}
	if got, want := h.ahist(m), "0@0s 10@5s"; got != want {
		t.Fatalf("writes = %q, want %q (starts from off)", got, want)
	}
}

// Relative brightness starts from the entry's pending level while the
// driver has not read it back yet.
func TestAutoOffAC4_RelativeBrightnessFromPendingLevel(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 0)
	m.out.SetLag(time.Minute) // still reads 0
	h.setEntries(aspec(m, time.Minute))

	h.c.setLevelPct(m, 40)
	h.clk.Advance(1 * sec)
	if _, err := h.c.adjustLevelPct(m, 10); err != nil {
		t.Fatal(err)
	}
	if got, want := h.ahist(m), "40@0s 50@1s"; got != want {
		t.Fatalf("writes = %q, want %q (starts from the pending 40)", got, want)
	}
}

func TestAutoOffToggleUnknownStateDoesNothing(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	m.out.SetReadError(errors.New("unreadable"))
	if handled, err := h.c.toggle(m); !handled || err == nil {
		t.Fatalf("toggle = %v, %v; want the read error", handled, err)
	}
	if n := m.out.Calls(); n != 0 {
		t.Fatalf("%d writes on an unknown state", n)
	}
	h.wantDeadline(m, -1)
}

// The pending-level window (analogPendingTimeout) starts when the level
// write returns, not when it was admitted.
func TestAutoOffAC4_PendingLevelWindowStartsAtResult(t *testing.T) {
	h := newAOHarness(t, true)
	a := h.analog("A", "fake|a_out|1", 0)
	b := h.analogOn("B", a.out)
	a.out.SetLag(time.Minute) // the reading stays at 0
	h.setEntries(aspec(a, time.Minute), aspec(b, 0))

	gate := a.out.BlockNextWrite()
	res := make(chan error, 1)
	go func() { _, err := h.c.setLevelPct(a, 40); res <- err }()
	recv(t, "write", gate.Entered())
	h.clk.Advance(5 * sec) // the write takes 5 s
	gate.Release()
	if err := recv(t, "level write", res); err != nil {
		t.Fatal(err)
	}
	h.clk.Advance(2 * sec) // 7 s after admission, 2 s after the result
	b.SetValue(true)
	if got, want := h.ahist(a), "40@5s"; got != want {
		t.Fatalf("writes = %q, want %q (the pending 40 still decides)", got, want)
	}
}

// A rejected level write rolls the entry's pending level back.
func TestAutoOffAC4_RejectedLevelWriteRollsBackPending(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.analog("Lamp", "fake|a_out|1", 0)
	h.setEntries(aspec(m, time.Minute))

	m.out.SetWriteError(errors.New("rejected"))
	if _, err := h.c.setLevelPct(m, 70); err == nil {
		t.Fatal("level write not rejected")
	}
	m.out.SetWriteError(nil)
	m.SetValue(true) // reads 0, nothing pending: written
	if n := m.out.Calls(); n != 2 || m.out.Hardware() == 0 {
		t.Fatalf("setter calls = %d, hardware %d; want the on written", n, m.out.Hardware())
	}
}

// Each reader pauses 500 ms between passes.
func TestAutoOffObservationInterval(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", false)
	h.setEntries(dspec(m, 10*sec))
	h.c.Start(t.Context())
	defer h.c.Close()

	waitFor(t, "first pass", func() bool { return m.out.Reads() == 1 && h.clk.Pending() == 1 })
	at, _ := h.clk.NextDue()
	if d := at.Sub(h.clk.Now()); d != 500*time.Millisecond {
		t.Fatalf("next pass in %v, want 500ms", d)
	}
	h.clk.Advance(500 * time.Millisecond)
	waitFor(t, "second pass", func() bool { return m.out.Reads() == 2 })
}

// Close stops the readers: once Start ran, no timer is left after Close.
func TestAutoOffCloseStopsReaders(t *testing.T) {
	h := newAOHarness(t, true)
	a := h.digital("A", "fake|d_out|1", false)
	b := h.digital("B", "shelly|d_out|1", false)
	sa, sb := dspec(a, 10*sec), dspec(b, 10*sec)
	sb.Driver = "shelly"
	h.setEntries(sa, sb)
	h.c.Start(t.Context())
	waitFor(t, "readers waiting", func() bool { return h.clk.Pending() == 2 })
	h.c.Close()
	waitFor(t, "readers stopped", func() bool { return h.clk.Pending() == 0 })
	reads := a.out.Reads() + b.out.Reads()
	h.clk.Advance(time.Minute)
	time.Sleep(20 * time.Millisecond)
	if n := a.out.Reads() + b.out.Reads(); n != reads {
		t.Fatalf("%d reads after Close", n-reads)
	}
}

// AC5: a reading cannot be applied between a write finishing and its result
// being published. A command's setter has returned (rejected, so the result
// changes nothing) and is held before publication while the device reads
// off: the observer pass during that interval is discarded, and the running
// deadline stands after the result is published.
func TestAutoOffAC5_ReadingBetweenSetterAndResultDiscarded(t *testing.T) {
	h := newAOHarness(t, true)
	m := h.digital("Fan", "fake|d_out|1", true)
	h.setEntries(dspec(m, 10*sec))
	h.observe(m)             // deadline 10, no trust window
	m.out.SetHardware(false) // switched off at the wall
	m.out.SetWriteError(errors.New("rejected"))

	held := make(chan struct{})
	proceed := make(chan struct{})
	h.c.testHookAfterWrite = func(*autoOffEntry) {
		close(held)
		<-proceed
	}
	cmd := make(chan error, 1)
	go func() { _, err := h.c.setPower(m, true); cmd <- err }()
	recv(t, "setter returned", held)
	h.observe(m) // reads off during the interval
	h.wantDeadline(m, 10*sec)
	close(proceed)
	if err := recv(t, "command", cmd); err == nil {
		t.Fatal("command not rejected")
	}
	h.wantDeadline(m, 10*sec)
	h.c.testHookAfterWrite = nil
	h.observe(m) // the next pass applies the off reading
	h.wantDeadline(m, -1)
}

// AC5, the same interval for a reading whose read started before the write
// was admitted and returns after the setter returned: discarded (writeSeq
// changed), so the deadline stands. Applied before publication, e.writing
// is still set as well; applied after publication, e.writing is clear and
// only the write-generation check keeps the reading out.
func TestAutoOffAC5_ReadSpanningSetterReturnDiscarded(t *testing.T) {
	for _, afterPublish := range []bool{false, true} {
		name := "applied before publication"
		if afterPublish {
			name = "applied after publication (generation check alone)"
		}
		t.Run(name, func(t *testing.T) {
			h := newAOHarness(t, true)
			m := h.digital("Fan", "fake|d_out|1", true)
			h.setEntries(dspec(m, 10*sec))
			h.observe(m) // deadline 10
			m.out.SetHardware(false)
			m.out.SetWriteError(errors.New("rejected"))

			rg := m.out.BlockNextRead()
			done := make(chan struct{})
			go func() { h.observe(m); close(done) }()
			recv(t, "read", rg.Entered()) // sampled "off"

			held := make(chan struct{})
			proceed := make(chan struct{})
			h.c.testHookAfterWrite = func(*autoOffEntry) {
				close(held)
				<-proceed
			}
			cmd := make(chan error, 1)
			go func() { _, err := h.c.setPower(m, true); cmd <- err }()
			recv(t, "setter returned", held)
			if afterPublish {
				close(proceed)
				if err := recv(t, "command", cmd); err == nil {
					t.Fatal("command not rejected")
				}
				e := h.entry(m)
				h.c.mu.Lock()
				writing := e.writing
				h.c.mu.Unlock()
				if writing {
					t.Fatal("writing still set after publication")
				}
				rg.Release()
				recv(t, "observe", done) // applied after the result
				h.wantDeadline(m, 10*sec)
				return
			}
			rg.Release()
			recv(t, "observe", done) // applied (or not) inside the interval
			h.wantDeadline(m, 10*sec)
			close(proceed)
			if err := recv(t, "command", cmd); err == nil {
				t.Fatal("command not rejected")
			}
			h.wantDeadline(m, 10*sec)
		})
	}
}
