package swkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/log"

	dnslog "github.com/brutella/dnssd/log"
	"github.com/brutella/hap"
	"github.com/brutella/hap/accessory"
	hklog "github.com/brutella/hap/log"

	"github.com/hubertat/swkit/app"
	"github.com/hubertat/swkit/drivers"
	"github.com/hubertat/swkit/mqtt"
)

const defaultHomeKitDirectory = "./homekit"
const homeKitBridgeName = "swkit"
const homeKitBridgeAuthor = "github.com/hubertat"

type SwKit struct {
	Name string

	Lights         []LightConfig
	ColorLights    []ColorLightConfig
	DimmableLights []DimmableLightConfig
	Outlets        []OutletConfig
	Buttons        []ButtonConfig
	Scenes         []SceneConfig

	// Location is the controller's site, needed by sun-relative scene
	// schedules (CHG-002). Omitted from the file when nil.
	Location *app.Location `json:",omitempty"`

	lights         []*Light
	colorLights    []*ColorLight
	dimmableLights []*DimmableLight
	outlets        []*Outlet
	buttons        []*Button
	scenes         []*Scene
	// Switches      []*Switch
	// MotionSensors []*MotionSensor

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

	ioDrivers map[string]drivers.IoDriver
	// extraDrivers are set up alongside the configured ones (tests inject
	// fake drivers through it; it is never set from config).
	extraDrivers []drivers.IoDriver
	mqttClient   *mqtt.MqttClient
	ticker       *time.Ticker
	timed        *timedController
	logger       *log.Logger

	// autoOff is built by Setup. autoOffEnabled is set by EnableAutoOff
	// before Setup: only the daemon enables auto-off (Q12).
	autoOff        *autoOffController
	autoOffEnabled bool
	// clockHooks, when set (tests only), replaces the clock and timers of
	// the controllers and lights Setup builds.
	clockHooks *swkitClockHooks
	// testHookSetupReturn, when set (tests only), runs at the very end of a
	// successful Setup, after the buttons subscribed and observation started.
	testHookSetupReturn func()

	// scheduler runs this generation's scene schedules (CHG-002). Setup
	// builds it, with immutable rules and location, in every program;
	// only a SwKit on which EnableScheduler was called before Setup (the
	// daemon, Q16) starts it. schedulerInherited is the previous
	// generation's clock state, installed at construction.
	scheduler          *sceneScheduler
	schedulerEnabled   bool
	schedulerInherited *scheduleClockState
}

// ScheduleHandover is the scene scheduler's clock state (its high-water mark
// and whether it was waiting for a plausible clock), handed from a stopped
// generation to the next one on reload. The zero value means "no previous
// generation" (process start).
type ScheduleHandover struct {
	state scheduleClockState
	ok    bool
}

// EnableScheduler makes this SwKit's scene scheduler startable and gives it
// the clock state of the previous generation (the zero ScheduleHandover at
// process start). Call it before Setup. Only the daemon calls it, on every
// config it sets up (start and reload); the standalone TUI does not, so two
// programs never fire the same schedule (Q16): there the schedules are shown
// as forecasts.
func (sw *SwKit) EnableScheduler(inherited ScheduleHandover) {
	sw.schedulerEnabled = true
	sw.schedulerInherited = nil
	if inherited.ok {
		st := inherited.state
		sw.schedulerInherited = &st
	}
}

// StartScheduler starts the scene scheduler built by Setup: it becomes
// running once its first clock sample is recorded (before this returns).
// Cancelling ctx stops it as StopScheduler does. It does nothing unless
// EnableScheduler was called before Setup.
func (sw *SwKit) StartScheduler(ctx context.Context) {
	if !sw.schedulerEnabled || sw.scheduler == nil {
		return
	}
	sw.scheduler.Start(ctx)
}

// StopScheduler stops the scene scheduler synchronously (nothing is selected
// after it returns, and every occurrence not yet selected is logged as
// dropped) and returns its clock state for the next generation. It is
// idempotent. Reload and every shutdown path call it first, before
// cancelling the services. A SwKit whose Setup did not build a scheduler
// hands on the state it inherited.
func (sw *SwKit) StopScheduler() ScheduleHandover {
	if sw.scheduler == nil {
		if sw.schedulerInherited != nil {
			return ScheduleHandover{state: *sw.schedulerInherited, ok: true}
		}
		return ScheduleHandover{}
	}
	return ScheduleHandover{state: sw.scheduler.Stop(), ok: true}
}

// SchedulerDone is closed once the scheduler has stopped (StopScheduler, or
// cancellation of StartScheduler's context), its loop goroutine has exited,
// and every log line decided up to the stop (drops of queued or taken
// occurrences, outcomes decided before a FIFO wait) has been written: cancel
// plus waiting for it is the same audit barrier as StopScheduler. Nothing in
// it waits for device I/O. It is closed already when there is no scheduler.
func (sw *SwKit) SchedulerDone() <-chan struct{} {
	if sw.scheduler == nil {
		done := make(chan struct{})
		close(done)
		return done
	}
	return sw.scheduler.Done()
}

// SchedulerStatus is the scheduler-wide status shown in the UIs: "" when
// there are no schedules or all is normal; ScheduleStatusNotInThisProgram
// in a program that does not run schedules; otherwise the running
// scheduler's status (ScheduleStatusNotRunning, …WaitingForClock,
// …ClockWentBack or "").
func (sw *SwKit) SchedulerStatus() string {
	s := sw.scheduler
	if s == nil || len(s.rules) == 0 {
		return ""
	}
	if !sw.schedulerEnabled {
		return ScheduleStatusNotInThisProgram
	}
	return s.Status()
}

// swkitClockHooks is a test clock for the auto-off and timed controllers.
type swkitClockHooks struct {
	now       func() time.Time
	afterFunc func(d time.Duration, f func()) (cancel func())
}

// EnableAutoOff makes the next Setup run auto-off timers. The daemon calls it
// on every config it sets up (start and reload); the standalone TUI does not,
// so two processes never enforce timers on the same hardware (Q12). Without
// it, configured periods are held for display only and devices behave as
// they would without auto-off.
func (sw *SwKit) EnableAutoOff() {
	sw.autoOffEnabled = true
}

// AutoOffDeadline reports the running auto-off deadline of the first
// switchable device named name (the deadline of its power output), if any.
func (sw *SwKit) AutoOffDeadline(name string) (time.Time, bool) {
	var members []autoOffMember
	for _, d := range sw.lights {
		members = append(members, d)
	}
	for _, d := range sw.colorLights {
		members = append(members, d)
	}
	for _, d := range sw.dimmableLights {
		members = append(members, d)
	}
	for _, d := range sw.outlets {
		members = append(members, d)
	}
	for _, m := range members {
		if m.Name() == name {
			return sw.autoOff.deadlineOf(m)
		}
	}
	return time.Time{}, false
}

// SshServerConfig configures the SSH TUI server
type SshServerConfig struct {
	Enabled            bool
	Port               int    // default 2222
	HostKeyPath        string // default ".ssh/swkit_host_key"
	BindAddress        string // default "" (all interfaces)
	AuthorizedKeysPath string // default ".ssh/authorized_keys"
	MaxSessions        int    // default 8
	// IdleTimeoutSeconds bounds real user inactivity in the TUI: the model
	// tracks the time of the last key press it receives and quits the
	// session once this many seconds pass without one. (Mouse input is
	// tracked too, but the TUI does not enable mouse reporting, so in
	// practice keystrokes are what keep a session alive.) Because the TUI
	// repaints roughly once a second on its own (state polling ticks the
	// "ago" timestamps shown in the UI even with no one at the keyboard),
	// this cannot be enforced by watching raw connection traffic — a
	// wish.WithIdleTimeout deadline is refreshed by those writes and would
	// never fire. Default 900.
	IdleTimeoutSeconds int
	// MaxTimeoutSeconds is the only hard, unconditional bound on a session's
	// total lifetime: once set, the connection is torn down after this many
	// seconds regardless of activity, idle or not. Default 0 (disabled).
	MaxTimeoutSeconds int
}

// WebServerConfig configures the diagnostic web UI server
type WebServerConfig struct {
	Enabled bool
	Port    int // default 8080
}

// ControlServerConfig configures the device control web UI server
type ControlServerConfig struct {
	Enabled  bool
	Port     int    // 0 = share with WebServer port
	Endpoint string // default "/control"
	// Advertise announces the control API over mDNS/DNS-SD as a
	// "_swkit._tcp" service, so LAN clients (e.g. the Presto panel in
	// presto/) can find it without a configured address. Off by default.
	Advertise bool
}

// AgentConfig configures the AI chat agent
type AgentConfig struct {
	Model        string // default: claude-sonnet-4-5-20250514
	SystemPrompt string // optional custom system prompt
}

type Device interface {
	Sync(bool) error
	Name() string
}

type HkThing interface {
	InitHk() *accessory.A
	GetUniqueId() uint64
	Sync(bool) error
}

type Controllable interface {
	SetValue(value bool)
	Toggle()
	Name() string
}

// Dimmable is an optional capability for Controllable devices that support
// brightness control. Call sites discover it via type assertion.
type Dimmable interface {
	// SetBrightness sets brightness as a HomeKit percentage (0-100).
	SetBrightness(pct int)
	// GetBrightness reports the current brightness as a HomeKit percentage
	// (0-100). Used by relative brightness actions (brightness_up/down).
	GetBrightness() (int, error)
}

// Stateful is an optional capability for Controllable devices that can report
// their current on/off state. Used by the timed controller to restore the
// prior state after a temporary override.
type Stateful interface {
	GetState() (bool, error)
}

func (sw *SwKit) getHkThings() (things []HkThing) {
	for _, th := range sw.lights {
		things = append(things, th)
	}

	for _, th := range sw.colorLights {
		things = append(things, th)
	}

	for _, th := range sw.dimmableLights {
		things = append(things, th)
	}

	for _, th := range sw.outlets {
		things = append(things, th)
	}

	for _, th := range sw.buttons {
		things = append(things, th)
	}

	// for _, th := range sw.Buttons {
	// 	things = append(things, th)
	// }
	// for _, th := range sw.Switches {
	// 	things = append(things, th)
	// }
	// for _, th := range sw.MotionSensors {
	// 	things = append(things, th)
	// }

	return
}

func (sw *SwKit) getDevices() (devices []Device) {
	for _, li := range sw.lights {
		devices = append(devices, li)
	}

	for _, cl := range sw.colorLights {
		devices = append(devices, cl)
	}

	for _, dl := range sw.dimmableLights {
		devices = append(devices, dl)
	}

	for _, d := range sw.outlets {
		devices = append(devices, d)
	}

	for _, d := range sw.buttons {
		devices = append(devices, d)
	}

	return
}

func (sw *SwKit) getAllIoIds() []string {
	allIds := []string{}

	for _, liConf := range sw.Lights {
		allIds = append(allIds, liConf.DigitalOutName)
	}

	for _, clConf := range sw.ColorLights {
		allIds = append(allIds, clConf.DigitalOutName)
		allIds = append(allIds, clConf.RgbwOutName)
	}

	for _, dlConf := range sw.DimmableLights {
		// DigitalOutName is optional for dimmable lights.
		if dlConf.DigitalOutName != "" {
			allIds = append(allIds, dlConf.DigitalOutName)
		}
		allIds = append(allIds, dlConf.AnalogOutName)
	}

	for _, d := range sw.Outlets {
		allIds = append(allIds, d.DigitalOutName)
	}

	for _, b := range sw.Buttons {
		allIds = append(allIds, b.EventInputName)
	}

	return allIds
}

// getControllableDevices returns a slice of all controllable devices.
func (sw *SwKit) getControllableDevices() []Controllable {
	devices := []Controllable{}

	for _, li := range sw.lights {
		devices = append(devices, li)
	}

	for _, cl := range sw.colorLights {
		devices = append(devices, cl)
	}

	for _, dl := range sw.dimmableLights {
		devices = append(devices, dl)
	}

	for _, d := range sw.outlets {
		devices = append(devices, d)
	}

	// Scenes are Controllable too, so buttons (and other scenes) can drive
	// them. Listed last, after the physical devices they may reference.
	for _, sc := range sw.scenes {
		devices = append(devices, sc)
	}

	return devices
}

// resolveControllable looks up a controllable device or scene by name. Devices
// are matched before scenes; only scenes already built are visible, so a scene
// can reference earlier-defined scenes but not later ones (which also prevents
// reference cycles).
func (sw *SwKit) resolveControllable(name string) (Controllable, bool) {
	for _, dev := range sw.getControllableDevices() {
		if dev.Name() == name {
			return dev, true
		}
	}
	return nil, false
}

func (sw *SwKit) Setup(ctx context.Context, logger *log.Logger) (err error) {
	if err := sw.Preflight(); err != nil {
		return errors.Join(err, errors.New("invalid config"))
	}
	sw.logger = logger
	sw.timed = newTimedController(logger)
	// The auto-off controller exists before any device, so every device
	// command is routed from the moment the device is built. A Setup that
	// fails closes it (second guard after the deferred button subscription,
	// R9-F1): nothing it admitted can arm a timer on a failed candidate.
	sw.autoOff = newAutoOffController(logger, sw.autoOffEnabled)
	if h := sw.clockHooks; h != nil {
		sw.autoOff.now, sw.autoOff.afterFunc = h.now, h.afterFunc
		sw.timed.afterFunc = h.afterFunc
	}
	sw.timed.autoOff = sw.autoOff
	defer func() {
		if err != nil {
			sw.autoOff.Close()
		}
	}()
	var aoSpecs []autoOffMemberSpec
	aoSpec := func(m autoOffMember, seconds int, power fmt.Stringer, drv drivers.IoDriver) autoOffMemberSpec {
		return autoOffMemberSpec{
			Member:      m,
			Period:      time.Duration(seconds) * time.Second,
			PowerOutput: power.String(),
			Driver:      drv.String(),
			TrustWindow: autoOffTrustWindowFor(drv),
		}
	}
	sw.ioDrivers = make(map[string]drivers.IoDriver)
	ioSlice := map[string][]string{}

	if sw.Gpio != nil {
		sw.ioDrivers[sw.Gpio.String()] = sw.Gpio
	}

	if sw.Mcp23017 != nil {
		sw.ioDrivers[sw.Mcp23017.String()] = sw.Mcp23017
	}

	if sw.Grenton != nil {
		sw.ioDrivers[sw.Grenton.String()] = sw.Grenton
	}

	if sw.FakeDriver != nil {
		sw.ioDrivers[sw.FakeDriver.String()] = sw.FakeDriver
	}

	if sw.Shelly != nil {
		sw.ioDrivers[sw.Shelly.String()] = sw.Shelly
	}

	if sw.Wago != nil {
		sw.ioDrivers[sw.Wago.String()] = sw.Wago
	}

	for _, d := range sw.extraDrivers {
		sw.ioDrivers[d.String()] = d
	}

	for _, driver := range sw.ioDrivers {
		ioSlice[driver.String()] = []string{}
	}

	for _, ioId := range sw.getAllIoIds() {
		driverId, _, _, e := drivers.ResolveIoIdString(ioId)
		if e != nil {
			return errors.Join(e, fmt.Errorf("got invalid io id: %s", ioId))
		}
		ios, driverPresent := ioSlice[driverId]
		if !driverPresent {
			return fmt.Errorf("failed during swkit Setup: found io id: %s, but driver (%s) is not present/configured", driverId, ioId)
		}
		ioSlice[driverId] = append(ios, ioId)
	}

	for _, driver := range sw.ioDrivers {
		ioSlice, present := ioSlice[driver.String()]
		logger.Debug("looking for driver", "driver", driver.String(), "present", present)
		if !present {
			return fmt.Errorf("failed during swkit Setup: io slice for driver (%s) is not present", driver.String())
		}
		err := driver.Setup(ctx, ioSlice)
		logger.Debug("setup the driver", "driver", driver.String(), "err", err)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to setup %s driver", driver.String()))
		}
	}

	// Dimmable light outputs are resolved in a first pass that constructs
	// nothing (so writes nothing), and mixed-role analog outputs (Q11) are
	// classified by the resolved output's identity (String()), not by the
	// config spelling: a driver can resolve different spellings to one
	// output (Wago: "1" and "01", or a global index and module:index).
	// They are warned about here, before any device is constructed, and with
	// auto-off enabled the brightness-role device does not write its
	// DefaultSetpoint at startup (on a Shelly output the level then also
	// switches the load on).
	dimOuts, err := sw.resolveDimmableOutputs()
	if err != nil {
		return err
	}
	mixedRole := mixedRoleAnalogOutputs(sw.DimmableLights, dimOuts)
	for i, powerNames := range mixedRole {
		dl := sw.DimmableLights[i]
		msg := fmt.Sprintf("auto-off: analog output %s is brightness for %s and power for %s; not supported with auto-off, brightness writes through %s are seen only by reading",
			dimOuts[i].aOut.String(), dl.Name, strings.Join(powerNames, ", "), dl.Name)
		if sw.autoOffEnabled && dl.DefaultSetpoint > 0 {
			msg += "; its DefaultSetpoint is not written at startup"
		}
		logger.Warn(msg)
	}

	for _, light := range sw.Lights {
		ioName, driver, err := sw.getDriverAndNameForIo(light.DigitalOutName, drivers.IoTypeDigitalOutput)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get driver and name for io %s", light.DigitalOutName))
		}

		dOut, err := driver.GetDigitalOutput(ioName)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get digital output for light %s", light.Name))
		}

		li := NewLight(light, dOut, logger)
		li.autoOff = sw.autoOff
		sw.lights = append(sw.lights, li)
		aoSpecs = append(aoSpecs, aoSpec(li, light.AutoOffSeconds, dOut, driver))
	}

	for _, outlet := range sw.Outlets {
		ioName, driver, err := sw.getDriverAndNameForIo(outlet.DigitalOutName, drivers.IoTypeDigitalOutput)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get driver and name for io %s", outlet.DigitalOutName))
		}

		dOut, err := driver.GetDigitalOutput(ioName)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get digital output for outlet %s", outlet.Name))
		}

		ou := NewOutlet(outlet, dOut, logger)
		ou.autoOff = sw.autoOff
		sw.outlets = append(sw.outlets, ou)
		aoSpecs = append(aoSpecs, aoSpec(ou, outlet.AutoOffSeconds, dOut, driver))
	}

	for _, coloLight := range sw.ColorLights {
		ioName, driver, err := sw.getDriverAndNameForIo(coloLight.DigitalOutName, drivers.IoTypeDigitalOutput)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get driver and name for io %s", coloLight.DigitalOutName))
		}

		dOut, err := driver.GetDigitalOutput(ioName)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get digital output for color light %s", coloLight.Name))
		}
		powerDriver := driver

		ioName, driver, err = sw.getDriverAndNameForIo(coloLight.RgbwOutName, drivers.IoTypeRgbwOutput)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get driver and name for io %s", coloLight.RgbwOutName))
		}

		rgbw, err := driver.GetRgbwOutput(ioName)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get rgbw for color light %s", coloLight.Name))
		}

		cl := NewColorLight(coloLight, dOut, rgbw, logger)
		cl.autoOff = sw.autoOff
		sw.colorLights = append(sw.colorLights, cl)
		aoSpecs = append(aoSpecs, aoSpec(cl, coloLight.AutoOffSeconds, dOut, powerDriver))
	}

	for dimIndex, dimLight := range sw.DimmableLights {
		// The digital output is optional: without one the analog output
		// also switches the light on/off (see DimmableLight).
		res := dimOuts[dimIndex]
		dOut, dDriver, aOut, driver := res.dOut, res.dDriver, res.aOut, res.aDriver

		_, mixed := mixedRole[dimIndex]
		dl := newDimmableLight(dimLight, dOut, aOut, logger, mixed && sw.autoOffEnabled)
		dl.autoOff = sw.autoOff
		if h := sw.clockHooks; h != nil {
			dl.now = h.now
		}
		sw.dimmableLights = append(sw.dimmableLights, dl)
		if dOut != nil {
			s := aoSpec(dl, dimLight.AutoOffSeconds, dOut, dDriver)
			s.LevelOutput = aOut.String()
			s.MixedRoleWarned = mixed
			aoSpecs = append(aoSpecs, s)
		} else {
			s := aoSpec(dl, dimLight.AutoOffSeconds, aOut, driver)
			s.AnalogOnly = true
			if pa, ok := aOut.(drivers.PowerChannelAliased); ok {
				s.PowerAlias = pa.PowerChannelAlias()
			}
			aoSpecs = append(aoSpecs, s)
		}
	}

	// One auto-off entry per managed power output, before scenes and buttons
	// can reach any device (Q11 warnings: shared outputs, mixed roles).
	for _, w := range sw.autoOff.setEntries(aoSpecs) {
		logger.Warn(w)
	}

	// Scenes are built after all physical devices exist, since they reference
	// devices (and earlier scenes) by name. They appear in
	// getControllableDevices(), so the button loop below can target them.
	for _, sceneConf := range sw.Scenes {
		scene, err := NewScene(sceneConf, sw.resolveControllable, logger)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to setup scene %s", sceneConf.Name))
		}
		sw.scenes = append(sw.scenes, scene)
	}

	// The scheduler's immutable rules and location (CHG-002), built from
	// the config Preflight validated. It is started only by the daemon
	// (StartScheduler after EnableScheduler).
	if err := sw.buildScheduler(logger); err != nil {
		return err
	}

	for _, button := range sw.Buttons {
		ioName, driver, err := sw.getDriverAndNameForIo(button.EventInputName, drivers.IoTypePushEventEmitter)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get driver and name for io %s", button.EventInputName))
		}

		eventEmitter, err := driver.GetPushEventEmitter(ioName)
		if err != nil {
			return errors.Join(err, fmt.Errorf("failed to get push event emitter for button %s", button.Name))
		}

		ctrlDevs := []ControlDevice{}

		for _, ctrlDevId := range button.ControlDevices {
			e, act, err := ParseControlDeviceString(ctrlDevId)
			if err != nil {
				return errors.Join(err, fmt.Errorf("failed to parse control device string for button %s", button.Name))
			}

			ctrlDevFound := false
			for _, ctrlDev := range sw.getControllableDevices() {
				if ctrlDev.Name() == act.Device {
					ctrlDevs = append(ctrlDevs, ControlDevice{
						dev:   ctrlDev,
						e:     e,
						verb:  act.Verb,
						level: act.Level,
					})
					ctrlDevFound = true
					break
				}
			}
			if !ctrlDevFound {
				return fmt.Errorf("control device (%s) not found", act.Device)
			}
		}

		sw.buttons = append(sw.buttons, newButton(button, eventEmitter, ctrlDevs, logger))
	}

	// Buttons subscribe to their inputs only now, after the last step that
	// can fail: a Setup that returns an error has issued no button command.
	// Nothing fallible may be added below this point.
	for _, b := range sw.buttons {
		if err := b.start(); err != nil {
			logger.Warn("button could not subscribe to its input", "button", b.Name(), "err", err)
		}
	}

	// Observation starts last, bound to the Setup context (enabled only).
	sw.autoOff.Start(ctx)

	if hook := sw.testHookSetupReturn; hook != nil {
		hook()
	}
	return nil
}

// dimmableOutputs are a dimmable light's resolved outputs (dOut and dDriver
// nil without a digital output).
type dimmableOutputs struct {
	dOut    drivers.DigitalOutput
	dDriver drivers.IoDriver
	aOut    drivers.AnalogOutput
	aDriver drivers.IoDriver
}

// resolveDimmableOutputs resolves every dimmable light's outputs from the
// set-up drivers, in DimmableLights order, without constructing a device.
func (sw *SwKit) resolveDimmableOutputs() ([]dimmableOutputs, error) {
	out := make([]dimmableOutputs, 0, len(sw.DimmableLights))
	for _, dimLight := range sw.DimmableLights {
		var res dimmableOutputs
		if dimLight.DigitalOutName != "" {
			ioName, driver, err := sw.getDriverAndNameForIo(dimLight.DigitalOutName, drivers.IoTypeDigitalOutput)
			if err != nil {
				return nil, errors.Join(err, fmt.Errorf("failed to get driver and name for io %s", dimLight.DigitalOutName))
			}
			res.dDriver = driver
			res.dOut, err = driver.GetDigitalOutput(ioName)
			if err != nil {
				return nil, errors.Join(err, fmt.Errorf("failed to get digital output for dimmable light %s", dimLight.Name))
			}
		}
		ioName, driver, err := sw.getDriverAndNameForIo(dimLight.AnalogOutName, drivers.IoTypeAnalogOutput)
		if err != nil {
			return nil, errors.Join(err, fmt.Errorf("failed to get driver and name for io %s", dimLight.AnalogOutName))
		}
		res.aDriver = driver
		res.aOut, err = driver.GetAnalogOutput(ioName)
		if err != nil {
			return nil, errors.Join(err, fmt.Errorf("failed to get analog output for dimmable light %s", dimLight.Name))
		}
		out = append(out, res)
	}
	return out, nil
}

// buildScheduler turns the validated schedule entries into immutable rules
// bound to the scenes just built and creates this generation's scheduler,
// with a copy of the Location and the clock state inherited through
// EnableScheduler. Nothing reads the mutable config fields afterwards.
func (sw *SwKit) buildScheduler(logger *log.Logger) error {
	var rules []sceneScheduleRule
	for i, sc := range sw.Scenes {
		for j, st := range sc.States {
			for k, e := range st.Schedules {
				r, err := app.ParseScheduleEntry(e)
				if err != nil {
					return fmt.Errorf("%s: %w", app.ScheduleEntryLabel(sc.Name, st.Name, k, e.At), err)
				}
				rules = append(rules, newSceneScheduleRule(sw.scenes[i], j, k, r))
			}
		}
	}
	sw.scheduler = newSceneScheduler(rules, nil, sw.Location.Clone(), logger, sw.schedulerInherited)
	if h := sw.clockHooks; h != nil {
		sw.scheduler.now, sw.scheduler.afterFunc = h.now, h.afterFunc
	}
	return nil
}

// mixedRoleAnalogOutputs finds every dimmable light with a digital power
// output whose analog (brightness) output is the power output of an
// analog-only dimmable light with a period (Q11), comparing the resolved
// outputs' String(), the identity auto-off groups outputs by. It maps the
// brightness-role light's index in configs to the names of those
// analog-only lights. outs are configs' resolved outputs, in order.
func mixedRoleAnalogOutputs(configs []DimmableLightConfig, outs []dimmableOutputs) map[int][]string {
	out := map[int][]string{}
	for i, b := range configs {
		if b.DigitalOutName == "" {
			continue
		}
		for j, p := range configs {
			if p.DigitalOutName == "" && p.AutoOffSeconds > 0 && outs[j].aOut.String() == outs[i].aOut.String() {
				out[i] = append(out[i], p.Name)
			}
		}
	}
	return out
}

func (sw *SwKit) getDriverAndNameForIo(ioIdString string, expectedType drivers.IoType) (string, drivers.IoDriver, error) {
	driverName, outType, ioName, err := drivers.ResolveIoIdString(ioIdString)
	if err != nil {
		return "", nil, errors.Join(errors.New("failed to resolve io id string: "+ioIdString), err)
	}

	if outType != expectedType {
		return "", nil, fmt.Errorf("invalid io type for digital output: %s, wanted: %s, got: %s", ioIdString, expectedType.String(), outType.String())
	}

	driver, driverPresent := sw.ioDrivers[driverName]
	if !driverPresent {
		return "", nil, fmt.Errorf("driver not found in ioDrivers slice for id: %s", driverName)
	}

	return ioName, driver, nil
}

func (sw *SwKit) StartTicker(ctx context.Context, interval time.Duration, forceEachCount int) {
	counter := 0
	sw.ticker = time.NewTicker(interval)
	defer sw.ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			sw.logger.Info("ticker stopped")
			return
		case <-sw.ticker.C:
			force := counter%forceEachCount == 0
			for _, io := range sw.getDevices() {
				err := io.Sync(force)
				if err != nil {
					sw.logger.Error("received error(s) from syncing io", "err", err)
				}
			}
			counter++
		}
	}
}

// SetDeviceValueFor sets a controllable device to state for the given duration,
// then reverts to its prior state. See timedController.SetValueFor: for a
// device managed by auto-off it fails, writing nothing, when the prior state
// is unknown, and it returns a refused or rejected write.
func (sw *SwKit) SetDeviceValueFor(dev Controllable, state bool, d time.Duration) error {
	return sw.timed.SetValueFor(dev, state, d)
}

// Close stops the scene scheduler (normally already stopped by
// StopScheduler; idempotent), auto-off (bounded wait for driver calls in
// flight, Q13), timed control and scenes, then closes the drivers.
func (sw *SwKit) Close() (err error) {
	if sw.scheduler != nil {
		sw.scheduler.Stop()
	}
	sw.autoOff.Close()
	if sw.timed != nil {
		sw.timed.Close()
	}
	for _, scene := range sw.scenes {
		scene.Close()
	}

	for _, driver := range sw.ioDrivers {
		if driver != nil {
			closeErr := driver.Close()
			if closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}
	}

	return
}

func (sw *SwKit) PrintIoStatus(writer io.Writer) {
	// Define styles
	headerStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("86")).
		MarginBottom(1)

	boxStyle := lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("240")).
		Padding(0, 1)

	driverNameStyle := lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("39"))

	readyStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("42")).
		Bold(true)

	notReadyStyle := lipgloss.NewStyle().
		Foreground(lipgloss.Color("196")).
		Bold(true)

	// Build content
	var lines []string
	for driverName, driver := range sw.ioDrivers {
		statusText := readyStyle.Render("Ready")
		if !driver.IsReady() {
			statusText = notReadyStyle.Render("Not Ready")
		}

		// Get status info if available
		statusInfo := ""
		if statusProvider, ok := driver.(DriverStatusProvider); ok {
			statusInfo = statusProvider.Status()
			if statusInfo != "" {
				statusInfo = "  " + lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Render(statusInfo)
			}
		}

		line := fmt.Sprintf("%s  %s%s",
			driverNameStyle.Render(fmt.Sprintf("%-10s", driverName)),
			statusText,
			statusInfo,
		)
		lines = append(lines, line)
	}

	header := headerStyle.Render("Active IO Drivers")
	content := strings.Join(lines, "\n")
	box := boxStyle.Render(content)

	fmt.Fprintln(writer)
	fmt.Fprintln(writer, header)
	fmt.Fprintln(writer, box)
	fmt.Fprintln(writer)
}

// DriverStatusProvider is an optional interface for drivers to provide status info
type DriverStatusProvider interface {
	Status() string
}

// DriverDetailProvider is an optional interface for drivers to provide structured UI details.
type DriverDetailProvider interface {
	DriverDetails() interface{}
}

func (sw *SwKit) StartHomeKit(ctx context.Context, firmwareVersion string) (cancel func(), errCh <-chan error, err error) {
	hkName := sw.Name
	if len(hkName) < 1 {
		hkName = homeKitBridgeName
	}
	bridge := accessory.NewBridge(accessory.Info{
		Name:         hkName,
		Manufacturer: homeKitBridgeAuthor,
		Firmware:     firmwareVersion,
	})

	var store hap.Store
	acc := []*accessory.A{}

	for _, th := range sw.getHkThings() {
		accessory := th.InitHk()
		if accessory != nil {
			accessory.Id = th.GetUniqueId()
			acc = append(acc, accessory)
		}
	}

	if len(sw.HkDirectory) > 1 {
		store = hap.NewFsStore(sw.HkDirectory)
	} else {
		store = hap.NewFsStore(defaultHomeKitDirectory)
	}
	hkServer, err := hap.NewServer(store, bridge.A, acc...)
	if err != nil {
		return nil, nil, errors.Join(err, errors.New("failed to create HomeKit server"))
	}
	hkServer.Pin = sw.HkPin
	if len(sw.HkAddress) > 0 {
		hkServer.Addr = sw.HkAddress
	}

	if sw.HkDebug {
		hklog.Debug.Enable()
		dnslog.Debug.Enable()
	}

	hkCtx, hkCancel := context.WithCancel(ctx)
	resultCh := make(chan error, 1)

	go func() {
		resultCh <- hkServer.ListenAndServe(hkCtx)
		close(resultCh)
	}()

	return hkCancel, resultCh, nil
}
