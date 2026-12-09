package app

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// AppState represents a snapshot of the entire application state
type AppState struct {
	Name      string
	Timestamp time.Time
	Drivers   []DriverState
	Devices   []DeviceState
	HomeKit   HomeKitState
	IoDebug   []IoPointDebugState

	// AutoOffRunning reports whether auto-off timers run in this program.
	// Only the daemon runs them; in the standalone TUI it is false and a
	// configured DeviceState.AutoOffSeconds is shown for information only.
	AutoOffRunning bool

	// ScheduleStatus is the scene scheduler's status (CHG-002): "" when
	// there are no schedules or all is normal, "waiting for clock",
	// "waiting: clock went back", "not running" (a daemon scheduler before
	// its start or after its stop, normally only for a moment around a
	// reload), or "not running in this program" (the standalone TUI).
	ScheduleStatus string
	// ScheduleForecastOnly is true only in a program that does not run
	// schedules (the standalone TUI): DeviceState.SceneNextScheduleAt is
	// then a forecast, to be labelled as such. In the daemon it is the
	// runtime next attempt.
	ScheduleForecastOnly bool
}

// IoPointDebugState represents the state of a single IO point for debug display
type IoPointDebugState struct {
	DriverName   string
	Index        int
	Name         string // e.g. "M1:DI3[2]"
	Type         string // "input", "output" or "analog_output"
	State        bool
	Healthy      bool
	LastChanged  time.Time // zero if never changed since startup
	LastEvent    time.Time // zero if no explicit event received (e.g. button press)
	ConfiguredAs string    // name of device that uses this IO point, empty if unconfigured
	CustomName   string    // user-assigned label; empty if not set

	// Analog fields, populated only when Type == "analog_output".
	Value int // raw analog value
	Min   int // minimum of the analog range
	Max   int // maximum of the analog range
}

// IoNamesManager is implemented by providers that support persistent, shared IO point naming.
type IoNamesManager interface {
	SetIoName(key, name string)    // set or clear (empty = delete)
	GetIoName(key string) string   // single lookup
	GetIoNames() map[string]string // returns a copy of all names
	LoadIoNames(path string) error
	SaveIoNames(path string) error
}

// IoDebugKey returns the canonical map key for a named IO point.
// Format: "driverName|ioType|index" e.g. "shelly|input|0"
func IoDebugKey(driverName, ioType string, index int) string {
	return driverName + "|" + ioType + "|" + strconv.Itoa(index)
}

// DriverState represents the status of an IO driver
type DriverState struct {
	Name       string
	Ready      bool
	StatusInfo string          // Additional status info from DriverStatusProvider
	Details    json.RawMessage // Structured JSON details, driver-specific
}

// DeviceType indicates the category of device
type DeviceType string

const (
	DeviceTypeLight         DeviceType = "light"
	DeviceTypeColorLight    DeviceType = "color_light"
	DeviceTypeDimmableLight DeviceType = "dimmable_light"
	DeviceTypeOutlet        DeviceType = "outlet"
	DeviceTypeButton        DeviceType = "button"
	DeviceTypeScene         DeviceType = "scene"
)

// DeviceState represents the status of a device
type DeviceState struct {
	Name           string
	Type           DeviceType
	IsOn           bool
	IsHealthy      bool
	IsFaulty       bool
	HomeKitEnabled bool

	// StateError is set when the on/off state could not be read from the
	// driver (e.g. stale or disconnected). IsOn is then false by default and
	// must not be presented as a real reading.
	StateError string

	OutputIoId       string                  // lights, color lights, outlets, dimmable lights
	RgbwIoId         string                  // color lights only
	AnalogIoId       string                  // dimmable lights only
	EventInputId     string                  // buttons only
	ControlRelations []ButtonControlRelation // buttons only

	Brightness int // dimmable lights only: 0-100

	LastEventType string    // buttons only: last push event type, e.g. "single_press"
	LastEventTime time.Time // buttons only: when last push event occurred; zero if never

	SceneStateIndex int      // scenes only: index of the active state (0 = off)
	SceneStateNames []string // scenes only: names of all states, in order
	// SceneNextIndex (scenes only) is the state a toggle would select now:
	// usually SceneStateIndex+1 (wrapping), or 0 once the scene's toggle
	// timeout has expired. Read in one snapshot with SceneStateIndex. A
	// prediction for clients; the toggle itself decides authoritatively.
	SceneNextIndex int

	// AutoOffSeconds (lights, color lights, dimmable lights, outlets) is the
	// device's own configured auto-off period; 0 = none. A device that
	// shares its power output with a configured device reports 0 here but
	// still reports the shared AutoOffAt.
	AutoOffSeconds int
	// AutoOffAt is when the running auto-off timer of the device's power
	// output switches it off; zero when no timer is running. It is on the
	// controller's clock: clients in another process get the remaining time
	// (AutoOffRemaining) instead.
	AutoOffAt time.Time

	// SceneNextScheduleAt (scenes only) is the scene's next scheduled
	// attempt, in the controller's time zone; zero when there is none. It is
	// a forecast when AppState.ScheduleForecastOnly is set. An OnlyFromOff
	// entry is reported although it may then be skipped.
	SceneNextScheduleAt time.Time
	// SceneNextScheduleIndex (scenes only) is the state that attempt
	// selects; meaningful only when SceneNextScheduleAt is set.
	SceneNextScheduleIndex int
	// SceneSchedules (scenes only) are the schedule entries the running
	// config has for each state, indexed like SceneStateNames, in canonical
	// form; nil when the scene has none.
	SceneSchedules [][]ScheduleEntry
}

// ScheduleNextRemaining is the time until the scene's next scheduled
// attempt, at least 1ms while there is one (an attempt due now still
// counts), and 0 when there is none.
func (d DeviceState) ScheduleNextRemaining(now time.Time) time.Duration {
	if d.SceneNextScheduleAt.IsZero() {
		return 0
	}
	return max(d.SceneNextScheduleAt.Sub(now), time.Millisecond)
}

// ScheduleNextStateName is the label of the state of the next scheduled
// attempt (SceneStateLabel: its name, or "State <n>" for an unnamed state,
// so a next attempt always names its target), or "" when there is none.
func (d DeviceState) ScheduleNextStateName() string {
	if d.SceneNextScheduleAt.IsZero() || d.SceneNextScheduleIndex < 0 {
		return ""
	}
	return SceneStateLabel(d.SceneStateNames, d.SceneNextScheduleIndex)
}

// SceneStateLabel is how a scene state is shown: its name, or for a state
// without one (a hand-written config may leave Name empty) "State <n>" with
// n its 1-based position, as the control page numbers states.
func SceneStateLabel(names []string, index int) string {
	if index >= 0 && index < len(names) && names[index] != "" {
		return names[index]
	}
	return fmt.Sprintf("State %d", index+1)
}

// AutoOffRemaining is the time until the running auto-off timer switches the
// device off, at least 1ms while a timer is running (an expiry that is due
// or being retried still counts as running), and 0 when none is.
func (d DeviceState) AutoOffRemaining(now time.Time) time.Duration {
	if d.AutoOffAt.IsZero() {
		return 0
	}
	return max(d.AutoOffAt.Sub(now), time.Millisecond)
}

// ButtonControlRelation describes a button's control mapping
type ButtonControlRelation struct {
	EventType  string // "single_press", "double_press", etc.
	Action     string // "toggle", "on", "off", "brightness_up", etc.
	Level      int    // brightness step/target; unused for non-brightness verbs
	DeviceName string
}

// HomeKitState represents the HomeKit bridge status
type HomeKitState struct {
	Enabled     bool
	Pin         string
	Address     string
	DeviceCount int
}

// Summary provides counts for quick dashboard display
func (s *AppState) Summary() StateSummary {
	summary := StateSummary{}

	for _, d := range s.Drivers {
		summary.DriversTotal++
		if d.Ready {
			summary.DriversReady++
		}
	}

	for _, d := range s.Devices {
		switch d.Type {
		case DeviceTypeLight:
			summary.LightsCount++
		case DeviceTypeColorLight:
			summary.ColorLightsCount++
		case DeviceTypeDimmableLight:
			summary.DimmableLightsCount++
		case DeviceTypeOutlet:
			summary.OutletsCount++
		case DeviceTypeButton:
			summary.ButtonsCount++
		case DeviceTypeScene:
			summary.ScenesCount++
		}
	}

	summary.HomeKitEnabled = s.HomeKit.Enabled
	summary.HomeKitDevices = s.HomeKit.DeviceCount

	return summary
}

// StateSummary provides aggregated counts for dashboard
type StateSummary struct {
	DriversTotal        int
	DriversReady        int
	LightsCount         int
	ColorLightsCount    int
	DimmableLightsCount int
	OutletsCount        int
	ButtonsCount        int
	ScenesCount         int
	HomeKitEnabled      bool
	HomeKitDevices      int
}

// ControlResult represents the result of a device control operation
type ControlResult struct {
	DeviceName string
	Action     string // "toggle", "on", "off"
	NewState   bool
	Error      error
	// SceneIndex is set by a scene toggle: the state the scene actually
	// selected (authoritative). nil for every other action and device.
	SceneIndex *int
}
