package sun

import (
	"math"
	"testing"
	"time"
	_ "time/tzdata" // zone rules for the site-local civil days, on any host
)

// civilDay returns the bounds of a local civil date (no DST transition falls
// at midnight in the zones used here).
func civilDay(t *testing.T, zone string, y int, m time.Month, d int) (time.Time, time.Time) {
	t.Helper()
	loc, err := time.LoadLocation(zone)
	if err != nil {
		t.Fatalf("load %s: %v", zone, err)
	}
	return time.Date(y, m, d, 0, 0, 0, 0, loc), time.Date(y, m, d+1, 0, 0, 0, 0, loc)
}

func utc(y int, m time.Month, d, hh, mm int) time.Time {
	return time.Date(y, m, d, hh, mm, 0, 0, time.UTC)
}

// TestReferenceVectors checks sunrise and sunset against the published NOAA
// and USNO outputs listed in changes/CHG-002-scene-schedule/research.md §1,
// within ±60 s (the sources are rounded to the minute).
func TestReferenceVectors(t *testing.T) {
	const tolerance = 60 * time.Second
	cases := []struct {
		name      string
		zone      string
		date      [3]int
		lat, lon  float64
		rise, set time.Time
	}{
		{"NOAA UK 2024-02-29", "Europe/London", [3]int{2024, 2, 29}, 52.917, -3.583, utc(2024, 2, 29, 7, 3), utc(2024, 2, 29, 17, 52)},
		{"NOAA UK 2024-03-20", "Europe/London", [3]int{2024, 3, 20}, 52.917, -3.583, utc(2024, 3, 20, 6, 16), utc(2024, 3, 20, 18, 28)},
		{"NOAA UK 2024-06-21", "Europe/London", [3]int{2024, 6, 21}, 52.917, -3.583, utc(2024, 6, 21, 3, 49), utc(2024, 6, 21, 20, 44)},
		{"NOAA UK 2024-09-22", "Europe/London", [3]int{2024, 9, 22}, 52.917, -3.583, utc(2024, 9, 22, 6, 1), utc(2024, 9, 22, 18, 12)},
		{"NOAA UK 2024-12-21", "Europe/London", [3]int{2024, 12, 21}, 52.917, -3.583, utc(2024, 12, 21, 8, 25), utc(2024, 12, 21, 16, 0)},
		{"NOAA London 2026-06-21", "Europe/London", [3]int{2026, 6, 21}, 51.5074, -0.1278, utc(2026, 6, 21, 3, 43), utc(2026, 6, 21, 20, 22)},
		{"NOAA Honolulu 2025-06-21", "Pacific/Honolulu", [3]int{2025, 6, 21}, 21.3, -157.85, utc(2025, 6, 21, 15, 50), utc(2025, 6, 22, 5, 16)},
		{"USNO Norway 2006-03-20", "Europe/Oslo", [3]int{2006, 3, 20}, 60 + 47.0/60, 9 + 3.0/60, utc(2006, 3, 20, 5, 26), utc(2006, 3, 20, 17, 38)},
		{"USNO Norway 2006-06-21", "Europe/Oslo", [3]int{2006, 6, 21}, 60 + 47.0/60, 9 + 3.0/60, utc(2006, 6, 21, 1, 50), utc(2006, 6, 21, 21, 1)},
		{"USNO Norway 2006-12-21", "Europe/Oslo", [3]int{2006, 12, 21}, 60 + 47.0/60, 9 + 3.0/60, utc(2006, 12, 21, 8, 34), utc(2006, 12, 21, 14, 10)},
		{"USNO Florida 2025-01-21", "America/New_York", [3]int{2025, 1, 21}, 29 + 50.0/60, -(82 + 37.0/60), utc(2025, 1, 21, 12, 25), utc(2025, 1, 21, 22, 59)},
	}
	for _, c := range cases {
		start, end := civilDay(t, c.zone, c.date[0], time.Month(c.date[1]), c.date[2])
		up, down := Crossings(start, end, c.lat, c.lon, SunriseAltitude)
		if !up.OK || !down.OK {
			t.Errorf("%s: missing event: sunrise %v, sunset %v", c.name, up.OK, down.OK)
			continue
		}
		dr, ds := up.Time.Sub(c.rise), down.Time.Sub(c.set)
		t.Logf("%s: sunrise %s (error %+.0fs), sunset %s (error %+.0fs)",
			c.name, up.Time.UTC().Format("15:04:05"), dr.Seconds(), down.Time.UTC().Format("15:04:05"), ds.Seconds())
		if dr.Abs() > tolerance {
			t.Errorf("%s: sunrise %s, want %s ±60s", c.name, up.Time.UTC(), c.rise)
		}
		if ds.Abs() > tolerance {
			t.Errorf("%s: sunset %s, want %s ±60s", c.name, down.Time.UTC(), c.set)
		}
	}
}

// TestPolarDays: Tromsø has no sunrise or sunset at either solstice, no civil
// twilight crossing at midsummer, and both dawn and dusk at midwinter.
func TestPolarDays(t *testing.T) {
	const lat, lon = 69.6492, 18.9553
	for _, d := range []time.Month{time.June, time.December} {
		start, end := civilDay(t, "Europe/Oslo", 2026, d, 21)
		up, down := Crossings(start, end, lat, lon, SunriseAltitude)
		if up.OK || down.OK {
			t.Errorf("Tromsø 2026-%02d-21: sunrise %v %v, sunset %v %v; want none", d, up.OK, up.Time, down.OK, down.Time)
		}
		dawn, dusk := Crossings(start, end, lat, lon, CivilTwilightAltitude)
		wantTwilight := d == time.December
		if dawn.OK != wantTwilight || dusk.OK != wantTwilight {
			t.Errorf("Tromsø 2026-%02d-21: dawn %v, dusk %v; want %v", d, dawn.OK, dusk.OK, wantTwilight)
		}
		if wantTwilight && !dawn.Time.Before(dusk.Time) {
			t.Errorf("Tromsø December: dawn %s not before dusk %s", dawn.Time, dusk.Time)
		}
	}
	// Polar day is above the threshold, polar night below.
	if a := Altitude(time.Date(2026, 6, 21, 0, 0, 0, 0, time.UTC), lat, lon); a <= SunriseAltitude {
		t.Errorf("Tromsø midsummer midnight altitude %.2f, want above the horizon", a)
	}
	if a := Altitude(time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC), lat, lon); a >= SunriseAltitude {
		t.Errorf("Tromsø midwinter noon altitude %.2f, want below the horizon", a)
	}
}

// TestGrazingDay: just inside the polar circle the winter-solstice sun clears
// the horizon for a few minutes around noon, entirely between two 15-minute
// grid samples. Extremum refinement finds both crossings; a grid-only search
// does not.
func TestGrazingDay(t *testing.T) {
	const lat, lon = 67.393, 1.5
	start, end := utc(2026, 12, 21, 0, 0), utc(2026, 12, 22, 0, 0)
	up, down := Crossings(start, end, lat, lon, SunriseAltitude)
	if !up.OK || !down.OK {
		t.Fatalf("grazing day: sunrise %v, sunset %v; want both", up.OK, down.OK)
	}
	t.Logf("grazing day: sunrise %s, sunset %s UTC", up.Time.Format("15:04:05"), down.Time.Format("15:04:05"))
	if d := up.Time.Sub(time.Date(2026, 12, 21, 11, 48, 19, 0, time.UTC)).Abs(); d > time.Minute {
		t.Errorf("grazing sunrise %s, want 11:48:19 UTC ±60s", up.Time)
	}
	if d := down.Time.Sub(time.Date(2026, 12, 21, 11, 55, 50, 0, time.UTC)).Abs(); d > time.Minute {
		t.Errorf("grazing sunset %s, want 11:55:50 UTC ±60s", down.Time)
	}
	if up.Time.Truncate(gridStep) != down.Time.Truncate(gridStep) {
		t.Fatalf("test premise: both crossings should fall between the same grid samples")
	}
	gu, gd := crossings(start, end, lat, lon, SunriseAltitude, false)
	if gu.OK || gd.OK {
		t.Errorf("grid-only search unexpectedly found the grazing crossings")
	}
}

// TestBoundaryAttribution: a crossing belongs to the interval that contains
// it, decided before rounding from the sign at the bounds, so consecutive
// intervals report it exactly once, and always at an instant inside the
// interval. The crossing c lies in (r-1ms, r], r being the first
// millisecond on the far side.
func TestBoundaryAttribution(t *testing.T) {
	const lat, lon = 52.2297, 21.0122
	_, set := Crossings(utc(2026, 11, 30, 0, 0), utc(2026, 12, 1, 0, 0), lat, lon, SunriseAltitude)
	if !set.OK {
		t.Fatal("no sunset in Warsaw")
	}
	b := set.Time // first whole second below the altitude
	f := func(t time.Time) float64 { return sinAltitude(t, lat, lon) - sinD(SunriseAltitude) }
	_, r := bisectRoot(b.Add(-time.Second), b, true, f, time.Millisecond)
	if !r.After(b.Add(-time.Second)) || r.After(b) || f(r) >= 0 || f(r.Add(-time.Millisecond)) < 0 {
		t.Fatalf("test premise: millisecond crossing %s outside (b-1s, b]", r)
	}
	before := r.Add(-time.Millisecond) // still above: the crossing is after it
	if _, d := Crossings(before.Add(-6*time.Hour), before, lat, lon, SunriseAltitude); d.OK {
		t.Errorf("interval ending before the crossing reported it at %s", d.Time)
	}
	if _, d := Crossings(before, before.Add(6*time.Hour), lat, lon, SunriseAltitude); !d.OK || !d.Time.Equal(b) {
		t.Errorf("interval starting before the crossing: got %v %s, want %s", d.OK, d.Time, b)
	}
	// r is already below: the crossing lies strictly inside an interval
	// ending at r, reported at the last whole second before r.
	if _, d := Crossings(r.Add(-6*time.Hour), r, lat, lon, SunriseAltitude); !d.OK || !d.Time.Equal(b.Add(-time.Second)) {
		t.Errorf("interval ending at %s: got %v %s, want %s", r, d.OK, d.Time, b.Add(-time.Second))
	}
	if _, d := Crossings(r, r.Add(6*time.Hour), lat, lon, SunriseAltitude); d.OK {
		t.Errorf("interval starting at %s (after the crossing) reported %s", r, d.Time)
	}
	// Consecutive intervals around the crossing report it once.
	for _, cut := range []time.Time{b.Add(-time.Second), before, r, b} {
		_, d1 := Crossings(cut.Add(-12*time.Hour), cut, lat, lon, SunriseAltitude)
		_, d2 := Crossings(cut, cut.Add(12*time.Hour), lat, lon, SunriseAltitude)
		if d1.OK == d2.OK {
			t.Errorf("cut at %s: reported by both or neither (%v, %v)", cut, d1.OK, d2.OK)
		}
		for _, d := range []struct {
			e      Event
			lo, hi time.Time
		}{{d1, cut.Add(-12 * time.Hour), cut}, {d2, cut, cut.Add(12 * time.Hour)}} {
			if d.e.OK && (d.e.Time.Before(d.lo) || !d.e.Time.Before(d.hi)) {
				t.Errorf("cut at %s: reported %s outside [%s, %s)", cut, d.e.Time, d.lo, d.hi)
			}
		}
	}
}

// Review finding 7: at latitude 0, longitude about 86.2225521646637° E, the
// sunrise altitude is crossed about half a millisecond before midnight UTC
// ending 29 November 2026. It belongs to 29 November (reported at its last
// whole second), and 30 November has no sunrise at its start.
func TestSubMillisecondCrossingBeforeMidnight(t *testing.T) {
	const lat, lon = 0, 86.2225521646637
	f := func(t time.Time) float64 { return sinAltitude(t, lat, lon) - sinD(SunriseAltitude) }
	mid := utc(2026, 11, 30, 0, 0)
	if !(f(mid.Add(-time.Millisecond)) < 0 && f(mid) > 0) {
		t.Fatalf("test premise: no upward crossing in the last millisecond before midnight (%g, %g)", f(mid.Add(-time.Millisecond)), f(mid))
	}
	up, _ := Crossings(utc(2026, 11, 29, 0, 0), mid, lat, lon, SunriseAltitude)
	if !up.OK || !up.Time.Equal(mid.Add(-time.Second)) {
		t.Errorf("29 Nov: sunrise %v %s, want 23:59:59", up.OK, up.Time)
	}
	next, _ := Crossings(mid, mid.Add(24*time.Hour), lat, lon, SunriseAltitude)
	if next.OK && next.Time.Before(mid.Add(time.Hour)) {
		t.Errorf("30 Nov: sunrise at %s, which belongs to 29 Nov", next.Time)
	}
}

// TestFirstCrossingPerDirection: over a 48-hour interval the first sunrise and
// sunset are reported.
func TestFirstCrossingPerDirection(t *testing.T) {
	const lat, lon = 52.2297, 21.0122
	start := utc(2026, 11, 30, 0, 0)
	up1, down1 := Crossings(start, start.Add(24*time.Hour), lat, lon, SunriseAltitude)
	up2, down2 := Crossings(start, start.Add(48*time.Hour), lat, lon, SunriseAltitude)
	if !up2.Time.Equal(up1.Time) || !down2.Time.Equal(down1.Time) {
		t.Errorf("48h interval: got %s/%s, want first-day %s/%s", up2.Time, down2.Time, up1.Time, down1.Time)
	}
}

// TestTwilightOrdering: civil dawn precedes sunrise and dusk follows sunset by
// roughly 40-50 minutes in Warsaw.
func TestTwilightOrdering(t *testing.T) {
	const lat, lon = 52.2297, 21.0122
	start, end := civilDay(t, "Europe/Warsaw", 2026, 6, 21)
	rise, set := Crossings(start, end, lat, lon, SunriseAltitude)
	dawn, dusk := Crossings(start, end, lat, lon, CivilTwilightAltitude)
	if !rise.OK || !set.OK || !dawn.OK || !dusk.OK {
		t.Fatal("missing events in Warsaw at midsummer")
	}
	for name, d := range map[string]time.Duration{"dawn": rise.Time.Sub(dawn.Time), "dusk": dusk.Time.Sub(set.Time)} {
		if d < 35*time.Minute || d > 60*time.Minute {
			t.Errorf("%s gap %s, want 35-60 min", name, d)
		}
	}
}

func TestEmptyInterval(t *testing.T) {
	s := utc(2026, 1, 1, 0, 0)
	if up, down := Crossings(s, s, 52, 21, SunriseAltitude); up.OK || down.OK {
		t.Error("empty interval reported a crossing")
	}
	if up, down := Crossings(s, s.Add(-time.Hour), 52, 21, SunriseAltitude); up.OK || down.OK {
		t.Error("reversed interval reported a crossing")
	}
}

func BenchmarkCrossings(b *testing.B) {
	start := utc(2026, 11, 30, 0, 0)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		d := start.AddDate(0, 0, i%365)
		Crossings(d, d.Add(24*time.Hour), 52.2297, 21.0122, SunriseAltitude)
	}
}

// sinAltitudeRef is the original sinAltitude, which found the UTC midnight
// with time.Date. sinAltitude must return identical values.
func sinAltitudeRef(t time.Time, lat, lon float64) float64 {
	u := t.UTC()
	unix := float64(u.Unix()) + float64(u.Nanosecond())/1e9
	jd := 2440587.5 + unix/86400
	tc := (jd - 2451545.0) / 36525
	l := math.Mod(280.46646+tc*(36000.76983+0.0003032*tc), 360)
	m := 357.52911 + tc*(35999.05029-0.0001537*tc)
	e := 0.016708634 - tc*(0.000042037+0.0000001267*tc)
	c := sinD(m)*(1.914602-tc*(0.004817+0.000014*tc)) +
		sinD(2*m)*(0.019993-0.000101*tc) + 0.000289*sinD(3*m)
	omega := 125.04 - 1934.136*tc
	lambda := l + c - 0.00569 - 0.00478*sinD(omega)
	eps0 := 23 + (26+(21.448-tc*(46.815+tc*(0.00059-0.001813*tc)))/60)/60
	eps := eps0 + 0.00256*cosD(omega)
	decl := deg(math.Asin(clamp(sinD(eps) * sinD(lambda))))
	y := math.Pow(tanD(eps/2), 2)
	eqTime := 4 * deg(y*sinD(2*l)-2*e*sinD(m)+4*e*y*sinD(m)*cosD(2*l)-
		0.5*y*y*sinD(4*l)-1.25*e*e*sinD(2*m))
	midnight := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	minutes := u.Sub(midnight).Minutes()
	hourAngle := (minutes + eqTime + 4*lon - 720) / 4
	return sinD(lat)*sinD(decl) + cosD(lat)*cosD(decl)*cosD(hourAngle)
}

// TestSinAltitudeMatchesReference: the time.Date-free day split gives
// bit-identical values over a spread of instants, including midnight edges,
// sub-second parts, pre-1970 and far-future dates, and non-UTC zones.
func TestSinAltitudeMatchesReference(t *testing.T) {
	warsaw := time.FixedZone("x", 3600)
	var instants []time.Time
	for _, base := range []time.Time{utc(1969, 12, 31, 23, 59), utc(1900, 3, 1, 0, 0), utc(2026, 11, 30, 0, 0), utc(2100, 2, 28, 12, 0), utc(2400, 12, 31, 0, 0)} {
		for i := 0; i < 400; i++ {
			d := time.Duration(i) * (37*time.Minute + 13*time.Second + 123456789*time.Nanosecond)
			instants = append(instants, base.Add(d), base.Add(-d))
		}
		instants = append(instants, base, base.Add(-time.Nanosecond), base.Add(24*time.Hour-time.Nanosecond), base.Add(24*time.Hour))
	}
	n := 0
	for _, in := range instants {
		for _, tt := range []time.Time{in, in.In(warsaw)} {
			if got, want := sinAltitude(tt, 52.2297, 21.0122), sinAltitudeRef(tt, 52.2297, 21.0122); got != want {
				t.Fatalf("%s: sinAltitude %v, reference %v", tt, got, want)
			}
			n++
		}
	}
	t.Logf("%d instants identical", n)
}

// TestCrossingJustBeforeMidnight (review finding 11): a sunrise whose
// geometric crossing is at about 23:59:59.5 belongs to its own date, with an
// in-day instant, and is not reported by the next date.
func TestCrossingJustBeforeMidnight(t *testing.T) {
	const lat, lon = 0, 86.22463289958719
	nov29, nov30 := utc(2026, 11, 29, 0, 0), utc(2026, 11, 30, 0, 0)
	threshold := sinD(SunriseAltitude)
	if before, at := sinAltitude(nov30.Add(-time.Second), lat, lon)-threshold, sinAltitude(nov30, lat, lon)-threshold; before >= 0 || at < 0 {
		t.Fatalf("test premise: the crossing must lie in (23:59:59, 00:00:00]: %v %v", before, at)
	}
	if mid := sinAltitude(nov30.Add(-500*time.Millisecond+time.Millisecond), lat, lon) - threshold; mid < 0 {
		t.Fatalf("test premise: the crossing must lie before 23:59:59.501: %v", mid)
	}
	up, _ := Crossings(nov29, nov30, lat, lon, SunriseAltitude)
	if want := nov30.Add(-time.Second); !up.OK || !up.Time.Equal(want) {
		t.Errorf("2026-11-29: sunrise %v %s, want %s (in the day, within a second)", up.OK, up.Time, want)
	}
	up2, _ := Crossings(nov30, nov30.Add(24*time.Hour), lat, lon, SunriseAltitude)
	if up2.OK && up2.Time.Before(nov30.Add(time.Hour)) {
		t.Errorf("2026-11-30 reports the previous date's sunrise at %s", up2.Time)
	}
}

// TestGrazingWholeSecond (review finding 12): above the threshold for one
// whole second at the extremum. The rise is at that second and the set at
// the next.
func TestGrazingWholeSecond(t *testing.T) {
	const lat, lon = 67.395706990927891, 1.5
	start, end := utc(2026, 12, 21, 0, 0), utc(2026, 12, 22, 0, 0)
	peak := time.Date(2026, 12, 21, 11, 52, 4, 0, time.UTC)
	threshold := sinD(SunriseAltitude)
	for _, c := range []struct {
		t     time.Time
		above bool
	}{{peak.Add(-time.Second), false}, {peak, true}, {peak.Add(time.Second), false}} {
		if got := sinAltitude(c.t, lat, lon) >= threshold; got != c.above {
			t.Fatalf("test premise: at %s above=%v, want %v", c.t.Format("15:04:05"), got, c.above)
		}
	}
	up, down := Crossings(start, end, lat, lon, SunriseAltitude)
	if !up.OK || !up.Time.Equal(peak) || !down.OK || !down.Time.Equal(peak.Add(time.Second)) {
		t.Errorf("rise %v %s, set %v %s; want %s and %s", up.OK, up.Time.Format("15:04:05"), down.OK, down.Time.Format("15:04:05"),
			peak.Format("15:04:05"), peak.Add(time.Second).Format("15:04:05"))
	}
}
