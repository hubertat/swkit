package swkit

import (
	"reflect"
	"testing"

	"github.com/hubertat/swkit/app"
)

// CHG-002 (agent tools, AC13): the state lists each scene's schedule entries
// per state from the running generation's rules, in canonical form, in the
// daemon and in the standalone program; nil for a scene without any.
func TestSceneSchedulesInState(t *testing.T) {
	const config = `{
  "Name": "t",
  "FakeDriver": {},
  "Location": { "Latitude": 52.2297, "Longitude": 21.0122 },
  "Lights": [ { "Name": "Porch lamp", "DigitalOutName": "mock_driver|d_out|1" } ],
  "Scenes": [
    { "Name": "Porch", "Devices": ["Porch lamp"], "States": [
      { "Name": "Off", "Actions": ["off:Porch lamp"], "Schedules": [ { "At": "23:30" } ] },
      { "Name": "Mid", "Actions": ["on:Porch lamp"] },
      { "Name": "On", "Actions": ["on:Porch lamp"], "Schedules": [
        { "At": "SUNSET-90m", "OnlyFromOff": true },
        { "At": "06:00", "Days": ["fri", "Mon"] },
        { "At": "16:00", "Date": "12-24" } ] }
    ] },
    { "Name": "Plain", "Devices": ["Porch lamp"], "States": [
      { "Name": "Off", "Actions": ["off:Porch lamp"] }, { "Name": "On", "Actions": ["on:Porch lamp"] } ] }
  ]
}`
	want := [][]app.ScheduleEntry{
		{{At: "23:30"}},
		nil,
		{{At: "sunset-1h30m", OnlyFromOff: true}, {At: "06:00", Days: []string{"Mon", "Fri"}}, {At: "16:00", Date: "12-24"}},
	}
	for _, enabled := range []bool{true, false} {
		clk := &schedClock{}
		clk.set(localAt(7, 50, 0))
		sw := setupScheduleGeneration(t, config, clk, &logCapture{}, enabled, ScheduleHandover{})
		st := NewStateProvider(sw).GetState()
		if got := devState(t, st, "Porch").SceneSchedules; !reflect.DeepEqual(got, want) {
			t.Errorf("daemon %v: Porch schedules %+v, want %+v", enabled, got, want)
		}
		if got := devState(t, st, "Plain").SceneSchedules; got != nil {
			t.Errorf("daemon %v: Plain schedules %+v, want nil", enabled, got)
		}
	}
}
