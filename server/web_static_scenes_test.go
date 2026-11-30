package server

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestSceneStudioParseScheduleAtSharedCases runs the Scene Studio's
// parseScheduleAt (server/web_static/scenes.js) under node against the case
// table that app.TestParseScheduleAtSharedCases pins ParseScheduleAt to: the
// JavaScript must accept exactly what Go accepts, with the same value
// (review finding 2: "sunset+.5h" or "sunset+1800s" must not be lost when
// an entry is opened in the editor).
func TestSceneStudioParseScheduleAtSharedCases(t *testing.T) {
	fn := extractJSFunction(t, "web_static/scenes.js", "parseScheduleAt")
	data, err := os.ReadFile("../app/testdata/schedule_at_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		In            string `json:"in"`
		Event         string `json:"event"`
		Hour          int    `json:"hour"`
		Minute        int    `json:"minute"`
		OffsetMinutes int    `json:"offset_minutes"`
		Error         string `json:"error"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	var ins []string
	for _, c := range cases {
		ins = append(ins, c.In)
	}
	in, _ := json.Marshal(ins)
	out := runNode(t, fn+"\nconsole.log(JSON.stringify("+string(in)+".map(parseScheduleAt)));")
	var got []*struct {
		Kind     string  `json:"kind"`
		HH       int     `json:"hh"`
		MM       int     `json:"mm"`
		OffsetMs float64 `json:"offsetMs"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("node output %q: %v", out, err)
	}
	if len(got) != len(cases) {
		t.Fatalf("%d results for %d cases", len(got), len(cases))
	}
	for i, c := range cases {
		g := got[i]
		switch {
		case c.Error != "":
			if g != nil {
				t.Errorf("parseScheduleAt(%q) = %+v, Go rejects it: %s", c.In, *g, c.Error)
			}
		case g == nil:
			t.Errorf("parseScheduleAt(%q) = null, Go accepts it as %s", c.In, c.Event)
		case g.Kind != c.Event:
			t.Errorf("parseScheduleAt(%q) kind %q, Go %q", c.In, g.Kind, c.Event)
		case c.Event == "clock" && (g.HH != c.Hour || g.MM != c.Minute):
			t.Errorf("parseScheduleAt(%q) = %02d:%02d, Go %02d:%02d", c.In, g.HH, g.MM, c.Hour, c.Minute)
		case c.Event != "clock" && g.OffsetMs != float64(c.OffsetMinutes)*60000:
			t.Errorf("parseScheduleAt(%q) offset %vms, Go %d min", c.In, g.OffsetMs, c.OffsetMinutes)
		}
	}
}

// TestSceneStudioParseScheduleFilterSharedCases runs the Scene Studio's
// parseScheduleDays and parseScheduleDate under node against the table
// app.TestParseScheduleFilterSharedCases pins the Go parsers to: the
// editor must read exactly the days and dates Go reads (review 2, finding
// 1: "ſun", which Go's case folding accepts as Sunday, was dropped when
// only the guard was edited).
func TestSceneStudioParseScheduleFilterSharedCases(t *testing.T) {
	days := extractJSFunction(t, "web_static/scenes.js", "parseScheduleDays")
	date := extractJSFunction(t, "web_static/scenes.js", "parseScheduleDate")
	data, err := os.ReadFile("../app/testdata/schedule_filter_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases struct {
		Days []struct {
			In    []string `json:"in"`
			Days  string   `json:"days"`
			Error string   `json:"error"`
		} `json:"days"`
		Dates []struct {
			In    string `json:"in"`
			Date  string `json:"date"`
			Error string `json:"error"`
		} `json:"dates"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	out := runNode(t, days+date+`
const t = `+string(data)+`;
const pad = (n, w) => String(n).padStart(w, '0');
console.log(JSON.stringify({
  days: t.days.map(c => { const r = parseScheduleDays(c.in); return r === null ? null : r.wd.join(','); }),
  dates: t.dates.map(c => { const r = parseScheduleDate(c.in); return r === null ? null : r.none ? '' : (r.y === null ? '' : pad(r.y, 4) + '-') + pad(r.m, 2) + '-' + pad(r.d, 2); }),
}));`)
	var got struct {
		Days  []*string `json:"days"`
		Dates []*string `json:"dates"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("node output %q: %v", out, err)
	}
	if len(got.Days) != len(cases.Days) || len(got.Dates) != len(cases.Dates) {
		t.Fatalf("%d/%d results for %d/%d cases", len(got.Days), len(got.Dates), len(cases.Days), len(cases.Dates))
	}
	for i, c := range cases.Days {
		g := got.Days[i]
		switch {
		case c.Error != "" && g != nil:
			t.Errorf("parseScheduleDays(%q) = %q, Go rejects it: %s", c.In, *g, c.Error)
		case c.Error == "" && g == nil:
			t.Errorf("parseScheduleDays(%q) = null, Go accepts it as %q", c.In, c.Days)
		case c.Error == "" && *g != c.Days:
			t.Errorf("parseScheduleDays(%q) = %q, Go %q", c.In, *g, c.Days)
		}
	}
	for i, c := range cases.Dates {
		g := got.Dates[i]
		switch {
		case c.Error != "" && g != nil:
			t.Errorf("parseScheduleDate(%q) = %q, Go rejects it: %s", c.In, *g, c.Error)
		case c.Error == "" && g == nil:
			t.Errorf("parseScheduleDate(%q) = null, Go accepts it as %q", c.In, c.Date)
		case c.Error == "" && *g != c.Date:
			t.Errorf("parseScheduleDate(%q) = %q, Go %q", c.In, *g, c.Date)
		}
	}
}

// runScenesScenario runs scenario (the body of an async function with the
// harness helpers T in scope, see testdata/scenes_dom.js) against the real
// web_static/scenes.js under node, and decodes what it returns into out.
// Skipped when node is not installed.
func runScenesScenario(t *testing.T, scenario string, out any) {
	t.Helper()
	runDOMScenario(t, "web_static/scenes.js", scenesFixture+scenario, out)
}

// runDOMScenario runs scenario against the script under the stub DOM.
func runDOMScenario(t *testing.T, script, scenario string, out any) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	path := filepath.Join(t.TempDir(), "scenario.js")
	if err := os.WriteFile(path, []byte(scenario), 0644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	res, err := exec.CommandContext(ctx, node, "testdata/scenes_dom.js", script, path).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, res)
	}
	if err := json.Unmarshal(res, out); err != nil {
		t.Fatalf("scenario output %q: %v", res, err)
	}
}

// scenesFixture is the scenario prelude: a config with one scene whose
// "On" state has a hand-written sun entry, the config edit API (GET and a
// POST that records the payload and answers ok) and the preview API
// (answered by T.preview, which tests replace).
const scenesFixture = `
const cfg = {
  Lights: [{ Name: 'Porch lamp', DigitalOutName: 'mock_driver|d_out|1' }],
  Location: { Latitude: 52.2297, Longitude: 21.0122 },
  Scenes: [{
    Name: 'Porch', Devices: ['Porch lamp'],
    States: [
      { Name: 'Off', Actions: ['off:Porch lamp'] },
      { Name: 'On', Actions: ['on:Porch lamp'], Schedules: [{ At: 'sunset+.5h', Days: ['Mon', 'Fri'] }, { At: '06:00' }] },
    ],
  }],
};
T.config = cfg;
T.revision = 'r1';
T.preview = function (q) {
  return { status: 200, body: { occurrences: ['2026-11-30T16:12:00+01:00'], zone: 'CET', now: '2026-11-30T10:00:00+01:00' } };
};
T.route = async function (req) {
  if (req.url === '/api/config/edit' && req.method === 'GET') {
    return { body: { config: JSON.parse(JSON.stringify(T.config)), meta: { output_device_names: ['Porch lamp', 'Porch'] }, revision: T.revision } };
  }
  if (req.url === '/api/config/edit' && req.method === 'POST') { T.config = req.body.config; T.revision += '+'; return { body: { ok: true } }; }
  if (req.url.indexOf('/api/schedule/preview?') === 0) {
    // A refresh loop would never end; stop answering after 100 previews.
    if (T.gets('/api/schedule/preview').length > 100) throw new Error('preview request cap reached');
    return T.preview(new URLSearchParams(req.url.split('?')[1]));
  }
  return { status: 404, body: {} };
};
T.open = async function () {
  T.render();
  await T.settle();
  // Select the "On" state.
  T.byText('button', 'On').filter(b => b.className.indexOf('ss-state') >= 0)[0].click();
  await T.settle();
};
// seg returns the selected option of a segmented control; pick selects one.
T.seg = (label, scope) => { const b = T.one('[aria-label="' + label + '"]', scope || T.dialog()).querySelector('[aria-checked="true"]'); return b ? b.textContent : null; };
T.pick = async (label, option, scope) => { T.button(option, T.one('[aria-label="' + label + '"]', scope || T.dialog())).click(); await T.settle(); };
T.dlgState = function () {
  const d = T.dialog();
  if (!d) return null;
  const ok = T.all('button', d).filter(b => b.className.indexOf('primary') >= 0)[0];
  const errs = T.all('.ss-field-err', d).filter(e => !e.hidden).map(e => e.textContent);
  const prev = T.one('.ss-sched-preview', d);
  return { okDisabled: ok.disabled, errors: errs, preview: prev.textContent, code: T.one('code.ss-code', d) ? T.all('code', d).map(c => c.textContent).join('|') : '',
    mode: T.seg('Time'), offset: (T.one('input[aria-label="Offset"]', d) || {}).value, text: d.textContent };
};
T.entries = () => T.config && window.swkitScenes && T._entries ? T._entries() : null;
// openEntry opens the schedule dialog of the state's entry i.
T.openEntry = async function (i) {
  T.all('.ss-sched-main')[i].click();
  await T.settle();
  return T.dialog();
};
`

// Review finding 2(a): the offset field is validated on input and on
// commit, and one result drives the error, the preview and Save: typing an
// invalid "20s" after choosing 30 min disables Save, and committing never
// saves the previous value.
func TestSceneStudioScheduleDialogOffsetValidated(t *testing.T) {
	var out struct {
		Typed, Fixed, Unsent map[string]any
		AddedBad, Saved      []map[string]any
		Rows                 int
	}
	runScenesScenario(t, `
await T.open();
const rows0 = T.all('.ss-sched-main').length;
T.button('Add a time').click(); await T.settle();
await T.pick('Time', 'Sunset');
T.button('30 min', T.dialog()).click(); await T.settle();
const off = T.one('input[aria-label="Offset"]', T.dialog());
T.type(off, '20s'); await T.sleep(300);
const typed = T.dlgState();
T.button('Add', T.dialog()).click(); await T.settle();
// Visible value set without an input event, then committed.
T.type(off, '45m'); off.value = '20s';
const okBtn = T.all('button', T.dialog()).filter(b => b.className.indexOf('primary') >= 0)[0];
okBtn.dispatchEvent(new Event('click', { bubbles: true })); await T.settle();
const unsent = T.dlgState();
const rowsAfterBad = T.all('.ss-sched-main').length;
T.type(off, '1800s'); await T.sleep(300);
const fixed = T.dlgState();
T.button('Add', T.dialog()).click(); await T.settle();
T.button('Save & apply').click(); await T.sleep(50);
const posts = T.posts('/api/config/edit');
return { typed: typed, unsent: unsent, fixed: fixed, rows: rowsAfterBad - rows0,
  saved: posts.length ? posts[0].config.Scenes[0].States[1].Schedules : [] };
`, &out)
	if out.Typed["okDisabled"] != true || len(out.Typed["errors"].([]any)) == 0 || out.Typed["preview"] != "" {
		t.Errorf("after typing 20s: %v, want Save disabled, an error and no preview", out.Typed)
	}
	if out.Unsent["okDisabled"] != true || out.Rows != 0 {
		t.Errorf("committing an invalid visible offset: dialog %v, %d entries added, want none", out.Unsent, out.Rows)
	}
	if out.Fixed["okDisabled"] != false || len(out.Fixed["errors"].([]any)) != 0 || !strings.Contains(out.Fixed["preview"].(string), "16:12") {
		t.Errorf("after typing 1800s: %v, want Save enabled, no error, a preview", out.Fixed)
	}
	if len(out.Saved) != 3 || out.Saved[2]["At"] != "sunset-30m" {
		t.Errorf("saved schedules %v, want a third entry sunset-30m", out.Saved)
	}
}

// Review finding 2(b): an entry written in another accepted form opens with
// its trigger ("sunset+.5h": sunset, after, 30m), is kept verbatim when
// saved unchanged, and is sent back as written when only its guard changes. An At the
// editor cannot decode is shown as written and Save stays disabled until it
// is replaced; it is never turned into 18:00.
func TestSceneStudioScheduleDialogKeepsHandWrittenEntries(t *testing.T) {
	var out struct {
		Opened              map[string]any
		Unchanged           bool
		Guarded             []map[string]any
		Raw, RawGuard, Repl map[string]any
		RawKept             []map[string]any
	}
	runScenesScenario(t, `
await T.open();
const st = () => T.posts('/api/config/edit');
let dlg = await T.openEntry(0);
const opened = T.dlgState(); opened.dir = T.seg('Offset');
T.button('Save', dlg).click(); await T.settle();
const unchanged = window.swkitScenes.hasUnsavedChanges();

// Change only the guard.
dlg = await T.openEntry(0);
T.change(T.one('input[type="checkbox"]', dlg), undefined); T.one('input[type="checkbox"]', dlg).checked = true;
T.change(T.one('input[type="checkbox"]', dlg));
T.button('Save', dlg).click(); await T.settle();
T.button('Save & apply').click(); await T.sleep(50);
const guarded = st().length ? st()[st().length - 1].config.Scenes[0].States[1].Schedules : null;

// An At this editor cannot decode.
T.config.Scenes[0].States[1].Schedules = [{ At: 'sunset+1d', Days: ['Mon'] }];
window.swkitScenes.discardSilently(); T.root.textContent = '';
await T.open();
dlg = await T.openEntry(0);
const raw = T.dlgState();
T.one('input[type="checkbox"]', dlg).checked = true; T.change(T.one('input[type="checkbox"]', dlg));
const rawGuard = T.dlgState();
T.button('Save', dlg).click(); await T.settle();
const rawKept = T.dialog() ? null : 'closed';
T.button('Cancel', dlg).click(); await T.settle();
dlg = await T.openEntry(0);
await T.pick('Time', 'Clock');
const repl = T.dlgState();
return { opened: opened, unchanged: unchanged, guarded: guarded, raw: raw, rawGuard: rawGuard, repl: repl,
  rawKept: [{ closedOnSave: rawKept }] };
`, &out)
	if out.Opened["mode"] != "Sunset" || out.Opened["dir"] != "After" || out.Opened["offset"] != "30m" || out.Opened["okDisabled"] != false {
		t.Errorf("sunset+.5h opened as %v, want Sunset, After, 30m, Save enabled", out.Opened)
	}
	if out.Unchanged {
		t.Errorf("saving the entry unchanged made the editor dirty, want the loaded entry kept verbatim")
	}
	if b, _ := json.Marshal(out.Guarded); len(out.Guarded) != 2 ||
		string(b) != `[{"At":"sunset+.5h","Days":["Mon","Fri"],"OnlyFromOff":true},{"At":"06:00"}]` {
		t.Errorf("guard changed: %s, want the entry as loaded (sunset+.5h, Mon, Fri) with OnlyFromOff", b)
	}
	if out.Raw["okDisabled"] != true || !strings.Contains(out.Raw["code"].(string), "sunset+1d") || out.Raw["mode"] != nil {
		t.Errorf("undecodable At: %v, want it shown as written, no mode chosen, Save disabled", out.Raw)
	}
	if out.RawGuard["okDisabled"] != true || out.RawKept[0]["closedOnSave"] != nil {
		t.Errorf("undecodable At after a guard change: %v (%v), want Save still disabled", out.RawGuard, out.RawKept)
	}
	if out.Repl["mode"] != "Clock" || out.Repl["okDisabled"] != false {
		t.Errorf("after choosing Clock: %v, want an explicit replacement allowed", out.Repl)
	}
}

// Review 2, finding 1: a part of an entry the user did not change is sent
// back exactly as loaded, and a Days list or Date the editor cannot decode
// in full is never saved as the part it could read. Editing only the guard
// of {"At":"sunset+.5h","Days":["Mon","ſun"]} (Go reads "ſun" as Sunday)
// keeps Sunday; a list with an unknown or repeated day is shown as written
// and blocks Save until the days are chosen again.
func TestSceneStudioScheduleDialogUntouchedPartsVerbatim(t *testing.T) {
	var out struct {
		OpenedDays                    []string
		RawDisabled, RawGuardDisabled bool
		RawText                       string
		ReplacedEnabled, DupDisabled  bool
		Saved                         []map[string]any
	}
	runScenesScenario(t, `
T.config.Scenes[0].States[1].Schedules = [
  { At: 'sunset+.5h', Days: ['Mon', '\u017fun'] },
  { At: ' 07:05 ', Date: ' 12-24 ' },
  { At: 'SUNRISE+1800s', Days: ['\u0085mon', ' SUN'] },
  { At: 'dusk', Days: ['Mon', 'Funday'] },
  { At: 'dawn', Days: ['Tue', 'tue'] },
];
await T.open();
const guardOnly = async (i) => {
  const dlg = await T.openEntry(i);
  const box = T.one('input[type="checkbox"]', dlg); box.checked = true; T.change(box);
  return dlg;
};
const pressed = dlg => T.all('button', T.one('[aria-label="Weekdays"]', dlg)).filter(b => b.getAttribute('aria-pressed') === 'true').map(b => b.textContent);
// 0: only the guard.
let dlg = await T.openEntry(0);
const openedDays = pressed(dlg);
T.button('Cancel', dlg).click(); await T.settle();
dlg = await guardOnly(0);
T.button('Save', dlg).click(); await T.settle();
// 1: only the guard, with a Date and an At written with spaces.
dlg = await guardOnly(1);
T.button('Save', dlg).click(); await T.settle();
// 2: only the time.
dlg = await T.openEntry(2);
await T.pick('Time', 'Clock');
T.change(T.byLabel('Time of day', dlg), '08:00'); await T.settle();
T.button('Save', dlg).click(); await T.settle();
// 3: a list with an unknown day: shown as written, Save blocked, also after
// a guard change, until the days are chosen again.
dlg = await T.openEntry(3);
const rawDisabled = T.dlgState().okDisabled;
const rawText = T.dlgState().text;
const box = T.one('input[type="checkbox"]', dlg); box.checked = true; T.change(box); await T.settle();
const rawGuardDisabled = T.dlgState().okDisabled;
T.button('Save', dlg).click(); await T.settle();
await T.pick('Days', 'Weekdays');
const replacedEnabled = !T.dlgState().okDisabled;
T.button('Save', dlg).click(); await T.settle();
// 4: a repeated day: blocked; Cancel keeps it.
dlg = await guardOnly(4);
const dupDisabled = T.dlgState().okDisabled;
T.button('Cancel', dlg).click(); await T.settle();
T.button('Save & apply').click(); await T.sleep(50);
const posts = T.posts('/api/config/edit');
return { openedDays: openedDays, rawDisabled: rawDisabled, rawText: rawText, rawGuardDisabled: rawGuardDisabled,
  replacedEnabled: replacedEnabled, dupDisabled: dupDisabled,
  saved: posts.length ? posts[posts.length - 1].config.Scenes[0].States[1].Schedules : null };
`, &out)
	if strings.Join(out.OpenedDays, ",") != "Mon,Sun" {
		t.Errorf("Mon, ſun opened with %v selected, want Mon and Sun", out.OpenedDays)
	}
	if !out.RawDisabled || !out.RawGuardDisabled || !strings.Contains(out.RawText, `["Mon","Funday"]`) {
		t.Errorf("partly undecodable Days: Save disabled %v, after a guard change %v, text %q; want it shown as written and Save disabled",
			out.RawDisabled, out.RawGuardDisabled, out.RawText)
	}
	if !out.ReplacedEnabled || !out.DupDisabled {
		t.Errorf("explicit replacement enabled Save: %v; repeated day disabled Save: %v; want both", out.ReplacedEnabled, out.DupDisabled)
	}
	want := `[{"At":"sunset+.5h","Days":["Mon","ſun"],"OnlyFromOff":true},` +
		`{"At":" 07:05 ","Date":" 12-24 ","OnlyFromOff":true},` +
		`{"At":"08:00","Days":["mon"," SUN"]},` +
		`{"At":"dusk","Days":["Mon","Tue","Wed","Thu","Fri"],"OnlyFromOff":true},` +
		`{"At":"dawn","Days":["Tue","tue"]}]`
	var wantV, gotV any
	json.Unmarshal([]byte(want), &wantV)
	b, _ := json.Marshal(out.Saved)
	json.Unmarshal(b, &gotV)
	if !reflect.DeepEqual(gotV, wantV) {
		t.Errorf("saved schedules\n %s\nwant\n %s", b, want)
	}
}

// Review 2, finding 5: committing the typed offset when focus leaves the
// field (its change event) must not replace the control being pressed.
// Pressing "At sunset" with an invalid offset typed applies on the first
// press (pointer-down, change and blur on the field, then click), and so
// does pressing "After" when the field's value changed without an input
// event.
func TestSceneStudioScheduleDialogPressAfterTypedOffset(t *testing.T) {
	var out struct {
		Clicked, Clicked2    bool
		Dir, Dir2, Offset2   string
		OkDisabled, ErrShown bool
		SameButtons          bool
	}
	runScenesScenario(t, `
await T.open();
T.button('Add a time').click(); await T.settle();
await T.pick('Time', 'Sunset');
const dlg = T.dialog();
const off = T.one('input[aria-label="Offset"]', dlg);
T.type(off, '20s'); await T.settle();
const atBtn = T.button('At sunset', dlg);
const clicked = T.press(atBtn); await T.settle();
const st = T.dlgState();
const dir = T.seg('Offset');
// The field's value changes without an input event; pressing After commits
// it on blur and still lands.
await T.pick('Offset', 'Before');
off.focus(); off.value = '25m';
const afterBtn = T.button('After', T.one('[aria-label="Offset"]', dlg));
const clicked2 = T.press(afterBtn); await T.settle();
return { clicked: clicked, dir: dir, okDisabled: st.okDisabled, errShown: st.errors.length > 0,
  clicked2: clicked2, dir2: T.seg('Offset'), offset2: T.dlgState().offset,
  sameButtons: dlg.contains(atBtn) && dlg.contains(afterBtn) };
`, &out)
	if !out.Clicked || out.Dir != "At sunset" || out.OkDisabled || out.ErrShown {
		t.Errorf("press At sunset with 20s typed: clicked %v, direction %q, Save disabled %v, error shown %v; want the press applied, Save enabled, no error",
			out.Clicked, out.Dir, out.OkDisabled, out.ErrShown)
	}
	if !out.Clicked2 || out.Dir2 != "After" || out.Offset2 != "25m" {
		t.Errorf("press After with 25m set without input: clicked %v, direction %q, offset %q; want After, 25m", out.Clicked2, out.Dir2, out.Offset2)
	}
	if !out.SameButtons {
		t.Error("refresh replaced the direction buttons, want them updated in place")
	}
}

// Review 2, finding 7: an unnamed state is "State <n>", n its 1-based
// position, everywhere (app.SceneStateLabel, the control page). Here the
// Scene Studio: the scene card's and the device picker's live state, the
// "only from" pill and the guard text name unnamed first and second states
// "State 1" and "State 2", and a state added to a two-state scene is named
// after its position ("State 3").
func TestSceneStudioUnnamedStatesLabelled(t *testing.T) {
	var out struct {
		Card, TileAt1, TileAt0, Pill, Guard, Live string
		Added                                     []string
	}
	runScenesScenario(t, `
T.config.Scenes[0].States[0].Name = '';
T.config.Scenes[0].States[1].Name = '';
T.config.Scenes[0].States[1].Schedules = [{ At: '06:30', OnlyFromOff: true }];
const live = idx => ({ devices: [{ name: 'Porch', type: 'scene', is_healthy: true, scene_state_names: ['', ''], scene_state_index: idx,
  schedule_next_local: '2026-11-30T16:12:00+01:00', schedule_next_in_ms: 3600000, schedule_next_state: 'State 1' }] });
T.render(live(1)); await T.settle();
T.all('.ss-state').filter(b => !b.classList.contains('add'))[1].click(); await T.settle();
T.render(live(1)); await T.settle();
const card = T.one('[data-live-scene]').textContent;
const pill = T.one('.ss-pill.only').textContent;
const liveSched = T.one('[data-live-sched]').textContent;
let dlg = await T.openEntry(0);
const guard = dlg.textContent;
T.button('Cancel', dlg).click(); await T.settle();
T.button('New scene').click(); await T.settle();
T.render(live(1)); await T.settle();
const tile = () => T.one('[data-live-tile="Porch"]', T.dialog()).querySelector('.ss-ptile-now').textContent;
const at1 = tile();
T.render(live(undefined)); await T.settle();
const at0 = tile();
T.button('Cancel', T.dialog()).click(); await T.settle();
T.byLabel('Add state').click(); await T.settle();
return { card: card, pill: pill, guard: guard, live: liveSched, tileAt1: at1, tileAt0: at0,
  added: T.all('.ss-state-name').map(e => e.textContent) };
`, &out)
	if out.Card != "State 2" || out.TileAt1 != "State 2" || out.TileAt0 != "State 1" {
		t.Errorf("live state: scene card %q, picker tile %q at index 1 and %q at index 0; want State 2, State 2, State 1", out.Card, out.TileAt1, out.TileAt0)
	}
	if out.Pill != "only from State 1" || !strings.Contains(out.Guard, "unless “State 1” is the active state") {
		t.Errorf("pill %q, guard text %q: want the unnamed first state as State 1", out.Pill, out.Guard)
	}
	if !strings.Contains(out.Live, "State 1 at 16:12") {
		t.Errorf("next scheduled change %q, want the API's label State 1", out.Live)
	}
	if len(out.Added) != 3 || out.Added[2] != "State 3" {
		t.Errorf("states after adding one: %q, want the new third state named State 3", out.Added)
	}
}

// Review finding 3: a browser clock ahead of the controller's must not make
// the Scene Studio refetch a forecast in a loop. Expiry is judged from the
// controller's "now" in the answer plus elapsed (monotonic) time, and no
// forecast is refetched sooner than 30 s after its answer.
func TestSceneStudioForecastRefreshBounded(t *testing.T) {
	var out struct{ AtOpen, After29s, After35s, After45s, After61s int }
	runScenesScenario(t, `
T.skewWall(10 * 60 * 1000); // this browser is 10 min ahead
const srvNow = () => Date.now() - T.clock.skew;
let dueIn = 40 * 1000;
let issued = 0;
T.preview = function (q) {
  const now = srvNow();
  return { status: 200, body: { occurrences: [new Date(now + dueIn).toISOString()], zone: 'CET', now: new Date(now).toISOString() } };
};
const sunsetGets = () => T.gets('/api/schedule/preview?at=sunset').length;
await T.open();
for (let i = 0; i < 20; i++) { T.render(); await T.settle(); }
const atOpen = sunsetGets();
const poll = async (ms) => { T.advance(ms); for (let i = 0; i < 5; i++) { T.render(); await T.settle(); } };
await poll(29000); const after29s = sunsetGets();
await poll(6000);  const after35s = sunsetGets();
await poll(10000); const after45s = sunsetGets();
dueIn = 10 * 60 * 1000;
await poll(1000); const after46 = sunsetGets();
await poll(15000); const after61s = sunsetGets();
return { atOpen: atOpen, after29s: after29s, after35s: after35s, after45s: after45s, after61s: after61s - after46 };
`, &out)
	if out.AtOpen != 1 || out.After29s != 1 {
		t.Errorf("fetches at open %d, after 29 s %d: want 1 and 1 (no refresh loop, minimum interval)", out.AtOpen, out.After29s)
	}
	if out.After35s != 1 {
		t.Errorf("fetches after 35 s %d, want 1 (the occurrence is 40 s away on the controller's clock)", out.After35s)
	}
	if out.After45s != 2 {
		t.Errorf("fetches after 45 s %d, want 2 (the occurrence passed on the controller's clock)", out.After45s)
	}
	if out.After61s != 0 {
		t.Errorf("%d refetches within 30 s of the last answer, want 0", out.After61s)
	}
}

// Review finding 3 and review 2, finding 2: the forecast describes the
// location the editor shows. Every preview carries the displayed
// coordinates, so after a location-only save the forecast is for the new
// site even while the controller still runs the old config (the runtime
// swap lags the save here, and the mock answers each site with a distinct
// time), and the old site's answer is never cached under the new
// location.
func TestSceneStudioForecastFollowsDisplayedLocation(t *testing.T) {
	var out struct {
		Before, Draft, AfterSave, AfterSwap string
		NoCoords                            int
		Dirty                               bool
		Saved                               map[string]any
	}
	runScenesScenario(t, `
let runtime = 'waw'; // the site the running config was set up with
const timeFor = { waw: '2026-11-30T16:12:00+01:00', mad: '2026-11-30T18:01:00+01:00' };
T.preview = function (q) {
  const site = q.has('lat') ? (q.get('lat').indexOf('40.') === 0 ? 'mad' : 'waw') : runtime;
  return { status: 200, body: { occurrences: [timeFor[site]], zone: 'CET', now: '2026-11-30T10:00:00+01:00' } };
};
const fc = () => T.all('.ss-sched-fc')[0].textContent;
await T.open();
await T.sleep(10); T.render(); await T.settle();
const before = fc();
T.button('Location:').click(); await T.settle();
const dlg = T.dialog();
T.byLabel('Latitude', dlg).value = '40.4168';
T.byLabel('Longitude', dlg).value = '-3.7038';
T.button('Use this location', dlg).click(); await T.settle();
await T.sleep(10); T.render(); await T.settle();
const dirty = window.swkitScenes.hasUnsavedChanges();
const draft = fc();
T.button('Save & apply').click();
// The editor reloads the saved config (the new location) while the
// controller still runs the old one.
await T.sleep(1100); await T.settle();
T.render(); await T.settle(); await T.sleep(10); T.render(); await T.settle();
const afterSave = fc();
runtime = 'mad';
T.advance(61000); T.render(); await T.settle(); await T.sleep(10); T.render(); await T.settle();
return { before: before, draft: draft, dirty: dirty, afterSave: afterSave, afterSwap: fc(),
  noCoords: T.gets('/api/schedule/preview').filter(r => r.url.indexOf('lat=') < 0).length, saved: T.config.Location };
`, &out)
	if !out.Dirty {
		t.Error("location-only change did not make the editor dirty")
	}
	if out.Saved["Latitude"] != 40.4168 || out.Saved["Longitude"] != -3.7038 {
		t.Errorf("saved Location %v", out.Saved)
	}
	if !strings.Contains(out.Before, "16:12") || !strings.Contains(out.Draft, "18:01") {
		t.Errorf("forecast %q before, %q for the draft; want 16:12 (Warsaw) and 18:01 (Madrid)", out.Before, out.Draft)
	}
	if !strings.Contains(out.AfterSave, "18:01") || !strings.Contains(out.AfterSwap, "18:01") {
		t.Errorf("forecast %q after the save (old runtime), %q after the swap; want Madrid's 18:01 both times", out.AfterSave, out.AfterSwap)
	}
	if out.NoCoords != 0 {
		t.Errorf("%d previews without coordinates, want none while the editor has a location", out.NoCoords)
	}
}

// AC13 (Scene Studio, as far as the stub DOM allows): add, edit and delete
// an entry; a dirty scene round-trips its schedules and an untouched scene
// goes back verbatim; duplicating a state or a scene copies no schedules
// and says so; deleting a state with schedules asks for confirmation and
// lists them.
func TestSceneStudioAC13_ScheduleEditing(t *testing.T) {
	var out struct {
		Toasts  []string
		Confirm []string
		Kept    bool
		Payload map[string]any
	}
	runScenesScenario(t, `
T.config.Scenes.push({ Name: 'Garden', Devices: ['Porch lamp'], States: [
  { Name: 'Off', Actions: ['off:Porch lamp'], Schedules: [{ At: 'dusk+1h', Date: '12-24', OnlyFromOff: true }] },
  { Name: 'On', Actions: ['on:Porch lamp'] }] });
await T.open();
// Add 21:00.
T.button('Add a time').click(); await T.settle();
T.change(T.byLabel('Time of day', T.dialog()), '21:00'); await T.settle();
T.button('Add', T.dialog()).click(); await T.settle();
// Edit 06:00 -> 07:15.
let dlg = await T.openEntry(1);
T.change(T.byLabel('Time of day', dlg), '07:15'); await T.settle();
T.button('Save', dlg).click(); await T.settle();
// Delete the sun entry.
T.all('button').filter(b => (b.getAttribute('aria-label') || '').indexOf('Delete scheduled time') === 0)[0].click(); await T.settle();
// Deleting a state with schedules asks first and names them.
T.confirmAnswer = false;
T.byLabel('Delete state').click(); await T.settle();
const kept = T.all('.ss-sched-main').length === 2;
// Duplicates copy no schedules and say so.
T.byLabel('Duplicate state').click(); await T.settle();
T.button('Duplicate').click(); await T.settle();
const toasts = T.all('.ss-toast').map(e => e.textContent);
T.button('Save & apply').click(); await T.sleep(50);
const posts = T.posts('/api/config/edit');
return { toasts: toasts, confirm: T.confirms, kept: kept, payload: posts.length ? posts[0].config : null };
`, &out)
	if len(out.Confirm) != 1 || !strings.Contains(out.Confirm[0], "07:15, every day") || !strings.Contains(out.Confirm[0], "21:00") || !out.Kept {
		t.Errorf("delete state: confirm %q, kept %v; want one confirmation naming both times, state kept", out.Confirm, out.Kept)
	}
	if len(out.Toasts) != 2 || !strings.Contains(out.Toasts[0], "not copied") || !strings.Contains(out.Toasts[1], "not copied") {
		t.Errorf("toasts %q, want two saying schedules are not copied", out.Toasts)
	}
	if out.Payload == nil {
		t.Fatal("nothing saved")
	}
	b, _ := json.Marshal(out.Payload["Scenes"])
	var scenes []struct {
		Name   string
		States []struct {
			Name      string
			Schedules []map[string]any
		}
	}
	json.Unmarshal(b, &scenes)
	if len(scenes) != 3 {
		t.Fatalf("scenes %s", b)
	}
	porch := scenes[0]
	if len(porch.States) != 3 || len(porch.States[1].Schedules) != 2 ||
		porch.States[1].Schedules[0]["At"] != "07:15" || porch.States[1].Schedules[1]["At"] != "21:00" {
		t.Errorf("Porch saved as %s, want On with 07:15 and 21:00", b)
	}
	if porch.States[0].Schedules != nil || porch.States[2].Schedules != nil {
		t.Errorf("Porch: schedules on Off or the duplicated state: %s", b)
	}
	garden := scenes[1]
	if garden.Name != "Garden" || len(garden.States[0].Schedules) != 1 || garden.States[0].Schedules[0]["At"] != "dusk+1h" ||
		garden.States[0].Schedules[0]["Date"] != "12-24" || garden.States[0].Schedules[0]["OnlyFromOff"] != true {
		t.Errorf("untouched Garden saved as %s, want it verbatim", b)
	}
	for _, st := range scenes[2].States {
		if st.Schedules != nil {
			t.Errorf("duplicated scene %q carries schedules: %s", scenes[2].Name, b)
		}
	}
	if loc, _ := out.Payload["Location"].(map[string]any); loc["Latitude"] != 52.2297 {
		t.Errorf("Location not kept: %v", out.Payload["Location"])
	}
}

// Review finding 10: in the control page's detail sheet, a change of the
// schedule text alone (here the weekday disappearing as the next change
// comes within 18 h) patches the "Scheduled" row in place and keeps the
// "Next state" button mounted, so a tap spanning the refresh is not lost.
// A change the controls show (the scene index) still rebuilds them.
func TestControlSheetScheduleRowPatchedInPlace(t *testing.T) {
	var out struct {
		Before, After       string
		SameButton, Rebuilt bool
		HiddenRow           bool
	}
	runDOMScenario(t, "control_static/control.js", `
for (const id of ['sheet-title', 'sheet-type', 'sheet-status', 'sheet-body']) {
  const el = document.createElement('div'); el.setAttribute('id', id); document.body.appendChild(el);
}
const body = document.getElementById('sheet-body');
lastOkAt = Date.now();
snapshotAt = Date.now();
const dev = { index: 0, name: 'Porch', type: 'scene', controllable: true, is_healthy: true, is_on: true,
  scene_index: 1, scene_count: 2, scene_next: 0, scene_state: 'Evening',
  schedule_next_local: '2026-12-01T16:12:00+01:00', schedule_next_in_ms: 18 * 3600 * 1000 + 2000, schedule_next_state: 'Off' };
devices = new Map([[0, dev]]);
sheetIndex = 0;
renderSheet(true);
const btn = T.button('Next state', body);
// The Scheduled value: the dd after the "Scheduled" dt.
const schedDD = () => { const dt = T.byText('dt', 'Scheduled', body)[0]; if (!dt) return null; const sib = dt.parentNode.childNodes; return sib[sib.indexOf(dt) + 1]; };
const before = (schedDD() || {}).textContent;
T.advance(5000); // now within 18 h: the weekday goes
lastOkAt = Date.now();
renderSheet();
const after = (schedDD() || {}).textContent;
const same = body.contains(btn);
// No schedule any more: the row is hidden, the button stays.
delete dev.schedule_next_local;
renderSheet();
const hiddenRow = !schedDD() || (schedDD().hidden && T.byText('dt', 'Scheduled', body)[0].hidden);
const stillSame = body.contains(btn);
// A change of what the controls show rebuilds them.
dev.scene_index = 0; dev.scene_state = 'Off';
renderSheet();
return { before: before, after: after, sameButton: same && stillSame, hiddenRow: hiddenRow, rebuilt: !body.contains(btn) };
`, &out)
	if out.Before != "Off Tue 16:12" || out.After != "Off 16:12" {
		t.Errorf("scheduled row %q then %q, want \"Off Tue 16:12\" then \"Off 16:12\"", out.Before, out.After)
	}
	if !out.SameButton {
		t.Error("a schedule-only change replaced the sheet's Next state button")
	}
	if !out.HiddenRow {
		t.Error("the Scheduled row is not hidden once there is no next change")
	}
	if !out.Rebuilt {
		t.Error("a scene index change did not rebuild the controls")
	}
}

// Review 2, finding 7, the control page: in a scene's detail sheet an
// unnamed active state is "State <n>" like the scheduled one (the API's
// app.SceneStateLabel) and the Next tap position, for unnamed first and
// second states.
func TestControlSheetUnnamedStatesLabelled(t *testing.T) {
	var out struct{ Second, First map[string]string }
	runDOMScenario(t, "control_static/control.js", `
for (const id of ['sheet-title', 'sheet-type', 'sheet-status', 'sheet-body']) {
  const el = document.createElement('div'); el.setAttribute('id', id); document.body.appendChild(el);
}
const body = document.getElementById('sheet-body');
lastOkAt = Date.now();
snapshotAt = Date.now();
const facts = () => {
  const o = {};
  T.all('dt', body).forEach(dt => { const sib = dt.parentNode.childNodes; o[dt.textContent] = sib[sib.indexOf(dt) + 1].textContent; });
  return o;
};
// Unnamed states: the API omits scene_state; the scheduled label comes
// from app.SceneStateLabel.
const dev = { index: 0, name: 'Porch', type: 'scene', controllable: true, is_healthy: true, is_on: true,
  scene_index: 1, scene_count: 2, scene_next: 0,
  schedule_next_local: '2026-12-01T16:12:00+01:00', schedule_next_in_ms: 3600 * 1000, schedule_next_state: 'State 1' };
devices = new Map([[0, dev]]);
sheetIndex = 0;
renderSheet(true);
const second = facts();
dev.scene_index = 0; dev.scene_next = 1; dev.is_on = false; dev.schedule_next_state = 'State 2';
renderSheet(true);
return { second: second, first: facts() };
`, &out)
	if out.Second["Active"] != "State 2" || out.Second["Next tap"] != "State 1 of 2" || out.Second["Scheduled"] != "State 1 16:12" {
		t.Errorf("second state active: %v, want Active State 2, Next tap State 1 of 2, Scheduled State 1 16:12", out.Second)
	}
	if out.First["Active"] != "State 1" || out.First["Next tap"] != "State 2 of 2" || out.First["Scheduled"] != "State 2 16:12" {
		t.Errorf("first state active: %v, want Active State 1, Next tap State 2 of 2, Scheduled State 2 16:12", out.First)
	}
}
