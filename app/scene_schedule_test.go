package app

import (
	"strings"
	"testing"
	"time"
)

func TestParseScheduleAtValid(t *testing.T) {
	cases := []struct {
		in    string
		want  ScheduleAt
		canon string
	}{
		{"00:00", ScheduleAt{Hour: 0, Minute: 0}, "00:00"},
		{"23:59", ScheduleAt{Hour: 23, Minute: 59}, "23:59"},
		{" 07:05 ", ScheduleAt{Hour: 7, Minute: 5}, "07:05"},
		{"sunrise", ScheduleAt{Event: SunSunrise}, "sunrise"},
		{"SUNSET", ScheduleAt{Event: SunSunset}, "sunset"},
		{"dawn", ScheduleAt{Event: SunDawn}, "dawn"},
		{"dusk", ScheduleAt{Event: SunDusk}, "dusk"},
		{"sunset-30m", ScheduleAt{Event: SunSunset, Offset: -30 * time.Minute}, "sunset-30m"},
		{"sunrise+1h15m", ScheduleAt{Event: SunSunrise, Offset: 75 * time.Minute}, "sunrise+1h15m"},
		{"Sunrise+90m", ScheduleAt{Event: SunSunrise, Offset: 90 * time.Minute}, "sunrise+1h30m"},
		{"dusk+12h", ScheduleAt{Event: SunDusk, Offset: 12 * time.Hour}, "dusk+12h"},
		{"dawn-12h", ScheduleAt{Event: SunDawn, Offset: -12 * time.Hour}, "dawn-12h"},
		{"sunset+0m", ScheduleAt{Event: SunSunset}, "sunset"},
		{"sunset+1.5h", ScheduleAt{Event: SunSunset, Offset: 90 * time.Minute}, "sunset+1h30m"},
	}
	for _, c := range cases {
		got, err := ParseScheduleAt(c.in)
		if err != nil {
			t.Errorf("ParseScheduleAt(%q): %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseScheduleAt(%q) = %+v, want %+v", c.in, got, c.want)
		}
		if s := got.String(); s != c.canon {
			t.Errorf("ParseScheduleAt(%q).String() = %q, want %q", c.in, s, c.canon)
		}
		if back, err := ParseScheduleAt(got.String()); err != nil || back != got {
			t.Errorf("round trip of %q: %+v, %v", c.in, back, err)
		}
	}
}

func TestParseScheduleAtInvalid(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", "At is required"},
		{"25:00", "HH:MM"},
		{"24:00", "HH:MM"},
		{"12:60", "HH:MM"},
		{"7:30", "HH:MM"},
		{"07:3", "HH:MM"},
		{"07-30", "HH:MM"},
		{"+7:30", "expected"},
		{"07:+5", "HH:MM"},
		{"sunset+", "expected a duration"},
		{"sunset-", "expected a duration"},
		{"sunset+-30m", "expected a duration"},
		{"sunset+30", "invalid offset"},
		{"sunset+30s", "whole number of minutes"},
		{"sunset+1m30s", "whole number of minutes"},
		{"sunset+12h1m", "exceeds the maximum"},
		{"sunset-13h", "exceeds the maximum"},
		{"sunset 30m", "invalid time"},
		{"sunsets", "invalid time"},
		{"noon", "invalid time"},
		{"sunset - 30m", "invalid time"},
	}
	for _, c := range cases {
		_, err := ParseScheduleAt(c.in)
		if err == nil {
			t.Errorf("ParseScheduleAt(%q): expected error", c.in)
			continue
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Errorf("ParseScheduleAt(%q): error %q does not mention %q", c.in, err, c.want)
		}
	}
}

func TestParseScheduleDays(t *testing.T) {
	set, err := ParseScheduleDays(nil)
	if err != nil || set != 0 {
		t.Errorf("nil Days: %v %v", set, err)
	}
	if !set.Has(time.Sunday) || !set.Has(time.Wednesday) {
		t.Error("empty set should match every day")
	}
	set, err = ParseScheduleDays([]string{"fri", " Mon", "SUN"})
	if err != nil {
		t.Fatal(err)
	}
	if !set.Has(time.Monday) || !set.Has(time.Friday) || !set.Has(time.Sunday) || set.Has(time.Tuesday) {
		t.Errorf("set %b", set)
	}
	if s := set.String(); s != "Mon,Fri,Sun" {
		t.Errorf("String() = %q", s)
	}
	for _, bad := range [][]string{{}, {"Mon", "Funday"}, {"Mon", "mon"}, {""}, {"Monday"}} {
		if _, err := ParseScheduleDays(bad); err == nil {
			t.Errorf("ParseScheduleDays(%q): expected error", bad)
		}
	}
}

func TestParseScheduleDate(t *testing.T) {
	valid := []struct {
		in   string
		want ScheduleDate
	}{
		{"", ScheduleDate{}},
		{"2026-12-24", ScheduleDate{2026, time.December, 24}},
		{"12-24", ScheduleDate{0, time.December, 24}},
		{"02-29", ScheduleDate{0, time.February, 29}},
		{"2028-02-29", ScheduleDate{2028, time.February, 29}},
	}
	for _, c := range valid {
		got, err := ParseScheduleDate(c.in)
		if err != nil || got != c.want {
			t.Errorf("ParseScheduleDate(%q) = %+v, %v; want %+v", c.in, got, err, c.want)
		}
		if got.String() != strings.TrimSpace(c.in) {
			t.Errorf("String() = %q, want %q", got.String(), c.in)
		}
	}
	if d, _ := ParseScheduleDate("12-24"); !d.Yearly() {
		t.Error("MM-DD should be yearly")
	}
	if d, _ := ParseScheduleDate("2026-12-24"); d.Yearly() || !d.IsSet() {
		t.Error("YYYY-MM-DD should be one-time")
	}
	for _, bad := range []string{"2027-02-29", "02-30", "13-01", "00-10", "12-00", "2026-1-5", "2026/12/24", "1224", "12-24-2026", "0000-01-01", "+026-12-24", "12-2a"} {
		if _, err := ParseScheduleDate(bad); err == nil {
			t.Errorf("ParseScheduleDate(%q): expected error", bad)
		}
	}
}

func TestParseScheduleEntry(t *testing.T) {
	r, err := ParseScheduleEntry(ScheduleEntry{At: "Sunset-30m", Days: []string{"Fri", "Mon"}, OnlyFromOff: true})
	if err != nil {
		t.Fatal(err)
	}
	if r.String() != "sunset-30m Mon,Fri" || !r.OnlyFromOff {
		t.Errorf("got %q %+v", r.String(), r)
	}
	e := r.Entry()
	if e.At != "sunset-30m" || strings.Join(e.Days, ",") != "Mon,Fri" || !e.OnlyFromOff || e.Date != "" {
		t.Errorf("Entry() = %+v", e)
	}
	r, err = ParseScheduleEntry(ScheduleEntry{At: "16:00", Date: "12-24"})
	if err != nil || r.String() != "16:00 on 12-24" {
		t.Errorf("got %q, %v", r.String(), err)
	}
	if _, err := ParseScheduleEntry(ScheduleEntry{At: "16:00", Days: []string{"Mon"}, Date: "12-24"}); err == nil ||
		!strings.Contains(err.Error(), "Days and Date") {
		t.Errorf("Days with Date: %v", err)
	}
}

func TestNormalizeScheduleEntry(t *testing.T) {
	got := NormalizeScheduleEntry(ScheduleEntry{At: " SunSet+90m ", Days: []string{" mon", "FRI ", "xyz"}, Date: " ", OnlyFromOff: true})
	if got.At != "sunset+90m" || strings.Join(got.Days, ",") != "Mon,Fri,xyz" || got.Date != "" || !got.OnlyFromOff {
		t.Errorf("got %+v", got)
	}
	if NormalizeScheduleEntry(ScheduleEntry{At: "07:00"}).Days != nil {
		t.Error("absent Days must stay absent")
	}
}

func fp(v float64) *float64 { return &v }

func TestLocationHelpers(t *testing.T) {
	var nilLoc *Location
	if _, _, ok := nilLoc.Coordinates(); ok {
		t.Error("nil location has coordinates")
	}
	l := &Location{Latitude: fp(52.2), Longitude: fp(21)}
	lat, lon, ok := l.Coordinates()
	if !ok || lat != 52.2 || lon != 21 {
		t.Errorf("Coordinates() = %v %v %v", lat, lon, ok)
	}
	c := l.Clone()
	*c.Latitude = 1
	if *l.Latitude != 52.2 {
		t.Error("Clone shares the latitude pointer")
	}
	if nilLoc.Clone() != nil {
		t.Error("Clone of nil")
	}
}

func scenesWith(states ...ScheduleState) []ScheduleScene {
	return []ScheduleScene{{Name: "Porch", States: states}}
}

// TestValidateSchedules covers the validation part of AC1.
func TestValidateSchedules(t *testing.T) {
	warsaw := &Location{Latitude: fp(52.2297), Longitude: fp(21.0122)}
	plan := scenesWith(
		ScheduleState{Name: "Off", Schedules: []ScheduleEntry{{At: "23:30"}, {At: "sunrise+15m"}}},
		ScheduleState{Name: "On", Schedules: []ScheduleEntry{
			{At: "sunset-30m", OnlyFromOff: true},
			{At: "06:00", Days: []string{"Mon", "Tue", "Wed", "Thu", "Fri"}},
			{At: "16:00", Date: "12-24"},
		}},
	)
	if errs := ValidateSchedules(plan, warsaw); len(errs) != 0 {
		t.Fatalf("plan example: %v", errs)
	}

	valid := []struct {
		name   string
		scenes []ScheduleScene
		loc    *Location
	}{
		{"no schedules, no location", scenesWith(ScheduleState{Name: "Off"}), nil},
		{"clock only, no location", scenesWith(ScheduleState{Name: "On", Schedules: []ScheduleEntry{{At: "07:00"}}}), nil},
		{"empty Location object", scenesWith(ScheduleState{Name: "On", Schedules: []ScheduleEntry{{At: "07:00"}}}), &Location{}},
		{"zero coordinates", scenesWith(ScheduleState{Name: "On", Schedules: []ScheduleEntry{{At: "sunset"}}}), &Location{Latitude: fp(0), Longitude: fp(0)}},
		{"range limits", nil, &Location{Latitude: fp(-90), Longitude: fp(180)}},
		{"OnlyFromOff on state 0", scenesWith(ScheduleState{Name: "Off", Schedules: []ScheduleEntry{{At: "07:00", OnlyFromOff: true}}}), nil},
		{"same time, different days", scenesWith(ScheduleState{Name: "On", Schedules: []ScheduleEntry{
			{At: "07:00", Days: []string{"Mon"}}, {At: "07:00", Days: []string{"Tue"}}, {At: "07:00"}, {At: "07:00", Date: "12-24"}}}), nil},
		{"same entry in two states", scenesWith(
			ScheduleState{Name: "A", Schedules: []ScheduleEntry{{At: "07:00"}}},
			ScheduleState{Name: "B", Schedules: []ScheduleEntry{{At: "07:00"}}}), nil},
		{"one-time date in the past", scenesWith(ScheduleState{Name: "On", Schedules: []ScheduleEntry{{At: "07:00", Date: "2020-01-01"}}}), nil},
	}
	for _, c := range valid {
		if errs := ValidateSchedules(c.scenes, c.loc); len(errs) != 0 {
			t.Errorf("%s: unexpected errors %v", c.name, errs)
		}
	}

	invalid := []struct {
		name   string
		entry  ScheduleEntry
		loc    *Location
		expect []string
	}{
		{"bad clock", ScheduleEntry{At: "25:00"}, warsaw, []string{`schedule #1 ("25:00")`, "HH:MM"}},
		{"dangling sign", ScheduleEntry{At: "sunset+"}, warsaw, []string{`("sunset+")`, "expected a duration"}},
		{"offset over 12h", ScheduleEntry{At: "sunset+13h"}, warsaw, []string{"exceeds the maximum"}},
		{"offset not whole minutes", ScheduleEntry{At: "sunrise+90s"}, warsaw, []string{"whole number of minutes"}},
		{"offset overflowing whole minutes", ScheduleEntry{At: "sunset+9223372036s"}, warsaw, []string{"exceeds the maximum"}},
		{"unknown weekday", ScheduleEntry{At: "07:00", Days: []string{"Mon", "Xyz"}}, nil, []string{`unknown weekday "Xyz"`}},
		{"empty Days", ScheduleEntry{At: "07:00", Days: []string{}}, nil, []string{"Days is empty"}},
		{"Days with Date", ScheduleEntry{At: "07:00", Days: []string{"Mon"}, Date: "12-24"}, nil, []string{"Days and Date"}},
		{"bad Date", ScheduleEntry{At: "07:00", Date: "2026-02-30"}, nil, []string{"invalid Date"}},
		{"sun entry without Location", ScheduleEntry{At: "sunset"}, nil, []string{`scene "Porch" state "On" schedule #1 ("sunset")`, "Location"}},
		{"sun entry with empty Location", ScheduleEntry{At: "dusk"}, &Location{}, []string{"needs the controller's Location"}},
		{"latitude missing", ScheduleEntry{At: "sunset"}, &Location{Longitude: fp(21)}, []string{"Location.Latitude is missing"}},
		{"longitude missing", ScheduleEntry{At: "07:00"}, &Location{Latitude: fp(52)}, []string{"Location.Longitude is missing"}},
		{"latitude out of range", ScheduleEntry{At: "07:00"}, &Location{Latitude: fp(90.5), Longitude: fp(0)}, []string{"Location.Latitude 90.5 out of range"}},
		{"longitude out of range", ScheduleEntry{At: "sunset"}, &Location{Latitude: fp(0), Longitude: fp(-180.1)}, []string{"Location.Longitude -180.1 out of range"}},
	}
	for _, c := range invalid {
		errs := ValidateSchedules(scenesWith(ScheduleState{Name: "On", Schedules: []ScheduleEntry{c.entry}}), c.loc)
		if len(errs) != 1 {
			t.Errorf("%s: got %d errors %v, want 1", c.name, len(errs), errs)
			continue
		}
		for _, want := range c.expect {
			if !strings.Contains(errs[0].Error(), want) {
				t.Errorf("%s: error %q does not mention %q", c.name, errs[0], want)
			}
		}
	}

	// AC7(i): two identical entries in one state are rejected; OnlyFromOff
	// and Days order do not make them different.
	dup := scenesWith(ScheduleState{Name: "On", Schedules: []ScheduleEntry{
		{At: "Sunset-30m", Days: []string{"Mon", "Fri"}},
		{At: "07:00"},
		{At: "sunset-30m", Days: []string{"fri", "mon"}, OnlyFromOff: true},
	}})
	errs := ValidateSchedules(dup, warsaw)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), `schedule #3 ("sunset-30m")`) || !strings.Contains(errs[0].Error(), "schedule #1") {
		t.Errorf("duplicate: %v", errs)
	}
	// Equivalent spellings of one offset are duplicates too.
	dup = scenesWith(ScheduleState{Name: "On", Schedules: []ScheduleEntry{{At: "sunset+90m"}, {At: "sunset+1h30m"}}})
	if errs := ValidateSchedules(dup, warsaw); len(errs) != 1 {
		t.Errorf("equivalent offsets: %v", errs)
	}

	// Errors are collected across scenes and states, and a Location error
	// does not need a schedule to refer to.
	many := []ScheduleScene{
		{Name: "A", States: []ScheduleState{{Name: "Off", Schedules: []ScheduleEntry{{At: "x"}}}}},
		{Name: "B", States: []ScheduleState{{Name: "Off"}, {Name: "On", Schedules: []ScheduleEntry{{At: "07:00"}, {At: "7:00"}}}}},
	}
	errs = ValidateSchedules(many, &Location{Latitude: fp(100)})
	if len(errs) != 4 {
		t.Fatalf("got %d errors, want 4: %v", len(errs), errs)
	}
	if !strings.Contains(errs[2].Error(), `scene "A" state "Off" schedule #1`) || !strings.Contains(errs[3].Error(), `scene "B" state "On" schedule #2 ("7:00")`) {
		t.Errorf("labels: %v", errs)
	}
}
