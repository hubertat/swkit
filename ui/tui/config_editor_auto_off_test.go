package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/hubertat/swkit/app"
)

func autoOffEditorConfig() app.EditableConfig {
	return app.EditableConfig{
		Lights:         []app.LightEditConfig{{Name: "Hall", DigitalOutName: "mock|d_out|1", AutoOffSeconds: 1800}},
		DimmableLights: []app.DimmableLightEditConfig{{Name: "Strip", AnalogOutName: "mock|a_out|3", AutoOffSeconds: 600}},
		Outlets:        []app.OutletEditConfig{{Name: "Fan", DigitalOutName: "mock|d_out|2", AutoOffSeconds: 60}},
	}
}

// editAutoOff opens the auto-off field of the given item, replaces the text
// with typed and presses Enter.
func editAutoOff(t *testing.T, ce *ConfigEditor, item configListItemType, mode ConfigMode, field int, typed string) {
	t.Helper()
	ce.setCursorToItem(item, 0)
	ce.mode = mode
	ce.fieldCursor = field
	if !ce.editing {
		ce.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if !ce.editing {
			t.Fatal("Enter on the auto-off field did not open the input")
		}
	}
	ce.textInput.SetValue(typed)
	ce.Update(tea.KeyMsg{Type: tea.KeyEnter})
}

// AC12, TUI editor: the field shows the period in the shared grammar,
// rejects malformed, fractional and out-of-range input keeping the previous
// value and the typed text, accepts both boundaries, and saving persists the
// values; clearing removes the field.
func TestConfigEditorAutoOffField(t *testing.T) {
	provider := &fakeRevisionConfigProvider{cfg: autoOffEditorConfig()}
	ce := newSavingConfigEditor(provider)

	// Shown as a duration in the form and in the list.
	ce.setCursorToItem(configItemLight, 0)
	ce.mode = ConfigModeEditLight
	ce.fieldCursor = lightFieldAutoOff
	if view := ce.viewEditLight(DefaultTheme()); !strings.Contains(view, "Auto off:") || !strings.Contains(view, "30m") {
		t.Errorf("light form does not show the period:\n%s", view)
	}
	ce.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got := ce.textInput.Value(); got != "30m" {
		t.Errorf("input pre-filled with %q, want 30m", got)
	}
	ce.Update(tea.KeyMsg{Type: tea.KeyEsc})
	ce.mode = ConfigModeList
	if list := ce.viewList(DefaultTheme(), 40); !strings.Contains(list, "(off after 30m)") || !strings.Contains(list, "(off after 1m)") {
		t.Errorf("list does not show the periods:\n%s", list)
	}

	for _, bad := range []struct{ in, msg string }{
		{"1.5m", "fractions are not allowed"},
		{"500ms", "the smallest unit is a second"},
		{"-1", "must not be negative"},
		{"86401", "exceeds the maximum of 24h"},
		{"24h1s", "exceeds the maximum of 24h"},
		{"soon", "is not valid"},
	} {
		editAutoOff(t, &ce, configItemLight, ConfigModeEditLight, lightFieldAutoOff, bad.in)
		if !ce.editing || ce.textInput.Value() != bad.in {
			t.Errorf("%q: input closed or text lost (editing %v, text %q)", bad.in, ce.editing, ce.textInput.Value())
		}
		if !strings.Contains(ce.fieldError, bad.msg) {
			t.Errorf("%q: error %q, want %q", bad.in, ce.fieldError, bad.msg)
		}
		if view := ce.viewEditLight(DefaultTheme()); !strings.Contains(flattenView(view), bad.msg) {
			t.Errorf("%q: error not shown next to the field:\n%s", bad.in, view)
		}
		if got := ce.config.Lights[0].AutoOffSeconds; got != 1800 {
			t.Errorf("%q: value changed to %d", bad.in, got)
		}
	}
	if ce.IsDirty() {
		t.Error("rejected input marked the editor dirty")
	}
	// Correcting the typed text commits it.
	editAutoOff(t, &ce, configItemLight, ConfigModeEditLight, lightFieldAutoOff, "1h30m")
	if ce.editing || ce.fieldError != "" || ce.config.Lights[0].AutoOffSeconds != 5400 {
		t.Fatalf("after 1h30m: editing %v error %q value %d", ce.editing, ce.fieldError, ce.config.Lights[0].AutoOffSeconds)
	}

	editAutoOff(t, &ce, configItemDimmableLight, ConfigModeEditDimmableLight, dimmableFieldAutoOff, "24h")
	if got := ce.config.DimmableLights[0].AutoOffSeconds; got != app.MaxAutoOffSeconds {
		t.Errorf("upper boundary: %d", got)
	}
	editAutoOff(t, &ce, configItemOutlet, ConfigModeEditOutlet, outletFieldAutoOff, "")
	if got := ce.config.Outlets[0].AutoOffSeconds; got != 0 {
		t.Errorf("cleared outlet: %d", got)
	}
	if view := ce.viewEditOutlet(DefaultTheme()); !strings.Contains(view, "never") {
		t.Errorf("cleared field not shown as never:\n%s", view)
	}

	// Disable HomeKit moved one row down and still toggles.
	ce.fieldCursor = outletFieldHomekit
	ce.Update(tea.KeyMsg{Type: tea.KeySpace})
	if !ce.config.Outlets[0].DisableHomekit {
		t.Error("space on Disable HomeKit did not toggle it")
	}

	if err := runSave(t, &ce); err != nil {
		t.Fatalf("Save: %v", err)
	}
	saved := provider.saved
	if saved.Lights[0].AutoOffSeconds != 5400 || saved.DimmableLights[0].AutoOffSeconds != app.MaxAutoOffSeconds || saved.Outlets[0].AutoOffSeconds != 0 {
		t.Fatalf("saved %+v %+v %+v", saved.Lights, saved.DimmableLights, saved.Outlets)
	}
	data, err := json.Marshal(saved.Outlets[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "AutoOffSeconds") {
		t.Errorf("cleared value still serialised: %s", data)
	}
}

// AC12: an unrelated save from the TUI editor keeps every period.
func TestConfigEditorUnrelatedSaveKeepsAutoOff(t *testing.T) {
	provider := &fakeRevisionConfigProvider{cfg: autoOffEditorConfig()}
	ce := newSavingConfigEditor(provider)
	ce.config.Lights[0].Name = "Hall 2"
	ce.markDirty()
	if err := runSave(t, &ce); err != nil {
		t.Fatalf("Save: %v", err)
	}
	saved := provider.saved
	if saved.Lights[0].AutoOffSeconds != 1800 || saved.DimmableLights[0].AutoOffSeconds != 600 || saved.Outlets[0].AutoOffSeconds != 60 {
		t.Fatalf("unrelated save changed periods: %+v %+v %+v", saved.Lights, saved.DimmableLights, saved.Outlets)
	}
}

// flattenView joins a rendered box into one line of words, so a wrapped
// message can be searched for.
func flattenView(view string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("│", " ", "╭", " ", "╮", " ", "╰", " ", "╯", " ", "─", " ").Replace(view)), " ")
}
