package swkit

import (
	"fmt"
	"slices"
	"time"

	"github.com/hubertat/swkit/app"
	"github.com/hubertat/swkit/sun"
)

// This file resolves schedule rules (app.ScheduleRule) to instants: pure
// functions over immutable rules, a site and a *time.Location, with no
// scheduler state. The scheduler, its Next snapshot, the schedule preview and
// the standalone TUI forecast all use it.
//
// The anchor date of an occurrence is the local civil date a rule is
// evaluated for. Days and Date select anchor dates. A clock rule fires at that
// wall-clock time on the anchor date; a sun rule fires at the sun event on the
// anchor date plus its offset, which can move the instant into the previous
// or next day (offsets are at most app.MaxScheduleOffset).

// Reasons an anchor date selected by a rule's filter has no occurrence.
const (
	// reasonDSTGap: the wall-clock time does not exist that day (spring
	// forward). A time repeated in autumn fires once, at the earlier instant.
	reasonDSTGap = "dst gap"
	// reasonNoLocation: a sun rule without a site. Validation prevents this
	// in a loaded config; the resolver still reports it.
	reasonNoLocation = "no location"
	// reasonNoCivilDay: the date does not exist in the zone at all (a zone
	// that skipped a whole day, e.g. Pacific/Apia 2011-12-30).
	reasonNoCivilDay = "date skipped in the time zone"
)

// reasonNoEvent is the reason for a sun rule whose event is absent on the
// anchor date (polar day or night): "no sunset on that date".
func reasonNoEvent(e app.SunEvent) string { return "no " + e.String() + " on that date" }

// Forecast notes, when forecast returns no instants.
const (
	noteExpired      = "expired"                   // one-time, its instant is not after the reference
	noteNoEvent      = "no event on that date"     // one-time, DST gap or absent sun event
	noteNoLocation   = "no location"               // sun rule without a site
	noteNone366Days  = "none in the next 366 days" // recurring
	noteNone8Years   = "none in the next 8 years"  // yearly date
	yearlyHorizon    = 8                           // years searched for a yearly date (covers 02-29)
	recurringHorizon = 366                         // days searched for a recurring rule
)

// civilDate is a local calendar date with no zone attached.
type civilDate struct {
	year  int
	month time.Month
	day   int
}

// dateOf returns the local civil date of t in loc.
func dateOf(t time.Time, loc *time.Location) civilDate {
	y, m, d := t.In(loc).Date()
	return civilDate{y, m, d}
}

// utcMidnight returns the date's midnight as a UTC instant, a zone-free
// scalar for date arithmetic and wall-clock field matching.
func (d civilDate) utcMidnight() time.Time {
	return time.Date(d.year, d.month, d.day, 0, 0, 0, 0, time.UTC)
}

func (d civilDate) addDays(n int) civilDate {
	y, m, day := d.utcMidnight().AddDate(0, 0, n).Date()
	return civilDate{y, m, day}
}

func (d civilDate) weekday() time.Weekday { return d.utcMidnight().Weekday() }

func (d civilDate) before(o civilDate) bool { return d.utcMidnight().Before(o.utcMidnight()) }

// valid reports whether the date exists in the calendar (2027-02-29 does not).
func (d civilDate) valid() bool {
	y, m, day := d.utcMidnight().Date()
	return y == d.year && m == d.month && day == d.day
}

func (d civilDate) String() string { return fmt.Sprintf("%04d-%02d-%02d", d.year, int(d.month), d.day) }

// zoneSpan is an interval of constant UTC offset in a zone. A zero start or
// end is unbounded.
type zoneSpan struct {
	start, end time.Time
	offset     time.Duration
}

func (s zoneSpan) contains(t time.Time) bool {
	return (s.start.IsZero() || !t.Before(s.start)) && (s.end.IsZero() || t.Before(s.end))
}

// zoneSpans returns the constant-offset intervals of loc that cover
// [from, to], in order.
func zoneSpans(loc *time.Location, from, to time.Time) []zoneSpan {
	var spans []zoneSpan
	t := from
	for {
		lt := t.In(loc)
		start, end := lt.ZoneBounds()
		_, off := lt.Zone()
		spans = append(spans, zoneSpan{start: start, end: end, offset: time.Duration(off) * time.Second})
		if end.IsZero() || end.After(to) || !end.After(t) {
			return spans
		}
		t = end
	}
}

// zoneReach bounds how far a local wall-clock reading can be from the same
// fields read as UTC (largest offsets are about ±14 h).
const zoneReach = 26 * time.Hour

// civilDay returns the instants [start, end) that make up the local civil
// date d in loc: 23, 24 or 25 hours long across DST changes, and correct when
// a transition happens at midnight (the day starts at the first instant whose
// local date is d). ok is false when the zone skipped the date entirely. In
// the rare zone whose clock falls back across midnight, the result is the
// hull from the first to the last instant of the date.
func civilDay(d civilDate, loc *time.Location) (start, end time.Time, ok bool) {
	wStart := d.utcMidnight()
	wEnd := d.addDays(1).utcMidnight()
	for _, s := range zoneSpans(loc, wStart.Add(-zoneReach), wEnd.Add(zoneReach)) {
		ps, pe := wStart.Add(-s.offset), wEnd.Add(-s.offset)
		if !s.start.IsZero() && ps.Before(s.start) {
			ps = s.start
		}
		if !s.end.IsZero() && pe.After(s.end) {
			pe = s.end
		}
		if !pe.After(ps) {
			continue
		}
		if !ok || ps.Before(start) {
			start = ps
		}
		if !ok || pe.After(end) {
			end = pe
		}
		ok = true
	}
	return start, end, ok
}

// wallInstants returns, ascending, the instants whose wall clock in loc reads
// hh:mm:00 on date d: none in a spring-forward gap, two in an autumn fold.
func wallInstants(d civilDate, hh, mm int, loc *time.Location) []time.Time {
	w := time.Date(d.year, d.month, d.day, hh, mm, 0, 0, time.UTC)
	var out []time.Time
	for _, s := range zoneSpans(loc, w.Add(-zoneReach), w.Add(zoneReach)) {
		c := w.Add(-s.offset)
		if !s.contains(c) {
			continue
		}
		lt := c.In(loc)
		if y, m, day := lt.Date(); y != d.year || m != d.month || day != d.day || lt.Hour() != hh || lt.Minute() != mm || lt.Second() != 0 {
			continue
		}
		if !slices.ContainsFunc(out, c.Equal) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b time.Time) int { return a.Compare(b) })
	return out
}

// scheduleResolver resolves rules for one zone and one site. The zero site
// (hasSite false) resolves clock rules only.
type scheduleResolver struct {
	loc      *time.Location
	lat, lon float64
	hasSite  bool
}

// newScheduleResolver returns a resolver for zone loc (time.Local in
// production; nil means time.Local) and site (nil or incomplete: no site).
func newScheduleResolver(loc *time.Location, site *app.Location) scheduleResolver {
	if loc == nil {
		loc = time.Local
	}
	r := scheduleResolver{loc: loc}
	r.lat, r.lon, r.hasSite = site.Coordinates()
	return r
}

// selects reports whether the rule's Days or Date filter selects anchor
// date d.
func selects(rule app.ScheduleRule, d civilDate) bool {
	if rule.Date.IsSet() {
		if rule.Date.Month != d.month || rule.Date.Day != d.day {
			return false
		}
		return rule.Date.Year == 0 || rule.Date.Year == d.year
	}
	return rule.Days.Has(d.weekday())
}

// occurrence resolves the rule on anchor date d. When the rule's filter does
// not select d it returns ok false and an empty reason. When it selects d but
// there is no instant, ok is false and reason says why (reasonDSTGap,
// reasonNoEvent, …).
func (r scheduleResolver) occurrence(rule app.ScheduleRule, d civilDate) (at time.Time, ok bool, reason string) {
	if !d.valid() || !selects(rule, d) {
		return time.Time{}, false, ""
	}
	if !rule.At.IsSun() {
		insts := wallInstants(d, rule.At.Hour, rule.At.Minute, r.loc)
		if len(insts) == 0 {
			return time.Time{}, false, reasonDSTGap
		}
		return insts[0], true, ""
	}
	if !r.hasSite {
		return time.Time{}, false, reasonNoLocation
	}
	start, end, dayOK := civilDay(d, r.loc)
	if !dayOK {
		return time.Time{}, false, reasonNoCivilDay
	}
	altitude := sun.SunriseAltitude
	if rule.At.Event.Twilight() {
		altitude = sun.CivilTwilightAltitude
	}
	up, down := sun.Crossings(start, end, r.lat, r.lon, altitude)
	ev := down
	if rule.At.Event.Rising() {
		ev = up
	}
	if !ev.OK {
		return time.Time{}, false, reasonNoEvent(rule.At.Event)
	}
	return ev.Time.Add(rule.At.Offset), true, ""
}

// scheduleOccurrence is one resolved occurrence of a rule.
type scheduleOccurrence struct {
	at     time.Time
	anchor civilDate
}

// occurrencesIn returns the rule's occurrences with instants in
// (after, upTo], ascending. Only anchor dates that can produce an instant in
// that window are examined (an offset reaches at most
// app.MaxScheduleOffset outside its anchor's civil day), so a window of a few
// minutes examines at most three dates. The caller bounds the window.
func (r scheduleResolver) occurrencesIn(rule app.ScheduleRule, after, upTo time.Time) []scheduleOccurrence {
	if !upTo.After(after) {
		return nil
	}
	first := dateOf(after.Add(-app.MaxScheduleOffset), r.loc)
	last := dateOf(upTo.Add(app.MaxScheduleOffset), r.loc)
	var out []scheduleOccurrence
	for d := first; !last.before(d); d = d.addDays(1) {
		at, ok, _ := r.occurrence(rule, d)
		if ok && at.After(after) && !at.After(upTo) {
			out = append(out, scheduleOccurrence{at: at, anchor: d})
		}
	}
	slices.SortFunc(out, func(a, b scheduleOccurrence) int { return a.at.Compare(b.at) })
	return out
}

// forecast returns up to n instants of the rule strictly after `after`,
// ascending, and a note when there are none:
//
//   - one-time date: resolved directly; noteExpired when its instant is not
//     after `after` (judged by the instant, not the date, so offsets across
//     midnight are right), noteNoEvent when that date has no instant;
//   - yearly date: searched over the anchor years up to 8 years ahead
//     (covers 02-29); noteNone8Years when none;
//   - otherwise day by day up to 366 days ahead; noteNone366Days when none.
//
// A sun rule without a site gives noteNoLocation. OnlyFromOff plays no part.
func (r scheduleResolver) forecast(rule app.ScheduleRule, after time.Time, n int) ([]time.Time, string) {
	if n <= 0 {
		return nil, ""
	}
	if rule.At.IsSun() && !r.hasSite {
		return nil, noteNoLocation
	}
	if rule.Date.IsSet() && !rule.Date.Yearly() {
		at, ok, _ := r.occurrence(rule, civilDate{rule.Date.Year, rule.Date.Month, rule.Date.Day})
		switch {
		case !ok:
			return nil, noteNoEvent
		case !at.After(after):
			return nil, noteExpired
		}
		return []time.Time{at}, ""
	}

	// The first anchor date that can produce an instant after `after`.
	from := dateOf(after.Add(-app.MaxScheduleOffset), r.loc)
	var out []time.Time
	if rule.Date.Yearly() {
		for y := from.year; y <= from.year+yearlyHorizon && len(out) < n; y++ {
			d := civilDate{y, rule.Date.Month, rule.Date.Day}
			if at, ok, _ := r.occurrence(rule, d); ok && at.After(after) {
				out = append(out, at)
			}
		}
		if len(out) == 0 {
			return nil, noteNone8Years
		}
		return out, ""
	}
	last := dateOf(after, r.loc).addDays(recurringHorizon)
	for d := from; !last.before(d) && len(out) < n; d = d.addDays(1) {
		if at, ok, _ := r.occurrence(rule, d); ok && at.After(after) {
			out = append(out, at)
		}
	}
	if len(out) == 0 {
		return nil, noteNone366Days
	}
	return out, ""
}

// nextRuleOccurrence returns the rule's first instant strictly after
// `after`, within the forecast horizons.
func (r scheduleResolver) nextRuleOccurrence(rule app.ScheduleRule, after time.Time) (time.Time, bool) {
	ts, _ := r.forecast(rule, after, 1)
	if len(ts) == 0 {
		return time.Time{}, false
	}
	return ts[0], true
}

// nextOccurrence returns the earliest occurrence strictly after `after`
// among rules, and the index of its rule (the lowest index on a tie). ok is
// false when no rule has one within the forecast horizons.
func (r scheduleResolver) nextOccurrence(rules []app.ScheduleRule, after time.Time) (at time.Time, index int, ok bool) {
	index = -1
	for i, rule := range rules {
		t, found := r.nextRuleOccurrence(rule, after)
		if found && (!ok || t.Before(at)) {
			at, index, ok = t, i, true
		}
	}
	return at, index, ok
}
