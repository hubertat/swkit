package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// extractJSFunction returns the source of a self-contained function in a
// static script, from "function <name>(" to its "// end <name>" marker.
func extractJSFunction(t *testing.T, path, name string) string {
	t.Helper()
	src, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := string(src)
	start := strings.Index(s, "function "+name+"(")
	end := strings.Index(s, "// end "+name)
	if start < 0 || end < start {
		t.Fatalf("%s not found in %s", name, path)
	}
	return s[start:end]
}

// runNode evaluates script with node and returns its stdout; the test is
// skipped when node is not installed.
func runNode(t *testing.T, script string) string {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	return string(out)
}

// CHG-001 full review finding 6: the diagnostics UI shows the auto-off
// countdown only for a healthy snapshot that reports the device on; the
// staleness check (ticker) is separate.
func TestDiagnosticsAutoOffBadgeVisibility(t *testing.T) {
	fn := extractJSFunction(t, "web_static/app.js", "autoOffBadgeVisible")
	cases := []struct {
		name string
		dev  map[string]any
		want bool
	}{
		{"on, healthy", map[string]any{"is_on": true, "is_healthy": true, "auto_off_in_ms": 5000}, true},
		{"no deadline", map[string]any{"is_on": true, "is_healthy": true}, false},
		{"reported off (driver lag)", map[string]any{"is_on": false, "is_healthy": true, "auto_off_in_ms": 5000}, false},
		{"unhealthy", map[string]any{"is_on": true, "is_healthy": false, "auto_off_in_ms": 5000}, false},
		{"faulty", map[string]any{"is_on": true, "is_faulty": true, "auto_off_in_ms": 5000}, false},
		{"state error", map[string]any{"is_on": true, "is_healthy": true, "state_error": "read failed", "auto_off_in_ms": 5000}, false},
	}
	var devs []map[string]any
	for _, c := range cases {
		devs = append(devs, c.dev)
	}
	in, err := json.Marshal(devs)
	if err != nil {
		t.Fatal(err)
	}
	out := runNode(t, fn+"\nconsole.log(JSON.stringify("+string(in)+".map(autoOffBadgeVisible)));")
	var got []bool
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
		t.Fatalf("node output %q: %v", out, err)
	}
	for i, c := range cases {
		if got[i] != c.want {
			t.Errorf("%s: visible = %v, want %v", c.name, got[i], c.want)
		}
	}
}
