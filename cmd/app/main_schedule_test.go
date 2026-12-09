package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit"
)

// CHG-002 wiring tests in the daemon. Names carry the AC.

const scheduleReloadConfig = `{
	"Name": "t",
	"FakeDriver": {},
	%LOCATION%
	"Lights": [{"Name": "Porch lamp", "DigitalOutName": "mock_driver|d_out|1"}],
	"Scenes": [{"Name": "Porch", "Devices": ["Porch lamp"], "States": [
		{"Name": "Off", "Actions": ["off:Porch lamp"]},
		{"Name": "On", "Actions": ["on:Porch lamp"], "Schedules": [{"At": "%AT%"}]}
	]}]
}`

const testLocation = `"Location": {"Latitude": 52.2297, "Longitude": 21.0122},`

func writeScheduleConfig(t *testing.T, path, at, location string) {
	t.Helper()
	data := strings.NewReplacer("%AT%", at, "%LOCATION%", location).Replace(scheduleReloadConfig)
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
}

// AC2: a hand-edited invalid At, and a sun entry without a Location, are
// rejected before anything is stopped: the old instance, its services and
// its scheduler keep running, and the log names the entry.
func TestScheduleAC2_InvalidReloadKeepsInstanceAndScheduler(t *testing.T) {
	for _, tc := range []struct {
		name, at, location, want string
	}{
		{"invalid At", "25:00", testLocation, `scene \"Porch\" state \"On\" schedule #1 (\"25:00\")`},
		{"sun entry without Location", "sunset-30m", "", `scene \"Porch\" state \"On\" schedule #1 (\"sunset-30m\"): a sun-relative time needs the controller's Location`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.json")
			writeScheduleConfig(t, path, "23:30", testLocation)
			var logBuf bytes.Buffer
			logger := log.New(&logBuf)
			ctx := context.Background()
			current, err := loadSwKit(path, ctx, logger)
			if err != nil {
				t.Fatalf("loadSwKit: %v", err)
			}
			provider := swkit.NewStateProvider(current)
			configProvider := swkit.NewConfigProvider(current, path)
			svcs := startServices(ctx, current, time.Hour, 1, "test", logger)
			t.Cleanup(func() {
				stopInstance(current, svcs)
				_ = current.Close()
			})
			if st := current.SchedulerStatus(); st != "" {
				t.Fatalf("scheduler status before the reload = %q, want running", st)
			}

			writeScheduleConfig(t, path, tc.at, tc.location)
			gotSk, gotSvcs := performReload(path, current, provider, configProvider, svcs, ctx, time.Hour, 1, "test", logger)
			if gotSk != current || gotSvcs != svcs {
				t.Fatal("performReload replaced the running instance despite the invalid config")
			}
			select {
			case <-svcs.tickerDone:
				t.Fatal("the sync ticker was stopped")
			default:
			}
			if st := current.SchedulerStatus(); st != "" {
				t.Errorf("scheduler status after the rejected reload = %q, want still running", st)
			}
			if !strings.Contains(logBuf.String(), tc.want) {
				t.Errorf("log does not name the entry (%s):\n%s", tc.want, logBuf.String())
			}
			if !strings.Contains(logBuf.String(), "keeping current config") {
				t.Errorf("log does not say the current config is kept:\n%s", logBuf.String())
			}
		})
	}
}

// recordingServices wraps svcs so that cancelling them records the old
// instance's scheduler status at that moment.
func recordingServices(sk *swkit.SwKit, svcs *appServices, statusAtCancel *string) *appServices {
	cp := *svcs
	cancel := svcs.serviceCancel
	cp.serviceCancel = func() {
		*statusAtCancel = sk.SchedulerStatus()
		cancel()
	}
	return &cp
}

// AC14 (daemon wiring): loadSwKit enables the scheduler, startServices
// starts it next to the ticker, and stopInstance - used by performReload and
// by every shutdown path in main - stops it before the services are
// cancelled.
func TestScheduleAC14_DaemonWiringStartsAndStopsScheduler(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeScheduleConfig(t, path, "23:30", "")
	ctx := context.Background()
	sk, err := loadSwKit(path, ctx, log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer sk.Close()
	if st := sk.SchedulerStatus(); st != swkit.ScheduleStatusNotRunning {
		t.Fatalf("status before startServices = %q, want %q", st, swkit.ScheduleStatusNotRunning)
	}
	svcs := startServices(ctx, sk, time.Hour, 1, "test", log.New(nil))
	if st := sk.SchedulerStatus(); st != "" {
		t.Fatalf("status after startServices = %q, want running", st)
	}
	var atCancel string
	stopInstance(sk, recordingServices(sk, svcs, &atCancel))
	if atCancel != swkit.ScheduleStatusNotRunning {
		t.Errorf("scheduler status when the services were cancelled = %q, want it already stopped", atCancel)
	}
	select {
	case <-sk.SchedulerDone():
	default:
		t.Error("scheduler loop still running after stopInstance")
	}
}

// AC14: a successful performReload stops the old scheduler before cancelling
// its services, and the new generation's scheduler runs afterwards; a
// second reload right after it does the same.
func TestScheduleAC14_PerformReloadStopsOldStartsNew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeScheduleConfig(t, path, "23:30", "")
	ctx := context.Background()
	logger := log.New(nil)
	current, err := loadSwKit(path, ctx, logger)
	if err != nil {
		t.Fatal(err)
	}
	provider := swkit.NewStateProvider(current)
	configProvider := swkit.NewConfigProvider(current, path)
	svcs := startServices(ctx, current, time.Hour, 1, "test", logger)

	for i, at := range []string{"22:00", "21:00"} {
		writeScheduleConfig(t, path, at, "")
		var atCancel string
		old := current
		current, svcs = performReload(path, old, provider, configProvider, recordingServices(old, svcs, &atCancel), ctx, time.Hour, 1, "test", logger)
		if current == old {
			t.Fatalf("reload %d kept the old instance", i+1)
		}
		if atCancel != swkit.ScheduleStatusNotRunning {
			t.Errorf("reload %d: old scheduler status at cancel = %q, want stopped first", i+1, atCancel)
		}
		if st := current.SchedulerStatus(); st != "" {
			t.Errorf("reload %d: new scheduler status = %q, want running", i+1, st)
		}
	}
	stopInstance(current, svcs)
	_ = current.Close()
}
