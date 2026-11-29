# CHG-001 — Auto off for switchable devices
Status: Draft
Revision: r1
Approved: None
Related: None
Blocked on: None
Planner: Claude Fable 5.2 (claude-fable-5-2)

## Understanding and intended outcome

Source: conversation with the user on 2026-11-29 (no `input.md`). CHG-002
(scheduled scene activation) was requested in the same message and is planned
separately; the two do not depend on each other.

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
  on at the wall would never auto-off, which defeats the feature. So the timer
  follows the *observed* state as well as swkit's own commands.
- "Switched on again" means an explicit on command to a device that is already
  on: it restarts the full period.
- "All levels" means: config file, both config editors (TUI and web), and the
  live views (TUI dashboard, diagnostics web UI, control web UI, control JSON
  API, Presto panel, AI agent tools) show the setting and the running
  countdown.

Intended outcome: a device with `AutoOffSeconds` set never stays on longer than
that period after its last switch-on, whoever switched it on, and every UI
shows that it will switch off and when.

## Open topics and uncertainty

| ID | Topic | Recommendation or next action | Owner | Blocks | State / resolution |
| --- | --- | --- | --- | --- | --- |
| Q1 | Config field name and unit | `AutoOffSeconds` (int, seconds, omitted when 0), matching `ToggleTimeoutSeconds` and `IdleTimeoutSeconds`. Editors accept and show durations such as `30m`. Alternative: a duration string `"AutoOff": "30m"` (reads better by hand, but no existing device field is a duration string). | User | Config shape, all steps | Assumed: `AutoOffSeconds` |
| Q2 | Which devices get it | Light, DimmableLight, ColorLight, Outlet. Not scenes (they have `ToggleTimeoutSeconds` and `after:` steps), not buttons. | User | Scope | Assumed |
| Q3 | Devices switched on outside swkit (wall switch on a Shelly, Wago logic) | Start the timer for them too, from the moment swkit observes the device on. Also means: after a restart or config reload, a device found on gets a fresh full period (timers are not persisted). | User | Runtime design | Assumed: yes |
| Q4 | Does changing brightness of a light that is on restart the timer? | Yes: it shows someone is using the light. It never starts a timer on a light that is off. | User | Dimmable/Color light behaviour, AC4 | Assumed: yes |
| Q5 | Maximum period | 86400 s (24 h), the ceiling already used for `ToggleTimeoutSeconds` and scene step delays. | User | Validation | Assumed: 24 h |
| Q6 | Interaction with the existing timed control (`set_for`: "on for N seconds, then revert") | Auto-off is a hard upper bound. `set_for` on for longer than the auto-off period is cut short by auto-off. No special casing. | User | AC8 | Assumed |
| Q7 | Presto panel | Include a read-only "off in 12m" on the device detail screen in this change. It is a separate deployment (`presto/deploy.sh`), so it can be dropped to a follow-up without affecting the rest. | User | Step 9 only | Assumed: include |
| Q8 | One-off override from the UI ("keep on this time", "cancel timer") | Not in this change. Workaround: switch on again to restart the period. Can be a follow-up change. | User | Nothing | Assumed: excluded |
| Q9 | ColorLights are not editable in either config editor today (they are not part of `app.EditableConfig`) | Support the field at runtime and in the live views; it is set by hand in `config.json`, like every other ColorLight field. Making ColorLights editable is a separate change. | User | Editor scope | Assumed |
| Q10 | How long to distrust a driver reading that contradicts a command just sent (Shelly answers over MQTT, Wago on its next poll) | 10 s fixed constant. To be confirmed against the Wago poll interval and Shelly health timeouts during implementation; a wrong value only delays or repeats an off command, it cannot leave a light on for good. | Agent | Step 2 | Assumed |

## Proposed solution and scope

### Config

New optional field on `LightConfig`, `ColorLightConfig`, `DimmableLightConfig`
and `OutletConfig`:

```json
{ "Name": "Bathroom fan", "DigitalOutName": "shelly|d_out|fan-1:0", "AutoOffSeconds": 1800 }
```

- `AutoOffSeconds int` with `json:",omitzero"`. `0` or absent: no auto-off
  (today's behaviour, so existing configs are unchanged).
- Valid range `0..app.MaxAutoOffSeconds` (86400). Out of range is a config
  error at `SwKit.Setup` and in `app.ValidateEditableConfig`, through one
  shared check.
- `LightEditConfig`, `DimmableLightEditConfig` and `OutletEditConfig` gain the
  same field, and `SwKitConfigProvider` maps it both ways.
  `saveConfigLocked` rebuilds device configs from the editable config, so a
  field missing from that mapping would be erased by the next save from any
  editor; the mapping is therefore part of the minimum change, not an extra.

### Runtime: `autoOffController` (new `auto_off.go`)

Owned by `SwKit`, one per instance, created in `Setup` and closed in `Close`,
like `timedController`. One entry per device with `AutoOffSeconds > 0`.

Each entry holds: the device (`Controllable` + `Stateful`), the period, the
armed deadline and its timer, a generation counter, and the last *commanded*
state with a "trust until" time.

Inputs:

1. **Commands.** Each of the four device types gets an optional
   `onCommand func(on bool)` and `onTouch func()` hook (nil when auto-off is
   not configured, so unconfigured devices behave exactly as today). The hook
   is set by `SwKit.Setup`. It is called after a successful output write:
   - `SetValue(true)` (HomeKit, buttons, scenes, web, TUI, agent, `set_for`,
     and `Toggle` resolving to on) → `Commanded(on)`: arm, or restart if armed.
   - `SetValue(false)` / toggle to off → `Commanded(off)`: disarm.
   - Brightness and colour changes (`SetBrightness`, ColorLight HomeKit
     brightness/hue/saturation) → `Touch`: restart only if already armed (Q4).
   - Analog-only dimmable light: `setAnalogOnlyLocked` reports on/off; a
     `SetBrightness` that takes the level across the on threshold is picked up
     by observation on the next tick.
2. **Observation.** `StartTicker` calls `autoOff.Observe()` on every tick
   (default 330 ms), independent of `Device.Sync` (which returns early for
   devices with HomeKit disabled). For each entry it reads `GetState()`:
   - read error → ignore this tick (unknown is never treated as off);
   - on and not armed → arm (external switch-on, or first sight after
     start/reload);
   - off and armed → disarm.
   A reading that contradicts the last commanded state is ignored until the
   driver agrees or the trust window (Q10) ends. Without this, the stale "off"
   that a Shelly or Wago output still reports just after an on command would
   cancel the timer, and the stale "on" just after the auto-off would re-arm
   it.
3. **Expiry.** The timer callback re-checks its generation under the
   controller mutex, marks the entry disarmed, records "commanded off", releases
   the mutex, then calls `dev.SetValue(false)`. The mutex is never held across
   a driver call (see CLAUDE.md, accepted issue 2). If the off command does not
   take effect, observation sees the device still on once the trust window
   ends and arms a new full period, so the off is retried rather than given up.

Other properties:

- `Remaining(name)` returns the armed deadline for the state provider.
- `Close` cancels every timer; a callback that already fired sees a closed
  controller and does nothing. `performReload` already closes the old `SwKit`
  before building the new one.
- Timers use `time.AfterFunc` behind an injectable `afterFunc` and `now`, as
  `timedController` and `Scene` do, so tests are deterministic.
- Known small race, accepted: an on command landing in the instant between
  the expiry check and its off write may be followed by that off; the next on
  command works normally.

### State and API

- `app.DeviceState`: `AutoOffSeconds int` (configured period) and
  `AutoOffAt time.Time` (zero when no timer is running).
- Control JSON API (`GET <endpoint>/api/devices`): `auto_off_seconds` and
  `auto_off_in_ms`, both omitted when unset. Remaining time is sent as a
  relative value, like `last_event_age_ms`, because client clocks (browser,
  Presto without RTC) are not the controller's clock. Additive, so the API
  version in `/api/info` does not change.
- Diagnostics `/api/state` device JSON: the same two fields.

### UI

| Surface | Change |
| --- | --- |
| TUI config editor (`ui/tui/config_editor.go`) | "Auto off" text field on Light, DimmableLight, Outlet. Accepts `30m`, `1h30m`, `90s` or plain seconds; empty or `0` = never. Shown with `app.FormatStepDelay`. |
| Web config editor (`server/web_static/schema.js`) | Same field on the same three panels, same input rules, client-side range message matching the server's. |
| TUI dashboard (`ui/tui/tui.go`) | Remaining time next to devices with a running timer; configured period in the device detail. |
| Diagnostics web UI (`server/web_static/app.js`) | Same, on the device rows. |
| Control web UI (`control.js`, `control.css`) | "off in 12m" on the tile/row in all three styles, counted down locally between polls. |
| Presto (`presto/src`) | Remaining time on the device detail screen; mock server and model test updated (Q7). |
| AI agent (`agent/tools_info.go`, `tools_device.go`) | `list_devices` and `get_device_state` report the period and remaining time. |

### Exclusions

- No HomeKit representation (HomeKit has no auto-off characteristic for
  lightbulbs or outlets).
- No persistence of running timers across restart or reload (Q3 covers what
  happens instead).
- No per-activation override UI (Q8), no editor support for ColorLights (Q9),
  no auto-off for scenes (Q2).
- No change to `set_for` / `timedController` behaviour (Q6).

### Alternatives considered

- **Reuse `timedController`.** It restores a captured prior state after one
  explicit call; auto-off is a standing per-device rule driven by observed
  state. Folding both into one type would complicate both; they stay separate
  and compose through `SetValue`.
- **Command path only (no observation).** Simpler, but wall-switch and
  other-controller switch-ons would never time out, and a restart would leave
  lights on for good.
- **Observation only (no command hooks).** Cannot see "switched on again"
  while already on, and reacts one tick late.
- **Hook through `DigitalOutput.SetOnStateUpdate`.** That is a single callback
  slot already used by HomeKit, and not every driver supports it.

## Implementation steps and dependencies

Each step compiles and passes tests on its own.

1. **Config and validation.** Add `AutoOffSeconds` to the four device config
   structs and the three edit configs; `app.MaxAutoOffSeconds` and a shared
   range check used by `ValidateEditableConfig` and `SwKit.Setup`; config
   provider mapping in both directions. Tests: round trip through
   `SaveConfig` keeps the value and omits it when 0; revision changes when it
   changes; out-of-range rejected in both places.
2. **Controller.** `auto_off.go` with `autoOffController` as described, plus
   `auto_off_test.go` on a fake clock. Confirm Q10 against the Wago and Shelly
   drivers.
3. **Device hooks.** `onCommand`/`onTouch` on Light, Outlet, ColorLight,
   DimmableLight (digital and analog-only paths). Tests per device type with
   the mock driver.
4. **Wiring.** `SwKit.Setup` registers configured devices and sets hooks;
   `StartTicker` calls `Observe`; `Close` closes the controller. Test: an
   end-to-end `SwKit` built on the mock driver switches a light off after the
   period and after an external switch-on.
5. **State and APIs.** `DeviceState` fields, state provider (deadline read
   outside `p.mu`'s driver-call rules, following `GetState`), control API and
   `/api/state` JSON. Tests for both handlers.
6. **Config editors.** TUI fields (field counts, load/commit, render,
   validation message) and web editor panels. TUI editor tests.
7. **Live views.** TUI dashboard, diagnostics UI, control UI countdown.
8. **Agent tools.** Add the fields to the tool results; adjust tests.
9. **Presto** (Q7). `model.py`/`ui.py`, `sim/mock_swkit.py`,
   `sim/test_model.py`, `mp_check`.
10. **Docs.** CLAUDE.md (device types, control API fields), README config
    reference.

Dependencies: none outside the repository; no new Go modules.

## Acceptance and verification

Verifier is the implementing agent unless stated; AC12 and AC13 need the user.

- AC1: A config with `"AutoOffSeconds": N` on a Light, DimmableLight,
  ColorLight or Outlet loads; without the field behaviour is unchanged; a
  negative value or one above 86400 fails `Setup` and editor validation with a
  message naming the device. — unit tests.
- AC2: Switching a configured device on through `SetValue(true)` switches it
  off N seconds later. — controller and device tests on a fake clock.
- AC3: Switching it off before expiry cancels the timer; nothing is written at
  the old deadline. — unit test.
- AC4: An on command, or a brightness change, to a device that is on restarts
  the full period; a brightness change to a device that is off starts nothing.
  — unit tests.
- AC5: A device switched on behind swkit's back (mock driver state changed
  directly) is switched off N seconds after the tick that first sees it on;
  one switched off behind its back has its timer cancelled. — unit test.
- AC6: A stale reading inside the trust window neither cancels a fresh timer
  nor re-arms after expiry; after the window a device still on is retried. —
  unit test with a mock output that lags.
- AC7: `SwKit.Close` (and so config reload) cancels all timers; a device found
  on after reload gets a new full period. — unit test.
- AC8: `set_for` on a configured device: revert and auto-off both work, the
  earlier one wins, no panic or double timer. — unit test.
- AC9: Saving from the TUI editor and from the web editor persists the value;
  saving an unrelated edit does not drop it; ColorLight values set by hand
  survive a save. — config provider and editor tests.
- AC10: `/api/devices` and `/api/state` report the period and a decreasing
  remaining time while a timer runs, and omit both otherwise. — handler tests.
- AC11: `go test ./...`, `go vet ./...` and `presto/sim` checks pass.
- AC12: On real hardware, a Shelly output and a Wago output each switch off
  after the period when switched on from HomeKit, from a button and from the
  device's own wall switch. — user, on site; cannot be verified by the agent.
- AC13: TUI editor, web editor, TUI dashboard, diagnostics UI, control UI
  (three styles) and Presto simulator show the field and countdown legibly. —
  agent via screenshots/simulator, user confirms.
