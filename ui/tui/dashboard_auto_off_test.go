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

// AC13/AC14 in the TUI, CHG-001 full review finding 7: the dashboard shows
// the remaining time on the row and in the detail under one rule: only for
// a usable snapshot of a device that reads on, healthy and readable. The
// time progresses locally between snapshots (presentation clock from the
// snapshot's arrival) and disappears once the snapshot is stale; the
// configured period stays visible. In a program without timers the detail
// says they are not running.
func TestDashboardAutoOff(t *testing.T) {
	now := time.Now()
	local := now
	m := NewModelFromOptions(Options{Provider: &fakeStateProvider{state: mockDriverState()}})
	defer m.Close()
	m.clock = func() time.Time { return local }
	m.applyState(app.AppState{
		Timestamp:      now,
		AutoOffRunning: true,
		Devices: []app.DeviceState{
			{Name: "Hall", Type: app.DeviceTypeLight, IsOn: true, IsHealthy: true, HomeKitEnabled: true, AutoOffSeconds: 1800, AutoOffAt: now.Add(4*time.Minute + 5*time.Second)},
			{Name: "Fan", Type: app.DeviceTypeOutlet, IsHealthy: true, HomeKitEnabled: true, AutoOffSeconds: 60},
			{Name: "Stale", Type: app.DeviceTypeLight, IsOn: true, IsHealthy: true, HomeKitEnabled: true, AutoOffSeconds: 60, AutoOffAt: now.Add(30 * time.Second), StateError: "stale"},
			{Name: "Offline", Type: app.DeviceTypeLight, IsOn: true, HomeKitEnabled: true, AutoOffSeconds: 60, AutoOffAt: now.Add(30 * time.Second)},
			{Name: "Lagging", Type: app.DeviceTypeLight, IsHealthy: true, HomeKitEnabled: true, AutoOffSeconds: 60, AutoOffAt: now.Add(30 * time.Second)},
		},
	})
	list := m.renderDeviceList(10)
	lines := strings.Split(list, "\n")
	if !strings.Contains(lines[0], "off in 4m 05s") {
		t.Errorf("running timer not on the row:\n%s", list)
	}
	if strings.Count(list, "off in") != 1 {
		t.Errorf("countdown shown for an unreadable, offline or reported-off device:\n%s", list)
	}

	m.cursor = 0
	detail := m.renderDeviceDetail()
	if !strings.Contains(detail, "Auto off: 30m") || !strings.Contains(detail, "Off in:   4m 05s") {
		t.Errorf("detail:\n%s", detail)
	}
	if strings.Contains(detail, "not running") {
		t.Errorf("daemon detail says timers are not running:\n%s", detail)
	}
	for _, i := range []int{2, 3, 4} {
		m.cursor = i
		detail := m.renderDeviceDetail()
		if strings.Contains(detail, "Off in") || !strings.Contains(detail, "Auto off: 1m") {
			t.Errorf("detail of %s:\n%s", m.state.Devices[i].Name, detail)
		}
	}

	// Time progresses locally while no new snapshot arrives.
	local = local.Add(3 * time.Second)
	if list := m.renderDeviceList(10); !strings.Contains(list, "off in 4m 02s") {
		t.Errorf("countdown did not progress between snapshots:\n%s", list)
	}
	m.cursor = 0
	if detail := m.renderDeviceDetail(); !strings.Contains(detail, "Off in:   4m 02s") {
		t.Errorf("detail countdown did not progress:\n%s", detail)
	}

	// Polls stop completing: once the snapshot is stale the countdown goes,
	// the configured period stays.
	local = local.Add(autoOffStaleAfter)
	if list := m.renderDeviceList(10); strings.Contains(list, "off in") {
		t.Errorf("countdown shown for a stale snapshot:\n%s", list)
	}
	if detail := m.renderDeviceDetail(); strings.Contains(detail, "Off in") || !strings.Contains(detail, "Auto off: 30m") {
		t.Errorf("stale detail:\n%s", detail)
	}

	// A fresh snapshot shows it again.
	m.applyState(app.AppState{
		Timestamp:      now.Add(10 * time.Second),
		AutoOffRunning: true,
		Devices:        m.state.Devices,
	})
	if list := m.renderDeviceList(10); !strings.Contains(list, "off in 3m 55s") {
		t.Errorf("countdown after a fresh snapshot:\n%s", list)
	}

	// Standalone TUI: the period, and a note that timers do not run here.
	m.state.AutoOffRunning = false
	m.cursor = 1
	if detail := m.renderDeviceDetail(); !strings.Contains(detail, "Auto off: 1m") || !strings.Contains(detail, "timers are not running in this program") {
		t.Errorf("standalone detail:\n%s", detail)
	}
}

// The presentation tick reschedules itself, so countdowns repaint while no
// state snapshot arrives.
func TestDashboardAutoOffTickReschedules(t *testing.T) {
	m := NewModelFromOptions(Options{Provider: &fakeStateProvider{state: mockDriverState()}})
	defer m.Close()
	_, cmd := m.Update(autoOffTickMsg{})
	if cmd == nil {
		t.Fatal("auto-off tick did not schedule the next one")
	}
}
