package tui

import (
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hubertat/swkit/app"
)

// CHG-002, TUI: schedules are shown read-only, the next scheduled change is
// the runtime next attempt in the daemon and a labelled forecast in the
// standalone TUI, and a TUI save keeps Schedules and Location.

func scheduleSceneState(now time.Time, next time.Duration) app.DeviceState {
	d := app.DeviceState{
		Name: "Porch", Type: app.DeviceTypeScene, IsHealthy: true,
		SceneStateNames: []string{"Off", "Evening"},
	}
	if next > 0 {
		d.SceneNextScheduleAt = now.Add(next)
		d.SceneNextScheduleIndex = 1
	}
	return d
}

// AC12 (daemon TUI during a short rewind): the scene shows the runtime next
// attempt, after the mark, together with the clock status, and no forecast
// label.
func TestDashboardSceneScheduleDaemonRewind(t *testing.T) {
	now := time.Now()
	m := NewModelFromOptions(Options{Provider: &fakeStateProvider{state: mockDriverState()}})
	defer m.Close()
	m.state = app.AppState{
		Timestamp:      now,
		ScheduleStatus: "waiting: clock went back",
		Devices: []app.DeviceState{
			scheduleSceneState(now, 3*time.Hour+5*time.Minute),
			{Name: "Hall", Type: app.DeviceTypeLight, IsHealthy: true},
		},
	}
	at := now.Add(3*time.Hour + 5*time.Minute).Format("15:04")

	list := m.renderDeviceList(10)
	lines := strings.Split(list, "\n")
	if !strings.Contains(lines[0], "→ Evening "+at) {
		t.Errorf("scene row without its next change:\n%s", list)
	}
	if strings.Count(list, "→") != 1 {
		t.Errorf("next change on a device without one:\n%s", list)
	}

	m.cursor = 0
	detail := m.renderDeviceDetail()
	if !strings.Contains(detail, "Next:") || !strings.Contains(detail, "Evening "+at+", in 3h 05m") {
		t.Errorf("detail without the runtime next attempt:\n%s", detail)
	}
	if !strings.Contains(detail, "Schedule: waiting: clock went back") {
		t.Errorf("detail without the clock status:\n%s", detail)
	}
	if strings.Contains(strings.ToLower(detail), "forecast") {
		t.Errorf("daemon detail labels the runtime next attempt as a forecast:\n%s", detail)
	}
	m.cursor = 1
	if detail := m.renderDeviceDetail(); strings.Contains(detail, "Next:") || strings.Contains(detail, "Schedule:") {
		t.Errorf("light detail shows schedule lines:\n%s", detail)
	}
}

// AC14 (standalone TUI): the time is labelled a forecast and the status says
// schedules are not running in this program; beyond 18 h the weekday is
// shown.
func TestDashboardSceneScheduleStandaloneForecast(t *testing.T) {
	now := time.Now()
	m := NewModelFromOptions(Options{Provider: &fakeStateProvider{state: mockDriverState()}})
	defer m.Close()
	m.state = app.AppState{
		Timestamp:            now,
		ScheduleStatus:       "not running in this program",
		ScheduleForecastOnly: true,
		Devices:              []app.DeviceState{scheduleSceneState(now, 30*time.Hour)},
	}
	at := now.Add(30 * time.Hour).Format("Mon 15:04")
	m.cursor = 0
	detail := m.renderDeviceDetail()
	if !strings.Contains(detail, "Forecast: Evening "+at+", in 1d 6h") {
		t.Errorf("standalone detail without a labelled forecast:\n%s", detail)
	}
	if !strings.Contains(detail, "not running in this program") {
		t.Errorf("standalone detail without the status:\n%s", detail)
	}
	if list := m.renderDeviceList(10); !strings.Contains(list, "→ Evening "+at) {
		t.Errorf("row without the weekday:\n%s", list)
	}

	// No next change and a normal status: nothing at all.
	m.state.ScheduleStatus = ""
	m.state.Devices = []app.DeviceState{scheduleSceneState(now, 0)}
	if detail := m.renderDeviceDetail(); strings.Contains(detail, "Forecast") || strings.Contains(detail, "Schedule:") {
		t.Errorf("scene without a next change shows schedule lines:\n%s", detail)
	}
}

func scheduleEditorConfig() app.EditableConfig {
	lat, lon := 52.2297, 21.0122
	return app.EditableConfig{
		Lights:   []app.LightEditConfig{{Name: "Porch lamp", DigitalOutName: "mock|d_out|1"}},
		Location: &app.Location{Latitude: &lat, Longitude: &lon},
		Scenes: []app.SceneEditConfig{{
			Name:    "Porch",
			Devices: []string{"Porch lamp"},
			States: []app.SceneStateEditConfig{
				{Name: "Off", Actions: []string{"off:Porch lamp"}, Schedules: []app.ScheduleEntry{{At: "23:30"}}},
				{Name: "Evening", Actions: []string{"on:Porch lamp"}, Schedules: []app.ScheduleEntry{
					{At: "sunset-30m", OnlyFromOff: true},
					{At: "06:00", Days: []string{"Mon", "Fri"}},
					{At: "16:00", Date: "12-24"},
					{At: "07:00", Date: "2027-01-02"},
				}},
			},
		}},
	}
}

// AC13 (TUI): the scene screen and the state screen list each state's
// schedules read-only, and the scene screen shows the next scheduled change
// passed in from the live state (labelled a forecast only in a program that
// does not run schedules) and the status.
func TestConfigEditorSceneSchedulesReadOnly(t *testing.T) {
	provider := &fakeRevisionConfigProvider{cfg: scheduleEditorConfig()}
	m := NewModelFromOptions(Options{Provider: &fakeStateProvider{state: mockDriverState()}, ConfigProvider: provider})
	defer m.Close()
	now := time.Now()
	m.applyState(app.AppState{
		Timestamp:      now,
		ScheduleStatus: "waiting for clock",
		Devices:        []app.DeviceState{scheduleSceneState(now, 2*time.Hour)},
	})
	ce := &m.configEditor
	ce.setCursorToItem(configItemScene, 0)
	ce.mode = ConfigModeEditScene

	view := flattenView(ce.viewEditScene(DefaultTheme()))
	for _, want := range []string{
		"at 23:30",
		"at sunset-30m, only from off",
		"at 06:00 Mon,Fri",
		"at 16:00 on 12-24",
		"at 07:00 once on 2027-01-02",
		"Next scheduled: Evening " + now.Add(2*time.Hour).Format("15:04"),
		"Schedules: waiting for clock",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("scene screen without %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "forecast") {
		t.Errorf("daemon scene screen says forecast:\n%s", view)
	}

	m.applyState(app.AppState{Timestamp: now, ScheduleStatus: "not running in this program", ScheduleForecastOnly: true,
		Devices: []app.DeviceState{scheduleSceneState(now, 2*time.Hour)}})
	if view := flattenView(ce.viewEditScene(DefaultTheme())); !strings.Contains(view, "Next (forecast): Evening") || !strings.Contains(view, "not running in this program") {
		t.Errorf("standalone scene screen:\n%s", view)
	}

	// The state screen lists the state's own entries only, read-only.
	ce.fieldCursor = sceneStateFieldOffset + 1
	ce.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if ce.mode != ConfigModeEditSceneState {
		t.Fatalf("mode %v, want the state screen", ce.mode)
	}
	view = flattenView(ce.viewEditSceneState(DefaultTheme()))
	if !strings.Contains(view, "Schedules") || !strings.Contains(view, "at sunset-30m") || strings.Contains(view, "at 23:30") ||
		!strings.Contains(view, "Edit schedules in the web Scene Studio") {
		t.Errorf("state screen:\n%s", view)
	}
}

// AC13 (TUI): a save from the TUI after an unrelated edit, and after editing
// the scene itself, keeps every Schedules entry and the Location.
func TestConfigEditorSaveKeepsSchedulesAndLocation(t *testing.T) {
	provider := &fakeRevisionConfigProvider{cfg: scheduleEditorConfig()}
	ce := newSavingConfigEditor(provider)
	want := scheduleEditorConfig()

	ce.config.Lights[0].DisableHomekit = true
	ce.config.Scenes[0].Name = "Porch scene"
	ce.config.Scenes[0].States[1].Actions = append(ce.config.Scenes[0].States[1].Actions, "after:5m:off:Porch lamp")
	ce.markDirty()
	if err := runSave(t, &ce); err != nil {
		t.Fatalf("Save: %v", err)
	}
	saved := provider.saved
	for i, st := range saved.Scenes[0].States {
		got, exp := st.Schedules, want.Scenes[0].States[i].Schedules
		if len(got) != len(exp) {
			t.Fatalf("state %d: saved schedules %+v, want %+v", i, got, exp)
		}
		for j := range exp {
			if got[j].At != exp[j].At || got[j].Date != exp[j].Date || got[j].OnlyFromOff != exp[j].OnlyFromOff || strings.Join(got[j].Days, ",") != strings.Join(exp[j].Days, ",") {
				t.Errorf("state %d entry %d: saved %+v, want %+v", i, j, got[j], exp[j])
			}
		}
	}
	lat, lon, ok := saved.Location.Coordinates()
	if !ok || lat != 52.2297 || lon != 21.0122 {
		t.Errorf("saved Location = %+v", saved.Location)
	}
}

// Review finding 13: the next attempt of an unnamed state names it
// "State <n>" on the scene row and in the detail.
func TestDashboardSceneScheduleUnnamedState(t *testing.T) {
	now := time.Now()
	m := NewModelFromOptions(Options{Provider: &fakeStateProvider{state: mockDriverState()}})
	defer m.Close()
	d := scheduleSceneState(now, 2*time.Hour)
	d.SceneStateNames = []string{"Off", ""}
	m.state = app.AppState{Timestamp: now, Devices: []app.DeviceState{d}}
	at := now.Add(2 * time.Hour).Format("15:04")
	if list := m.renderDeviceList(10); !strings.Contains(list, "→ State 2 "+at) {
		t.Errorf("scene row without the unnamed state's next change:\n%s", list)
	}
	m.cursor = 0
	if detail := m.renderDeviceDetail(); !strings.Contains(detail, "State 2 "+at) {
		t.Errorf("detail without the unnamed state's next change:\n%s", detail)
	}
	// An unnamed first state is "State 1" (review 2, finding 7: the same
	// rule as the control page and the Scene Studio).
	d.SceneStateNames = []string{"", ""}
	d.SceneNextScheduleIndex = 0
	m.state = app.AppState{Timestamp: now, Devices: []app.DeviceState{d}}
	if list := m.renderDeviceList(10); !strings.Contains(list, "→ State 1 "+at) {
		t.Errorf("scene row without the unnamed first state's next change:\n%s", list)
	}
}
