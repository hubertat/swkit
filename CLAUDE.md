# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

@AGENTS.md

## Project Overview

**swkit** is a HomeKit-enabled switch/input/roller shutter controller for Raspberry Pi and similar devices. It provides a bridge between physical IO hardware (GPIO, MCP23017, Grenton, Shelly devices) and Apple HomeKit, allowing home automation control through the Home app.

Key technologies:
- Go 1.27+
- HomeKit integration via `github.com/brutella/hap`
- MQTT support via `github.com/eclipse/paho.golang`
- Hardware IO drivers for various platforms
- JSON configuration-based device setup

## Build & Test Commands

### Building

```bash
# Build for local development (uses platform defaults)
make build

# Build for Raspberry Pi (ARM7, Linux)
make build-raspberry

# Build for macOS (ARM64)
make build-darwin

# Build both targets
make all
```

Built binaries are output to the `./rel/` directory with version tags from git.

### Running

```bash
# Run the main application (requires config.json)
go run cmd/app/main.go -config config.json

# Run with debug logging
go run cmd/app/main.go -config config.json -debug

# Install as systemd service (Linux only)
./swkit -install
```

### Testing

```bash
# Run all tests
go test ./...

# Run tests with verbose output
go test -v ./...

# Run tests in a specific package
go test -v ./drivers

# Run a specific test
go test -v ./drivers -run TestPushEventDetector
```

### Other Commands

```bash
# Format code
go fmt ./...

# Tidy dependencies
go mod tidy

# Check for issues (if using golangci-lint)
golangci-lint run
```

## Architecture

### Core Components

**SwKit (swkit.go)** - Central orchestrator that:
- Manages IO drivers (GPIO, MCP23017, Grenton, Shelly, Mock)
- Coordinates devices (Lights, ColorLights, Outlets, Buttons)
- Handles HomeKit bridge setup and device registration
- Runs periodic sync loop to maintain state consistency between hardware and HomeKit

**IO Driver System (drivers/)** - Abstraction layer for hardware:
- `IoDriver` interface: Common contract for all hardware drivers
- IO ID format: `<driver_name>|<io_type>|<io_name>` (e.g., `gpio|d_out|5` or `shelly|d_in|shellyplus1pm-ABCD1234:0`)
- IO Types: DigitalOutput, DigitalInput, PushEventEmitter, AnalogOutput, RgbwOutput
- Each driver implements `Setup()`, `Close()`, and getter methods for specific IO types

**Device Types**:
- **Light** (`light.go`): Simple on/off light with digital output
- **ColorLight** (`color_light.go`): RGB/RGBW light with digital output + color control
- **DimmableLight** (`dimmable_light.go`): brightness light. `AnalogOutName` is required; `DigitalOutName` is optional. With both (typical), the digital output switches on/off and the analog output only sets brightness. Analog-only, the analog output does both: above its minimum = on, off writes the minimum, and on restores the last level (else `DefaultSetpoint`, else 100%). `DefaultSetpoint` is written on startup only when a digital output is present. Device decisions read the analog level through `readLevel`, which reports the last written level until the driver reads it back (or `analogPendingTimeout` passes), since Wago only refreshes analog state on its next poll. Analog commands (brightness, analog-only on/off/toggle) are serialized per light by `cmdMu`, and `writeLevel` records the pending level before the driver write (rolled back on failure), because power and brightness requests arrive concurrently. A Shelly `a_out` sets brightness only by default; an analog-only light switches it into level-carries-power mode (`drivers.LevelSwitchable`: 0 = `Light.Set on:false`, N = on at N, reads 0 while off)
- **Outlet** (`outlet.go`): Simple on/off outlet with digital output
- **Auto off**: Light, DimmableLight, ColorLight and Outlet take an optional `AutoOffSeconds` (0/absent = off, max `app.MaxAutoOffSeconds` = 86400); see "Auto off" below. Scenes and buttons have none.
- **Button** (`button.go`): Stateless switch with push event detection, can control other devices

**MQTT Integration (mqtt/)** - For Shelly device communication:
- `MqttClient`: Connection manager with auto-reconnect
- `JsonRpcMessenger`: Implements Shelly Gen 2+ RPC protocol
- `MqttHandler` interface: Devices implement this to handle MQTT messages

**Control web UI (server/control_server.go, control_static/, control_templates/)** - Phone-first device control page:
- Display styles live under their own paths: `<endpoint>/tiles`, `<endpoint>/list`, `<endpoint>/compact`. The bare `<endpoint>` opens the viewer's last used style (default tiles). Add a style by extending `controlVariants` and the `html[data-variant=…]` CSS rules; all styles share one markup.
- JSON API: `GET <endpoint>/api/info` (controller name, API version), `GET <endpoint>/api/devices`, `POST <endpoint>/api/devices/{index}/{toggle|set|set_brightness|adjust_brightness|set_for}`.
  Device entries add, when relevant, `auto_off_seconds` (the device's own period, whatever its state) and `auto_off_in_ms` (time left, >= 1, only while a timer runs; a device on a shared output can have it without `auto_off_seconds`). Additive, the API version stays 1; missing fields mean no auto-off. Clients hide the countdown for a pending command, `state_error`, an offline device, a device that is off, and stale polls (web UI and Presto, which also hides it while "Updating…"). The diagnostics `/api/state` carries the same fields plus `auto_off_running` (false in the standalone TUI).
- `ControlServer.Advertise` (off by default) announces the API over mDNS as `_swkit._tcp` with a `path` TXT key (`server/control_mdns.go`), so LAN clients find it without an address.
- Drivers report state asynchronously (Shelly via MQTT, Wago on its next poll), so a read straight after a command often returns the old value. The client therefore never renders a poll over a pending command: it uses idempotent `set` (not `toggle`) where the current state is known, shows the requested state hatched until a poll that *started after* the server's acknowledgement reports it, and falls back to an amber "unconfirmed" state after a timeout. Power and brightness are tracked as independent per-device slots, and each slot sends one request at a time (latest target wins; scene steps queue), so rapid taps reach the controller in order. Scenes are toggled, so their target is a prediction: the first tap uses `scene_next` (accounts for the toggle timeout), later queued taps add one, each toggle ack carries the authoritative `scene_index` and the intent is reconciled to it, and the first poll after the final ack resolves the intent whatever it reports (another controller may have changed the scene). `state_error` in the API marks a device whose state could not be read (shown as unknown, never as off), and the whole page greys out with a banner when polls stop succeeding.

**Presto panel (presto/)** - MicroPython wall-panel client for the Pimoroni Presto; not part of the Go binary (no `.go` files, so `go build ./...` ignores it):
- Uses the control JSON API and mirrors the web UI's command/confirmation model (`presto/src/model.py` is a port of `control.js`); keep the two in step when changing that behaviour or the API.
- The scene detail sheet shows the next scheduled change ("Evening 16:12") from the `schedule_next_*` fields. `Model.schedule_next` hides it when the fields are absent, when polls are stale, and from `resume()` until a poll that *started after* the wake has been answered (`sched_wake_at`; a poll in flight at sleep turns `live` but its snapshot is older than the wake); the UI repaints the sheet when the gate opens.
- Develop with `presto/sim/` (PC simulator with screenshots, MicroPython unix-port check, `sim/test_model.py`); deploy with `presto/deploy.sh`. See `presto/README.md`.

**Scenes (`scene.go`, `app/scene_step.go`)** - Multi-state scenes; state 0 is "Off" by convention and `Toggle()` cycles states:
- A state is a list of step strings: `on|off|toggle:<device>`, `brightness:<pct>:<device>`, `brightness_up|brightness_down:<step>:<device>`, each optionally prefixed with `after:<duration>:` (Go duration, max 24h), e.g. `after:10m:off:Porch`. Parse with `app.ParseSceneStep`, never `app.ParseAction` (that is the button grammar, which deliberately rejects delays).
- `Scene.Activate` applies immediate steps synchronously and schedules delayed ones, one timer per distinct delay; steps sharing a delay run in config order. Activating any state cancels the previous activation's pending steps (so "Off" stops a running sequence); `SwKit.Close` → `Scene.Close` cancels everything on reload/shutdown.
- Every activation goes through `activate(pick)`: under `sc.mu` it picks the target state (Toggle's next-state choice included), publishes it as current, records `changedAt`, bumps the generation, schedules delayed steps and takes a FIFO ticket. Immediate steps then apply under `Scene.applyMu` in ticket order, so concurrent toggles get distinct states and devices end matching the published state. A delayed step waits for its own activation's immediate steps and re-checks its generation under `applyMu`, so a stale delayed step can never land after a later activation (e.g. switch a light back on after "Off"). Lock order is `applyMu` then `sc.mu`; `sc.mu` is never held across a driver call.
- `ToggleTimeoutSeconds` (0 = off, max 86400): a toggle more than that long after the scene last changed state (any activation: toggle, button, `SetValue`, Run) goes to state 0 instead of the next state. Evaluated lazily at toggle time, no timer. `ToggleInfo()` snapshots (current, next); `ToggleState()` returns the index a toggle chose.
- `Devices` (required): the scene's device list, chosen once. It must be non-empty, unique and valid targets, and every step in every state must target a listed device; a listed device with no step in a state means "no change". There is no older scene format: a scene without `Devices` is a config error (the message lists the devices to add, derived from its steps). State 0 is "all off" by default but editable. Validation is shared (`app.ValidateSceneConfig`, used by `NewScene` and config-edit).
- Config order is execution order, so editors must not reorder steps: the Scene Studio merges only adjacent steps into a "moment", writes them back in list order, and returns untouched states verbatim.
- On a dimmable light, power and brightness are separate outputs: "on at 60%" is two steps, `brightness:60:X` then `on:X`.

**Scene schedules (`app/scene_schedule.go`, `scene_schedule_occurrence.go`, `scene_schedule.go`, `sun/`)** - A scene state can list `Schedules` that switch the scene to it at a wall-clock or sun-relative time:
- Entry: `{"At": "sunset-30m", "Days": ["Mon","Fri"], "OnlyFromOff": true}` or `{"At": "16:00", "Date": "12-24"}` on `States[i].Schedules` (omitted when empty). `At` is `HH:MM` or `sunrise|sunset|dawn|dusk` with an optional `+`/`-` Go duration of whole minutes, at most 12 h (`sunrise+1h15m`), case-insensitive. `Days` (`Mon`..`Sun`, empty list is an error) and `Date` (`YYYY-MM-DD` once, `MM-DD` every year, `02-29` in leap years) are mutually exclusive. `OnlyFromOff` carries the activation out only while the scene is in state 0 (the scene's own index, not a device reading); allowed on state 0. Two entries of one state with the same `At`, `Days` and `Date` are an error. Parse with `app.ParseScheduleEntry`; rules are shared by `app.ValidateSchedules`, `(*SwKit).Preflight()` and the editors. `Days`/`Date` filter the anchor date (the date whose clock time or sun event is used), so an offset can fire on the neighbouring day (`sunrise-12h` on Monday fires on Sunday evening). The Scene Studio's `parseScheduleAt` (`scenes.js`) mirrors `app.ParseScheduleAt` exactly (every Go duration form); keep both in step with the shared table `app/testdata/schedule_at_cases.json` (regenerate from Go, see `app/schedule_at_cases_test.go`; the server tests run the JavaScript against it under node).
- Top-level `Location: {"Latitude", "Longitude"}` (pointers, so 0 is valid; both together, -90..90 / -180..180, east positive) is required only when a sun entry exists. No city list. `sun` is standard library only (NOAA/Meeus altitude crossings, sunrise/sunset at -0.833 deg, dawn/dusk at -6 deg); a day without the event gives no occurrence. The resolver (`scene_schedule_occurrence.go`) is pure: a skipped DST local time has no occurrence that day, a repeated one uses the earlier.
- Scheduler rules not to break: it keeps one high-water mark; everything due at or before it is dealt with and is never replayed (no per-rule history, nothing persisted, so a start, reload or clock rewind fires nothing earlier). Late occurrences are carried out only within the 5-minute grace (`scheduleGrace`), judged once at selection by `admit`, which runs inside the scene's selection critical section; the grace bounds selection, not completion. Every clock reading that drives a decision (loop or worker) is taken under the scheduler mutex and goes through `observeClockLocked`; a rewind or implausible reading bumps the epoch, which drops everything queued earlier, and a rewind over 25 h resets the mark. A clock before 2026-01-01T00:00:00Z (a fixed instant, `schedulePlausibleFrom`) means "waiting for clock": nothing fires and no next attempt is published. One worker and a 16-item queue per scene; the loop never does device I/O and never waits for a device. `Done()`/`SwKit.SchedulerDone()` closes only after the stop and every line decided up to it are written, also when a context cancellation stopped it, so cancel plus waiting for Done is the same audit barrier as `Stop`.
- Lifecycle: phases not started / running / stopped under the scheduler mutex. `SwKit.StartScheduler(ctx)` is started by `startServices`; `StopScheduler()` is the first step of `performReload` and the shutdown paths (before cancelling services) and returns the clock state (mark, waiting) that the next generation inherits at construction. `admit` drops everything outside the running phase before it samples the clock. Lock order: scene `applyMu` -> `sc.mu` -> scheduler mutex, the last a leaf (held by `admit` until the scene has committed the selection, released before any FIFO wait or driver call). A closed scene (reload/shutdown) does nothing for every caller, with `ErrSceneClosed`; the control provider returns an error without a state acknowledgement.
- Daemon only: `cmd/app` calls `EnableScheduler`; `cmd/tui` does not, shows schedules as forecasts and the status `"not running in this program"` (`AppState.ScheduleForecastOnly`), because running them next to a daemon would fire every entry twice.
- Reporting: each occurrence handed over is logged with scene, state, entry and due time: selected (Info), the scene call returned an error (Warn, second line), skipped by `OnlyFromOff` (Info), dropped (Warn: too late, clock, clock went back, stopped, queue overflow, still queued or in hand at stop, scene closed); a rule with no occurrence on a date is logged once per date, for the most recent 400 logged dates of a generation (Info). Device write failures that the device types swallow (e.g. a Wago write error in `Light.SetValue`) appear nowhere; there are no retries and the selected state stays selected.
- State and API: `DeviceState.SceneNextScheduleAt`/`SceneNextScheduleIndex` (runtime next attempt, `Scheduler.Next`; zero when none), `AppState.ScheduleStatus` (`""`, `waiting for clock`, `waiting: clock went back`, `not running`, `not running in this program`). Control `/api/devices` scenes and diagnostics `/api/state` carry `schedule_next_in_ms` (>= 1), `schedule_next_local` (RFC 3339 with the controller's offset) and `schedule_next_state` (`app.SceneStateLabel`: the name, or `State <n>` with n the 1-based position for an unnamed state, the one rule for unnamed states in every UI), omitted when there is no next attempt; clients print `HH:MM` from the string as text and add the weekday when more than 18 h away. `/api/state` adds `schedule_status`. `GET /api/schedule/preview?at=&days=|date=&lat=&lon=` (diagnostics server, read-only, unauthenticated) returns a per-entry forecast (up to three instants, `zone`, `note`, and `now`, the controller's clock reading it was made from, which clients use with their own elapsed time to tell when the first instant has passed); the forecast ignores the mark and `OnlyFromOff`. An undecodable query or invalid input is a 400. Work budget: at most two forecasts at once (a request waits up to 2 s, else 503; a cancelled request stops between dates), draft sites share a few bounded resolvers; it takes no scheduler or driver lock and sees one generation. The Scene Studio always sends the coordinates it shows (saved or draft), so its forecast is for that site even while a reload lags the save, and never refetches a forecast within 30 s of its answer. The behaviour limits are listed in README.
- Config save (`saveConfigLocked`): validate schedules, write the timestamped backup (`O_EXCL`, `-2`, `-3`... suffix, never overwritten), build the new config from the configuration fields only (`swkitConfigFile`, never a copy of the live `SwKit`, whose runtime fields other goroutines write) and marshal it, write the file in place (same inode, not atomic), and only then update memory and trigger the reload. A failed marshal or write leaves memory and revision unchanged. A write that fails part-way can leave a damaged file (recover from the newest valid backup); a reload reading during a write can fail to parse and keeps the running instance. An older binary ignores `Schedules`/`Location` and drops them on an editor save.

**Auto off (`auto_off.go`, `preflight.go`)** - Switches a device off `AutoOffSeconds` after it was switched on. Level-based rule: a managed power output that is on has a deadline, one that is off has none (no "off pending" or retry state).
- One entry per power output (digital output, or the analog output of an analog-only light), compared by the driver's `String()`, not by device name. Devices sharing an output share one timer with the shortest period; `Setup` warns. Outputs for one physical load that the drivers do not report as the same output are independent. All power writes of a member go through the entry's `slot`. Full lock order (the comment at the top of `auto_off.go` is authoritative): timed per-device lock (unmanaged path) -> `Scene.applyMu` -> `entry.slot` -> `DimmableLight.cmdMu` -> leaves (`autoOffController.mu` -> `timedController.mu`). Everything left of the leaves can be held across a driver call (as can each device's Sync lock across its own reads); a slot holder only calls the member's raw output methods and the controller's leaves, never a command path. The leaves are never held across a driver call or while waiting for a slot. Do not add a power write that bypasses `powerWrite`/the entry.
- Armed by an accepted on command (including on again; a brightness or colour change restarts a running period) and by the observer (one reader per driver, reading its entries one after another and then waiting 500 ms before the next pass, so a slow driver stretches its own passes), which notices switch-ons made outside swkit. A swkit write to an output keeps readings out for a trust window (30 s, longer for a slow Wago). After it, a usable reading that shows the device on starts a fresh period only when no deadline is running (a running timer is left alone, so a device switched on and left on still goes off one period after the on); this is how an accepted off that did not land is retried (Q14): the off cleared the deadline, so the first on-reading after the window starts a new one. On an analog entry, reads (observer, the members' Sync/GetState/GetBrightness, the state provider) are ordered by when they started: a reading older than one already applied neither confirms the pending level nor changes the level to restore. Wago serves a poll result for one second only, so a reading can be missed (Q17). Timers are not persisted.
- Daemon only: `cmd/app` calls `sk.EnableAutoOff()` before `Setup` (startup and `performReload`); `cmd/tui` does not, so it shows the period and says timers are not running. Not enabled means plain pass-through commands.
- `set_for` interplay (`timed_control.go`): for a member device the timed operations run inside the entry slot, and an accepted auto-off cancels the entry's pending revert. Devices without an entry keep the per-device path.
- `(*SwKit).Preflight()` is the hardware-free config check (the range of `AutoOffSeconds`, and `app.ValidateSchedules` for scene schedules and `Location`). It runs before any teardown in `performReload`, so an invalid hand edit keeps the old instance and its timers; also in `loadSwKit`, `cmd/tui` and at the top of `Setup`. Editors share `app.ParseAutoOff` (and its twin in `schema.js`; `30m`, `1h30m`, plain seconds) and `config_provider.go` maps the field both ways, otherwise an editor save would erase it.
- Prerequisites that code must keep: `Setup` only builds buttons and subscribes them (`Button.start()`) after its last fallible step, so no button acts on hardware from a candidate that then fails; `Setup` closes the controller on every error return. Light, Outlet and DimmableLight `Sync` and `Button.HandlePushEvent` tolerate a missing HomeKit accessory, and `startServices` starts the sync ticker only after `StartHomeKit`. The GPIO driver refuses pin access after `Close` (lifetime fence).
- Shutdown: `Close` marks the controller closed, then waits up to `autoOffCloseWait` (10 s) for its own writes and reads already inside a driver (the reload's waits for the sync ticker and driver `Close` are separate and unbounded). Everything admitted after that is refused with `errAutoOffClosed` (device commands) or `errTimedClosed` (timed requests on devices without an entry); the provider reports a failed result without a driver call. A new code path that takes the slot must check `closed` first and make no driver call when it is set.
- Not in the standalone TUI, not for scenes or buttons, no HomeKit representation, no editor support for ColorLights (edit `config.json`; no built-in driver provides an RGBW output yet, so ColorLight auto-off is covered by constructor-level tests only). A repeated HomeKit "on" never reaches swkit (hap drops a remote write equal to the value it holds), so it does not restart the period.

**Scene Studio (`server/web_static/scenes.js`, `scenes.css`, tab `/scenes`)** - Visual scene editor in the diagnostics web UI: device board (what), draggable timeline (when), per-device inspector. Each scene has a scene-level device list (adding a device appends `off:<d>` to state 0 only; removing strips its steps everywhere; "No change" removes all of a device's steps in a state, delayed ones included); new scenes start with Off (all off) and On (all on). Devices are picked from a tile picker (New scene / Add devices dialogs) that shows live state, filters by name or type, and can select everything on now. Dialogs live in `document.body`, so `updateLive` refreshes them too, and `.ss [hidden]`/`.ss-dlg [hidden]` force `display: none` because component rules set `display`. Renaming/deleting a scene also updates other scenes' `Devices`. Each state has a "Schedule" section (entries with their forecast from the preview endpoint, an add/edit dialog with clock/sunrise/sunset/dawn/dusk, offset, every day / weekday chips / date, "Only when the scene is off") and a Location dialog for the top-level `Location` (part of the editor's dirty baseline, discard and save, so a location-only change saves; sun modes ask for it when missing). `Schedules` travel with the state, untouched scenes still go back verbatim; duplicating a scene or state does not copy them (the copy would be a second trigger) and deleting a state or scene with schedules asks first. The web config editor (`schema.js`) and the TUI do not edit schedules but keep them and `Location` on save. Saves through `/api/config/edit` with the revision handshake and sends untouched scenes back verbatim. `POST /api/scenes/run {scene, state}` activates a saved state; it is enabled only when the provider implements `ActivateSceneState` (advertised as `meta.scene_run`) and has the same CSRF checks as config saves.

### Key Patterns

1. **IO Resolution Flow**:
   - Config specifies IO ID strings (e.g., `"DigitalOutName": "gpio|d_out|5"`)
   - `SwKit.Setup()` parses all IO IDs and groups by driver
   - Each driver's `Setup()` method is called with its relevant IO IDs
   - Devices retrieve specific IO interfaces (DigitalOutput, etc.) from drivers

2. **State Synchronization**:
   - `SwKit.StartTicker()` runs periodic sync loop
   - Each device implements `Sync(force bool)` to reconcile hardware ↔ HomeKit state
   - Force sync periodically ensures consistency even without changes

3. **HomeKit Integration**:
   - Devices implement `HkThing` interface
   - `InitHk()` creates HAP accessories
   - HomeKit callbacks trigger hardware changes via IO drivers
   - Hardware changes update HomeKit characteristics

4. **Event-Driven Buttons**:
   - `PushEventDetector` (`drivers/push_event_detector.go`): Detects single/double/triple/long press patterns
   - Buttons subscribe to specific event types
   - Events can trigger actions on controllable devices (lights, outlets)

### Driver-Specific Details

**GPIO Driver** (`drivers/gpio_driver.go`):
- Uses `go-rpio` for Raspberry Pi GPIO
- Supports input filtering/debouncing via `FilterInputsMs`
- Pins identified by GPIO number (e.g., `5`, `17`, `27`)

**MCP23017 Driver** (`drivers/mcpio_driver.go`):
- I2C expander for additional IO
- `DevNo` is relative (0-7), actual address is `0x20 + DevNo`
- Pins identified by numeric pin index (e.g., `3`, `12`)
- Buttons use `mcpio|push_event|<pin>`; the pin is polled by a `PushEventDetector`

**Shelly Driver** (`drivers/shelly_driver.go`):
- Communicates via MQTT using Gen 2+ RPC protocol
- Device discovery and matching via status messages
- Supports inputs (switches) and outputs (relays)
- IO ID format: `<device_id>:<component_index>` (e.g., `shellyplus1pm-ABCD1234:0`)
- Dimmers (Light component, e.g. Plus 0-10V Dimmer: `light:0`, `input:0`, `input:1`): `shelly|d_out|<dev>:light:0` for on/off, `shelly|a_out|<dev>:light:0` for brightness, `shelly|d_in|<dev>:<n>` for input events; `DigitalOutName` is optional (see DimmableLight). The IO debug snapshot lists each light as an `a_out` point and also as a `d_out` point, numbered after all switches (`ToggleOutput` uses the same order). Output state callbacks and `outputLastChanged` keys go through `outputStateKey`, which keeps switch and light indexes apart
- Health monitoring with periodic status checks

**Grenton Driver** (`drivers/grentonio_driver.go`):
- Custom protocol for Grenton smart home devices
- Device ID + feature ID addressing

**Mock Driver** (`drivers/mock_io_driver.go`):
- In-memory simulation for testing
- No hardware required

### Configuration

The application uses JSON configuration (`config.json` by default) with structure:

```json
{
  "Name": "My Home",
  "HkPin": "12345678",
  "Lights": [
    {
      "Name": "Living Room",
      "DigitalOutName": "gpio|d_out|5"
    }
  ],
  "Buttons": [
    {
      "Name": "Wall Switch",
      "EventInputName": "shelly|d_in|device-id:0",
      "ControlDevices": ["single_press:toggle:Living Room"]
    }
  ],
  "Location": { "Latitude": 52.2297, "Longitude": 21.0122 },
  "Scenes": [
    {
      "Name": "Porch",
      "Devices": ["Living Room"],
      "States": [
        { "Name": "Off", "Actions": ["off:Living Room"], "Schedules": [{ "At": "23:30" }] },
        { "Name": "On", "Actions": ["on:Living Room"],
          "Schedules": [{ "At": "sunset-30m", "OnlyFromOff": true }, { "At": "16:00", "Date": "12-24" }] }
      ]
    }
  ],
  "Gpio": {
    "InvertOutputs": false,
    "FilterInputsMs": 50
  },
  "Shelly": {
    "MqttBroker": "mqtt://192.168.1.100:1883",
    "MqttClientId": "swkit-main"
  },
  "SshServer": {
    "Enabled": true,
    "Port": 2222,
    "BindAddress": "",
    "AuthorizedKeysPath": "",
    "MaxSessions": 8,
    "IdleTimeoutSeconds": 900,
    "MaxTimeoutSeconds": 0
  }
}
```

Control device format: `<event>:<action>:<device_name>` where action is `on`, `off`, or `toggle`.

### SSH server configuration (security-relevant)

Every `SshServer` field is backward compatible at its zero value, which means
the defaults are permissive. Read this before exposing the port:

- `BindAddress`: empty binds **all interfaces** (`:port`). Set `"127.0.0.1"` to
  restrict to loopback.
- `AuthorizedKeysPath`: empty means `.ssh/authorized_keys`. If that file
  exists, public-key auth is enforced. **If it does not exist, the server
  starts with no authentication at all** and logs a warning at startup and per
  connection. An explicitly configured path that does not exist is a hard
  error, so asking for auth never silently degrades to open access.
- `MaxSessions` (default 8) caps concurrent sessions; over-cap connections are
  refused before a TUI program is allocated.
- `IdleTimeoutSeconds` (default 900) is enforced by the TUI as real key-input
  inactivity. A transport-level deadline cannot do this, because the TUI
  repaints roughly once a second on its own and that refreshes it.
- `MaxTimeoutSeconds` (default 0, disabled) is the only unconditional cap on
  total session lifetime.

## Development Notes

### Adding a New Device Type

1. Create struct with config and runtime state
2. Implement `Device` interface: `Sync(bool) error`, `Name() string`
3. Implement `HkThing` interface: `InitHk() *accessory.A`, `GetUniqueId() uint64`
4. Add constructor that retrieves IO from driver
5. Add config struct to `SwKit` and setup logic in `SwKit.Setup()`

### Adding a New IO Driver

1. Create driver struct implementing `IoDriver` interface
2. Implement `Setup(ctx, ios)` to parse IO IDs and initialize hardware
3. Implement getter methods for relevant IO types (return error for unsupported types)
4. Add to `MapAllIoDrivers()` in `io_driver.go`
5. Add driver field to `SwKit` struct

### Working with Shelly Devices

- Gen 2+ devices use JSON-RPC over MQTT
- Status messages arrive on `<device_id>/status/<component>`
- RPC requests sent to `<device_id>/rpc`
- See `drivers/shelly/` for component abstractions (Switch, Input, etc.)
- Device discovery happens via MQTT announcements and status matching
- **Important**: For button inputs (PushEventEmitter), use `d_in` type in IO ID, not `push_event` (Shelly driver limitation)

### Testing Considerations

- Use `MockIoDriver` for unit tests that need IO
- Driver tests typically require specific hardware or mocks
- HomeKit testing requires actual iOS device or simulator
- MQTT can be tested with local broker (mosquitto)

## Common Pitfalls

1. **MCP23017 addressing**: `DevNo` in config is NOT the I2C address. Address is `0x20 + DevNo`.

2. **IO ID format**: Must be exact `driver|type|name` with correct type string (use `IoType.IdString()`).

3. **Shelly device IDs**: Format is `device-id:component-index`, where device ID comes from Shelly's MQTT topic.

4. **State sync timing**: Devices must handle both hardware→HomeKit and HomeKit→hardware updates. Race conditions possible without proper synchronization.

5. **Driver Setup order**: All drivers must complete `Setup()` before device initialization, as devices retrieve IO interfaces during setup.

6. **Context cancellation**: Drivers with goroutines must respect context cancellation and clean up in `Close()`.

7. **Shelly button inputs**: Despite buttons using `GetPushEventEmitter()`, you must configure them with `d_in` IO type (`shelly|d_in|...`), not `push_event`. The Setup method doesn't handle `IoTypePushEventEmitter`.

## Accepted Open Issues (Known — Do Not Re-report as New)

These have been reviewed and deliberately left open. They are recorded
here so they are not repeatedly rediscovered.

1. **SSH may run unauthenticated (accepted configuration risk).** With no
   `authorized_keys` file present, the SSH server serves the full TUI — hardware
   control, config save/reload, the AI agent — to any client that can reach the
   port, by default on all interfaces. This is a deliberate backward-compatibility
   choice, not an oversight; auth engages with no code change as soon as a key
   file exists, and the fail-open path warns loudly at startup and per connection.
   Session caps and idle expiry bound *resource* use only, never access. See the
   SSH server configuration section above for how to close it.

2. **Orphaned goroutines are bounded per call, not process-wide.** A driver or
   tool call that blocks forever cannot be interrupted — Go cannot kill a running
   goroutine — so an abandoned caller lingers until the callee returns. Every such
   site is made *safe* rather than eliminated: the stranded goroutine always has a
   private buffered channel to deliver into and exit, so it can never panic on a
   closed channel or corrupt live state, and nothing downstream waits on it. What
   is unbounded is the cumulative total: each new `Subscribe` (so each SSH
   reconnect) can strand one poll, manual refresh and IO-name export have no
   in-flight guard, and each tool timeout strands one handler. A permanently
   wedged driver therefore grows goroutines slowly over time.

   **When adding code that calls into a driver**, follow the established pattern:
   resolve what you need under `SwKitProvider.mu`, release the lock, and only then
   make the blocking call (see `GetState` and `ToggleDevice` for the canonical
   comments). Never hold `p.mu` across a driver call — `Reload` needs the write
   lock, and a wedged call would block config hot reload process-wide. The real
   fix for the residual leak is deadlines pushed down into the driver and
   controller interfaces themselves, which do not currently take a context.

3. **HomeKit characteristic data race inside `github.com/brutella/hap`
   (pre-existing, dependency).** In hap v0.0.35 (latest release) the server's
   notification callback (`notification.go`, `sendNotification`) reads a
   characteristic's `c.Val` without the characteristic's lock, after the
   update that set it released that lock. Two updates of one characteristic
   from different goroutines therefore race: a HomeKit remote write against a
   local update, or two local updaters (driver state callback, forced `Sync`,
   and with auto-off an expiry, which reaches HomeKit through the same state
   callback or the next `Sync`). It exists on `main` independently of auto-off
   and is not fixed upstream. swkit does not work around it: a per-device lock
   around the updates (tried in CHG-001) broke HomeKit restarts and reordered
   HAP's commit against device writes. Fix it in the dependency. The
   reproduction is kept, skipped by default:
   `SWKIT_HAP_RACE=1 go test -race -run TestHapRace .` (it must pass once
   hap reads the value under its lock). Tests that drive a remote write must
   not run it concurrently with a local update of the same characteristic.
