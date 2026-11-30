# CHG-001 — Auto off for switchable devices
Status: Ready for acceptance
Revision: r13
Approved: r13 @ 57b3b88 (D4)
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
  wall switch, Wago local logic, another controller, the TUI's raw I/O
  controls. Otherwise a light switched on at the wall would never auto-off. So
  the timer follows the *observed* state as well as swkit's own commands (Q3).
- "Switched on again" means an on command to a device that is already on: it
  restarts the full period.
- "All levels" means: config file, both config editors (TUI and web), and the
  live views (TUI dashboard, diagnostics web UI, control web UI, control JSON
  API, Presto panel, AI agent tools).

Intended outcome, with the limits swkit can actually keep (N = the period):

- **Commanded through a swkit device** (HomeKit, button, scene, web, TUI
  device list, agent): the off is written N after the last accepted on
  command. Arming does not depend on driver readback; a later successful
  reading that shows the device off still clears the timer (Q15 covers a
  driver that reports this wrongly). One exception for
  "on again": HomeKit does not pass on a repeated "on" for an accessory it
  already shows as on (Q18).
- **Switched on any other way**: the off is written N after swkit first
  gets a *successful* reading that shows the device on. That lags the real
  switch-on by the driver's reporting delay (none for GPIO/MCP23017, an MQTT
  push for Shelly, one poll for Wago, or more with a long poll interval
  (Q17), up to its 20 s cache for Grenton), and by the trust window if swkit
  itself wrote to that output just before (30 s, longer for a slowly polled
  Wago, Q10). While a driver cannot be read at all, nothing is noticed.
- An off-then-on outside swkit that happens entirely between two readings
  looks like "still on": the running timer continues from the first
  switch-on.
- An off that the driver rejects is tried again after min(N, 60 s), and so
  on, unless the device is read as off or commanded in between. An off
  the driver accepted but the device did not carry out is tried again one
  full period after swkit next successfully reads the device as on (Q14); if
  the driver's state cannot be read, that second attempt waits until it can.
- Running timers are not persisted. After a restart or reload a device found
  on gets a fresh full period.
- Auto-off believes a driver's healthy reading, as the rest of swkit does
  (Q15).

## Open topics and uncertainty

| ID | Topic | Recommendation or next action | Owner | Blocks | State / resolution |
| --- | --- | --- | --- | --- | --- |
| Q1 | Config field name and unit | `AutoOffSeconds` (int, seconds, omitted when 0), matching `ToggleTimeoutSeconds` and `IdleTimeoutSeconds`. Editors accept and show durations such as `30m`. Alternative: a duration string `"AutoOff": "30m"` (reads better by hand, but no existing device field is a duration string). | User | Config shape, all steps | Resolved (D2): default accepted |
| Q2 | Which devices get it | Light, DimmableLight, ColorLight, Outlet. Not scenes (they have `ToggleTimeoutSeconds` and `after:` steps), not buttons. | User | Scope | Resolved (D2): default accepted |
| Q3 | Devices switched on outside swkit | Start the timer for them too, from the moment swkit reads the device on, with the limits stated above. | User | Runtime design | Resolved: D1 (matches the default; see D1 for the wording) |
| Q4 | Does changing brightness or colour of a light restart the timer? | Yes while a timer is running: it shows someone is using the light. On a light with a separate power output it never starts a timer. On an analog-only light the level is the power, so a positive level switches it on and starts or restarts the period, and the minimum level switches it off. | User | AC4 | Resolved (D2): default accepted |
| Q5 | Maximum period | 86400 s (24 h), the ceiling already used for `ToggleTimeoutSeconds` and scene step delays. | User | Validation | Resolved (D2): default accepted |
| Q6 | Interaction with timed control (`set_for`: "set for N seconds, then revert") | Auto-off is a hard upper bound: when it switches a device off (the driver accepts the off) it also cancels that device's pending `set_for` revert, so the revert cannot switch it back on. If the driver rejects the off, the revert is kept. A revert that switches a device on is an ordinary switch-on and starts a fresh period. Expected histories are in AC8. | User | `timedController` rework, AC8 | Resolved (D2): default accepted |
| Q7 | Presto panel | Include a read-only "off in 12m" on the device detail screen in this change. It is a separate deployment (`presto/deploy.sh`) and can be dropped to a follow-up without affecting the rest. | User | Step 10 only | Resolved (D2): default accepted |
| Q8 | One-off override from the UI ("keep on this time", "cancel timer") | Not in this change. Workaround: switch on again to restart the period. Can be a follow-up change. | User | Nothing | Resolved (D2): default accepted |
| Q9 | ColorLights in the config editors | Neither editor can edit ColorLights today (they are not part of `app.EditableConfig`), and no built-in driver currently provides an RGBW output, so a ColorLight cannot be set up from a real config at all. The field and runtime behaviour are added for uniformity and covered by constructor-level tests; editing stays by hand in `config.json`. This is an exception to "all levels". | User | Editor scope, AC1/AC12 wording | Resolved (D2): default accepted |
| Q10 | How long swkit trusts its own last accepted write to an output over driver readings | 30 s, a heuristic rather than a bound: longer than Grenton's 20 s state cache and a normal Shelly MQTT round trip, but a Shelly that misses an output report keeps serving its old cached state as healthy for as long as no report touches that output (the 5 min refresh is per device, and partial status updates postpone it), which falls under Q15 (R8-F5, R9-F5); for Wago `max(30 s, 2 × poll interval)`. Needed because drivers report a write late. Consequence: for that window after any swkit write to an output, a change made to it outside swkit is not noticed; it is noticed at the first usable reading afterwards. | Agent | Step 3 | Resolved in r5 (R1-F7, R2-F3, R3-F1) |
| Q11 | Several devices on one power output; one load reachable through different outputs | Same output: one shared timer, shortest period, every device on that output takes part, warning at `Setup`. Different outputs for one physical load are not recognised as one; configure auto-off on one of them. One analog output used as *brightness* by one device and as *power* by another, analog-only, device is not supported with auto-off: `Setup` warns, and brightness writes through the first device are then seen only by reading, like a wall switch. | User | Entry model, AC11 | Resolved (D2): default accepted |
| Q12 | Standalone TUI binary (`cmd/tui`) | Auto-off does **not** run there, only in the daemon (which enables it before `Setup`, so before buttons or any interface can reach the devices). The standalone TUI shows the setting and says timers are not running in this program. Two processes enforcing timers on the same hardware would interfere (one can cut short a period the other just renewed). | User | Step 5, AC14 | Resolved (D2): default accepted |
| Q13 | Reload while writes are stuck in a driver | `Close` waits up to 10 s for writes already inside a driver, then proceeds. At most one such write per output can exist; each (on or off) may still reach the hardware after the new instance started, as any in-flight command can today. Everything queued behind them is refused. The alternative, waiting without limit, would let one wedged driver block config reload. | User | "Shutdown and reload", AC9 | Resolved (D2): default accepted |
| Q14 | An off that the driver accepted but that did not switch the device off (lost MQTT message; Grenton skipping a write that matches its stale cache, possible when N is under 20 s) | swkit cannot tell this from someone switching the device on again right after the auto-off. In both cases the device gets a new full period from the first successful reading after the trust window that shows it on, so an undelivered off costs one more period plus the wait for that reading; if the driver's state stays unreadable (for example a Shelly whose status has gone stale), there is no second attempt until it recovers. A faster retry would instead switch off a device that someone has just switched on at the wall. | User | Runtime design, AC7 | Resolved (D2): default accepted |
| Q15 | A driver that keeps reporting a wrong output state as healthy | Out of reach for this change: auto-off believes healthy driver state like the rest of swkit. Detecting it needs per-output freshness from the drivers, which could be a follow-up change. | User | Nothing | Resolved (D2): default accepted |
| Q16 | The TUI's raw I/O controls (toggle an output, set an analog value directly) | They bypass devices, so they are treated like a wall switch: picked up by reading, with the limits above. | Agent | Nothing | Resolved (D2): default accepted |
| Q17 | Wago read availability | Wago serves each *successful* poll result for one second only. Fast successful polling normally keeps a reading available, but there is no guarantee: other Modbus traffic holds the same lock. With a long interval (tens of seconds), a reading can be missed when other Modbus traffic holds the driver's lock during that second; an outside switch-on is then noticed one or more polls later, and one shorter than a poll interval may not be noticed at all. Giving the observer lock-free access to poll results means changing the Wago driver and is left out. | User | Nothing | Resolved (D2): default accepted |
| Q18 | "On again" from HomeKit | The HomeKit library drops a remote write that equals the value it already holds, so a repeated "on" for an accessory shown as on never reaches swkit and does not restart the period. The Home app does not normally send one (tapping an on tile sends off). Other paths (buttons, scenes, web, TUI, agent) do restart it. | User | AC4 wording | Resolved (D2): default accepted |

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

Owned by `SwKit`, one per instance. `Setup` always builds it (so state and
validation work everywhere). Whether it is active is decided **before**
`Setup`: the daemon calls `sk.EnableAutoOff()` on the parsed config, at
startup and in `performReload`; `cmd/tui` does not (Q12). When enabled,
entries admit and time commands from the moment `Setup` constructs the
devices, which is before buttons subscribe to their inputs and before any
server or provider can reach the instance (R6-F5, R7-F1); the observer is
started at the end of `Setup`, bound to the `Setup` context. When not
enabled, the controller only holds the configured periods for display:
device commands go straight to the output as today, timed control uses
today's per-device path for every device, nothing takes a slot and no timer
is ever armed (R10-F2). Everything below about entries, slots and managed
timed control applies to an enabled controller only. `Close` stops it.

The design is level-based: **a managed output that is on has a deadline; one
that is off has none.** There is no separate "off pending" or retry state.

**One entry per power output (R1-F9, R2-F8, R3-F5).** An entry exists for
every power output (the digital output, or the analog output of an
analog-only light) used by at least one device with `AutoOffSeconds > 0`.
Outputs are compared by the driver's canonical `String()`, never by device
name. Every device on that output is a member, configured or not, and all
their power writes go through the entry. The entry's period N is the shortest
positive period among its members; `Setup` logs a warning when an entry has
more than one member (Q11). Devices on outputs with no configured member are
not registered and behave exactly as today.

Each device type gets internal methods used only by the controller:
`powerWrite(on bool) error` (today's `SetValue` body, returning the driver
error instead of dropping it) and `rawPowerState() (bool, error)` (the
driver's own reading; for an analog-only light the raw analog level, not the
optimistic `readLevel`).

**Locks.** `entry.slot` serialises everything that writes power to the
output or changes its timer: commands, expiry, timed-control operations. It
is the only lock held across a driver call. The controller mutex and
`timedController.mu` are leaves: held only for short state changes, never
across a driver call or while waiting for a slot. Order: `entry.slot` →
`DimmableLight.cmdMu` → leaves.

**Entry state** (under the controller mutex): `deadline` (zero = none) with
`timerGen`, which changes whenever the deadline is set or cleared; `writing`
and `writeSeq` (bumped at the start and end of every power write);
`trustValue` and `trustUntil` (the last accepted write and the end of its
trust window, Q10).

**Power write** (the shared core, called with the slot held; `kind` is
command or expiry):

1. Admission, one controller-mutex operation: if the controller is closed,
   refuse. For an expiry, also require that the entry still has the deadline
   and `timerGen` the timer was created for, else return. Then set `writing`,
   bump `writeSeq`, count the write as in flight for `Close`.
2. `powerWrite(on)` on the member device, outside the controller mutex.
3. Result, one controller-mutex operation: clear `writing`, bump `writeSeq`,
   drop the in-flight count, and

   | Outcome | Deadline | Trust |
   | --- | --- | --- |
   | accepted on | now + N (also when the write was a no-op because the light was already on) | on, for the window; unchanged for a no-op, since nothing was written |
   | accepted off | cleared; for an expiry, the entry's pending timed revert is removed as well | off, for the window |
   | rejected command | unchanged | unchanged |
   | rejected expiry | now + min(N, 60 s) (try again), logged at Warn, then at most once per 10 min; a pending timed revert is kept | unchanged |

   If the controller was closed while the write was in the driver, step 3
   still clears `writing` and the in-flight count but sets no deadline, and
   timed control registers no revert (R7-F5). Registering a revert is itself
   one controller-mutex operation that checks `closed` and creates the timer
   only when the controller is open; `Close` sets `closed` and cancels the
   registered reverts under the same mutex. So a `set_for` whose write result
   was published just before `Close` cannot leave a timer behind (R8-F4).

Validation and admission are one operation, and the result and the timer
change are published together, so a reading can never be applied in between
(R3-F3), and a timer callback that lost the slot to a newer command finds a
different `timerGen` and writes nothing (R1-F1, R4-F2).

**Commands.** `SetValue(on)` on a member device: take the slot, power write
(command), release. Every operation that takes the slot (`SetValue`,
`Toggle`, `SetValueFor`, a revert, `touch`, an expiry) first checks `closed`
under the controller mutex once it has the slot. On a closed controller it
returns without any driver call, read or write; otherwise it is counted in
flight for `Close` until it releases the slot, so its reads are inside the
bounded drain as well (R10-F3). For member devices the controller's command entry points tell the
provider whether the command was refused because the controller is closed;
the provider then returns a failed result. The provider reads a device
again after a toggle or a brightness command to report its new state; for a
member device that read goes through the controller too: refused without a
driver call when it is closed, counted in flight otherwise (R11-F1). `set`
and `set_for` keep acknowledging the requested state without a read, as
today (R12-F3).

An analog-only command may read the level inside the slot before it writes
(to decide whether to write, or to remember the current level). `Close` can
run during that read, so admission is checked again after it, immediately
before the driver setter; a command refused there makes no setter call
(R12-F1).

**Relative brightness on an analog-only light (R11-F2).**
`adjust_brightness` in the provider and the `brightness_up`/`brightness_down`
verbs of buttons and scenes (`actions.go`) read the level, compute the
target and write it as separate steps today. For a member device the three
happen under the slot, starting from the effective level (the off level
inside the trust window of an accepted off). So a dim-down that loses the
slot to an expiry starts from off and stays off instead of switching the
light back on. Two decisions that devices make today from their own
reading are made from the entry's effective state (below) under the slot for
member devices (R6-F3): the direction of `Toggle`, and whether an
analog-only "on" is a no-op because the light is already on. (Today's
`Toggle` reads state before any lock, and an analog-only light consults its
own per-device pending level, which is wrong when another member of the same
output has just written.) An actual on write still restores the remembered
level.

**When an analog-only "on" writes nothing (R8-F2).** The decision keeps
today's `readLevel` rule, moved from the device to the entry so all members
share it, with one addition:

1. inside the trust window after an accepted *off*, the light counts as off
   and the on is written (a stale positive reading must not swallow it);
2. otherwise, if the driver read fails, the on is written, pending level or
   not, as `readLevel` returns the error first today (R9-F6);
3. otherwise the entry's pending level decides: the last level written
   through any member, used until the driver reads it back or
   `analogPendingTimeout` (3 s, unchanged) has passed;
4. otherwise the driver reading decides.

A trusted *on* is not evidence here. If the driver accepted an on that the
light never carried out, a second on more than 3 s later sees the off
reading and is written again, as it is today. A no-op on renews the deadline
but does not start a trust window, so repeated no-ops cannot keep readings
out.

**Expiry.** The timer callback takes the slot and does the power write
(expiry, off). When that off is accepted, the entry's pending timed revert is
removed in the same result operation; when it is rejected the revert stays,
so a revert to off still gets its chance (R7-F4).

**Readings (R1-F7, R2-F1).** A reading is applied, in one controller-mutex
operation, only if the controller is not closed (R9-F4), no write to the
entry is in progress, `writeSeq` is
unchanged since the read started, and the read started after `trustUntil`:

| Reading | No deadline | Deadline running |
| --- | --- | --- |
| on | deadline = now + N (outside switch-on; first sight after start or reload; or an off that did not take effect, Q14) | no change |
| off | no change | cleared |
| error | no change | no change |

**Effective power state (R4-F5).** Decisions made under the slot that need
"is it on?" use `trustValue` while inside the trust window and the raw
reading otherwise; outside the window a read error means "unknown" (a
toggle then does nothing, as today). This applies to `Toggle` and timed
control's prior-state capture (the analog-only no-op decision has its own
rule above), so neither is misled by a driver that has not caught up with the write just
made.

**Command mapping (R1-F8, R2-F6, R3-F8).**

| Call | Effect on the entry |
| --- | --- |
| `SetValue(true)`, `Toggle` resolving to on | power write on |
| `SetValue(false)`, `Toggle` resolving to off | power write off |
| `SetBrightness` on an analog-only light, target at the native minimum | power write off |
| `SetBrightness` on an analog-only light, target above minimum | power write on |
| Brightness/colour change on a light with a separate power output | `touch` |

On an analog-only light the level *is* the power channel, so every level
write is a power write: it goes through admission, invalidates overlapping
reads, sets the trust window, and a positive level sets the deadline to
now + N whatever the entry's state was (R5-F3). `touch` (Q4) applies only
where brightness or colour is a separate output. That output may be on a
different driver from the power output, so its write is made *outside* the
power slot; only after it has succeeded does `touch` take the slot briefly:
if a deadline is running, restart the full period; otherwise nothing. A
blocked brightness write therefore never holds the power slot. It can still
delay an expiry where both outputs sit behind one driver lock (two outputs
of one Wago controller share its Modbus mutex), as any two writes to that
driver delay each other today (R8-F3). An expiry
that got there first leaves nothing to renew (R7-F3). A light that is on but has not
been read yet is given its deadline by the observer within its next pass.

**Observation (R1-F6, R2-F5, R3-F7, R4-F1).** Started at the end of `Setup` when auto-off is enabled; it
uses neither the sync ticker, `Device.Sync` nor HomeKit. Entries are grouped
by driver; each driver gets one reader goroutine that reads its entries one
after another, every 500 ms. A slow driver delays only its own devices. A
read that returns after cancel is discarded. Wago serves each poll result
for one second and returns an error afterwards; fast successful polling
normally keeps a reading available, and Q17 states what happens when it does
not.

Reads are counted in flight like writes, and `Close` waits for them under
the same bound before drivers are closed (R5-F2). That wait is a courtesy,
not a safety mechanism: a call can still be inside a driver when the bound
expires (MCP23017 does I²C, Wago waits on its Modbus lock, Grenton on HTTP).
Safety then depends on each driver's `Close` tolerating a call in progress.
One does not (R6-F1): GPIO's `Close` unmaps the memory that pin reads and
writes dereference without any lock (`drivers/gpio_driver.go`, go-rpio). The
GPIO driver therefore gets a lifetime fence as a prerequisite: pin access
takes a read lock and checks a closed flag, `Close` takes the write lock,
sets the flag and only then unmaps; after that every access returns an error
instead of touching memory. This also covers the state provider and timed
control, which can call into GPIO around a reload today.

The observer is one more concurrent reader of driver output state, next to
the sync ticker, the state provider and HomeKit. Three driver read paths are
not safe for that today and are fixed as prerequisites, each with a focused
`-race` test: the mock driver's output state (no lock); Grenton's output
`state`/`refreshedAt`, written under `gateLock` during refresh but read
outside it; and Shelly output `dev` pointers, assigned under `ioMu` during
late device matching but read without it.

**No HomeKit (R2-F7).** `Light.Sync`, `Outlet.Sync` and `DimmableLight.Sync`
dereference HomeKit fields that exist only after `InitHk`; with no HomeKit
PIN configured and `DisableHomekit` false the daemon's first forced sync
panics today (`light.go:90`, `outlet.go:82`). They get the guard `ColorLight`
already has (return when the accessory is nil). The guard alone is not
enough with a PIN (R10-F1): `startServices` starts the sync ticker before
`StartHomeKit`, whose `InitHk` calls assign `hk` before the other fields
`Sync` uses, so the first forced tick can run in the middle of that.
`startServices` is reordered to start the ticker only after `StartHomeKit`
has returned (it initialises every accessory synchronously, also when it
then fails to start the server), so no `Sync` overlaps `InitHk`.

`Button.HandlePushEvent` has the same problem (R9-F2): it writes to its
HomeKit service, which exists only after `InitHk`, before running its
control actions, so an event before HomeKit starts, or at any time with no
PIN, panics. The service pointer becomes an atomic that `InitHk` stores;
the handler publishes the HomeKit event only when it is set and always runs
the control actions.

**State callbacks (R9-F3).** `InitHk` of `Light` and `Outlet` registers an
`onStateUpdate` callback on the output while an expiry may already be
writing to it (observation starts before HomeKit). Wago's setter and
Shelly's status handler read that callback under their mutex (`mu`,
`ioMu`), but registration assigns it without. Registration takes the same
mutex in both drivers; this joins the prerequisites, with a `-race` test of
an expiry write across the registration.

**Timed control (R1-F3, R2-F2, R3-F4, R4-F6).** For a member device of an
enabled controller, every
`timedController` operation runs inside the entry's slot and its bookkeeping
is keyed by the entry; for other devices it is keyed by the device object and
behaves as today. `tc.mu` only guards the map. Today `tc.mu` is also what
orders two timed requests for one device, from prior-state capture through
the write to revert registration. That ordering is kept for devices without
an entry, and for every device when the controller is not enabled, by a
per-device mutex held over the same span (R11-F3); it is not held across
other devices' driver calls. Because `tc.mu` is no longer held across the
write, `Close` could clear the map while such a request is still writing
and the request would then register a revert on the closed instance. The
timed controller therefore gets its own `closed` flag under `tc.mu`:
`Close` sets it and cancels the entries in one step, and registration
checks it and creates no timer when it is set. This holds for every device,
with auto-off enabled or not (R12-F2).

- `SetValueFor(dev, state, d)`: take the slot; determine the revert target
  (the pending revert's target if it replaces one, else the effective power
  state). If neither is available (no pending revert, outside the trust
  window, and the read fails), return an error without writing; the provider
  reports it as a failed control result. Today's "assume the opposite"
  fallback would let `set_for(off)` on a load that is already off switch it
  on later (R5-F4); it stays only for unmanaged devices. Then power write. If the write is refused or rejected, stop: no revert
  is registered and any existing one stays as it was. Otherwise register the
  revert with a fresh token and start its timer; release.
- Revert callback: take the slot; if its token is no longer the registered
  one, do nothing; otherwise remove it and do the power write (command).
- Expiry (holding the slot): when its off is accepted, remove the entry's
  registered revert, whichever member created it.

A revert that lost the slot to an expiry finds its token gone and writes
nothing; one that won is an ordinary command (off clears the deadline, on
starts a fresh period) and the expiry behind it fails admission. A `set_for`
that arrives while an expiry holds the slot runs after it, complete with its
revert. When a revert and an expiry are due at the same instant either order
is possible and both end consistently (AC8).

**Buttons and failed `Setup` (R8-F1, R9-F1).** Today `NewButton` subscribes
to its input as it is constructed, so one button can act on hardware before
a later part of `Setup` fails (for example a later button naming a missing
device); an on issued that way would lose its deadline with the failed
candidate. Subscription is therefore split from construction: `Setup`
builds and resolves every button first and subscribes them all
(`Button.start()`) only after its last fallible step, immediately before
starting observation. A candidate whose `Setup` fails has issued no button
command. As a second guard `Setup` still closes the controller on every
error return, with the same `Close` as below.

**Shutdown and reload (R1-F2, R2-F4, R3-F6, R4-F4).** `Close` marks the
controller closed, cancels timers and readers, then waits up to
`autoOffCloseWait` (10 s) for writes and reads counted in flight. Because admission
checks `closed` under the controller mutex, nothing is admitted after that:
commands, reverts and expiries queued behind a slow write are refused.
`SwKit.Close` closes drivers afterwards.

What remains, stated for approval (Q13): writes already inside a driver when
`Close` runs cannot be interrupted. There can be at most one per output (the
slot), so up to one per managed output in total. Any still running after
10 s (a wedged driver, or Grenton calls queued on its shared gate) may reach
the hardware, as an on or an off, after the new instance has started. If
that is an on for a device whose auto-off was removed in the new config,
nothing switches it off again. This is how in-flight commands behave at
reload today for every device; the change limits it for managed outputs and
does not remove it. Reload as a whole also still waits for the sync ticker
and driver `Close` (CLAUDE.md accepted issue 2).

Timers use an injectable `afterFunc` and `now`.

### State and API (R1-F11)

`app.DeviceState` gains `AutoOffSeconds int` and `AutoOffAt time.Time`;
`app.AppState` gains `AutoOffRunning bool` (false in the standalone TUI). The
state provider resolves the controller and device under `p.mu` and reads the
entry's deadline after releasing it. The state provider still reads driver
state synchronously as it does today, so a snapshot can wait behind a driver
that is busy with a write; this change does not alter that (R4-F9).

| JSON field (control `/api/devices`, diagnostics `/api/state`) | Present when | Value |
| --- | --- | --- |
| `auto_off_seconds` | a period is configured for the device, whatever its state | the device's own configured period |
| `auto_off_in_ms` | a deadline is running for the device's output | remaining time, at least 1 |

Relative time, like `last_event_age_ms`, because client clocks are not the
controller's. Additive: the API version in `/api/info` is unchanged, and
clients treat missing fields as "no auto-off" (an older controller, or a
newer Presto against an older controller). Clients hide the countdown while
the device has a pending power command, an unknown state (`state_error`) or
stale polls. Both agent tool serializers (`agent/tools_info.go`,
`agent/tools_device.go`) and both server response types carry the fields.

### UI

| Surface | Change |
| --- | --- |
| TUI config editor (`ui/tui/config_editor.go`) | "Auto off" text field on Light, DimmableLight, Outlet, using the shared grammar. |
| Web config editor (`server/web_static/schema.js`) | Same field on the same three panels, same grammar and messages. |
| TUI dashboard (`ui/tui/tui.go`) | Remaining time next to devices; configured period in the device detail. In `cmd/tui`: the period, and a note that timers are not running in this program. |
| Diagnostics web UI (`server/web_static/app.js`) | Remaining time on the device rows. |
| Control web UI (`control.js`, `control.css`) | "off in 12m" on the tile/row in all three styles, counted down locally between polls. |
| Presto (`presto/src`) | Remaining time on the device detail screen; mock server and model test updated (Q7). |
| AI agent tools | `list_devices` and `get_device_state` report period and remaining time. |

### Rollout and rollback (R1-F14)

- Upgrade: nothing changes until a period is configured. A configured timer
  takes effect at the next start or reload; devices already on get a full
  period from then.
- Rollback to an older binary: it ignores `AutoOffSeconds` (no enforcement)
  and any save from its editors rewrites the config without the field. The
  provider already writes a timestamped backup next to the config on every
  save (`config_provider.go:299-318`); restore from it after rolling forward.
  The daemon and the standalone TUI binary should be upgraded together.
  README documents this and the limits above.

### Exclusions

- No HomeKit representation (HomeKit has no auto-off characteristic for
  lightbulbs or outlets).
- No persistence of running timers across restart or reload.
- No per-activation override UI (Q8), no editor support for ColorLights (Q9),
  no auto-off for scenes (Q2), no auto-off in the standalone TUI (Q12).
- No confirmation of an off by readback, and no "overdue" state (Q14); no
  per-output freshness from drivers (Q15).
- No deadlines pushed into driver interfaces; a wedged driver call is handled
  as described, not eliminated.
- `timedController` changes are limited to the rework described above; its
  behaviour for devices on unmanaged outputs is unchanged.

### Alternatives considered

- **Reuse `timedController`.** It restores a captured prior state after one
  explicit call; auto-off is a standing rule driven by observed state. They
  stay separate and meet in the entry slot.
- **Command path only (no observation).** Wall-switch and other-controller
  switch-ons would never time out, and a restart would leave lights on.
- **Observation only (no command hooks).** Cannot see "switched on again"
  while already on, and reacts late.
- **Post-write notification hooks instead of routing the write through the
  entry (r1).** Rejected after R1-F1: without a shared ordering a superseded
  expiry could switch off a device that was just switched on.
- **Observation on the sync ticker (r1); one reader per device (r2).**
  Rejected after R1-F6/R2-F5: a slow read would stall HomeKit sync and
  reload, or add concurrency inside a driver.
- **One timer per device on a shared output (r2).** Replaced after R2-F8 by
  one entry per output.
- **An "off pending" state with retries until readback confirms (r2–r4).**
  Dropped after four review rounds (R2-F3, R3-F1, R3-F2, R4-F1–F3): with the
  drivers' cached and late readings a confirmation cannot be told apart from
  a stale value, nor a failed off from someone switching the device on again,
  and every refinement added states and races. The level-based rule gives a
  weaker but honest answer (Q14) with one piece of state.
- **Auto-off in the standalone TUI (r2–r4).** Dropped after R4-F8; see Q12.
- **Per-output freshness evidence from drivers, and lock-free access to
  Wago poll results.** Would close Q14, Q15 and Q17 but means changing driver
  interfaces; left for a follow-up.

## Implementation steps and dependencies

Each step compiles and passes tests on its own.

1. **Config, grammar, preflight.** `AutoOffSeconds` on the four device config
   structs and three edit configs; `app.MaxAutoOffSeconds`, the range check,
   `app.ParseAutoOff`; `(*SwKit).Preflight` and its call sites (ordered before
   any teardown in `performReload`); config provider mapping both ways.
2. **Prerequisites.** GPIO lifetime fence (no pin access after unmap);
   nil-HomeKit guards in `Light`, `Outlet` and `DimmableLight` `Sync`; synchronised output state reads in the mock,
   Grenton and Shelly drivers, each with a focused `-race` test (concurrent
   refresh for Grenton, late matching for Shelly); concurrency-safe fake
   `DigitalOutput`, `AnalogOutput` and `RgbwOutput` with scriptable lag,
   cached-equality skipping, errors, blocking, and Wago-style one-second
   validity.
3. **Controller.** `auto_off.go` as specified, with fake clock tests; read the
   Wago poll interval for Q10.
4. **Timed control rework** (`timed_control.go`): operations inside the
   entry slot for member devices, entry/device keys, tokens, `tc.mu` never
   held across a device call.
5. **Devices and wiring.** `powerWrite`/`rawPowerState` and the routing on
   Light, Outlet, ColorLight, DimmableLight (digital and analog-only paths,
   managed `Toggle`); `Setup` builds entries per output before buttons
   are constructed, warns about shared and mixed-role outputs and starts the
   observer when enabled; `EnableAutoOff` before `Setup` at daemon start and
   in `performReload`; `Close` order (controller, scenes, drivers).
6. **State and APIs.** `DeviceState`/`AppState` fields, state provider,
   control API and `/api/state` JSON.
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
- AC4: Renewal. An on command (`SetValue(true)`, as buttons, scenes, web,
  TUI and agent issue it) to a device that is on restarts the full period,
  including the analog-only no-op case; a no-op starts no trust window. An
  analog-only on that the driver accepted while the reading stays off,
  followed by a second on 10 s later (inside the trust window), is written
  to the driver again; an on within 3 s of a level written through another
  member of the same output writes nothing and keeps that level, but is
  written when the driver read fails in that time; an on
  inside the trust window of an accepted off is written even when the
  reading still shows a positive level. On a light with a separate power
  output, an accepted brightness or colour change restarts a running period
  and does nothing when no deadline is running; a brightness write blocked in
  a different driver from the power output does not delay that output's expiry. Analog-only: a dim-down by 10 from 60% that gets the slot
  after the expiry leaves the light off with no deadline, and one that gets
  it first writes 50% and restarts the period; any accepted
  positive level sets a full period, the minimum clears it; with a wall
  switch-off and an off reading overlapping a positive level write, the
  reading is discarded and the deadline from the write stands. A light on
  before the observer has read it gets its deadline at the next pass. Two
  analog-only members of one output: off through one, then on through the
  other before the driver's reading changes, writes the on. `Toggle` on a
  member right after an expiry took the slot acts on the state after the
  expiry. A repeated HomeKit "on" is not covered (Q18). — unit tests with a
  lagging fake.
- AC5: Ordering. With an expiry callback held at a barrier *before it takes
  the slot*, a newer on command, and separately a newer off, wins: the final
  output matches the newer command and, for on, a full new period is armed. A
  rejected command while a deadline is running leaves that deadline in force.
  A read that starts before or during a write and returns after it is
  discarded. A reading cannot be applied between an expiry's admission and
  its write, nor between a write finishing and its result being published. —
  barrier tests.
- AC6: Observation. Outside switch-on sets a deadline from the first applied
  reading; outside switch-off clears it; readings from reads started inside
  the trust window are ignored, later ones applied; an outside off/on between
  two readings keeps the original deadline. A Wago-style fake whose reading
  is valid for one second after each 20 s poll (window 40 s) has its outside
  switch-on picked up at the first poll after the window; when the scan
  after a poll is delayed past the one-second validity by a concurrent write,
  it is picked up at the next poll instead (Q17). — tests with lagging
  fakes.
- AC7: Off delivery. (a) A rejected expiry write is tried again after
  min(N, 60 s), repeatedly while the deadline stays, until accepted, with
  one Warn; a newer command in between supersedes it, and an eligible off
  reading between a rejected expiry and its retry clears the deadline so no
  further off is written. (b) An accepted off after which the device still reads on
  past the trust window gets a new full period and a second off at its end
  (Q14); so does a fake that skips writes equal to its stale cache; if reads
  fail for a while after the off, the new period starts at the first
  successful on reading. (c) An
  accepted off followed by an outside switch-on inside the trust window gets
  a full new period from the first post-window reading, and no off before
  that. — fake clock tests.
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
  expiry holds the slot runs after it and keeps its revert at T; on a lagging
  driver, `set_for(off, T)` right after an accepted on captures "on" and
  restores it at T; with no pending revert and an unreadable state outside
  the trust window, `set_for` returns an error and writes nothing; with `set_for(on, 6 s)` from off and a 5 s period whose expiry write is
  rejected, the revert at 6 s still switches off; a rejected first `set_for`
  registers no revert, and a
  rejected replacement leaves the earlier revert in place; a timed off
  through one member of a shared output followed by an on through another and
  an expiry leaves no revert that switches the load back on; `SetValueFor` on
  a device whose driver call blocks does not block `SetValueFor` on another
  output. On a device without an entry, and on any device with the
  controller not enabled, a timed off that overlaps a timed on still in its
  driver write waits for it and inherits its revert target, as today. — table-driven fake clock tests.
- AC9: Teardown. Old and new instance share fake outputs. With writes in
  progress on two outputs of the old instance (an expiry off and an ordinary
  on) and further commands queued behind each: `Close` returns within the
  bound once the writes are released; the queued commands write nothing; no
  further old-instance write is admitted; the new instance sets a full period
  for a device it finds on. With the writes blocked past 10 s, `Close`
  returns anyway and exactly those two writes land later (Q13), and when they
  return they set no deadline and register no revert. A `set_for` paused
  after its write result is published and before it registers its revert,
  with `Close` run in between, registers nothing and leaves no timer. A reading
  that returned "on" from the driver before `Close` and is applied after it
  creates no deadline and no timer. Failed setup: with an injected
  push-event emitter that delivers an event as soon as it is subscribed, and
  a later button that fails to resolve, `Setup` returns the error, the
  emitter was never subscribed and no on or off was written. A `Toggle` and
  a `set_for` waiting for the slot while `Close` runs make no driver call,
  read or write, when they get it; the same toggle issued through the
  provider returns a failed result and makes no driver call either. An
  analog-only command held in its preliminary level read while `Close` runs
  makes no setter call when the read is released. A timed request on a
  device without an entry, held in its initial write while `Close` runs,
  registers no revert when the write returns; the same with the controller
  not enabled. A `set` and a `set_for` through the provider on a lagging
  driver acknowledge the requested state. GPIO fence,
  tested on the GPIO driver with its memory access stubbed: with a pin read
  and a pin write each held just before the access while the bound expires
  and `Close` runs, neither touches the mapping after unmap; both return an
  error. — unit and driver tests.
- AC10: Readers. A blocked read on one driver's device does not delay
  observation or expiry for a device on another driver. With that read still
  blocked, the controller's `Close` returns at its bound (10 s), tested with
  a fake whose own close returns independently. Devices
  on the same driver are read one at a time. `-race` runs are clean for: the
  mock driver through `Setup` with auto-off enabled, concurrent commands and
  state-provider reads; Grenton output reads during a refresh; Shelly output
  reads during late device matching. — unit and driver tests.
- AC11: Identity. Two devices with the same name on different outputs have
  independent timers and reported state. Two devices on one output, one
  configured and one not, and separately both configured with different
  periods: a switch-on through either sets the shared deadline with the
  shortest period and `Setup` warns. An analog output used as brightness by
  one device and as power by an analog-only device: `Setup` warns (Q11). —
  unit tests.
- AC12: Editors: saving from the TUI editor and the web editor persists the
  value; clearing it removes the field; malformed, fractional and
  out-of-range input is rejected with the previous value kept; both
  boundaries accepted; an unrelated save from the TUI, the web config editor
  and the Scene Studio keeps the field; a hand-set ColorLight value survives a
  save. — config provider, server and TUI tests; Scene Studio and web editor
  round trip checked in a browser by the agent.
- AC13: `/api/devices` and `/api/state` follow the presence table for
  unconfigured, configured with no deadline, and deadline running; a second
  member of a shared output reports its own period (or none) and the shared
  remaining time; both agent tools report the fields; Presto model test
  passes with and without the fields. — handler, agent and `presto/sim`
  tests.
- AC14: Entry points. A button with `DisableHomekit` false whose emitter
  fires at subscription, before HomeKit initialisation and with no PIN
  configured, does not panic, performs its control action and the device
  gets its deadline. Through the daemon's `startServices` with no HomeKit
  PIN and a Light and an Outlet whose `DisableHomekit` is false: forced sync
  ticks do not panic, a device found on at start and an outside switch-on get
  a deadline. A command issued through the provider at the first moment the
  instance is reachable, at startup and right after a reload's provider swap,
  with lagging readback, gets its deadline from the command; so does a button
  event delivered by an already-running input while `Setup` is still
  returning. Through `Setup` alone (the `cmd/tui` path): commands reach the
  output, no deadline is ever set, and the state says timers are not running;
  `set_for(on, 60 s)` on a device with a 5 s period keeps it on for 60 s and
  then reverts, as today. Through `startServices` with a PIN and a forced
  sync on the first tick, `-race` is clean and nothing panics.
  — tests with the mock driver.
- AC15: `go test -race ./...`, `go vet ./...` and the `presto/sim` checks
  pass.
- AC16: On real hardware, a Shelly output and a Wago output each switch off
  after the period when switched on from HomeKit, from a button and from the
  device's own wall switch. — user, on site; cannot be verified by the agent.
- AC17: TUI editor, web editor, TUI dashboard, diagnostics UI, control UI
  (three styles) and Presto simulator show the field and countdown legibly. —
  agent via screenshots/simulator, user confirms.
