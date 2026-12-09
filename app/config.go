package app

import (
	"errors"
	"slices"
)

// ErrConfigRevisionMismatch is returned by SaveConfigIfRevision when the
// caller's expectedRevision no longer matches the provider's current
// Revision(): something else (a concurrent editor session, or an
// out-of-band config reload) changed the config first. The caller must not
// treat this as a generic save failure - the correct recovery is to reload
// the config and let the user re-apply their edits, not retry the same
// write.
var ErrConfigRevisionMismatch = errors.New("config revision mismatch: config changed since it was loaded")

// ConfigProvider provides access to editable configuration
type ConfigProvider interface {
	// GetEditableConfig returns the current editable config snapshot
	GetEditableConfig() EditableConfig
	// Revision returns an opaque, stable identifier for the current
	// persisted editable config content (the same fields SaveConfig
	// writes). It changes if and only if that content changes, so a caller
	// can pair it with a GetEditableConfig snapshot and later detect,
	// via SaveConfigIfRevision, whether the config changed underneath it
	// (a lost-update / stale-save race).
	Revision() string
	// SaveConfig persists the edited config, backing up the old file
	SaveConfig(config EditableConfig) error
	// SaveConfigIfRevision persists config only if the provider's current
	// Revision() still equals expectedRevision, checking and saving
	// atomically with respect to other callers of this provider. It
	// returns ErrConfigRevisionMismatch, without modifying anything, if the
	// revision no longer matches.
	SaveConfigIfRevision(config EditableConfig, expectedRevision string) error
}

// EditableConfig represents the editable portion of the configuration
type EditableConfig struct {
	Lights         []LightEditConfig
	DimmableLights []DimmableLightEditConfig
	Outlets        []OutletEditConfig
	Buttons        []ButtonEditConfig
	Scenes         []SceneEditConfig
	// Location is the controller's site for sun-relative schedule times
	// (CHG-002); nil when not configured. Omitted when nil, so a config
	// without it encodes, and hashes for Revision, exactly as before.
	Location *Location `json:",omitempty"`
	// OutputDeviceNames provides available target device names for button control relations
	OutputDeviceNames []string
}

// Clone returns a deep copy of c: no slice in the result aliases c, so the
// copy can be normalized, validated or saved on another goroutine while the
// original keeps being edited.
func (c EditableConfig) Clone() EditableConfig {
	out := c
	out.Lights = slices.Clone(c.Lights)
	out.DimmableLights = slices.Clone(c.DimmableLights)
	out.Outlets = slices.Clone(c.Outlets)
	out.Buttons = slices.Clone(c.Buttons)
	for i := range out.Buttons {
		out.Buttons[i].ControlDevices = slices.Clone(out.Buttons[i].ControlDevices)
	}
	out.Scenes = slices.Clone(c.Scenes)
	for i := range out.Scenes {
		out.Scenes[i].Devices = slices.Clone(out.Scenes[i].Devices)
		out.Scenes[i].States = slices.Clone(out.Scenes[i].States)
		for j := range out.Scenes[i].States {
			out.Scenes[i].States[j].Actions = slices.Clone(out.Scenes[i].States[j].Actions)
			out.Scenes[i].States[j].Schedules = CloneScheduleEntries(out.Scenes[i].States[j].Schedules)
		}
	}
	out.Location = c.Location.Clone()
	out.OutputDeviceNames = slices.Clone(c.OutputDeviceNames)
	return out
}

// LightEditConfig represents an editable Light configuration
type LightEditConfig struct {
	Name           string
	DigitalOutName string
	DisableHomekit bool
	// AutoOffSeconds, when > 0, switches the device off this many seconds
	// after it was switched on (0 = never, max MaxAutoOffSeconds).
	AutoOffSeconds int `json:",omitzero"`
}

// OutletEditConfig represents an editable Outlet configuration
type OutletEditConfig struct {
	Name           string
	DigitalOutName string
	DisableHomekit bool
	// AutoOffSeconds, when > 0, switches the device off this many seconds
	// after it was switched on (0 = never, max MaxAutoOffSeconds).
	AutoOffSeconds int `json:",omitzero"`
}

// DimmableLightEditConfig represents an editable DimmableLight configuration
type DimmableLightEditConfig struct {
	Name string
	// DigitalOutName is optional; when empty the analog output also switches
	// the light on/off (0 = off).
	DigitalOutName string
	// AnalogOutName is required.
	AnalogOutName string
	// DefaultSetpoint is a brightness (0-100, HomeKit %); 0 = unset. With a
	// DigitalOutName it is written on startup; without one it is the level
	// used when switching on with no earlier level to restore.
	DefaultSetpoint int
	DisableHomekit  bool
	// AutoOffSeconds, when > 0, switches the device off this many seconds
	// after it was switched on (0 = never, max MaxAutoOffSeconds).
	AutoOffSeconds int `json:",omitzero"`
}

// ButtonEditConfig represents an editable Button configuration
type ButtonEditConfig struct {
	Name           string
	EventInputName string
	ControlDevices []ControlDeviceEdit
	DisableHomekit bool
}

// SceneEditConfig represents an editable Scene configuration. Scene actions use
// the scene grammar (on|off|toggle:<device>, brightness:<pct>:<device>) and are
// kept as raw strings here, since that grammar differs from the button control
// grammar.
type SceneEditConfig struct {
	Name string
	// Devices is the scene's device list: required, non-empty, and every
	// step must target a listed device (see ValidateSceneConfig).
	Devices []string
	// ToggleTimeoutSeconds, when > 0, makes a Toggle return to state 0 once
	// the scene has stayed in another state this long (0 = disabled,
	// max MaxSceneToggleTimeoutSeconds).
	ToggleTimeoutSeconds int `json:",omitzero"`
	States               []SceneStateEditConfig
	// DisableHomekit is reserved; scenes have no HomeKit representation yet.
	// It is carried through here purely so a config save does not silently
	// erase the value already set in config.json (mirrors SceneConfig).
	DisableHomekit bool
}

// SceneStateEditConfig represents one state of a scene.
type SceneStateEditConfig struct {
	Name    string
	Actions []string
	// Schedules are the times the scene switches to this state on its own
	// (see ScheduleEntry). Omitted when empty.
	Schedules []ScheduleEntry `json:",omitempty"`
}

// ScheduleScenes returns the schedule-relevant view of the config's scenes,
// for ValidateSchedules.
func (c EditableConfig) ScheduleScenes() []ScheduleScene {
	out := make([]ScheduleScene, 0, len(c.Scenes))
	for _, s := range c.Scenes {
		sc := ScheduleScene{Name: s.Name}
		for _, st := range s.States {
			sc.States = append(sc.States, ScheduleState{Name: st.Name, Schedules: st.Schedules})
		}
		out = append(out, sc)
	}
	return out
}

// ControlDeviceEdit represents a parsed control device mapping
type ControlDeviceEdit struct {
	EventType  string // "single_press", "double_press", "triple_press", "long_press"
	Action     string // action verb, see AllActionVerbs()
	Level      int    // brightness level/step; only used by brightness-family verbs
	DeviceName string // name of target output device
}

// FormatControlDeviceString converts a ControlDeviceEdit to the config string
// format: event: followed by the Action grammar (event:verb:[level:]device).
func (c ControlDeviceEdit) FormatControlDeviceString() string {
	if c.Action == "" || c.Action == "toggle" {
		return c.EventType + ":" + c.DeviceName
	}
	act := Action{Verb: c.Action, Level: c.Level, Device: c.DeviceName}
	return c.EventType + ":" + act.String()
}

// AllEventTypes returns all available push event type strings
func AllEventTypes() []string {
	return []string{"single_press", "double_press", "triple_press", "long_press"}
}
