package swkit

import (
	"context"
	"io"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit/app"
)

// TestConfigSave_ConcurrentWithTickerStart is a -race regression: a save
// through the provider entry point must read only configuration fields of
// the live SwKit, never runtime fields such as sw.ticker, which StartTicker
// assigns without the provider's lock. Schedule-free on purpose: the save
// path is the same with or without schedules.
func TestConfigSave_ConcurrentWithTickerStart(t *testing.T) {
	sw := &SwKit{
		Name:   "test",
		Lights: []LightConfig{{Name: "Lamp", DigitalOutName: "mock_driver|d_out|1"}},
		logger: log.New(io.Discard),
	}
	p, _ := newScheduleProvider(t, sw)
	edit := p.GetEditableConfig()
	edit.Lights[0].Name = "Lamp 2"

	for i := 0; i < 20; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); sw.StartTicker(ctx, time.Hour, 1) }()
		go func() {
			defer wg.Done()
			if err := p.SaveConfig(edit); err != nil {
				t.Error(err)
			}
			_ = p.Revision()
			_ = p.GetEditableConfig()
		}()
		time.Sleep(time.Millisecond)
		cancel()
		wg.Wait()
		reloadTriggered(p)
	}
}

// TestSwKitConfigFileMirrorsSwKit keeps swkitConfigFile in step with the
// exported (configuration) fields of SwKit: same names, types and tags, so
// a field added to SwKit is not silently dropped from saves.
func TestSwKitConfigFileMirrorsSwKit(t *testing.T) {
	st := reflect.TypeOf(SwKit{})
	ft := reflect.TypeOf(swkitConfigFile{})
	var exported []reflect.StructField
	for i := 0; i < st.NumField(); i++ {
		if f := st.Field(i); f.IsExported() {
			exported = append(exported, f)
		}
	}
	if len(exported) != ft.NumField() {
		t.Fatalf("SwKit has %d exported fields, swkitConfigFile %d", len(exported), ft.NumField())
	}
	for _, f := range exported {
		g, ok := ft.FieldByName(f.Name)
		if !ok || g.Type != f.Type || g.Tag != f.Tag {
			t.Errorf("field %s: swkitConfigFile has %v %q, SwKit %v %q", f.Name, g.Type, g.Tag, f.Type, f.Tag)
		}
	}
	// configFileOf copies every field: fill SwKit's exported fields with
	// non-zero values and compare.
	sw := &SwKit{Name: "n", Lights: []LightConfig{{Name: "l"}}, ColorLights: []ColorLightConfig{{Name: "c"}},
		DimmableLights: []DimmableLightConfig{{Name: "d"}}, Outlets: []OutletConfig{{Name: "o"}},
		Buttons: []ButtonConfig{{Name: "b"}}, Scenes: []SceneConfig{{Name: "s"}},
		Location: &app.Location{}, HkPin: "1", HkDirectory: "2", HkAddress: "3", HkDebug: true,
		SshServer: &SshServerConfig{}, WebServer: &WebServerConfig{}, ControlServer: &ControlServerConfig{}, Agent: &AgentConfig{}}
	sv := reflect.ValueOf(sw).Elem()
	for _, f := range exported {
		if f.Type.Kind() == reflect.Ptr && sv.FieldByName(f.Name).IsNil() {
			sv.FieldByName(f.Name).Set(reflect.New(f.Type.Elem()))
		}
	}
	cv := reflect.ValueOf(configFileOf(sw))
	for _, f := range exported {
		if !reflect.DeepEqual(sv.FieldByName(f.Name).Interface(), cv.FieldByName(f.Name).Interface()) {
			t.Errorf("configFileOf does not copy %s", f.Name)
		}
	}
}
