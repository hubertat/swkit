# CHG-001 — Auto off for switchable devices
Status: Draft
Revision: r3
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
| Q6 | Interaction with timed control (`set_for`: "set for N seconds, then revert") | Auto-off is a hard upper bound: when it switches a device off it also cancels that device's pending `set_for` revert, so the revert cannot switch it back on. A revert that switches a device on is an ordinary switch-on and starts a fresh period. Expected histories are in AC8. | User | `timedController` rework, AC8 | Assumed (R1-F3, R2-F2) |
| Q7 | Presto panel | Include a read-only "off in 12m" on the device detail screen in this change. It is a separate deployment (`presto/deploy.sh`) and can be dropped to a follow-up without affecting the rest. | User | Step 10 only | Assumed: include |
| Q8 | One-off override from the UI ("keep on this time", "cancel timer") | Not in this change. Workaround: switch on again to restart the period. Can be a follow-up change. | User | Nothing | Assumed: excluded |
| Q9 | ColorLights in the config editors | Neither editor can edit ColorLights today (they are not part of `app.EditableConfig`), and no built-in driver currently provides an RGBW output, so a ColorLight cannot be set up from a real config at all. The field and runtime behaviour are added for uniformity and covered by constructor-level tests; editing stays by hand in `config.json`. Making ColorLights editable is a separate change. This is an exception to "all levels". | User | Editor scope, AC1/AC9 wording | Assumed (R1-F12) |
| Q10 | How long the controller trusts its own last accepted command over driver readings | 30 s (`autoOffConfirmWindow`), above the slowest readback in the code: Grenton's 20 s state cache (`drivers/grentonio_driver.go:20`), Shelly's MQTT round trip; for Wago `max(30 s, 2 × poll interval)`. A reading is believed only if its read started that long after the last accepted write. Every way this can be wrong is benign: a period that starts up to 30 s late for an outside switch-on made right after a swkit command, or a redundant off. | Agent | Step 3 | Resolved in r3 (R1-F7, R2-F3) |
| Q11 | Several configured devices on one power output | They share one timer; the shortest period applies to all, with a warning at `Setup`. | User | Entry model, AC11 | Assumed (R1-F9, R2-F8) |
| Q12 | Standalone TUI binary (`cmd/tui`) | Auto-off runs there too: it is started by `Setup`, not by the daemon's services. If the standalone TUI and the daemon run against the same hardware, both issue the off; that is harmless (off is idempotent). | Agent | Step 5 | Assumed (R1-F10) |
| Q13 | Reload while an auto-off write is stuck in a driver | `Close` waits up to 10 s for a write already inside a driver, then proceeds; a call that outlives that may still complete against the hardware after the new instance started (it is an off for an expired period). Nothing queued behind it is written. The alternative, waiting without limit, would let one wedged driver block config reload. | User | "Shutdown and reload", AC9 | Assumed (R2-F4) |
| Q14 | Very short periods on Grenton | A period below Grenton's 20 s state cache can have its first off skipped by the driver and delivered about 30 s late by the retry. No minimum period is enforced. | User | Nothing | Assumed (R2-F3) |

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
Unconfigured devices are not registered and behave exactly as today.

**One entry per power output (R1-F9, R2-F8).** Entries are keyed by the
resolved power output (the digital output, or the analog output of an
analog-only light), compared by the driver's canonical `String()`, never by
device name. Usually that is one device. If several configured devices
resolve to the same output they share one entry and one timer, the shortest
period applies to all of them, and `Setup` logs a warning naming them (Q11).
Aliases a driver reports under different canonical names cannot be detected;
such devices get separate entries and may write a redundant off.

Each device type gets internal methods used only by the controller:
`powerWrite(on bool) error` (today's `SetValue` body, returning the driver
error instead of dropping it) and `rawPowerState() (bool, error)` (the
driver's own reading; for an analog-only light the raw analog level, not the
optimistic `readLevel`).

**Entry state.** `idle`, `armed(deadline)` or `offPending`; plus

- `cmdMu`: the entry's command slot. It is the only lock held across a driver
  call. Lock order: `entry.cmdMu` → `DimmableLight.cmdMu` → controller mutex /
  `timedController.mu` (both leaves, never held across a driver call or while
  waiting for a slot).
- `timerGen`: changes only when the deadline is set or cleared. Identifies
  which timer callback is still valid.
- `writeSeq` and `writing`: `writeSeq` is bumped when a power write starts and
  again when it ends; `lastWriteOK` is the time the last *accepted* write
  ended. Used to decide which readings may be believed.

**Commands (R1-F1, R2-F1).** For a configured device `SetValue(on)` becomes
`entry.command(on, write)`:

1. lock `cmdMu`; if the controller is closed, return without writing
   (R2-F4);
2. mark `writing`, bump `writeSeq`; run `powerWrite(on)`; bump `writeSeq`,
   clear `writing`;
3. if the write was **rejected** (driver error): log it and change nothing
   else. The existing deadline or retry stays valid (`timerGen` untouched);
4. if accepted: set `lastWriteOK`; on → `armed` with a full period (new
   `timerGen`), also when the write was a no-op because the light was already
   on; off → `idle`;
5. unlock.

**Expiry.** The timer callback locks `cmdMu`, then under the controller mutex
checks that the controller is open and the entry is still `armed` with its
`timerGen`; otherwise it returns. It sets the entry to `offPending`
immediately (so the device reads as overdue even while the first write is in
flight), cancels the device's pending timed revert (below), runs
`powerWrite(false)` with the same `writeSeq` bookkeeping, and unlocks. A newer
command either took the slot first, in which case the stale callback finds a
different `timerGen` and does nothing, or waits for the off and then applies
on top of it.

**Which readings are believed (R1-F7, R2-F1, R2-F3).** A reading is applied
only if all of these hold, checked under the controller mutex:

- no power write to this entry is in progress, and `writeSeq` is the same as
  when the read started (the read did not overlap a write);
- the read *started* at least `autoOffConfirmWindow` (Q10) after
  `lastWriteOK`. Until then the entry trusts its own last accepted command.
  This is what makes a cached or not-yet-updated driver value harmless:
  Grenton serves a state up to 20 s old, Wago serves its last poll, Shelly its
  last MQTT report.

An applied reading does: on + `idle` → `armed` with a full period (outside
switch-on, or first sight after start/reload); off + `armed` → `idle`; off +
`offPending` → `idle` (confirmed); on + `offPending` → stay, retry below. A
read error never changes anything.

**Failed or unconfirmed off (R1-F4, R2-F3).** While `offPending`, the off
write is repeated every `autoOffRetryInterval` (30 s) through the same slot,
until a believed reading shows off or an accepted newer command supersedes
it. Because a believed reading must start 30 s after the last accepted write,
a stale cached "off" cannot end the retries early. Read errors do not end
them either (a Shelly output keeps returning its last write error from
`GetState` until a later write succeeds). Logging: first failure at Warn with
the device name, then at most once per 10 min, and once on recovery.

Stated limits:

- A driver that skips a write equal to its cached state (Grenton,
  `drivers/grentonio_driver.go:52-61`) will skip the first off if its cache
  still says off, which can only happen when the period is shorter than its
  20 s cache. The off is then delivered by the first retry, about 30 s late,
  and the device shows as overdue meanwhile.
- A device switched on at the wall during the up-to-30 s between an auto-off
  and its confirmation can be switched off once more by a retry.
- For Wago the window is `max(30 s, 2 × configured poll interval)`.

**Command mapping (R1-F8, R2-F6).**

| Call | Effect on the entry |
| --- | --- |
| `SetValue(true)`, `Toggle` resolving to on | `command(on)` |
| `SetValue(false)`, `Toggle` resolving to off | `command(off)` |
| `SetBrightness` on an analog-only light, target at the native minimum | `command(off)` |
| `SetBrightness` on an analog-only light, target above minimum, light currently off | `command(on)` |
| Any other accepted brightness/colour change (`SetBrightness`, ColorLight brightness/hue/saturation) | `touch` |

`touch` (Q4): `armed` → restart the full period. `offPending` → `armed` with
a full period (someone is using a light whose off had not been confirmed).
`idle` → request an immediate observation, so a light that is on but not yet
seen by the observer is armed with a full period as soon as it reads on; a
light that is off stays `idle`.

**Observation (R1-F6, R1-F10, R2-F5).** `Setup` starts the observer, bound to
the `Setup` context; it uses neither the sync ticker, `Device.Sync` nor
HomeKit. Entries are grouped by driver and each driver gets **one** reader
goroutine that reads its entries one after another, once per second (or at
once on a `touch` request). So a slow driver delays only its own devices, and
no driver sees more concurrency than today, when the sync ticker, the state
provider and HomeKit already read outputs from separate goroutines. Reload
and shutdown never wait for a reader; a read that returns after cancel is
discarded. Two supporting fixes so that this can be tested with the race
detector: the mock driver's output state gets a mutex, and Grenton's output
`state`/`refreshedAt` are read under the driver's existing lock if the race
detector confirms the reviewer's report (R2-F5).

**No HomeKit (R2-F7).** `Light.Sync`, `Outlet.Sync` and `DimmableLight.Sync`
dereference HomeKit fields that exist only after `InitHk`; with no HomeKit
PIN configured and `DisableHomekit` false the daemon's first forced sync
panics today (`light.go:90`, `outlet.go:82`). They get the guard `ColorLight`
already has (return when the accessory is nil). This is a prerequisite for
auto-off in a daemon without HomeKit, not a general rework.

**Timed control (R1-F3, R2-F2).** `timedController` is reworked so that it
never holds its mutex across a device call or while waiting for a slot, and
keys entries by device object:

- `SetValueFor`: under `tc.mu` register the entry with a fresh token and the
  captured revert target; release; then `dev.SetValue(state)`.
- Revert callback: for an auto-off device it goes through
  `entry.commandIf(revertTo, claim)`, which takes the slot and then calls
  `claim` (a short `tc.mu` section that checks the token is still current and
  removes it); if the claim fails nothing is written. Other devices claim,
  then `SetValue`.
- Auto-off expiry, holding the slot, calls `tc.Cancel(dev)` (a short `tc.mu`
  section that invalidates the token).

So a revert that lost the slot to an expiry finds its token cancelled and
writes nothing; one that won the slot is an ordinary command (off → `idle`,
on → a fresh period), and the expiry behind it finds a changed `timerGen`.
When both are due at the same instant either order is possible and both end
consistently (AC8).

**Shutdown and reload (R1-F2, R2-F4).** `Close` marks the controller closed,
cancels timers and readers, then waits up to `autoOffCloseWait` (10 s, above
the longest finite built-in write path, Grenton's refresh plus set at 4.5 s
each) for a write that is already inside the driver. Everything queued behind
it, ordinary commands included, is refused at step 1 above. `SwKit.Close`
closes drivers only afterwards.

What this does not cover, stated for approval (Q13): a driver call that is
still running after 10 s cannot be interrupted, so it may complete against
the hardware after the new instance is up. For auto-off that write is an off
for a device whose period had expired; the new instance's observer then reads
the device off. Reload as a whole also still waits for the sync ticker and
for driver `Close`, which can themselves wait on a blocked driver (CLAUDE.md
accepted issue 2); this change does not alter that.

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
- **Hook through `DigitalOutput.SetOnStateUpdate`.** A single callback slot
  already used by HomeKit, and not every driver supports it.

## Implementation steps and dependencies

Each step compiles and passes tests on its own.

1. **Config, grammar, preflight.** `AutoOffSeconds` on the four device config
   structs and three edit configs; `app.MaxAutoOffSeconds`, the range check,
   `app.ParseAutoOff`; `(*SwKit).Preflight` and its call sites (ordered before
   any teardown in `performReload`); config provider mapping both ways.
2. **Prerequisites.** Nil-HomeKit guards in `Light`, `Outlet` and
   `DimmableLight` `Sync`; mutex on the mock driver's output state; Grenton
   output state read under its lock if confirmed by `-race`; concurrency-safe
   fake `DigitalOutput`, `AnalogOutput` and `RgbwOutput` with scriptable lag,
   cached-equality skipping, errors and blocking.
3. **Controller.** `auto_off.go` as specified, with fake clock tests; read the
   Wago poll interval for Q10.
4. **Timed control rework** (`timed_control.go`): identity keys, tokens, no
   lock across device calls, `Cancel`, claim-under-slot.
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
  colour change restarts a running period, turns an overdue (`offPending`)
  light back to a full period, and does nothing to a light that is off.
  Analog-only: brightness to the minimum cancels, from off to a positive
  level starts a period. — unit tests.
- AC5: Ordering. With an expiry callback held at a barrier *before it takes
  the command slot*, a newer on command, and separately a newer off, wins:
  the final output matches the newer command and, for on, a full new period
  is armed. A rejected command while a deadline is running leaves that
  deadline in force, and while `offPending` leaves the retries running. A
  read that starts before or during a write and returns after it is
  discarded. — barrier tests.
- AC6: Observation. Outside switch-on arms from the first believed reading;
  outside switch-off cancels; readings from reads started inside the confirm
  window after an accepted write are ignored, later ones applied; an outside
  off/on between two observations keeps the original deadline; an adjustment
  on a light that is on but not yet armed arms it at once with a full period.
  — tests with a lagging fake.
- AC7: Off delivery. (a) The first off write fails and reads keep returning
  the write error: the device reports overdue from the moment of expiry, the
  off is retried every 30 s until one is accepted and a believed reading shows
  off; a newer command during retries supersedes them. (b) An accepted off
  with no readback is retried and stays overdue. (c) A fake that skips writes
  equal to its cache, whose cached "off" predates the on command and outlives
  the expiry: the stale off reading does not end `offPending`; the off reaches
  the output at the first retry. (d) While the first off write is blocked the
  API reports overdue, not a countdown. — fake clock tests.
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
  cancelled and writes nothing; two devices with the same name do not share a
  timed entry; `SetValueFor` on a device whose driver call blocks does not
  block `SetValueFor` on another device. — table-driven fake clock tests.
- AC9: Teardown. Old and new instance share one fake output. With an expiry
  write in progress on the old instance and an ordinary command queued behind
  it: `Close` returns within the bound once the write is released; the queued
  command writes nothing; no further old-instance write starts; the new
  instance arms a full period for a device it finds on. With the write
  blocked past 10 s, `Close` returns anyway and the behaviour in Q13 is what
  the test asserts. — unit tests.
- AC10: Readers. A blocked read on one driver's device does not delay
  observation or expiry for a device on another driver, nor `Close`. Devices
  on the same driver are read one at a time. A `-race` run through `Setup`
  with the mock driver, the observer, concurrent commands and state-provider
  reads is clean. — unit tests.
- AC11: Identity. Two devices with the same name on different outputs have
  independent timers and reported state. Two configured devices on one output
  share one entry with the shorter period and a `Setup` warning: on through
  both, expiry, then an outside switch-on gets a full new period and is not
  cut short by anything from the previous cycle. — unit tests.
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
