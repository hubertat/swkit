package swkit

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/log"
)

// Scene-level tests for CHG-002 step 5: Scene.ActivateScheduled and closed
// scenes doing nothing (Q20). Scheduler-level cases are in
// scene_schedule_test.go.

// failingDimmer is a Dimmable whose brightness read always fails, so a
// relative brightness step returns an error. It counts every call.
type failingDimmer struct {
	name  string
	mu    sync.Mutex
	reads int
	sets  int
}

func (d *failingDimmer) Name() string  { return d.name }
func (d *failingDimmer) SetValue(bool) { d.count(&d.sets) }
func (d *failingDimmer) Toggle()       { d.count(&d.sets) }
func (d *failingDimmer) SetBrightness(int) {
	d.count(&d.sets)
}
func (d *failingDimmer) GetBrightness() (int, error) {
	d.count(&d.reads)
	return 0, errors.New("read failed")
}
func (d *failingDimmer) count(n *int) {
	d.mu.Lock()
	*n++
	d.mu.Unlock()
}
func (d *failingDimmer) calls() (reads, sets int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.reads, d.sets
}

// admitCounter is a fake admit: it admits (or refuses with err) and counts
// how often admit and its release were called.
type admitCounter struct {
	err      error
	admits   int
	releases int
}

func (a *admitCounter) admit() (func(), error) {
	a.admits++
	if a.err != nil {
		return nil, a.err
	}
	return func() { a.releases++ }, nil
}

func TestSceneAC8_ActivateScheduledSelectsAppliesAndSchedules(t *testing.T) {
	a := newTestLight("A", false)
	b := newTestLight("B", false)
	sc, ft := newDelayScene(t, a, b)

	// A manual evening activation leaves delayed steps pending.
	if err := sc.Activate(1); err != nil {
		t.Fatal(err)
	}
	pendingBefore := len(ft.timers)

	ad := &admitCounter{}
	var selectedIdx []int
	idx, err := sc.ActivateScheduled(0, false, ad.admit, func(i int) { selectedIdx = append(selectedIdx, i) })
	if err != nil || idx != 0 {
		t.Fatalf("ActivateScheduled(0) = %d, %v", idx, err)
	}
	for i := 0; i < pendingBefore; i++ {
		if !ft.timers[i].cancelled {
			t.Errorf("previous state's delayed step %d not cancelled", i)
		}
	}
	if on, _ := a.GetState(); on {
		t.Error("state 0's immediate step (off:A) did not run")
	}

	idx, err = sc.ActivateScheduled(1, false, ad.admit, func(i int) { selectedIdx = append(selectedIdx, i) })
	if err != nil || idx != 1 {
		t.Fatalf("ActivateScheduled(1) = %d, %v", idx, err)
	}
	if on, _ := a.GetState(); !on {
		t.Error("immediate step on:A did not run")
	}
	if got := len(ft.timers) - pendingBefore; got != 2 {
		t.Errorf("scheduled %d delayed batches, want 2", got)
	}
	if cur := sc.CurrentState(); cur != 1 {
		t.Errorf("CurrentState = %d, want 1", cur)
	}
	if fmt.Sprint(selectedIdx) != "[0 1]" {
		t.Errorf("selected callbacks %v, want [0 1]", selectedIdx)
	}
	if ad.admits != 2 || ad.releases != 2 {
		t.Errorf("admit/release calls = %d/%d, want 2/2", ad.admits, ad.releases)
	}
}

func TestSceneAC8_ScheduledStepErrorKeepsStateSelected(t *testing.T) {
	d := &failingDimmer{name: "D"}
	sc, err := NewScene(SceneConfig{
		Name:    "E",
		Devices: []string{"D"},
		States: []SceneStateConfig{
			{Name: "Off", Actions: []string{"off:D"}},
			{Name: "Up", Actions: []string{"brightness_up:10:D"}},
		},
	}, resolverFrom(d), log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	ad := &admitCounter{}
	selected := false
	idx, err := sc.ActivateScheduled(1, false, ad.admit, func(int) { selected = true })
	if err == nil {
		t.Fatal("a failing relative brightness step must return its error")
	}
	if idx != 1 || !selected || sc.CurrentState() != 1 {
		t.Errorf("idx=%d selected=%v current=%d; the state must stay selected", idx, selected, sc.CurrentState())
	}
	if ad.admits != 1 {
		t.Errorf("admit called %d times, want 1 (no retry)", ad.admits)
	}
	if reads, sets := d.calls(); reads != 1 || sets != 0 {
		t.Errorf("device attempts: %d reads, %d writes; want one read and no write (no retry)", reads, sets)
	}
}

// AC8 / Q15: a scheduled activation is an ordinary one: it restarts the
// toggle-timeout clock.
func TestSceneAC8_ScheduledActivationRestartsToggleTimeout(t *testing.T) {
	a := newRecordingDevice("A")
	sc, err := NewScene(SceneConfig{
		Name:                 "T",
		Devices:              []string{"A"},
		ToggleTimeoutSeconds: 60,
		States: []SceneStateConfig{
			{Name: "Off", Actions: []string{"off:A"}},
			{Name: "On", Actions: []string{"on:A"}},
			{Name: "Two", Actions: []string{"brightness:20:A"}},
		},
	}, resolverFrom(a), log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	now := t0
	sc.now = func() time.Time { return now }
	if err := sc.Activate(1); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(50 * time.Second)
	ad := &admitCounter{}
	if _, err := sc.ActivateScheduled(1, false, ad.admit, nil); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(100 * time.Second) // 100 s after the manual, 50 s after the scheduled one
	if cur, next := sc.ToggleInfo(); cur != 1 || next != 2 {
		t.Errorf("ToggleInfo = %d, %d; want 1, 2 (the scheduled activation restarted the timeout)", cur, next)
	}
	now = t0.Add(110 * time.Second)
	if _, next := sc.ToggleInfo(); next != 0 {
		t.Errorf("60 s after the scheduled activation the toggle should go to 0, got %d", next)
	}
}

// snapshot of the scene's selection state, to prove "no side effects".
type sceneSnap struct {
	current    int
	gen        uint64
	nextTicket uint64
	pending    int
	changedAt  string
}

func snapScene(sc *Scene) sceneSnap {
	sc.mu.Lock()
	defer sc.mu.Unlock()
	return sceneSnap{sc.current, sc.gen, sc.nextTicket, len(sc.pending), sc.changedAt.String()}
}

func TestSceneAC8_OnlyFromOffSkippedWithoutSideEffects(t *testing.T) {
	a := newTestLight("A", false)
	b := newTestLight("B", false)
	sc, ft := newDelayScene(t, a, b)
	if err := sc.Activate(1); err != nil { // not at 0, delayed steps pending
		t.Fatal(err)
	}
	a.SetValue(false)
	before := snapScene(sc)
	timersBefore := len(ft.timers)

	ad := &admitCounter{}
	selected := false
	_, err := sc.ActivateScheduled(1, true, ad.admit, func(int) { selected = true })
	if !errors.Is(err, errSceneNotFromOff) {
		t.Fatalf("err = %v, want errSceneNotFromOff", err)
	}
	if after := snapScene(sc); after != before {
		t.Errorf("skip changed the scene: %+v -> %+v", before, after)
	}
	for i, tm := range ft.timers {
		if tm.cancelled {
			t.Errorf("skip cancelled pending delayed step %d", i)
		}
	}
	if len(ft.timers) != timersBefore || selected {
		t.Error("skip scheduled steps or reported a selection")
	}
	if on, _ := a.GetState(); on {
		t.Error("skip applied an immediate step")
	}
	if ad.admits != 1 || ad.releases != 1 {
		t.Errorf("admit/release = %d/%d, want 1/1 (admitted, then released on skip)", ad.admits, ad.releases)
	}
}

func TestSceneAC8_AdmitRefusalHasNoSideEffects(t *testing.T) {
	a := newTestLight("A", false)
	b := newTestLight("B", false)
	sc, _ := newDelayScene(t, a, b)
	before := snapScene(sc)
	drop := errors.New("too late")
	ad := &admitCounter{err: drop}
	selected := false
	_, err := sc.ActivateScheduled(1, false, ad.admit, func(int) { selected = true })
	if err != drop {
		t.Fatalf("err = %v, want the admit error", err)
	}
	if after := snapScene(sc); after != before || selected || ad.releases != 0 {
		t.Errorf("refused admission had side effects: %+v -> %+v selected=%v releases=%d", before, after, selected, ad.releases)
	}
	if on, _ := a.GetState(); on {
		t.Error("refused admission applied a step")
	}
}

// Re-activating an action-bearing state 0 from state 0 (OnlyFromOff passes)
// runs its steps again and cancels pending delayed steps.
func TestSceneAC8_ReactivateActionBearingStateZero(t *testing.T) {
	a := newRecordingDevice("A")
	sc, err := NewScene(SceneConfig{
		Name:    "Z",
		Devices: []string{"A"},
		States: []SceneStateConfig{
			{Name: "Off", Actions: []string{"off:A", "after:5m:brightness:0:A"}},
			{Name: "On", Actions: []string{"on:A"}},
		},
	}, resolverFrom(a), log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	ft := &fakeSceneTimers{}
	ft.install(sc)
	if err := sc.Activate(0); err != nil {
		t.Fatal(err)
	}
	ad := &admitCounter{}
	if idx, err := sc.ActivateScheduled(0, true, ad.admit, nil); err != nil || idx != 0 {
		t.Fatalf("ActivateScheduled(0, onlyFromOff) = %d, %v", idx, err)
	}
	if !ft.timers[0].cancelled {
		t.Error("the earlier activation's delayed step was not cancelled")
	}
	if len(ft.timers) != 2 {
		t.Errorf("timers = %d, want 2 (one per activation)", len(ft.timers))
	}
	if _, calls := a.state(); fmt.Sprint(calls) != "[off off]" {
		t.Errorf("calls = %v, want [off off]", calls)
	}
}

// Racing toggles never produce a scheduled OnlyFromOff activation on top of
// a non-zero state: the check and the selection are one critical section.
func TestSceneAC8_RacingTogglesNeverScheduleOnNonZero(t *testing.T) {
	a := &jitterDevice{name: "A"}
	sc, err := NewScene(SceneConfig{
		Name:    "R",
		Devices: []string{"A"},
		States: []SceneStateConfig{
			{Name: "s0", Actions: []string{"off:A"}},
			{Name: "s1", Actions: []string{"on:A"}},
			{Name: "s2", Actions: []string{"brightness:50:A"}},
		},
	}, resolverFrom(a), log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var bad []int
	selections, skips := 0, 0
	// Rounds of racing toggles and scheduled activations, until both a
	// successful scheduled selection and a skip have raced (bounded).
	for round := 0; round < 500 && (selections == 0 || skips == 0 || round < 4); round++ {
		if err := sc.Activate(0); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := 0; i < 8; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				sc.Toggle()
			}()
			go func() {
				defer wg.Done()
				<-start
				var seen int
				admit := func() (func(), error) {
					seen = sc.current // sc.mu is held by the caller
					return func() {}, nil
				}
				_, err := sc.ActivateScheduled(2, true, admit, func(int) {
					mu.Lock()
					defer mu.Unlock()
					selections++
					if seen != 0 {
						bad = append(bad, seen)
					}
				})
				switch {
				case errors.Is(err, errSceneNotFromOff):
					mu.Lock()
					skips++
					mu.Unlock()
				case err != nil:
					t.Errorf("ActivateScheduled: %v", err)
				}
			}()
		}
		close(start)
		wg.Wait()
	}
	if len(bad) > 0 {
		t.Errorf("scheduled OnlyFromOff activations selected on top of states %v", bad)
	}
	if selections == 0 || skips == 0 {
		t.Errorf("no race exercised both outcomes: %d selections, %d skips", selections, skips)
	}
	t.Logf("%d scheduled selections, %d skips", selections, skips)
}

// AC9(c), scene part: a manual activation of a closed scene does nothing.
func TestSceneAC9c_ManualActivationOfClosedSceneDoesNothing(t *testing.T) {
	a := newRecordingDevice("A")
	sc, err := NewScene(SceneConfig{
		Name:    "C",
		Devices: []string{"A"},
		States: []SceneStateConfig{
			{Name: "Off", Actions: []string{"off:A"}},
			{Name: "On", Actions: []string{"on:A", "after:1m:off:A"}},
		},
	}, resolverFrom(a), log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	ft := &fakeSceneTimers{}
	ft.install(sc)
	sc.Close()
	before := snapScene(sc)
	if err := sc.Activate(1); !errors.Is(err, ErrSceneClosed) {
		t.Errorf("Activate = %v, want ErrSceneClosed", err)
	}
	if _, err := sc.ToggleState(); !errors.Is(err, ErrSceneClosed) {
		t.Errorf("ToggleState = %v, want ErrSceneClosed", err)
	}
	sc.Toggle()
	sc.SetValue(true)
	ad := &admitCounter{}
	if _, err := sc.ActivateScheduled(1, false, ad.admit, nil); !errors.Is(err, ErrSceneClosed) {
		t.Errorf("ActivateScheduled = %v, want ErrSceneClosed", err)
	}
	if ad.admits != 0 {
		t.Error("admit was called for a closed scene")
	}
	if after := snapScene(sc); after != before {
		t.Errorf("closed scene changed: %+v -> %+v", before, after)
	}
	if _, calls := a.state(); len(calls) != 0 || len(ft.timers) != 0 {
		t.Errorf("closed scene ran steps %v / scheduled %d timers", calls, len(ft.timers))
	}
}

// Q20: an activation selected before Close but still waiting for its ticket
// starts no step when its turn comes, and the ticket queue still advances.
func TestSceneClosedWhileWaitingForTicketStartsNoStep(t *testing.T) {
	a := newRecordingDevice("A")
	sc, err := NewScene(SceneConfig{
		Name:    "W",
		Devices: []string{"A"},
		States: []SceneStateConfig{
			{Name: "Off", Actions: []string{"off:A"}},
			{Name: "On", Actions: []string{"on:A", "brightness:30:A"}},
		},
	}, resolverFrom(a), log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	a.blockOn = "on"
	first := make(chan struct{})
	go func() { sc.Activate(1); close(first) }()
	<-a.entered
	second := make(chan struct{})
	go func() { sc.Activate(0); close(second) }()
	waitTicket(t, sc, 2)
	sc.Close()
	close(a.release)
	<-first
	<-second
	if _, calls := a.state(); fmt.Sprint(calls) != "[on]" {
		t.Errorf("calls = %v, want [on] (the admitted step only)", calls)
	}
	sc.applyMu.Lock()
	serving := sc.serving
	sc.applyMu.Unlock()
	if serving != 2 {
		t.Errorf("serving = %d, want 2 (both tickets released)", serving)
	}
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(time.Millisecond)
	}
}

// waitTicket waits until n tickets have been handed out (n selections).
func waitTicket(t *testing.T, sc *Scene, n uint64) {
	t.Helper()
	waitUntil(t, fmt.Sprintf("%d tickets on scene %s", n, sc.name), func() bool {
		sc.mu.Lock()
		defer sc.mu.Unlock()
		return sc.nextTicket >= n
	})
}
