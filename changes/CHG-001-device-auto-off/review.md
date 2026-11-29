# Reviews and decisions

## Round 1

Date: 2026-11-29
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision(s): r1 @ 129cd73

### Findings and dispositions

#### R1-F1 — Blocking — A superseded expiry can turn off a newly switched-on device

The [expiry sequence and accepted race](plan.md#L117) release the controller mutex before writing off. A new on command can finish and restart the timer in that gap, then the old expiry can turn the device off and cancel the new deadline. The gap can last as long as a driver call. The provider releases its read lock before calling `SetValue`, and Light, Outlet, ColorLight and digital DimmableLight writes have no device-level command ordering. An observation that started before a command can also publish a stale result after that command. This conflicts with the user requirement to reset on a new on command and with AC3–AC4. [state_provider.go:673](../../state_provider.go#L673), [light.go:140](../../light.go#L140), [outlet.go:131](../../outlet.go#L131), [color_light.go:158](../../color_light.go#L158), [dimmable_light.go:389](../../dimmable_light.go#L389).

**Suggested fix.** Define per-device ordering for command writes, timer transitions and expiry, with the generation checked after obtaining the device's command slot. Define how observations begun under an earlier generation are discarded. Keep controller-wide and provider locks out of driver calls. Use a barrier-controlled test where a newer on or off command wins before an old expiry reaches its write, plus a stale-observation test.

Disposition: Fixed in r2. Power writes and timer transitions for a configured device are ordered by a per-entry `cmdMu`, with the generation checked after taking it; overlapping observations are discarded by generation ("Ordering", "Observation"; AC5).

#### R1-F2 — Blocking — Closing the old instance leaves an in-flight expiry unaccounted for

The [Close claim and AC7](plan.md#L124) cover a callback that checks its generation after close. An expiry that passed its check and released the mutex can call the old driver during or after teardown. Reload waits for the ticker, then closes the old drivers and starts the new instance. It has no join for an expiry. A Grenton driver closes with no readiness change, so a late write through the old instance can still reach the same physical load once the replacement instance is running. [cmd/app/main.go:125](../../cmd/app/main.go#L125), [swkit.go:523](../../swkit.go#L523), [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349).

**Suggested fix.** Specify when shutdown stops admitting old-instance writes and how an already-started write is bounded, cancelled, drained or explicitly handled before replacement. Account for the current context-free driver calls so reload does not wait indefinitely. Test a callback queued before Close and a delayed driver write that overlaps reload, with both instances targeting the same output.

Disposition: Fixed in r2. `Close` stops admitting writes, then waits up to 5 s for writes already started before drivers are closed; a write wedged beyond that is logged and falls under CLAUDE.md accepted issue 2 ("Shutdown and reload"; AC9). The same exposure in the existing `timedController` and scene delayed steps is not widened or addressed by this change.

#### R1-F3 — Blocking — A timed revert can undo auto-off

[Q6, the exclusions and AC8](plan.md#L54) say the earlier timer wins and timed control is unchanged. `SetValueFor` captures the prior state and its callback later writes it unconditionally. For a device already on, issuing `set_for(on, 60)` with a 10-second auto-off leaves it off at 10 seconds and turns it back on at 60 seconds. A superseded callback can also delete a replacement pending entry because it deletes by name with no generation check. A timed off that reverts to on needs its own expected behavior. [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:66](../../timed_control.go#L66), [timed_control.go:78](../../timed_control.go#L78), [state_provider.go:798](../../state_provider.go#L798).

**Suggested fix.** Resolve the precedence rule with the user and specify which reverts stay valid after auto-off, manual commands and replacement. If auto-off wins, invalidate the relevant stale revert through the same per-device ordering used for expiry. Replace AC8 with expected output histories for both starting states, both timed targets, both deadline orders and a retrigger.

Disposition: Fixed in r2, pending user confirmation of the rule (Q6). Auto-off expiry cancels the device's pending `set_for` revert; `timedController` gets `Cancel` and a generation check in its callback; AC8 is now a table of expected histories.

#### R1-F4 — Blocking — A failed Shelly off can suppress every proposed retry

The [expiry and observation rules](plan.md#L105) clear the deadline before a void `SetValue(false)` call and rely on subsequent successful reads to re-arm. A Shelly write failure stores `setError`. Both light and switch readback return that health error, and a subsequent status refresh updates reported state without clearing it. The observation loop therefore keeps ignoring the device even after connectivity recovers. There is also no device acknowledgement on a successful MQTT publish. A failed expiry can leave an energised output with no deadline or further off attempt. [swkit.go:129](../../swkit.go#L129), [light.go:140](../../light.go#L140), [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:140](../../drivers/shelly/shelly_device.go#L140), [drivers/shelly/shelly_device.go:193](../../drivers/shelly/shelly_device.go#L193), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222), [drivers/shelly/shelly_device.go:238](../../drivers/shelly/shelly_device.go#L238), [mqtt/mqtt_rpc.go:175](../../mqtt/mqtt_rpc.go#L175).

**Suggested fix.** Give expiry a way to distinguish rejected writes, accepted requests and confirmed off. Specify retry timing, logging and visible state after an overdue off. Preserve the retry obligation through a read error, and cancel it when a newer command supersedes it. Add a test where the first off fails, reads keep returning the write error after reconnection, and a later off succeeds. Add a separate test for a publish that receives no device readback.

Disposition: Fixed in r2. New `offPending` state: the off is retried every 30 s until a read confirms off or a newer command supersedes it; read errors do not clear it; the device is reported overdue ("Failed or unconfirmed off"; AC7).

#### R1-F5 — Blocking — Invalid hand-edited periods can take a running controller offline

The [config validation proposal](plan.md#L71) rejects invalid periods in `Setup` and the editable-config validator. Reload only unmarshals into the candidate before stopping the old ticker and closing the old drivers. A hand-edited `AutoOffSeconds: -1` is valid JSON and would reach the new range check after teardown. The setup-error branch returns the old pointers with their services already stopped. This path is especially relevant to Q9, which directs ColorLight users to edit the file by hand. [cmd/app/main.go:69](../../cmd/app/main.go#L69), [cmd/app/main.go:118](../../cmd/app/main.go#L118), [cmd/app/main.go:137](../../cmd/app/main.go#L137), [server/config_edit.go:104](../../server/config_edit.go#L104), [ui/tui/config_editor.go:394](../../ui/tui/config_editor.go#L394).

**Suggested fix.** Put the shared four-type range check in a pure preflight used before stopping the active instance, and retain validation in `Setup` for direct callers. Add a reload criterion proving that an out-of-range hand edit leaves the old instance and its timers active and logs the offending device.

Disposition: Fixed in r2. Hardware-free `(*SwKit).Preflight` runs before `performReload` stops anything, before `Setup` in both binaries, and inside `Setup` ("Config"; AC2).

#### R1-F6 — Major — One slow read can stall all observation and delay reload

The [ticker wiring](plan.md#L105) runs every configured `GetState` inline on the shared sync goroutine. Grenton reads can refresh over HTTP with a 4.5-second network timeout while using a shared gate lock. This gives even a HomeKit-disabled device a way to delay observation of unrelated devices, HomeKit sync and the `tickerDone` barrier used by reload and shutdown. Releasing the controller mutex alone does not address the barrier. [swkit.go:494](../../swkit.go#L494), [drivers/grentonio_driver.go:20](../../drivers/grentonio_driver.go#L20), [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182), [cmd/app/main.go:125](../../cmd/app/main.go#L125), [cmd/app/main.go:370](../../cmd/app/main.go#L370).

**Suggested fix.** Define the observation cadence, how slow devices are isolated, and the bound on outstanding reads and lifecycle waits. Test that a slow read on one device leaves other devices' observation and expiry functioning, and that reload follows the specified wait policy.

Disposition: Fixed in r2. Observation has its own loop, one outstanding read per device, never joined by reload or shutdown ("Observation"; AC10).

#### R1-F7 — Major — The trust window cannot establish when the hardware actually changed

[Q3, Q10 and AC5–AC6](plan.md#L51) use a fixed ten-second window and current boolean reads to infer transitions. Grenton can return its cached state for 20 seconds and skip an off write if its cache still says off. With a short auto-off period, both the scheduled off and the trust window can pass before the original on becomes visible. Wago reads a cached process image at a configurable poll interval, while Shelly health tracks a device-wide refresh and does not establish that a particular output updated after the command. An external off/on sequence between samples is also indistinguishable from continuous on. These cases conflict with the stated guarantee measured from the last switch-on. [drivers/grentonio_driver.go:20](../../drivers/grentonio_driver.go#L20), [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/wago_driver.go:295](../../drivers/wago_driver.go#L295), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222).

**Suggested fix.** Define the guarantee in terms of accepted commands, observable transitions and driver availability. Choose a driver-specific confirmation strategy or state the supported limits for cached and missed transitions. Resolve Q10 before approval and test a timer shorter than readback lag, a lost confirmation and an external off/on cycle between observations.

Disposition: Fixed in r2. The guarantee is restated in terms of accepted commands and first observation, with the per-driver lag and the missed off/on case as stated limits; Q10 resolved (30 s, with the reasons every error direction is benign); AC6 covers a period shorter than the lag, lost confirmation and an unobserved off/on.

#### R1-F8 — Major — The analog-only command rules mishandle repeat on and brightness crossing the power threshold

The [hook rules and AC4](plan.md#L93) require a successful write and use `Touch` for brightness. A repeat `SetValue(true)` on an analog-only light is intentionally a no-op at the driver and returns early, so a successful-write hook misses the requested renewal. Brightness at the native minimum is a power-off, while a level above it can power on. Treating both as touches resets a deadline when switching off and defers a commanded on to polling. `GetState` can also report the optimistic pending level as if it were driver confirmation. [dimmable_light.go:202](../../dimmable_light.go#L202), [dimmable_light.go:233](../../dimmable_light.go#L233), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:354](../../dimmable_light.go#L354), [dimmable_light.go:408](../../dimmable_light.go#L408), [drivers/shelly_driver.go:874](../../drivers/shelly_driver.go#L874).

**Suggested fix.** Define which accepted no-op commands renew the deadline and which native brightness changes arm, reset or disarm it under the existing command ordering. Specify how raw confirmation differs from the pending analog level. Test repeat on, brightness-to-minimum, off-to-positive brightness and a rejected analog write.

Disposition: Fixed in r2. Command mapping table: accepted no-op on renews; analog-only brightness to minimum is off, from off to a positive level is on, otherwise touch; observation uses the raw driver reading, not `readLevel` (AC4).

#### R1-F9 — Major — Per-name lookup can associate a timer with the wrong device

The [state lookup](plan.md#L124) proposes `Remaining(name)`. The editable-config uniqueness check enumerates five editable types and leaves out ColorLights. Raw setup resolves physical devices and outputs without that editor validation. Duplicate names can return another device's deadline or collide if used as controller keys. Two entries aliased to the same power output can also present two deadlines for one load, and the shorter one would switch it off for both. [app/config_validate.go:172](../../app/config_validate.go#L172), [app/config_validate.go:199](../../app/config_validate.go#L199), [config_provider.go:89](../../config_provider.go#L89), [swkit.go:317](../../swkit.go#L317), [swkit.go:342](../../swkit.go#L342), [state_provider.go:226](../../state_provider.go#L226).

**Suggested fix.** Key registration and snapshots by device identity within the captured instance. Decide how to handle multiple devices sharing one power channel, including driver aliases, and verify that independent devices with the same display name cannot affect one another's timer or displayed state.

Disposition: Fixed in r2. Entries are keyed by device object; shared outputs are allowed with a preflight warning (Q11; AC11).

#### R1-F10 — Major — Standalone TUI and no-HomeKit operation need explicit coverage

The [all-levels scope and ticker wiring](plan.md#L36) do not identify `cmd/tui`. Standalone TUI sets up and controls real devices but starts neither ticker nor HomeKit, so command hooks could arm while external and startup state is never observed. Simply starting the existing ticker there would run Light and Outlet `Sync` paths that expect initialized HomeKit internals when `DisableHomekit` is false. The same absence of HomeKit initialization is possible in the main command when no PIN is configured. [cmd/tui/main.go:59](../../cmd/tui/main.go#L59), [cmd/app/main.go:82](../../cmd/app/main.go#L82), [light.go:90](../../light.go#L90), [outlet.go:82](../../outlet.go#L82).

**Suggested fix.** Decide whether standalone TUI is part of the auto-off runtime scope. Specify the observer lifecycle and state behavior for each supported entry point without HomeKit, and test startup and an external switch-on with HomeKit absent.

Disposition: Fixed in r2. The observer is started by `Setup` and needs neither the sync ticker nor HomeKit, so it runs in `cmd/tui` and without a HomeKit PIN (Q12; AC14).

#### R1-F11 — Major — The period and countdown have conflicting API presence rules

The [state and API contract](plan.md#L136) defines a configured period independently of an armed deadline. [AC10](plan.md#L245) says both fields disappear when the timer is idle. That would prevent control API consumers from showing the configured period for an off device. Both handlers have their own response types. The web and Presto clients can also show a pending, unknown or stale power state while holding an older timer snapshot. A displayed zero can mean a sub-millisecond remainder, an overdue switch or no timer if the presence rule is left implicit. [server/control_server.go:197](../../server/control_server.go#L197), [server/control_server.go:230](../../server/control_server.go#L230), [server/web_server.go:215](../../server/web_server.go#L215), [server/control_static/control.js:183](../../server/control_static/control.js#L183), [presto/src/model.py:518](../../presto/src/model.py#L518), [presto/src/model.py:594](../../presto/src/model.py#L594).

**Suggested fix.** Define independent presence and units for both fields, including configured-but-idle, overdue, unavailable and unconfigured states. Specify display behavior during pending commands and stale snapshots. Add handler assertions for each state, client tests for an older server that omits the fields and assertions for both agent tools' separate serializers. [agent/tools_info.go:74](../../agent/tools_info.go#L74), [agent/tools_device.go:223](../../agent/tools_device.go#L223).

Disposition: Fixed in r2. Presence table for `auto_off_seconds`, `auto_off_in_ms`, `auto_off_overdue`; client behaviour for pending, unknown, stale and older-server cases; both agent serializers named ("State and API"; AC13).

#### R1-F12 — Major — ColorLight scope and verification need a decision and a viable fixture

[Q9 and AC1, AC9 and AC13](plan.md#L57) leave ColorLight editing to the config file despite the stated every-device and all-levels requirements. The exclusion is a user-owned scope assumption and the acceptance criteria need to say precisely where editing is available. A ColorLight needs `GetRgbwOutput` to succeed in `Setup`. Even the mock driver returns an error for RGBW, as do the other built-in drivers, so the proposed mock coverage cannot prove the ColorLight config loads. The mock digital output also stores an unsynchronized bool, making it unsuitable as-is for a concurrent observer/expiry test. [app/config.go:38](../../app/config.go#L38), [swkit.go:370](../../swkit.go#L370), [drivers/mock_io_driver.go:27](../../drivers/mock_io_driver.go#L27), [drivers/mock_io_driver.go:201](../../drivers/mock_io_driver.go#L201), [drivers/gpio_driver.go:302](../../drivers/gpio_driver.go#L302), [drivers/mcpio_driver.go:273](../../drivers/mcpio_driver.go#L273), [drivers/grentonio_driver.go:383](../../drivers/grentonio_driver.go#L383), [drivers/shelly_driver.go:486](../../drivers/shelly_driver.go#L486), [drivers/wago_driver.go:750](../../drivers/wago_driver.go#L750).

**Suggested fix.** Confirm the ColorLight editor exception. Name the fixture that will exercise ColorLight through setup, or state which parts can be tested with injected RGBW and digital outputs and limit AC1 accordingly. Use a concurrency-safe fake for timer and observation tests and include targeted race-detector verification.

Disposition: Fixed in r2 for verification: concurrency-safe fakes (step 2), ColorLight covered with injected outputs, AC1 limited accordingly, `-race` throughout. The editor exception for ColorLights remains a user-owned assumption (Q9) and is listed in the approval request.

#### R1-F13 — Minor — The editor duration grammar and invalid-input behavior are underspecified

The [editor table and AC9](plan.md#L149) give examples but leave fractional durations, malformed text, overflow, and out-of-range input open. The Go scene formatter can emit milliseconds. The current TUI numeric field silently clamps or ignores errors, and the browser numeric helper parses prefixes and clamps. Reusing those behaviors could silently save a different period from what the user typed. Both paths ultimately submit the integer field through the revision-checked save. The Scene Studio separately submits a full config payload, so it is another useful unrelated-edit regression case. [app/scene_step.go:81](../../app/scene_step.go#L81), [ui/tui/config_editor.go:909](../../ui/tui/config_editor.go#L909), [server/web_static/schema.js:2281](../../server/web_static/schema.js#L2281), [server/web_static/schema.js:2971](../../server/web_static/schema.js#L2971), [server/web_static/scenes.js:415](../../server/web_static/scenes.js#L415).

**Suggested fix.** Specify a common whole-second grammar, range checks and what each editor displays and retains after invalid input. Test clearing a period, malformed input, fractional units, both boundaries and preservation after an unrelated Scene Studio save.

Disposition: Fixed in r2. Shared grammar `app.ParseAutoOff` with a JavaScript twin; invalid input is rejected, never clamped; AC12 lists the cases including an unrelated Scene Studio save.

#### R1-F14 — Minor — Rollback can silently disable configured auto-off

The [compatibility statement and dependencies](plan.md#L71) cover legacy configs on the new version. The older binary parses the config into its old struct and saves by re-marshalling that struct. It will silently ignore the new field on load and remove it on an editor save. This matters for rollback after users have installed an opt-in timer they rely on. Presto also has its own deployment in Q7 and may be upgraded before the controller. [cmd/app/main.go:69](../../cmd/app/main.go#L69), [config_provider.go:276](../../config_provider.go#L276), [config_provider.go:356](../../config_provider.go#L356), [presto/src/model.py:574](../../presto/src/model.py#L574).

**Suggested fix.** Document when configured timers take effect on upgrade, the absence of enforcement on rollback, and how to preserve settings across rollback. Specify the updated panel's fallback when the old controller omits the fields.

Disposition: Fixed in r2. "Rollout and rollback" section; clients treat missing fields as no auto-off.

### Outcome

Outcome: Blocking findings R1-F1, R1-F2, R1-F3, R1-F4 and R1-F5.

Planner follow-up (2026-11-29): all 14 findings dispositioned as fixed in r2; none rejected or deferred. r2 goes to Round 2.

## Decisions
