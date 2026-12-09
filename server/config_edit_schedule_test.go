package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hubertat/swkit/app"
)

// CHG-002: the config-edit API carries scene schedules and the Location.

func scheduleFixtureConfig() app.EditableConfig {
	cfg := baseFixtureConfig()
	cfg.Scenes = []app.SceneEditConfig{{
		Name:    "Porch",
		Devices: []string{"Living Room"},
		States: []app.SceneStateEditConfig{
			{Name: "Off", Actions: []string{"off:Living Room"}, Schedules: []app.ScheduleEntry{{At: "23:30"}}},
			{Name: "On", Actions: []string{"on:Living Room"}},
		},
	}}
	return cfg
}

// The POST decoder uses DisallowUnknownFields: Schedules and Location must
// be accepted as fields, and they reach the provider normalised. GET returns
// them.
func TestConfigEditAC13_SchedulesAndLocationAccepted(t *testing.T) {
	provider := &fakeSavingConfigProvider{cfg: scheduleFixtureConfig()}
	ws := newConfigEditTestServer(t, baseFixtureState(), provider)

	w := httptest.NewRecorder()
	ws.handleApiConfigEdit(w, httptest.NewRequest("GET", "/api/config/edit", nil))
	var got struct {
		Config struct {
			Scenes []struct {
				States []map[string]any
			}
			Location any
		} `json:"config"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Config.Scenes[0].States[0]["Schedules"]; !ok {
		t.Errorf("GET state without its Schedules: %v", got.Config.Scenes[0].States[0])
	}
	if _, ok := got.Config.Scenes[0].States[1]["Schedules"]; ok {
		t.Errorf("GET state with no schedules carries Schedules: %v", got.Config.Scenes[0].States[1])
	}
	if got.Config.Location != nil {
		t.Errorf("GET carries an unset Location: %v", got.Config.Location)
	}

	body := `{"revision":"` + provider.Revision() + `","config":{` +
		`"Lights":[{"Name":"Living Room","DigitalOutName":"gpio|d_out|5","DisableHomekit":false}],` +
		`"Scenes":[{"Name":"Porch","Devices":["Living Room"],"States":[` +
		`{"Name":"Off","Actions":["off:Living Room"],"Schedules":[{"At":" SUNRISE+15m "}]},` +
		`{"Name":"On","Actions":["on:Living Room"],"Schedules":[{"At":"06:00","Days":["mon","Fri"],"OnlyFromOff":true},{"At":"16:00","Date":"12-24"}]}]}],` +
		`"Location":{"Latitude":0,"Longitude":21.0122}}}`
	code, resp := doConfigEditPost(t, ws, body)
	if code != 200 {
		t.Fatalf("status %d: %v", code, resp.Errors)
	}
	s := provider.saved
	if s.Location == nil || *s.Location.Latitude != 0 || *s.Location.Longitude != 21.0122 {
		t.Errorf("saved Location = %+v", s.Location)
	}
	if e := s.Scenes[0].States[0].Schedules[0]; e.At != "sunrise+15m" {
		t.Errorf("saved entry not normalised: %+v", e)
	}
	if e := s.Scenes[0].States[1].Schedules[0]; e.Days[0] != "Mon" || !e.OnlyFromOff {
		t.Errorf("saved entry = %+v", e)
	}
	if e := s.Scenes[0].States[1].Schedules[1]; e.Date != "12-24" {
		t.Errorf("saved entry = %+v", e)
	}
}

// AC1 (editor): an invalid schedule or Location is a 400 with the shared
// validator's message, and nothing is saved.
func TestConfigEditAC1_InvalidScheduleRejected(t *testing.T) {
	provider := &fakeSavingConfigProvider{cfg: scheduleFixtureConfig()}
	ws := newConfigEditTestServer(t, baseFixtureState(), provider)
	for _, tc := range []struct{ schedules, location, want string }{
		{`[{"At":"25:00"}]`, ``, `scene \"Porch\" state \"Off\" schedule #1 (\"25:00\")`},
		{`[{"At":"06:00","Days":[]}]`, ``, `Days is empty`},
		{`[{"At":"sunset"}]`, ``, `needs the controller's Location`},
		{`[{"At":"06:00"}]`, `,"Location":{"Latitude":52}`, `Location.Longitude is missing`},
	} {
		body := `{"revision":"` + provider.Revision() + `","config":{` +
			`"Lights":[{"Name":"Living Room","DigitalOutName":"gpio|d_out|5","DisableHomekit":false}],` +
			`"Scenes":[{"Name":"Porch","Devices":["Living Room"],"States":[` +
			`{"Name":"Off","Actions":["off:Living Room"],"Schedules":` + tc.schedules + `}]}]` + tc.location + `}}`
		calls := provider.saveCalls
		code, resp := doConfigEditPost(t, ws, body)
		raw, _ := json.Marshal(resp.Errors)
		if code != 400 || !strings.Contains(string(raw), tc.want) {
			t.Errorf("%s: status %d errors %s, want 400 with %s", tc.schedules, code, raw, tc.want)
		}
		if provider.saveCalls != calls {
			t.Errorf("%s: rejected config was saved", tc.schedules)
		}
	}
}
