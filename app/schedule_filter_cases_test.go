package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode"
)

// app/testdata/schedule_filter_cases.json is the case table shared by
// ParseScheduleDays / ParseScheduleDate and their JavaScript twins
// (parseScheduleDays and parseScheduleDate in server/web_static/scenes.js),
// generated from the Go parsers. Regenerate it after changing the inputs
// below or the parsers:
//
//	SWKIT_WRITE_SCHEDULE_FILTER_CASES=1 go test ./app -run TestParseScheduleFilterSharedCases

// scheduleDaysCaseInputs are the Days lists of the table; nil is an absent
// list. scheduleDaysFoldInputs adds, for every letter of every code, each
// rune strings.EqualFold matches it with (its unicode.SimpleFold orbit),
// so the table pins the editor to Go's case folding ("ſun", U+017F).
var scheduleDaysCaseInputs = [][]string{
	nil, {},
	{"Mon"}, {"Tue"}, {"Wed"}, {"Thu"}, {"Fri"}, {"Sat"}, {"Sun"},
	{"Mon", "Tue", "Wed", "Thu", "Fri", "Sat", "Sun"}, {"Sun", "Sat", "Mon"},
	{"mon"}, {"MON"}, {"mOn", "SAT", "sUn"}, {"Mon", "ſun"}, {"ſat", "ſun"}, {"ſUN"}, {"SUN", "ſun"},
	// whitespace (strings.TrimSpace: unicode.IsSpace)
	{" Mon "}, {"\tMon\n"}, {"\u0085Mon"}, {"\u00a0Mon\u3000"}, {"\u2028Mon\u2029"}, {"\u1680Mon\u202f"},
	{"\u2000Mon\u200a"}, {"\u205fMon"}, {"\ufeffMon"}, {"Mon\u200b"}, {"Mo n"}, {"Mon,Tue"}, {"Mon", " mon"},
	// not a code
	{""}, {"   "}, {"M"}, {"Monday"}, {"Mo"}, {"Sunday"}, {"Mon", "Funday"}, {"Funday", "Mon"},
	{"FRİ"}, {"Frı"}, {"Thü"}, {"Wed\u0301"}, {"\uff2don"}, {"Tues"}, {"1"}, {"Mon", ""},
	// repeats
	{"Mon", "Mon"}, {"Mon", "mon"}, {"Sun", "ſun"}, {"Mon", "Tue", "MON"},
}

func scheduleDaysFoldInputs() [][]string {
	var out [][]string
	for _, code := range weekdayCodes {
		rs := []rune(code)
		for i, r := range rs {
			for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
				v := append([]rune(nil), rs...)
				v[i] = f
				out = append(out, []string{string(v)})
			}
		}
	}
	return out
}

var scheduleDateCaseInputs = []string{
	"", "   ", "\u0085", "12-24", "2026-12-24", " 12-24 ", "\u008512-24", "\u00a012-24\u3000", "\ufeff12-24",
	"12-24\u200b", "02-29", "2025-02-29", "2024-02-29", "0004-02-29", "0100-02-29", "0400-02-29", "1900-02-29",
	"0001-01-01", "0000-01-01", "9999-12-31", "13-01", "00-10", "12-00", "12-32", "04-31", "1-01", "12-1",
	"2026-1-01", "2026-01-1", "\uff12\uff10\uff12\uff16-01-01", "\u0661\u0662-24", "12/24", "2026/12/24",
	"2026-12-24T00:00", "+2026-12-24", "-2026-12-24", "12-24-2026", "1224", "12 -24", "x2-24",
}

type scheduleDaysCase struct {
	In    []string `json:"in"`
	Days  string   `json:"days,omitempty"` // canonical codes, Monday first; "" for an absent list
	Error string   `json:"error,omitempty"`
}

type scheduleDateCase struct {
	In    string `json:"in"`
	Date  string `json:"date,omitempty"` // canonical; "" for no filter
	Error string `json:"error,omitempty"`
}

type scheduleFilterCases struct {
	Days  []scheduleDaysCase `json:"days"`
	Dates []scheduleDateCase `json:"dates"`
}

func scheduleDaysCaseOf(in []string) scheduleDaysCase {
	c := scheduleDaysCase{In: in}
	set, err := ParseScheduleDays(in)
	if err != nil {
		c.Error = err.Error()
	} else {
		c.Days = set.String()
	}
	return c
}

func scheduleDateCaseOf(in string) scheduleDateCase {
	c := scheduleDateCase{In: in}
	d, err := ParseScheduleDate(in)
	if err != nil {
		c.Error = err.Error()
	} else {
		c.Date = d.String()
	}
	return c
}

func scheduleFilterCaseTable() scheduleFilterCases {
	var t scheduleFilterCases
	for _, in := range append(append([][]string(nil), scheduleDaysCaseInputs...), scheduleDaysFoldInputs()...) {
		t.Days = append(t.Days, scheduleDaysCaseOf(in))
	}
	for _, in := range scheduleDateCaseInputs {
		t.Dates = append(t.Dates, scheduleDateCaseOf(in))
	}
	return t
}

// TestParseScheduleFilterSharedCases pins ParseScheduleDays and
// ParseScheduleDate to the case table they share with the Scene Studio; the
// server package runs the same table against the JavaScript under node.
func TestParseScheduleFilterSharedCases(t *testing.T) {
	const path = "testdata/schedule_filter_cases.json"
	want := scheduleFilterCaseTable()
	if os.Getenv("SWKIT_WRITE_SCHEDULE_FILTER_CASES") != "" {
		data, err := json.MarshalIndent(want, "", "  ")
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
	var got scheduleFilterCases
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Days) != len(want.Days) || len(got.Dates) != len(want.Dates) {
		t.Fatalf("%s has %d day and %d date cases, the inputs %d and %d: regenerate the file",
			path, len(got.Days), len(got.Dates), len(want.Days), len(want.Dates))
	}
	key := func(in []string) string {
		if in == nil {
			return "<nil>"
		}
		b, _ := json.Marshal(in)
		return string(b)
	}
	validDays, foldValid := 0, 0
	for i, c := range got.Days {
		w := want.Days[i]
		if key(c.In) != key(w.In) || c.Days != w.Days || c.Error != w.Error {
			t.Errorf("days case %d is %s → %q / %q, the parser gives %s → %q / %q: regenerate the file",
				i, key(c.In), c.Days, c.Error, key(w.In), w.Days, w.Error)
		}
		if c.Error == "" {
			validDays++
			if len(c.In) == 1 && strings.ContainsRune(c.In[0], 'ſ') {
				foldValid++
			}
		}
	}
	for i, c := range got.Dates {
		if c != want.Dates[i] {
			t.Errorf("date case %d is %+v, the parser gives %+v: regenerate the file", i, c, want.Dates[i])
		}
	}
	// The table must exercise both outcomes, and Go must accept the long s.
	if validDays < 20 || len(got.Days)-validDays < 20 || foldValid == 0 {
		t.Errorf("%d valid and %d invalid day lists, %d valid with U+017F", validDays, len(got.Days)-validDays, foldValid)
	}
}
