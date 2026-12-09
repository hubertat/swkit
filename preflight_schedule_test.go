package swkit

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/app"
)

// scheduleExampleConfig is the plan's example config (section "Config") on
// the mock driver.
const scheduleExampleConfig = `{
  "FakeDriver": {},
  "Location": { "Latitude": 52.2297, "Longitude": 21.0122 },
  "Lights": [ { "Name": "Porch lamp", "DigitalOutName": "mock_driver|d_out|1" } ],
  "Scenes": [
    {
      "Name": "Porch",
      "Devices": ["Porch lamp"],
      "States": [
        { "Name": "Off", "Actions": ["off:Porch lamp"],
          "Schedules": [ { "At": "23:30" }, { "At": "sunrise+15m" } ] },
        { "Name": "On", "Actions": ["on:Porch lamp"],
          "Schedules": [
            { "At": "sunset-30m", "OnlyFromOff": true },
            { "At": "06:00", "Days": ["Mon", "Tue", "Wed", "Thu", "Fri"] },
            { "At": "16:00", "Date": "12-24" }
          ] }
      ]
    }
  ]
}`

func parseScheduleExample(t *testing.T) *SwKit {
	t.Helper()
	sw := &SwKit{}
	if err := json.Unmarshal([]byte(scheduleExampleConfig), sw); err != nil {
		t.Fatal(err)
	}
	return sw
}

// AC1: the example config passes Preflight and Setup; Latitude 0 /
// Longitude 0 and OnlyFromOff on state 0 are valid.
func TestScheduleAC1_ExampleConfigPassesPreflightAndSetup(t *testing.T) {
	sw := parseScheduleExample(t)
	if err := sw.Preflight(); err != nil {
		t.Fatalf("Preflight: %v", err)
	}
	if err := sw.Setup(context.Background(), log.New(nil)); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	defer sw.Close()

	sw = parseScheduleExample(t)
	sw.Location = &app.Location{Latitude: fptr(0), Longitude: fptr(0)}
	sw.Scenes[0].States[0].Schedules[0].OnlyFromOff = true
	if err := sw.Preflight(); err != nil {
		t.Fatalf("Preflight with 0,0 and OnlyFromOff on state 0: %v", err)
	}
	cfg := NewConfigProvider(sw, filepath.Join(t.TempDir(), "c.json")).GetEditableConfig()
	if errs := app.ValidateEditableConfig(cfg, scheduleEditorState()); len(errs) > 0 {
		t.Fatalf("editor validation: %v", errs)
	}
}

func scheduleEditorState() app.AppState {
	return app.AppState{Drivers: []app.DriverState{{Name: "mock_driver", Ready: true}}}
}

// AC1: every malformed case fails Preflight and editor validation with a
// message naming scene, state and entry, or the Location field.
func TestScheduleAC1_MalformedRejectedByPreflightAndEditor(t *testing.T) {
	entryLabel := func(at string) string { return `scene "Porch" state "On" schedule #1 (` + `"` + at + `")` }
	for _, tc := range []struct {
		name   string
		mutate func(sw *SwKit)
		want   []string
	}{
		{"bad At 25:00", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[0].At = "25:00" }, []string{entryLabel("25:00"), "invalid time"}},
		{"bad At sunset+", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[0].At = "sunset+" }, []string{entryLabel("sunset+"), "expected a duration"}},
		{"offset over 12 h", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[0].At = "sunset-12h1m" }, []string{entryLabel("sunset-12h1m"), "exceeds the maximum"}},
		{"offset not whole minutes", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[0].At = "sunset+1m30s" }, []string{entryLabel("sunset+1m30s"), "whole number of minutes"}},
		{"unknown weekday", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[0].Days = []string{"Mon", "Xyz"} }, []string{entryLabel("sunset-30m"), `unknown weekday "Xyz"`}},
		{"empty Days", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[0].Days = []string{} }, []string{entryLabel("sunset-30m"), "Days is empty"}},
		{"Days with Date", func(sw *SwKit) {
			e := &sw.Scenes[0].States[1].Schedules[0]
			e.Days, e.Date = []string{"Mon"}, "12-24"
		}, []string{entryLabel("sunset-30m"), "Days and Date cannot be used together"}},
		{"bad Date", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[0].Date = "2026-02-30" }, []string{entryLabel("sunset-30m"), "invalid Date"}},
		{"sun entry without Location", func(sw *SwKit) { sw.Location = nil }, []string{entryLabel("sunset-30m"), "needs the controller's Location"}},
		{"one coordinate missing", func(sw *SwKit) { sw.Location.Longitude = nil }, []string{"Location.Longitude is missing"}},
		{"latitude out of range", func(sw *SwKit) { *sw.Location.Latitude = 90.5 }, []string{"Location.Latitude 90.5 out of range"}},
		{"longitude out of range", func(sw *SwKit) { *sw.Location.Longitude = -181 }, []string{"Location.Longitude -181 out of range"}},
		{"duplicate entry", func(sw *SwKit) {
			sw.Scenes[0].States[1].Schedules[1] = app.ScheduleEntry{At: "sunset-30m"}
		}, []string{`scene "Porch" state "On" schedule #2 ("sunset-30m")`, "same time and days as schedule #1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := parseScheduleExample(t)
			tc.mutate(sw)
			err := sw.Preflight()
			if err == nil {
				t.Fatal("Preflight accepted the config")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("Preflight error %q does not contain %q", err, w)
				}
			}
			if err := sw.Setup(context.Background(), log.New(nil)); err == nil {
				sw.Close()
				t.Error("Setup accepted the config")
			}

			sw = parseScheduleExample(t)
			tc.mutate(sw)
			cfg := NewConfigProvider(sw, filepath.Join(t.TempDir(), "c.json")).GetEditableConfig()
			app.NormalizeEditableConfig(&cfg)
			errs := strings.Join(app.ValidateEditableConfig(cfg, scheduleEditorState()), "\n")
			for _, w := range tc.want {
				if !strings.Contains(errs, w) {
					t.Errorf("editor errors %q do not contain %q", errs, w)
				}
			}
		})
	}
}
