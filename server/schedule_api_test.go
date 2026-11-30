package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/app"
)

// CHG-002 step 8: the schedule fields of /api/devices and /api/state, and
// GET /api/schedule/preview. Names carry the AC.

var cet = time.FixedZone("CET", 3600)

func scheduleState() app.AppState {
	return app.AppState{
		ScheduleStatus: "waiting: clock went back",
		Devices: []app.DeviceState{
			{Name: "Lamp", Type: app.DeviceTypeLight, IsHealthy: true},
			{Name: "Porch", Type: app.DeviceTypeScene, IsHealthy: true, SceneStateNames: []string{"Off", "Evening"},
				SceneNextScheduleAt: time.Now().Add(90 * time.Minute).In(cet), SceneNextScheduleIndex: 1},
			{Name: "Idle", Type: app.DeviceTypeScene, IsHealthy: true, SceneStateNames: []string{"Off", "On"}},
			{Name: "Due", Type: app.DeviceTypeScene, IsHealthy: true, SceneStateNames: []string{"Off", "On"},
				SceneNextScheduleAt: time.Now().Add(-time.Second).In(cet), SceneNextScheduleIndex: 0},
			// A hand-written config may leave a state unnamed.
			{Name: "Unnamed", Type: app.DeviceTypeScene, IsHealthy: true, SceneStateNames: []string{"Off", ""},
				SceneNextScheduleAt: time.Now().Add(time.Hour).In(cet), SceneNextScheduleIndex: 1},
		},
	}
}

func checkScheduleFields(t *testing.T, endpoint string, devices []map[string]any) {
	t.Helper()
	byName := map[string]map[string]any{}
	for _, d := range devices {
		byName[d["name"].(string)] = d
	}
	for _, name := range []string{"Lamp", "Idle"} {
		for _, f := range []string{"schedule_next_in_ms", "schedule_next_local", "schedule_next_state"} {
			if _, ok := byName[name][f]; ok {
				t.Errorf("%s %s: %s present without a next attempt", endpoint, name, f)
			}
		}
	}
	porch := byName["Porch"]
	if ms, _ := porch["schedule_next_in_ms"].(float64); ms < 89*60*1000 || ms > 90*60*1000 {
		t.Errorf("%s Porch: schedule_next_in_ms = %v", endpoint, porch["schedule_next_in_ms"])
	}
	local, _ := porch["schedule_next_local"].(string)
	if parsed, err := time.Parse(time.RFC3339, local); err != nil || !strings.HasSuffix(local, "+01:00") {
		t.Errorf("%s Porch: schedule_next_local = %q (%v), want RFC 3339 with the controller's +01:00", endpoint, local, err)
	} else if d := time.Until(parsed); d < 89*time.Minute || d > 90*time.Minute {
		t.Errorf("%s Porch: schedule_next_local %q is %v away", endpoint, local, d)
	}
	if porch["schedule_next_state"] != "Evening" {
		t.Errorf("%s Porch: schedule_next_state = %v", endpoint, porch["schedule_next_state"])
	}
	due := byName["Due"]
	if due["schedule_next_in_ms"] != float64(1) || due["schedule_next_state"] != "Off" {
		t.Errorf("%s Due: %v, want schedule_next_in_ms 1 and state Off", endpoint, due)
	}
	// Review finding 13: all three fields for an unnamed target state.
	un := byName["Unnamed"]
	if un["schedule_next_state"] != "State 2" || un["schedule_next_local"] == nil || un["schedule_next_in_ms"] == nil {
		t.Errorf("%s Unnamed: %v, want the three fields with schedule_next_state \"State 2\"", endpoint, un)
	}
}

// AC12: /api/devices carries the three fields for a scene with a next
// attempt and omits them otherwise.
func TestScheduleAC12_ControlDeviceListFields(t *testing.T) {
	cs, err := NewControlServer(&stateController{state: scheduleState()}, "/control", "t", log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	cs.dispatch(w, httptest.NewRequest("GET", "/control/api/devices", nil))
	var devices []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &devices); err != nil {
		t.Fatal(err)
	}
	checkScheduleFields(t, "/api/devices", devices)
}

// AC12: /api/state carries the same three fields plus schedule_status
// (omitted when empty).
func TestScheduleAC12_ApiStateFields(t *testing.T) {
	for _, status := range []string{"waiting: clock went back", ""} {
		st := scheduleState()
		st.ScheduleStatus = status
		ws, err := NewWebServerWithConfig(&fakeStateProvider{state: st}, 0, log.New(nil), WebServerOptions{})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		ws.handleApiState(w, httptest.NewRequest("GET", "/api/state", nil))
		var raw struct {
			ScheduleStatus *string          `json:"schedule_status"`
			Devices        []map[string]any `json:"devices"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		if status == "" && raw.ScheduleStatus != nil {
			t.Errorf("empty schedule_status sent: %q", *raw.ScheduleStatus)
		}
		if status != "" && (raw.ScheduleStatus == nil || *raw.ScheduleStatus != status) {
			t.Errorf("schedule_status = %v, want %q", raw.ScheduleStatus, status)
		}
		checkScheduleFields(t, "/api/state", raw.Devices)
	}
}

// previewProvider is a state provider with the preview capability; it
// records what the handler passed and returns a fixed answer.
type previewProvider struct {
	fakeStateProvider
	entry app.ScheduleEntry
	draft *app.Location
	calls int
	res   app.SchedulePreview
	err   error
}

func (p *previewProvider) PreviewSchedule(_ context.Context, e app.ScheduleEntry, draft *app.Location) (app.SchedulePreview, error) {
	p.calls++
	p.entry, p.draft = e, draft
	return p.res, p.err
}

func getPreview(t *testing.T, ws *WebServer, query string) (int, map[string]any) {
	t.Helper()
	w := httptest.NewRecorder()
	ws.mux.ServeHTTP(w, httptest.NewRequest("GET", "/api/schedule/preview?"+query, nil))
	var body map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%s: decode %q: %v", query, w.Body.String(), err)
	}
	return w.Code, body
}

// AC12 (handler): parameters reach the provider (draft lat/lon or none,
// days as a list, an empty days as an empty list), times carry the
// controller's offset, occurrences is never null, invalid input is a 400.
func TestScheduleAC12_PreviewHandler(t *testing.T) {
	p := &previewProvider{res: app.SchedulePreview{
		Occurrences: []time.Time{time.Date(2026, 11, 30, 15, 42, 0, 0, cet), time.Date(2026, 12, 1, 15, 41, 0, 0, cet)},
		Zone:        "CET",
	}}
	ws, err := NewWebServerWithConfig(p, 0, log.New(nil), WebServerOptions{})
	if err != nil {
		t.Fatal(err)
	}

	code, body := getPreview(t, ws, "at=sunset-30m")
	if code != 200 || p.draft != nil || p.entry.At != "sunset-30m" || p.entry.Days != nil {
		t.Fatalf("status %d, entry %+v draft %+v", code, p.entry, p.draft)
	}
	occ, _ := body["occurrences"].([]any)
	if len(occ) != 2 || occ[0] != "2026-11-30T15:42:00+01:00" || body["zone"] != "CET" {
		t.Errorf("body = %v", body)
	}
	if _, ok := body["note"]; ok {
		t.Errorf("note present with occurrences: %v", body)
	}

	if code, _ = getPreview(t, ws, "at=sunset&lat=52.2297&lon=21.0122&days=Mon,Fri"); code != 200 {
		t.Fatalf("status %d", code)
	}
	if p.draft == nil || *p.draft.Latitude != 52.2297 || *p.draft.Longitude != 21.0122 {
		t.Errorf("draft = %+v, want the lat/lon given", p.draft)
	}
	if len(p.entry.Days) != 2 || p.entry.Days[1] != "Fri" {
		t.Errorf("days = %#v", p.entry.Days)
	}
	getPreview(t, ws, "at=06:00&days=&date=12-24")
	if p.entry.Days == nil || len(p.entry.Days) != 0 || p.entry.Date != "12-24" {
		t.Errorf("empty days param: entry %#v, want an empty non-nil Days", p.entry)
	}

	p.res = app.SchedulePreview{Zone: "CET", Note: "expired"}
	code, body = getPreview(t, ws, "at=16:00&date=2026-11-29")
	if code != 200 || body["note"] != "expired" {
		t.Errorf("status %d body %v", code, body)
	}
	if occ, ok := body["occurrences"].([]any); !ok || len(occ) != 0 {
		t.Errorf("occurrences = %v, want []", body["occurrences"])
	}

	calls := p.calls
	for _, tc := range []struct{ query, want string }{
		{"at=sunset&lat=52.2", "Location.Longitude is missing"},
		{"at=sunset&lon=21", "Location.Latitude is missing"},
		{"at=sunset&lat=abc&lon=21", `Location.Latitude "abc" is not a number`},
		{"at=sunset&lat=91&lon=21", "Location.Latitude 91 out of range"},
	} {
		code, body := getPreview(t, ws, tc.query)
		if msg, _ := body["error"].(string); code != 400 || !strings.Contains(msg, tc.want) {
			t.Errorf("%s: status %d body %v, want 400 with %q", tc.query, code, body, tc.want)
		}
	}
	if p.calls != calls {
		t.Error("the provider was called for an invalid location")
	}
	p.err = errors.New(`invalid time "25:00": expected "HH:MM"`)
	if code, body := getPreview(t, ws, "at=25:00"); code != 400 || body["error"] != p.err.Error() {
		t.Errorf("provider error: status %d body %v", code, body)
	}

	w := httptest.NewRecorder()
	ws.mux.ServeHTTP(w, httptest.NewRequest("POST", "/api/schedule/preview?at=08:00", nil))
	if w.Code != 405 {
		t.Errorf("POST status %d, want 405", w.Code)
	}
	plain, _ := NewWebServerWithConfig(&fakeStateProvider{}, 0, log.New(nil), WebServerOptions{})
	if code, _ := getPreview(t, plain, "at=08:00"); code != 503 {
		t.Errorf("without the capability: status %d, want 503", code)
	}
}

// Review finding 11: a query that does not decode is a 400, never a
// forecast of what was left of it (here the date filter would be lost).
// Review findings 3 and 4: the response carries the controller's "now",
// and a busy or cancelled forecast is a 503.
func TestSchedulePreviewHandler_MalformedQueryNowAndBusy(t *testing.T) {
	p := &previewProvider{res: app.SchedulePreview{Zone: "CET", Now: time.Date(2026, 11, 30, 9, 15, 30, 0, cet)}}
	ws, err := NewWebServerWithConfig(p, 0, log.New(nil), WebServerOptions{})
	if err != nil {
		t.Fatal(err)
	}
	code, body := getPreview(t, ws, "at=08:00&date=12-2%zz")
	if msg, _ := body["error"].(string); code != 400 || !strings.Contains(msg, "malformed query") {
		t.Errorf("malformed escape: status %d body %v, want 400", code, body)
	}
	if p.calls != 0 {
		t.Errorf("the provider was called for a malformed query (entry %+v)", p.entry)
	}

	code, body = getPreview(t, ws, "at=08:00")
	if code != 200 || body["now"] != "2026-11-30T09:15:30+01:00" {
		t.Errorf("status %d now %v, want the controller's now", code, body["now"])
	}

	for _, e := range []error{app.ErrSchedulePreviewBusy, context.Canceled} {
		p.err = e
		if code, body := getPreview(t, ws, "at=08:00"); code != 503 || body["error"] != e.Error() {
			t.Errorf("%v: status %d body %v, want 503", e, code, body)
		}
	}
}
