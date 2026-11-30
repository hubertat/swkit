package agent

import (
	"time"

	"github.com/hubertat/swkit/app"
)

// scheduleToolDoc is appended to the device tools' descriptions (CHG-002).
const scheduleToolDoc = " For a scene: schedules lists the times it switches to a state on its own (state, at: HH:MM or sunrise/sunset/dawn/dusk with an offset, days or date, only_from_off), and schedule_next_at (controller local time), schedule_next_in_ms and schedule_next_state its next scheduled change; schedule_next_is_forecast means this program does not run schedules (a forecast only), and schedule_status says why schedules are not running normally (e.g. waiting for clock)."

// sceneScheduleView is the schedule part of a scene in both device tools:
// its schedule entries and its next scheduled change, as on the control API.
// Every field is omitted for other devices and for a scene with neither.
type sceneScheduleView struct {
	Schedules              []scheduleEntryView `json:"schedules,omitempty"`
	ScheduleNextAt         string              `json:"schedule_next_at,omitempty"`
	ScheduleNextInMs       int64               `json:"schedule_next_in_ms,omitempty"`
	ScheduleNextState      string              `json:"schedule_next_state,omitempty"`
	ScheduleNextIsForecast bool                `json:"schedule_next_is_forecast,omitempty"`
	ScheduleStatus         string              `json:"schedule_status,omitempty"`
}

// scheduleEntryView is one schedule entry of a scene state.
type scheduleEntryView struct {
	State       string   `json:"state"`
	At          string   `json:"at"`
	Days        []string `json:"days,omitempty"`
	Date        string   `json:"date,omitempty"`
	OnlyFromOff bool     `json:"only_from_off,omitempty"`
}

// sceneSchedule builds the view for device d from the state snapshot st.
func sceneSchedule(d app.DeviceState, st app.AppState, now time.Time) sceneScheduleView {
	var v sceneScheduleView
	if d.Type != app.DeviceTypeScene {
		return v
	}
	for i, entries := range d.SceneSchedules {
		name := ""
		if i < len(d.SceneStateNames) {
			name = d.SceneStateNames[i]
		}
		for _, e := range entries {
			v.Schedules = append(v.Schedules, scheduleEntryView{State: name, At: e.At, Days: e.Days, Date: e.Date, OnlyFromOff: e.OnlyFromOff})
		}
	}
	if !d.SceneNextScheduleAt.IsZero() {
		v.ScheduleNextAt = d.SceneNextScheduleAt.Format(time.RFC3339)
		v.ScheduleNextInMs = d.ScheduleNextRemaining(now).Milliseconds()
		v.ScheduleNextState = d.ScheduleNextStateName()
		v.ScheduleNextIsForecast = st.ScheduleForecastOnly
	}
	if len(v.Schedules) > 0 {
		v.ScheduleStatus = st.ScheduleStatus
	}
	return v
}
