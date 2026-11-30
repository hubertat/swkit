package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/charmbracelet/log"
	"github.com/hubertat/swkit"
)

const standaloneScheduleConfig = `{
	"Name": "t",
	"FakeDriver": {},
	"Lights": [{"Name": "Porch lamp", "DigitalOutName": "mock_driver|d_out|1"}],
	"Scenes": [{"Name": "Porch", "Devices": ["Porch lamp"], "States": [
		{"Name": "Off", "Actions": ["off:Porch lamp"]},
		{"Name": "On", "Actions": ["on:Porch lamp"], "Schedules": [{"At": "08:00"}]}
	]}]
}`

// AC14 (wiring): the standalone TUI sets the config up without enabling the
// scheduler: it is never started, even if StartScheduler is called, and the
// status reads "not running in this program".
func TestScheduleAC14_StandaloneTUIDoesNotRunSchedules(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(standaloneScheduleConfig), 0644); err != nil {
		t.Fatal(err)
	}
	sk, err := loadStandalone(path, context.Background(), log.New(nil))
	if err != nil {
		t.Fatal(err)
	}
	defer sk.Close()
	sk.StartScheduler(context.Background())
	if st := sk.SchedulerStatus(); st != swkit.ScheduleStatusNotInThisProgram {
		t.Fatalf("status = %q, want %q", st, swkit.ScheduleStatusNotInThisProgram)
	}
}
