package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestParseAutoOffAccepts(t *testing.T) {
	cases := []struct {
		in   string
		want int
	}{
		{"", 0},
		{"   ", 0},
		{"0", 0},
		{"0s", 0},
		{"1", 1},
		{" 90 ", 90},
		{"90s", 90},
		{"30m", 1800},
		{"1h30m", 5400},
		{"1m30s", 90},
		{"1h", 3600},
		{"86400", MaxAutoOffSeconds},
		{"24h", MaxAutoOffSeconds},
		{"23h59m60s", MaxAutoOffSeconds},
	}
	for _, c := range cases {
		got, err := ParseAutoOff(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseAutoOff(%q) = (%d, %v), want (%d, nil)", c.in, got, err, c.want)
		}
	}
}

func TestParseAutoOffRejects(t *testing.T) {
	cases := []struct {
		in      string
		wantMsg string
	}{
		{"-1", "must not be negative"},
		{"-5m", "must not be negative"},
		{"-0", "must not be negative"},
		{"1.5m", "fractions are not allowed"},
		{"0.5", "fractions are not allowed"},
		{"500ms", "the smallest unit is a second"},
		{"1s500ms", "the smallest unit is a second"},
		{"10us", "the smallest unit is a second"},
		{"86401", "exceeds the maximum of 24h"},
		{"24h1s", "exceeds the maximum of 24h"},
		{"25h", "exceeds the maximum of 24h"},
		{"99999999999999999999", "exceeds the maximum of 24h"},
		{"9999999999999h", "exceeds the maximum of 24h"},
		{"abc", "is not valid"},
		{"30 m", "is not valid"},
		{"30M", "is not valid"},
		{"m", "is not valid"},
		{"1d", "is not valid"},
		{"+5", "is not valid"},
	}
	for _, c := range cases {
		got, err := ParseAutoOff(c.in)
		if err == nil {
			t.Errorf("ParseAutoOff(%q) = %d, want an error", c.in, got)
			continue
		}
		if !strings.Contains(err.Error(), c.wantMsg) {
			t.Errorf("ParseAutoOff(%q) error = %q, want it to contain %q", c.in, err, c.wantMsg)
		}
	}
}

func TestValidateAutoOffSecondsBoundaries(t *testing.T) {
	for _, ok := range []int{0, 1, MaxAutoOffSeconds} {
		if err := ValidateAutoOffSeconds(ok); err != nil {
			t.Errorf("ValidateAutoOffSeconds(%d) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []int{-1, MaxAutoOffSeconds + 1} {
		err := ValidateAutoOffSeconds(bad)
		if err == nil || !strings.Contains(err.Error(), "out of range (0-86400)") {
			t.Errorf("ValidateAutoOffSeconds(%d) = %v, want out of range", bad, err)
		}
	}
}

func TestValidateEditableConfigAutoOffRange(t *testing.T) {
	base := func() (EditableConfig, AppState) {
		cfg := EditableConfig{
			Lights:         []LightEditConfig{{Name: "L1", DigitalOutName: "mock|d_out|1"}},
			Outlets:        []OutletEditConfig{{Name: "O1", DigitalOutName: "mock|d_out|2"}},
			DimmableLights: []DimmableLightEditConfig{{Name: "D1", AnalogOutName: "mock|a_out|3"}},
		}
		return cfg, AppState{Drivers: []DriverState{{Name: "mock"}}}
	}

	// Both boundaries are accepted.
	for _, v := range []int{0, MaxAutoOffSeconds} {
		cfg, state := base()
		cfg.Lights[0].AutoOffSeconds = v
		cfg.Outlets[0].AutoOffSeconds = v
		cfg.DimmableLights[0].AutoOffSeconds = v
		if errs := ValidateEditableConfig(cfg, state); len(errs) != 0 {
			t.Fatalf("AutoOffSeconds %d: unexpected problems %v", v, errs)
		}
	}

	for _, v := range []int{-1, MaxAutoOffSeconds + 1} {
		cfg, state := base()
		cfg.Lights[0].AutoOffSeconds = v
		cfg.Outlets[0].AutoOffSeconds = v
		cfg.DimmableLights[0].AutoOffSeconds = v
		errs := ValidateEditableConfig(cfg, state)
		joined := strings.Join(errs, "\n")
		for _, label := range []string{`light "L1"`, `outlet "O1"`, `dimmable light "D1"`} {
			if !strings.Contains(joined, label+": AutoOffSeconds") {
				t.Errorf("AutoOffSeconds %d: problems %v do not name %s", v, errs, label)
			}
		}
		if len(errs) != 3 {
			t.Errorf("AutoOffSeconds %d: got %d problems %v, want 3", v, len(errs), errs)
		}
	}
}

// TestParseAutoOffSharedCases pins app.ParseAutoOff to the case table shared
// with its JavaScript twin (parseAutoOff in server/web_static/schema.js),
// exact messages included. The same file is run against the JavaScript
// parser under node by server.TestSchemaParseAutoOffSharedCases
// (window.swkitSchema.parseAutoOff); a change to either parser must keep
// both matching the table.
func TestParseAutoOffSharedCases(t *testing.T) {
	data, err := os.ReadFile("testdata/auto_off_cases.json")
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
	if len(cases) < 50 {
		t.Fatalf("only %d cases", len(cases))
	}
	for _, c := range cases {
		got, err := ParseAutoOff(c.In)
		switch {
		case c.Seconds != nil:
			if err != nil || got != *c.Seconds {
				t.Errorf("ParseAutoOff(%q) = %d, %v; want %d", c.In, got, err, *c.Seconds)
			}
		case err == nil || err.Error() != c.Error:
			t.Errorf("ParseAutoOff(%q) = %d, %v; want error %q", c.In, got, err, c.Error)
		}
	}
}
