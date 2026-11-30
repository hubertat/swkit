package swkit

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/hubertat/swkit/app"
)

// CHG-002 review finding 4: the preview endpoint's work budget.

func previewBudgetProvider(t *testing.T) (*SwKitProvider, *schedClock) {
	t.Helper()
	clk := &schedClock{}
	clk.set(localAt(7, 50, 0))
	cfg := generationConfig("A", `"Location": {"Latitude": 52.2297, "Longitude": 21.0122},`, "08:00")
	sw := setupScheduleGeneration(t, cfg, clk, &logCapture{}, true, ScheduleHandover{})
	return NewStateProvider(sw), clk
}

// At most previewSlots forecasts run at once; another request waits, gives
// up with its context, and gets ErrSchedulePreviewBusy after the wait.
func TestSchedulePreview_ConcurrentForecastsBounded(t *testing.T) {
	p, _ := previewBudgetProvider(t)
	orig := previewSlotWait
	t.Cleanup(func() { previewSlotWait = orig })
	previewSlotWait = 100 * time.Millisecond

	release := make(chan struct{})
	entered := make(chan struct{}, previewSlots+1)
	var running, peak int
	var mu sync.Mutex
	p.hookPreviewSlot = func() {
		mu.Lock()
		running++
		peak = max(peak, running)
		mu.Unlock()
		entered <- struct{}{}
		<-release
		mu.Lock()
		running--
		mu.Unlock()
	}
	entry := app.ScheduleEntry{At: "sunset"}
	var wg sync.WaitGroup
	for i := 0; i < previewSlots; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := p.PreviewSchedule(context.Background(), entry, nil); err != nil {
				t.Error(err)
			}
		}()
	}
	for i := 0; i < previewSlots; i++ {
		<-entered
	}

	// No slot: a busy answer after the wait, without entering.
	start := time.Now()
	if _, err := p.PreviewSchedule(context.Background(), entry, nil); !errors.Is(err, app.ErrSchedulePreviewBusy) {
		t.Errorf("third preview: %v, want ErrSchedulePreviewBusy", err)
	}
	if d := time.Since(start); d < previewSlotWait {
		t.Errorf("gave up after %v, before the wait of %v", d, previewSlotWait)
	}
	// A cancelled request gives up at once with its context's error.
	previewSlotWait = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := p.PreviewSchedule(ctx, entry, nil); done <- err }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled preview: %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled preview kept waiting for a slot")
	}
	// Invalid input is answered without a slot.
	if _, err := p.PreviewSchedule(context.Background(), app.ScheduleEntry{At: "25:00"}, nil); err == nil || errors.Is(err, app.ErrSchedulePreviewBusy) {
		t.Errorf("invalid entry while busy: %v, want the validator's error", err)
	}

	close(release)
	wg.Wait()
	if peak != previewSlots {
		t.Errorf("peak concurrent forecasts %d, want %d", peak, previewSlots)
	}
	// Slots are released: a later preview runs.
	p.hookPreviewSlot = nil
	if _, err := p.PreviewSchedule(context.Background(), entry, nil); err != nil {
		t.Errorf("after release: %v", err)
	}
}

// The forecast loop checks the request context between dates: a context
// cancelled during the forecast stops it at the next date.
func TestSchedulePreview_ForecastStopsOnCancel(t *testing.T) {
	pole := &app.Location{Latitude: fptr(90), Longitude: fptr(0)}
	r := newScheduleResolver(time.Local, pole)
	ctx, cancel := context.WithCancel(context.Background())
	dates := 0
	r.trace = func(civilDate) {
		dates++
		if dates == 3 {
			cancel()
		}
	}
	// A polar sunrise on days that never have one searches a whole year.
	rule := mustRule(t, app.ScheduleEntry{At: "sunrise", Days: []string{"Mon"}})
	occ, note, err := r.forecastCtx(ctx, rule, localAt(7, 50, 0), 3)
	if !errors.Is(err, context.Canceled) || occ != nil || note != "" {
		t.Errorf("forecastCtx = %v %q %v, want context.Canceled", occ, note, err)
	}
	if dates != 3 {
		t.Errorf("resolved %d dates, want 3 (stop at the next date after the cancel)", dates)
	}
	// Uncancelled, the same forecast runs to its horizon.
	dates = 0
	r.trace = func(civilDate) { dates++ }
	if _, _, err := r.forecastCtx(context.Background(), rule, localAt(7, 50, 0), 3); err != nil || dates < 300 {
		t.Errorf("uncancelled: %v after %d dates", err, dates)
	}
}

// Draft sites share a bounded set of resolvers keyed by the normalised
// coordinates, so a repeated draft preview reuses its sun cache.
func TestSchedulePreview_DraftCacheSharedAndBounded(t *testing.T) {
	p, _ := previewBudgetProvider(t)
	entry := app.ScheduleEntry{At: "sunset"}
	draft := func(lat, lon float64) *app.Location { return &app.Location{Latitude: fptr(lat), Longitude: fptr(lon)} }

	if _, err := p.PreviewSchedule(context.Background(), entry, draft(40.4168, -3.7038)); err != nil {
		t.Fatal(err)
	}
	if len(p.previewDrafts) != 1 {
		t.Fatalf("%d draft resolvers, want 1", len(p.previewDrafts))
	}
	cache := p.previewDrafts[0].res.cache
	filled := cache.len()
	if filled == 0 {
		t.Fatal("the draft's sun cache is empty after a forecast")
	}
	if _, err := p.PreviewSchedule(context.Background(), entry, draft(40.4168, -3.7038)); err != nil {
		t.Fatal(err)
	}
	if len(p.previewDrafts) != 1 || p.previewDrafts[0].res.cache != cache {
		t.Errorf("the same draft got a new resolver")
	}
	// -0 is the same site as 0.
	p.PreviewSchedule(context.Background(), entry, draft(0, 0))
	p.PreviewSchedule(context.Background(), entry, &app.Location{Latitude: fptr(math.Copysign(0, -1)), Longitude: fptr(0)})
	if len(p.previewDrafts) != 2 {
		t.Errorf("%d draft resolvers after 0 and -0, want 2", len(p.previewDrafts))
	}
	// The active site is not duplicated as a draft.
	p.PreviewSchedule(context.Background(), entry, draft(52.2297, 21.0122))
	if len(p.previewDrafts) != 2 {
		t.Errorf("the active site was added as a draft")
	}
	for i := 0; i < 10; i++ {
		p.PreviewSchedule(context.Background(), entry, draft(float64(i), float64(i)))
	}
	if len(p.previewDrafts) != previewDraftCap {
		t.Errorf("%d draft resolvers, want the cap %d", len(p.previewDrafts), previewDraftCap)
	}
}

// The preview carries the controller's clock reading it was made from.
func TestSchedulePreview_CarriesControllerNow(t *testing.T) {
	p, clk := previewBudgetProvider(t)
	clk.set(localAt(9, 15, 30))
	got, err := p.PreviewSchedule(context.Background(), app.ScheduleEntry{At: "08:00"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Now.Equal(localAt(9, 15, 30)) || got.Now.Location() != time.Local {
		t.Errorf("Now = %v, want %v in the controller's zone", got.Now, localAt(9, 15, 30))
	}
}

// Review 2, finding 3: a request that is rejected (invalid input) or
// cancelled before it gets a slot never creates or evicts a draft
// resolver, and a clock time never allocates one: after warming one draft,
// four cancelled requests with other drafts leave it cached with its warm
// sun cache.
func TestSchedulePreview_RejectedRequestsKeepDraftCache(t *testing.T) {
	p, _ := previewBudgetProvider(t)
	draft := func(lat, lon float64) *app.Location { return &app.Location{Latitude: fptr(lat), Longitude: fptr(lon)} }
	polar := app.ScheduleEntry{At: "sunrise", Days: []string{"Mon"}}
	if _, err := p.PreviewSchedule(context.Background(), polar, draft(89, 0)); err != nil {
		t.Fatal(err)
	}
	if len(p.previewDrafts) != 1 {
		t.Fatalf("%d draft resolvers after warming, want 1", len(p.previewDrafts))
	}
	warm := p.previewDrafts[0].res.cache
	filled := warm.len()
	if filled == 0 {
		t.Fatal("the warmed draft's sun cache is empty")
	}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	for i := 0; i < previewDraftCap; i++ {
		if _, err := p.PreviewSchedule(cancelled, polar, draft(float64(10+i), 0)); !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled preview %d: %v, want context.Canceled", i, err)
		}
	}
	// Invalid entries, a missing coordinate and an out-of-range draft are
	// answered before any resolver is looked up.
	for _, c := range []struct {
		e app.ScheduleEntry
		d *app.Location
	}{
		{app.ScheduleEntry{At: "sunset+1constructor"}, draft(20, 0)},
		{app.ScheduleEntry{At: "sunset", Days: []string{}}, draft(21, 0)},
		{app.ScheduleEntry{At: "sunset"}, &app.Location{Latitude: fptr(22)}},
		{app.ScheduleEntry{At: "sunset"}, draft(91, 0)},
	} {
		if _, err := p.PreviewSchedule(context.Background(), c.e, c.d); err == nil {
			t.Errorf("preview %+v at %+v: no error", c.e, c.d)
		}
	}
	// A clock time with a draft uses the zone only.
	if _, err := p.PreviewSchedule(context.Background(), app.ScheduleEntry{At: "08:00"}, draft(23, 0)); err != nil {
		t.Fatal(err)
	}
	if len(p.previewDrafts) != 1 || p.previewDrafts[0].res.cache != warm || warm.len() < filled {
		t.Errorf("draft resolvers after rejected requests: %d (warm one kept: %v), want only the warm one",
			len(p.previewDrafts), len(p.previewDrafts) > 0 && p.previewDrafts[0].res.cache == warm)
	}
}
