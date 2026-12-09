package agent

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/hubertat/swkit/app"
)

// autoOffController is a mock with one device per auto-off presence case:
// unconfigured, configured with no timer, timer running, and a second
// member of a shared output (no period of its own, shared remaining time).
func autoOffMockController(running bool) *mockController {
	ctrl := newMockController()
	at := time.Now().Add(90 * time.Second)
	ctrl.state.AutoOffRunning = running
	ctrl.state.Devices = []app.DeviceState{
		{Name: "Plain", Type: app.DeviceTypeLight, IsHealthy: true},
		{Name: "Configured", Type: app.DeviceTypeOutlet, IsHealthy: true, AutoOffSeconds: 1800},
		{Name: "Running", Type: app.DeviceTypeLight, IsOn: true, IsHealthy: true, AutoOffSeconds: 120, AutoOffAt: at},
		{Name: "Sharer", Type: app.DeviceTypeLight, IsOn: true, IsHealthy: true, AutoOffAt: at},
	}
	return ctrl
}

func TestAgentToolsReportAutoOff(t *testing.T) {
	ctrl := autoOffMockController(true)
	registry := NewToolRegistry()
	registerInfoTools(registry, ctrl)
	registerDeviceTools(registry, ctrl)

	listTool, _ := registry.Get("list_devices")
	out, err := listTool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	byName := map[string]map[string]any{}
	for _, d := range list {
		byName[d["name"].(string)] = d
	}

	getTool, _ := registry.Get("get_device_state")
	get := func(name string) map[string]any {
		t.Helper()
		out, err := getTool.Execute(context.Background(), json.RawMessage(`{"name": "`+name+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(out), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	cases := []struct {
		name      string
		seconds   float64 // 0 = absent
		inRunning bool
	}{
		{"Plain", 0, false},
		{"Configured", 1800, false},
		{"Running", 120, true},
		{"Sharer", 0, true},
	}
	for _, c := range cases {
		for tool, m := range map[string]map[string]any{"list_devices": byName[c.name], "get_device_state": get(c.name)} {
			secs, hasSecs := m["auto_off_seconds"]
			if (c.seconds != 0) != hasSecs || (hasSecs && secs != c.seconds) {
				t.Errorf("%s %s: auto_off_seconds = %v (present %v), want %v", tool, c.name, secs, hasSecs, c.seconds)
			}
			ms, hasMs := m["auto_off_in_ms"]
			if hasMs != c.inRunning {
				t.Errorf("%s %s: auto_off_in_ms present = %v, want %v", tool, c.name, hasMs, c.inRunning)
			}
			if hasMs {
				if v := ms.(float64); v <= 80_000 || v > 90_000 {
					t.Errorf("%s %s: auto_off_in_ms = %v, want about 90000", tool, c.name, v)
				}
			}
			if _, ok := m["auto_off_not_running"]; ok {
				t.Errorf("%s %s: auto_off_not_running set while timers run", tool, c.name)
			}
		}
	}
}

// In a program that does not run the timers (the standalone TUI), a
// configured period is reported together with auto_off_not_running.
func TestAgentToolsReportAutoOffNotRunning(t *testing.T) {
	ctrl := autoOffMockController(false)
	ctrl.state.Devices[2].AutoOffAt = time.Time{}
	ctrl.state.Devices[3].AutoOffAt = time.Time{}
	registry := NewToolRegistry()
	registerInfoTools(registry, ctrl)
	registerDeviceTools(registry, ctrl)

	getTool, _ := registry.Get("get_device_state")
	out, err := getTool.Execute(context.Background(), json.RawMessage(`{"name": "Configured"}`))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(out), &m); err != nil {
		t.Fatal(err)
	}
	if m["auto_off_seconds"] != float64(1800) || m["auto_off_not_running"] != true {
		t.Errorf("get_device_state = %v", m)
	}

	listTool, _ := registry.Get("list_devices")
	out, err = listTool.Execute(context.Background(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var list []map[string]any
	if err := json.Unmarshal([]byte(out), &list); err != nil {
		t.Fatal(err)
	}
	for _, d := range list {
		_, flagged := d["auto_off_not_running"]
		_, configured := d["auto_off_seconds"]
		if flagged != configured {
			t.Errorf("list_devices %v: auto_off_not_running %v, configured %v", d["name"], flagged, configured)
		}
		if _, ok := d["auto_off_in_ms"]; ok {
			t.Errorf("list_devices %v: auto_off_in_ms without timers", d["name"])
		}
	}
}
