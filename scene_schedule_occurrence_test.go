package swkit

import (
	"testing"
	"time"
	_ "time/tzdata" // fixed zones (Europe/Warsaw, …) on any host

	"github.com/hubertat/swkit/app"
	"github.com/hubertat/swkit/sun"
)

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load %s: %v", name, err)
	}
	return loc
}

func mustRule(t *testing.T, e app.ScheduleEntry) app.ScheduleRule {
	t.Helper()
	r, err := app.ParseScheduleEntry(e)
	if err != nil {
		t.Fatalf("parse %+v: %v", e, err)
	}
	return r
}

func ptr(v float64) *float64 { return &v }

var warsawSite = &app.Location{Latitude: ptr(52.2297), Longitude: ptr(21.0122)}

func warsawResolver(t *testing.T) scheduleResolver {
	return newScheduleResolver(mustZone(t, "Europe/Warsaw"), warsawSite)
}

func TestCivilDayDST(t *testing.T) {
	waw := mustZone(t, "Europe/Warsaw")
	cases := []struct {
		d    civilDate
		want time.Duration
	}{
		{civilDate{2026, 3, 28}, 24 * time.Hour},
		{civilDate{2026, 3, 29}, 23 * time.Hour},
		{civilDate{2026, 10, 25}, 25 * time.Hour},
	}
	for _, c := range cases {
		s, e, ok := civilDay(c.d, waw)
		if !ok || e.Sub(s) != c.want {
			t.Errorf("%s: %s..%s ok=%v, want %s long", c.d, s, e, ok, c.want)
		}
		if !s.Equal(time.Date(c.d.year, c.d.month, c.d.day, 0, 0, 0, 0, waw)) {
			t.Errorf("%s: start %s is not local midnight", c.d, s)
		}
	}

	// America/Santiago springs forward at midnight: 2026-09-06 starts at
	// 01:00 local, which time.Date(…, 0, 0, …) gets wrong.
	scl := mustZone(t, "America/Santiago")
	s, e, ok := civilDay(civilDate{2026, 9, 6}, scl)
	if !ok || e.Sub(s) != 23*time.Hour {
		t.Fatalf("Santiago 2026-09-06: %s..%s ok=%v", s, e, ok)
	}
	if lt := s.In(scl); lt.Day() != 6 || lt.Hour() != 1 || dateOf(s.Add(-time.Second), scl).day != 5 {
		t.Errorf("Santiago day starts at %s", lt)
	}
	prevStart, prevEnd, _ := civilDay(civilDate{2026, 9, 5}, scl)
	if !prevEnd.Equal(s) || prevEnd.Sub(prevStart) != 24*time.Hour {
		t.Errorf("Santiago 2026-09-05: %s..%s", prevStart, prevEnd)
	}

	// Samoa skipped 2011-12-30 entirely.
	if _, _, ok := civilDay(civilDate{2011, 12, 30}, mustZone(t, "Pacific/Apia")); ok {
		t.Error("Apia 2011-12-30 should not exist")
	}
	// Fixed zones and UTC.
	if s, e, ok := civilDay(civilDate{2026, 1, 1}, time.UTC); !ok || e.Sub(s) != 24*time.Hour || s.Hour() != 0 {
		t.Errorf("UTC day %s..%s", s, e)
	}
}

// TestDSTClockRules covers AC6 and Q9.
func TestDSTClockRules(t *testing.T) {
	r := warsawResolver(t)
	rule := mustRule(t, app.ScheduleEntry{At: "02:30"})

	_, ok, reason := r.occurrence(rule, civilDate{2026, 3, 29})
	if ok || reason != reasonDSTGap {
		t.Errorf("2026-03-29 02:30: ok=%v reason=%q, want dst gap", ok, reason)
	}
	at, ok, _ := r.occurrence(rule, civilDate{2026, 10, 25})
	if !ok || !at.Equal(time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC)) {
		t.Errorf("2026-10-25 02:30: %s ok=%v, want 00:30 UTC", at.UTC(), ok)
	}
	// Exactly one occurrence across the fold, none across the gap.
	day := func(m time.Month, d int) (time.Time, time.Time) {
		s, e, _ := civilDay(civilDate{2026, m, d}, r.loc)
		return s.Add(-time.Nanosecond), e.Add(-time.Nanosecond)
	}
	if s, e := day(10, 25); len(r.occurrencesIn(rule, s, e)) != 1 {
		t.Errorf("fold day: %d occurrences, want 1", len(r.occurrencesIn(rule, s, e)))
	}
	if s, e := day(3, 29); len(r.occurrencesIn(rule, s, e)) != 0 {
		t.Error("gap day: want no occurrence")
	}
	// The forecast across the gap moves to the next day.
	next, ok := r.nextRuleOccurrence(rule, time.Date(2026, 3, 28, 3, 0, 0, 0, r.loc))
	if !ok || !next.Equal(time.Date(2026, 3, 30, 2, 30, 0, 0, r.loc)) {
		t.Errorf("next after the gap: %s", next)
	}
}

// TestClockRuleFilters covers AC4.
func TestClockRuleFilters(t *testing.T) {
	r := warsawResolver(t)
	loc := r.loc
	after := time.Date(2026, 11, 30, 12, 0, 0, 0, loc) // a Monday

	check := func(name string, e app.ScheduleEntry, n int, want []time.Time, wantNote string) {
		t.Helper()
		got, note := r.forecast(mustRule(t, e), after, n)
		if note != wantNote {
			t.Errorf("%s: note %q, want %q", name, note, wantNote)
		}
		if len(got) != len(want) {
			t.Errorf("%s: got %v, want %v", name, got, want)
			return
		}
		for i := range got {
			if !got[i].Equal(want[i]) {
				t.Errorf("%s: [%d] %s, want %s", name, i, got[i], want[i])
			}
		}
	}
	at := func(y int, m time.Month, d, hh, mm int) time.Time { return time.Date(y, m, d, hh, mm, 0, 0, loc) }

	check("every day, later today", app.ScheduleEntry{At: "18:00"}, 3,
		[]time.Time{at(2026, 11, 30, 18, 0), at(2026, 12, 1, 18, 0), at(2026, 12, 2, 18, 0)}, "")
	check("every day, already passed today", app.ScheduleEntry{At: "07:00"}, 2,
		[]time.Time{at(2026, 12, 1, 7, 0), at(2026, 12, 2, 7, 0)}, "")
	check("exactly now is not after", app.ScheduleEntry{At: "12:00"}, 1,
		[]time.Time{at(2026, 12, 1, 12, 0)}, "")
	check("weekdays", app.ScheduleEntry{At: "06:00", Days: []string{"Mon", "Fri"}}, 3,
		[]time.Time{at(2026, 12, 4, 6, 0), at(2026, 12, 7, 6, 0), at(2026, 12, 11, 6, 0)}, "")
	check("one-time date", app.ScheduleEntry{At: "16:00", Date: "2026-12-24"}, 3,
		[]time.Time{at(2026, 12, 24, 16, 0)}, "")
	check("one-time date beyond 366 days", app.ScheduleEntry{At: "16:00", Date: "2031-06-01"}, 1,
		[]time.Time{at(2031, 6, 1, 16, 0)}, "")
	check("one-time date expired", app.ScheduleEntry{At: "16:00", Date: "2026-11-29"}, 1, nil, noteExpired)
	check("one-time date earlier today", app.ScheduleEntry{At: "11:59", Date: "2026-11-30"}, 1, nil, noteExpired)
	check("yearly date", app.ScheduleEntry{At: "16:00", Date: "12-24"}, 2,
		[]time.Time{at(2026, 12, 24, 16, 0), at(2027, 12, 24, 16, 0)}, "")
	check("yearly date passed this year", app.ScheduleEntry{At: "08:00", Date: "01-01"}, 1,
		[]time.Time{at(2027, 1, 1, 8, 0)}, "")
	check("02-29 fires in leap years", app.ScheduleEntry{At: "09:00", Date: "02-29"}, 2,
		[]time.Time{at(2028, 2, 29, 9, 0), at(2032, 2, 29, 9, 0)}, "")
	check("one-time 02-29", app.ScheduleEntry{At: "09:00", Date: "2028-02-29"}, 1,
		[]time.Time{at(2028, 2, 29, 9, 0)}, "")
	check("one-time date in a DST gap", app.ScheduleEntry{At: "02:30", Date: "2027-03-28"}, 1, nil, noteNoEvent)

	// occurrence reports the filter, not just the time.
	mon := mustRule(t, app.ScheduleEntry{At: "06:00", Days: []string{"Mon"}})
	if _, ok, reason := r.occurrence(mon, civilDate{2026, 12, 1}); ok || reason != "" {
		t.Errorf("Tuesday for a Monday rule: ok=%v reason=%q", ok, reason)
	}
	if got, ok, _ := r.occurrence(mon, civilDate{2026, 11, 30}); !ok || !got.Equal(at(2026, 11, 30, 6, 0)) {
		t.Errorf("Monday rule on Monday: %s %v", got, ok)
	}
	leap := mustRule(t, app.ScheduleEntry{At: "09:00", Date: "02-29"})
	if _, ok, _ := r.occurrence(leap, civilDate{2027, 2, 29}); ok {
		t.Error("02-29 in a non-leap year")
	}
}

// TestSunRules covers the resolver part of AC5: sun rules resolve to the
// computed crossing plus the offset, and offsets crossing midnight keep the
// anchor date's filter.
func TestSunRules(t *testing.T) {
	r := warsawResolver(t)
	loc := r.loc
	d := civilDate{2026, 11, 30} // Monday
	s, e, _ := civilDay(d, loc)
	rise, set := sun.Crossings(s, e, 52.2297, 21.0122, sun.SunriseAltitude)
	dawn, dusk := sun.Crossings(s, e, 52.2297, 21.0122, sun.CivilTwilightAltitude)

	cases := []struct {
		at   string
		want time.Time
	}{
		{"sunset-30m", set.Time.Add(-30 * time.Minute)},
		{"sunrise+1h15m", rise.Time.Add(75 * time.Minute)},
		{"sunrise", rise.Time},
		{"dawn", dawn.Time},
		{"dusk+5m", dusk.Time.Add(5 * time.Minute)},
	}
	for _, c := range cases {
		got, ok, _ := r.occurrence(mustRule(t, app.ScheduleEntry{At: c.at}), d)
		if !ok || !got.Equal(c.want) {
			t.Errorf("%s: %s ok=%v, want %s", c.at, got, ok, c.want)
		}
	}
	if lt := set.Time.In(loc); lt.Hour() != 15 || lt.Minute() < 20 || lt.Minute() > 30 {
		t.Errorf("Warsaw sunset 2026-11-30 at %s, expected about 15:25", lt)
	}

	// Offsets crossing midnight. "sunrise-12h" on a Monday anchor fires on
	// Sunday evening; "sunset+12h" on a Monday anchor fires early Tuesday.
	early := mustRule(t, app.ScheduleEntry{At: "sunrise-12h", Days: []string{"Mon"}})
	late := mustRule(t, app.ScheduleEntry{At: "sunset+12h", Days: []string{"Mon"}})
	sunday, tuesday := civilDate{2026, 11, 29}, civilDate{2026, 12, 1}
	sStart, _, _ := civilDay(sunday, loc)
	_, tEnd, _ := civilDay(tuesday, loc)

	occ := r.occurrencesIn(early, sStart, tEnd)
	if len(occ) != 1 || occ[0].anchor != d || dateOf(occ[0].at, loc) != sunday || !occ[0].at.Equal(rise.Time.Add(-12*time.Hour)) {
		t.Errorf("sunrise-12h Mon: %+v", occ)
	}
	occ = r.occurrencesIn(late, sStart, tEnd)
	if len(occ) != 1 || occ[0].anchor != d || dateOf(occ[0].at, loc) != tuesday || !occ[0].at.Equal(set.Time.Add(12*time.Hour)) {
		t.Errorf("sunset+12h Mon: %+v", occ)
	}
	// A Sunday-only rule with the same offset does not fire on Sunday evening
	// (its anchor would be Sunday, firing Saturday evening).
	sundayEarly := mustRule(t, app.ScheduleEntry{At: "sunrise-12h", Days: []string{"Sun"}})
	if occ := r.occurrencesIn(sundayEarly, sStart, tEnd); len(occ) != 0 {
		t.Errorf("sunrise-12h Sun within Sun..Tue: %+v", occ)
	}
	// The window helper examines only the anchor dates that can reach it.
	win := r.occurrencesIn(early, rise.Time.Add(-12*time.Hour-time.Minute), rise.Time.Add(-12*time.Hour))
	if len(win) != 1 {
		t.Errorf("5-minute window: %+v", win)
	}
	if r.occurrencesIn(early, rise.Time.Add(-12*time.Hour), rise.Time.Add(-12*time.Hour+time.Minute)) != nil {
		t.Error("window (after, upTo] must exclude after")
	}

	// No site: sun rules do not resolve.
	noSite := newScheduleResolver(loc, nil)
	if _, ok, reason := noSite.occurrence(mustRule(t, app.ScheduleEntry{At: "sunset"}), d); ok || reason != reasonNoLocation {
		t.Errorf("no site: ok=%v reason=%q", ok, reason)
	}
	if _, note := noSite.forecast(mustRule(t, app.ScheduleEntry{At: "sunset"}), s, 1); note != noteNoLocation {
		t.Errorf("no site forecast note %q", note)
	}
}

// TestExpiredJudgedByInstant covers the AC12 rule that a one-time sun entry
// is expired by its fire instant, not its date, for offsets crossing
// midnight in both directions.
func TestExpiredJudgedByInstant(t *testing.T) {
	r := warsawResolver(t)
	loc := r.loc

	// Date 2026-11-30 + sunset+12h fires about 03:25 on 2026-12-01.
	late := mustRule(t, app.ScheduleEntry{At: "sunset+12h", Date: "2026-11-30"})
	fire, ok, _ := r.occurrence(late, civilDate{2026, 11, 30})
	if !ok || dateOf(fire, loc) != (civilDate{2026, 12, 1}) {
		t.Fatalf("sunset+12h fires %s", fire)
	}
	if got, note := r.forecast(late, time.Date(2026, 12, 1, 1, 0, 0, 0, loc), 1); note != "" || len(got) != 1 || !got[0].Equal(fire) {
		t.Errorf("after its date, before its instant: %v %q", got, note)
	}
	if _, note := r.forecast(late, fire, 1); note != noteExpired {
		t.Errorf("at its instant: note %q", note)
	}

	// Date 2026-12-01 + sunrise-12h fires about 19:40 on 2026-11-30.
	early := mustRule(t, app.ScheduleEntry{At: "sunrise-12h", Date: "2026-12-01"})
	fire, ok, _ = r.occurrence(early, civilDate{2026, 12, 1})
	if !ok || dateOf(fire, loc) != (civilDate{2026, 11, 30}) {
		t.Fatalf("sunrise-12h fires %s", fire)
	}
	if got, note := r.forecast(early, fire.Add(-time.Minute), 1); note != "" || len(got) != 1 {
		t.Errorf("before its instant: %v %q", got, note)
	}
	if _, note := r.forecast(early, time.Date(2026, 11, 30, 23, 0, 0, 0, loc), 1); note != noteExpired {
		t.Errorf("before its date, after its instant: note %q", note)
	}
}

// TestPolarRules: absent sun events (Q10) and the forecast notes of AC12.
func TestPolarRules(t *testing.T) {
	oslo := mustZone(t, "Europe/Oslo")
	tromso := newScheduleResolver(oslo, &app.Location{Latitude: ptr(69.6492), Longitude: ptr(18.9553)})

	sunset := mustRule(t, app.ScheduleEntry{At: "sunset"})
	if _, ok, reason := tromso.occurrence(sunset, civilDate{2026, 6, 21}); ok || reason != "no sunset on that date" {
		t.Errorf("Tromsø midsummer sunset: ok=%v reason=%q", ok, reason)
	}
	if _, ok, reason := tromso.occurrence(mustRule(t, app.ScheduleEntry{At: "sunrise+10m"}), civilDate{2026, 12, 21}); ok || reason != "no sunrise on that date" {
		t.Errorf("Tromsø midwinter sunrise: ok=%v reason=%q", ok, reason)
	}
	if _, ok, _ := tromso.occurrence(mustRule(t, app.ScheduleEntry{At: "dusk"}), civilDate{2026, 12, 21}); !ok {
		t.Error("Tromsø midwinter dusk should exist")
	}
	// A one-time sun entry on a date without the event.
	if _, note := tromso.forecast(mustRule(t, app.ScheduleEntry{At: "sunset", Date: "2027-06-21"}), time.Date(2026, 11, 30, 0, 0, 0, 0, oslo), 1); note != noteNoEvent {
		t.Errorf("one-time sunset at midsummer: note %q", note)
	}
	// The recurring forecast skips the polar night and finds the first
	// sunrise after it.
	after := time.Date(2026, 12, 1, 0, 0, 0, 0, oslo)
	got, note := tromso.forecast(mustRule(t, app.ScheduleEntry{At: "sunrise"}), after, 1)
	if note != "" || len(got) != 1 || got[0].In(oslo).Month() != time.January {
		t.Errorf("first sunrise after the polar night: %v %q", got, note)
	}

	// At the North Pole each event happens about once a year. Exclude the
	// weekdays of every sunrise in the horizon and nothing is left.
	pole := newScheduleResolver(time.UTC, &app.Location{Latitude: ptr(90), Longitude: ptr(0)})
	everyDay := mustRule(t, app.ScheduleEntry{At: "sunrise"})
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	all, _ := pole.forecast(everyDay, start, 5)
	if len(all) == 0 {
		t.Fatal("no sunrise at the pole in 366 days")
	}
	used := map[time.Weekday]bool{}
	for _, a := range all {
		used[a.Weekday()] = true
	}
	var days []string
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		if !used[wd] {
			days = append(days, app.WeekdayCode(wd))
		}
	}
	if _, note := pole.forecast(mustRule(t, app.ScheduleEntry{At: "sunrise", Days: days}), start, 1); note != noteNone366Days {
		t.Errorf("polar rule with no event: note %q", note)
	}
	if _, note := pole.forecast(mustRule(t, app.ScheduleEntry{At: "sunset", Date: "06-21"}), start, 1); note != noteNone8Years {
		t.Errorf("yearly sunset at the pole in June: note %q", note)
	}
}

func TestNextOccurrence(t *testing.T) {
	r := warsawResolver(t)
	loc := r.loc
	after := time.Date(2026, 11, 30, 12, 0, 0, 0, loc)
	rules := []app.ScheduleRule{
		mustRule(t, app.ScheduleEntry{At: "23:30"}),
		mustRule(t, app.ScheduleEntry{At: "sunset-30m", OnlyFromOff: true}),
		mustRule(t, app.ScheduleEntry{At: "16:00", Date: "12-24"}),
	}
	at, idx, ok := r.nextOccurrence(rules, after)
	if !ok || idx != 1 || at.In(loc).Hour() != 14 {
		t.Errorf("next: %s idx=%d ok=%v, want the sunset-30m entry (OnlyFromOff still reported)", at, idx, ok)
	}
	// Ties go to the lower index.
	tie := []app.ScheduleRule{
		mustRule(t, app.ScheduleEntry{At: "18:00", Days: []string{"Mon"}}),
		mustRule(t, app.ScheduleEntry{At: "18:00"}),
	}
	if _, idx, _ := r.nextOccurrence(tie, after); idx != 0 {
		t.Errorf("tie: index %d, want 0", idx)
	}
	if _, idx, ok := r.nextOccurrence([]app.ScheduleRule{mustRule(t, app.ScheduleEntry{At: "16:00", Date: "2020-01-01"})}, after); ok || idx != -1 {
		t.Errorf("expired only: idx=%d ok=%v", idx, ok)
	}
	if _, _, ok := r.nextOccurrence(nil, after); ok {
		t.Error("no rules")
	}
}
