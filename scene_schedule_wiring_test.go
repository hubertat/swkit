package swkit

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hubertat/swkit/app"
)

// CHG-002 step 7: Setup builds the scheduler per generation; only an
// enabled SwKit starts it; the clock state is handed over on reload.

const wiringScheduleConfig = `{
  "Name": "t",
  "FakeDriver": {},
  "Lights": [ { "Name": "Porch lamp", "DigitalOutName": "mock_driver|d_out|1" } ],
  "Scenes": [ { "Name": "Porch", "Devices": ["Porch lamp"], "States": [
    { "Name": "Off", "Actions": ["off:Porch lamp"] },
    { "Name": "On", "Actions": ["on:Porch lamp"], "Schedules": [ { "At": "08:00" } ] }
  ] } ]
}`

// localAt is 30 Nov 2026 at hh:mm:ss in the controller's zone (the
// scheduler built by Setup uses time.Local).
func localAt(hh, mm, ss int) time.Time {
	return time.Date(2026, 11, 30, hh, mm, ss, 0, time.Local)
}

// wiringGeneration parses the config and sets it up with a fake scheduler
// clock whose timers never fire (tests drive the loop with tick). enabled
// mirrors the daemon (EnableScheduler with the handover).
func wiringGeneration(t *testing.T, clk *schedClock, logs *logCapture, enabled bool, h ScheduleHandover) *SwKit {
	t.Helper()
	return setupScheduleGeneration(t, wiringScheduleConfig, clk, logs, enabled, h)
}

// setupScheduleGeneration is wiringGeneration for any config.
func setupScheduleGeneration(t *testing.T, config string, clk *schedClock, logs *logCapture, enabled bool, h ScheduleHandover) *SwKit {
	t.Helper()
	sw := &SwKit{}
	if err := json.Unmarshal([]byte(config), sw); err != nil {
		t.Fatal(err)
	}
	sw.clockHooks = &swkitClockHooks{
		now:       clk.now,
		afterFunc: func(time.Duration, func()) func() { return func() {} },
	}
	if enabled {
		sw.EnableScheduler(h)
	}
	if err := sw.Setup(context.Background(), logs.logger()); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	t.Cleanup(func() { _ = sw.Close() })
	return sw
}

func porchOn(t *testing.T, sw *SwKit) bool {
	t.Helper()
	on, err := sw.lights[0].GetState()
	if err != nil {
		t.Fatal(err)
	}
	return on
}

// reloadLike runs the daemon's reload order on the SwKit API: stop the old
// scheduler first and wait for its loop, close the old instance, enable the
// new one with the handover, Setup, and (unless startNew is false) start it.
func reloadLike(t *testing.T, old *SwKit, clk *schedClock, logs *logCapture, startNew bool) *SwKit {
	t.Helper()
	h := old.StopScheduler()
	<-old.SchedulerDone()
	_ = old.Close()
	next := wiringGeneration(t, clk, logs, true, h)
	if startNew {
		next.StartScheduler(context.Background())
	}
	return next
}

// AC14 (wiring): a SwKit that was not enabled (the standalone TUI) builds
// the scheduler but never starts it: StartScheduler does nothing, the status
// is "not running in this program", and a due occurrence is not attempted.
// An enabled SwKit (the daemon) attempts it.
func TestScheduleAC14_StandaloneNeverStartsDaemonAttempts(t *testing.T) {
	for _, daemon := range []bool{false, true} {
		clk := &schedClock{}
		clk.set(localAt(7, 58, 0))
		logs := &logCapture{}
		sw := wiringGeneration(t, clk, logs, daemon, ScheduleHandover{})
		sw.StartScheduler(context.Background())
		clk.set(localAt(8, 1, 0))
		sw.scheduler.tick()
		if !daemon {
			if got := sw.SchedulerStatus(); got != ScheduleStatusNotInThisProgram {
				t.Errorf("standalone status = %q", got)
			}
			if sw.scheduler.handed != 0 || sw.scenes[0].CurrentState() != 0 || porchOn(t, sw) {
				t.Error("the standalone program attempted a scheduled activation")
			}
			if clk.samples() != 0 {
				t.Errorf("the standalone scheduler sampled the clock %d times", clk.samples())
			}
			continue
		}
		if got := sw.SchedulerStatus(); got != "" {
			t.Errorf("daemon status = %q, want running (empty)", got)
		}
		waitUntil(t, "the scheduled activation", func() bool { return sw.scenes[0].CurrentState() == 1 && porchOn(t, sw) })
		if logs.count(lnSelected) != 1 {
			t.Errorf("selected lines:\n%s", logs)
		}
		sw.StopScheduler()
		if got := sw.SchedulerStatus(); got != ScheduleStatusNotRunning {
			t.Errorf("status after StopScheduler = %q", got)
		}
	}
}

// Chained reload: two reloads in quick succession, the second before the
// new scheduler's loop ran (and, separately, before it was even started),
// must not replay an occurrence. The 08:00 occurrence fires in generation
// 1 (mark 08:02); the clock then steps back to 07:59, inside the re-lived
// span. Each reload hands the mark on; generation 3 must not fire 08:00
// again when the clock passes it.
func TestScheduleWiring_ChainedReloadDoesNotReplay(t *testing.T) {
	for _, startSecond := range []bool{true, false} {
		clk := &schedClock{}
		clk.set(localAt(7, 58, 0))
		logs := &logCapture{}
		gen1 := wiringGeneration(t, clk, logs, true, ScheduleHandover{})
		gen1.StartScheduler(context.Background())
		clk.set(localAt(8, 2, 0))
		gen1.scheduler.tick()
		waitUntil(t, "the 08:00 activation", func() bool { return logs.count(lnSelected) == 1 && porchOn(t, gen1) })

		clk.set(localAt(7, 59, 0))
		gen2 := reloadLike(t, gen1, clk, logs, startSecond)
		gen3 := reloadLike(t, gen2, clk, logs, true)

		if st := gen3.scheduler.clockStateForTest(); !st.Mark.Equal(localAt(8, 2, 0)) {
			t.Fatalf("generation 3 mark = %v, want the handed-over 08:02", st.Mark)
		}
		for _, hhmm := range [][2]int{{8, 1}, {8, 2}, {8, 3}, {8, 4}} {
			clk.set(localAt(hhmm[0], hhmm[1], 0))
			gen3.scheduler.tick()
		}
		if n := gen3.scheduler.handedForTest(); n != 0 {
			t.Errorf("start second %v: generation 3 handed %d occurrences: the 08:00 occurrence was replayed", startSecond, n)
		}
		if gen3.scenes[0].CurrentState() != 0 || porchOn(t, gen3) {
			t.Errorf("start second %v: the replayed occurrence switched the scene", startSecond)
		}
		if logs.count(lnSelected) != 1 {
			t.Errorf("start second %v: %d selected lines, want 1:\n%s", startSecond, logs.count(lnSelected), logs)
		}
	}
}

// A Setup builds a scheduler with the immutable Location: a later change to
// the mutable config field (what the config provider publishes after a
// save) does not reach the running generation.
func TestScheduleWiring_RulesAndLocationImmutable(t *testing.T) {
	sw := &SwKit{}
	if err := json.Unmarshal([]byte(wiringScheduleConfig), sw); err != nil {
		t.Fatal(err)
	}
	sw.Location = &app.Location{Latitude: fptr(52), Longitude: fptr(21)}
	sw.Scenes[0].States[1].Schedules = append(sw.Scenes[0].States[1].Schedules, app.ScheduleEntry{At: "sunset"})
	if err := sw.Setup(context.Background(), (&logCapture{}).logger()); err != nil {
		t.Fatal(err)
	}
	defer sw.Close()
	*sw.Location.Latitude = 10
	sw.Scenes[0].States[1].Schedules[0].At = "09:00"
	res := sw.scheduler.Resolver()
	if res.lat != 52 || res.lon != 21 || !res.hasSite {
		t.Errorf("resolver site = %v %v %v", res.lat, res.lon, res.hasSite)
	}
	if r := sw.scheduler.rules[0]; r.rule.At.Hour != 8 || r.scene != sw.scenes[0] || r.state != 1 || r.entry != 0 {
		t.Errorf("rule 0 = %+v", r)
	}
	if len(sw.scheduler.rules) != 2 {
		t.Errorf("%d rules, want 2", len(sw.scheduler.rules))
	}
}

func (s *sceneScheduler) clockStateForTest() scheduleClockState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return scheduleClockState{s.mark, s.waiting}
}

func (s *sceneScheduler) handedForTest() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.handed
}
