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
- Manages IO drivers (GPIO, MCP23017, Grenton, Shelly, WAGO, rpixel, Mock)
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
- **Button** (`button.go`): Stateless switch with push event detection, can control other devices

**MQTT Integration (mqtt/)** - For Shelly device communication:
- `MqttClient`: Connection manager with auto-reconnect
- `JsonRpcMessenger`: Implements Shelly Gen 2+ RPC protocol
- `MqttHandler` interface: Devices implement this to handle MQTT messages

**Control web UI (server/control_server.go, control_static/, control_templates/)** - Phone-first device control page:
- Display styles live under their own paths: `<endpoint>/tiles`, `<endpoint>/list`, `<endpoint>/compact`. The bare `<endpoint>` opens the viewer's last used style (default tiles). Add a style by extending `controlVariants` and the `html[data-variant=…]` CSS rules; all styles share one markup.
- JSON API: `GET <endpoint>/api/info` (controller name, API version), `GET <endpoint>/api/devices`, `POST <endpoint>/api/devices/{index}/{toggle|set|set_brightness|adjust_brightness|set_for}`.
- `ControlServer.Advertise` (off by default) announces the API over mDNS as `_swkit._tcp` with a `path` TXT key (`server/control_mdns.go`), so LAN clients find it without an address.
- Drivers report state asynchronously (Shelly via MQTT, Wago on its next poll), so a read straight after a command often returns the old value. The client therefore never renders a poll over a pending command: it uses idempotent `set` (not `toggle`) where the current state is known, shows the requested state hatched until a poll that *started after* the server's acknowledgement reports it, and falls back to an amber "unconfirmed" state after a timeout. Power and brightness are tracked as independent per-device slots, and each slot sends one request at a time (latest target wins; scene steps queue), so rapid taps reach the controller in order. Scenes are toggled, so their target is a prediction: the first tap uses `scene_next` (accounts for the toggle timeout), later queued taps add one, each toggle ack carries the authoritative `scene_index` and the intent is reconciled to it, and the first poll after the final ack resolves the intent whatever it reports (another controller may have changed the scene). `state_error` in the API marks a device whose state could not be read (shown as unknown, never as off), and the whole page greys out with a banner when polls stop succeeding.

**Presto panel (presto/)** - MicroPython wall-panel client for the Pimoroni Presto; not part of the Go binary (no `.go` files, so `go build ./...` ignores it):
- Uses the control JSON API and mirrors the web UI's command/confirmation model (`presto/src/model.py` is a port of `control.js`); keep the two in step when changing that behaviour or the API.
- Develop with `presto/sim/` (PC simulator with screenshots, MicroPython unix-port check, `sim/test_model.py`); deploy with `presto/deploy.sh`. See `presto/README.md`.

**Scenes (`scene.go`, `app/scene_step.go`)** - Multi-state scenes; state 0 is "Off" by convention and `Toggle()` cycles states:
- A state is a list of step strings: `on|off|toggle:<device>`, `brightness:<pct>:<device>`, `brightness_up|brightness_down:<step>:<device>`, each optionally prefixed with `after:<duration>:` (Go duration, max 24h), e.g. `after:10m:off:Porch`. Parse with `app.ParseSceneStep`, never `app.ParseAction` (that is the button grammar, which deliberately rejects delays).
- `Scene.Activate` applies immediate steps synchronously and schedules delayed ones, one timer per distinct delay; steps sharing a delay run in config order. Activating any state cancels the previous activation's pending steps (so "Off" stops a running sequence); `SwKit.Close` → `Scene.Close` cancels everything on reload/shutdown.
- Every activation goes through `activate(pick)`: under `sc.mu` it picks the target state (Toggle's next-state choice included), publishes it as current, records `changedAt`, bumps the generation, schedules delayed steps and takes a FIFO ticket. Immediate steps then apply under `Scene.applyMu` in ticket order, so concurrent toggles get distinct states and devices end matching the published state. A delayed step waits for its own activation's immediate steps and re-checks its generation under `applyMu`, so a stale delayed step can never land after a later activation (e.g. switch a light back on after "Off"). Lock order is `applyMu` then `sc.mu`; `sc.mu` is never held across a driver call.
- `ToggleTimeoutSeconds` (0 = off, max 86400): a toggle more than that long after the scene last changed state (any activation: toggle, button, `SetValue`, Run) goes to state 0 instead of the next state. Evaluated lazily at toggle time, no timer. `ToggleInfo()` snapshots (current, next); `ToggleState()` returns the index a toggle chose.
- `Devices` (required): the scene's device list, chosen once. It must be non-empty, unique and valid targets, and every step in every state must target a listed device; a listed device with no step in a state means "no change". There is no older scene format: a scene without `Devices` is a config error (the message lists the devices to add, derived from its steps). State 0 is "all off" by default but editable. Validation is shared (`app.ValidateSceneConfig`, used by `NewScene` and config-edit).
- Config order is execution order, so editors must not reorder steps: the Scene Studio merges only adjacent steps into a "moment", writes them back in list order, and returns untouched states verbatim.
- On a dimmable light, power and brightness are separate outputs: "on at 60%" is two steps, `brightness:60:X` then `on:X`.

**Scene Studio (`server/web_static/scenes.js`, `scenes.css`, tab `/scenes`)** - Visual scene editor in the diagnostics web UI: device board (what), draggable timeline (when), per-device inspector. Each scene has a scene-level device list (adding a device appends `off:<d>` to state 0 only; removing strips its steps everywhere; "No change" removes all of a device's steps in a state, delayed ones included); new scenes start with Off (all off) and On (all on). Devices are picked from a tile picker (New scene / Add devices dialogs) that shows live state, filters by name or type, and can select everything on now. Dialogs live in `document.body`, so `updateLive` refreshes them too, and `.ss [hidden]`/`.ss-dlg [hidden]` force `display: none` because component rules set `display`. Renaming/deleting a scene also updates other scenes' `Devices`. Saves through `/api/config/edit` with the revision handshake and sends untouched scenes back verbatim. `POST /api/scenes/run {scene, state}` activates a saved state; it is enabled only when the provider implements `ActivateSceneState` (advertised as `meta.scene_run`) and has the same CSRF checks as config saves.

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

**rpixel Driver** (`drivers/rpixel/`):
- rpixels RGBW NeoPixel rings (40 pixels: inner 16, outer 24) over the binary
  UDP protocol in `docs/rpixel/protocol.md` (v1, device port 8888). Own
  package, stdlib only; `drivers/arduino` is not used by swkit (only
  `cmd/arduino-test` still imports it).
- One configured device is one ring, exposed as three views onto one cached
  state, addressed by the device `Name`:
  - `rpixel|d_out|<name>`: on/off (Light, Outlet, ...)
  - `rpixel|a_out|<name>`: strip brightness 0..255 (DimmableLight)
  - `rpixel|rgbw_out|<name>`: colour (ColorLight)
- `Name` may not contain `:` (reserved for a future `:<segment>` suffix for
  inner/outer ring lights) or `|`.
- Use one device per ring: a Light on `rpixel|d_out|a` and a DimmableLight on
  `rpixel|d_out|b` + `rpixel|a_out|b`, not both on ring `a`. The web config
  editor rejects two devices sharing an io id.
- One UDP socket per driver. Each device has a poll goroutine (G every
  `PollIntervalMs`, default 2000, max 1 h) that resolves the address and
  applies the S. Configure an IP `Address`, or only a `DeviceId` (found by a
  rate-limited broadcast G to `BroadcastAddress`). A `rpxl-<id>.local` name
  only resolves in cgo builds on hosts with nss-mdns: the release builds are
  cross-compiled with `CGO_ENABLED=0`, and Go's pure resolver does no mDNS. Requests retry the identical frame after 250 ms, 500 ms and 1 s, so
  a command fails within ~1.75 s.
- Commands are one-stage `A` animations on the full ring, waiting for the
  first `R`. On/off follows `Effect` (`fade` default 500 ms, `wipe` 2400 ms
  forward on / reverse off, `immediate`). Off fades the colour to zero but
  keeps the brightness; brightness and colour are remembered, so on/off
  never loses them. Brightness 0 or the zero colour turn the ring off.
  Setting a colour while off only remembers it for the next "on".
  Limitation: every `A` stage carries an explicit brightness (unlike `P`, `A`
  has no "keep current brightness"), so off and colour commands send the
  cached brightness; a brightness changed on the device since the last poll
  is overwritten by the next command.
- State is optimistic after an accepted `R`; an S answering a G sent before
  the latest command (or during one) is dropped. `GetState` never does I/O
  and errors while the ring is unseen or unhealthy (no accepted S for
  `max(3 x poll, 6 s)`, or an S rejected for protocol version or `DeviceId`
  mismatch). The 6 s default is shorter than the ~15 s a ring can go quiet
  while rejoining Wi-Fi, so HomeKit may briefly show a fault during a rejoin;
  polling clears it. Commands are refused while a configured `DeviceId` is
  mismatched or not yet verified (including after the address changes), so a
  reassigned IP never drives the wrong ring.
- An unreachable ring is a warning, never a `Setup` error. `Close` sends
  nothing to the rings.
- Not in `MapAllIoDrivers()` (that would be an import cycle: `drivers/rpixel`
  imports `drivers`); `SwKit` registers it directly.
- `drivers/rpixel/rpixeltest` is an exported in-process fake ring on
  127.0.0.1 (packet loss, silence, status delay, out-of-band toggle, device
  id / protocol version knobs) for driver and swkit wiring tests.
- Not implemented yet (follow-ups): several lights per ring (inner/outer
  segments), effect/animation actions, mDNS browsing (`_rpixels._udp`) and
  `.local` resolution in non-cgo builds, removing `drivers/arduino`. The socket is IPv4 only. The protocol has no
  authentication; keep rings on a trusted network segment.
- `ColorLight` on `rgbw_out` is wired but not useful yet: the HSV conversions
  in `colors.go` are still TODO stubs, so HomeKit hue/saturation changes send
  the zero colour (which turns the ring off).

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
  "Gpio": {
    "InvertOutputs": false,
    "FilterInputsMs": 50
  },
  "Shelly": {
    "MqttBroker": "mqtt://192.168.1.100:1883",
    "MqttClientId": "swkit-main"
  },
  "Rpixel": {
    "PollIntervalMs": 2000,
    "BroadcastAddress": "192.168.1.255",
    "Devices": [
      {
        "Name": "desk-ring",
        "Address": "192.168.1.60",
        "DeviceId": "e6614103e7452d2f",
        "Effect": "fade",
        "TransitionMs": 500,
        "DefaultBrightness": 60
      },
      { "Name": "hall-ring", "DeviceId": "0123456789abcdef" }
    ]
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

`Rpixel` fields: `Devices` (required); `PollIntervalMs` (default 2000);
`BroadcastAddress` (default `255.255.255.255`, an IPv4 address or `ip:port`,
used only for devices without an `Address`). Per device: `Name` (required,
unique); `Address` (IP recommended, or host name, optionally `:port`, default
port 8888; see the `.local` caveat above) and/or
`DeviceId` (16 hex digits, verified against every S; required without
`Address`); `Effect` (`fade` | `wipe` | `immediate`); `TransitionMs` (0 =
effect default: fade 500, wipe 2400); `DefaultBrightness` (0 = 60). A light on
a ring uses e.g. `"DigitalOutName": "rpixel|d_out|desk-ring"`, and a dimmable
light adds `"AnalogOutName": "rpixel|a_out|desk-ring"`.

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
4. Add to `MapAllIoDrivers()` in `io_driver.go` (drivers in their own package,
   like `drivers/rpixel`, cannot be: `SwKit` registers them directly)
5. Add driver field to `SwKit` struct
6. If the driver implements `IoDebugProvider`, add it to `collectIoDebug` in
   `state_provider.go` (debug points are collected per typed field)

### Working with Shelly Devices

- Gen 2+ devices use JSON-RPC over MQTT
- Status messages arrive on `<device_id>/status/<component>`
- RPC requests sent to `<device_id>/rpc`
- See `drivers/shelly/` for component abstractions (Switch, Input, etc.)
- Device discovery happens via MQTT announcements and status matching
- **Important**: For button inputs (PushEventEmitter), use `d_in` type in IO ID, not `push_event` (Shelly driver limitation)

### Testing Considerations

- Use `MockIoDriver` for unit tests that need IO
- Use `rpixeltest.New()` for a fake rpixel ring on loopback (see
  `rpixel_wiring_test.go`)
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

Both of these have been reviewed and deliberately left open. They are recorded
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
