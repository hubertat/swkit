package server

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestSchemaParseAutoOffSharedCases runs the config editor's parseAutoOff
// (window.swkitSchema.parseAutoOff in server/web_static/schema.js) under
// node against app/testdata/auto_off_cases.json, the table
// app.TestParseAutoOffSharedCases pins app.ParseAutoOff to: same accepted
// values, same messages, and no exception (review 2, finding 4: a unit
// such as "constructor" resolved an inherited property and threw).
// Skipped when node is not installed.
func TestSchemaParseAutoOffSharedCases(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	data, err := os.ReadFile("../app/testdata/auto_off_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		In      string `json:"in"`
		Seconds *int   `json:"seconds"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	schemaJS, err := filepath.Abs(filepath.Join("web_static", "schema.js"))
	if err != nil {
		t.Fatal(err)
	}
	const script = `globalThis.window = {};
require(process.argv[1]);
let input = '';
process.stdin.on('data', d => { input += d; });
process.stdin.on('end', () => {
  const out = JSON.parse(input).map(c => {
    try { return window.swkitSchema.parseAutoOff(c.in); } catch (e) { return { thrown: String(e) }; }
  });
  process.stdout.write(JSON.stringify(out));
});`
	cmd := exec.Command(node, "-e", script, schemaJS)
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v", err)
	}
	var got []struct {
		Seconds *int   `json:"seconds"`
		Error   string `json:"error"`
		Thrown  string `json:"thrown"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("node output %q: %v", out, err)
	}
	if len(got) != len(cases) {
		t.Fatalf("%d results for %d cases", len(got), len(cases))
	}
	for i, c := range cases {
		g := got[i]
		switch {
		case g.Thrown != "":
			t.Errorf("parseAutoOff(%q) threw %s", c.In, g.Thrown)
		case c.Seconds != nil:
			if g.Seconds == nil || *g.Seconds != *c.Seconds || g.Error != "" {
				t.Errorf("parseAutoOff(%q) = %v %q, want %d seconds", c.In, g.Seconds, g.Error, *c.Seconds)
			}
		case g.Error != c.Error:
			t.Errorf("parseAutoOff(%q) error %q, want %q", c.In, g.Error, c.Error)
		}
	}
}
