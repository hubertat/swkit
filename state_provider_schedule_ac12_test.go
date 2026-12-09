package swkit

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/app"
	"github.com/hubertat/swkit/server"
)

// AC12 through the provider (review AC table): an occurrence queued behind
// a blocked activation is the next attempt read by GetState while it is
// still eligible; read again after a rewind, after its grace and with an
// implausible clock, the worker still blocked, it is no longer reported.
func TestScheduleAC12_GetStateQueuedBehindBlockedWorker(t *testing.T) {
	clk := &schedClock{}
	clk.set(localAt(7, 59, 0))
	cfg := strings.Replace(wiringScheduleConfig, `[ { "At": "08:00" } ]`, `[ { "At": "08:00" }, { "At": "08:01" } ]`, 1)
	sw := setupScheduleGeneration(t, cfg, clk, &logCapture{}, true, ScheduleHandover{})
	taken := make(chan struct{}, 4)
	release := make(chan struct{})
	// The worker selects 08:00 and then blocks (as in a device call), so
	// 08:01 waits in the queue behind it.
	sw.scheduler.hookBeforeLog = func(_ *scheduleItem, kind string) {
		if kind == outcomeSelected {
			taken <- struct{}{}
			<-release
		}
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	sw.StartScheduler(context.Background())
	// The loop's first wake samples the clock once; its timers never fire
	// here. Wait for it, so it cannot sample the clock values set below.
	waitUntil(t, "the loop's first wake", func() bool { return clk.samples() >= 2 })
	p := NewStateProvider(sw)

	clk.set(localAt(8, 1, 0))
	sw.scheduler.tick() // queues 08:00 and 08:01
	<-taken             // 08:00 selected, the worker blocked
	tomorrow := time.Date(2026, 12, 1, 8, 0, 0, 0, time.Local)
	read := func(at time.Time) (time.Time, string) {
		clk.set(at)
		st := p.GetState()
		return devState(t, st, "Porch").SceneNextScheduleAt, st.ScheduleStatus
	}

	if next, status := read(localAt(8, 1, 30)); !next.Equal(localAt(8, 1, 0)) || status != "" {
		t.Errorf("eligible: next %v status %q, want the queued 08:01", next, status)
	}
	if next, status := read(localAt(8, 0, 30)); next.Equal(localAt(8, 1, 0)) || status != ScheduleStatusClockWentBack {
		t.Errorf("after a rewind: next %v status %q, want not the queued 08:01, clock went back", next, status)
	}
	if next, status := read(localAt(8, 6, 30)); !next.Equal(tomorrow) || status != "" {
		t.Errorf("after its grace: next %v status %q, want tomorrow 08:00", next, status)
	}
	if next, status := read(time.Date(2025, 6, 1, 8, 0, 0, 0, time.Local)); !next.IsZero() || status != ScheduleStatusWaitingForClock {
		t.Errorf("implausible clock: next %v status %q, want none, waiting for clock", next, status)
	}
	// Reads changed nothing: back at 08:01:30 the queued occurrence is
	// still the next attempt.
	if next, _ := read(localAt(8, 1, 30)); !next.Equal(localAt(8, 1, 0)) {
		t.Errorf("reads changed the scheduler: next %v", next)
	}
}

// AC12 through the provider: a one-time sun entry whose offset moves it
// across midnight, in either direction, expires by its fire instant, not by
// its date. The scheduler's resolver is pinned to Europe/Warsaw (where the
// site is), so both directions run whatever the host's zone (review 2,
// finding 8: with TZ=Pacific/Honolulu the forward case did not cross
// midnight and the test skipped).
func TestScheduleAC12_PreviewShiftedOneTimeExpiry(t *testing.T) {
	waw := mustZone(t, "Europe/Warsaw")
	clk := &schedClock{}
	clk.set(time.Date(2026, 11, 1, 12, 0, 0, 0, waw))
	cfg := generationConfig("A", `"Location": {"Latitude": 52.2297, "Longitude": 21.0122},`, "08:00")
	sw := setupScheduleGeneration(t, cfg, clk, &logCapture{}, true, ScheduleHandover{})
	// Not started: nothing reads the resolver yet.
	sw.scheduler.res = newScheduleResolver(waw, sw.Location.Clone())
	p := NewStateProvider(sw)
	anchor := time.Date(2026, 11, 30, 0, 0, 0, 0, waw)
	for _, tc := range []struct {
		at      string
		forward bool // fires on the date after the anchor, else before
	}{{"sunset+12h", true}, {"sunrise-12h", false}} {
		t.Run(tc.at, func(t *testing.T) {
			entry := app.ScheduleEntry{At: tc.at, Date: "2026-11-30"}
			clk.set(time.Date(2026, 11, 1, 12, 0, 0, 0, waw))
			got, err := p.PreviewSchedule(context.Background(), entry, nil)
			if err != nil || len(got.Occurrences) != 1 {
				t.Fatalf("%v %v", got, err)
			}
			fire := got.Occurrences[0]
			if fire.Location().String() != "Europe/Warsaw" {
				t.Fatalf("occurrence %v is not in the pinned zone", fire)
			}
			y, m, d := fire.Date()
			crossed := time.Date(y, m, d, 0, 0, 0, 0, waw)
			if tc.forward && !crossed.After(anchor) || !tc.forward && !crossed.Before(anchor) {
				t.Fatalf("test premise: %s on 30 Nov fires %v, which does not cross midnight in Europe/Warsaw", tc.at, fire)
			}
			clk.set(fire.Add(-time.Minute))
			if got, _ := p.PreviewSchedule(context.Background(), entry, nil); len(got.Occurrences) != 1 || !got.Occurrences[0].Equal(fire) || got.Note != "" {
				t.Errorf("a minute before %v: %v %q, want it still upcoming", fire, got.Occurrences, got.Note)
			}
			clk.set(fire.Add(time.Minute))
			if got, _ := p.PreviewSchedule(context.Background(), entry, nil); len(got.Occurrences) != 0 || got.Note != "expired" {
				t.Errorf("a minute after %v: %v %q, want expired", fire, got.Occurrences, got.Note)
			}
		})
	}
}

// AC12: the preview handler with the real provider, end to end: the
// active location, the controller's now and zone, a draft, and a 400.
func TestScheduleAC12_PreviewHandlerWithRealProvider(t *testing.T) {
	clk := &schedClock{}
	clk.set(localAt(7, 50, 0))
	cfg := generationConfig("A", `"Location": {"Latitude": 52.2297, "Longitude": 21.0122},`, "08:00")
	sw := setupScheduleGeneration(t, cfg, clk, &logCapture{}, true, ScheduleHandover{})
	p := NewStateProvider(sw)
	ws, err := server.NewWebServerWithConfig(p, 0, log.New(nil), server.WebServerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	get := func(q string) (int, map[string]any) {
		w := httptest.NewRecorder()
		ws.Mux().ServeHTTP(w, httptest.NewRequest("GET", "/api/schedule/preview?"+q, nil))
		var body map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("%s: %q: %v", q, w.Body.String(), err)
		}
		return w.Code, body
	}
	code, body := get("at=sunset-30m")
	want, _ := p.PreviewSchedule(context.Background(), app.ScheduleEntry{At: "sunset-30m"}, nil)
	occ, _ := body["occurrences"].([]any)
	if code != 200 || len(occ) != 3 || occ[0] != want.Occurrences[0].Format(time.RFC3339) {
		t.Errorf("active location: %d %v, want %v", code, body, want.Occurrences)
	}
	if body["now"] != localAt(7, 50, 0).Format(time.RFC3339) || body["zone"] != want.Zone {
		t.Errorf("now %v zone %v, want the controller's", body["now"], body["zone"])
	}
	code, body = get("at=sunset-30m&lat=40.4168&lon=-3.7038")
	madrid, _ := p.PreviewSchedule(context.Background(), app.ScheduleEntry{At: "sunset-30m"}, &app.Location{Latitude: fptr(40.4168), Longitude: fptr(-3.7038)})
	if occ, _ := body["occurrences"].([]any); code != 200 || len(occ) != 3 || occ[0] != madrid.Occurrences[0].Format(time.RFC3339) || madrid.Occurrences[0].Equal(want.Occurrences[0]) {
		t.Errorf("draft: %d %v, want %v", code, body, madrid.Occurrences)
	}
	if code, body = get("at=25:00"); code != 400 || !strings.Contains(body["error"].(string), `invalid time "25:00"`) {
		t.Errorf("invalid: %d %v", code, body)
	}
	if code, _ = get("at=08:00&date=%zz"); code != 400 {
		t.Errorf("malformed query: %d, want 400", code)
	}
}
