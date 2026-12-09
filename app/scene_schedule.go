package app

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// This file holds the scene schedule grammar and its save-time rules. A
// schedule entry sits on the scene state it activates
// (SceneStateConfig.Schedules) and says when to switch the scene to that
// state:
//
//	{"At": "sunset-30m", "Days": ["Mon", "Fri"], "OnlyFromOff": true}
//	{"At": "16:00", "Date": "12-24"}
//
// The rules are pure functions so the runtime preflight and every editor
// apply exactly the same checks (see ValidateSchedules).

// MaxScheduleOffset caps the offset of a sun-relative time ("sunset-30m").
const MaxScheduleOffset = 12 * time.Hour

// ScheduleEntry is one schedule entry of a scene state, as stored in the
// config file. Use ParseScheduleEntry to get the checked, typed form.
type ScheduleEntry struct {
	// At is the time of day: "HH:MM" (24 h, local time), or "sunrise",
	// "sunset", "dawn" or "dusk", optionally followed by "+" or "-" and a Go
	// duration of whole minutes, at most 12 h ("sunset-30m",
	// "sunrise+1h15m"). Case-insensitive.
	At string
	// Days restricts the entry to these weekdays ("Mon" … "Sun"). Absent
	// means every day; an empty list is an error.
	Days []string `json:",omitempty"`
	// Date restricts the entry to one date: "YYYY-MM-DD" fires once,
	// "MM-DD" every year. Not together with Days.
	Date string `json:",omitempty"`
	// OnlyFromOff carries the activation out only if the scene is in state 0
	// when it runs.
	OnlyFromOff bool `json:",omitzero"`
}

// Location is the controller's site, used for sun-relative schedule times.
// The fields are pointers so a missing value differs from a valid 0. Both are
// required together; latitude is north positive, longitude east positive.
type Location struct {
	Latitude  *float64 `json:",omitempty"`
	Longitude *float64 `json:",omitempty"`
}

// Coordinates returns the location's coordinates; ok is false when l is nil
// or either coordinate is missing. It does not range-check (see
// ValidateLocation).
func (l *Location) Coordinates() (lat, lon float64, ok bool) {
	if l == nil || l.Latitude == nil || l.Longitude == nil {
		return 0, 0, false
	}
	return *l.Latitude, *l.Longitude, true
}

// Clone returns a deep copy of l (nil stays nil).
func (l *Location) Clone() *Location {
	if l == nil {
		return nil
	}
	out := &Location{}
	if l.Latitude != nil {
		v := *l.Latitude
		out.Latitude = &v
	}
	if l.Longitude != nil {
		v := *l.Longitude
		out.Longitude = &v
	}
	return out
}

// SunEvent names the sun event a schedule time is relative to.
type SunEvent int

const (
	// SunNone marks a clock time ("HH:MM").
	SunNone SunEvent = iota
	SunSunrise
	SunSunset
	SunDawn
	SunDusk
)

var sunEventNames = [...]string{SunSunrise: "sunrise", SunSunset: "sunset", SunDawn: "dawn", SunDusk: "dusk"}

// String returns the config keyword ("sunrise", …), or "" for SunNone.
func (e SunEvent) String() string {
	if e <= SunNone || int(e) >= len(sunEventNames) {
		return ""
	}
	return sunEventNames[e]
}

// Rising reports whether the event is an upward crossing (sunrise, dawn).
func (e SunEvent) Rising() bool { return e == SunSunrise || e == SunDawn }

// Twilight reports whether the event is a civil twilight crossing (dawn,
// dusk, sun 6° below the horizon) rather than sunrise or sunset.
func (e SunEvent) Twilight() bool { return e == SunDawn || e == SunDusk }

// ScheduleAt is a parsed At value: a clock time, or a sun event with an
// offset.
type ScheduleAt struct {
	// Event is SunNone for a clock time.
	Event SunEvent
	// Hour and Minute are the clock time (Event == SunNone only).
	Hour, Minute int
	// Offset is added to the sun event's instant: whole minutes, at most
	// MaxScheduleOffset either way (sun events only).
	Offset time.Duration
}

// IsSun reports whether the time is relative to a sun event.
func (a ScheduleAt) IsSun() bool { return a.Event != SunNone }

// String renders the canonical config form: "07:05", "sunset",
// "sunset-30m", "sunrise+1h15m". It parses back to the same value.
func (a ScheduleAt) String() string {
	if !a.IsSun() {
		return fmt.Sprintf("%02d:%02d", a.Hour, a.Minute)
	}
	switch {
	case a.Offset > 0:
		return a.Event.String() + "+" + FormatStepDelay(a.Offset)
	case a.Offset < 0:
		return a.Event.String() + "-" + FormatStepDelay(-a.Offset)
	}
	return a.Event.String()
}

// ParseScheduleAt parses an At value (see ScheduleEntry.At).
func ParseScheduleAt(s string) (ScheduleAt, error) {
	v := strings.ToLower(strings.TrimSpace(s))
	if v == "" {
		return ScheduleAt{}, fmt.Errorf("At is required: \"HH:MM\", or sunrise/sunset/dawn/dusk with an optional offset such as \"sunset-30m\"")
	}
	if v[0] >= '0' && v[0] <= '9' {
		return parseClock(s, v)
	}
	for e := SunSunrise; int(e) < len(sunEventNames); e++ {
		name := e.String()
		if !strings.HasPrefix(v, name) {
			continue
		}
		rest := v[len(name):]
		if rest == "" {
			return ScheduleAt{Event: e}, nil
		}
		sign := rest[0]
		if sign != '+' && sign != '-' {
			break
		}
		durStr := rest[1:]
		if durStr == "" || durStr[0] == '+' || durStr[0] == '-' {
			return ScheduleAt{}, fmt.Errorf("invalid time %q: expected a duration after %q, e.g. %s%c30m", s, name+string(sign), name, sign)
		}
		d, err := time.ParseDuration(durStr)
		if err != nil {
			return ScheduleAt{}, fmt.Errorf("invalid offset %q in %q: use a duration such as 30m or 1h15m", durStr, s)
		}
		if d > MaxScheduleOffset {
			return ScheduleAt{}, fmt.Errorf("offset %q in %q exceeds the maximum of %s", durStr, s, FormatStepDelay(MaxScheduleOffset))
		}
		if d%time.Minute != 0 {
			return ScheduleAt{}, fmt.Errorf("offset %q in %q is not a whole number of minutes", durStr, s)
		}
		if sign == '-' {
			d = -d
		}
		return ScheduleAt{Event: e, Offset: d}, nil
	}
	return ScheduleAt{}, fmt.Errorf("invalid time %q: expected \"HH:MM\", or sunrise/sunset/dawn/dusk with an optional offset such as \"sunset-30m\"", s)
}

func parseClock(orig, v string) (ScheduleAt, error) {
	bad := fmt.Errorf("invalid time %q: expected \"HH:MM\" (24 h, two digits each, 00:00 to 23:59)", orig)
	if len(v) != 5 || v[2] != ':' || !allDigits(v[:2]) || !allDigits(v[3:]) {
		return ScheduleAt{}, bad
	}
	h, _ := strconv.Atoi(v[:2])
	m, _ := strconv.Atoi(v[3:])
	if h > 23 || m > 59 {
		return ScheduleAt{}, bad
	}
	return ScheduleAt{Hour: h, Minute: m}, nil
}

// WeekdaySet is a set of weekdays; the zero value means "every day" (no
// Days filter).
type WeekdaySet uint8

// Has reports whether d is in the set; an empty set matches every day.
func (s WeekdaySet) Has(d time.Weekday) bool { return s == 0 || s&(1<<uint(d)) != 0 }

// Weekdays returns the days in the set, Monday first; nil for an empty set.
func (s WeekdaySet) Weekdays() []time.Weekday {
	if s == 0 {
		return nil
	}
	var out []time.Weekday
	for i := 0; i < 7; i++ {
		d := time.Weekday((i + 1) % 7) // Mon … Sun
		if s&(1<<uint(d)) != 0 {
			out = append(out, d)
		}
	}
	return out
}

// String renders the set as config codes joined by commas, Monday first
// ("Mon,Fri"); "" for an empty set.
func (s WeekdaySet) String() string {
	var parts []string
	for _, d := range s.Weekdays() {
		parts = append(parts, WeekdayCode(d))
	}
	return strings.Join(parts, ",")
}

var weekdayCodes = [...]string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}

// WeekdayCode returns the config code of d ("Mon" …).
func WeekdayCode(d time.Weekday) string { return weekdayCodes[d] }

// ParseScheduleDays parses a Days list. nil (absent) is every day; an empty
// list, an unknown code or a repeated day is an error. Codes are matched
// case-insensitively.
func ParseScheduleDays(days []string) (WeekdaySet, error) {
	if days == nil {
		return 0, nil
	}
	if len(days) == 0 {
		return 0, fmt.Errorf("Days is empty: list at least one weekday (Mon … Sun), or omit Days for every day")
	}
	var set WeekdaySet
	for _, raw := range days {
		code := strings.TrimSpace(raw)
		found := -1
		for i, c := range weekdayCodes {
			if strings.EqualFold(code, c) {
				found = i
				break
			}
		}
		if found < 0 {
			return 0, fmt.Errorf("unknown weekday %q in Days: use Mon, Tue, Wed, Thu, Fri, Sat or Sun", raw)
		}
		bit := WeekdaySet(1 << uint(found))
		if set&bit != 0 {
			return 0, fmt.Errorf("weekday %s is listed twice in Days", weekdayCodes[found])
		}
		set |= bit
	}
	return set, nil
}

// ScheduleDate is a parsed Date filter. The zero value means no date filter.
type ScheduleDate struct {
	// Year is 0 for a yearly date ("MM-DD").
	Year  int
	Month time.Month
	Day   int
}

// IsSet reports whether there is a date filter.
func (d ScheduleDate) IsSet() bool { return d.Month != 0 }

// Yearly reports whether the date repeats every year ("MM-DD").
func (d ScheduleDate) Yearly() bool { return d.IsSet() && d.Year == 0 }

// String renders the config form: "2026-12-24", "12-24", or "" when unset.
func (d ScheduleDate) String() string {
	switch {
	case !d.IsSet():
		return ""
	case d.Year == 0:
		return fmt.Sprintf("%02d-%02d", int(d.Month), d.Day)
	}
	return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day)
}

// ParseScheduleDate parses a Date value: "YYYY-MM-DD" (once) or "MM-DD"
// (every year; "02-29" is valid and applies in leap years). "" is no filter.
func ParseScheduleDate(s string) (ScheduleDate, error) {
	v := strings.TrimSpace(s)
	if v == "" {
		return ScheduleDate{}, nil
	}
	bad := fmt.Errorf("invalid Date %q: expected \"YYYY-MM-DD\" (once) or \"MM-DD\" (every year)", s)
	var d ScheduleDate
	var md string
	switch len(v) {
	case 10:
		if v[4] != '-' || !allDigits(v[:4]) {
			return ScheduleDate{}, bad
		}
		d.Year, _ = strconv.Atoi(v[:4])
		if d.Year < 1 {
			return ScheduleDate{}, bad
		}
		md = v[5:]
	case 5:
		md = v
	default:
		return ScheduleDate{}, bad
	}
	if md[2] != '-' || !allDigits(md[:2]) || !allDigits(md[3:]) {
		return ScheduleDate{}, bad
	}
	m, _ := strconv.Atoi(md[:2])
	day, _ := strconv.Atoi(md[3:])
	if m < 1 || m > 12 || day < 1 {
		return ScheduleDate{}, bad
	}
	// A yearly date is checked against a leap year so 02-29 passes.
	checkYear := d.Year
	if checkYear == 0 {
		checkYear = 2000
	}
	if t := time.Date(checkYear, time.Month(m), day, 0, 0, 0, 0, time.UTC); t.Month() != time.Month(m) || t.Day() != day {
		return ScheduleDate{}, fmt.Errorf("invalid Date %q: no such day", s)
	}
	d.Month, d.Day = time.Month(m), day
	return d, nil
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// ScheduleRule is a parsed, checked schedule entry. It is a value type and is
// never modified after parsing.
type ScheduleRule struct {
	At          ScheduleAt
	Days        WeekdaySet   // 0 = every day
	Date        ScheduleDate // zero = no date filter
	OnlyFromOff bool
}

// ParseScheduleEntry parses and checks one entry: At, Days, Date, and that
// Days and Date are not both given. It does not check Location (a sun entry
// needs one; see ValidateSchedules) or duplicates.
func ParseScheduleEntry(e ScheduleEntry) (ScheduleRule, error) {
	at, err := ParseScheduleAt(e.At)
	if err != nil {
		return ScheduleRule{}, err
	}
	days, err := ParseScheduleDays(e.Days)
	if err != nil {
		return ScheduleRule{}, err
	}
	date, err := ParseScheduleDate(e.Date)
	if err != nil {
		return ScheduleRule{}, err
	}
	if e.Days != nil && date.IsSet() {
		return ScheduleRule{}, fmt.Errorf("Days and Date cannot be used together: use Days for weekdays or Date for one date")
	}
	return ScheduleRule{At: at, Days: days, Date: date, OnlyFromOff: e.OnlyFromOff}, nil
}

// Entry renders the rule back to its canonical config form.
func (r ScheduleRule) Entry() ScheduleEntry {
	e := ScheduleEntry{At: r.At.String(), Date: r.Date.String(), OnlyFromOff: r.OnlyFromOff}
	for _, d := range r.Days.Weekdays() {
		e.Days = append(e.Days, WeekdayCode(d))
	}
	return e
}

// String describes the rule for logs and messages: the time and its day or
// date filter, e.g. "sunset-30m Mon,Fri", "16:00 on 12-24", "23:30".
func (r ScheduleRule) String() string {
	s := r.At.String()
	switch {
	case r.Date.IsSet():
		s += " on " + r.Date.String()
	case r.Days != 0:
		s += " " + r.Days.String()
	}
	return s
}

// sameTrigger reports whether two rules fire at the same times (same At,
// Days and Date); OnlyFromOff is not compared.
func (r ScheduleRule) sameTrigger(o ScheduleRule) bool {
	return r.At == o.At && r.Days == o.Days && r.Date == o.Date
}

// NormalizeScheduleEntry returns e with whitespace trimmed, At lower-cased
// and weekday codes in their canonical case ("mon" becomes "Mon"); unknown
// codes are only trimmed. It does not otherwise rewrite the entry, so a
// hand-written offset such as "90m" is kept as written.
func NormalizeScheduleEntry(e ScheduleEntry) ScheduleEntry {
	out := ScheduleEntry{
		At:          strings.ToLower(strings.TrimSpace(e.At)),
		Date:        strings.TrimSpace(e.Date),
		OnlyFromOff: e.OnlyFromOff,
	}
	if e.Days != nil {
		out.Days = make([]string, len(e.Days))
		for i, d := range e.Days {
			d = strings.TrimSpace(d)
			for _, c := range weekdayCodes {
				if strings.EqualFold(d, c) {
					d = c
					break
				}
			}
			out.Days[i] = d
		}
	}
	return out
}

// CloneScheduleEntries returns a deep copy of entries: the list and every
// Days slice. nil stays nil, and an empty non-nil Days stays empty and
// non-nil (it is an error, not "every day", see ParseScheduleDays).
func CloneScheduleEntries(entries []ScheduleEntry) []ScheduleEntry {
	if entries == nil {
		return nil
	}
	out := make([]ScheduleEntry, len(entries))
	for i, e := range entries {
		out[i] = e
		if e.Days != nil {
			out[i].Days = append(make([]string, 0, len(e.Days)), e.Days...)
		}
	}
	return out
}

// NormalizeLocation returns nil for a Location with neither coordinate (an
// editor that cleared both fields), otherwise a copy of l.
func NormalizeLocation(l *Location) *Location {
	if l == nil || (l.Latitude == nil && l.Longitude == nil) {
		return nil
	}
	return l.Clone()
}

// ScheduleScene is the schedule-relevant view of a scene, so ValidateSchedules
// can check both the runtime config and the editable config.
type ScheduleScene struct {
	Name   string
	States []ScheduleState
}

// ScheduleState is the schedule-relevant view of one scene state.
type ScheduleState struct {
	Name      string
	Schedules []ScheduleEntry
}

// ValidateLocation checks a Location: both coordinates or neither, latitude
// -90..90, longitude -180..180. A nil Location is valid. Messages name the
// field (Location.Latitude, Location.Longitude).
func ValidateLocation(l *Location) []error {
	if l == nil {
		return nil
	}
	var errs []error
	switch {
	case l.Latitude == nil && l.Longitude != nil:
		errs = append(errs, fmt.Errorf("Location.Latitude is missing: Latitude and Longitude are required together"))
	case l.Latitude != nil && l.Longitude == nil:
		errs = append(errs, fmt.Errorf("Location.Longitude is missing: Latitude and Longitude are required together"))
	}
	if l.Latitude != nil {
		if v := *l.Latitude; math.IsNaN(v) || v < -90 || v > 90 {
			errs = append(errs, fmt.Errorf("Location.Latitude %v out of range (-90 to 90, north positive)", v))
		}
	}
	if l.Longitude != nil {
		if v := *l.Longitude; math.IsNaN(v) || v < -180 || v > 180 {
			errs = append(errs, fmt.Errorf("Location.Longitude %v out of range (-180 to 180, east positive)", v))
		}
	}
	return errs
}

// ScheduleEntryLabel names one entry in messages and logs:
// `scene "Porch" state "On" schedule #1 ("sunset-30m")`. entry is 0-based.
func ScheduleEntryLabel(scene, state string, entry int, at string) string {
	return fmt.Sprintf("scene %q state %q schedule #%d (%q)", scene, state, entry+1, at)
}

// ScheduleLocationError reports a sun-relative rule without a Location. Only
// a wholly absent Location is reported here: an incomplete one is reported by
// ValidateLocation, by field. The message carries no entry label.
func ScheduleLocationError(r ScheduleRule, loc *Location) error {
	locationGiven := loc != nil && (loc.Latitude != nil || loc.Longitude != nil)
	if r.At.IsSun() && !locationGiven {
		return fmt.Errorf("a sun-relative time needs the controller's Location (Latitude and Longitude)")
	}
	return nil
}

// ValidateSchedules checks every schedule entry of every scene state and the
// Location: each entry parses (ParseScheduleEntry), a sun-relative entry has
// a Location, no two entries of one state have the same At, Days and Date,
// and the Location itself is valid. Entry messages name scene, state and
// entry; Location messages name the field. OnlyFromOff is valid on any
// state, state 0 included.
func ValidateSchedules(scenes []ScheduleScene, loc *Location) []error {
	errs := ValidateLocation(loc)
	for _, sc := range scenes {
		for _, st := range sc.States {
			parsed := make([]ScheduleRule, len(st.Schedules))
			ok := make([]bool, len(st.Schedules))
			for i, e := range st.Schedules {
				label := ScheduleEntryLabel(sc.Name, st.Name, i, e.At)
				r, err := ParseScheduleEntry(e)
				if err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", label, err))
					continue
				}
				if err := ScheduleLocationError(r, loc); err != nil {
					errs = append(errs, fmt.Errorf("%s: %w", label, err))
				}
				for j := 0; j < i; j++ {
					if ok[j] && parsed[j].sameTrigger(r) {
						errs = append(errs, fmt.Errorf("%s: same time and days as schedule #%d", label, j+1))
						break
					}
				}
				parsed[i], ok[i] = r, true
			}
		}
	}
	return errs
}
