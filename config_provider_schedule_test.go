package swkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/hubertat/swkit/app"
)

// CHG-002 step 1: schedules and Location in the config types and the config
// provider, the save order and backups. Test names carry the AC.

func fptr(v float64) *float64 { return &v }

// scheduleProviderSw is a config with schedules on two states and a Location.
func scheduleProviderSw() *SwKit {
	return &SwKit{
		Name:     "test",
		Location: &app.Location{Latitude: fptr(52.2297), Longitude: fptr(21.0122)},
		Lights:   []LightConfig{{Name: "Porch lamp", DigitalOutName: "mock_driver|d_out|1"}},
		Scenes: []SceneConfig{{
			Name:    "Porch",
			Devices: []string{"Porch lamp"},
			States: []SceneStateConfig{
				{Name: "Off", Actions: []string{"off:Porch lamp"}, Schedules: []app.ScheduleEntry{{At: "23:30"}, {At: "sunrise+15m"}}},
				{Name: "On", Actions: []string{"on:Porch lamp"}, Schedules: []app.ScheduleEntry{
					{At: "sunset-30m", OnlyFromOff: true},
					{At: "06:00", Days: []string{"Mon", "Tue", "Wed", "Thu", "Fri"}},
					{At: "16:00", Date: "12-24"},
				}},
			},
		}},
	}
}

func newScheduleProvider(t *testing.T, sw *SwKit) (*SwKitConfigProvider, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	data, err := marshalWithoutNilIndent(sw)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	return NewConfigProvider(sw, path), path
}

func reloadTriggered(p *SwKitConfigProvider) bool {
	select {
	case <-p.ReloadCh():
		return true
	default:
		return false
	}
}

func readSwKitFile(t *testing.T, path string) *SwKit {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sw SwKit
	if err := json.Unmarshal(data, &sw); err != nil {
		t.Fatalf("saved file does not parse: %v\n%s", err, data)
	}
	return &sw
}

func backupsOf(t *testing.T, path string) []string {
	t.Helper()
	m, err := filepath.Glob(path + ".*")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// Schedules and Location survive GetEditableConfig -> SaveConfig -> the file
// -> json.Unmarshal; entries are stored normalised (At lower-case, weekday
// codes canonical, whitespace trimmed); the editable config is a deep copy.
func TestConfigScheduleAC3_RoundTripKeepsSchedulesAndLocation(t *testing.T) {
	sw := scheduleProviderSw()
	p, path := newScheduleProvider(t, sw)

	edit := p.GetEditableConfig()
	if edit.Location == nil || *edit.Location.Latitude != 52.2297 || *edit.Location.Longitude != 21.0122 {
		t.Fatalf("editable Location = %+v", edit.Location)
	}
	if got := edit.Scenes[0].States[1].Schedules; len(got) != 3 || got[1].Days[4] != "Fri" {
		t.Fatalf("editable schedules = %+v", got)
	}
	// Deep copy: editing the snapshot does not reach the running config.
	edit.Scenes[0].States[1].Schedules[1].Days[0] = "Sun"
	*edit.Location.Latitude = 1
	if sw.Scenes[0].States[1].Schedules[1].Days[0] != "Mon" || *sw.Location.Latitude != 52.2297 {
		t.Fatal("GetEditableConfig aliases the running config")
	}

	edit = p.GetEditableConfig()
	edit.Scenes[0].States[1].Schedules[0] = app.ScheduleEntry{At: " SunSet-30m ", OnlyFromOff: true}
	edit.Scenes[0].States[1].Schedules[1].Days = []string{"mon", " FRI "}
	if err := p.SaveConfig(edit); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	got := readSwKitFile(t, path)
	want := scheduleProviderSw()
	want.Scenes[0].States[1].Schedules[1].Days = []string{"Mon", "Fri"}
	if !reflect.DeepEqual(got.Scenes, want.Scenes) {
		t.Errorf("saved scenes = %+v\nwant %+v", got.Scenes, want.Scenes)
	}
	if !reflect.DeepEqual(got.Location, want.Location) {
		t.Errorf("saved Location = %+v, want %+v", got.Location, want.Location)
	}
	// And the running config holds what was written.
	if !reflect.DeepEqual(sw.Scenes, want.Scenes) || !reflect.DeepEqual(sw.Location, want.Location) {
		t.Error("in-memory config differs from the file after a successful save")
	}
	if !reloadTriggered(p) {
		t.Error("no reload after a successful save")
	}
}

// Latitude 0 / Longitude 0 is a real location and is written; a Location
// with neither coordinate is dropped (omitted from the file).
func TestConfigScheduleAC3_ZeroLocationKeptEmptyLocationOmitted(t *testing.T) {
	p, path := newScheduleProvider(t, &SwKit{Name: "t"})
	edit := p.GetEditableConfig()
	edit.Location = &app.Location{Latitude: fptr(0), Longitude: fptr(0)}
	if err := p.SaveConfig(edit); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if !strings.Contains(string(data), `"Latitude": 0`) || !strings.Contains(string(data), `"Longitude": 0`) {
		t.Fatalf("0,0 location not written:\n%s", data)
	}
	edit = p.GetEditableConfig()
	edit.Location = &app.Location{}
	if err := p.SaveConfig(edit); err != nil {
		t.Fatal(err)
	}
	data, _ = os.ReadFile(path)
	if strings.Contains(string(data), "Location") {
		t.Fatalf("empty Location written:\n%s", data)
	}
}

// An explicit empty Days list is rejected before anything is written: with
// omitempty it would otherwise come back as "every day".
func TestConfigScheduleAC3_EmptyDaysRejectedBeforeMarshal(t *testing.T) {
	sw := scheduleProviderSw()
	p, path := newScheduleProvider(t, sw)
	before, _ := os.ReadFile(path)
	rev := p.Revision()

	edit := p.GetEditableConfig()
	edit.Scenes[0].States[1].Schedules[1].Days = []string{}
	marshalled := false
	orig := configMarshal
	t.Cleanup(func() { configMarshal = orig })
	configMarshal = func(v any) ([]byte, error) { marshalled = true; return orig(v) }

	err := p.SaveConfig(edit)
	if err == nil || !strings.Contains(err.Error(), "Days is empty") {
		t.Fatalf("SaveConfig error = %v, want the empty Days error", err)
	}
	if marshalled {
		t.Error("the config was marshalled despite the invalid schedule")
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("file changed")
	}
	if p.Revision() != rev || reloadTriggered(p) {
		t.Error("revision changed or reload triggered")
	}
	if len(backupsOf(t, path)) != 0 {
		t.Error("a backup was written for a rejected save")
	}

	// The same entry through JSON: "Days": [] decodes as an empty list and
	// is rejected, it does not become every day.
	var e app.ScheduleEntry
	if err := json.Unmarshal([]byte(`{"At":"06:00","Days":[]}`), &e); err != nil {
		t.Fatal(err)
	}
	if e.Days == nil {
		t.Fatal("Days: [] decoded as nil")
	}
	if c := app.CloneScheduleEntries([]app.ScheduleEntry{e}); c[0].Days == nil {
		t.Fatal("CloneScheduleEntries turned an empty Days into nil")
	}
	if c := (app.EditableConfig{Scenes: []app.SceneEditConfig{{States: []app.SceneStateEditConfig{{Schedules: []app.ScheduleEntry{e}}}}}}).Clone(); c.Scenes[0].States[0].Schedules[0].Days == nil {
		t.Fatal("EditableConfig.Clone turned an empty Days into nil")
	}
}

// AC3: for a schedule-free input the new provider writes exactly the bytes
// the pre-change provider wrote.
//
// testdata/config_save_golden_main.json was produced from main at ea1a1ad
// (before CHG-001 and CHG-002): `git archive main` into a scratch directory,
// a test added there in package swkit that json.Unmarshal's
// testdata/config_save_golden_input.json into a SwKit, writes the input to a
// temp config.json, runs NewConfigProvider(sw, path).SaveConfig(
// p.GetEditableConfig()) and copies the written config.json to the golden
// path; run with `go test -run TestGenerateGolden .` in that directory. This
// test does the same with the current provider.
func TestConfigSaveAC3_ByteIdenticalToPreChangeGolden(t *testing.T) {
	in, err := os.ReadFile("testdata/config_save_golden_input.json")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/config_save_golden_main.json")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, in, 0644); err != nil {
		t.Fatal(err)
	}
	sw := &SwKit{}
	if err := json.Unmarshal(in, sw); err != nil {
		t.Fatal(err)
	}
	p := NewConfigProvider(sw, path)
	if err := p.SaveConfig(p.GetEditableConfig()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("saved file differs from the pre-change golden file:\n%s", got)
	}
}

// saveFailureCase injects a failure into one save stage.
func testSaveFailureKeepsState(t *testing.T, inject func(t *testing.T)) {
	sw := scheduleProviderSw()
	p, path := newScheduleProvider(t, sw)
	before, _ := os.ReadFile(path)
	rev := p.Revision()
	snapshot := p.GetEditableConfig()

	edit := p.GetEditableConfig()
	edit.Lights[0].Name = "Changed"
	edit.Location = &app.Location{Latitude: fptr(10), Longitude: fptr(20)}
	edit.Scenes[0].States[0].Schedules = nil
	inject(t)
	if err := p.SaveConfig(edit); err == nil {
		t.Fatal("SaveConfig succeeded despite the injected failure")
	}
	if p.Revision() != rev {
		t.Error("revision changed after a failed save")
	}
	if got := p.GetEditableConfig(); !reflect.DeepEqual(got, snapshot) {
		t.Errorf("in-memory editable config changed after a failed save:\n%+v\nwant %+v", got, snapshot)
	}
	if reloadTriggered(p) {
		t.Error("reload triggered after a failed save")
	}
	backups := backupsOf(t, path)
	if len(backups) != 1 {
		t.Fatalf("backups = %v, want one", backups)
	}
	if b, _ := os.ReadFile(backups[0]); !bytes.Equal(b, before) {
		t.Error("backup does not hold the previous content")
	}
}

func TestConfigSaveAC3_MarshalFailureChangesNothing(t *testing.T) {
	testSaveFailureKeepsState(t, func(t *testing.T) {
		orig := configMarshal
		t.Cleanup(func() { configMarshal = orig })
		configMarshal = func(any) ([]byte, error) { return nil, errors.New("injected marshal failure") }
	})
}

func TestConfigSaveAC3_WriteFailureChangesNothing(t *testing.T) {
	testSaveFailureKeepsState(t, func(t *testing.T) {
		orig := configWriteFile
		t.Cleanup(func() { configWriteFile = orig })
		configWriteFile = func(string, []byte, os.FileMode) error { return errors.New("injected write failure") }
	})
}

// A write that truncates the file and fails, then a retry within the same
// second: the first backup still holds the intact content and the retry's
// backup gets another name (it holds the damaged file).
func TestConfigSaveAC3_BackupNotOverwrittenByRetrySameSecond(t *testing.T) {
	sw := scheduleProviderSw()
	p, path := newScheduleProvider(t, sw)
	intact, _ := os.ReadFile(path)

	fixed := time.Date(2026, 11, 30, 12, 0, 0, 0, time.Local)
	origNow, origWrite := backupNow, configWriteFile
	t.Cleanup(func() { backupNow, configWriteFile = origNow, origWrite })
	backupNow = func() time.Time { return fixed }
	configWriteFile = func(name string, data []byte, perm os.FileMode) error {
		if err := os.WriteFile(name, data[:len(data)/3], perm); err != nil {
			return err
		}
		return errors.New("injected failure after truncation")
	}

	edit := p.GetEditableConfig()
	edit.Lights[0].Name = "Changed"
	for i := 0; i < 2; i++ {
		if err := p.SaveConfig(edit); err == nil {
			t.Fatalf("save %d succeeded", i+1)
		}
	}
	base := path + "." + fixed.Format("2006-01-02_15-04-05")
	first, err := os.ReadFile(base)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, intact) {
		t.Error("first backup was overwritten: it no longer holds the intact config")
	}
	second, err := os.ReadFile(base + "-2")
	if err != nil {
		t.Fatalf("retry's backup: %v (backups: %v)", err, backupsOf(t, path))
	}
	if bytes.Equal(second, intact) {
		t.Error("retry's backup should hold the damaged file")
	}
	if n := len(backupsOf(t, path)); n != 2 {
		t.Errorf("%d backups, want 2", n)
	}
}

// A location-only edit changes the revision; so does a schedule-only edit.
func TestConfigRevisionAC3_LocationOnlyEditChangesRevision(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(sw *SwKit)
	}{
		{"latitude", func(sw *SwKit) { *sw.Location.Latitude = 50 }},
		{"location removed", func(sw *SwKit) { sw.Location = nil }},
		{"location added", func(sw *SwKit) { sw.Location = &app.Location{Latitude: fptr(0), Longitude: fptr(0)} }},
		{"schedule at", func(sw *SwKit) { sw.Scenes[0].States[0].Schedules[0].At = "23:31" }},
		{"schedule days", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[1].Days[0] = "Sat" }},
		{"schedule only-from-off", func(sw *SwKit) { sw.Scenes[0].States[1].Schedules[0].OnlyFromOff = false }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sw := scheduleProviderSw()
			if tc.name == "location added" {
				sw.Location = nil
			}
			p := NewConfigProvider(sw, filepath.Join(t.TempDir(), "config.json"))
			before := p.Revision()
			tc.mutate(sw)
			if p.Revision() == before {
				t.Errorf("revision unchanged by %s", tc.name)
			}
		})
	}

	// And through the editor path: a save that only changes the Location
	// succeeds and moves the revision.
	sw := scheduleProviderSw()
	p, _ := newScheduleProvider(t, sw)
	rev := p.Revision()
	edit := p.GetEditableConfig()
	edit.Location = &app.Location{Latitude: fptr(50.06), Longitude: fptr(19.94)}
	if err := p.SaveConfigIfRevision(edit, rev); err != nil {
		t.Fatal(err)
	}
	if p.Revision() == rev {
		t.Error("revision unchanged after a location-only save")
	}
}

// A save through a symlinked config path updates the target and leaves the
// link in place; an existing config keeps its inode and mode.
func TestConfigSaveAC3_SymlinkInodeAndModeKept(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "real.json")
	link := filepath.Join(dir, "config.json")
	sw := scheduleProviderSw()
	data, _ := marshalWithoutNilIndent(sw)
	if err := os.WriteFile(target, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(target, 0640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	infoBefore, _ := os.Stat(target)
	inoBefore := infoBefore.Sys().(*syscall.Stat_t).Ino

	p := NewConfigProvider(sw, link)
	edit := p.GetEditableConfig()
	edit.Lights[0].Name = "Changed"
	edit.Scenes[0].Devices = []string{"Changed"}
	for i := range edit.Scenes[0].States {
		for j, a := range edit.Scenes[0].States[i].Actions {
			edit.Scenes[0].States[i].Actions[j] = strings.Replace(a, "Porch lamp", "Changed", 1)
		}
	}
	if err := p.SaveConfig(edit); err != nil {
		t.Fatal(err)
	}
	li, err := os.Lstat(link)
	if err != nil || li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config path is no longer a symlink: %v %v", li, err)
	}
	if got := readSwKitFile(t, target); got.Lights[0].Name != "Changed" {
		t.Errorf("target not updated: %+v", got.Lights)
	}
	infoAfter, _ := os.Stat(target)
	if ino := infoAfter.Sys().(*syscall.Stat_t).Ino; ino != inoBefore {
		t.Errorf("inode changed: %d -> %d", inoBefore, ino)
	}
	if infoAfter.Mode().Perm() != 0640 {
		t.Errorf("mode = %v, want 0640", infoAfter.Mode().Perm())
	}
}
