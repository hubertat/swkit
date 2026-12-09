package app

import (
	"encoding/json"
	"os"
	"testing"
)

// scheduleAtCaseInputs are the inputs of app/testdata/schedule_at_cases.json,
// the case table shared by ParseScheduleAt and its JavaScript twin
// (parseScheduleAt in server/web_static/scenes.js). Regenerate the file
// from the Go parser after changing this list or the parser:
//
//	SWKIT_WRITE_SCHEDULE_AT_CASES=1 go test ./app -run TestParseScheduleAtSharedCases
var scheduleAtCaseInputs = []string{
	// clock times
	"00:00", "23:59", "07:05", " 07:05 ", "\t07:05\n", "24:00", "23:60", "7:05", "07:5", "0705", "07-05",
	"+07:05", "07:05pm", "07:05 ", "\uff11\uff12:\uff10\uff10", "07:05:00", "99:99", "0", "00",
	// bare events, case and spaces
	"sunrise", "sunset", "dawn", "dusk", "SUNSET", "Dusk", " sunset ", "\u00a0sunset\u00a0", "\u0085sunset",
	"\u3000dawn", "\u2003dusk\u2009", "\ufeffsunset", "SUNR\u0130SE", "sun", "noon", "sunsetx", "sunset30m",
	"sunset +30m", "sunset+ 30m", "sunset+30m ", "", "   ",
	// offsets: whole minutes in any Go duration form
	"sunset-30m", "sunrise+15m", "dawn+1h15m", "dusk-1h", "sunset+.5h", "sunset+0.5h", "sunset+1800s",
	"sunset+1.5h", "sunset+90m", "sunset+1h30m", "sunset+30m0s", "sunset+1h0.5m", "sunset+0.25h",
	"sunset+.25h", "sunset+1.h", "sunset+0.1h", "sunset+0.3h", "sunset+0.35h", "sunset+1.5m",
	"sunset+0.5m30s", "sunset+1h29m60s", "sunset+60000ms", "SUNSET+60000MS", "sunset+60000000us",
	"sunset+60000000\u00b5s", "sunset+60000000\u03bcs", "sunset+60000000000ns", "sunset+1m0ns",
	"SUNSET-30M", "sunset+1H", "sunset-0.5h", "sunset+30m30m", "sunset+0h30m0s0ms",
	// zero offsets
	"sunset+0", "sunset-0", "sunset+0m", "sunset+0s", "sunset+0.0h", "sunset+00", "sunset+000m",
	// bounds
	"sunset+12h", "sunset-12h", "sunset+720m", "sunset+43200s", "sunset+43200000ms", "sunset+11h59m",
	"sunset+12h1m", "sunset+721m", "sunset+12.01h", "sunset+12h0.5m", "sunset+43260s", "sunset-12h1m",
	// not whole minutes
	"sunset+20s", "sunset+90s", "sunset+1m1ns", "sunset+1ms", "sunset+0.123456789h", "sunset+1h30m30s",
	"sunset+0.01h", "sunset+.5m",
	// malformed offsets
	"sunset+", "sunset-", "sunset+-30m", "sunset-+30m", "sunset++30m", "sunset--30m", "sunset+30",
	"sunset+.h", "sunset+.", "sunset+h", "sunset+30x", "sunset+30mm", "sunset+1e3m", "sunset+30 m",
	"sunset+3.6e12ns", "sunset+\u0663\u0660m", "sunset+30m-", "sunset+1h.", "sunset*30m",
	// unknown units named like inherited JavaScript properties (review 2, finding 4)
	"sunset+1constructor", "sunset+1toString", "sunset+1__proto__", "sunset+1hasOwnProperty",
	"sunset+1valueOf", "sunset+1h1constructor", "sunset+.5constructor",
	// overflow
	"sunset+9223372036854775807ns", "sunset+9223372036854775808ns", "sunset+9223372036854775809ns",
	"sunset+99999999999999999999h", "sunset+2562048h", "sunset+2562047h", "sunset+153722867m",
	"sunset+9223372036854775808ns9223372036854775808ns",
	"sunset+0.99999999999999999999999999h", "sunset+1.00000000000000000000000001h",
	"sunset+0.0000000000000000000000000001h", "sunset+11.99999999999999999999h",
}

type scheduleAtCase struct {
	In            string `json:"in"`
	Event         string `json:"event,omitempty"` // "clock" or a sun event; empty for an error
	Hour          int    `json:"hour,omitempty"`
	Minute        int    `json:"minute,omitempty"`
	OffsetMinutes int    `json:"offset_minutes,omitempty"`
	Canonical     string `json:"canonical,omitempty"`
	Error         string `json:"error,omitempty"`
}

func scheduleAtCaseOf(in string) scheduleAtCase {
	c := scheduleAtCase{In: in}
	a, err := ParseScheduleAt(in)
	if err != nil {
		c.Error = err.Error()
		return c
	}
	c.Canonical = a.String()
	if a.IsSun() {
		c.Event = a.Event.String()
		c.OffsetMinutes = int(a.Offset.Minutes())
	} else {
		c.Event = "clock"
		c.Hour, c.Minute = a.Hour, a.Minute
	}
	return c
}

// TestParseScheduleAtSharedCases pins ParseScheduleAt to the case table it
// shares with the Scene Studio's parser; the server package runs the same
// table against the JavaScript under node.
func TestParseScheduleAtSharedCases(t *testing.T) {
	const path = "testdata/schedule_at_cases.json"
	if os.Getenv("SWKIT_WRITE_SCHEDULE_AT_CASES") != "" {
		var cases []scheduleAtCase
		for _, in := range scheduleAtCaseInputs {
			cases = append(cases, scheduleAtCaseOf(in))
		}
		data, err := json.MarshalIndent(cases, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, append(data, '\n'), 0644); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []scheduleAtCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != len(scheduleAtCaseInputs) {
		t.Fatalf("%d cases in %s, %d inputs: regenerate the file", len(cases), path, len(scheduleAtCaseInputs))
	}
	valid := 0
	for i, c := range cases {
		if c.In != scheduleAtCaseInputs[i] {
			t.Errorf("case %d is %q, input list has %q: regenerate the file", i, c.In, scheduleAtCaseInputs[i])
		}
		if got := scheduleAtCaseOf(c.In); got != c {
			t.Errorf("ParseScheduleAt(%q) = %+v, table has %+v", c.In, got, c)
		}
		if c.Error == "" {
			valid++
		}
	}
	if valid < 40 || len(cases)-valid < 40 {
		t.Errorf("%d valid and %d invalid cases: the table should exercise both", valid, len(cases)-valid)
	}
}
