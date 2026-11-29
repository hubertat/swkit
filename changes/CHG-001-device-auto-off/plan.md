# CHG-001 — Auto off for switchable devices
Status: Draft
Revision: r4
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
| Q4 | Does changing brightness or colour of a light restart the timer? | Yes while a timer is running: it shows someone is using the light. It never starts a timer on a light that is off, and does not rescue a light whose off is already overdue. | User | Dimmable/Color light behaviour, AC4 | Assumed |
| Q5 | Maximum period | 86400 s (24 h), the ceiling already used for `ToggleTimeoutSeconds` and scene step delays. | User | Validation | Assumed: 24 h |
| Q6 | Interaction with timed control (`set_for`: "set for N seconds, then revert") | Auto-off is a hard upper bound: when it switches a device off it also cancels that device's pending `set_for` revert, so the revert cannot switch it back on. A revert that switches a device on is an ordinary switch-on and starts a fresh period. Expected histories are in AC8. | User | `timedController` rework, AC8 | Assumed (R1-F3, R2-F2) |
| Q7 | Presto panel | Include a read-only "off in 12m" on the device detail screen in this change. It is a separate deployment (`presto/deploy.sh`) and can be dropped to a follow-up without affecting the rest. | User | Step 10 only | Assumed: include |
| Q8 | One-off override from the UI ("keep on this time", "cancel timer") | Not in this change. Workaround: switch on again to restart the period. Can be a follow-up change. | User | Nothing | Assumed: excluded |
| Q9 | ColorLights in the config editors | Neither editor can edit ColorLights today (they are not part of `app.EditableConfig`), and no built-in driver currently provides an RGBW output, so a ColorLight cannot be set up from a real config at all. The field and runtime behaviour are added for uniformity and covered by constructor-level tests; editing stays by hand in `config.json`. Making ColorLights editable is a separate change. This is an exception to "all levels". | User | Editor scope, AC1/AC9 wording | Assumed (R1-F12) |
| Q10 | How long the controller trusts its own last accepted write over driver readings | 30 s, above the slowest readback in the code (Grenton's 20 s state cache, Shelly's MQTT round trip); for Wago `max(30 s, 2 × poll interval)`. Consequences: a period can start up to 30 s late for an outside switch-on made right after a swkit command, and confirmation of an off takes at least 30 s. | Agent | Step 3 | Resolved in r4 (R1-F7, R2-F3, R3-F1) |
| Q11 | Several devices on one power output; one load reachable through different outputs | Same output: one shared timer, shortest period, every device on that output takes part, warning at `Setup`. Different outputs for one physical load are not recognised as one; configure auto-off on one of them. | User | Entry model, AC11 | Assumed (R1-F9, R2-F8, R3-F5) |
| Q12 | Standalone TUI binary (`cmd/tui`) | Auto-off runs there too: it is started by `Setup`, not by the daemon's services. If the standalone TUI and the daemon run against the same hardware, both issue the off; that is harmless (off is idempotent). | Agent | Step 5 | Assumed (R1-F10) |
| Q13 | Reload while a write to a member device is stuck in a driver | `Close` waits up to 10 s for a write already inside a driver, then proceeds. That one write (on or off) may still reach the hardware after the new instance started, as any in-flight command can today; everything queued behind it is refused. The alternative, waiting without limit, would let one wedged driver block config reload. | User | "Shutdown and reload", AC9 | Assumed (R2-F4, R3-F6) |
| Q14 | Very short periods on Grenton | A period below Grenton's 20 s state cache can have its first off skipped by the driver and delivered about 30 s late by the retry. No minimum period is enforced. | User | Nothing | Assumed (R2-F3) |
| Q15 | A driver that keeps reporting a wrong output state as healthy (e.g. a Shelly whose cached bit says off while the load is on and no status for that output arrives) | Out of reach for this change: auto-off believes healthy driver state like the rest of swkit. Detecting it needs per-output freshness from the drivers, which could be a follow-up change. | User | Nothing | Assumed (R3-F2) |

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

**What auto-off relies on.** It believes a driver's healthy reading of an
output the same way HomeKit, the control UI and every other part of swkit
already do. It adds protection against readings that are merely *late* (the
trust window below) and against writes that are rejected or lost (retries).
It cannot protect against a driver that keeps reporting a wrong state as
healthy; that limit is stated for the user as Q15.

**One entry per power output (R1-F9, R2-F8, R3-F5).** An entry exists for
every power output (the digital output, or the analog output of an
analog-only light) used by at least one device with `AutoOffSeconds > 0`.
Outputs are compared by the driver's canonical `String()`, never by device
name. **Every** device on that output is a member, configured or not, and all
their power writes go through the entry, so a switch-on through any of them
arms the timer. The entry's period is the shortest positive period among its
members; `Setup` logs a warning when an entry has more than one member (Q11).
Devices on outputs with no configured member are not registered and behave
exactly as today.

Limit: two devices that reach the same physical load through *different*
outputs (for example a Shelly light's `d_out` and the same light's `a_out`
used by a separate analog-only device) are not recognised as one load. Each
gets its own entry or none; configure auto-off on one of them (Q11).

Each device type gets internal methods used only by the controller:
`powerWrite(on bool) error` (today's `SetValue` body, returning the driver
error instead of dropping it) and `rawPowerState() (bool, error)` (the
driver's own reading; for an analog-only light the raw analog level, not the
optimistic `readLevel`).

**Locks.** `entry.slot` serialises everything that writes power to the
output or changes its timer: commands, expiry, retries, timed-control
operations. It is the only lock held across a driver call. The controller
mutex and `timedController.mu` are leaves: held only for short state changes,
never across a driver call or while waiting for a slot. Order: `entry.slot` →
`DimmableLight.cmdMu` → leaves.

**Entry state** (under the controller mutex): `idle`, `armed(deadline)` or
`offPending`; `timerGen`, which changes only when the deadline is set or
cleared; `writing`, `writeSeq` (bumped at the start and end of every power
write) and `trustUntil` (end of the trust window after the last accepted
write).

**Power write** (the shared core, called with the slot held):

1. One controller-mutex operation: if the controller is closed, refuse;
   otherwise set `writing`, bump `writeSeq`, and count the write as in flight
   for `Close` (R2-F4, R3-F6).
2. `powerWrite(on)` on the member device, outside the controller mutex.
3. One controller-mutex operation: clear `writing`, bump `writeSeq`, drop the
   in-flight count, and
   - rejected (driver error): nothing else changes; a running deadline or
     pending off stays as it was (R2-F1);
   - accepted on: `armed` with a full period and a new `timerGen` (also when
     the write was a no-op because the light was already on);
     `trustUntil = now + window`;
   - accepted off: `idle` for a command, `offPending` kept for an
     expiry/retry; `trustUntil = now + window`.

So the timer change and the write result are always published together
(R3-F3).

**Commands (R1-F1).** `SetValue(on)` on a member device: take the slot, do
the power write, release.

**Expiry.** The timer callback takes the slot, then in one controller-mutex
operation checks that the controller is open and the entry is still `armed`
with its `timerGen` and, if so, sets `offPending` and performs step 1 of the
power write (R3-F3); otherwise it returns. It then invalidates pending timed
reverts for all members (below), completes the off write, and releases the
slot. A newer command either took the slot first (the callback then sees a
different `timerGen` and does nothing) or waits for the off and applies on
top of it.

**Readings (R1-F7, R2-F1, R2-F3).** A reading is applied, in one
controller-mutex operation, only if no write to the entry is in progress,
`writeSeq` is unchanged since the read started, and the read started after
`trustUntil`. Until then the entry trusts its own last accepted write; this
is what makes a late or cached value harmless (Grenton serves a state up to
20 s old, Wago its last poll, Shelly its last report). The window is 30 s;
for Wago `max(30 s, 2 × poll interval)` (Q10). An applied reading:

| Reading | `idle` | `armed` | `offPending` |
| --- | --- | --- | --- |
| on | → `armed`, full period (outside switch-on; first sight after start/reload) | no change | retry the off now |
| off | no change | → `idle` | → `idle` (confirmed) |
| error | no change | no change | no change |

**Pending off (R1-F4, R2-F3, R3-F1).** After an accepted off write the entry
waits for the first reading taken after the trust window; that reading
decides: off ends it, on triggers one more off write and a new window. A
retry is therefore always followed by a full window in which a fresh reading
can confirm it, so retries cannot starve confirmation. If no reading can be
obtained (errors) for `autoOffRetryInterval` (30 s) after the window, or the
write itself was rejected, the off is written again after that interval.
A newer accepted command ends `offPending`. Logging: first failure at Warn
with the device name, then at most once per 10 min, and once on recovery.
The device reports "overdue" from the moment of expiry until confirmed.

**Command mapping (R1-F8, R2-F6, R3-F8).**

| Call | Effect on the entry |
| --- | --- |
| `SetValue(true)`, `Toggle` resolving to on | power write on |
| `SetValue(false)`, `Toggle` resolving to off | power write off |
| `SetBrightness` on an analog-only light, target at the native minimum | power write off |
| `SetBrightness` on an analog-only light, target above minimum, light currently off | power write on |
| Any other accepted brightness/colour change | `touch` |

`touch` (Q4): if the entry is `armed`, restart the full period; in any other
state do nothing. It never arms a light that is off or overdue. A light that
is on but has not been seen yet is armed by the observer within its next
pass, with a full period from then.

**Observation (R1-F6, R1-F10, R2-F5, R3-F7).** `Setup` starts the observer,
bound to the `Setup` context; it uses neither the sync ticker, `Device.Sync`
nor HomeKit. Entries are grouped by driver; each driver gets one reader
goroutine that reads its entries one after another, once per second. A slow
driver delays only its own devices. Reload and shutdown never wait for a
reader; a read that returns after cancel is discarded.

The observer is one more concurrent reader of driver output state, next to
the sync ticker, the state provider and HomeKit. Three driver read paths are
not safe for that today and are fixed as prerequisites, each with a focused
`-race` test: the mock driver's output state (no lock); Grenton's output
`state`/`refreshedAt`, written under `gateLock` during refresh but read
outside it (`drivers/grentonio_driver.go:42-50,182-240`); and Shelly output
`dev` pointers, assigned under `ioMu` during late device matching but read
without it (`drivers/shelly_driver.go`).

**No HomeKit (R2-F7).** `Light.Sync`, `Outlet.Sync` and `DimmableLight.Sync`
dereference HomeKit fields that exist only after `InitHk`; with no HomeKit
PIN configured and `DisableHomekit` false the daemon's first forced sync
panics today (`light.go:90`, `outlet.go:82`). They get the guard `ColorLight`
already has (return when the accessory is nil).

**Timed control (R1-F3, R2-F2, R3-F4, R3-F5).** For a device that is a member
of an entry, every `timedController` operation runs inside that entry's slot,
and its bookkeeping is keyed by the entry; for other devices it is keyed by
the device object and behaves as today. `tc.mu` only guards the map.

- `SetValueFor(dev, state, d)`: take the slot; read the prior state (or keep
  the revert target of a pending entry it replaces); power write; register
  the revert with a fresh token and start its timer; release. Prior-state
  capture, the write and the registration are thus ordered with expiries and
  with other timed requests on the same output, and the duration runs from
  the write, as today.
- Revert callback: take the slot; if its token is no longer the registered
  one, do nothing; otherwise remove it and do the power write; release.
- Expiry (already holding the slot): remove the entry's registered revert,
  whichever member created it.

A revert that lost the slot to an expiry finds its token gone and writes
nothing; one that won is an ordinary command (off → `idle`, on → a fresh
period) and the expiry behind it sees a changed `timerGen`. A `set_for` that
arrives while an expiry holds the slot runs after it, complete with its
revert. When a revert and an expiry are due at the same instant either order
is possible and both end consistently (AC8).

**Shutdown and reload (R1-F2, R2-F4, R3-F6).** `Close` marks the controller
closed, cancels timers and readers, then waits up to `autoOffCloseWait`
(10 s) for writes counted in flight. Admission and the in-flight count are
one controller-mutex operation (power write step 1), so after `Close` has
marked the controller closed no further write through an entry is admitted:
commands, reverts and retries queued behind a slow write are refused.
`SwKit.Close` closes drivers afterwards.

What remains, stated for approval (Q13): a write already inside a driver
when `Close` runs cannot be interrupted. If it is still running after 10 s
(a wedged driver, or Grenton calls queued on its shared gate), reload
proceeds and that one write, whether an on or an off, may reach the hardware
after the new instance has started. This is how every in-flight command
behaves at reload today (HomeKit, buttons, scene steps, timed reverts); the
change narrows it for member devices to the single write already inside the
driver, and does not remove it. Reload as a whole also still waits for the
sync ticker and driver `Close` (CLAUDE.md accepted issue 2).

Timers use an injectable `afterFunc` and `now`.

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
- `timedController` changes are limited to the rework described above; its
  behaviour for devices without auto-off is unchanged.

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
- **One reader goroutine per device, and "ignore only contradicting
  readings" (r2).** Replaced after R2-F3/R2-F5 by one reader per driver and
  by trusting the last accepted command for a fixed window: fewer states, no
  added concurrency inside a driver, and a stale cached value cannot confirm
  an off.
- **One timer per device on a shared output (r2).** Replaced after R2-F8 by
  one entry per output.
- **Retry on a fixed interval until a fresh reading confirms (r3).** Replaced
  after R3-F1: each accepted retry restarted the trust window, so with a slow
  poll no reading could ever qualify. Retries are now triggered by the first
  post-window reading.
- **Timed control beside the slot, with tokens claimed under it (r3).**
  Replaced after R3-F4 by running timed-control operations inside the slot.
- **Per-output freshness evidence from drivers (correlated Shelly status,
  timestamps).** Would close Q15 but means changing driver interfaces; left
  for a follow-up.
- **Hook through `DigitalOutput.SetOnStateUpdate`.** A single callback slot
  already used by HomeKit, and not every driver supports it.

## Implementation steps and dependencies

Each step compiles and passes tests on its own.

1. **Config, grammar, preflight.** `AutoOffSeconds` on the four device config
   structs and three edit configs; `app.MaxAutoOffSeconds`, the range check,
   `app.ParseAutoOff`; `(*SwKit).Preflight` and its call sites (ordered before
   any teardown in `performReload`); config provider mapping both ways.
2. **Prerequisites.** Nil-HomeKit guards in `Light`, `Outlet` and
   `DimmableLight` `Sync`; synchronised output state reads in the mock,
   Grenton and Shelly drivers, each with a focused `-race` test (concurrent
   refresh for Grenton, late matching for Shelly); concurrency-safe fake
   `DigitalOutput`, `AnalogOutput` and `RgbwOutput` with scriptable lag,
   cached-equality skipping, errors and blocking.
3. **Controller.** `auto_off.go` as specified, with fake clock tests; read the
   Wago poll interval for Q10.
4. **Timed control rework** (`timed_control.go`): operations inside the
   entry slot for member devices, entry/device keys, tokens, `tc.mu` never
   held across a device call.
5. **Devices and wiring.** `powerWrite`/`rawPowerState` and the
   `command`/`touch` routing on Light, Outlet, ColorLight, DimmableLight
   (digital and analog-only paths); `Setup` builds entries per output and
   starts the observer; `Close` order (controller, scenes, drivers).
6. **State and APIs.** `DeviceState` fields, state provider, control API and
   `/api/state` JSON.
7. **Config editors.** TUI fields and web editor panels with the shared
   grammar.
8. **Live views.** TUI dashboard, diagnostics UI, control UI countdown.
9. **Agent tools.**
10. **Presto** (Q7): `model.py`/`ui.py`, `sim/mock_swkit.py`,
    `sim/test_model.py`, `mp_check`.
11. **Docs.** CLAUDE.md (device types, control API fields, preflight),
    README config reference, limits and rollout notes.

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
- AC4: Renewal. An on command to a device that is on restarts the full
  period, including the analog-only no-op case. An accepted brightness or
  colour change restarts a running period and does nothing when the light is
  off or its off is overdue (a digital dimmable light already switched off by
  auto-off is not re-armed by a brightness write). Analog-only: brightness to
  the minimum cancels, from off to a positive level starts a period. A light
  on before the observer has seen it is armed at the next pass. — unit tests.
- AC5: Ordering. With an expiry callback held at a barrier *before it takes
  the slot*, a newer on command, and separately a newer off, wins: the final
  output matches the newer command and, for on, a full new period is armed. A
  rejected command while a deadline is running leaves that deadline in force,
  and while `offPending` leaves the pending off in force. A read that starts
  before or during a write and returns after it is discarded. A reading
  cannot be applied between an expiry's validation and its write, nor between
  a write finishing and its result being published. — barrier tests.
- AC6: Observation. Outside switch-on arms from the first applied reading;
  outside switch-off cancels; readings from reads started inside the trust
  window are ignored, later ones applied; an outside off/on between two
  observations keeps the original deadline. — tests with a lagging fake.
- AC7: Off delivery. (a) The off write is rejected and reads keep returning
  an error: the device reports overdue from the moment of expiry, the off is
  written again every retry interval until accepted and then confirmed by a
  post-window reading; a newer command supersedes the pending off. (b) An
  accepted off whose post-window reading still says on is written once more,
  then confirmed. (c) A fake that skips writes equal to its cache, whose
  cached "off" predates the on command and outlives the expiry: the stale
  reading inside the window does not end `offPending`; the off reaches the
  output on the retry. (d) While the first off write is blocked the API
  reports overdue, not a countdown. (e) A Wago-style fake that updates every
  20 s (window 40 s) with a healthy output: one off write, overdue clears at
  the first post-window reading, no further writes. — fake clock tests.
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
  | off | `set_for(on, T)` | T = A | off once; whichever of revert and expiry takes the slot first writes it, the other writes nothing |

  Also: a revert held at a barrier before the slot while an expiry runs is
  cancelled and writes nothing; a new `set_for(on, T)` arriving while an
  expiry holds the slot runs after it and keeps its revert at T; a timed off
  through one member of a shared output followed by an on through another
  and an expiry leaves no revert that switches the load back on; two devices
  with the same name on different outputs do not share a timed entry;
  `SetValueFor` on a device whose driver call blocks does not block
  `SetValueFor` on another output. — table-driven fake clock tests.
- AC9: Teardown. Old and new instance share one fake output. With a write in
  progress on the old instance (an expiry off, and separately an ordinary
  on) and another command queued behind it: `Close` returns within the bound
  once the write is released; the queued command writes nothing; no further
  old-instance write is admitted; the new instance arms a full period for a
  device it finds on. With the write blocked past 10 s, `Close` returns
  anyway and exactly that one write lands later (Q13). — unit tests.
- AC10: Readers. A blocked read on one driver's device does not delay
  observation or expiry for a device on another driver, nor `Close`. Devices
  on the same driver are read one at a time. `-race` runs are clean for: the
  mock driver through `Setup` with the observer, concurrent commands and
  state-provider reads; Grenton output reads during a refresh; Shelly output
  reads during late device matching. — unit and driver tests.
- AC11: Identity. Two devices with the same name on different outputs have
  independent timers and reported state. Two devices on one output, one
  configured and one not, and separately both configured with different
  periods: a switch-on through either arms the shared timer with the shortest
  period, `Setup` warns, and after expiry an outside switch-on gets a full new
  period that nothing from the previous cycle cuts short. — unit tests.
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
- AC14: No HomeKit. Through the daemon's `startServices` with no PIN and a
  Light and an Outlet whose `DisableHomekit` is false: forced sync ticks do
  not panic, startup observation and an outside switch-on arm the timer. The
  same through `Setup` alone (the `cmd/tui` path, no ticker). — tests with
  the mock driver.
- AC15: `go test -race ./...`, `go vet ./...` and the `presto/sim` checks
  pass.
- AC16: On real hardware, a Shelly output and a Wago output each switch off
  after the period when switched on from HomeKit, from a button and from the
  device's own wall switch. — user, on site; cannot be verified by the agent.
- AC17: TUI editor, web editor, TUI dashboard, diagnostics UI, control UI
  (three styles) and Presto simulator show the field, countdown and overdue
  state legibly. — agent via screenshots/simulator, user confirms.
