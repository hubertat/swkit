package swkit

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hubertat/swkit/app"
)

// CHG-002 step 8: the schedule fields of the state snapshot and the
// schedule preview, through the real provider on set-up generations (fake
// scheduler clock, zone time.Local as in production). Names carry the AC.

const noScheduleConfig = `{
  "Name": "t",
  "FakeDriver": {},
  "Lights": [ { "Name": "Porch lamp", "DigitalOutName": "mock_driver|d_out|1" } ],
  "Scenes": [ { "Name": "Porch", "Devices": ["Porch lamp"], "States": [
    { "Name": "Off", "Actions": ["off:Porch lamp"] },
    { "Name": "On", "Actions": ["on:Porch lamp"] }
  ] } ]
}`

// generationConfig is the wiring config with a name, a location and the
// On state's At.
func generationConfig(name, location, at string) string {
	return strings.NewReplacer(`"Name": "t",`, `"Name": "`+name+`",`+location, `"08:00"`, `"`+at+`"`).Replace(wiringScheduleConfig)
}

func devState(t *testing.T, st app.AppState, name string) app.DeviceState {
	t.Helper()
	for _, d := range st.Devices {
		if d.Name == name {
			return d
		}
	}
	t.Fatalf("no device %q in %+v", name, st.Devices)
	return app.DeviceState{}
}

// AC12 (state): the daemon reports the runtime next attempt in the
// controller's zone, "not running" before the start and after the stop;
// the standalone program reports a forecast with "not running in this
// program"; a config without schedules reports nothing.
func TestScheduleAC12_StateNextAttemptStatusAndForecast(t *testing.T) {
	clk := &schedClock{}
	clk.set(localAt(7, 50, 0))
	sw := wiringGeneration(t, clk, &logCapture{}, true, ScheduleHandover{})
	p := NewStateProvider(sw)

	st := p.GetState()
	if st.ScheduleStatus != ScheduleStatusNotRunning || st.ScheduleForecastOnly {
		t.Errorf("before start: status %q forecast-only %v", st.ScheduleStatus, st.ScheduleForecastOnly)
	}
	if d := devState(t, st, "Porch"); !d.SceneNextScheduleAt.IsZero() {
		t.Errorf("before start: next attempt %v", d.SceneNextScheduleAt)
	}

	sw.StartScheduler(context.Background())
	st = p.GetState()
	d := devState(t, st, "Porch")
	if st.ScheduleStatus != "" || !d.SceneNextScheduleAt.Equal(localAt(8, 0, 0)) || d.SceneNextScheduleIndex != 1 {
		t.Errorf("running: status %q next %v index %d", st.ScheduleStatus, d.SceneNextScheduleAt, d.SceneNextScheduleIndex)
	}
	if d.SceneNextScheduleAt.Location() != time.Local {
		t.Errorf("next attempt not in the controller's zone: %v", d.SceneNextScheduleAt.Location())
	}
	if d.ScheduleNextStateName() != "On" {
		t.Errorf("state name %q", d.ScheduleNextStateName())
	}
	if lamp := devState(t, st, "Porch lamp"); !lamp.SceneNextScheduleAt.IsZero() {
		t.Error("a light reports a next scheduled attempt")
	}

	sw.StopScheduler()
	st = p.GetState()
	if st.ScheduleStatus != ScheduleStatusNotRunning || !devState(t, st, "Porch").SceneNextScheduleAt.IsZero() {
		t.Errorf("after stop: status %q next %v", st.ScheduleStatus, devState(t, st, "Porch").SceneNextScheduleAt)
	}

	standalone := wiringGeneration(t, clk, &logCapture{}, false, ScheduleHandover{})
	standalone.StartScheduler(context.Background())
	st = NewStateProvider(standalone).GetState()
	d = devState(t, st, "Porch")
	if !st.ScheduleForecastOnly || st.ScheduleStatus != ScheduleStatusNotInThisProgram || !d.SceneNextScheduleAt.Equal(localAt(8, 0, 0)) {
		t.Errorf("standalone: forecast-only %v status %q forecast %v", st.ScheduleForecastOnly, st.ScheduleStatus, d.SceneNextScheduleAt)
	}

	none := setupScheduleGeneration(t, noScheduleConfig, clk, &logCapture{}, true, ScheduleHandover{})
	none.StartScheduler(context.Background())
	st = NewStateProvider(none).GetState()
	if st.ScheduleStatus != "" || !devState(t, st, "Porch").SceneNextScheduleAt.IsZero() {
		t.Errorf("no schedules: status %q next %v", st.ScheduleStatus, devState(t, st, "Porch").SceneNextScheduleAt)
	}
}

// AC11 (state): with the clock before 2026-01-01 there is no next attempt
// and the status reads "waiting for clock"; the same when the clock steps
// below the threshold while running (seen by the loop, and seen only by the
// read).
func TestScheduleAC11_StateWaitingForClock(t *testing.T) {
	check := func(p *SwKitProvider, what string) {
		t.Helper()
		st := p.GetState()
		if st.ScheduleStatus != ScheduleStatusWaitingForClock || !devState(t, st, "Porch").SceneNextScheduleAt.IsZero() {
			t.Errorf("%s: status %q next %v", what, st.ScheduleStatus, devState(t, st, "Porch").SceneNextScheduleAt)
		}
	}
	clk := &schedClock{}
	clk.set(time.Date(2025, 6, 1, 7, 50, 0, 0, time.Local))
	sw := wiringGeneration(t, clk, &logCapture{}, true, ScheduleHandover{})
	sw.StartScheduler(context.Background())
	check(NewStateProvider(sw), "implausible at start")

	clk2 := &schedClock{}
	clk2.set(localAt(7, 50, 0))
	sw2 := wiringGeneration(t, clk2, &logCapture{}, true, ScheduleHandover{})
	sw2.StartScheduler(context.Background())
	p := NewStateProvider(sw2)
	if devState(t, p.GetState(), "Porch").SceneNextScheduleAt.IsZero() {
		t.Fatal("no next attempt with a plausible clock")
	}
	clk2.set(time.Date(2025, 6, 1, 7, 51, 0, 0, time.Local))
	check(p, "implausible, seen only by the read")
	sw2.scheduler.tick()
	check(p, "implausible, seen by the loop")
	clk2.set(localAt(7, 52, 0))
	check(p, "recorded waiting, clock plausible again before the loop's sample")
	if sw2.scheduler.handedForTest() != 0 || sw2.scenes[0].CurrentState() != 0 {
		t.Error("something was attempted while waiting for the clock")
	}
}

// AC12: a state read and a preview during a reload each see one runtime
// generation. Each is held right after resolving the SwKit while the reload
// stops generation A and swaps the provider to B; the result is A's
// throughout (A's name, A's stopped status and no next attempt, A's
// location), never a mix.
func TestScheduleAC12_StateReadAndPreviewSeeOneGeneration(t *testing.T) {
	clk := &schedClock{}
	clk.set(localAt(7, 50, 0))
	locA := `"Location": {"Latitude": 52.2297, "Longitude": 21.0122},`
	locB := `"Location": {"Latitude": 40.4168, "Longitude": -3.7038},`
	sunset := app.ScheduleEntry{At: "sunset"}

	for _, kind := range []string{"state", "preview"} {
		genA := setupScheduleGeneration(t, generationConfig("A", locA, "08:00"), clk, &logCapture{}, true, ScheduleHandover{})
		genA.StartScheduler(context.Background())
		p := NewStateProvider(genA)
		entered, release := make(chan struct{}), make(chan struct{})
		var once sync.Once
		p.hookResolved = func() {
			once.Do(func() {
				close(entered)
				<-release
			})
		}
		type result struct {
			st  app.AppState
			pre app.SchedulePreview
			err error
		}
		done := make(chan result, 1)
		go func() {
			var r result
			if kind == "state" {
				r.st = p.GetState()
			} else {
				r.pre, r.err = p.PreviewSchedule(context.Background(), sunset, nil)
			}
			done <- r
		}()
		recv(t, "the read to resolve its generation", entered)

		// The reload, in the daemon's order.
		h := genA.StopScheduler()
		genB := setupScheduleGeneration(t, generationConfig("B", locB, "09:00"), clk, &logCapture{}, true, h)
		p.Reload(genB)
		genB.StartScheduler(context.Background())
		close(release)
		r := recv(t, "the read", done)

		if kind == "state" {
			if r.st.Name != "A" || r.st.ScheduleStatus != ScheduleStatusNotRunning || !devState(t, r.st, "Porch").SceneNextScheduleAt.IsZero() {
				t.Errorf("state read mixed generations: name %q status %q next %v", r.st.Name, r.st.ScheduleStatus, devState(t, r.st, "Porch").SceneNextScheduleAt)
			}
			after := p.GetState()
			if after.Name != "B" || after.ScheduleStatus != "" || !devState(t, after, "Porch").SceneNextScheduleAt.Equal(localAt(9, 0, 0)) {
				t.Errorf("read after the reload: name %q status %q next %v", after.Name, after.ScheduleStatus, devState(t, after, "Porch").SceneNextScheduleAt)
			}
			continue
		}
		rule := mustRule(t, sunset)
		wantA, _ := scheduleForecast(time.Local, genA.Location, rule, localAt(7, 50, 0), 3)
		wantB, _ := scheduleForecast(time.Local, genB.Location, rule, localAt(7, 50, 0), 3)
		if r.err != nil || !reflect.DeepEqual(r.pre.Occurrences, wantA) {
			t.Errorf("preview during the reload = %v %v, want generation A's %v", r.pre.Occurrences, r.err, wantA)
		}
		if after, _ := p.PreviewSchedule(context.Background(), sunset, nil); !reflect.DeepEqual(after.Occurrences, wantB) {
			t.Errorf("preview after the reload = %v, want generation B's %v", after.Occurrences, wantB)
		}
	}
}

// AC12 (preview): without lat/lon the active runtime location (the copy the
// generation was set up with, not the config saved since), with them the
// draft; times in the controller's zone; the notes; an OnlyFromOff entry is
// still forecast; invalid input is an error with the validator's message.
func TestScheduleAC12_PreviewDraftActiveNotesAndErrors(t *testing.T) {
	clk := &schedClock{}
	clk.set(localAt(7, 50, 0))
	now := localAt(7, 50, 0)
	cfg := generationConfig("A", `"Location": {"Latitude": 52.2297, "Longitude": 21.0122},`, "08:00")
	sw := setupScheduleGeneration(t, cfg, clk, &logCapture{}, true, ScheduleHandover{})
	sw.StartScheduler(context.Background())
	active := &app.Location{Latitude: fptr(52.2297), Longitude: fptr(21.0122)}
	// A saved but not yet reloaded config does not change the active
	// location.
	sw.Location = &app.Location{Latitude: fptr(10), Longitude: fptr(10)}
	p := NewStateProvider(sw)

	sunset := app.ScheduleEntry{At: "sunset-30m"}
	got, err := p.PreviewSchedule(context.Background(), sunset, nil)
	want, _ := scheduleForecast(time.Local, active, mustRule(t, sunset), now, 3)
	if err != nil || len(got.Occurrences) != 3 || !reflect.DeepEqual(got.Occurrences, want) {
		t.Fatalf("active location: %v %v, want %v", got.Occurrences, err, want)
	}
	for _, o := range got.Occurrences {
		if o.Location() != time.Local {
			t.Errorf("occurrence %v not in the controller's zone", o)
		}
	}
	if zone, _ := now.Zone(); got.Zone != zone {
		t.Errorf("zone %q, want %q", got.Zone, zone)
	}

	madrid := &app.Location{Latitude: fptr(40.4168), Longitude: fptr(-3.7038)}
	got, _ = p.PreviewSchedule(context.Background(), sunset, madrid)
	want, _ = scheduleForecast(time.Local, madrid, mustRule(t, sunset), now, 3)
	if !reflect.DeepEqual(got.Occurrences, want) {
		t.Errorf("draft location: %v, want %v", got.Occurrences, want)
	}

	tromso := &app.Location{Latitude: fptr(69.6492), Longitude: fptr(18.9553)}
	pole := &app.Location{Latitude: fptr(90), Longitude: fptr(0)}
	everySunrise, _ := scheduleForecast(time.Local, pole, mustRule(t, app.ScheduleEntry{At: "sunrise"}), now, 5)
	used := map[time.Weekday]bool{}
	for _, a := range everySunrise {
		used[a.Weekday()] = true
	}
	var noSunriseDays []string
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		if !used[wd] {
			noSunriseDays = append(noSunriseDays, app.WeekdayCode(wd))
		}
	}
	for _, tc := range []struct {
		name  string
		entry app.ScheduleEntry
		draft *app.Location
		first time.Time
		note  string
	}{
		{"expired one-time", app.ScheduleEntry{At: "16:00", Date: "2026-11-29"}, nil, time.Time{}, "expired"},
		{"one-time sun entry without the event", app.ScheduleEntry{At: "sunrise", Date: "2026-12-21"}, tromso, time.Time{}, "no event on that date"},
		{"one-time beyond 366 days", app.ScheduleEntry{At: "08:00", Date: "2028-01-15"}, nil, time.Date(2028, 1, 15, 8, 0, 0, 0, time.Local), ""},
		{"02-29 next leap day", app.ScheduleEntry{At: "08:00", Date: "02-29"}, nil, time.Date(2028, 2, 29, 8, 0, 0, 0, time.Local), ""},
		{"polar, none in 366 days", app.ScheduleEntry{At: "sunrise", Days: noSunriseDays}, pole, time.Time{}, "none in the next 366 days"},
		{"polar yearly, none in 8 years", app.ScheduleEntry{At: "sunset", Date: "06-21"}, pole, time.Time{}, "none in the next 8 years"},
		{"OnlyFromOff still forecast", app.ScheduleEntry{At: "08:00", OnlyFromOff: true}, nil, localAt(8, 0, 0), ""},
	} {
		got, err := p.PreviewSchedule(context.Background(), tc.entry, tc.draft)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got.Note != tc.note {
			t.Errorf("%s: note %q, want %q", tc.name, got.Note, tc.note)
		}
		if tc.first.IsZero() {
			if len(got.Occurrences) != 0 {
				t.Errorf("%s: occurrences %v, want none", tc.name, got.Occurrences)
			}
		} else if len(got.Occurrences) == 0 || !got.Occurrences[0].Equal(tc.first) {
			t.Errorf("%s: occurrences %v, want first %v", tc.name, got.Occurrences, tc.first)
		}
	}

	noLoc := wiringGeneration(t, clk, &logCapture{}, true, ScheduleHandover{})
	pNoLoc := NewStateProvider(noLoc)
	for _, tc := range []struct {
		p     *SwKitProvider
		entry app.ScheduleEntry
		draft *app.Location
		want  string
	}{
		{p, app.ScheduleEntry{At: "25:00"}, nil, `invalid time "25:00"`},
		{p, app.ScheduleEntry{At: "06:00", Days: []string{}}, nil, "Days is empty"},
		{p, app.ScheduleEntry{At: "06:00", Days: []string{"Mon"}, Date: "12-24"}, nil, "Days and Date cannot be used together"},
		{p, app.ScheduleEntry{At: "sunset"}, &app.Location{Latitude: fptr(91), Longitude: fptr(0)}, "Location.Latitude 91 out of range"},
		{pNoLoc, app.ScheduleEntry{At: "sunset"}, nil, "needs the controller's Location"},
	} {
		if _, err := tc.p.PreviewSchedule(context.Background(), tc.entry, tc.draft); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: error %v, want %q", tc.entry, err, tc.want)
		}
	}
	// A clock rule needs no location.
	if got, err := pNoLoc.PreviewSchedule(context.Background(), app.ScheduleEntry{At: "08:00"}, nil); err != nil || len(got.Occurrences) != 3 {
		t.Errorf("clock rule without a location: %v %v", got.Occurrences, err)
	}
}
