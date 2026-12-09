package app

import (
	"testing"
	"time"
)

// Review finding 13: a scheduled state without a name still names the
// target of the next attempt, "State <n>" with n its 1-based position.
func TestScheduleNextStateNameUnnamedState(t *testing.T) {
	at := time.Date(2026, 11, 30, 16, 12, 0, 0, time.UTC)
	for _, tc := range []struct {
		names []string
		index int
		at    time.Time
		want  string
	}{
		{[]string{"Off", "Evening"}, 1, at, "Evening"},
		{[]string{"Off", ""}, 1, at, "State 2"},
		{[]string{"", "On"}, 0, at, "State 1"},
		{nil, 2, at, "State 3"},
		{[]string{"Off", ""}, 1, time.Time{}, ""}, // no next attempt
	} {
		d := DeviceState{SceneStateNames: tc.names, SceneNextScheduleIndex: tc.index, SceneNextScheduleAt: tc.at}
		if got := d.ScheduleNextStateName(); got != tc.want {
			t.Errorf("%q #%d: %q, want %q", tc.names, tc.index, got, tc.want)
		}
	}
}
