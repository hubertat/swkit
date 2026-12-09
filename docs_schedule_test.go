package swkit

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/hubertat/swkit/app"
)

// Review finding 12: every schedule entry shown in CLAUDE.md and README.md
// is a valid entry (CLAUDE.md once combined Days and Date), and the README
// and the diagnostics banner state the clock rules precisely.
func TestScheduleDocsExamplesAndRules(t *testing.T) {
	entryRe := regexp.MustCompile(`\{\s*"At"[^{}]*\}`)
	for _, path := range []string{"CLAUDE.md", "README.md"} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		found := entryRe.FindAll(data, -1)
		if len(found) == 0 {
			t.Errorf("%s: no schedule entry examples found", path)
		}
		for _, raw := range found {
			var e app.ScheduleEntry
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&e); err != nil {
				t.Errorf("%s: example %s does not decode: %v", path, raw, err)
				continue
			}
			if _, err := app.ParseScheduleEntry(e); err != nil {
				t.Errorf("%s: example %s is not a valid entry: %v", path, raw, err)
			}
		}
	}

	readme, _ := os.ReadFile("README.md")
	for _, want := range []string{
		"at most 5 minutes past a due time still fires it", // forward grace
		"nothing older is ever replayed",
		"*anchor date*", "`sunrise-12h` with `\"Days\": [\"Mon\"]` fires on Sunday evening",
		"more than 25 h is instead taken as a corrected wrong clock: the reached point is reset",
		"2026-01-01 00:00 UTC",
	} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("README.md does not state %q", want)
		}
	}
	appJS, _ := os.ReadFile("server/web_static/app.js")
	m := regexp.MustCompile(`'waiting: clock went back': '([^']*)'`).FindSubmatch(appJS)
	if m == nil || !strings.Contains(string(m[1]), "more than 25 hours") {
		t.Errorf("diagnostics banner for the rewind status does not mention the 25 h reset: %q", m)
	}
}
