package swkit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hubertat/swkit/app"
	"github.com/hubertat/swkit/drivers"
)

// SwKitConfigProvider implements app.ConfigProvider for SwKit
type SwKitConfigProvider struct {
	mu         sync.RWMutex
	sw         *SwKit
	configPath string
	reloadCh   chan struct{}
}

// NewConfigProvider creates a new config provider for the given SwKit instance
func NewConfigProvider(sw *SwKit, configPath string) *SwKitConfigProvider {
	return &SwKitConfigProvider{
		sw:         sw,
		configPath: configPath,
		reloadCh:   make(chan struct{}, 1),
	}
}

// ReloadCh returns a channel that receives a signal when a config reload is requested.
func (p *SwKitConfigProvider) ReloadCh() <-chan struct{} { return p.reloadCh }

// TriggerReload sends a non-blocking reload signal. Safe to call from any goroutine.
func (p *SwKitConfigProvider) TriggerReload() {
	select {
	case p.reloadCh <- struct{}{}:
	default:
	}
}

// Swap points the provider at a freshly-reloaded SwKit instance. Callers
// (main.go's performReload) must call this right after the state provider is
// reloaded, otherwise GetEditableConfig/SaveConfig keep reading/writing
// through the old (torn-down) SwKit, and a web-triggered save after a reload
// would silently revert any out-of-band config changes.
func (p *SwKitConfigProvider) Swap(sk *SwKit) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sw = sk
}

// GetEditableConfig returns the current editable config snapshot
func (p *SwKitConfigProvider) GetEditableConfig() app.EditableConfig {
	p.mu.RLock()
	defer p.mu.RUnlock()
	config := p.editableConfigLocked()

	// Collect output device names from all controllable device configs.
	// This is derived metadata for the frontend's device pickers, not part
	// of what SaveConfig persists - deliberately excluded from
	// editableConfigLocked/Revision (see their doc comments) so it does not
	// gate save conflicts.
	for _, l := range p.sw.Lights {
		config.OutputDeviceNames = append(config.OutputDeviceNames, l.Name)
	}
	for _, cl := range p.sw.ColorLights {
		config.OutputDeviceNames = append(config.OutputDeviceNames, cl.Name)
	}
	for _, dl := range p.sw.DimmableLights {
		config.OutputDeviceNames = append(config.OutputDeviceNames, dl.Name)
	}
	for _, o := range p.sw.Outlets {
		config.OutputDeviceNames = append(config.OutputDeviceNames, o.Name)
	}
	// Scenes are Controllable too, so they are valid control targets.
	for _, s := range p.sw.Scenes {
		config.OutputDeviceNames = append(config.OutputDeviceNames, s.Name)
	}

	return config
}

// editableConfigLocked builds the persisted portion of the editable config -
// the exact fields SaveConfig writes (Lights, DimmableLights, Outlets,
// Buttons, Scenes with their schedules, Location) - without the derived OutputDeviceNames metadata. It
// backs both GetEditableConfig (which adds OutputDeviceNames on top) and
// Revision/SaveConfigIfRevision (which must not consider OutputDeviceNames,
// since it includes ColorLights - not part of EditableConfig and not
// editable here - so e.g. renaming a color light must not invalidate an
// in-flight edit session's revision and cause a spurious 409 on save).
// Callers must hold p.mu (read or write).
func (p *SwKitConfigProvider) editableConfigLocked() app.EditableConfig {
	config := app.EditableConfig{}

	for _, l := range p.sw.Lights {
		config.Lights = append(config.Lights, app.LightEditConfig{
			Name:           l.Name,
			DigitalOutName: l.DigitalOutName,
			DisableHomekit: l.DisableHomekit,
			AutoOffSeconds: l.AutoOffSeconds,
		})
	}

	for _, dl := range p.sw.DimmableLights {
		config.DimmableLights = append(config.DimmableLights, app.DimmableLightEditConfig{
			Name:            dl.Name,
			DigitalOutName:  dl.DigitalOutName,
			AnalogOutName:   dl.AnalogOutName,
			DefaultSetpoint: dl.DefaultSetpoint,
			DisableHomekit:  dl.DisableHomekit,
			AutoOffSeconds:  dl.AutoOffSeconds,
		})
	}

	for _, o := range p.sw.Outlets {
		config.Outlets = append(config.Outlets, app.OutletEditConfig{
			Name:           o.Name,
			DigitalOutName: o.DigitalOutName,
			DisableHomekit: o.DisableHomekit,
			AutoOffSeconds: o.AutoOffSeconds,
		})
	}

	for _, b := range p.sw.Buttons {
		bc := app.ButtonEditConfig{
			Name:           b.Name,
			EventInputName: b.EventInputName,
			DisableHomekit: b.DisableHomekit,
		}
		for _, cd := range b.ControlDevices {
			bc.ControlDevices = append(bc.ControlDevices, parseControlDeviceToEdit(cd))
		}
		config.Buttons = append(config.Buttons, bc)
	}

	for _, s := range p.sw.Scenes {
		sc := app.SceneEditConfig{
			Name:                 s.Name,
			Devices:              slices.Clone(s.Devices),
			ToggleTimeoutSeconds: s.ToggleTimeoutSeconds,
			DisableHomekit:       s.DisableHomekit,
		}
		for _, st := range s.States {
			sc.States = append(sc.States, app.SceneStateEditConfig{
				Name:      st.Name,
				Actions:   append([]string(nil), st.Actions...),
				Schedules: app.CloneScheduleEntries(st.Schedules),
			})
		}
		config.Scenes = append(config.Scenes, sc)
	}

	config.Location = p.sw.Location.Clone()

	return config
}

// Revision returns a stable content hash of the persisted editable config
// (see editableConfigLocked): it changes exactly when Lights, DimmableLights,
// Outlets, Buttons, Scenes (schedules included) or Location change, and is
// stable across calls when the
// content is identical. It is not a security hash - sha256 is used purely
// for its collision resistance and speed, truncated for a shorter opaque
// token.
func (p *SwKitConfigProvider) Revision() string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return computeRevision(p.editableConfigLocked())
}

// computeRevision hashes the canonical JSON encoding of cfg. json.Marshal of
// a struct (no maps involved anywhere in app.EditableConfig) always emits
// fields in a fixed, struct-defined order, so this is deterministic/stable
// for identical content.
func computeRevision(cfg app.EditableConfig) string {
	data, err := json.Marshal(cfg)
	if err != nil {
		// EditableConfig is plain strings/ints/bools/slices/structs - it
		// cannot fail to marshal. Fall back defensively rather than panic.
		return "unknown"
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:16]
}

// SaveConfig persists the edited config, backing up the old file
func (p *SwKitConfigProvider) SaveConfig(config app.EditableConfig) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.saveConfigLocked(config)
}

// SaveConfigIfRevision persists config only if the provider's current
// revision (recomputed here, under the same write lock as the save itself -
// closing the check-then-act race a separate GetEditableConfig/Revision call
// followed by a later SaveConfig call would have) still equals
// expectedRevision. On mismatch it returns app.ErrConfigRevisionMismatch and
// leaves the stored/persisted config untouched.
func (p *SwKitConfigProvider) SaveConfigIfRevision(config app.EditableConfig, expectedRevision string) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if computeRevision(p.editableConfigLocked()) != expectedRevision {
		return app.ErrConfigRevisionMismatch
	}
	return p.saveConfigLocked(config)
}

// Test seams for the save (nil-safe defaults in production): the marshal
// of the new config, the in-place file write, and the clock that names the
// backup.
var (
	configMarshal   = marshalWithoutNilIndent
	configWriteFile = os.WriteFile
	backupNow       = time.Now
)

// saveConfigLocked does the actual persistence work shared by SaveConfig and
// SaveConfigIfRevision. Callers must hold p.mu for writing.
//
// Order (CHG-002 R2-F7): check the schedules and the Location, back up the
// current file, build the new config in a copy of the running one, marshal
// it, write it in place, and only then publish the new values in memory and
// trigger the reload. On any failure the in-memory config (and so the
// revision) is unchanged and no reload is triggered. The write is the same
// in-place os.WriteFile as before this change (not atomic, Q21): a write
// that fails part-way can leave a damaged file, whose previous content is in
// the backup written just before.
func (p *SwKitConfigProvider) saveConfigLocked(config app.EditableConfig) error {
	// Schedules are checked before anything is marshalled: an explicit
	// empty Days list is an error and must not be written, where omitempty
	// would turn it into "every day".
	if errs := app.ValidateSchedules(config.ScheduleScenes(), app.NormalizeLocation(config.Location)); len(errs) > 0 {
		return fmt.Errorf("invalid schedules: %w", errors.Join(errs...))
	}

	// Backup existing config file
	if err := p.backupConfig(); err != nil {
		return fmt.Errorf("backup failed: %w", err)
	}

	next := p.configFromEditLocked(config)

	// Marshal and write (drop nil values so they are not persisted as explicit null)
	data, err := configMarshal(next)
	if err != nil {
		return fmt.Errorf("marshal failed: %w", err)
	}

	if err := configWriteFile(p.configPath, data, 0644); err != nil {
		return fmt.Errorf("write failed: %w", err)
	}

	// Publish only after a successful write.
	p.sw.Lights = next.Lights
	p.sw.DimmableLights = next.DimmableLights
	p.sw.Outlets = next.Outlets
	p.sw.Buttons = next.Buttons
	p.sw.Scenes = next.Scenes
	p.sw.Location = next.Location

	p.TriggerReload()
	return nil
}

// swkitConfigFile is the configuration as written to the file: exactly the
// exported fields of SwKit, with the same names, types and JSON tags
// (TestSwKitConfigFileMirrorsSwKit keeps the two in step). A save builds
// one of these field by field instead of copying the live SwKit, whose
// unexported runtime fields (the ticker, drivers, the scheduler, ...) are
// written by other goroutines without p.mu; a struct copy would read them
// all. The marshal goes through a generic map, so the bytes do not depend
// on the field order here.
type swkitConfigFile struct {
	Name string

	Lights         []LightConfig
	ColorLights    []ColorLightConfig
	DimmableLights []DimmableLightConfig
	Outlets        []OutletConfig
	Buttons        []ButtonConfig
	Scenes         []SceneConfig

	Location *app.Location `json:",omitempty"`

	HkPin       string
	HkDirectory string
	HkAddress   string
	HkDebug     bool

	SshServer     *SshServerConfig     `json:",omitempty"`
	WebServer     *WebServerConfig     `json:",omitempty"`
	ControlServer *ControlServerConfig `json:",omitempty"`
	Agent         *AgentConfig         `json:",omitempty"`

	Mcp23017   *drivers.McpIO
	Gpio       *drivers.GpIO
	Grenton    *drivers.GrentonIO
	FakeDriver *drivers.MockIoDriver
	Shelly     *drivers.ShellyIO
	Wago       *drivers.WagoIO
}

// configFileOf copies the configuration fields of sw, and only those.
// Callers must hold p.mu (the editable fields are published under it).
func configFileOf(sw *SwKit) swkitConfigFile {
	return swkitConfigFile{
		Name:           sw.Name,
		Lights:         sw.Lights,
		ColorLights:    sw.ColorLights,
		DimmableLights: sw.DimmableLights,
		Outlets:        sw.Outlets,
		Buttons:        sw.Buttons,
		Scenes:         sw.Scenes,
		Location:       sw.Location,
		HkPin:          sw.HkPin,
		HkDirectory:    sw.HkDirectory,
		HkAddress:      sw.HkAddress,
		HkDebug:        sw.HkDebug,
		SshServer:      sw.SshServer,
		WebServer:      sw.WebServer,
		ControlServer:  sw.ControlServer,
		Agent:          sw.Agent,
		Mcp23017:       sw.Mcp23017,
		Gpio:           sw.Gpio,
		Grenton:        sw.Grenton,
		FakeDriver:     sw.FakeDriver,
		Shelly:         sw.Shelly,
		Wago:           sw.Wago,
	}
}

// configFromEditLocked returns the file configuration of the running SwKit
// with its editable fields replaced by config (deep copies, schedule
// entries normalised). It reads only configuration fields of p.sw, never
// its runtime state, and does not modify it. Callers must hold p.mu.
func (p *SwKitConfigProvider) configFromEditLocked(config app.EditableConfig) *swkitConfigFile {
	next := configFileOf(p.sw)

	next.Lights = make([]LightConfig, len(config.Lights))
	for i, l := range config.Lights {
		next.Lights[i] = LightConfig{
			Name:           l.Name,
			DigitalOutName: l.DigitalOutName,
			DisableHomekit: l.DisableHomekit,
			AutoOffSeconds: l.AutoOffSeconds,
		}
	}

	next.DimmableLights = make([]DimmableLightConfig, len(config.DimmableLights))
	for i, dl := range config.DimmableLights {
		next.DimmableLights[i] = DimmableLightConfig{
			Name:            dl.Name,
			DigitalOutName:  dl.DigitalOutName,
			AnalogOutName:   dl.AnalogOutName,
			DefaultSetpoint: dl.DefaultSetpoint,
			DisableHomekit:  dl.DisableHomekit,
			AutoOffSeconds:  dl.AutoOffSeconds,
		}
	}

	next.Outlets = make([]OutletConfig, len(config.Outlets))
	for i, o := range config.Outlets {
		next.Outlets[i] = OutletConfig{
			Name:           o.Name,
			DigitalOutName: o.DigitalOutName,
			DisableHomekit: o.DisableHomekit,
			AutoOffSeconds: o.AutoOffSeconds,
		}
	}

	next.Buttons = make([]ButtonConfig, len(config.Buttons))
	for i, b := range config.Buttons {
		bc := ButtonConfig{
			Name:           b.Name,
			EventInputName: normalizeButtonEventInputIoType(b.EventInputName),
			DisableHomekit: b.DisableHomekit,
		}
		for _, cd := range b.ControlDevices {
			bc.ControlDevices = append(bc.ControlDevices, cd.FormatControlDeviceString())
		}
		next.Buttons[i] = bc
	}

	next.Scenes = make([]SceneConfig, len(config.Scenes))
	for i, s := range config.Scenes {
		sc := SceneConfig{
			Name:                 s.Name,
			Devices:              slices.Clone(s.Devices),
			ToggleTimeoutSeconds: s.ToggleTimeoutSeconds,
			DisableHomekit:       s.DisableHomekit,
		}
		for _, st := range s.States {
			var schedules []app.ScheduleEntry
			for _, e := range st.Schedules {
				schedules = append(schedules, app.NormalizeScheduleEntry(e))
			}
			sc.States = append(sc.States, SceneStateConfig{
				Name:      st.Name,
				Actions:   append([]string(nil), st.Actions...),
				Schedules: schedules,
			})
		}
		next.Scenes[i] = sc
	}

	next.Location = app.NormalizeLocation(config.Location)
	return &next
}

// normalizeButtonEventInputIoType migrates button input type d_in -> push_event.
// Invalid or already-correct values are returned unchanged.
func normalizeButtonEventInputIoType(ioId string) string {
	driverName, ioType, ioName, err := drivers.ResolveIoIdString(ioId)
	if err != nil {
		return ioId
	}
	if ioType != drivers.IoTypeDigitalInput {
		return ioId
	}
	return drivers.GetIoIdString(driverName, drivers.IoTypePushEventEmitter, ioName)
}

// maxBackupSuffix bounds the "-N" suffixes tried for one second's backup.
const maxBackupSuffix = 1000

// backupConfig copies the current config file next to it, named by the
// second ("config.json.2006-01-02_15-04-05"). A backup is never overwritten
// (R10-F2): it is created exclusively, and when that name exists "-2", "-3",
// ... is appended until a free one is found. So a retry within the same
// second as a damaging write keeps the earlier, intact backup. A missing
// config file is not an error (nothing to back up).
func (p *SwKitConfigProvider) backupConfig() error {
	src, err := os.Open(p.configPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil // no file to backup
		}
		return err
	}
	defer src.Close()

	base := p.configPath + "." + backupNow().Format("2006-01-02_15-04-05")
	var dst *os.File
	for n := 1; dst == nil; n++ {
		if n > maxBackupSuffix {
			return fmt.Errorf("no free backup name for %s", base)
		}
		name := base
		if n > 1 {
			name = fmt.Sprintf("%s-%d", base, n)
		}
		dst, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
		if errors.Is(err, fs.ErrExist) {
			dst = nil
			continue
		}
		if err != nil {
			return err
		}
	}

	if _, err := io.Copy(dst, src); err != nil {
		dst.Close()
		return err
	}
	return dst.Close()
}

// parseControlDeviceToEdit parses a control device config string into
// ControlDeviceEdit. The grammar is "<event>:" followed by the Action grammar
// (see app.ParseAction).
func parseControlDeviceToEdit(s string) app.ControlDeviceEdit {
	parts := strings.Split(s, ":")
	cd := app.ControlDeviceEdit{}
	if len(parts) < 2 {
		return cd
	}
	cd.EventType = strings.ToLower(parts[0])

	remainder := parts[1:]
	if len(remainder) == 1 {
		// <event>:<device> -> default to toggle.
		cd.Action = "toggle"
		cd.DeviceName = remainder[0]
		return cd
	}

	act, err := app.ParseAction(strings.Join(remainder, ":"))
	if err != nil {
		// Best-effort fallback for a malformed string.
		cd.Action = remainder[0]
		cd.DeviceName = remainder[len(remainder)-1]
		return cd
	}
	cd.Action = act.Verb
	cd.Level = act.Level
	cd.DeviceName = act.Device
	return cd
}

// marshalWithoutNilIndent marshals v to pretty JSON after removing nil values.
func marshalWithoutNilIndent(v interface{}) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}

	var decoded interface{}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, err
	}

	cleaned, _ := pruneNilJSONValue(decoded)
	return json.MarshalIndent(cleaned, "", "  ")
}

// pruneNilJSONValue removes nil values from maps/slices recursively.
// It returns the cleaned value and a keep flag (false only when value is nil).
func pruneNilJSONValue(v interface{}) (interface{}, bool) {
	switch t := v.(type) {
	case nil:
		return nil, false
	case map[string]interface{}:
		out := make(map[string]interface{}, len(t))
		for k, child := range t {
			cleanedChild, keep := pruneNilJSONValue(child)
			if keep {
				out[k] = cleanedChild
			}
		}
		return out, true
	case []interface{}:
		out := make([]interface{}, 0, len(t))
		for _, child := range t {
			cleanedChild, keep := pruneNilJSONValue(child)
			if keep {
				out = append(out, cleanedChild)
			}
		}
		return out, true
	default:
		return v, true
	}
}
