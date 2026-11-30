package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/hubertat/swkit/app"
)

func TestFormatAutoOffRemaining(t *testing.T) {
	for _, c := range []struct {
		d    time.Duration
		want string
	}{
		{time.Millisecond, "1s"},
		{42 * time.Second, "42s"},
		{59*time.Second + time.Millisecond, "1m 00s"},
		{4*time.Minute + 5*time.Second, "4m 05s"},
		{12*time.Minute + 40*time.Second, "12m"},
		{65 * time.Minute, "1h 05m"},
		{24 * time.Hour, "24h 00m"},
	} {
		if got := formatAutoOffRemaining(c.d); got != c.want {
			t.Errorf("formatAutoOffRemaining(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

// AC13/AC14 in the TUI: the dashboard shows the remaining time on the row
// and the period in the detail, hides the countdown for an unreadable state,
// and in a program without timers says they are not running.
func TestDashboardAutoOff(t *testing.T) {
	now := time.Now()
	m := NewModelFromOptions(Options{Provider: &fakeStateProvider{state: mockDriverState()}})
	defer m.Close()
	m.state = app.AppState{
		Timestamp:      now,
		AutoOffRunning: true,
		Devices: []app.DeviceState{
			{Name: "Hall", Type: app.DeviceTypeLight, IsOn: true, HomeKitEnabled: true, AutoOffSeconds: 1800, AutoOffAt: now.Add(4*time.Minute + 5*time.Second)},
			{Name: "Fan", Type: app.DeviceTypeOutlet, HomeKitEnabled: true, AutoOffSeconds: 60},
			{Name: "Stale", Type: app.DeviceTypeLight, HomeKitEnabled: true, AutoOffSeconds: 60, AutoOffAt: now.Add(30 * time.Second), StateError: "stale"},
		},
	}
	list := m.renderDeviceList(10)
	lines := strings.Split(list, "\n")
	if !strings.Contains(lines[0], "off in 4m 05s") {
		t.Errorf("running timer not on the row:\n%s", list)
	}
	if strings.Count(list, "off in") != 1 {
		t.Errorf("countdown shown for a device without a readable running timer:\n%s", list)
	}

	m.cursor = 0
	detail := m.renderDeviceDetail()
	if !strings.Contains(detail, "Auto off: 30m") || !strings.Contains(detail, "Off in:   4m 05s") {
		t.Errorf("detail:\n%s", detail)
	}
	if strings.Contains(detail, "not running") {
		t.Errorf("daemon detail says timers are not running:\n%s", detail)
	}
	m.cursor = 2
	if detail := m.renderDeviceDetail(); !strings.Contains(detail, "unknown") {
		t.Errorf("stale detail:\n%s", detail)
	}

	// Standalone TUI: the period, and a note that timers do not run here.
	m.state.AutoOffRunning = false
	m.cursor = 1
	if detail := m.renderDeviceDetail(); !strings.Contains(detail, "Auto off: 1m") || !strings.Contains(detail, "timers are not running in this program") {
		t.Errorf("standalone detail:\n%s", detail)
	}
}
