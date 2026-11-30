package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/app"
)

// autoOffState has one device per presence case of the auto-off fields:
// unconfigured, configured with no timer, timer running, a second member of
// a shared output (own period none, shared remaining time), and a deadline
// already due (an expiry being retried still reports at least 1 ms).
func autoOffState(running bool) app.AppState {
	now := time.Now()
	return app.AppState{
		AutoOffRunning: running,
		Devices: []app.DeviceState{
			{Name: "Plain", Type: app.DeviceTypeLight, IsHealthy: true},
			{Name: "Configured", Type: app.DeviceTypeOutlet, IsHealthy: true, AutoOffSeconds: 1800},
			{Name: "Running", Type: app.DeviceTypeLight, IsOn: true, IsHealthy: true, AutoOffSeconds: 120, AutoOffAt: now.Add(90 * time.Second)},
			{Name: "Sharer", Type: app.DeviceTypeDimmableLight, IsOn: true, IsHealthy: true, AutoOffAt: now.Add(90 * time.Second)},
			{Name: "Due", Type: app.DeviceTypeLight, IsOn: true, IsHealthy: true, AutoOffSeconds: 5, AutoOffAt: now.Add(-time.Second)},
		},
	}
}

type autoOffWant struct {
	seconds  float64 // 0 = field absent
	minMs    float64 // 0 = field absent
	maxMs    float64
	maxMsSet bool
}

var autoOffWants = map[string]autoOffWant{
	"Plain":      {},
	"Configured": {seconds: 1800},
	"Running":    {seconds: 120, minMs: 80_000, maxMs: 90_000, maxMsSet: true},
	"Sharer":     {minMs: 80_000, maxMs: 90_000, maxMsSet: true},
	"Due":        {seconds: 5, minMs: 1, maxMs: 1, maxMsSet: true},
}

func checkAutoOffFields(t *testing.T, endpoint string, devices []map[string]any) {
	t.Helper()
	if len(devices) != len(autoOffWants) {
		t.Fatalf("%s: %d devices, want %d", endpoint, len(devices), len(autoOffWants))
	}
	for _, d := range devices {
		name := d["name"].(string)
		want := autoOffWants[name]
		secs, hasSecs := d["auto_off_seconds"]
		if (want.seconds != 0) != hasSecs || (hasSecs && secs != want.seconds) {
			t.Errorf("%s %s: auto_off_seconds = %v (present %v), want %v", endpoint, name, secs, hasSecs, want.seconds)
		}
		ms, hasMs := d["auto_off_in_ms"]
		if (want.minMs != 0) != hasMs {
			t.Errorf("%s %s: auto_off_in_ms present = %v, want %v", endpoint, name, hasMs, want.minMs != 0)
			continue
		}
		if hasMs {
			v := ms.(float64)
			if v < want.minMs || (want.maxMsSet && v > want.maxMs) {
				t.Errorf("%s %s: auto_off_in_ms = %v, want %v..%v", endpoint, name, v, want.minMs, want.maxMs)
			}
		}
	}
}

func TestControlDeviceListAutoOffFields(t *testing.T) {
	cs, err := NewControlServer(&stateController{state: autoOffState(true)}, "/control", "t", log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	cs.dispatch(w, httptest.NewRequest("GET", "/control/api/devices", nil))
	if w.Code != 200 {
		t.Fatalf("status = %d", w.Code)
	}
	var devices []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &devices); err != nil {
		t.Fatal(err)
	}
	checkAutoOffFields(t, "/api/devices", devices)

	// The API version is unchanged: the fields are additive.
	w = httptest.NewRecorder()
	cs.dispatch(w, httptest.NewRequest("GET", "/control/api/info", nil))
	var info struct {
		API int `json:"api"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if info.API != 1 {
		t.Errorf("api = %d, want 1", info.API)
	}
}

func TestApiStateAutoOffFields(t *testing.T) {
	for _, running := range []bool{true, false} {
		ws, err := NewWebServerWithConfig(&fakeStateProvider{state: autoOffState(running)}, 0, log.New(nil), WebServerOptions{})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		ws.handleApiState(w, httptest.NewRequest("GET", "/api/state", nil))
		if w.Code != 200 {
			t.Fatalf("status = %d", w.Code)
		}
		var raw struct {
			AutoOffRunning *bool            `json:"auto_off_running"`
			Devices        []map[string]any `json:"devices"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		if raw.AutoOffRunning == nil || *raw.AutoOffRunning != running {
			t.Errorf("auto_off_running = %v, want %v", raw.AutoOffRunning, running)
		}
		checkAutoOffFields(t, "/api/state", raw.Devices)
	}
}
