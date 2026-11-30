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
				svcs.serviceCancel()
				<-svcs.tickerDone
				_ = current.Close()
			})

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
			if !strings.Contains(logBuf.String(), tc.want) {
				t.Errorf("log does not name the entry (%s):\n%s", tc.want, logBuf.String())
			}
			if !strings.Contains(logBuf.String(), "keeping current config") {
				t.Errorf("log does not say the current config is kept:\n%s", logBuf.String())
			}
		})
	}
}
