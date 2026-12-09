package swkit

import (
	"fmt"
	"sync"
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
	// Independent expectations: a closed-form evaluation of the NOAA solar
	// calculator equations (not sun.Crossings), Warsaw 2026-11-30, in UTC.
	independent := []struct {
		name      string
		got, want time.Time
	}{
		{"sunrise", rise.Time, time.Date(2026, 11, 30, 6, 21, 1, 0, time.UTC)},
		{"sunset", set.Time, time.Date(2026, 11, 30, 14, 27, 47, 0, time.UTC)},
		{"dawn", dawn.Time, time.Date(2026, 11, 30, 5, 41, 14, 0, time.UTC)},
		{"dusk", dusk.Time, time.Date(2026, 11, 30, 15, 7, 33, 0, time.UTC)},
	}
	for _, c := range independent {
		if d := c.got.Sub(c.want).Abs(); d > time.Minute {
			t.Errorf("%s %s, independent value %s (off by %s)", c.name, c.got.UTC(), c.want, d)
		}
	}
	// The resolver's own instants against the same independent values.
	for _, c := range []struct {
		at   string
		want time.Time
	}{
		{"sunset-30m", time.Date(2026, 11, 30, 13, 57, 47, 0, time.UTC)},
		{"sunrise+1h15m", time.Date(2026, 11, 30, 7, 36, 1, 0, time.UTC)},
		{"dusk+5m", time.Date(2026, 11, 30, 15, 12, 33, 0, time.UTC)},
	} {
		got, ok, _ := r.occurrence(mustRule(t, app.ScheduleEntry{At: c.at}), d)
		if !ok || got.Sub(c.want).Abs() > time.Minute {
			t.Errorf("%s: %s ok=%v, independent value %s", c.at, got.UTC(), ok, c.want)
		}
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
	// A short window computes the sun crossings of the one anchor date that
	// can reach it, not of every date within the maximum offset.
	fresh := newScheduleResolver(loc, warsawSite)
	everyDay := mustRule(t, app.ScheduleEntry{At: "sunrise-12h"})
	rf := rise.Time.Add(-12 * time.Hour)
	win := fresh.occurrencesIn(everyDay, rf.Add(-time.Minute), rf)
	if len(win) != 1 || win[0].anchor != d || !win[0].at.Equal(rf) {
		t.Errorf("1-minute window: %+v, want the %s anchor at %s", win, d, rf)
	}
	if n := fresh.cache.len(); n != 1 {
		t.Errorf("1-minute window computed %d dates, want 1", n)
	}
	if fresh.occurrencesIn(everyDay, rf, rf.Add(time.Minute)) != nil {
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

// benchRules is a 5-rule scene, two of them sun rules.
func benchRules(b *testing.B) []app.ScheduleRule {
	b.Helper()
	var rules []app.ScheduleRule
	for _, e := range []app.ScheduleEntry{
		{At: "06:30", Days: []string{"Mon", "Tue", "Wed", "Thu", "Fri"}},
		{At: "sunset-30m"},
		{At: "sunrise+15m", Days: []string{"Sat", "Sun"}},
		{At: "23:00"},
		{At: "16:00", Date: "12-24"},
	} {
		r, err := app.ParseScheduleEntry(e)
		if err != nil {
			b.Fatal(err)
		}
		rules = append(rules, r)
	}
	return rules
}

func benchResolver(b *testing.B) scheduleResolver {
	loc, err := time.LoadLocation("Europe/Warsaw")
	if err != nil {
		b.Fatal(err)
	}
	return newScheduleResolver(loc, warsawSite)
}

func BenchmarkNextOccurrence(b *testing.B) {
	r, rules := benchResolver(b), benchRules(b)
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, r.loc)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ok := r.nextOccurrence(rules, base.Add(time.Duration(i%1440)*time.Minute)); !ok {
			b.Fatal("no occurrence")
		}
	}
}

// BenchmarkOccurrencesIn15s is the scheduler's tick: every rule, a 15 s window.
func BenchmarkOccurrencesIn15s(b *testing.B) {
	r, rules := benchResolver(b), benchRules(b)
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, r.loc)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		after := base.Add(time.Duration(i%5760) * 15 * time.Second)
		for _, rule := range rules {
			r.occurrencesIn(rule, after, after.Add(15*time.Second))
		}
	}
}

// The Cold variants step a day per iteration through a span far larger than
// the sun cache, so every iteration computes its sun crossings from scratch.
func BenchmarkNextOccurrenceCold(b *testing.B) {
	r, rules := benchResolver(b), benchRules(b)
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, r.loc)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ok := r.nextOccurrence(rules, base.AddDate(0, 0, i%20000)); !ok {
			b.Fatal("no occurrence")
		}
	}
}

func BenchmarkOccurrencesIn15sCold(b *testing.B) {
	r, rules := benchResolver(b), benchRules(b)
	base := time.Date(2026, 11, 30, 12, 0, 0, 0, r.loc)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		after := base.AddDate(0, 0, i%20000)
		for _, rule := range rules {
			r.occurrencesIn(rule, after, after.Add(15*time.Second))
		}
	}
}

// TestOneTimeDateOtherYear: a one-time date does not fire on the same month
// and day of another year.
func TestOneTimeDateOtherYear(t *testing.T) {
	r := warsawResolver(t)
	rule := mustRule(t, app.ScheduleEntry{At: "16:00", Date: "2026-12-24"})
	for _, year := range []int{2025, 2027} {
		from := time.Date(year, 12, 24, 0, 0, 0, 0, r.loc)
		if got := r.occurrencesIn(rule, from, from.Add(24*time.Hour)); len(got) != 0 {
			t.Errorf("%d-12-24: %+v, want none", year, got)
		}
	}
	from := time.Date(2026, 12, 24, 0, 0, 0, 0, r.loc)
	if got := r.occurrencesIn(rule, from, from.Add(24*time.Hour)); len(got) != 1 {
		t.Errorf("2026-12-24: %+v, want one", got)
	}
}

// TestPositiveOffsetAnchoredOnPreviousDate: sunset+9h and sunset+12h fire
// after local midnight on the day after their anchor date; both the scan and
// the forecast must look back to that anchor.
func TestPositiveOffsetAnchoredOnPreviousDate(t *testing.T) {
	r := warsawResolver(t)
	loc := r.loc
	mon := civilDate{2026, 11, 30}
	tue := civilDate{2026, 12, 1}

	// 15 s window ending on the occurrence, which is just after midnight.
	near := mustRule(t, app.ScheduleEntry{At: "sunset+9h", Days: []string{"Mon"}})
	fire, ok, _ := r.occurrence(near, mon)
	if !ok || dateOf(fire, loc) != tue || fire.In(loc).Hour() != 0 {
		t.Fatalf("sunset+9h fires %s ok=%v, want shortly after midnight on Tuesday", fire, ok)
	}
	after := fire.Add(-15 * time.Second)
	if dateOf(after, loc) != tue {
		t.Fatalf("test premise: window must start on Tuesday, starts %s", after.In(loc))
	}
	got := r.occurrencesIn(near, after, fire)
	if len(got) != 1 || got[0].anchor != mon || !got[0].at.Equal(fire) {
		t.Errorf("15 s window after midnight: %+v, want the Monday-anchored occurrence at %s", got, fire)
	}

	// Forecast and next-occurrence from 01:00 on the day after the anchor.
	late := mustRule(t, app.ScheduleEntry{At: "sunset+12h", Days: []string{"Mon"}})
	fire12, ok, _ := r.occurrence(late, mon)
	if !ok || dateOf(fire12, loc) != tue {
		t.Fatalf("sunset+12h fires %s", fire12)
	}
	since := time.Date(2026, 12, 1, 1, 0, 0, 0, loc)
	if ts, note := r.forecast(late, since, 1); note != "" || len(ts) != 1 || !ts[0].Equal(fire12) {
		t.Errorf("forecast from 01:00 Tuesday: %v %q, want %s", ts, note, fire12)
	}
	if at, idx, ok := r.nextOccurrence([]app.ScheduleRule{late}, since); !ok || idx != 0 || !at.Equal(fire12) {
		t.Errorf("nextOccurrence from 01:00 Tuesday: %s idx=%d ok=%v, want %s", at, idx, ok, fire12)
	}
}

// TestSunRuleOnNonexistentDate: a yearly 02-29 sun rule has no occurrence on
// 2027-02-29, which must not be read as 2027-03-01.
func TestSunRuleOnNonexistentDate(t *testing.T) {
	r := warsawResolver(t)
	for _, at := range []string{"sunset", "dawn+10m"} {
		rule := mustRule(t, app.ScheduleEntry{At: at, Date: "02-29"})
		if got, ok, reason := r.occurrence(rule, civilDate{2027, 2, 29}); ok || reason != "" {
			t.Errorf("%s on 2027-02-29: %s ok=%v reason=%q, want none", at, got, ok, reason)
		}
		if got, ok, _ := r.occurrence(rule, civilDate{2028, 2, 29}); !ok || dateOf(got, r.loc).day != 29 {
			t.Errorf("%s on 2028-02-29: %s ok=%v", at, got, ok)
		}
	}
}

// TestForecastHorizons pins the yearly (8 years) and recurring (366 days)
// search limits.
func TestForecastHorizons(t *testing.T) {
	r := warsawResolver(t)
	// 2100 is not a leap year: after 2096-02-29 the next 02-29 is 2104, the
	// last year within 8.
	leap := mustRule(t, app.ScheduleEntry{At: "09:00", Date: "02-29"})
	got, note := r.forecast(leap, time.Date(2096, 2, 29, 9, 0, 0, 0, r.loc), 1)
	if want := time.Date(2104, 2, 29, 9, 0, 0, 0, r.loc); note != "" || len(got) != 1 || !got[0].Equal(want) {
		t.Errorf("02-29 after 2096-02-29: %v %q, want %s", got, note, want)
	}

	// At the pole the sun rises about once a year; the next one after
	// 2027-03-18 is almost a year (365 days) away.
	pole := newScheduleResolver(time.UTC, &app.Location{Latitude: ptr(90), Longitude: ptr(0)})
	rise := mustRule(t, app.ScheduleEntry{At: "sunrise"})
	after := time.Date(2027, 3, 18, 17, 51, 10, 0, time.UTC)
	got, note = pole.forecast(rise, after, 1)
	want := time.Date(2028, 3, 17, 23, 38, 39, 0, time.UTC)
	if note != "" || len(got) != 1 || got[0].Sub(want).Abs() > time.Minute {
		t.Errorf("pole sunrise after %s: %v %q, want %s ±60s", after, got, note, want)
	}

	// The pole's sunset is on 2027-09-25 (a Saturday) and 2028-09-24 (a
	// Sunday). A Sunday-only rule asked on 2027-09-24 has its next anchor
	// date exactly 366 days ahead, the last day searched.
	sunSet := mustRule(t, app.ScheduleEntry{At: "sunset", Days: []string{"Sun"}})
	after = time.Date(2027, 9, 24, 12, 0, 0, 0, time.UTC)
	got, note = pole.forecast(sunSet, after, 1)
	want = time.Date(2028, 9, 24, 15, 4, 56, 0, time.UTC)
	if note != "" || len(got) != 1 || got[0].Sub(want).Abs() > time.Minute {
		t.Errorf("pole Sunday sunset after %s: %v %q, want %s ±60s", after, got, note, want)
	}
}

// TestOccurrenceInResolverZone: returned instants carry the resolver's zone,
// so the API prints the controller's local offset.
func TestOccurrenceInResolverZone(t *testing.T) {
	r := warsawResolver(t)
	d := civilDate{2026, 7, 1}
	for _, at := range []string{"08:15", "sunset-10m", "dawn"} {
		rule := mustRule(t, app.ScheduleEntry{At: at})
		got, ok, _ := r.occurrence(rule, d)
		if !ok || got.Location() != r.loc {
			t.Errorf("occurrence %s: location %v, want %v", at, got.Location(), r.loc)
		}
		if _, off := got.Zone(); off != 7200 {
			t.Errorf("occurrence %s: offset %d, want CEST +7200", at, off)
		}
		from := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
		if occ := r.occurrencesIn(rule, from, from.Add(48*time.Hour)); len(occ) == 0 || occ[0].at.Location() != r.loc {
			t.Errorf("occurrencesIn %s: %+v", at, occ)
		}
		if ts, _ := r.forecast(rule, from, 1); len(ts) != 1 || ts[0].Location() != r.loc {
			t.Errorf("forecast %s: %v", at, ts)
		}
		if next, _, ok := r.nextOccurrence([]app.ScheduleRule{rule}, from); !ok || next.Location() != r.loc {
			t.Errorf("nextOccurrence %s: %v", at, next)
		}
	}
}

// TestWindowLowerBound pins both lower-edge conventions at the exact boundary
// instant: occurrencesIn is (after, upTo], occurrencesInClosed [from, upTo].
func TestWindowLowerBound(t *testing.T) {
	r := warsawResolver(t)
	for _, at := range []string{"12:00", "sunset-30m", "sunrise+1h"} {
		rule := mustRule(t, app.ScheduleEntry{At: at})
		fire, ok, _ := r.occurrence(rule, civilDate{2026, 11, 30})
		if !ok {
			t.Fatalf("%s: no occurrence", at)
		}
		hi := fire.Add(5 * time.Minute)
		if got := r.occurrencesIn(rule, fire, hi); len(got) != 0 {
			t.Errorf("%s: (fire, fire+5m] returned %+v, want none", at, got)
		}
		if got := r.occurrencesInClosed(rule, fire, hi); len(got) != 1 || !got[0].at.Equal(fire) {
			t.Errorf("%s: [fire, fire+5m] returned %+v, want the occurrence at the lower edge", at, got)
		}
		// Grace: an occurrence exactly 5 minutes old is found by a closed
		// window that reaches back 5 minutes from now.
		now := fire.Add(5 * time.Minute)
		if got := r.occurrencesInClosed(rule, now.Add(-5*time.Minute), now); len(got) != 1 {
			t.Errorf("%s: grace window [now-5m, now] returned %+v", at, got)
		}
		// Both conventions include the upper edge and exclude just before the
		// lower one.
		if got := r.occurrencesIn(rule, fire.Add(-time.Second), fire); len(got) != 1 {
			t.Errorf("%s: (fire-1s, fire] returned %+v", at, got)
		}
		if got := r.occurrencesInClosed(rule, fire.Add(time.Nanosecond), hi); len(got) != 0 {
			t.Errorf("%s: [fire+1ns, ...] returned %+v", at, got)
		}
		if got := r.occurrencesInClosed(rule, fire, fire); len(got) != 1 {
			t.Errorf("%s: [fire, fire] returned %+v", at, got)
		}
		if got := r.occurrencesIn(rule, fire, fire); got != nil {
			t.Errorf("%s: (fire, fire] returned %+v", at, got)
		}
		if got := r.occurrencesInClosed(rule, hi, fire); got != nil {
			t.Errorf("%s: reversed closed window returned %+v", at, got)
		}
	}
}

// TestSunCache: the cache memoises per (date, altitude), is bounded, gives
// results identical to an uncached resolver and is safe for concurrent use.
func TestSunCache(t *testing.T) {
	r := warsawResolver(t)
	rise := mustRule(t, app.ScheduleEntry{At: "sunrise"})
	set := mustRule(t, app.ScheduleEntry{At: "sunset"})
	dusk := mustRule(t, app.ScheduleEntry{At: "dusk"})
	d := civilDate{2026, 11, 30}
	r.occurrence(rise, d)
	r.occurrence(set, d)
	if n := r.cache.len(); n != 1 {
		t.Errorf("sunrise and sunset of one date: %d cache entries, want 1", n)
	}
	r.occurrence(dusk, d)
	if n := r.cache.len(); n != 2 {
		t.Errorf("plus dusk: %d entries, want 2", n)
	}

	uncached := r
	uncached.cache = nil
	day := d
	for i := 0; i < 3*sunCacheSize; i++ {
		day = day.addDays(1)
		got, ok1, _ := r.occurrence(set, day)
		want, ok2, _ := uncached.occurrence(set, day)
		if ok1 != ok2 || !got.Equal(want) {
			t.Fatalf("%s: cached %s, uncached %s", day, got, want)
		}
	}
	if n := r.cache.len(); n > sunCacheSize {
		t.Errorf("cache grew to %d, bound is %d", n, sunCacheSize)
	}
	// Re-asking a recent day returns the same instant after eviction churn.
	again, _, _ := r.occurrence(set, day)
	want, _, _ := uncached.occurrence(set, day)
	if !again.Equal(want) {
		t.Errorf("after eviction: %s, want %s", again, want)
	}

	// Concurrent scans and reads (run with -race).
	var wg sync.WaitGroup
	base := time.Date(2026, 11, 30, 0, 0, 0, 0, r.loc)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 200; i++ {
				from := base.AddDate(0, 0, (g*37+i)%900)
				r.occurrencesIn(set, from, from.Add(15*time.Second))
				r.nextOccurrence([]app.ScheduleRule{rise, set, dusk}, from)
			}
		}(g)
	}
	wg.Wait()
}

// TestYearEndLeapYear (review finding 4): Go's POSIX-TZ extension reports an
// artificial zone bound at the UTC year start plus 365 days, which on
// 31 December of a leap year lies at or before the instant asked about. Clock
// rules and civil days (sun rules) must still resolve across New Year.
func TestYearEndLeapYear(t *testing.T) {
	waw := mustZone(t, "Europe/Warsaw")
	nyc := mustZone(t, "America/New_York")
	site := warsawSite
	for _, c := range []struct {
		loc *time.Location
		d   civilDate
	}{
		{waw, civilDate{2028, 12, 31}}, {waw, civilDate{2029, 1, 1}},
		{waw, civilDate{2040, 12, 31}}, {waw, civilDate{2041, 1, 1}},
		{waw, civilDate{2027, 12, 31}}, {waw, civilDate{2028, 1, 1}},
		{nyc, civilDate{2028, 12, 31}}, {nyc, civilDate{2029, 1, 1}},
		{nyc, civilDate{2040, 12, 31}}, {nyc, civilDate{2041, 1, 1}},
	} {
		r := newScheduleResolver(c.loc, site)
		for _, hm := range [][2]int{{0, 0}, {0, 30}, {1, 0}, {12, 0}, {18, 0}, {23, 59}} {
			rule := mustRule(t, app.ScheduleEntry{At: fmt.Sprintf("%02d:%02d", hm[0], hm[1])})
			got, ok, reason := r.occurrence(rule, c.d)
			want := time.Date(c.d.year, c.d.month, c.d.day, hm[0], hm[1], 0, 0, c.loc)
			if !ok || !got.Equal(want) {
				t.Errorf("%s %s %02d:%02d: %s ok=%v reason=%q, want %s", c.loc, c.d, hm[0], hm[1], got, ok, reason, want)
			}
		}
		s, e, ok := civilDay(c.d, c.loc)
		if ws, we := time.Date(c.d.year, c.d.month, c.d.day, 0, 0, 0, 0, c.loc), time.Date(c.d.year, c.d.month, c.d.day+1, 0, 0, 0, 0, c.loc); !ok || !s.Equal(ws) || !e.Equal(we) {
			t.Errorf("%s civil day %s: %s..%s ok=%v, want %s..%s", c.loc, c.d, s, e, ok, ws, we)
		}
		for _, at := range []string{"sunrise", "sunset"} {
			rule := mustRule(t, app.ScheduleEntry{At: at})
			got, ok, reason := r.occurrence(rule, c.d)
			if !ok || dateOf(got, c.loc) != c.d {
				t.Errorf("%s %s %s: %s ok=%v reason=%q", c.loc, c.d, at, got, ok, reason)
				continue
			}
			// The sun event is the one sun.Crossings finds over the full day.
			up, down := sun.Crossings(time.Date(c.d.year, c.d.month, c.d.day, 0, 0, 0, 0, c.loc), time.Date(c.d.year, c.d.month, c.d.day+1, 0, 0, 0, 0, c.loc), 52.2297, 21.0122, sun.SunriseAltitude)
			want := down.Time
			if at == "sunrise" {
				want = up.Time
			}
			if !got.Equal(want) {
				t.Errorf("%s %s %s: %s, want %s", c.loc, c.d, at, got, want)
			}
		}
	}
	// The one-time 12:00 of the finding.
	r := newScheduleResolver(waw, nil)
	got, ok, reason := r.occurrence(mustRule(t, app.ScheduleEntry{At: "12:00", Date: "2040-12-31"}), civilDate{2040, 12, 31})
	if !ok || !got.Equal(time.Date(2040, 12, 31, 11, 0, 0, 0, time.UTC)) {
		t.Errorf("2040-12-31 12:00 Warsaw: %s ok=%v reason=%q, want 11:00 UTC", got, ok, reason)
	}
}

// TestCivilDateFallsBackAcrossMidnight (review finding 5): in
// America/Goose_Bay the clock went from 2009-11-01 00:01 ADT back to
// 2009-10-31 23:01 AST, so 1 November is two separate segments. Its sunrise
// is the first one in their union, not one in the gap that belongs to
// 31 October.
func TestCivilDateFallsBackAcrossMidnight(t *testing.T) {
	gb := mustZone(t, "America/Goose_Bay")
	r := newScheduleResolver(gb, &app.Location{Latitude: ptr(0), Longitude: ptr(30)})
	segs := civilSegments(civilDate{2009, 11, 1}, gb)
	if len(segs) != 2 {
		t.Fatalf("segments of 2009-11-01: %+v, want two", segs)
	}
	for _, sg := range segs {
		if dateOf(sg.start, gb) != (civilDate{2009, 11, 1}) || dateOf(sg.end.Add(-time.Second), gb) != (civilDate{2009, 11, 1}) {
			t.Errorf("segment %s..%s is not on 2009-11-01", sg.start, sg.end)
		}
	}
	rule := mustRule(t, app.ScheduleEntry{At: "sunrise", Date: "2009-11-01"})
	got, ok, _ := r.occurrence(rule, civilDate{2009, 11, 1})
	want := time.Date(2009, 11, 2, 3, 40, 6, 0, time.UTC) // 1 Nov 23:40:06 AST
	if !ok || got.Sub(want).Abs() > 2*time.Second || dateOf(got, gb) != (civilDate{2009, 11, 1}) {
		t.Errorf("sunrise on 2009-11-01: %s ok=%v, want %s (local %s)", got, ok, want, want.In(gb))
	}
	// 31 October keeps its own sunrise, which lies in the gap.
	got, ok, _ = r.occurrence(mustRule(t, app.ScheduleEntry{At: "sunrise"}), civilDate{2009, 10, 31})
	if !ok || dateOf(got, gb) != (civilDate{2009, 10, 31}) || got.After(time.Date(2009, 11, 1, 4, 0, 0, 0, time.UTC)) {
		t.Errorf("sunrise on 2009-10-31: %s ok=%v", got, ok)
	}
	// Wall times use the same segments: 00:00 on 1 Nov exists once (ADT),
	// 23:30 once (AST, in the second segment).
	for _, c := range []struct {
		hh, mm int
		want   time.Time
	}{
		{0, 0, time.Date(2009, 11, 1, 3, 0, 0, 0, time.UTC)},
		{23, 30, time.Date(2009, 11, 2, 3, 30, 0, 0, time.UTC)},
		{12, 0, time.Date(2009, 11, 1, 16, 0, 0, 0, time.UTC)},
	} {
		at, ok, reason := r.occurrence(mustRule(t, app.ScheduleEntry{At: fmt.Sprintf("%02d:%02d", c.hh, c.mm)}), civilDate{2009, 11, 1})
		if !ok || !at.Equal(c.want) {
			t.Errorf("%02d:%02d on 2009-11-01: %s ok=%v reason=%q, want %s", c.hh, c.mm, at, ok, reason, c.want)
		}
	}
	// A scan over the gap finds the 31 October 23:30 and the 1 November 00:00.
	occ := r.occurrencesIn(mustRule(t, app.ScheduleEntry{At: "23:30"}), time.Date(2009, 11, 1, 2, 0, 0, 0, time.UTC), time.Date(2009, 11, 2, 4, 0, 0, 0, time.UTC))
	if len(occ) != 2 || occ[0].anchor != (civilDate{2009, 10, 31}) || occ[1].anchor != (civilDate{2009, 11, 1}) {
		t.Errorf("23:30 occurrences over the fold: %+v", occ)
	}
}

// TestRecurringHorizonOnFireInstants (review finding 6): the 366-day horizon
// is defined on fire instants. A sunrise-12h on Sundays whose anchor is one
// day past the 366th date fires within it and is reported.
func TestRecurringHorizonOnFireInstants(t *testing.T) {
	pole := newScheduleResolver(time.UTC, &app.Location{Latitude: ptr(90), Longitude: ptr(0)})
	rule := mustRule(t, app.ScheduleEntry{At: "sunrise-12h", Days: []string{"Sun"}})
	after := time.Date(2028, 3, 16, 17, 31, 48, 0, time.UTC)
	direct, ok, _ := pole.occurrence(rule, civilDate{2029, 3, 18})
	if !ok || direct.After(after.AddDate(0, 0, 366)) {
		t.Fatalf("test premise: the 2029-03-18 anchor fires at %s ok=%v, within 366 days of %s", direct, ok, after)
	}
	got, note := pole.forecast(rule, after, 1)
	if note != "" || len(got) != 1 || !got[0].Equal(direct) {
		t.Errorf("forecast: %v %q, want %s", got, note, direct)
	}
	if at, _, ok := pole.nextOccurrence([]app.ScheduleRule{rule}, after); !ok || !at.Equal(direct) {
		t.Errorf("nextOccurrence: %s ok=%v, want %s", at, ok, direct)
	}
	// The horizon ends with the 366th local date after the reference date,
	// inclusive: a daily 12:00 asked at 13:00 has exactly 366 instants.
	daily := mustRule(t, app.ScheduleEntry{At: "12:00"})
	from := time.Date(2026, 11, 30, 13, 0, 0, 0, time.UTC)
	got, _ = pole.forecast(daily, from, 1000)
	if len(got) != 366 || !got[len(got)-1].Equal(time.Date(2027, 12, 1, 12, 0, 0, 0, time.UTC)) {
		t.Errorf("daily forecast: %d instants, last %s; want 366, last 2027-12-01 12:00", len(got), got[len(got)-1])
	}
}
