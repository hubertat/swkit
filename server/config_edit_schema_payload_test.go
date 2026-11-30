package server

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/hubertat/swkit/app"
)

// CHG-002, AC13: the web config editor (schema.js) does not edit schedules,
// but it builds its save payload explicitly from a working copy. A save from
// it must keep every scene state's Schedules and the Location.

// schemaPayloadFixtureConfig has a Location and schedules of every kind.
func schemaPayloadFixtureConfig() app.EditableConfig {
	cfg := scheduleFixtureConfig()
	lat, lon := 52.2297, 21.0122
	cfg.Location = &app.Location{Latitude: &lat, Longitude: &lon}
	cfg.Scenes[0].States[1].Schedules = []app.ScheduleEntry{
		{At: "sunset-30m", OnlyFromOff: true},
		{At: "06:00", Days: []string{"Mon", "Fri"}},
		{At: "16:00", Date: "12-24"},
	}
	return cfg
}

// schemaEditorPayload is the "config" object window.swkitSchema.savePayload
// (buildWorkingCopy + sanitizeWorkingCopy, exactly what saveChanges posts
// for an unedited working copy) produced, under node, for the GET of
// schemaPayloadFixtureConfig, kept for machines without node;
// TestConfigEditAC13_SchemaEditorPayloadNode runs the real schema.js.
const schemaEditorPayload = `{"Lights":[{"Name":"Living Room","DigitalOutName":"gpio|d_out|5","DisableHomekit":false}],"DimmableLights":[],"Outlets":[],"Buttons":[],"Scenes":[{"Name":"Porch","Devices":["Living Room"],"States":[{"Name":"Off","Actions":["off:Living Room"],"Schedules":[{"At":"23:30"}]},{"Name":"On","Actions":["on:Living Room"],"Schedules":[{"At":"sunset-30m","OnlyFromOff":true},{"At":"06:00","Days":["Mon","Fri"]},{"At":"16:00","Date":"12-24"}]}],"DisableHomekit":false}],"Location":{"Latitude":52.2297,"Longitude":21.0122}}`

// getEditConfigJSON returns the "config" object of GET /api/config/edit.
func getEditConfigJSON(t *testing.T, ws *WebServer) []byte {
	t.Helper()
	w := httptest.NewRecorder()
	ws.handleApiConfigEdit(w, httptest.NewRequest("GET", "/api/config/edit", nil))
	var got struct {
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got.Config
}

// postSchemaPayload posts payload as schema.js does and checks that the
// saved config keeps every Schedules entry and the Location.
func postSchemaPayload(t *testing.T, ws *WebServer, provider *fakeSavingConfigProvider, payload string) {
	t.Helper()
	want := schemaPayloadFixtureConfig()
	body := `{"revision":"` + provider.Revision() + `","config":` + payload + `}`
	code, resp := doConfigEditPost(t, ws, body)
	if code != 200 {
		t.Fatalf("status %d: %v", code, resp.Errors)
	}
	s := provider.saved
	if !reflect.DeepEqual(s.Location, want.Location) {
		t.Errorf("saved Location = %+v, want %+v", s.Location, want.Location)
	}
	for i, st := range s.Scenes[0].States {
		if !reflect.DeepEqual(st.Schedules, want.Scenes[0].States[i].Schedules) {
			t.Errorf("state %q: saved Schedules %+v, want %+v", st.Name, st.Schedules, want.Scenes[0].States[i].Schedules)
		}
	}
}

func TestConfigEditAC13_SchemaEditorPayloadKeepsSchedules(t *testing.T) {
	provider := &fakeSavingConfigProvider{cfg: schemaPayloadFixtureConfig()}
	ws := newConfigEditTestServer(t, baseFixtureState(), provider)
	postSchemaPayload(t, ws, provider, schemaEditorPayload)
}

// Runs the real schema.js under node on the GET response and posts what it
// produces. Skipped when node is not installed.
func TestConfigEditAC13_SchemaEditorPayloadNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	provider := &fakeSavingConfigProvider{cfg: schemaPayloadFixtureConfig()}
	ws := newConfigEditTestServer(t, baseFixtureState(), provider)
	schemaJS, err := filepath.Abs(filepath.Join("web_static", "schema.js"))
	if err != nil {
		t.Fatal(err)
	}
	const script = `globalThis.window = {};
require(process.argv[1]);
let input = '';
process.stdin.on('data', d => { input += d; });
process.stdin.on('end', () => { process.stdout.write(JSON.stringify(window.swkitSchema.savePayload(JSON.parse(input)))); });`
	cmd := exec.Command(node, "-e", script, schemaJS)
	cmd.Stdin = bytes.NewReader(getEditConfigJSON(t, ws))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	postSchemaPayload(t, ws, provider, string(out))
}
