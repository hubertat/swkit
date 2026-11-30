// Package sun computes when the sun crosses a given altitude, for sunrise,
// sunset and civil twilight schedules. It uses only the standard library.
//
// The solar position follows the NOAA Solar Calculator worksheet, which
// implements equations from Jean Meeus, "Astronomical Algorithms"
// (https://gml.noaa.gov/grad/solcalc/calcdetails.html). The equations are
// evaluated at absolute instants, so any longitude and civil days of 23 or 25
// hours work. Crossings are found numerically within a caller-given interval
// rather than with the closed-form sunrise equation, which lets a day with no
// event, or with only one of the two, be reported cleanly.
//
// Accuracy against NOAA and USNO tables is within about a minute at mid
// latitudes. No correction for the observer's elevation is applied.
package sun

import (
	"math"
	"time"
)

const (
	// SunriseAltitude is the solar centre altitude, in degrees, at sunrise
	// and sunset: the apparent upper limb on a level horizon with standard
	// refraction.
	SunriseAltitude = -0.833
	// CivilTwilightAltitude is the solar centre altitude, in degrees, at
	// civil dawn and dusk.
	CivilTwilightAltitude = -6.0
)

// gridStep is the sampling step of the altitude function. Extrema between
// samples are located separately, so a short interval above (or below) the
// threshold that falls between two samples is still found.
const gridStep = 15 * time.Minute

// Event is one crossing. OK is false when there is none in the interval.
type Event struct {
	Time time.Time
	OK   bool
}

// Crossings returns the first upward and the first downward crossing of the
// given solar altitude (degrees) within [dayStart, dayEnd), for an observer
// at lat (degrees, north positive) and lon (degrees, east positive).
//
// Upward is sunrise or dawn, downward sunset or dusk. Each is absent (OK
// false) when the sun does not cross the altitude in that direction in the
// interval: polar day or night, or the first or last day of a polar season.
//
// Which interval a crossing belongs to is decided by the crossing itself,
// before any rounding: near a bound, by the sign of the altitude function at
// the bound (see place). A crossing strictly inside [dayStart, dayEnd)
// belongs to it however close to dayEnd it is; one exactly at dayStart
// belongs to it and one exactly at dayEnd to the next interval. So
// consecutive intervals never report one crossing twice or lose it. The
// reported instant is resolved to one second and always lies in the
// interval: the first whole second on the far side of the crossing, or,
// when that second is dayEnd or later, the last whole second before dayEnd.
// When an interval contains more than one crossing in a direction, the
// first is returned.
func Crossings(dayStart, dayEnd time.Time, lat, lon, altitude float64) (up, down Event) {
	return crossings(dayStart, dayEnd, lat, lon, altitude, true)
}

// Altitude returns the geometric altitude of the solar centre in degrees,
// without atmospheric refraction, at t for an observer at lat, lon.
func Altitude(t time.Time, lat, lon float64) float64 {
	return deg(math.Asin(clamp(sinAltitude(t, lat, lon))))
}

// crossings implements Crossings; refine=false disables extremum refinement
// so a test can show what a grid-only search misses.
func crossings(dayStart, dayEnd time.Time, lat, lon, altitude float64, refine bool) (up, down Event) {
	dayStart = dayStart.Round(0)
	dayEnd = dayEnd.Round(0)
	if !dayEnd.After(dayStart) {
		return Event{}, Event{}
	}
	threshold := sinD(altitude)
	f := func(t time.Time) float64 { return sinAltitude(t, lat, lon) - threshold }
	// df is proportional to the derivative of f at t (central difference).
	df := func(t time.Time) float64 { return f(t.Add(time.Second)) - f(t.Add(-time.Second)) }

	// Whole seconds keep every sample on the lattice the result is defined on.
	start := ceilSecond(dayStart)
	end := ceilSecond(dayEnd)

	var grid []time.Time
	for t := start; t.Before(end); t = t.Add(gridStep) {
		grid = append(grid, t)
	}
	grid = append(grid, end)

	// One sample just before the interval, so a crossing at dayStart is seen
	// as a sign change.
	pts := make([]time.Time, 0, len(grid)+8)
	pts = append(pts, start.Add(-time.Second))
	var prevD float64
	if refine {
		prevD = df(grid[0])
	}
	for i, t := range grid {
		pts = append(pts, t)
		if !refine || i+1 == len(grid) {
			continue
		}
		nextD := df(grid[i+1])
		switch {
		case prevD == 0 || nextD == 0:
			// A stationary point exactly at a grid sample: that sample is
			// already a sample point, and a crossing on either side of it
			// is bracketed by it.
		case (prevD > 0) != (nextD > 0):
			// An extremum between two grid samples: add both whole seconds
			// around it, in order. The function can be on the far side of the
			// threshold at only one of them (a whole-second grazing crossing).
			if lo, hi, ok := bisectSign(t, grid[i+1], df); ok {
				for _, e := range []time.Time{lo, hi} {
					if e.After(pts[len(pts)-1]) && e.Before(grid[i+1]) {
						pts = append(pts, e)
					}
				}
			}
		}
		prevD = nextD
	}

	vals := make([]float64, len(pts))
	for i, t := range pts {
		vals[i] = f(t)
	}
	for i := 0; i+1 < len(pts); i++ {
		a, b := vals[i] >= 0, vals[i+1] >= 0
		if a == b {
			continue
		}
		r, ok := place(pts[i], pts[i+1], a, dayStart, dayEnd, f)
		if !ok {
			continue
		}
		if !a && !up.OK {
			up = Event{Time: r, OK: true}
		}
		if a && !down.OK {
			down = Event{Time: r, OK: true}
		}
		if up.OK && down.OK {
			break
		}
	}
	return up, down
}

// place locates the crossing bracketed by lo and hi (lo on the side loAbove
// says, hi on the other) and decides whether it belongs to [dayStart,
// dayEnd). It returns the reported instant (see Crossings) and true when it
// does.
//
// When the one-second bracket straddles a bound, membership is decided by
// the sign of the altitude function at the bound itself, never by a rounded
// instant: an upward crossing (the first instant at or above the altitude)
// lies before a bound exactly when the function is already strictly above
// there, a downward one (the first instant below) exactly when it is
// already below. So a crossing strictly inside the interval belongs to it
// however close to dayEnd it is, one exactly at dayStart belongs to it, one
// exactly at dayEnd belongs to the next interval, and adjacent intervals
// apply the same test at their shared bound.
func place(lo, hi time.Time, loAbove bool, dayStart, dayEnd time.Time, f func(time.Time) float64) (time.Time, bool) {
	lo, hi = bisectRoot(lo, hi, loAbove, f, time.Second)
	if !lo.Before(dayStart) && hi.Before(dayEnd) {
		return hi, true // clearly inside
	}
	if !lo.Before(dayEnd) || hi.Before(dayStart) {
		return time.Time{}, false // clearly outside
	}
	upward := !loAbove
	crossedBy := func(t time.Time) bool {
		if v := f(t); upward {
			return v > 0
		} else {
			return v < 0
		}
	}
	if lo.Before(dayStart) && crossedBy(dayStart) {
		return time.Time{}, false // crossed before dayStart
	}
	if !hi.Before(dayEnd) && !crossedBy(dayEnd) {
		return time.Time{}, false // not crossed before dayEnd
	}
	// An instant in the interval: the first whole second on the far side,
	// or the last whole second before dayEnd when that is dayEnd or later.
	r := hi
	if !r.Before(dayEnd) {
		r = ceilSecond(dayEnd).Add(-time.Second)
	}
	if r.Before(dayStart) {
		r = dayStart
	}
	return r, true
}

// bisectRoot narrows (lo, hi], where f(lo) >= 0 is loAbove and f(hi) is on
// the other side, to adjacent points of the res lattice (lo and hi must lie
// on it) and returns them: hi is the first lattice point on the far side of
// the crossing.
func bisectRoot(lo, hi time.Time, loAbove bool, f func(time.Time) float64, res time.Duration) (time.Time, time.Time) {
	for hi.Sub(lo) > res {
		mid := lo.Add(hi.Sub(lo) / 2).Truncate(res)
		if !mid.After(lo) {
			mid = lo.Add(res)
		}
		if (f(mid) >= 0) == loAbove {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo, hi
}

// bisectSign locates the sign change of g in (lo, hi) to adjacent whole
// seconds and returns them. It reports false if g has no sign change there
// (including g(lo) == 0, a stationary point at lo itself).
func bisectSign(lo, hi time.Time, g func(time.Time) float64) (time.Time, time.Time, bool) {
	gl := g(lo)
	if gl == 0 || (gl > 0) == (g(hi) > 0) {
		return time.Time{}, time.Time{}, false
	}
	for hi.Sub(lo) > time.Second {
		mid := lo.Add(hi.Sub(lo) / 2).Truncate(time.Second)
		if !mid.After(lo) {
			mid = lo.Add(time.Second)
		}
		if (g(mid) > 0) == (gl > 0) {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo, hi, true
}

// sinAltitude returns the sine of the geometric solar altitude at t, using
// the NOAA worksheet equations for declination and the equation of time.
func sinAltitude(t time.Time, lat, lon float64) float64 {
	sec, nsec := t.Unix(), t.Nanosecond()
	unix := float64(sec) + float64(nsec)/1e9
	jd := 2440587.5 + unix/86400
	tc := (jd - 2451545.0) / 36525 // Julian centuries since J2000.0

	l := math.Mod(280.46646+tc*(36000.76983+0.0003032*tc), 360) // geometric mean longitude
	m := 357.52911 + tc*(35999.05029-0.0001537*tc)              // geometric mean anomaly
	e := 0.016708634 - tc*(0.000042037+0.0000001267*tc)         // orbit eccentricity
	c := sinD(m)*(1.914602-tc*(0.004817+0.000014*tc)) +
		sinD(2*m)*(0.019993-0.000101*tc) + 0.000289*sinD(3*m) // equation of centre
	omega := 125.04 - 1934.136*tc
	lambda := l + c - 0.00569 - 0.00478*sinD(omega)                       // apparent longitude
	eps0 := 23 + (26+(21.448-tc*(46.815+tc*(0.00059-0.001813*tc)))/60)/60 // mean obliquity
	eps := eps0 + 0.00256*cosD(omega)                                     // corrected obliquity
	decl := deg(math.Asin(clamp(sinD(eps) * sinD(lambda))))               // declination
	y := math.Pow(tanD(eps/2), 2)
	eqTime := 4 * deg(y*sinD(2*l)-2*e*sinD(m)+4*e*y*sinD(m)*cosD(2*l)-
		0.5*y*y*sinD(4*l)-1.25*e*e*sinD(2*m)) // minutes

	// Time since UTC midnight, split without time.Date (this runs for every
	// sample): floor to the UTC day, then the same Duration.Minutes as before.
	secOfDay := sec % 86400
	if secOfDay < 0 {
		secOfDay += 86400
	}
	minutes := (time.Duration(secOfDay)*time.Second + time.Duration(nsec)).Minutes()
	hourAngle := (minutes + eqTime + 4*lon - 720) / 4

	return sinD(lat)*sinD(decl) + cosD(lat)*cosD(decl)*cosD(hourAngle)
}

func ceilSecond(t time.Time) time.Time {
	if tr := t.Truncate(time.Second); !tr.Equal(t) {
		return tr.Add(time.Second)
	}
	return t
}

func clamp(x float64) float64 { return math.Max(-1, math.Min(1, x)) }

func deg(rad float64) float64 { return rad * 180 / math.Pi }
func rad(deg float64) float64 { return deg * math.Pi / 180 }

func sinD(x float64) float64 { return math.Sin(rad(x)) }
func cosD(x float64) float64 { return math.Cos(rad(x)) }
func tanD(x float64) float64 { return math.Tan(rad(x)) }
