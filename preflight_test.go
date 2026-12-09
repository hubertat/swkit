package swkit

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/app"
	drivers "github.com/hubertat/swkit/drivers"
)

func TestPreflightAcceptsAutoOffInRange(t *testing.T) {
	for _, v := range []int{0, 1, app.MaxAutoOffSeconds} {
		sw := &SwKit{
			Lights:         []LightConfig{{Name: "L", AutoOffSeconds: v}},
			ColorLights:    []ColorLightConfig{{Name: "C", AutoOffSeconds: v}},
			DimmableLights: []DimmableLightConfig{{Name: "D", AutoOffSeconds: v}},
			Outlets:        []OutletConfig{{Name: "O", AutoOffSeconds: v}},
		}
		if err := sw.Preflight(); err != nil {
			t.Errorf("AutoOffSeconds %d: Preflight = %v, want nil", v, err)
		}
	}
}

func TestPreflightRejectsAutoOffOutOfRange(t *testing.T) {
	for _, v := range []int{-1, app.MaxAutoOffSeconds + 1} {
		sw := &SwKit{
			Lights:         []LightConfig{{Name: "Hall", AutoOffSeconds: v}},
			ColorLights:    []ColorLightConfig{{Name: "Mood", AutoOffSeconds: v}},
			DimmableLights: []DimmableLightConfig{{Name: "Desk", AutoOffSeconds: v}},
			Outlets:        []OutletConfig{{Name: "Fan", AutoOffSeconds: v}},
		}
		err := sw.Preflight()
		if err == nil {
			t.Fatalf("AutoOffSeconds %d: Preflight = nil, want an error", v)
		}
		for _, want := range []string{`light "Hall"`, `color light "Mood"`, `dimmable light "Desk"`, `outlet "Fan"`} {
			if !strings.Contains(err.Error(), want+": AutoOffSeconds") {
				t.Errorf("AutoOffSeconds %d: error %q does not name %s", v, err, want)
			}
		}
	}
}

// AC1: a config with AutoOffSeconds loads through Setup on the mock driver,
// and the field round-trips through JSON (omitted when 0).
func TestSetupAcceptsAutoOffSeconds(t *testing.T) {
	raw := `{
		"Name": "t",
		"FakeDriver": {},
		"Lights": [{"Name": "L1", "DigitalOutName": "mock_driver|d_out|1", "AutoOffSeconds": 1800}],
		"Outlets": [{"Name": "O1", "DigitalOutName": "mock_driver|d_out|2", "AutoOffSeconds": 60}],
		"DimmableLights": [{"Name": "D1", "AnalogOutName": "mock_driver|a_out|3", "AutoOffSeconds": 86400}]
	}`
	sw := &SwKit{}
	if err := json.Unmarshal([]byte(raw), sw); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if sw.Lights[0].AutoOffSeconds != 1800 || sw.Outlets[0].AutoOffSeconds != 60 || sw.DimmableLights[0].AutoOffSeconds != 86400 {
		t.Fatalf("AutoOffSeconds not parsed: %+v %+v %+v", sw.Lights, sw.Outlets, sw.DimmableLights)
	}
	if err := sw.Setup(context.Background(), log.New(nil)); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	defer sw.Close()

	// Without the field behaviour is unchanged: the same device types with
	// no period, on an instance with auto-off enabled as in the daemon,
	// switch as before, build no entry and never get a deadline.
	plain := &SwKit{
		Name:           "t",
		FakeDriver:     &drivers.MockIoDriver{},
		Lights:         []LightConfig{{Name: "L1", DigitalOutName: "mock_driver|d_out|1"}},
		Outlets:        []OutletConfig{{Name: "O1", DigitalOutName: "mock_driver|d_out|2"}},
		DimmableLights: []DimmableLightConfig{{Name: "D1", AnalogOutName: "mock_driver|a_out|3"}},
	}
	plain.EnableAutoOff()
	if err := plain.Setup(context.Background(), log.New(nil)); err != nil {
		t.Fatalf("Setup without AutoOffSeconds: %v", err)
	}
	defer plain.Close()
	if n := len(plain.autoOff.entries); n != 0 {
		t.Fatalf("%d auto-off entries without any period", n)
	}
	for _, dev := range []interface {
		Controllable
		GetState() (bool, error)
	}{plain.lights[0], plain.outlets[0], plain.dimmableLights[0]} {
		dev.SetValue(true)
		if on, err := dev.GetState(); err != nil || !on {
			t.Errorf("%s: on = %v, %v after SetValue(true)", dev.Name(), on, err)
		}
		if _, ok := plain.AutoOffDeadline(dev.Name()); ok {
			t.Errorf("%s got a deadline without a period", dev.Name())
		}
		dev.Toggle()
		if on, err := dev.GetState(); err != nil || on {
			t.Errorf("%s: on = %v, %v after Toggle", dev.Name(), on, err)
		}
	}

	out, err := json.Marshal(LightConfig{Name: "L"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "AutoOffSeconds") {
		t.Errorf("zero AutoOffSeconds should be omitted, got %s", out)
	}
}

// Setup runs Preflight first, so a direct caller gets the same error before
// any driver is set up.
func TestSetupRunsPreflightBeforeDrivers(t *testing.T) {
	mock := &drivers.MockIoDriver{}
	sw := &SwKit{
		FakeDriver: mock,
		Lights:     []LightConfig{{Name: "Hall", DigitalOutName: "mock_driver|d_out|1", AutoOffSeconds: -5}},
	}
	err := sw.Setup(context.Background(), log.New(nil))
	if err == nil || !strings.Contains(err.Error(), `light "Hall": AutoOffSeconds -5 out of range`) {
		t.Fatalf("Setup error = %v, want the preflight error naming the light", err)
	}
	if mock.IsReady() {
		t.Error("mock driver was set up despite the preflight failure")
	}
}

func TestConfigProviderAutoOffRoundTrip(t *testing.T) {
	sw := &SwKit{
		Name:           "t",
		Lights:         []LightConfig{{Name: "L1", DigitalOutName: "mock_driver|d_out|1", AutoOffSeconds: 1800}},
		ColorLights:    []ColorLightConfig{{Name: "C1", DigitalOutName: "mock_driver|d_out|9", RgbwOutName: "mock_driver|rgbw_out|9", AutoOffSeconds: 120}},
		DimmableLights: []DimmableLightConfig{{Name: "D1", AnalogOutName: "mock_driver|a_out|3", AutoOffSeconds: 600}},
		Outlets:        []OutletConfig{{Name: "O1", DigitalOutName: "mock_driver|d_out|2", AutoOffSeconds: 60}},
	}
	path := filepath.Join(t.TempDir(), "config.json")
	p := NewConfigProvider(sw, path)

	cfg := p.GetEditableConfig()
	if cfg.Lights[0].AutoOffSeconds != 1800 || cfg.DimmableLights[0].AutoOffSeconds != 600 || cfg.Outlets[0].AutoOffSeconds != 60 {
		t.Fatalf("editable config lost AutoOffSeconds: %+v %+v %+v", cfg.Lights, cfg.DimmableLights, cfg.Outlets)
	}

	// An unrelated edit keeps every value, including the hand-set ColorLight one.
	rev := p.Revision()
	cfg.Lights[0].DisableHomekit = true
	if err := p.SaveConfigIfRevision(cfg, rev); err != nil {
		t.Fatalf("SaveConfigIfRevision: %v", err)
	}
	if sw.Lights[0].AutoOffSeconds != 1800 || sw.DimmableLights[0].AutoOffSeconds != 600 || sw.Outlets[0].AutoOffSeconds != 60 || sw.ColorLights[0].AutoOffSeconds != 120 {
		t.Fatalf("unrelated save changed AutoOffSeconds: %+v %+v %+v %+v", sw.Lights, sw.DimmableLights, sw.Outlets, sw.ColorLights)
	}

	// Editing persists the value; clearing it removes the field from the file.
	cfg = p.GetEditableConfig()
	cfg.Lights[0].AutoOffSeconds = 0
	cfg.Outlets[0].AutoOffSeconds = app.MaxAutoOffSeconds
	if err := p.SaveConfig(cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var onDisk struct {
		Lights      []map[string]any
		Outlets     []map[string]any
		ColorLights []map[string]any
	}
	if err := json.Unmarshal(data, &onDisk); err != nil {
		t.Fatal(err)
	}
	if _, present := onDisk.Lights[0]["AutoOffSeconds"]; present {
		t.Errorf("cleared AutoOffSeconds still written: %v", onDisk.Lights[0])
	}
	if onDisk.Outlets[0]["AutoOffSeconds"] != float64(app.MaxAutoOffSeconds) {
		t.Errorf("outlet AutoOffSeconds on disk = %v, want %d", onDisk.Outlets[0]["AutoOffSeconds"], app.MaxAutoOffSeconds)
	}
	if onDisk.ColorLights[0]["AutoOffSeconds"] != float64(120) {
		t.Errorf("hand-set ColorLight AutoOffSeconds on disk = %v, want 120", onDisk.ColorLights[0]["AutoOffSeconds"])
	}
}

// A config without the field keeps the same editor revision it had before
// the field existed, so in-flight edit sessions are not invalidated by the
// upgrade.
func TestConfigProviderRevisionUnchangedWithoutAutoOff(t *testing.T) {
	sw := &SwKit{Lights: []LightConfig{{Name: "L1", DigitalOutName: "mock_driver|d_out|1"}}}
	p := NewConfigProvider(sw, filepath.Join(t.TempDir(), "config.json"))
	data, err := json.Marshal(p.GetEditableConfig().Lights[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "AutoOffSeconds") {
		t.Errorf("zero AutoOffSeconds is part of the edit JSON: %s", data)
	}
}
