package swkit

import (
	"context"
	"fmt"
	"slices"
	"sync"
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

// addYears adds n years; 29 February of a target year that has none becomes
// 1 March.
func (d civilDate) addYears(n int) civilDate {
	y, m, day := d.utcMidnight().AddDate(n, 0, 0).Date()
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
// [from, to], in order. Adjacent intervals with the same offset are merged.
//
// Go's ZoneBounds is not a reliable list of transitions beyond a zone's
// last explicit transition, where Go evaluates the TZif file's POSIX TZ
// rule: it reports the start and end of the UTC year as bounds (artificial,
// with the same offset on both sides), and its year-end bound is the UTC
// year start plus 365 days, which on 31 December of a leap year lies at or
// before the instant asked about. Such a non-advancing end is replaced by the
// next UTC year start (the rule has no transition between its last one of
// the year and the year end), and the artificial bounds disappear in the
// merge.
func zoneSpans(loc *time.Location, from, to time.Time) []zoneSpan {
	var spans []zoneSpan
	t := from
	for {
		lt := t.In(loc)
		start, end := lt.ZoneBounds()
		_, off := lt.Zone()
		if !end.IsZero() && !end.After(t) {
			end = time.Date(t.UTC().Year()+1, 1, 1, 0, 0, 0, 0, time.UTC)
		}
		if !start.IsZero() && start.After(t) {
			start = t
		}
		sp := zoneSpan{start: start, end: end, offset: time.Duration(off) * time.Second}
		if n := len(spans); n > 0 && spans[n-1].offset == sp.offset {
			spans[n-1].end = sp.end
		} else {
			spans = append(spans, sp)
		}
		if end.IsZero() || end.After(to) {
			return spans
		}
		t = end
	}
}

// zoneReach bounds how far a local wall-clock reading can be from the same
// fields read as UTC (largest offsets are about ±14 h).
const zoneReach = 26 * time.Hour

// civilSegments returns the exact instants that make up the local civil date
// d in loc, as disjoint intervals [start, end) in time order, each with the
// UTC offset in force on it. Usually there is one segment, 23, 24 or 25 hours
// long across DST changes and correct when a transition happens at midnight.
// A zone whose clock falls back across midnight (America/Goose_Bay on
// 2009-11-01) gives two, with the re-lived part of the previous date between
// them; a fold or gap inside the day gives adjacent segments with different
// offsets. None when the zone skipped the date entirely.
func civilSegments(d civilDate, loc *time.Location) []zoneSpan {
	wStart := d.utcMidnight()
	wEnd := d.addDays(1).utcMidnight()
	var segs []zoneSpan
	for _, s := range zoneSpans(loc, wStart.Add(-zoneReach), wEnd.Add(zoneReach)) {
		// The instants of s whose wall clock (UTC + offset) lies on date d.
		ps, pe := wStart.Add(-s.offset), wEnd.Add(-s.offset)
		if !s.start.IsZero() && ps.Before(s.start) {
			ps = s.start
		}
		if !s.end.IsZero() && pe.After(s.end) {
			pe = s.end
		}
		if pe.After(ps) {
			segs = append(segs, zoneSpan{start: ps, end: pe, offset: s.offset})
		}
	}
	slices.SortFunc(segs, func(a, b zoneSpan) int { return a.start.Compare(b.start) })
	return segs
}

// civilIntervals returns the segments of date d merged where they touch:
// the date's instants as disjoint, non-adjacent intervals in time order.
func civilIntervals(d civilDate, loc *time.Location) [][2]time.Time {
	var out [][2]time.Time
	for _, s := range civilSegments(d, loc) {
		if n := len(out); n > 0 && !s.start.After(out[n-1][1]) {
			if s.end.After(out[n-1][1]) {
				out[n-1][1] = s.end
			}
			continue
		}
		out = append(out, [2]time.Time{s.start, s.end})
	}
	return out
}

// civilDay returns the hull [start, end) of the local civil date d in loc:
// from its first to its last instant (see civilSegments; the hull is the
// date itself except where the clock falls back across midnight). ok is
// false when the zone skipped the date entirely.
func civilDay(d civilDate, loc *time.Location) (start, end time.Time, ok bool) {
	segs := civilSegments(d, loc)
	if len(segs) == 0 {
		return time.Time{}, time.Time{}, false
	}
	start, end = segs[0].start, segs[0].end
	for _, s := range segs[1:] {
		if s.end.After(end) {
			end = s.end
		}
	}
	return start, end, true
}

// wallInstants returns, ascending, the instants whose wall clock in loc reads
// hh:mm:00 on date d: none in a spring-forward gap, two in an autumn fold.
// It uses the date's segments (civilSegments): on each, the wall time maps
// to one candidate instant through that segment's offset.
func wallInstants(d civilDate, hh, mm int, loc *time.Location) []time.Time {
	w := time.Date(d.year, d.month, d.day, hh, mm, 0, 0, time.UTC)
	var out []time.Time
	for _, s := range civilSegments(d, loc) {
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

// sunCacheSize bounds the sun-crossing cache: a few hundred civil days, each
// entry a handful of words.
const sunCacheSize = 512

// sunKey identifies one set of crossings: a civil date and an altitude (the
// zone and site belong to the resolver that owns the cache).
type sunKey struct {
	date     civilDate
	altitude float64
}

// sunDay is the cached result for a sunKey.
type sunDay struct {
	dayOK    bool // the date exists in the zone
	up, down sun.Event
}

// sunCache memoises sun crossings per (date, altitude). It is safe for
// concurrent use and bounded: when full, the oldest entry is evicted.
type sunCache struct {
	mu    sync.Mutex
	m     map[sunKey]sunDay
	order []sunKey // insertion order, a ring once full
	next  int      // ring position of the oldest entry once full
}

func newSunCache() *sunCache {
	return &sunCache{m: make(map[sunKey]sunDay, sunCacheSize), order: make([]sunKey, 0, sunCacheSize)}
}

func (c *sunCache) get(k sunKey) (sunDay, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok
}

func (c *sunCache) put(k sunKey, v sunDay) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.m[k]; ok {
		c.m[k] = v
		return
	}
	if len(c.order) < sunCacheSize {
		c.order = append(c.order, k)
	} else {
		delete(c.m, c.order[c.next])
		c.order[c.next] = k
		c.next = (c.next + 1) % sunCacheSize
	}
	c.m[k] = v
}

func (c *sunCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// scheduleResolver resolves rules for one zone and one site. The zero site
// (hasSite false) resolves clock rules only. A resolver is a small value that
// may be copied and shared between goroutines: copies share one sun cache,
// which is safe for concurrent use.
type scheduleResolver struct {
	loc      *time.Location
	lat, lon float64
	hasSite  bool
	cache    *sunCache // nil: no memoisation
	// trace, when set (tests only), is called with every anchor date
	// occurrence resolves.
	trace func(d civilDate)
}

// newScheduleResolver returns a resolver for zone loc (time.Local in
// production; nil means time.Local) and site (nil or incomplete: no site).
func newScheduleResolver(loc *time.Location, site *app.Location) scheduleResolver {
	if loc == nil {
		loc = time.Local
	}
	r := scheduleResolver{loc: loc, cache: newSunCache()}
	r.lat, r.lon, r.hasSite = site.Coordinates()
	return r
}

// sunDay returns the crossings of the given altitude on civil date d,
// memoised.
func (r scheduleResolver) sunDay(d civilDate, altitude float64) sunDay {
	k := sunKey{d, altitude}
	if r.cache != nil {
		if v, ok := r.cache.get(k); ok {
			return v
		}
	}
	var v sunDay
	// The first crossing of each direction over the union of the date's
	// intervals (two when the clock falls back across midnight).
	for _, iv := range civilIntervals(d, r.loc) {
		v.dayOK = true
		if v.up.OK && v.down.OK {
			break
		}
		up, down := sun.Crossings(iv[0], iv[1], r.lat, r.lon, altitude)
		if !v.up.OK {
			v.up = up
		}
		if !v.down.OK {
			v.down = down
		}
	}
	if r.cache != nil {
		r.cache.put(k, v)
	}
	return v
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
// reasonNoEvent, …). The instant is in the resolver's zone.
func (r scheduleResolver) occurrence(rule app.ScheduleRule, d civilDate) (at time.Time, ok bool, reason string) {
	if r.trace != nil {
		r.trace(d)
	}
	if !d.valid() || !selects(rule, d) {
		return time.Time{}, false, ""
	}
	if !rule.At.IsSun() {
		insts := wallInstants(d, rule.At.Hour, rule.At.Minute, r.loc)
		if len(insts) == 0 {
			return time.Time{}, false, reasonDSTGap
		}
		return insts[0].In(r.loc), true, ""
	}
	if !r.hasSite {
		return time.Time{}, false, reasonNoLocation
	}
	altitude := sun.SunriseAltitude
	if rule.At.Event.Twilight() {
		altitude = sun.CivilTwilightAltitude
	}
	day := r.sunDay(d, altitude)
	if !day.dayOK {
		return time.Time{}, false, reasonNoCivilDay
	}
	ev := day.down
	if rule.At.Event.Rising() {
		ev = day.up
	}
	if !ev.OK {
		return time.Time{}, false, reasonNoEvent(rule.At.Event)
	}
	return ev.Time.Add(rule.At.Offset).In(r.loc), true, ""
}

// scheduleOccurrence is one resolved occurrence of a rule.
type scheduleOccurrence struct {
	at     time.Time
	anchor civilDate
}

// occurrencesIn returns the rule's occurrences with instants in the
// half-open window (after, upTo], ascending: `after` itself is excluded. This
// is the convention for a scan that resumes from a mark (every instant up to
// the mark was already handled). A caller that must also see an occurrence
// exactly at the lower edge, such as a grace period that reaches back to a
// fixed age, uses occurrencesInClosed.
//
// Only anchor dates that can produce an instant in the window are resolved:
// a clock rule's instants lie inside its anchor's civil date and a sun rule's
// inside that date shifted by its offset, so a date is skipped unless one of
// its intervals (two where a clock falls back across midnight), shifted,
// meets the window. A date the zone skipped is never resolved here; the
// scheduler reports it on its separate absent-event path. A window of a few
// minutes therefore resolves one or two dates per rule. The caller bounds the
// window.
func (r scheduleResolver) occurrencesIn(rule app.ScheduleRule, after, upTo time.Time) []scheduleOccurrence {
	if !upTo.After(after) {
		return nil
	}
	return r.occurrencesWindow(rule, after, upTo, false)
}

// occurrencesInClosed is occurrencesIn with an inclusive lower bound: the
// occurrences with instants in [from, upTo], ascending. A window of a single
// instant (from equal to upTo) is valid; upTo before from is empty.
func (r scheduleResolver) occurrencesInClosed(rule app.ScheduleRule, from, upTo time.Time) []scheduleOccurrence {
	if upTo.Before(from) {
		return nil
	}
	return r.occurrencesWindow(rule, from, upTo, true)
}

func (r scheduleResolver) occurrencesWindow(rule app.ScheduleRule, lo, hi time.Time, loInclusive bool) []scheduleOccurrence {
	first, last := r.anchorRange(lo, hi)
	var out []scheduleOccurrence
	for d := first; !last.before(d); d = d.addDays(1) {
		if !d.valid() || !r.mayReach(rule, d, lo, hi) {
			continue
		}
		at, ok, _ := r.occurrence(rule, d)
		if !ok || at.After(hi) || at.Before(lo) || (!loInclusive && at.Equal(lo)) {
			continue
		}
		out = append(out, scheduleOccurrence{at: at, anchor: d})
	}
	slices.SortFunc(out, func(a, b scheduleOccurrence) int { return a.at.Compare(b.at) })
	return out
}

// anchorRange returns the anchor dates that can produce an instant in
// [lo, hi]: an offset reaches at most app.MaxScheduleOffset outside its
// anchor's civil day, and one date is added on each side because local date
// labels need not advance monotonically (a clock falling back across
// midnight re-lives part of the previous date).
func (r scheduleResolver) anchorRange(lo, hi time.Time) (first, last civilDate) {
	return dateOf(lo.Add(-app.MaxScheduleOffset), r.loc).addDays(-1), dateOf(hi.Add(app.MaxScheduleOffset), r.loc).addDays(1)
}

// mayReach reports whether the rule on anchor date d can have an instant in
// [lo, hi]: the instant lies in one of the date's intervals (civilIntervals),
// shifted by the rule's offset (zero for a clock time), so one of those
// shifted intervals must meet the window. Not their hull: where a clock
// falls back across midnight the date is two intervals with the re-lived
// part of the previous date between them, which no occurrence of this date
// can fall in. A date the zone skipped has no instants and cannot reach.
func (r scheduleResolver) mayReach(rule app.ScheduleRule, d civilDate, lo, hi time.Time) bool {
	off := rule.At.Offset
	for _, iv := range civilIntervals(d, r.loc) {
		if iv[1].Add(off).After(lo) && !iv[0].Add(off).After(hi) {
			return true
		}
	}
	return false
}

// forecast returns up to n instants of the rule strictly after `after`,
// ascending, and a note when there are none:
//
//   - one-time date: resolved directly; noteExpired when its instant is not
//     after `after` (judged by the instant, not the date, so offsets across
//     midnight are right), noteNoEvent when that date has no instant;
//   - yearly date: instants up to the end of the local date 8 years after
//     the reference date (covers 02-29); noteNone8Years when none;
//   - otherwise instants up to the end of the 366th local date after the
//     reference date; noteNone366Days when none.
//
// The horizons bound fire instants, not anchor dates: the anchor dates
// searched are those whose instants can fall in (after, horizon] (undoing
// the offset on both sides), and the instants found are then filtered. A sun
// rule without a site gives noteNoLocation. OnlyFromOff plays no part.
func (r scheduleResolver) forecast(rule app.ScheduleRule, after time.Time, n int) ([]time.Time, string) {
	out, note, _ := r.forecastCtx(context.Background(), rule, after, n)
	return out, note
}

// forecastCtx is forecast that checks ctx before each anchor date it
// resolves and stops with ctx's error once it is done (the preview endpoint
// passes the request's context, so an abandoned request stops computing).
func (r scheduleResolver) forecastCtx(ctx context.Context, rule app.ScheduleRule, after time.Time, n int) ([]time.Time, string, error) {
	out, note := r.forecastLoop(ctx, rule, after, n)
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	return out, note, nil
}

func (r scheduleResolver) forecastLoop(ctx context.Context, rule app.ScheduleRule, after time.Time, n int) ([]time.Time, string) {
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

	ref := dateOf(after, r.loc)
	var horizon time.Time // exclusive
	if rule.Date.Yearly() {
		horizon = r.dateEnd(ref.addYears(yearlyHorizon))
	} else {
		horizon = r.dateEnd(ref.addDays(recurringHorizon))
	}
	first, last := r.anchorRange(after, horizon)
	in := func(at time.Time) bool { return at.After(after) && at.Before(horizon) }
	var out []time.Time
	if rule.Date.Yearly() {
		for y := first.year; y <= last.year && len(out) < n; y++ {
			if ctx.Err() != nil {
				return nil, ""
			}
			d := civilDate{y, rule.Date.Month, rule.Date.Day}
			if d.before(first) || last.before(d) {
				continue
			}
			if at, ok, _ := r.occurrence(rule, d); ok && in(at) {
				out = append(out, at)
			}
		}
		if len(out) == 0 {
			return nil, noteNone8Years
		}
		return out, ""
	}
	for d := first; !last.before(d) && len(out) < n; d = d.addDays(1) {
		if ctx.Err() != nil {
			return nil, ""
		}
		if at, ok, _ := r.occurrence(rule, d); ok && in(at) {
			out = append(out, at)
		}
	}
	if len(out) == 0 {
		return nil, noteNone366Days
	}
	return out, ""
}

// dateEnd returns the instant just after the local civil date d: the end of
// its last segment, or for a date the zone skipped, the first instant of the
// next date that exists.
func (r scheduleResolver) dateEnd(d civilDate) time.Time {
	for i := 0; i < 4; i++ {
		if _, end, ok := civilDay(d, r.loc); ok {
			return end
		}
		d = d.addDays(1)
	}
	return d.utcMidnight() // not reached for real zones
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
