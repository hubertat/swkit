package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/hubertat/swkit/app"
)

// scheduleMockController has a scene with schedules and a next change, a
// scene without, and a light.
func scheduleMockController(forecastOnly bool, status string) (*mockController, time.Time) {
	ctrl := newMockController()
	next := time.Now().Add(3 * time.Hour).Truncate(time.Minute)
	ctrl.state.ScheduleForecastOnly = forecastOnly
	ctrl.state.ScheduleStatus = status
	ctrl.state.Devices = []app.DeviceState{
		{Name: "Porch", Type: app.DeviceTypeScene, IsHealthy: true, SceneStateNames: []string{"Off", "Evening"},
			SceneSchedules: [][]app.ScheduleEntry{
				{{At: "23:30"}},
				{{At: "sunset-30m", OnlyFromOff: true}, {At: "06:00", Days: []string{"Mon", "Fri"}}, {At: "16:00", Date: "12-24"}},
			},
			SceneNextScheduleAt: next, SceneNextScheduleIndex: 1},
		{Name: "Movie", Type: app.DeviceTypeScene, IsHealthy: true, SceneStateNames: []string{"Off", "On"}},
		{Name: "Hall", Type: app.DeviceTypeLight, IsHealthy: true},
	}
	return ctrl, next
}

func runToolJSON(t *testing.T, registry *ToolRegistry, tool, input string, out any) {
	t.Helper()
	tl, ok := registry.Get(tool)
	if !ok {
		t.Fatalf("no tool %s", tool)
	}
	res, err := tl.Execute(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(res), out); err != nil {
		t.Fatalf("%s: %v\n%s", tool, err, res)
	}
}

// AC13 (agent tools): list_devices and get_device_state report each scene's
// schedules with their state names and its next scheduled change; nothing
// for a scene without schedules or another device; a forecast is flagged in
// a program that does not run schedules, and the status is passed on.
func TestAgentToolsReportSceneSchedules(t *testing.T) {
	for _, tc := range []struct {
		forecastOnly bool
		status       string
	}{{false, ""}, {false, "waiting: clock went back"}, {true, "not running in this program"}} {
		ctrl, next := scheduleMockController(tc.forecastOnly, tc.status)
		registry := NewToolRegistry()
		registerInfoTools(registry, ctrl)
		registerDeviceTools(registry, ctrl)

		var list []map[string]any
		runToolJSON(t, registry, "list_devices", `{}`, &list)
		byName := map[string]map[string]any{}
		for _, d := range list {
			byName[d["name"].(string)] = d
		}
		get := func(name string) map[string]any {
			var m map[string]any
			runToolJSON(t, registry, "get_device_state", `{"name": "`+name+`"}`, &m)
			return m
		}

		for tool, m := range map[string]map[string]any{"list_devices": byName["Porch"], "get_device_state": get("Porch")} {
			const wantSched = `[{"state":"Off","at":"23:30"},{"state":"Evening","at":"sunset-30m","only_from_off":true},{"state":"Evening","at":"06:00","days":["Mon","Fri"]},{"state":"Evening","at":"16:00","date":"12-24"}]`
			var want any
			_ = json.Unmarshal([]byte(wantSched), &want)
			if !reflect.DeepEqual(m["schedules"], want) {
				t.Errorf("%s: schedules %v, want %s", tool, m["schedules"], wantSched)
			}
			if m["schedule_next_at"] != next.Format(time.RFC3339) || m["schedule_next_state"] != "Evening" {
				t.Errorf("%s: next %v %v", tool, m["schedule_next_at"], m["schedule_next_state"])
			}
			if ms, _ := m["schedule_next_in_ms"].(float64); ms <= 2*3600*1000 || ms > 3*3600*1000 {
				t.Errorf("%s: schedule_next_in_ms %v", tool, m["schedule_next_in_ms"])
			}
			if _, has := m["schedule_next_is_forecast"]; has != tc.forecastOnly {
				t.Errorf("%s: schedule_next_is_forecast present %v, want %v", tool, has, tc.forecastOnly)
			}
			if got, _ := m["schedule_status"].(string); got != tc.status {
				t.Errorf("%s: schedule_status %q, want %q", tool, got, tc.status)
			}
		}
		for _, name := range []string{"Movie", "Hall"} {
			for tool, m := range map[string]map[string]any{"list_devices": byName[name], "get_device_state": get(name)} {
				for _, k := range []string{"schedules", "schedule_next_at", "schedule_next_in_ms", "schedule_next_state", "schedule_next_is_forecast", "schedule_status"} {
					if _, ok := m[k]; ok {
						t.Errorf("%s %s: unexpected %s", tool, name, k)
					}
				}
			}
		}
	}
}

// Review finding 13: an unnamed scheduled state is reported as "State <n>"
// in the schedules and as the next attempt's target.
func TestAgentToolsUnnamedScheduledState(t *testing.T) {
	ctrl := newMockController()
	next := time.Now().Add(time.Hour).Truncate(time.Minute)
	ctrl.state.Devices = []app.DeviceState{
		{Name: "Porch", Type: app.DeviceTypeScene, IsHealthy: true, SceneStateNames: []string{"Off", ""},
			SceneSchedules:      [][]app.ScheduleEntry{nil, {{At: "18:00"}}},
			SceneNextScheduleAt: next, SceneNextScheduleIndex: 1},
	}
	registry := NewToolRegistry()
	registerInfoTools(registry, ctrl)
	registerDeviceTools(registry, ctrl)
	var m map[string]any
	runToolJSON(t, registry, "get_device_state", `{"name": "Porch"}`, &m)
	sched, _ := m["schedules"].([]any)
	if len(sched) != 1 || sched[0].(map[string]any)["state"] != "State 2" {
		t.Errorf("schedules %v, want state \"State 2\"", m["schedules"])
	}
	if m["schedule_next_state"] != "State 2" {
		t.Errorf("schedule_next_state %v, want \"State 2\"", m["schedule_next_state"])
	}
}
