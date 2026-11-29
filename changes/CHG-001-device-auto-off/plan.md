# CHG-001 — Auto off for switchable devices
Status: Draft
Revision: r2
Approved: None
Related: None
Blocked on: None
Planner: Claude Fable 5.2 (claude-fable-5-2)

## Understanding and intended outcome

Source: conversation with the user on 2026-11-29 (no `input.md`). CHG-002
(scheduled scene activation) was requested in the same message and is planned
separately; the two do not depend on each other. Both add a hardware-free
config preflight (see "Config"); whichever is implemented first introduces it
and the other extends it.

Explicit requirements:

- Every device that can be switched on (light, power socket, …) can have an
  auto-off period.
- When the period is defined, switching the device on starts a timer; when it
  expires the device is switched off.
- The timer is disabled or reset when the device is switched off, or switched
  on again.
- The setting lives in the config, aligned with the current config structure.
- The setting is present at all levels (TUI, web UI given as examples).

Planner's interpretation (not stated by the user):

- "Switchable devices" are Light, DimmableLight, ColorLight and Outlet. Scenes
  and buttons are excluded (Q2).
- "Switched on" includes switch-ons that swkit did not command: a Shelly's own
  wall switch, Wago local logic, another controller. Otherwise a light switched
  on at the wall would never auto-off. So the timer follows the *observed*
  state as well as swkit's own commands (Q3).
- "Switched on again" means an on command to a device that is already on: it
  restarts the full period.
- "All levels" means: config file, both config editors (TUI and web), and the
  live views (TUI dashboard, diagnostics web UI, control web UI, control JSON
  API, Presto panel, AI agent tools).

Intended outcome and its limits (the guarantee swkit can actually give):

- **Commanded through swkit** (HomeKit, button, scene, web, TUI, agent): the
  off command is issued N seconds after the last accepted on command. This
  does not depend on driver readback.
- **Switched on elsewhere**: the off command is issued N seconds after swkit
  first *observes* the device on. That lags the real switch-on by the driver's
  reporting delay: none for GPIO/MCP23017, an MQTT push for Shelly, one poll
  interval for Wago, up to its 20 s cache for Grenton.
- An off-then-on outside swkit that happens entirely between two observations
  looks like "still on": the running timer continues from the first switch-on.
- If the off command cannot be delivered, swkit keeps retrying and shows the
  device as overdue; it never silently gives up.
- Running timers are not persisted. After a restart or reload a device found
  on gets a fresh full period.

## Open topics and uncertainty

| ID | Topic | Recommendation or next action | Owner | Blocks | State / resolution |
| --- | --- | --- | --- | --- | --- |
| Q1 | Config field name and unit | `AutoOffSeconds` (int, seconds, omitted when 0), matching `ToggleTimeoutSeconds` and `IdleTimeoutSeconds`. Editors accept and show durations such as `30m`. Alternative: a duration string `"AutoOff": "30m"` (reads better by hand, but no existing device field is a duration string). | User | Config shape, all steps | Assumed: `AutoOffSeconds` |
| Q2 | Which devices get it | Light, DimmableLight, ColorLight, Outlet. Not scenes (they have `ToggleTimeoutSeconds` and `after:` steps), not buttons. | User | Scope | Assumed |
| Q3 | Devices switched on outside swkit | Start the timer for them too, from the moment swkit observes the device on, with the limits stated above. | User | Runtime design | Assumed: yes |
| Q4 | Does changing brightness or colour of a light that is on restart the timer? | Yes: it shows someone is using the light. It never starts a timer on a light that is off. | User | Dimmable/Color light behaviour, AC4 | Assumed: yes |
| Q5 | Maximum period | 86400 s (24 h), the ceiling already used for `ToggleTimeoutSeconds` and scene step delays. | User | Validation | Assumed: 24 h |
| Q6 | Interaction with timed control (`set_for`: "set for N seconds, then revert") | Auto-off is a hard upper bound: when it switches a device off it also cancels that device's pending `set_for` revert, so the revert cannot switch it back on. A `set_for` *off* whose revert switches the device back on starts a fresh auto-off period like any switch-on. Expected histories are in AC8. | User | `timedController` change, AC8 | Assumed (R1-F3) |
| Q7 | Presto panel | Include a read-only "off in 12m" on the device detail screen in this change. It is a separate deployment (`presto/deploy.sh`) and can be dropped to a follow-up without affecting the rest. | User | Step 10 only | Assumed: include |
| Q8 | One-off override from the UI ("keep on this time", "cancel timer") | Not in this change. Workaround: switch on again to restart the period. Can be a follow-up change. | User | Nothing | Assumed: excluded |
| Q9 | ColorLights in the config editors | Neither editor can edit ColorLights today (they are not part of `app.EditableConfig`), and no built-in driver currently provides an RGBW output, so a ColorLight cannot be set up from a real config at all. The field and runtime behaviour are added for uniformity and covered by constructor-level tests; editing stays by hand in `config.json`. Making ColorLights editable is a separate change. This is an exception to "all levels". | User | Editor scope, AC1/AC9 wording | Assumed (R1-F12) |
| Q10 | How long a driver reading that contradicts the last command is disbelieved | 30 s, one constant (`autoOffConfirmWindow`), chosen to exceed the slowest readback in the code: Grenton's 20 s state cache (`drivers/grentonio_driver.go:20`), the Wago poll interval and Shelly's MQTT round trip. Every way this can be wrong is benign: a period that starts up to 30 s late for an outside switch-on made right after a swkit off, or a redundant off write. Implementation confirms the Wago default poll interval is below 30 s; if a configured interval can exceed it, the window is derived from it. | Agent | Step 2 | Resolved in r2 (R1-F7) |
| Q11 | Two devices sharing one power output, with different periods | Allowed. Each has its own timer; the shorter one switches the shared output off and the other's timer is cancelled when it observes off. Preflight logs a warning naming both. | Agent | Nothing | Assumed (R1-F9) |
| Q12 | Standalone TUI binary (`cmd/tui`) | Auto-off runs there too: it is started by `Setup`, not by the daemon's services. If the standalone TUI and the daemon run against the same hardware, both issue the off; that is harmless (off is idempotent). | Agent | Step 5 | Assumed (R1-F10) |

## Proposed solution and scope

### Config

New optional field on `LightConfig`, `ColorLightConfig`, `DimmableLightConfig`
and `OutletConfig`:

```json
{ "Name": "Bathroom fan", "DigitalOutName": "shelly|d_out|fan-1:0", "AutoOffSeconds": 1800 }
```

- `AutoOffSeconds int` with `json:",omitzero"`. `0` or absent: no auto-off
  (today's behaviour; existing configs are unchanged and nothing is armed
  until a period is configured).
- Valid range `0..app.MaxAutoOffSeconds` (86400), whole seconds.
- **Preflight (R1-F5).** Today `performReload` parses the JSON, tears the
  running instance down and only then runs `Setup`; a semantic error found in
  `Setup` leaves the controller with no active config
  (`cmd/app/main.go:118-141`). The range check therefore goes into a new
  hardware-free `(*SwKit).Preflight() error` that touches no driver. It is
  called (a) by `performReload` after parsing and *before* stopping anything,
  so an invalid hand edit keeps the old instance and its timers running and
  logs the offending device; (b) by `loadSwKit` and `cmd/tui` before `Setup`;
  (c) at the top of `Setup`, for direct callers. `app.ValidateEditableConfig`
  uses the same range function for the three editable types.
- `LightEditConfig`, `DimmableLightEditConfig` and `OutletEditConfig` gain the
  field and `SwKitConfigProvider` maps it both ways. `saveConfigLocked`
  rebuilds device configs from the editable config
  (`config_provider.go:207-241`), so without that mapping any editor save
  would erase the field. ColorLights are not rebuilt on save, so a hand-set
  value survives.
- **Shared input grammar (R1-F13)**: `app.ParseAutoOff(text) (seconds int,
  err error)` and its JavaScript twin in `schema.js`. Accepted: empty or `0`
  (never); a non-negative integer (seconds); a Go duration made of `h`, `m`,
  `s` units with whole seconds (`30m`, `1h30m`, `90s`). Rejected with a
  message, never clamped or truncated: fractions and sub-second units
  (`1.5m`, `500ms`), negatives, anything over 24 h, anything else. Display
  uses `app.FormatStepDelay`. On invalid input an editor keeps the previous
  value, shows the error next to the field, and keeps the typed text for
  correction.

### Runtime: `autoOffController` (new `auto_off.go`)

Owned by `SwKit`, one per instance, created in `Setup`, stopped in `Close`.
One entry per device with `AutoOffSeconds > 0`, **keyed by the device object,
not its name** (R1-F9: names are not guaranteed unique across device types at
runtime). Unconfigured devices have no entry and behave exactly as today.

Each device type gets three internal methods, used only by the controller:
`powerWrite(on bool) error` (today's `SetValue` body, returning the driver
error instead of dropping it), `rawPowerState() (bool, error)` (the driver's
own reading; for an analog-only dimmable light the raw analog level, not the
optimistic `readLevel`), and the existing `Name()`.

**Entry state**: `idle`, `armed(deadline)`, or `offPending(nextRetry)`; plus a
generation counter, the last commanded state with its time, and a per-entry
command mutex `cmdMu`.

**Ordering (R1-F1).** For a configured device, every power write and its timer
transition happen under that entry's `cmdMu`:

- `SetValue(on)` on the device becomes
  `entry.command(on, func() error { return powerWrite(on) })`: lock `cmdMu`;
  bump the generation; run the write; then, under the controller mutex, arm
  (on) or go idle (off) and record the commanded state; unlock. An accepted on
  command renews the period even when the write is a no-op (analog-only light
  already on).
- Expiry: lock `cmdMu`; under the controller mutex check that the entry is
  still `armed` with the generation the timer was created for and that the
  controller is not closed, otherwise return; run `powerWrite(false)`; record
  the result (see failure handling); unlock.

So a newer command either completes first, and the stale expiry sees a new
generation and does nothing, or waits for the expiry's off and then applies on
top of it. `cmdMu` is per device and is the only lock held across a driver
call; the controller-wide mutex and `SwKitProvider.mu` never are. Lock order:
`entry.cmdMu` → `DimmableLight.cmdMu` → controller mutex. A wedged driver
call blocks further commands to that one device only.

**Command mapping (R1-F8).**

| Call | Effect on the entry |
| --- | --- |
| `SetValue(true)`, `Toggle` resolving to on | `command(on)`: arm or restart |
| `SetValue(false)`, `Toggle` resolving to off | `command(off)`: idle |
| `SetBrightness` on a light with a digital output; ColorLight brightness/hue/saturation | `touch`: restart only if `armed` (Q4) |
| `SetBrightness` on an analog-only light, target at the native minimum | `command(off)` |
| `SetBrightness` on an analog-only light, target above minimum, light currently off | `command(on)` |
| `SetBrightness` on an analog-only light, target above minimum, light currently on | `touch` |

A rejected write (driver error) changes nothing in the entry, except an expiry
write (below).

**Observation (R1-F6, R1-F10).** `Setup` starts one observer goroutine bound
to the `Setup` context; it does not use the sync ticker, `Device.Sync` or
HomeKit, so it works with HomeKit disabled or absent and in `cmd/tui`. Every
second it starts, for each entry that has no read outstanding, one goroutine
that calls `rawPowerState()` and reports back. At most one read is ever
outstanding per device, so a slow driver delays only its own device. Reload
and shutdown never wait for a read: the loop exits on cancel, and a read that
returns afterwards is discarded.

A result is applied under the controller mutex only if the entry's generation
is unchanged since the read started (a reading that overlaps a command is
dropped):

- read error → no change in any state;
- contradicts the last commanded state and that command is younger than
  `autoOffConfirmWindow` (Q10) → ignored;
- on, entry `idle` → `armed` with a full period (outside switch-on, or first
  sight after start/reload);
- off, entry `armed` → `idle`;
- off, entry `offPending` → `idle` (confirmed).

**Failed or unconfirmed off (R1-F4).** After the expiry write the entry is
`offPending`, whether the write returned an error or not, and stays there
until a read confirms off or a newer command supersedes it. While it is
`offPending`, the off write is repeated every `autoOffRetryInterval` (30 s)
under the same `cmdMu`/generation rules. Read errors do not clear it (a
Shelly output keeps returning its last write error from `GetState` until a
later write succeeds, `drivers/shelly/shelly_device.go`). The first failure
is logged at Warn with the device name, later ones at most once per 10 min,
and recovery once. The device is reported as overdue (see "State and API").
Consequence stated for the user: a device switched on at the wall during the
seconds between an auto-off and its confirmation may be switched off once
more by the retry.

**Timed control (R1-F3).** `timedController` gets two small changes: a
`Cancel(dev)` that drops a pending revert, called by the auto-off expiry under
the entry's `cmdMu`; and a generation check in its timer callback, so a
callback superseded by a newer `SetValueFor` cannot delete or act for the
replacement entry (today it deletes by name unconditionally,
`timed_control.go:66-72`). Its reverts still go through `SetValue`, so they
arm or cancel auto-off like any other command.

**Shutdown and reload (R1-F2).** `Close` marks the controller closed under its
mutex, cancels all timers and the observer, then waits for expiry or retry
writes that already passed the closed check, up to `autoOffCloseWait` (5 s,
above Grenton's 4.5 s HTTP timeout). After `Close` returns within that bound,
no auto-off write from the old instance can start or be in progress, and
`SwKit.Close` closes the drivers only afterwards. If a driver call is wedged
beyond the bound, `Close` logs and proceeds; that write is an off for a device
whose period had expired, and the case falls under CLAUDE.md accepted issue 2
(a blocked driver call cannot be interrupted).

Timers use an injectable `afterFunc` and `now`, as `timedController` and
`Scene` do.

### State and API (R1-F11)

`app.DeviceState` gains `AutoOffSeconds int`, `AutoOffAt time.Time` and
`AutoOffOverdue bool`. The state provider resolves the controller and device
pointers under `p.mu` and reads the entry status after releasing it.

| JSON field (control `/api/devices`, diagnostics `/api/state`) | Present when | Value |
| --- | --- | --- |
| `auto_off_seconds` | a period is configured, whatever the device state | the period |
| `auto_off_in_ms` | a timer is running (`armed`) | remaining time, at least 1 |
| `auto_off_overdue` | the off is pending or being retried | `true` |

Relative time, like `last_event_age_ms`, because client clocks are not the
controller's. Additive: the API version in `/api/info` is unchanged, and
clients treat missing fields as "no auto-off" (an older controller, or a
newer Presto against an older controller). Clients hide the countdown while
the device has a pending power command, an unknown state (`state_error`) or
stale polls, and show "auto-off overdue" instead of a zero. Both agent tool
serializers (`agent/tools_info.go`, `agent/tools_device.go`) and both server
response types carry the fields.

### UI

| Surface | Change |
| --- | --- |
| TUI config editor (`ui/tui/config_editor.go`) | "Auto off" text field on Light, DimmableLight, Outlet, using the shared grammar. |
| Web config editor (`server/web_static/schema.js`) | Same field on the same three panels, same grammar and messages. |
| TUI dashboard (`ui/tui/tui.go`) | Remaining time or "overdue" next to devices; configured period in the device detail. Works in the daemon's SSH TUI and in `cmd/tui`. |
| Diagnostics web UI (`server/web_static/app.js`) | Same, on the device rows. |
| Control web UI (`control.js`, `control.css`) | "off in 12m" on the tile/row in all three styles, counted down locally between polls. |
| Presto (`presto/src`) | Remaining time on the device detail screen; mock server and model test updated (Q7). |
| AI agent tools | `list_devices` and `get_device_state` report period, remaining time and overdue. |

### Rollout and rollback (R1-F14)

- Upgrade: nothing changes until a period is configured. A configured timer
  takes effect at the next start or reload; devices already on get a full
  period from then.
- Rollback to an older binary: it ignores `AutoOffSeconds` (no enforcement)
  and any save from its editors rewrites the config without the field. The
  provider already writes a timestamped backup next to the config on every
  save (`config_provider.go:299-318`); restore from it after rolling forward.
  The daemon and the standalone TUI binary should be upgraded together.
  README documents this.

### Exclusions

- No HomeKit representation (HomeKit has no auto-off characteristic for
  lightbulbs or outlets).
- No persistence of running timers across restart or reload.
- No per-activation override UI (Q8), no editor support for ColorLights (Q9),
  no auto-off for scenes (Q2).
- No deadlines pushed into driver interfaces; a wedged driver call is handled
  as described, not eliminated.
- `timedController` changes are limited to the two listed above.

### Alternatives considered

- **Reuse `timedController`.** It restores a captured prior state after one
  explicit call; auto-off is a standing per-device rule driven by observed
  state. They stay separate and meet at `SetValue` and `Cancel`.
- **Command path only (no observation).** Wall-switch and other-controller
  switch-ons would never time out, and a restart would leave lights on.
- **Observation only (no command hooks).** Cannot see "switched on again"
  while already on, and reacts late.
- **Post-write notification hooks instead of routing the write through the
  entry (r1).** Rejected after review R1-F1: without a shared ordering a
  superseded expiry could switch off a device that was just switched on.
- **Observation on the sync ticker (r1).** Rejected after R1-F6/R1-F10: one
  slow read would stall HomeKit sync and reload, and `cmd/tui` has no ticker.
- **Hook through `DigitalOutput.SetOnStateUpdate`.** A single callback slot
  already used by HomeKit, and not every driver supports it.

## Implementation steps and dependencies

Each step compiles and passes tests on its own.

1. **Config, grammar, preflight.** `AutoOffSeconds` on the four device config
   structs and three edit configs; `app.MaxAutoOffSeconds`, the range check,
   `app.ParseAutoOff`; `(*SwKit).Preflight` and its three call sites; config
   provider mapping both ways.
2. **Test fakes.** Concurrency-safe fake `DigitalOutput`, `AnalogOutput` and
   `RgbwOutput` with scriptable lag, errors and blocking, for the controller
   and device tests (the mock driver's output is an unsynchronised bool and
   has no RGBW output).
3. **Controller.** `auto_off.go` as specified, with fake clock tests; confirm
   the Wago poll interval for Q10.
4. **Devices.** `powerWrite`/`rawPowerState` and the `command`/`touch`
   routing on Light, Outlet, ColorLight, DimmableLight (digital and
   analog-only paths); `timedController` `Cancel` and generation check.
5. **Wiring.** `Setup` registers entries and starts the observer; `Close`
   order (controller, scenes, drivers); `cmd/app` and `cmd/tui` call
   `Preflight`.
6. **State and APIs.** `DeviceState` fields, state provider, control API and
   `/api/state` JSON.
7. **Config editors.** TUI fields and web editor panels with the shared
   grammar.
8. **Live views.** TUI dashboard, diagnostics UI, control UI countdown.
9. **Agent tools.**
10. **Presto** (Q7): `model.py`/`ui.py`, `sim/mock_swkit.py`,
    `sim/test_model.py`, `mp_check`.
11. **Docs.** CLAUDE.md (device types, control API fields, preflight),
    README config reference and rollout notes.

Dependencies: none outside the repository; no new Go modules.

## Acceptance and verification

Verifier is the implementing agent unless stated. Go tests run with `-race`.

- AC1: A config with `"AutoOffSeconds": N` on a Light, DimmableLight or Outlet
  loads through `Setup` on the mock driver; a ColorLight built with injected
  outputs accepts it; without the field behaviour is unchanged. A negative
  value or one above 86400 on any of the four types fails `Preflight` with a
  message naming the device, and fails editor validation for the three
  editable types. — unit tests.
- AC2: `performReload` with an out-of-range hand-edited value keeps the old
  instance running, its timers armed, and logs the device. — test around
  `performReload` (or the extracted preflight step) with the mock driver.
- AC3: `SetValue(true)` switches the device off N seconds later; switching it
  off before expiry cancels the timer and nothing is written at the old
  deadline. — fake clock tests per device type.
- AC4: An on command to a device that is on restarts the full period,
  including the analog-only no-op case; brightness/colour change restarts it
  only when on; analog-only brightness to minimum cancels it and from off to a
  positive level starts it; a rejected write changes nothing. — unit tests.
- AC5: Ordering: with the expiry held at a barrier just before its write, a
  newer on command (and separately a newer off) wins: the final output matches
  the newer command and, for on, a full new period is armed. A read started
  before a command and finishing after it is discarded. — barrier tests.
- AC6: Outside switch-on arms from the first observation; outside switch-off
  cancels; a contradicting reading inside the confirm window is ignored and
  honoured after it; a period shorter than the readback lag still issues its
  off at N seconds and is confirmed later; an outside off/on between two
  observations keeps the original deadline. — tests with a lagging fake.
- AC7: Failed off: the first off write fails and reads keep returning the
  write error; the off is retried every 30 s until one succeeds and a read
  confirms off; the device reports overdue meanwhile; a newer command during
  retries supersedes them. Separately: an accepted off with no readback is
  retried and stays overdue. — fake clock tests.
- AC8: Timed control and auto-off (A = auto-off period, T = `set_for`
  duration), expected output history:

  | Start | Call | A vs T | History |
  | --- | --- | --- | --- |
  | off | `set_for(on, T)` | T < A | on at 0, off at T (revert), nothing at A |
  | off | `set_for(on, T)` | A < T | on at 0, off at A, nothing at T |
  | on | `set_for(on, T)` | A < T | off at A, nothing at T (revert to on cancelled) |
  | on | `set_for(on, T)` | T < A | stays on; the revert to on at T is an on command and restarts the period: off at T + A |
  | on | `set_for(off, T)` | any | off at 0, on at T, off at T + A |
  | off | `set_for(on, T)`, again at t1 < T | T < A | off at t1 + T |

  — table-driven fake clock test.
- AC9: `Close` with a callback queued, and with an expiry write in progress on
  a blocking fake: after `Close` returns no further write starts; a write
  blocked past 5 s does not stop `Close`; a device found on after reload gets
  a new full period. — unit tests.
- AC10: A read that blocks on one device does not delay observation or expiry
  of another, and does not delay `Close`. — unit test.
- AC11: Two devices with the same name in different lists, and two devices on
  one output, do not affect each other's timer or reported state beyond Q11.
  — unit test.
- AC12: Editors: saving from the TUI editor and the web editor persists the
  value; clearing it removes the field; malformed, fractional and
  out-of-range input is rejected with the previous value kept; both
  boundaries accepted; an unrelated save from the TUI, the web config editor
  and the Scene Studio keeps the field; a hand-set ColorLight value survives a
  save. — config provider, server and TUI tests; Scene Studio and web editor
  round trip checked in a browser by the agent.
- AC13: `/api/devices` and `/api/state` follow the presence table for
  unconfigured, configured-idle, armed and overdue; both agent tools report
  the fields; Presto model test passes with and without the fields. — handler,
  agent and `presto/sim` tests.
- AC14: `auto_off` runs in `cmd/tui` and in the daemon without a HomeKit PIN:
  startup observation and an outside switch-on arm the timer. — test on
  `Setup` with the mock driver and no HomeKit.
- AC15: `go test -race ./...`, `go vet ./...` and the `presto/sim` checks
  pass.
- AC16: On real hardware, a Shelly output and a Wago output each switch off
  after the period when switched on from HomeKit, from a button and from the
  device's own wall switch. — user, on site; cannot be verified by the agent.
- AC17: TUI editor, web editor, TUI dashboard, diagnostics UI, control UI
  (three styles) and Presto simulator show the field, countdown and overdue
  state legibly. — agent via screenshots/simulator, user confirms.
