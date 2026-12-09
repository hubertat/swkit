package tui

import (
	"fmt"
	"time"

	"github.com/hubertat/swkit/app"
)

// Scene schedules (CHG-002) are shown read-only in the TUI: they are edited
// in the web Scene Studio or in config.json, and the TUI only keeps them
// intact when it saves (EditableConfig carries them, see Clone).

// scheduleWeekdayAfter is how far ahead a next scheduled change also shows
// its weekday, as on the control page ("Evening Mon 16:12").
const scheduleWeekdayAfter = 18 * time.Hour

// scheduleEntryText describes one schedule entry as stored: its time and its
// day or date filter ("sunset-30m Mon,Fri", "16:00 on 12-24"), plus "only
// from off" for an OnlyFromOff entry. An entry that does not parse (a hand
// edit the daemon would refuse) is shown as written and marked invalid.
func scheduleEntryText(e app.ScheduleEntry) string {
	r, err := app.ParseScheduleEntry(e)
	if err != nil {
		return e.At + " [invalid]"
	}
	s := r.String()
	if r.Date.IsSet() && !r.Date.Yearly() {
		s = r.At.String() + " once on " + r.Date.String()
	}
	if r.OnlyFromOff {
		s += ", only from off"
	}
	return s
}

// formatScheduleNext is a next scheduled change: the controller's wall time,
// with the weekday when it is more than 18 h away, and the time left
// ("Mon 16:12, in 1d 2h"; "16:12, in 3h 05m").
func formatScheduleNext(at, now time.Time) string {
	left := at.Sub(now)
	when := at.Format("15:04")
	if left > scheduleWeekdayAfter {
		when = at.Format("Mon 15:04")
	}
	return when + ", in " + formatScheduleIn(left)
}

// formatScheduleIn is the time left before a scheduled change: as the
// auto-off countdown below a day, whole days and hours beyond.
func formatScheduleIn(d time.Duration) string {
	if d < 24*time.Hour {
		return formatAutoOffRemaining(max(d, time.Millisecond))
	}
	h := int(d / time.Hour)
	return fmt.Sprintf("%dd %dh", h/24, h%24)
}

// scheduleNextLabel is the label of a scene's next scheduled change: the
// runtime next attempt in the daemon, a forecast in a program that does not
// run schedules (AppState.ScheduleForecastOnly).
func scheduleNextLabel(forecastOnly bool) string {
	if forecastOnly {
		return "Forecast: "
	}
	return "Next:     "
}

// sceneScheduleLines is the schedule part of a scene's detail: the next
// scheduled change and, when it is not running normally, the scheduler's
// status. Nothing for other devices or a scene with neither.
func (m Model) sceneScheduleLines(device app.DeviceState) []string {
	if device.Type != app.DeviceTypeScene {
		return nil
	}
	var lines []string
	if !device.SceneNextScheduleAt.IsZero() {
		lines = append(lines, m.theme.Secondary.Render(scheduleNextLabel(m.state.ScheduleForecastOnly))+
			m.theme.On.Render(device.ScheduleNextStateName())+" "+
			formatScheduleNext(device.SceneNextScheduleAt, m.state.Timestamp))
	}
	if m.state.ScheduleStatus != "" {
		lines = append(lines, m.theme.Secondary.Render("Schedule: ")+m.theme.Error.Render(m.state.ScheduleStatus))
	}
	return lines
}

// sceneScheduleBadge is the short next scheduled change on a scene's row in
// the device list ("→ Evening 16:12"), or "".
func (m Model) sceneScheduleBadge(device app.DeviceState) string {
	if device.Type != app.DeviceTypeScene || device.SceneNextScheduleAt.IsZero() {
		return ""
	}
	when := device.SceneNextScheduleAt.Format("15:04")
	if device.SceneNextScheduleAt.Sub(m.state.Timestamp) > scheduleWeekdayAfter {
		when = device.SceneNextScheduleAt.Format("Mon 15:04")
	}
	return " " + m.theme.Secondary.Render("→ "+device.ScheduleNextStateName()+" "+when)
}
