package server

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hubertat/swkit/app"
)

// AC12, web editor API: GET carries AutoOffSeconds only where set; a POST as
// the browser sends it (raw JSON) persists a value, a missing field clears
// it, both boundaries are accepted and out-of-range values are rejected
// without saving.
func TestConfigEdit_AutoOffRoundTrip(t *testing.T) {
	cfg := baseFixtureConfig()
	cfg.Lights[0].AutoOffSeconds = 1800
	cfg.Outlets = []app.OutletEditConfig{{Name: "Fan", DigitalOutName: "gpio|d_out|6"}}
	provider := &fakeSavingConfigProvider{cfg: cfg}
	ws := newConfigEditTestServer(t, baseFixtureState(), provider)

	w := httptest.NewRecorder()
	ws.handleApiConfigEdit(w, httptest.NewRequest("GET", "/api/config/edit", nil))
	var got struct {
		Config struct {
			Lights  []map[string]any
			Outlets []map[string]any
		} `json:"config"`
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Config.Lights[0]["AutoOffSeconds"] != float64(1800) {
		t.Errorf("GET light = %v, want AutoOffSeconds 1800", got.Config.Lights[0])
	}
	if _, ok := got.Config.Outlets[0]["AutoOffSeconds"]; ok {
		t.Errorf("GET outlet carries an unset AutoOffSeconds: %v", got.Config.Outlets[0])
	}

	post := func(lightField, outletField string) (int, apiConfigEditSaveResponse) {
		body := `{"revision":"` + provider.Revision() + `","config":{` +
			`"Lights":[{"Name":"Living Room","DigitalOutName":"gpio|d_out|5","DisableHomekit":false` + lightField + `}],` +
			`"Outlets":[{"Name":"Fan","DigitalOutName":"gpio|d_out|6","DisableHomekit":false` + outletField + `}]}}`
		return doConfigEditPost(t, ws, body)
	}

	// The light's field removed (cleared in the editor), the outlet's set to
	// the upper boundary.
	if code, resp := post("", `,"AutoOffSeconds":86400`); code != 200 {
		t.Fatalf("status %d: %v", code, resp.Errors)
	}
	if s := provider.saved; s.Lights[0].AutoOffSeconds != 0 || s.Outlets[0].AutoOffSeconds != app.MaxAutoOffSeconds {
		t.Fatalf("saved %+v %+v", s.Lights, s.Outlets)
	}

	for _, bad := range []string{`,"AutoOffSeconds":86401`, `,"AutoOffSeconds":-1`} {
		calls := provider.saveCalls
		code, resp := post(bad, "")
		if code != 400 || !strings.Contains(strings.Join(resp.Errors, "\n"), "AutoOffSeconds") {
			t.Errorf("%s: status %d errors %v, want 400 naming AutoOffSeconds", bad, code, resp.Errors)
		}
		if provider.saveCalls != calls {
			t.Errorf("%s: rejected config was saved", bad)
		}
	}
	// A fraction is not a whole number of seconds: the JSON decode refuses it.
	if code, _ := post(`,"AutoOffSeconds":1.5`, ""); code != 400 {
		t.Errorf("fractional AutoOffSeconds: status %d, want 400", code)
	}
}
