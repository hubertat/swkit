package swkit

import (
	"errors"
	"fmt"

	"github.com/hubertat/swkit/app"
)

// Preflight checks the parsed config for semantic errors without touching
// any driver or hardware. It exists because a config reload tears the
// running instance down before Setup runs: an error that only Setup finds
// would leave the controller with no active config. The daemon therefore
// calls Preflight on a freshly parsed config before stopping anything (see
// performReload in cmd/app), loadSwKit and cmd/tui call it before Setup, and
// Setup calls it first for direct callers.
//
// It collects every violation, each naming the device, into one error.
func (sw *SwKit) Preflight() error {
	var errs []error
	checkAutoOff := func(kind, name string, seconds int) {
		if err := app.ValidateAutoOffSeconds(seconds); err != nil {
			errs = append(errs, fmt.Errorf("%s %q: %w", kind, name, err))
		}
	}

	for _, c := range sw.Lights {
		checkAutoOff("light", c.Name, c.AutoOffSeconds)
	}
	for _, c := range sw.ColorLights {
		checkAutoOff("color light", c.Name, c.AutoOffSeconds)
	}
	for _, c := range sw.DimmableLights {
		checkAutoOff("dimmable light", c.Name, c.AutoOffSeconds)
	}
	for _, c := range sw.Outlets {
		checkAutoOff("outlet", c.Name, c.AutoOffSeconds)
	}

	// Scene schedules and the Location (CHG-002): the rules the editors
	// apply (app.ValidateSchedules). A sun-relative entry needs a Location.
	errs = append(errs, app.ValidateSchedules(scheduleScenesOf(sw.Scenes), sw.Location)...)

	return errors.Join(errs...)
}

// scheduleScenesOf is the schedule-relevant view of the runtime scene config.
func scheduleScenesOf(scenes []SceneConfig) []app.ScheduleScene {
	out := make([]app.ScheduleScene, 0, len(scenes))
	for _, s := range scenes {
		sc := app.ScheduleScene{Name: s.Name}
		for _, st := range s.States {
			sc.States = append(sc.States, app.ScheduleState{Name: st.Name, Schedules: st.Schedules})
		}
		out = append(out, sc)
	}
	return out
}
