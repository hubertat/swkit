package app

import (
	"context"
	"errors"
	"time"
)

// StateProvider provides application state for UIs
type StateProvider interface {
	// GetState returns the current application state snapshot
	GetState() AppState

	// Subscribe returns a channel that receives state updates
	// The channel is closed when the context is cancelled
	Subscribe(ctx context.Context, interval time.Duration) <-chan AppState
}

// DeviceController extends StateProvider with control capabilities
type DeviceController interface {
	StateProvider
	// ToggleDevice toggles the device at the given index
	ToggleDevice(index int) ControlResult
	// SetDevice sets the device at the given index to the given state
	SetDevice(index int, state bool) ControlResult
	// SetDeviceBrightness sets the brightness (0-100) of the device at the given index
	SetDeviceBrightness(index int, pct int) ControlResult
	// AdjustDeviceBrightness changes the brightness of the device at the given index
	// by delta (relative, may be negative), clamped to 0-100.
	AdjustDeviceBrightness(index int, delta int) ControlResult
	// SetDeviceValueFor sets the device on/off for the given duration (seconds),
	// then reverts to its prior state.
	SetDeviceValueFor(index int, state bool, seconds int) ControlResult
}

// IoOutputController extends StateProvider with raw IO output toggle
type IoOutputController interface {
	ToggleIoOutput(driverName string, outputIndex int) error
}

// IoAnalogOutputController extends StateProvider with raw analog IO output set
type IoAnalogOutputController interface {
	SetIoAnalogOutput(driverName string, outputIndex int, value int) error
}

// SchedulePreview is a forecast for one schedule entry (CHG-002): up to
// three future fire instants in the controller's zone, the zone's
// abbreviation, and a note when there are none ("expired", "no event on that
// date", "none in the next 366 days", "none in the next 8 years").
type SchedulePreview struct {
	Occurrences []time.Time
	Zone        string
	Note        string
	// Now is the controller's clock reading the forecast was made from, in
	// its zone: the reference a client uses to tell when the first
	// occurrence has passed, independent of its own clock.
	Now time.Time
}

// ErrSchedulePreviewBusy is returned by PreviewSchedule when no forecast
// slot became free within the provider's short wait (the preview endpoint
// answers 503).
var ErrSchedulePreviewBusy = errors.New("schedule preview is busy, try again")

// SchedulePreviewer is the optional provider capability behind GET
// /api/schedule/preview. draft, when non-nil, is a location being edited
// (both coordinates); nil uses the active runtime location. An error is an
// invalid entry or location, with the shared validator's message, or, for a
// valid request, ErrSchedulePreviewBusy or ctx's error when the forecast
// could not run or was cancelled.
type SchedulePreviewer interface {
	PreviewSchedule(ctx context.Context, entry ScheduleEntry, draft *Location) (SchedulePreview, error)
}
