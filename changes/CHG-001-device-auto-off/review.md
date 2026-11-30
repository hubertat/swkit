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

## Round 2

Date: 2026-11-29
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision(s): r2 @ 1d76900

### Round 1 follow-up

- **R1-F1 — Partially resolved.** The command slot orders expiry against accepted power writes. The observation and rejected-command cases still break the timer guarantee (R2-F1). [light.go:140](../../light.go#L140), [dimmable_light.go:389](../../dimmable_light.go#L389).
- **R1-F2 — Partially resolved.** The close gate and drain address callbacks that finish within the bound. The real write path can exceed that bound during ordinary driver operation, and newly queued writes need admission rules (R2-F4). [cmd/app/main.go:125](../../cmd/app/main.go#L125), [swkit.go:523](../../swkit.go#L523), [drivers/grentonio_driver.go:52](../../drivers/grentonio_driver.go#L52).
- **R1-F3 — Unresolved.** Q6 and AC8 define the normal histories. The proposed cancellation can deadlock or let a revert through (R2-F2). [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:66](../../timed_control.go#L66).
- **R1-F4 — Partially resolved.** `offPending` preserves retries through Shelly read errors. The exit rule still permits stale off readback to stop retries, leaving the load on (R2-F3). [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222).
- **R1-F5 — Resolved.** The preflight can run between parse and teardown. AC2 must exercise that ordering and check that the old instance stays live. [cmd/app/main.go:118](../../cmd/app/main.go#L118), [cmd/app/main.go:125](../../cmd/app/main.go#L125).
- **R1-F6 — Partially resolved.** The observer leaves the ticker goroutine free. Shared driver locks and state still undermine the promised isolation (R2-F5). [swkit.go:494](../../swkit.go#L494), [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182).
- **R1-F7 — Partially resolved.** The accepted-command and first-observation clocks are explicit, including the missed outside off/on limit. Q10 and AC6 still rely on cached readings that can produce a false confirmation (R2-F3). [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).
- **R1-F8 — Partially resolved.** The native minimum, off-to-positive brightness, accepted no-op on and raw analog readback are covered. The `touch` rule still substitutes timer state for power state (R2-F6). [dimmable_light.go:207](../../dimmable_light.go#L207), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:408](../../dimmable_light.go#L408).
- **R1-F9 — Partially resolved.** Object identity supports independent timer snapshots for same-name devices. The timed-revert key and the shared-output policy still need work (R2-F2, R2-F8). [state_provider.go:186](../../state_provider.go#L186), [state_provider.go:226](../../state_provider.go#L226), [timed_control.go:47](../../timed_control.go#L47).
- **R1-F10 — Partially resolved.** `Setup` reaches standalone TUI and can start the observer there. The daemon's uninitialized HomeKit path still blocks the no-PIN guarantee (R2-F7). [cmd/tui/main.go:65](../../cmd/tui/main.go#L65), [cmd/app/main.go:82](../../cmd/app/main.go#L82).
- **R1-F11 — Resolved.** The presence table distinguishes configured, armed and overdue, covers stale client snapshots and names both handler and tool serializers. [server/control_server.go:197](../../server/control_server.go#L197), [server/web_server.go:215](../../server/web_server.go#L215), [agent/tools_info.go:74](../../agent/tools_info.go#L74), [agent/tools_device.go:223](../../agent/tools_device.go#L223).
- **R1-F12 — Resolved.** An injected RGBW output makes constructor-level verification viable. The plan states the editor exception in Q9 and scopes AC1 accordingly. [swkit.go:370](../../swkit.go#L370), [drivers/mock_io_driver.go:201](../../drivers/mock_io_driver.go#L201).
- **R1-F13 — Resolved.** Both editors have a whole-second grammar and an explicit invalid-input rule. AC12 includes Scene Studio, which copies the full config before replacing `Scenes`. [ui/tui/config_editor.go:394](../../ui/tui/config_editor.go#L394), [server/config_edit.go:101](../../server/config_edit.go#L101), [server/web_static/scenes.js:415](../../server/web_static/scenes.js#L415).
- **R1-F14 — Resolved.** Rollback documents loss of enforcement and reserialization of the field, identifies the provider backup and defines the older-server fallback for Presto. [config_provider.go:276](../../config_provider.go#L276), [config_provider.go:303](../../config_provider.go#L303), [presto/src/model.py:518](../../presto/src/model.py#L518).

### Findings and dispositions

#### R2-F1 — Blocking — Observation can apply during a power write, and a rejected write can invalidate a live timer

[Ordering and Observation](plan.md#L133) bump the generation before the driver write and publish the command only after it returns. A read started after the bump can sample the old state while the write is in flight and apply after the write, because its generation still matches. The controller mutex also lets observation change `armed` after expiry checks it and before the off write. If a command fails, its single generation bump can invalidate an already scheduled expiry or retry even though AC4 says a rejected command leaves the entry unchanged. `SetValue` can be invoked concurrently after the provider releases its lock, and Wago reads a process image updated by its poller. AC5 places its barrier just before the expiry write, where expiry already holds the command slot and a newer command cannot complete first. [state_provider.go:673](../../state_provider.go#L673), [drivers/wago_driver.go:408](../../drivers/wago_driver.go#L408), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831).

**Suggested fix.** Define when a read may publish relative to a write in progress and keep the old deadline or retry valid when a write is rejected. Put observation transitions and expiry validation in the same logical order as commands without waiting on driver reads under the command slot. Place the AC5 barrier before expiry acquires the command slot to test supersession. Add cases for a read that starts during a write and a rejected command while a deadline or retry is active.

Disposition: Fixed in r3. `timerGen` changes only when the deadline changes, so a rejected write leaves the deadline or retry valid; readings are discarded when a write is in progress or overlapped the read (`writeSeq`); expiry sets `offPending` and its write bookkeeping in the same critical section as its validation; the AC5 barrier is before the slot.

#### R2-F2 — Blocking — Timed revert cancellation can deadlock or allow the revert to re-energize the device

[Timed control](plan.md#L202) calls `Cancel(dev)` while holding the auto-off entry's command slot. `SetValueFor` already holds `tc.mu` while it calls `dev.SetValue`, which would acquire the slot. That is the reverse lock order. A timer callback that checks its token and then calls `SetValue` can also lose the slot to auto-off in between. Once expiry releases the slot, the supposedly cancelled revert can turn the device on. The existing map uses the display name, so `Cancel(dev)` implemented against that key can also cancel the wrong device's revert. AC8 covers strict deadline inequalities but gives no outcome for a tie. [timed_control.go:15](../../timed_control.go#L15), [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:64](../../timed_control.go#L64), [state_provider.go:798](../../state_provider.go#L798).

**Suggested fix.** Define one per-device ordering for the timed command and revert registration, token validation when the revert takes the command slot, and expiry cancellation. Use device identity for the timed entry and release the timed-controller mutex before waiting on a command slot or making a driver call. Specify precedence when both deadlines are due, and extend AC8 with simultaneous expiry and queued superseded revert cases.

Disposition: Fixed in r3. `timedController` reworked: device-identity keys, no mutex held across a device call or slot wait, revert claims its token after taking the slot, expiry cancels the token while holding the slot; simultaneous deadlines and the queued superseded revert are in AC8.

#### R2-F3 — Blocking — A cached off reading can clear the retry while power is still on

[Q10, Observation and Failed or unconfirmed off](plan.md#L168) use a raw bool and a time window, then clear `offPending` on an off reading. With Grenton, a short accepted on command can leave the cached bit off. At expiry `Set(false)` reads the same cache and returns success without sending anything. The next observation can read that same off bit and clear the retry. If the last-command filter happens to ignore that reading, actual delivery still waits for a later retry and AC6's first off at N seconds is unproven. Shelly can report an old output bit after a successful publish without a new report for that output. Q10's Wago fallback also needs a policy for actual read availability: any configured poll period above one second makes cached reads report stale between polls, irrespective of the confirmation window. While the first off call is blocked, the current sequence leaves the entry `armed`, so the API can keep returning the minimum countdown after expiry instead of reporting overdue. [drivers/grentonio_driver.go:20](../../drivers/grentonio_driver.go#L20), [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222), [drivers/shelly/shelly_device.go:294](../../drivers/shelly/shelly_device.go#L294), [drivers/wago_driver.go:22](../../drivers/wago_driver.go#L22), [drivers/wago_driver.go:297](../../drivers/wago_driver.go#L297), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).

**Suggested fix.** Define what qualifies as fresh off confirmation on a cached output, and how an expiry requests off when the driver would otherwise skip it with a cached equality check. Make an expired off obligation visible while the first attempt is in flight. State any driver limits that change the first-attempt guarantee. Add an AC6/AC7 test with a cached off bit that predates on and survives the first expiry, plus a status check while the first write is blocked.

Disposition: Fixed in r3. A reading is believed only if its read started `autoOffConfirmWindow` after the last accepted write, so a stale cached off cannot end `offPending`; `offPending` is set before the first write; the cached-equality skip is a stated limit (Q14) covered by AC7(c); Wago window derived from its poll interval.

#### R2-F4 — Blocking — The reload drain can time out on an ordinary write and leaves queued device writes unguarded

[Shutdown and reload and AC9](plan.md#L210) justify five seconds with Grenton's HTTP timeout. A Grenton `Set` can first run a refresh request and then a set request, each with a 4.5-second client timeout and each waiting on the shared gate. A finite old-instance off can therefore reach the old hardware after the replacement starts. Grenton's `Close` does not stop it. The bounded controller wait also cannot bound a driver close that needs the mutex held by an outstanding write, as Wago does. In addition, the new per-device slot queues ordinary writes, but only expiry and retry check `closed`. A request already holding an old device pointer can acquire that slot after the drain and turn on the device with its controller closed. AC9 calls for one blocking fake and does not verify the same-output handoff requested in R1. [drivers/grentonio_driver.go:21](../../drivers/grentonio_driver.go#L21), [drivers/grentonio_driver.go:52](../../drivers/grentonio_driver.go#L52), [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182), [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349), [drivers/wago_driver.go:610](../../drivers/wago_driver.go#L610), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831), [state_provider.go:673](../../state_provider.go#L673), [cmd/app/main.go:132](../../cmd/app/main.go#L132).

**Suggested fix.** Gate queued writes at admission to the old entry's slot. Reconcile the bounded drain with actual driver latency and teardown, including the behavior of a finite call that outlives the wait and touches the replacement's load. If that overlap remains possible, state it as a reload tradeoff for approval. Test replacement targeting the same output, with an admitted expiry and an ordinary command queued on the old instance.

Disposition: Fixed in r3 for admission (every write through the slot is refused once closed) and the bound (10 s, above Grenton's two-request path). The remaining overlap of a call that outlives the wait, and the fact that reload still waits on ticker and driver close, are stated as a tradeoff for user approval (Q13). AC9 uses a shared output across old and new instance.

#### R2-F5 — Major — Per-device observation creates concurrency at shared drivers

[Observation and AC10](plan.md#L168) limit outstanding reads per device. Grenton refreshes every output under one `gateLock`, then output readers access `state` and `refreshedAt` without that lock. Concurrent per-device observers therefore introduce an unsynchronized read/write even with HomeKit disabled and no control requests. The shared gate can also delay other devices and the existing sync ticker while a refresh is blocked. Wago's polling holds a shared driver mutex across its network reads. The built-in mock has unsynchronized digital and analog state as well. A concurrency-safe fake for controller tests does not cover those real interactions or make AC14's mock-driver test race-safe. [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182), [drivers/grentonio_driver.go:230](../../drivers/grentonio_driver.go#L230), [drivers/wago_driver.go:408](../../drivers/wago_driver.go#L408), [drivers/mock_io_driver.go:27](../../drivers/mock_io_driver.go#L27), [drivers/mock_io_driver.go:73](../../drivers/mock_io_driver.go#L73), [swkit.go:494](../../swkit.go#L494).

**Suggested fix.** State the observation concurrency contract for shared drivers and make the supported read paths safe under it. Qualify isolation where devices share a driver lock. Run a race-enabled test through a supported driver and distinguish that from the independent-device blocking test in AC10.

Disposition: Fixed in r3. One sequential reader per driver, so no driver sees added concurrency; isolation is claimed between drivers only; mock driver output gets a mutex and Grenton's state reads go under its lock if `-race` confirms (step 2; AC10).

#### R2-F6 — Major — Adjusting an already-on light can leave it without the full period

[Q4 and AC4](plan.md#L65) say an accepted brightness or colour change on a powered light restarts the period. The [command mapping](plan.md#L154) acts only when the entry is `armed`. An outside switch-on just before the first observation can leave the entry `idle`, even when the analog-only light's own power decision already sees a positive level. An overdue light can still be on after a failed off, but an adjustment does not renew its period under the table's rule and the retry can switch it off. The two decisions produce different behavior from the same light power state. [dimmable_light.go:202](../../dimmable_light.go#L202), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:354](../../dimmable_light.go#L354), [color_light.go:85](../../color_light.go#L85).

**Suggested fix.** Specify which power state controls renewal under the command slot and what an adjustment does if off is pending. Match AC4 to that rule and cover a light that is on before the observer has armed its timer.

Disposition: Fixed in r3. `touch` is defined for all three states: restart when armed, full period when `offPending`, immediate observation when idle (AC4, AC6).

#### R2-F7 — Blocking — The no-PIN daemon can panic before startup observation

[Observation and AC14](plan.md#L168) promise no-PIN daemon support, but `startServices` always starts the sync ticker. The default first tick is after 330 ms and forces sync. `Light.Sync` and `Outlet.Sync` guard the `DisableHomekit` config flag but dereference uninitialized HomeKit fields if the PIN is absent and that flag is false. The default daemon can therefore panic before the one-second observation interval. The planned `Setup`-only test never starts that ticker. [cmd/app/main.go:23](../../cmd/app/main.go#L23), [cmd/app/main.go:82](../../cmd/app/main.go#L82), [swkit.go:494](../../swkit.go#L494), [light.go:90](../../light.go#L90), [outlet.go:82](../../outlet.go#L82), [outlet.go:104](../../outlet.go#L104).

**Suggested fix.** Include the narrow no-HomeKit sync guard needed for this supported mode and verify AC14 through daemon service startup with a Light and Outlet whose `DisableHomekit` flags are false. Keep the standalone TUI case as coverage of the observer without the daemon ticker.

Disposition: Fixed in r3. Nil-HomeKit guards in `Light`, `Outlet` and `DimmableLight` `Sync` are a prerequisite step; AC14 runs through `startServices` with `DisableHomekit` false.

#### R2-F8 — Major — A shared output can retain a timer from its previous on cycle

[Q11 and AC11](plan.md#L72) allow shared outputs and say that after the shorter timer switches the output off, observation cancels the longer timer. If both devices have recent accepted on commands, the longer timer's entry can ignore the genuine off read for the full Q10 window. With periods of 5 s and 10 s, a wall switch-on after the short timer fires can then be cut off by the 10-second timer from the previous cycle. A warning keyed by the raw config string would also miss Wago's global and module-relative IDs resolving to the same output. [swkit.go:342](../../swkit.go#L342), [swkit.go:356](../../swkit.go#L356), [drivers/wago_driver.go:682](../../drivers/wago_driver.go#L682), [drivers/wago_driver.go:702](../../drivers/wago_driver.go#L702).

**Suggested fix.** Define how the entries coordinate a confirmed off on a shared channel and what aliases the preflight warning can detect. In AC11, command on through both aliases, expire the short timer inside the trust window, then switch the shared load on again and verify that the previous long deadline cannot affect it.

Disposition: Fixed in r3. One entry per resolved power output with the shortest period (Q11, user-owned assumption); undetectable driver aliases stated as a limit; AC11 runs the reviewer's sequence.

### Outcome

Outcome: Blocking findings R2-F1, R2-F2, R2-F3, R2-F4 and R2-F7.

Planner follow-up (2026-11-29): all 8 findings dispositioned as fixed in r3; R2-F4's residual overlap is surfaced to the user as Q13. None rejected or deferred. r3 goes to Round 3.

## Round 3

Date: 2026-11-29
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision(s): r3 @ 70136cb

### Round 2 follow-up

- **R2-F1 — Partially resolved.** Separate timer and write generations preserve the deadline on error, and AC5 places the barrier before slot acquisition. Expiry still leaves a gap between its state transition and write admission (R3-F3). [state_provider.go:673](../../state_provider.go#L673), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).
- **R2-F2 — Partially resolved.** Object keys, releasing `tc.mu` before device calls, claiming under the slot and AC8's tie case address the original deadlock and claimed-revert race. Registering the initial command outside the slot still lets expiry cancel a newer request's revert (R3-F4). [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:64](../../timed_control.go#L64).
- **R2-F3 — Partially resolved.** The first blocked off is visible as overdue, and the window can exclude Grenton's 20-second cached equality skip. Retry scheduling can starve confirmation, and Shelly's output bit can outlive the window (R3-F1, R3-F2). [drivers/grentonio_driver.go:23](../../drivers/grentonio_driver.go#L23), [drivers/grentonio_driver.go:52](../../drivers/grentonio_driver.go#L52), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222), [drivers/wago_driver.go:824](../../drivers/wago_driver.go#L824).
- **R2-F4 — Partially resolved.** Slot admission rejects queued commands after close, and AC9 uses a shared load across instances. Q13 understates which admitted commands can overrun the drain (R3-F6). [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182), [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349), [cmd/app/main.go:132](../../cmd/app/main.go#L132).
- **R2-F5 — Partially resolved.** The per-driver reader bounds observer concurrency, and the mock needs both output types protected. The observer still overlaps Grenton's existing callers and Shelly's asynchronous matching (R3-F7). [drivers/mock_io_driver.go:27](../../drivers/mock_io_driver.go#L27), [drivers/mock_io_driver.go:73](../../drivers/mock_io_driver.go#L73), [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/shelly_driver.go:311](../../drivers/shelly_driver.go#L311).
- **R2-F6 — Partially resolved.** Idle now requests observation and overdue has a renewal rule. The latter can arm a light that is already off, contrary to Q4 and AC4 (R3-F8). [dimmable_light.go:207](../../dimmable_light.go#L207), [dimmable_light.go:220](../../dimmable_light.go#L220).
- **R2-F7 — Resolved.** The planned nil guards cover Light and Outlet, and DimmableLight already has one. AC14 exercises the actual no-PIN startup path, which always launches the ticker. [cmd/app/main.go:82](../../cmd/app/main.go#L82), [light.go:90](../../light.go#L90), [outlet.go:82](../../outlet.go#L82), [dimmable_light.go:316](../../dimmable_light.go#L316).
- **R2-F8 — Partially resolved.** Wago's global and module-relative IDs resolve to the same canonical output and can share one timer. Shelly has a power alias with a different string, and even aliases that share an entry can retain a timed revert (R3-F5). [drivers/wago_driver.go:682](../../drivers/wago_driver.go#L682), [drivers/wago_driver.go:853](../../drivers/wago_driver.go#L853), [drivers/shelly_driver.go:806](../../drivers/shelly_driver.go#L806), [drivers/shelly_driver.go:899](../../drivers/shelly_driver.go#L899).

### Findings and dispositions

#### R3-F1 — Blocking — Accepted retries can prevent off confirmation indefinitely

The observation rule starts the confirmation window after every accepted write, and the retry rule writes again after 30 seconds. With Wago polling every 20 seconds, the window is 40 seconds. Each successful retry restarts it before any read qualifies, even after the first off succeeds. At the default 30-second window, a retry can also win every time before the next one-second observation, or invalidate a read that started just before it. Wago's digital and analog reads also reject snapshots older than one second, regardless of the configured poll interval. The output can remain overdue indefinitely and later retries can switch it off after a new wall switch-on, beyond the stated confirmation period. [plan.md:174](plan.md#L174), [plan.md:190](plan.md#L190), [drivers/wago_driver.go:22](../../drivers/wago_driver.go#L22), [drivers/wago_driver.go:297](../../drivers/wago_driver.go#L297), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:874](../../drivers/wago_driver.go#L874).

**Suggested fix.** Give fresh readback an opportunity to complete before another accepted retry can invalidate it. Specify how Wago confirmation obtains a valid sample at the supported poll intervals. Exercise a healthy, lagging Wago-style read with a confirmation window longer than the retry interval and verify that overdue clears and later retries stop.

Disposition: Fixed in r4. Retries are no longer on a free-running interval: after an accepted off the entry waits for the first reading taken after the trust window, and only that reading (or a rejected write / no obtainable reading for a full interval) triggers another write. Each retry is followed by a full window for confirmation ("Pending off"; AC7 b, e).

#### R3-F2 — Blocking — Elapsed time cannot establish that Shelly reported this output

Q10 and AC7 treat a read started after the window as evidence of fresh off readback. Shelly returns a cached component bit and checks device-wide health. A partial update can refresh that health without updating the relevant component, and `Switch.Set` succeeds when the MQTT publish succeeds. If a short on period starts with a cached off bit, the load turns on without a status report, and the device never executes the published off, an eligible read can return that same healthy cached off bit and end retries while the load stays on. The same issue applies to the light component. [plan.md:71](plan.md#L71), [plan.md:174](plan.md#L174), [plan.md:190](plan.md#L190), [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:193](../../drivers/shelly/shelly_device.go#L193), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222), [drivers/shelly/shelly_device.go:294](../../drivers/shelly/shelly_device.go#L294), [mqtt/mqtt_rpc.go:175](../../mqtt/mqtt_rpc.go#L175).

**Suggested fix.** Require evidence that the component's power state was sampled after the off attempt, such as a correlated status response or suitable per-output freshness metadata. Keep the retry obligation when that evidence is absent. Extend AC7 with an old off bit that survives beyond the window while unrelated device status continues to arrive.

Disposition: Not fixed by design; surfaced to the user as Q15. Auto-off believes a driver's healthy reading as every other part of swkit does; per-output freshness evidence needs driver interface changes and is named as a possible follow-up. The plan no longer claims the window proves a fresh sample ("What auto-off relies on"). Awaiting user decision on Q15.

#### R3-F3 — Major — A read can apply between expiry validation and write admission

The expiry rule sets `offPending` under the controller mutex, then cancels the timed revert and starts write bookkeeping. As written, a read can apply in between and clear `offPending` while the callback still goes on to write. For example, a Wago poll can make an outside off visible in that gap, then a new outside on can occur before the previously validated write. Similarly, the ordinary command sequence clears `writing` before publishing the new `lastWriteOK` and timer state, leaving a reader a window to use the old trust time. The Round 2 disposition describes an atomic start that the plan does not require. [plan.md:150](plan.md#L150), [plan.md:164](plan.md#L164), [drivers/wago_driver.go:465](../../drivers/wago_driver.go#L465), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).

**Suggested fix.** Make expiry validation, the overdue transition and marking the write in progress one controller-mutex operation. Publish write completion and any accepted timer change in one operation as well. Keep the driver calls outside the controller mutex and cover the admission gap with a barrier test.

Disposition: Fixed in r4. Expiry validation, the `offPending` transition and write admission are one controller-mutex operation; write completion, trust time and timer change are published in one operation ("Power write", "Expiry"; AC5).

#### R3-F4 — Blocking — An expiry can cancel a timed request before that request sets the output

The timed-control sequence registers a token before calling `dev.SetValue`, which must then acquire the output slot. Consider a fresh `set_for(on, T)` with `T < A` arriving while the old expiry owns that slot. If the new token is registered just before the expiry calls `Cancel(dev)`, the expiry deletes it. The queued on still runs and arms a fresh auto-off at A, but its revert at T is lost. Two concurrent timed requests can also register in one order and write in the opposite order. The existing controller serializes the prior-state capture, initial write and scheduling, with the requested duration starting after the write returns. [plan.md:246](plan.md#L246), [plan.md:442](plan.md#L442), [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:64](../../timed_control.go#L64), [state_provider.go:798](../../state_provider.go#L798).

**Suggested fix.** Order prior-state capture, the initial timed write and its revert token with expiry and other timed requests in the same per-output slot. Preserve the original revert target on retrigger and the duration measured from the initial write. Keep `tc.mu` out of driver calls and slot waits. Add a barrier case for a new timed request arriving while expiry owns the slot.

Disposition: Fixed in r4. For member devices every timed-control operation (prior-state capture, write, revert registration, revert, cancellation) runs inside the entry slot; `tc.mu` only guards the map ("Timed control"; AC8 additions).

#### R3-F5 — Major — Aliases of one load can still have conflicting timers and reverts

The entry model uses `String()` as physical identity. A Shelly digital light output and an analog-only dimmable light can control the same `Light.Set` power state through different strings. Separate entries can cut short a later on through the other alias, so the consequence goes beyond a redundant off. Even when two aliases do share an entry, timed reverts are keyed by device and expiry cancels only `dev`. A timed off on alias B can capture on, a later on through A can arm the shared period, and expiry can leave B's revert free to turn the load back on. A zero-period alias can also bypass the slot altogether under the proposed registration rule. [plan.md:120](plan.md#L120), [plan.md:246](plan.md#L246), [drivers/shelly_driver.go:790](../../drivers/shelly_driver.go#L790), [drivers/shelly_driver.go:874](../../drivers/shelly_driver.go#L874), [drivers/shelly_driver.go:899](../../drivers/shelly_driver.go#L899), [dimmable_light.go:124](../../dimmable_light.go#L124), [swkit.go:342](../../swkit.go#L342), [swkit.go:356](../../swkit.go#L356).

**Suggested fix.** Define shared-load identity for known power aliases, including the Shelly digital and power-carrying analog pair. Define whether zero-period aliases participate in an existing entry and how expiry invalidates pending reverts across its members. Cover a timed revert through the other alias in AC11 and describe any remaining alias limitations as consequences for the user to accept.

Disposition: Fixed in r4 for devices on the same output: every device on an output is a member whether configured or not, and timed reverts are keyed by entry so an expiry removes a revert created through any member. Loads reachable through different outputs are a stated limit for the user (Q11).

#### R3-F6 — Blocking — A late old-instance write can turn the replacement's load on

Q13 describes only an expired off surviving the 10-second drain. The slot also admits ordinary on commands and timed reverts to on. A Grenton on can wait for the shared gate before refresh and again before set. The 4.5-second HTTP timeouts start after those waits, so even finite calls can overrun the 10-second drain. Grenton's `Close` leaves the old path usable. A late on can undo a newer off after reload and leave a load on indefinitely if the replacement removed its timer or device. [plan.md:74](plan.md#L74), [plan.md:266](plan.md#L266), [drivers/grentonio_driver.go:52](../../drivers/grentonio_driver.go#L52), [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182), [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349), [cmd/app/main.go:132](../../cmd/app/main.go#L132).

**Suggested fix.** Specify the atomic boundary between admitting a write and counting it in the drain. Either prevent late writes to the replacement's load or revise Q13 and AC9 to include both on and off, finite gate waits, and the case where the replacement no longer enforces auto-off.

Disposition: Fixed in r4 as a correction of the description: admission and the in-flight count are one operation, queued writes of any kind are refused after close, and Q13 now says that the one write already inside a driver may be an on or an off and may land after the new instance starts, as in-flight commands can today. The residual is a user-owned tradeoff (Q13); AC9 covers on and off.

#### R3-F7 — Major — The observer overlaps unsynchronized driver state updates

One observer per driver still adds concurrency with existing callers and background work. Grenton's refresh writes every output's `state` and `refreshedAt` under `gateLock`, while `GetState` reads both outside the lock. A state-provider read can trigger refresh while the observer reads the same fields. On Shelly, delayed matching assigns digital and analog output `dev` pointers under `ioMu`, while the new observer calls `GetState` without that lock. That race can occur after setup even without HomeKit or a state-provider request. A race run limited to the mock exercises neither path. [plan.md:226](plan.md#L226), [plan.md:466](plan.md#L466), [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182), [drivers/grentonio_driver.go:236](../../drivers/grentonio_driver.go#L236), [drivers/shelly_driver.go:241](../../drivers/shelly_driver.go#L241), [drivers/shelly_driver.go:311](../../drivers/shelly_driver.go#L311), [drivers/shelly_driver.go:778](../../drivers/shelly_driver.go#L778), [drivers/shelly_driver.go:856](../../drivers/shelly_driver.go#L856).

**Suggested fix.** Specify that these output reads are synchronized with Grenton refresh and late Shelly matching, and exercise concurrent refresh and matching with focused race tests. Keep isolation scoped to the observer goroutines for different drivers.

Disposition: Fixed in r4. Output state reads in the mock, Grenton and Shelly drivers are synchronised as prerequisites, each with a focused `-race` test (step 2; AC10).

#### R3-F8 — Major — A brightness adjustment can arm a light that is already off

Q4 and AC4 say a brightness adjustment leaves an off light without a timer. The command mapping unconditionally turns `offPending` into `armed`. A digital dimmable light can already be physically off after a successful auto-off and remain `offPending` while confirmation is gated. A brightness write in that interval changes only the analog channel, yet it arms a new power timer that can expire before the first eligible read. The same mapping gives no power-state distinction between this case and a failed off that left the light on. [plan.md:65](plan.md#L65), [plan.md:190](plan.md#L190), [plan.md:210](plan.md#L210), [plan.md:414](plan.md#L414), [dimmable_light.go:202](../../dimmable_light.go#L202), [dimmable_light.go:218](../../dimmable_light.go#L218).

**Suggested fix.** Define how an accepted adjustment renews the period when off is pending, including the case where power is already off and the case where power cannot yet be determined. Order the adjustment and timer transition with expiry, and align Q4 and AC4 with the chosen behavior.

Disposition: Fixed in r4. `touch` only restarts a running timer; it does nothing when the entry is idle or `offPending` (Q4, AC4).

### Outcome

Outcome: Blocking findings R3-F1, R3-F2, R3-F4 and R3-F6.

Planner follow-up (2026-11-29): R3-F1, F3–F8 dispositioned as fixed in r4. R3-F2 is not fixed and awaits a user decision (Q15); R3-F6's residual is a user decision (Q13). r4 goes to Round 4.

## Round 4

Date: 2026-11-29
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r4 @ 33721e3

### Round 3 follow-up

- **R3-F1 — Partially resolved.** Accepted retries leave a confirmation window, but the observer can still miss valid Wago samples and retry a successful off (R4-F1). [drivers/wago_driver.go:297](../../drivers/wago_driver.go#L297), [drivers/wago_driver.go:490](../../drivers/wago_driver.go#L490), [drivers/wago_driver.go:824](../../drivers/wago_driver.go#L824), [drivers/wago_driver.go:882](../../drivers/wago_driver.go#L882).
- **R3-F2 — Awaiting user decision (Q15).** The limit is accurate: reads return the cached component bit and use device-wide health, which a partial status update can refresh. [drivers/shelly/shelly_device.go:193](../../drivers/shelly/shelly_device.go#L193), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222), [drivers/shelly/shelly_device.go:294](../../drivers/shelly/shelly_device.go#L294), [drivers/shelly/shelly_device.go:340](../../drivers/shelly/shelly_device.go#L340).
- **R3-F3 — Resolved.** Expiry validation and write admission are atomic, as are completion and the timer update, so a read of Wago's independently updated cache cannot apply in either gap. [drivers/wago_driver.go:465](../../drivers/wago_driver.go#L465), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).
- **R3-F4 — Resolved.** Putting capture, the initial write and token registration under the same slot preserves the order of the existing timed operation relative to expiry, with the revert scheduled after the write. [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:64](../../timed_control.go#L64).
- **R3-F5 — Resolved for the same output.** All members share the entry and revert key. Q11 accurately describes the distinct Shelly digital and analog outputs that both control the same component. [drivers/wago_driver.go:682](../../drivers/wago_driver.go#L682), [drivers/shelly_driver.go:790](../../drivers/shelly_driver.go#L790), [drivers/shelly_driver.go:874](../../drivers/shelly_driver.go#L874), [drivers/shelly_driver.go:899](../../drivers/shelly_driver.go#L899).
- **R3-F6 — Partially resolved.** Atomic admission covers on and off writes and refuses queued commands. Q13 includes finite Grenton gate waits but understates how many admitted calls can outlive the drain (R4-F4). [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182), [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349), [cmd/app/main.go:132](../../cmd/app/main.go#L132).
- **R3-F7 — Resolved.** Driver synchronization and targeted race tests are prerequisites for mock output state, Grenton refresh and Shelly late matching. [drivers/mock_io_driver.go:27](../../drivers/mock_io_driver.go#L27), [drivers/mock_io_driver.go:73](../../drivers/mock_io_driver.go#L73), [drivers/grentonio_driver.go:236](../../drivers/grentonio_driver.go#L236), [drivers/shelly_driver.go:311](../../drivers/shelly_driver.go#L311), [drivers/shelly_driver.go:856](../../drivers/shelly_driver.go#L856).
- **R3-F8 — Resolved.** `touch` leaves `offPending` and `idle` alone, so the brightness-only write on a light with a separate digital power output cannot rearm it. [dimmable_light.go:202](../../dimmable_light.go#L202), [dimmable_light.go:220](../../dimmable_light.go#L220).

### Findings and dispositions

#### R4-F1 — Blocking — Wago confirmation can still miss healthy polls

Q10 increases the trust window for long Wago poll intervals, but the driver rejects both digital and analog snapshots over one second old. The one-second observer reads entries sequentially and has no guarantee of reaching each one within that second after a successful poll. It can miss eligible samples on a healthy 20-second setup. With longer supported intervals, the 30-second error fallback can also fire before the next successful poll. The timing change can therefore leave an outside-on unobserved or cause a redundant off after a successful one. A fake that keeps a 20-second snapshot readable throughout the interval can pass AC7(e) while missing this behavior. [plan.md:71](plan.md#L71), [plan.md:210](plan.md#L210), [plan.md:236](plan.md#L236), [plan.md:471](plan.md#L471), [drivers/wago_driver.go:22](../../drivers/wago_driver.go#L22), [drivers/wago_driver.go:149](../../drivers/wago_driver.go#L149), [drivers/wago_driver.go:297](../../drivers/wago_driver.go#L297), [drivers/wago_driver.go:490](../../drivers/wago_driver.go#L490), [drivers/wago_driver.go:824](../../drivers/wago_driver.go#L824), [drivers/wago_driver.go:882](../../drivers/wago_driver.go#L882).

**Suggested fix.** Define how the observer obtains a usable Wago sample at supported poll intervals and give a healthy poll an opportunity to complete before the fallback retries. Exercise AC7(e) with the real freshness check or an equivalent fake and a poll phase the independent observer would miss.

Disposition: Fixed in r5. The observer reads every 500 ms, so Wago's one-second validity after each poll is always sampled; there is no error-triggered retry any more. AC6 uses a fake with the real validity rule.

#### R4-F2 — Blocking — A retry can supersede a newer on command

The reading rule can select a retry under the controller mutex before taking the slot. A new `SetValue(true)` can take the slot next, succeed and arm a full period. The queued retry then takes the slot and the shared write admission checks only `closed`, allowing the obsolete off to turn the output back off. The same gap exists for the timeout fallback. The provider allows these requests to overlap and the driver will execute the late off. This contradicts the stated supersession rule in AC7(a). [plan.md:165](plan.md#L165), [plan.md:196](plan.md#L196), [plan.md:210](plan.md#L210), [plan.md:462](plan.md#L462), [state_provider.go:674](../../state_provider.go#L674), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831).

**Suggested fix.** Bind read-triggered and timeout retries to the pending off attempt. With the slot held, revalidate that attempt and mark the write in flight in one controller-mutex operation. Add a barrier case where a newer on wins the slot before each kind of retry.

Disposition: Fixed in r5 by removing read-triggered and fallback retries. The only delayed writes are timer callbacks, which are admitted under the slot only if the entry still has their deadline and `timerGen` ("Power write" step 1).

#### R4-F3 — Blocking — A successful off followed by an outside on can be retried as a failed off

AC11 promises a full new period after an outside switch-on following expiry. If the first off succeeds and the load is switched on at the wall during the trust window, the first eligible reading says on and the plan retries the previous off. This can happen with accurate Wago readback, since the observer deliberately ignores the intermediate off and the driver returns the current bit. The same eligible on can also mean the first off never happened. The plan promises to retry in one case and give a full period in the other, but it has no observation that distinguishes them. [plan.md:47](plan.md#L47), [plan.md:196](plan.md#L196), [plan.md:210](plan.md#L210), [plan.md:508](plan.md#L508), [drivers/wago_driver.go:465](../../drivers/wago_driver.go#L465), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).

**Suggested fix.** Choose the behavior for an outside on before off confirmation. If pending off takes precedence, surface that consequence for approval and narrow AC11 to an outside on after confirmation. If the new activation must win, define the observation evidence needed to distinguish it from an undelivered off. Test the chosen behavior with an outside on during confirmation.

Disposition: Fixed in r5 by choosing the behaviour: the pending-off state is removed; a device read on after an auto-off gets a new full period whether the off failed or someone switched it on. The cost for an undelivered off is surfaced as Q14 for the user (AC7 b, c).

#### R4-F4 — Blocking — Q13 understates the number of old writes that can outlive reload

Q13 and the shutdown text describe one residual write. The slot limits admission per output, so several outputs can already have admitted writes when `Close` marks the controller closed. Even one Grenton driver can have several calls inside `Set`, waiting on its gate. Its `Close` leaves those paths usable while reload sets up the replacement. Several old writes can land, including ons for outputs the replacement no longer controls. AC9 exercises only one output. [plan.md:74](plan.md#L74), [plan.md:152](plan.md#L152), [plan.md:281](plan.md#L281), [plan.md:495](plan.md#L495), [drivers/grentonio_driver.go:52](../../drivers/grentonio_driver.go#L52), [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349), [cmd/app/main.go:132](../../cmd/app/main.go#L132).

**Suggested fix.** State the bound per entry and the aggregate exposure in Q13 and shutdown, including a late on when the new instance lacks the old timer. Extend AC9 to cover two concurrently admitted entries and a queued command that is refused.

Disposition: Fixed in r5. Q13 and the shutdown text state the bound as one write per managed output, on or off, including a late on for a device whose auto-off was removed; AC9 uses two outputs and queued commands.

#### R4-F5 — Major — Command decisions can use readback that the entry still distrusts

The slot orders operations, but the plan does not define which power state timed prior-state capture and analog-only brightness classification use during the trust window. For example, a Wago `SetValue(true)` can be accepted while `GetState` still says off. An immediate `set_for(off, T)` then captures off and leaves the load off at T, contrary to AC8's restore-on history. On an analog-only Shelly light, an off report can arrive after the existing three-second pending-level override has elapsed. A positive brightness command during that gap can turn the light back on while the cached bit still says on, get classified as `touch`, and leave the old `offPending` retry in force instead of starting the AC4 period. Both cases can occur within the planned trust window. [plan.md:175](plan.md#L175), [plan.md:221](plan.md#L221), [plan.md:263](plan.md#L263), [plan.md:443](plan.md#L443), [plan.md:483](plan.md#L483), [timed_control.go:56](../../timed_control.go#L56), [drivers/wago_driver.go:828](../../drivers/wago_driver.go#L828), [dimmable_light.go:102](../../dimmable_light.go#L102), [dimmable_light.go:267](../../dimmable_light.go#L267), [drivers/shelly/shelly_device.go:193](../../drivers/shelly/shelly_device.go#L193), [drivers/shelly_driver.go:874](../../drivers/shelly_driver.go#L874).

**Suggested fix.** Define the effective power state used for these command decisions under the slot during the trust window, including how an accepted off differs from a rejected off that left the entry overdue. Add lagging-driver cases to AC4 and AC8.

Disposition: Fixed in r5. An effective power state (trusted value inside the window, raw reading otherwise) is defined for decisions under the slot and used by timed prior-state capture and analog-only brightness classification (AC4, AC8).

#### R4-F6 — Major — A rejected timed write can still schedule a power change

The timed sequence registers a revert after the initial write without conditioning registration on success. The existing implementation also schedules unconditionally because `SetValue` returns no error, but r4 introduces an error-returning write and says rejection leaves a pending off in force. An overdue load can already be physically off while confirmation is pending. A rejected `set_for(on, T)` can capture off and install a revert that runs before the retry, issuing an ordinary off and clearing `offPending` without confirmation. If prior-state capture fails and keeps the current opposite-state fallback, a rejected `set_for(off, T)` can instead schedule a future on. [plan.md:165](plan.md#L165), [plan.md:263](plan.md#L263), [plan.md:453](plan.md#L453), [timed_control.go:52](../../timed_control.go#L52), [timed_control.go:64](../../timed_control.go#L64).

**Suggested fix.** Specify that a refused or rejected initial member write leaves existing timed bookkeeping intact and creates no new revert. Cover both a rejected first timed request and a rejected replacement in AC8.

Disposition: Fixed in r5. A refused or rejected initial timed write registers no revert and leaves existing bookkeeping intact (AC8).

#### R4-F7 — Major — TUI raw I/O power writes bypass the entry slot

The TUI's I/O controls and config picker call provider methods that write directly through the driver. Wago's digital toggle can switch the same channel as a configured device, and a raw analog write can energize a Wago analog-only light. Neither control reaches `SetValue`, `Toggle` or `SetBrightness` on the device, so it can switch on while an older deadline remains armed or race past the old instance's admission gate. The plan lists TUI commands under the commanded guarantee and does not say which policy applies to these writes. [plan.md:44](plan.md#L44), [plan.md:130](plan.md#L130), [plan.md:221](plan.md#L221), [ui/tui/tui.go:785](../../ui/tui/tui.go#L785), [ui/tui/tui.go:929](../../ui/tui/tui.go#L929), [ui/tui/tui.go:973](../../ui/tui/tui.go#L973), [state_provider.go:928](../../state_provider.go#L928), [state_provider.go:944](../../state_provider.go#L944), [drivers/wago_driver.go:999](../../drivers/wago_driver.go#L999), [drivers/wago_driver.go:1023](../../drivers/wago_driver.go#L1023).

**Suggested fix.** Specify whether raw TUI writes to managed power outputs use the entry or follow the outside-observation rules. If raw writes are excluded from command ordering, state that limit in the TUI and reload guarantees and account for the old deadline that may still fire.

Disposition: Fixed in r5 by stating the policy: raw I/O writes bypass devices and follow the outside-observation rules (Q16, interpretation section).

#### R4-F8 — Major — Concurrent daemon and standalone timers can cut short a renewed period

Q12 calls concurrent enforcement harmless because off is idempotent. The daemon and standalone TUI each call `Setup` on their own instance and can arm at different times. After the daemon's earlier expiry switches the output off, a new daemon on can complete before the TUI's later expiry. If the TUI has not observed the intervening off, its old deadline switches the load off again, cutting short the daemon's renewed period. This uses the plan's ordinary between-observations behavior. [plan.md:51](plan.md#L51), [plan.md:73](plan.md#L73), [plan.md:121](plan.md#L121), [cmd/app/main.go:57](../../cmd/app/main.go#L57), [cmd/tui/main.go:65](../../cmd/tui/main.go#L65).

**Suggested fix.** Correct Q12 to describe the overlapping-controller consequence and specify whether concurrent enforcement is supported. Standalone operation with sole control of the output can still use the proposed `Setup` observer.

Disposition: Fixed in r5. Auto-off runs only in the daemon; the standalone TUI shows the setting and says timers are not running (Q12, user-owned assumption; AC14).

#### R4-F9 — Major — The API can block behind the off write it is meant to report

AC7(d) requires an overdue response while the first off write is blocked. Both endpoints call the synchronous state provider, which reads driver readiness and power before returning a snapshot. Wago's `Set` holds the driver mutex across the network write, and both readiness and state reads need that mutex. The entry can already be overdue internally while the API request waits for the write to finish. A fake with independently readable state can pass AC7(d) without exercising this case. [plan.md:301](plan.md#L301), [plan.md:470](plan.md#L470), [server/control_server.go:230](../../server/control_server.go#L230), [server/web_server.go:177](../../server/web_server.go#L177), [state_provider.go:202](../../state_provider.go#L202), [state_provider.go:413](../../state_provider.go#L413), [drivers/wago_driver.go:132](../../drivers/wago_driver.go#L132), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831).

**Suggested fix.** Require immediate overdue state in the controller and overdue in API snapshots that complete, or explicitly give the API a path that can return while driver reads are blocked. Align AC7(d) with that contract.

Disposition: Fixed in r5 by removing the claim: there is no overdue state, and the plan states that state snapshots still read drivers synchronously as today.

### Outcome

Outcome: Blocking findings R4-F1, R4-F2, R4-F3 and R4-F4.

Planner follow-up (2026-11-29): r5 replaces the pending-off/retry design with a level-based rule (see "Alternatives considered"). All 9 findings dispositioned as fixed in r5; the behaviour choices behind R4-F3, R4-F4 and R4-F8 are surfaced to the user as Q14, Q13 and Q12. r5 goes to Round 5.

## Round 5

Date: 2026-11-29
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r5 @ de84d9a

### Round 4 follow-up

- **R4-F1 — Partially resolved.** The error fallback is gone, but a 500 ms scan can still miss a successful Wago poll because both cached reads wait on the lock used for Modbus calls (R5-F1). [drivers/wago_driver.go:408](../../drivers/wago_driver.go#L408), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831), [drivers/wago_driver.go:874](../../drivers/wago_driver.go#L874).
- **R4-F2 — Resolved.** Readings only update timer state, and a scheduled off must match the deadline and generation after taking the slot, so the direct driver write cannot follow a newer command with a superseded deadline. [state_provider.go:674](../../state_provider.go#L674), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831).
- **R4-F3 — Resolved by the rule in Q14, awaiting user decision.** A healthy on reading after the trust window starts a full period in both histories, which produce the same Wago output bit. [drivers/wago_driver.go:465](../../drivers/wago_driver.go#L465), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).
- **R4-F4 — Resolved by the bound in Q13, awaiting user decision.** The drain accounts for one admitted on or off per managed output, including several calls waiting on Grenton's shared gate, and AC9 covers two outputs. [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349), [cmd/app/main.go:132](../../cmd/app/main.go#L132).
- **R4-F5 — Resolved for timed capture and brightness classification.** The accepted command's value takes precedence during the trust window in both decisions, covering delayed Wago readback and the shorter analog pending-level timeout. [timed_control.go:56](../../timed_control.go#L56), [drivers/wago_driver.go:828](../../drivers/wago_driver.go#L828), [dimmable_light.go:267](../../dimmable_light.go#L267).
- **R4-F6 — Resolved.** A managed timed request installs a new revert only on an accepted write, preserving the previous token on failure and closing the existing unconditional registration path. [timed_control.go:52](../../timed_control.go#L52), [timed_control.go:64](../../timed_control.go#L64).
- **R4-F7 — Resolved.** Q16 makes raw TUI commands subject to observation, matching the provider's direct driver calls. [state_provider.go:928](../../state_provider.go#L928), [state_provider.go:944](../../state_provider.go#L944).
- **R4-F8 — Resolved by the daemon-only policy in Q12, awaiting user decision.** The standalone binary stops at `Setup`, so the proposed `startServices` hook gives it no competing timer. [cmd/tui/main.go:65](../../cmd/tui/main.go#L65), [cmd/app/main.go:82](../../cmd/app/main.go#L82).
- **R4-F9 — Resolved.** Both APIs still take a synchronous snapshot and may wait for a Wago write, which is now consistent with the API contract and AC13. [server/control_server.go:230](../../server/control_server.go#L230), [server/web_server.go:177](../../server/web_server.go#L177), [state_provider.go:202](../../state_provider.go#L202), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831).

### Findings and dispositions

#### R5-F1 — Blocking — The Wago observer can still miss successful polls

Observation and AC6 rely on a scan every 500 ms to see each one-second Wago sample. Both output readers must acquire the same mutex held across Modbus I/O. For example, let a 20 s poll finish just after a scan and a write to another output grab the mutex 450 ms later. A 700 ms write can succeed within the driver's timeout, yet the next scan waits until the snapshot is over one second old and receives an error. A sustained outside-on can then remain unarmed until a later poll, and a shorter one can go undetected despite being present in a successful poll. The validity-only fake in AC6 can pass without exercising this case. [plan.md:225](plan.md#L225), [plan.md:447](plan.md#L447), [drivers/wago_driver.go:20](../../drivers/wago_driver.go#L20), [drivers/wago_driver.go:408](../../drivers/wago_driver.go#L408), [drivers/wago_driver.go:483](../../drivers/wago_driver.go#L483), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831), [drivers/wago_driver.go:874](../../drivers/wago_driver.go#L874).

**Suggested fix.** Give the observer access to successful Wago poll results independently of the Modbus I/O lock, or state the possibility of missed healthy polls as a limit for user approval. Align the timing claims in Q10 and Q14 with when the observer can actually obtain an eligible reading. Exercise AC6 with a successful poll and a concurrent write that delays the scan past the validity window.

Disposition: Stated as a limit for user approval (Q17) rather than fixed: with a long Wago poll interval a healthy poll can be missed when the driver lock is busy during its one second of validity; with default polling a reading is always available. Timing claims in the intended outcome are aligned; AC6 exercises the missed scan. Lock-free access to poll results needs a Wago driver change and is named as a follow-up option. Awaiting user decision on Q17.

#### R5-F2 — Blocking — Reload can unmap GPIO memory while the observer is reading it

Observation discards results after cancellation but deliberately leaves in-progress reads running. `GpOutput.GetState` reads through go-rpio, whose pin read dereferences the GPIO mapping without taking the lock used by `rpio.Close` to unmap it. `SwKit.Close` closes that driver during reload. An observer admitted just before cancellation can touch unmapped memory and crash the daemon even with HomeKit and the UI idle. This happens during the read, before the canceled result can be discarded, and is separate from Q13's admitted writes. [plan.md:225](plan.md#L225), [plan.md:271](plan.md#L271), [drivers/gpio_driver.go:107](../../drivers/gpio_driver.go#L107), [drivers/gpio_driver.go:229](../../drivers/gpio_driver.go#L229), [swkit.go:531](../../swkit.go#L531), [go-rpio pin read](https://github.com/stianeikeland/go-rpio/blob/v4.6.0/rpio.go#L383-L392), [go-rpio close](https://github.com/stianeikeland/go-rpio/blob/v4.6.0/rpio.go#L767-L779).

**Suggested fix.** Make GPIO observation safe across unmap, for example by excluding new GPIO reads and waiting for its bounded memory read before closing the mapping. Preserve the no-wait rule for drivers with potentially wedged reads. Add a teardown check that holds a GPIO observation at the read boundary and verifies that it cannot access the mapping after close.

Disposition: Fixed in r6. Reads are counted in flight and `Close` waits for them under the same bound before drivers are closed; in-memory reads (GPIO included) finish at once, only a network read blocked past the bound is abandoned (AC9).

#### R5-F3 — Major — An analog brightness touch can write power without the power-write rules

The command mapping uses `touch` when an analog-only light is effectively on and receives a positive brightness target. The actual operation still writes the power channel. Shelly sends `on:true` on this path, and Wago writes a positive value to the same analog register that controls power. The `touch` rule only renews an existing deadline and has no write sequence or trust update. For example, the brightness command can sample on, a wall switch can turn the light off and the observer can sample off, and the brightness write can turn it back on. The overlapping off observation can clear the renewed deadline or make `touch` see no deadline, leaving a commanded on to be picked up later by observation. That contradicts AC5 and the commanded timing guarantee. [plan.md:165](plan.md#L165), [plan.md:195](plan.md#L195), [plan.md:211](plan.md#L211), [plan.md:439](plan.md#L439), [dimmable_light.go:207](../../dimmable_light.go#L207), [dimmable_light.go:233](../../dimmable_light.go#L233), [drivers/shelly_driver.go:874](../../drivers/shelly_driver.go#L874), [drivers/wago_driver.go:889](../../drivers/wago_driver.go#L889).

**Suggested fix.** Specify that analog-only level writes use power-write admission, read invalidation and trust even when the brightness command is classified as a renewal. Define the deadline after an accepted positive write if an off observation has already cleared it. Cover the overlap in AC4 or AC5 and retain the brightness-only rule for a light with a separate power output.

Disposition: Fixed in r6. On an analog-only light every level write is a power write with admission, read invalidation and trust; a positive level sets the deadline regardless of entry state; `touch` is kept only for lights with a separate power output (AC4).

#### R5-F4 — Major — Timed control has no defined revert target when prior state is unavailable

The managed `set_for` path requires a prior effective state outside the trust window but gives no rule for a failed capture. Wago can report stale state during normal operation at long polling intervals while accepting a write. If the implementation retains the present opposite-state fallback, `set_for(off, T)` on an already-off load can succeed and then turn it on at T. AC8 only covers a known prior state or a rejected write, and the provider currently reports success without a result from the timed controller. [plan.md:205](plan.md#L205), [plan.md:249](plan.md#L249), [plan.md:462](plan.md#L462), [timed_control.go:52](../../timed_control.go#L52), [drivers/wago_driver.go:824](../../drivers/wago_driver.go#L824), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831), [state_provider.go:826](../../state_provider.go#L826).

**Suggested fix.** Specify what a managed timed request does when it has neither a pending revert target nor a usable prior state. Returning a control error before the initial write avoids a guessed revert. Cover a stale read with a driver that would accept the write.

Disposition: Fixed in r6. A managed `set_for` with no pending revert and no usable prior state returns an error before writing (AC8).

#### R5-F5 — Major — HomeKit can acknowledge a repeated on without renewing the timer

The intended outcome includes HomeKit and says a repeated on command restarts the period. The existing accessories use `OnValueRemoteUpdate` to call `SetValue`. In the pinned HAP library, a remote write matching the cached characteristic value returns success before invoking either the write hook or the update callbacks. Thus a second `On=true` while the characteristic is on leaves the original deadline in place. AC4 calls `SetValue` directly and cannot detect this. [plan.md:36](plan.md#L36), [plan.md:44](plan.md#L44), [plan.md:431](plan.md#L431), [light.go:68](../../light.go#L68), [outlet.go:74](../../outlet.go#L74), [dimmable_light.go:189](../../dimmable_light.go#L189), [go.mod:8](../../go.mod#L8), [HAP same-value guard](https://github.com/brutella/hap/blob/v0.0.35/characteristic/c.go#L149-L182), [HAP remote update callback](https://github.com/brutella/hap/blob/v0.0.35/characteristic/bool.go#L48-L56).

**Suggested fix.** Either include a HomeKit path that delivers repeated remote on requests and verify it at the characteristic boundary, or surface the same-value suppression as a user-owned limit and narrow the renewal guarantee.

Disposition: Stated as a limit for user approval (Q18): the HomeKit library suppresses a repeated same-value remote write, so "on again" from HomeKit does not renew; the guarantee and AC4 are narrowed. Awaiting user decision on Q18.

### Outcome

Outcome: Blocking findings R5-F1 and R5-F2.

Planner follow-up (2026-11-29): R5-F2, F3, F4 fixed in r6; R5-F1 and R5-F5 are stated as limits and await user decisions (Q17, Q18). r6 goes to Round 6.

## Round 6

Date: 2026-11-29
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r6 @ e5dd5c7

### Round 5 follow-up

- **R5-F1 — Awaiting user decision (Q17), with a timing correction needed.** Q17 and AC6 now cover missed long-interval polls, consistent with the shared Modbus lock and one-second cache validity. The default-poll and upper-bound claims still need correction (R6-F2). [drivers/wago_driver.go:408](../../drivers/wago_driver.go#L408), [drivers/wago_driver.go:490](../../drivers/wago_driver.go#L490), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:874](../../drivers/wago_driver.go#L874).
- **R5-F2 — Partially resolved.** Counting reads protects a GPIO observation that finishes within the drain. Unmap can still race an admitted read when the wait expires (R6-F1). [drivers/gpio_driver.go:107](../../drivers/gpio_driver.go#L107), [drivers/gpio_driver.go:229](../../drivers/gpio_driver.go#L229), [swkit.go:531](../../swkit.go#L531).
- **R5-F3 — Resolved.** Analog-only level writes now use power admission and trust, including a positive write that follows an overlapping off reading. AC4 covers that history. [dimmable_light.go:207](../../dimmable_light.go#L207), [dimmable_light.go:242](../../dimmable_light.go#L242), [drivers/shelly_driver.go:874](../../drivers/shelly_driver.go#L874).
- **R5-F4 — Resolved.** Managed timed control returns a provider error before writing if neither a pending revert target nor an effective prior state is available. This replaces the opposite-state fallback for managed outputs. [timed_control.go:52](../../timed_control.go#L52), [drivers/wago_driver.go:824](../../drivers/wago_driver.go#L824), [state_provider.go:826](../../state_provider.go#L826).
- **R5-F5 — Awaiting user decision (Q18).** The intended outcome and AC4 now reflect the pinned HAP library's suppression of same-value writes before the callback. [light.go:68](../../light.go#L68), [outlet.go:74](../../outlet.go#L74), [dimmable_light.go:189](../../dimmable_light.go#L189), [go.mod:8](../../go.mod#L8), [HAP same-value guard](https://github.com/brutella/hap/blob/v0.0.35/characteristic/c.go#L149-L182).

### Findings and dispositions

#### R6-F1 — Blocking — A bounded drain still permits GPIO access after unmap

The shutdown rule closes drivers when its 10-second wait expires. An admitted GPIO read can be descheduled before the register access and resume after unmap. The GPIO getter goes straight to go-rpio's unlocked memory read, and closing the driver unmaps that memory. Cancellation only discards the result, so the process can still fault before producing one. AC9 does not exercise the timeout path with this read held. The same lifetime rule needs to cover admitted GPIO writes and managed command reads, such as `set_for` prior-state capture before write admission. The plan also groups MCP23017 and Wago with immediate in-memory reads, but MCP23017 calls into I²C and the Wago cache reader waits on a mutex held across Modbus requests. [plan.md:243](plan.md#L243), [plan.md:269](plan.md#L269), [plan.md:290](plan.md#L290), [plan.md:512](plan.md#L512), [drivers/gpio_driver.go:93](../../drivers/gpio_driver.go#L93), [drivers/gpio_driver.go:107](../../drivers/gpio_driver.go#L107), [drivers/gpio_driver.go:241](../../drivers/gpio_driver.go#L241), [drivers/mcpio_driver.go:71](../../drivers/mcpio_driver.go#L71), [drivers/wago_driver.go:408](../../drivers/wago_driver.go#L408), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [go-rpio read](https://github.com/stianeikeland/go-rpio/blob/v4.6.0/rpio.go#L383-L392), [go-rpio unmap](https://github.com/stianeikeland/go-rpio/blob/v4.6.0/rpio.go#L767-L779).

**Suggested fix.** Require a GPIO lifetime fence that prevents old-instance register access once unmap begins, even if the controller's general drain expires. A driver-side guard that invalidates the old instance under the same lock as register access is one option. Keep Q13's bounded wait for calls that can safely outlive close. In AC9, cross the 10-second deadline while a GPIO operation is held and verify the fence.

Disposition: Fixed in r7. The bounded wait is no longer presented as a safety mechanism; the GPIO driver gets a lifetime fence (pin access under a read lock with a closed check, `Close` under the write lock before unmap) as a prerequisite, and the claim that MCP23017 and Wago reads are immediate is removed (AC9).

#### R6-F2 — Major — The stated timing bounds exclude the wait for a usable reading

The intended outcome caps the trust window at 30 s, while Q10 gives Wago 40 s at the 20 s poll interval used in AC6. Even with default polling, the 10 ms setting controls when polling is scheduled. The cache goes stale one second after the last successful poll, and a Modbus operation can hold the cache mutex for that long. Q14 also promises an extra period plus the trust window after an accepted but undelivered off. The expiry clears the deadline and a read error leaves it clear, so another period starts only when a usable on reading is applied. For example, Shelly can accept the MQTT publish and later reject state reads because its status has gone stale. If readback never recovers there is no second attempt under the stated rule. [plan.md:49](plan.md#L49), [plan.md:58](plan.md#L58), [plan.md:79](plan.md#L79), [plan.md:83](plan.md#L83), [plan.md:86](plan.md#L86), [plan.md:181](plan.md#L181), [plan.md:200](plan.md#L200), [drivers/wago_driver.go:20](../../drivers/wago_driver.go#L20), [drivers/wago_driver.go:408](../../drivers/wago_driver.go#L408), [drivers/wago_driver.go:490](../../drivers/wago_driver.go#L490), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831), [mqtt/mqtt_rpc.go:175](../../mqtt/mqtt_rpc.go#L175), [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222).

**Suggested fix.** Describe the trust window as driver-dependent and measure re-arming from the first eligible on reading that actually succeeds. Qualify default Wago coverage by successful polling and disclose that unavailable readback can delay re-arming indefinitely. AC7 can keep the level-based rule and show an error followed by a later usable on reading.

Disposition: Fixed in r7 by correcting the description: the trust window is driver-dependent, re-arming is measured from the first successful eligible on reading, and unreadable driver state delays noticing and the second attempt indefinitely (intended outcome, Q14; AC7).

#### R6-F3 — Major — The reused analog-only on path can mistake a stale level for an accepted no-op

The plan assigns effective state to decisions under the slot, but also defines `powerWrite` as today's `SetValue` body. The analog-only body skips an on write if that device's `readLevel` says it is on. Two analog-only lights can share a Wago analog output, and their pending levels are per-device. After one member writes off, a second member can still read the cached positive level before the next Wago poll and skip the on write. The entry then publishes on trust and a new deadline while the register is off. Reusing the current digital `Toggle` read outside the slot likewise leaves its direction stale when an expiry wins the slot between the read and the write. [plan.md:141](plan.md#L141), [plan.md:151](plan.md#L151), [plan.md:183](plan.md#L183), [plan.md:210](plan.md#L210), [dimmable_light.go:85](../../dimmable_light.go#L85), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:389](../../dimmable_light.go#L389), [dimmable_light.go:408](../../dimmable_light.go#L408), [light.go:145](../../light.go#L145), [drivers/wago_driver.go:716](../../drivers/wago_driver.go#L716), [drivers/wago_driver.go:874](../../drivers/wago_driver.go#L874), [drivers/wago_driver.go:904](../../drivers/wago_driver.go#L904).

**Suggested fix.** Make managed toggle direction and the analog-only no-op decision explicitly use the entry's effective state under the slot. Preserve level restoration on an actual on write. Cover an off through one member followed by an on through another before readback changes.

Disposition: Fixed in r7. For member devices `Toggle` direction and the analog-only no-op decision use the entry's effective state under the slot; level restoration on a real on write is kept (AC4).

#### R6-F4 — Major — A brightness path can bypass the timer on the same analog output

Q11 shares entries by output, but the command map treats every brightness write by a device with a digital power output as a touch on its digital entry. Setup can bind the same Wago analog output to that device's brightness and to a second, analog-only device's power. A positive brightness write through the first device then energizes the second device's managed output without taking its slot or renewing its deadline. An already-queued expiry can switch it off immediately. This is the same canonical output, so Q11's limit for physically linked but separately addressed outputs does not describe it. Q4 also needs to distinguish brightness-only changes from level writes that switch power. [plan.md:73](plan.md#L73), [plan.md:80](plan.md#L80), [plan.md:141](plan.md#L141), [plan.md:216](plan.md#L216), [swkit.go:394](../../swkit.go#L394), [dimmable_light.go:207](../../dimmable_light.go#L207), [dimmable_light.go:242](../../dimmable_light.go#L242), [drivers/wago_driver.go:716](../../drivers/wago_driver.go#L716), [drivers/wago_driver.go:889](../../drivers/wago_driver.go#L889), [drivers/wago_driver.go:914](../../drivers/wago_driver.go#L914).

**Suggested fix.** Define how to handle one canonical analog channel used for both brightness and power. Either route writes through the managed power entry with a defined touch policy for the digital output, or state the mixed-role configuration limit in Q11 and specify how setup detects it. Align Q4 with the analog-only rule already in the command map.

Disposition: Stated as a configuration limit for user approval (Q11) with a `Setup` warning; Q4 aligned with the analog-only rule.

#### R6-F5 — Major — Daemon commands can reach hardware before auto-off is active

The plan sends commands straight to hardware before `StartAutoOff` and puts that hook in `startServices`. On boot the SSH, diagnostics web and control listeners are launched before that call. On reload the already-running servers get the replacement from `provider.Reload` before its services start. A request in either gap can reach the new device without an accepted-command deadline. Even if the observer later finds it on, it arms from the first reading, potentially after driver reporting lag that the commanded path is meant to avoid. [plan.md:44](plan.md#L44), [plan.md:132](plan.md#L132), [plan.md:418](plan.md#L418), [plan.md:545](plan.md#L545), [cmd/app/main.go:148](../../cmd/app/main.go#L148), [cmd/app/main.go:262](../../cmd/app/main.go#L262), [cmd/app/main.go:302](../../cmd/app/main.go#L302), [cmd/app/main.go:328](../../cmd/app/main.go#L328), [cmd/app/main.go:344](../../cmd/app/main.go#L344), [state_provider.go:674](../../state_provider.go#L674).

**Suggested fix.** Enable managed command admission before exposing the daemon's devices to callers, both at startup and when swapping the provider on reload. Keep the `cmd/tui` setup-only path inactive. Cover a command at the reload publication boundary with lagging readback.

Disposition: Fixed in r7. The daemon calls `StartAutoOff` right after `Setup`, before servers start and before `provider.Reload` in `performReload`; `cmd/tui` never calls it (AC14).

### Outcome

Outcome: Blocking finding R6-F1.

Planner follow-up (2026-11-30): R6-F1, F2, F3, F5 fixed in r7; R6-F4 stated as a limit under Q11 for the user. r7 goes to Round 7.

## Round 7

Date: 2026-11-29
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r7 @ 7e01ff4

### Round 6 follow-up

- **R6-F1 — Resolved.** The GPIO fence orders the existing pin reads and writes against unmap even after the controller drain expires. An operation already inside the fence finishes before unmap, and one entering after close returns an error. [plan.md:259](plan.md#L259), [drivers/gpio_driver.go:93](../../drivers/gpio_driver.go#L93), [drivers/gpio_driver.go:107](../../drivers/gpio_driver.go#L107), [drivers/gpio_driver.go:229](../../drivers/gpio_driver.go#L229), [drivers/mcpio_driver.go:71](../../drivers/mcpio_driver.go#L71), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).
- **R6-F2 — Partially resolved.** Q14 and AC7 now measure re-arming from the first eligible on read. Q10, Q17 and Observation still overstate when Wago readback is available (R7-F2). [plan.md:81](plan.md#L81), [plan.md:85](plan.md#L85), [plan.md:88](plan.md#L88), [plan.md:250](plan.md#L250), [plan.md:506](plan.md#L506), [drivers/wago_driver.go:483](../../drivers/wago_driver.go#L483), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).
- **R6-F3 — Resolved.** Toggle direction and the analog-only on no-op use the shared effective state under the slot, so a member's stale pending level cannot suppress an on after another member's accepted off. AC4 covers that sequence. [plan.md:200](plan.md#L200), [plan.md:484](plan.md#L484), [light.go:145](../../light.go#L145), [dimmable_light.go:399](../../dimmable_light.go#L399), [dimmable_light.go:408](../../dimmable_light.go#L408), [drivers/wago_driver.go:716](../../drivers/wago_driver.go#L716).
- **R6-F4 — Awaiting user decision (Q11).** The mixed-role limit accurately describes a write through a separate brightness path to a shared analog channel. Q4 now distinguishes that path from analog-only power commands, and AC11 checks the setup warning. [plan.md:75](plan.md#L75), [plan.md:82](plan.md#L82), [plan.md:558](plan.md#L558), [swkit.go:394](../../swkit.go#L394), [dimmable_light.go:207](../../dimmable_light.go#L207), [drivers/wago_driver.go:716](../../drivers/wago_driver.go#L716).
- **R6-F5 — Partially resolved.** The hook precedes server startup and provider publication, and `cmd/tui` stays inactive. Button subscriptions can already issue device commands during `Setup` (R7-F1). [plan.md:132](plan.md#L132), [cmd/app/main.go:137](../../cmd/app/main.go#L137), [cmd/app/main.go:195](../../cmd/app/main.go#L195), [cmd/tui/main.go:65](../../cmd/tui/main.go#L65), [swkit.go:470](../../swkit.go#L470), [button.go:120](../../button.go#L120).

### Findings and dispositions

#### R7-F1 — Major — Button commands can reach managed devices during `Setup`

The startup rule and AC14 cover publication through the provider. `Setup` also constructs buttons and `NewButton` immediately subscribes to the emitter. MCP23017 and Wago start their detectors during driver setup, and a callback can run a button's on action before `Setup` returns. A button with HomeKit disabled can take this path without waiting for accessory initialization. That command bypasses active auto-off under r7, so a lagging driver can delay the start of the period. The same gap exists when the replacement instance is being set up on reload. [plan.md:132](plan.md#L132), [plan.md:578](plan.md#L578), [swkit.go:335](../../swkit.go#L335), [swkit.go:470](../../swkit.go#L470), [button.go:120](../../button.go#L120), [button.go:139](../../button.go#L139), [actions.go:12](../../actions.go#L12), [drivers/mcpio_driver.go:175](../../drivers/mcpio_driver.go#L175), [drivers/wago_driver.go:300](../../drivers/wago_driver.go#L300).

**Suggested fix.** Enable managed command admission before daemon button callbacks can dispatch, or defer their dispatch until admission is active. Keep the standalone TUI path inactive. Exercise an event from an already-running emitter at the setup boundary with lagging readback in AC14.

Disposition: Fixed in r8. Activation is decided before `Setup` (`EnableAutoOff`), so entries admit commands from device construction, before buttons subscribe; `StartAutoOff` is removed (AC14).

#### R7-F2 — Major — Default Wago polling still has no read-availability guarantee

Q17 says valid Wago readings are continuous at the default interval, and Observation says one is always available. The 10 ms default schedules polls. The one-second validity is measured from the last successful poll. For example, an output write can hold the same mutex the getter needs long enough that the cached reading is stale by the time the getter acquires it, even at the default interval. Q10 also says outside changes are noticed after 30 s, although its own Wago formula can produce a longer window and an observer still has to obtain an eligible sample. These claims overstate the outside-switch timing a user would approve. Q14's re-arming rule already accounts for unavailable readings. [plan.md:49](plan.md#L49), [plan.md:81](plan.md#L81), [plan.md:88](plan.md#L88), [plan.md:250](plan.md#L250), [drivers/wago_driver.go:20](../../drivers/wago_driver.go#L20), [drivers/wago_driver.go:297](../../drivers/wago_driver.go#L297), [drivers/wago_driver.go:483](../../drivers/wago_driver.go#L483), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831).

**Suggested fix.** Say that fast successful polls normally keep the cache fresh. Apply the driver-specific trust window throughout and measure discovery from the first usable reading after it. Keep the missed-poll case in AC6.

Disposition: Fixed in r8 by correcting the claims: fast successful polling normally keeps a Wago reading available, without guarantee (Q17); Q10's consequence refers to the driver-specific window and the first usable reading.

#### R7-F3 — Major — A separate brightness driver can stall power expiry

The slot serializes timer changes, and separate brightness writes renew a running timer on success. The plan leaves open whether the slot surrounds the brightness write or only the renewal. A DimmableLight can use GPIO for power and Wago for brightness. Holding the power slot while writing brightness then puts the GPIO expiry behind the Modbus call. If that call wedges, an independently writable GPIO output can stay on indefinitely. This affects normal expiry as well as reload. [plan.md:164](plan.md#L164), [plan.md:210](plan.md#L210), [plan.md:232](plan.md#L232), [swkit.go:394](../../swkit.go#L394), [swkit.go:410](../../swkit.go#L410), [dimmable_light.go:218](../../dimmable_light.go#L218), [drivers/wago_driver.go:889](../../drivers/wago_driver.go#L889).

**Suggested fix.** Define the order between separate brightness or colour writes and expiry. One option is to take the power slot only for renewal after the separate driver call succeeds. An expiry that already cleared the deadline then leaves nothing to renew. Exercise a blocked brightness write with an independently writable power output.

Disposition: Fixed in r8. A separate brightness or colour write is made outside the power slot; `touch` takes the slot only afterwards, for the renewal (AC4).

#### R7-F4 — Major — A rejected expiry can discard a pending revert to off

Q6 describes cancelling a revert when auto-off switches the device off. The runtime cancels on expiry admission, before knowing whether the off succeeded. With an initially off load, `set_for(on, 6s)` and a 5 s auto-off period, an off rejection at 5 s cancels the pending off at 6 s. The retry is due at 10 s under the planned rule. The existing timed controller captures and schedules the original off state, so the change can extend a timed on beyond its requested duration even if the driver would accept off at 6 s. [plan.md:77](plan.md#L77), [plan.md:188](plan.md#L188), [plan.md:210](plan.md#L210), [plan.md:300](plan.md#L300), [plan.md:516](plan.md#L516), [timed_control.go:52](../../timed_control.go#L52), [timed_control.go:64](../../timed_control.go#L64).

**Suggested fix.** Align Q6 and AC8 with the cancellation policy on a rejected expiry. If admission always cancels, state that the requested revert is lost even on rejection. If a pending revert to off remains valid on rejection, specify that outcome and test it.

Disposition: Fixed in r8. The pending revert is removed only when the expiry's off is accepted; on rejection it is kept (Q6; AC8).

#### R7-F5 — Minor — An admitted write can recreate timers after shutdown cancels them

`Close` marks the controller closed and cancels timers before draining in-flight calls. The write result table can then arm another deadline, and a successful initial `set_for` can register a revert after cancellation. Grenton can return a successful write after the drain expires because it waits at the gate and driver `Close` leaves the old path usable. The closed admission check prevents the new callbacks from writing power, but the old instance can be retained by live timers after teardown. The existing timed `Close` cancels only entries already registered. [plan.md:177](plan.md#L177), [plan.md:291](plan.md#L291), [plan.md:312](plan.md#L312), [drivers/grentonio_driver.go:254](../../drivers/grentonio_driver.go#L254), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349), [timed_control.go:78](../../timed_control.go#L78).

**Suggested fix.** Make write completion and timed revert registration respect the same closed state used for cancellation. Allow an admitted write to finish and release its in-flight count while preventing it from publishing a deadline or scheduling a revert. Verify both cases with AC9's late release.

Disposition: Fixed in r8. A write that completes after close sets no deadline and registers no revert (AC9).

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-30): the 4 Major and 1 Minor findings are dispositioned as fixed in r8; none rejected or deferred. r8 goes to a confirmation round.

Planner note (2026-11-30): Round 8 on r8 @ fed6ab1 has not been run. The reviewer (Codex) reached its usage limit and fell back to a different model (GPT-6-Luna), whose reply claimed a round had been appended although nothing was written; that reply is discarded. Last valid outcome: Round 7, Ready for approval on r7. r8 differs from r7 only by the fixes recorded in the Round 7 dispositions.

## Round 8

Date: 2026-11-29
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r8 @ fed6ab1

### Round 7 follow-up

- **R7-F1 — Resolved for successful setup.** Enabling admission before device construction covers the first button subscription and the provider swap. A later setup error needs cleanup (R8-F1). [plan.md:134](plan.md#L134), [swkit.go:419](../../swkit.go#L419), [swkit.go:470](../../swkit.go#L470), [button.go:120](../../button.go#L120), [cmd/app/main.go:148](../../cmd/app/main.go#L148).
- **R7-F2 — Resolved for Wago.** Q17 now allows gaps even with fast polling, and Q10 measures from the first usable read after the driver-specific window. [plan.md:81](plan.md#L81), [plan.md:88](plan.md#L88), [drivers/wago_driver.go:408](../../drivers/wago_driver.go#L408), [drivers/wago_driver.go:483](../../drivers/wago_driver.go#L483), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).
- **R7-F3 — Resolved for independently writable power.** The separate level write happens before acquiring the power slot, so a Wago brightness call cannot hold up GPIO expiry through that slot. The shared-driver case needs a qualification (R8-F3). [plan.md:250](plan.md#L250), [swkit.go:394](../../swkit.go#L394), [swkit.go:410](../../swkit.go#L410), [dimmable_light.go:218](../../dimmable_light.go#L218).
- **R7-F4 — Resolved.** Only an accepted expiry removes the pending revert, so the revert to the captured off state still runs after a rejected expiry. AC8 covers the 5 s expiry and 6 s revert. [plan.md:188](plan.md#L188), [plan.md:544](plan.md#L544), [timed_control.go:52](../../timed_control.go#L52), [timed_control.go:66](../../timed_control.go#L66).
- **R7-F5 — Partially resolved.** The result guard covers a write still in the driver when shutdown starts. Revert registration can still race shutdown after the write result is published (R8-F4). [plan.md:195](plan.md#L195), [plan.md:300](plan.md#L300), [timed_control.go:66](../../timed_control.go#L66), [timed_control.go:78](../../timed_control.go#L78).

### Findings and dispositions

#### R8-F1 — Blocking — A failed reload candidate can leave active auto-off timers behind

r8 admits button commands during `Setup`. The first button subscribes as it is constructed, and a later button can still fail resolution, for example because it names a missing control device. An already-running emitter can arm a timer before that error. `performReload` returns the previous instance after a setup failure without closing the candidate, so that candidate can still admit a button command or run an expiry later. A subsequent valid reload can leave the failed candidate's off free to cut short the replacement's new on period. Q13 covers writes admitted by a controller before it is closed. The candidate in this path never reaches that close. [plan.md:134](plan.md#L134), [plan.md:321](plan.md#L321), [swkit.go:433](../../swkit.go#L433), [swkit.go:465](../../swkit.go#L465), [button.go:120](../../button.go#L120), [drivers/wago_driver.go:300](../../drivers/wago_driver.go#L300), [cmd/app/main.go:137](../../cmd/app/main.go#L137).

**Suggested fix.** Order fallible setup work before any button can dispatch, or require failure cleanup that closes command admission, cancels timers and cleans up the partially started candidate. Test a setup error after an emitter has dispatched an on command if that sequence remains possible. Use an injected emitter or extend the mock for the setup-boundary check, since its current `GetPushEventEmitter` always returns an error. [plan.md:590](plan.md#L590), [drivers/mock_io_driver.go:205](../../drivers/mock_io_driver.go#L205).

Disposition: Fixed in r9. `Setup` closes the auto-off controller on every error return, so a failed candidate admits nothing and keeps no timer (AC9).

#### R8-F2 — Blocking — Trusted on can suppress a needed analog-only on write

Inside the trust window, the analog-only no-op decision uses the last accepted on as proof that the light is already on. A Shelly `Light.Set` can succeed at publish time even if the light never acts on it, so a second explicit on through a scene or button can be counted as accepted without sending anything. For example, with a 60 s period, an on issued again at 10 s sees trusted on even when readback correctly says off. Today's pending-level override has expired by then, so the existing path would issue the second write. Further no-op renewals can keep extending both the deadline and the trust window while the light stays off. Q14 describes an undelivered off, and Q15 describes wrong driver readback. In this sequence the readback is correct and swkit suppresses the second command. [plan.md:188](plan.md#L188), [plan.md:204](plan.md#L204), [plan.md:229](plan.md#L229), [dimmable_light.go:102](../../dimmable_light.go#L102), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:408](../../dimmable_light.go#L408), [drivers/shelly_driver.go:856](../../drivers/shelly_driver.go#L856), [drivers/shelly_driver.go:874](../../drivers/shelly_driver.go#L874), [mqtt/mqtt_rpc.go:175](../../mqtt/mqtt_rpc.go#L175).

**Suggested fix.** Define when an analog-only on can skip its driver write. Keep the shared entry's protection against a stale positive level after an accepted off, and ensure trusted on alone cannot swallow a second explicit on. Keep the current brightness when the light is already on. Add the accepted-but-undelivered on followed by an explicit on to AC4, or state the command suppression as a user-owned behavior limit with a corresponding acceptance case.

Disposition: Fixed in r9. The analog-only no-op decision no longer uses trusted on: it follows the pending level (3 s, now shared per output) and then the reading; trusted off still forces the write; a no-op starts no trust window (AC4).

#### R8-F3 — Major — Separate outputs can still share the driver lock that delays expiry

The runtime says a blocked brightness write never delays expiry, and AC4 only says brightness is blocked in its own driver. Setup can bind both power and brightness to the same Wago driver. In that configuration the analog setter and digital setter need the same mutex, held across the Modbus write. The expiry can take its output slot and still wait behind brightness in the driver. The new slot rule fixes the GPIO-power/Wago-brightness case. [plan.md:250](plan.md#L250), [plan.md:486](plan.md#L486), [swkit.go:394](../../swkit.go#L394), [swkit.go:410](../../swkit.go#L410), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831), [drivers/wago_driver.go:889](../../drivers/wago_driver.go#L889).

**Suggested fix.** Keep the separate write outside the power slot. Qualify the expiry guarantee and AC4 with independently writable outputs, and state that outputs sharing a driver lock can still wait for one another.

Disposition: Fixed in r9 by qualifying the claim: the brightness write never holds the power slot; outputs behind one driver lock can still wait for each other, as today (AC4).

#### R8-F4 — Minor — Shutdown can fall between a timed write result and revert registration

The write result drops the in-flight count, then `SetValueFor` registers its revert as a later operation inside the slot. If `Close` marks the controller closed and cancels pending timers between those operations, the write had already returned from the driver and the new result guard does not cover it. The existing timed close only cancels entries already in the map. The newly registered callback is refused at eventual write admission, but its timer can outlive shutdown. AC9 releases the write after close and misses this ordering. [plan.md:185](plan.md#L185), [plan.md:195](plan.md#L195), [plan.md:300](plan.md#L300), [plan.md:321](plan.md#L321), [plan.md:552](plan.md#L552), [timed_control.go:66](../../timed_control.go#L66), [timed_control.go:78](../../timed_control.go#L78).

**Suggested fix.** Order managed revert registration atomically with the closed check and shutdown cancellation. Exercise a successful write paused after publishing its result and before scheduling the revert.

Disposition: Fixed in r9. Revert registration checks `closed` under the controller mutex, the same mutex under which `Close` cancels reverts (AC9).

#### R8-F5 — Minor — Q10 overstates what the Shelly trust window covers

Q10 calls 30 s longer than the slowest readback, including Shelly. Shelly's read returns cached component state, its periodic refresh requests status after five minutes without a device update, and cached status can still pass the device-wide health check. A missing output report can therefore leave a healthy old off bit after 30 s, and the reading rule can clear a commanded deadline longer than that. Q15 already hands trusting healthy but wrong readback to the user, while the intended commanded outcome says it does not depend on readback. [plan.md:44](plan.md#L44), [plan.md:81](plan.md#L81), [plan.md:86](plan.md#L86), [plan.md:219](plan.md#L219), [drivers/shelly_driver.go:29](../../drivers/shelly_driver.go#L29), [drivers/shelly_driver.go:282](../../drivers/shelly_driver.go#L282), [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222).

**Suggested fix.** Describe 30 s as a heuristic and qualify the commanded outcome. Arming is independent of readback, and a later eligible off reading can still disarm it under Q15.

Disposition: Fixed in r9 by wording: 30 s is a heuristic, and arming is independent of readback while a later off reading can still disarm (Q10, Q15).

### Outcome

Outcome: Blocking findings R8-F1 and R8-F2.

Planner follow-up (2026-11-30): all five findings dispositioned as fixed in r9; none rejected or deferred. r9 goes to Round 9.

## Round 9

Date: 2026-11-30
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r9 @ 511a2fd

### Round 8 follow-up

- **R8-F1 — Resolved for orphaned auto-off callbacks.** Closing the controller on all `Setup` errors cancels the candidate's timers and refuses subsequent managed writes from already-subscribed buttons. An on that completed before the failure remains a separate problem (R9-F1). [plan.md:347](plan.md#L347), [swkit.go:465](../../swkit.go#L465), [swkit.go:470](../../swkit.go#L470), [button.go:120](../../button.go#L120), [cmd/app/main.go:137](../../cmd/app/main.go#L137).
- **R8-F2 — Resolved for the reported sequence.** Trusted on alone cannot suppress a repeat on after the three-second pending level expires, and a no-op leaves trust unchanged. The pending-level rule still needs the read-error case in R9-F6. [plan.md:192](plan.md#L192), [plan.md:220](plan.md#L220), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:408](../../dimmable_light.go#L408), [drivers/shelly_driver.go:856](../../drivers/shelly_driver.go#L856), [mqtt/mqtt_rpc.go:175](../../mqtt/mqtt_rpc.go#L175).
- **R8-F3 — Resolved.** The brightness write stays outside the power slot, and r9 now allows a shared Wago mutex to delay expiry. AC4 uses different drivers for the independent-write case. [plan.md:273](plan.md#L273), [plan.md:528](plan.md#L528), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831), [drivers/wago_driver.go:889](../../drivers/wago_driver.go#L889).
- **R8-F4 — Resolved.** Registration checks `closed` under the controller mutex used for cancellation, closing the gap where the current timed controller can schedule a revert after its cancellation pass. AC9 puts `Close` in that gap. [plan.md:197](plan.md#L197), [plan.md:601](plan.md#L601), [timed_control.go:66](../../timed_control.go#L66), [timed_control.go:78](../../timed_control.go#L78).
- **R8-F5 — Partially resolved.** The 30-second window is now a heuristic and the commanded outcome allows a later eligible off reading to disarm. Q10 still gives the Shelly component cache a five-minute upper bound (R9-F5). [plan.md:44](plan.md#L44), [plan.md:83](plan.md#L83), [drivers/shelly_driver.go:282](../../drivers/shelly_driver.go#L282), [drivers/shelly/shelly_device.go:340](../../drivers/shelly/shelly_device.go#L340).

### Findings and dispositions

#### R9-F1 — Blocking — A failed setup can leave a managed load energized without its deadline

The first button subscribes during `Setup` and can finish an on action on a managed outlet before a later button fails resolution. The r9 failure cleanup then cancels the outlet's only deadline. On reload, the old instance has already been closed, and the failed candidate never reaches publication or starts its observer. An outlet dependent on swkit for auto-off can therefore stay on indefinitely even with a responsive driver. Q13 covers a write still in the driver at shutdown. This write completed before cleanup began, and AC9 currently checks that its expiry never writes. [plan.md:347](plan.md#L347), [plan.md:594](plan.md#L594), [swkit.go:433](../../swkit.go#L433), [swkit.go:465](../../swkit.go#L465), [button.go:120](../../button.go#L120), [button.go:155](../../button.go#L155), [cmd/app/main.go:132](../../cmd/app/main.go#L132).

**Suggested fix.** Finish all fallible setup work before any button can dispatch a hardware action. For example, resolve and validate every button before subscribing the first one. Keep the controller close guard for failure cleanup. In AC9, verify that the candidate issues no on in the failed setup case. AC14 can still exercise an event fired at subscription after validation on successful setup.

Disposition: Fixed in r10. Button subscription is split from construction and happens after the last fallible step of `Setup`, so a failed candidate has issued no command; the close-on-error guard stays (AC9).

#### R9-F2 — Major — An early button event can panic before reaching the managed device

The plan counts on button dispatch during `Setup` and supports the daemon without a HomeKit PIN. `NewButton` subscribes immediately, but the event handler accesses `bu.ss` before dispatching the control action whenever the button's `DisableHomekit` is false. `InitHk` creates `bu.ss` later, and the daemon skips HomeKit startup altogether without a PIN. A supported single press in either interval can panic before the power write. A fixture with `DisableHomekit: true` would pass AC14 while missing the default configuration. [plan.md:134](plan.md#L134), [plan.md:315](plan.md#L315), [plan.md:638](plan.md#L638), [button.go:120](../../button.go#L120), [button.go:139](../../button.go#L139), [button.go:182](../../button.go#L182), [cmd/app/main.go:94](../../cmd/app/main.go#L94), [swkit.go:626](../../swkit.go#L626).

**Suggested fix.** Make publishing to the HomeKit button service conditional on synchronized service readiness. Keep device actions available before that service exists. Exercise a default-enabled button before HomeKit initialization and with no PIN.

Disposition: Fixed in r10 as a prerequisite: the button publishes to its HomeKit service only once it exists (atomic pointer) and always runs its control actions (AC14).

#### R9-F3 — Major — Automatic off can race HomeKit callback registration

The observer starts at the end of `Setup`, before accessory initialization. An already-on Wago output can get a one-second deadline and expire while `StartHomeKit` is registering the Light or Outlet callback on that output. The Wago setter reads and calls `onStateUpdate` under the driver mutex, but callback registration assigns it without the mutex. For Shelly, an expiry-triggered status notification can likewise read `onStateUpdate` under `ioMu` while registration assigns it without synchronization. The prerequisites cover cached state and Shelly device pointers, leaving these startup writes and notifications outside the race coverage. [plan.md:134](plan.md#L134), [plan.md:307](plan.md#L307), [cmd/app/main.go:195](../../cmd/app/main.go#L195), [cmd/app/main.go:344](../../cmd/app/main.go#L344), [light.go:71](../../light.go#L71), [outlet.go:76](../../outlet.go#L76), [drivers/wago_driver.go:846](../../drivers/wago_driver.go#L846), [drivers/wago_driver.go:857](../../drivers/wago_driver.go#L857), [drivers/shelly_driver.go:693](../../drivers/shelly_driver.go#L693), [drivers/shelly_driver.go:770](../../drivers/shelly_driver.go#L770).

**Suggested fix.** Include callback publication and lookup in the synchronization prerequisites, or order initialization and automatic writes so these paths cannot overlap. Exercise expiry across the registration boundary with the race detector.

Disposition: Fixed in r10 as a prerequisite: Wago and Shelly register `onStateUpdate` under the mutex their readers hold, with a `-race` test.

#### R9-F4 — Minor — An observer result can create a deadline after shutdown cancellation

The reading rule checks `writing`, `writeSeq` and `trustUntil`. Observation discards reads that return after cancellation. A Wago state read can already have returned on and the observer can be paused before it acquires the controller mutex. `Close` can then set `closed` and cancel timers. If the observer resumes and passes the stated checks, it creates a fresh timer after the cancellation pass. Even if the bounded drain waits for that observer and the callback eventually refuses to write, the timer can retain the closed instance for a full period. [plan.md:242](plan.md#L242), [plan.md:285](plan.md#L285), [plan.md:357](plan.md#L357), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [swkit.go:523](../../swkit.go#L523).

**Suggested fix.** Check shutdown state when applying a read under the same mutex that closes admission. Add a teardown case that pauses after the driver read returns and before its result is applied.

Disposition: Fixed in r10. Applying a reading checks `closed` under the controller mutex (AC9).

#### R9-F5 — Minor — Shelly's component cache has no five-minute freshness bound

Q10 says a healthy old output bit can survive until the next status, with a five-minute bound. The driver only requests a full status after more than five minutes without a device refresh. Partial status updates advance the device-wide timestamp without necessarily touching the output bit. They can keep that bit healthy and postpone the full request indefinitely. Q15 already gives the user the decision about trusting that bit. Q10's bound understates the duration of the assumption. [plan.md:83](plan.md#L83), [plan.md:88](plan.md#L88), [drivers/shelly_driver.go:30](../../drivers/shelly_driver.go#L30), [drivers/shelly_driver.go:282](../../drivers/shelly_driver.go#L282), [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222), [drivers/shelly/shelly_device.go:305](../../drivers/shelly/shelly_device.go#L305), [drivers/shelly/shelly_device.go:340](../../drivers/shelly/shelly_device.go#L340).

**Suggested fix.** Describe the five minutes as the device-wide idle refresh threshold and say that a cached component bit can remain healthy beyond it. Keep the 30-second heuristic and the user decision in Q15.

Disposition: Fixed in r10 by wording in Q10: no five-minute bound is claimed.

#### R9-F6 — Minor — A pending level can suppress an on after a read error

The analog-only no-op rule gives an unconfirmed positive level precedence within three seconds and only explicitly writes on a read error in the fallback. Today's `readLevel` returns a driver error before looking at its pending level, and `setAnalogOnlyLocked` then attempts the requested on. Wago can return a stale-state error within that three-second window, and Shelly can return a health error from a failed write to another component on the same unit. With an active pending level, the r9 ordering can acknowledge and renew an on without attempting the recovery write. [plan.md:220](plan.md#L220), [plan.md:520](plan.md#L520), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:408](../../dimmable_light.go#L408), [drivers/wago_driver.go:874](../../drivers/wago_driver.go#L874), [drivers/shelly/shelly_device.go:52](../../drivers/shelly/shelly_device.go#L52), [drivers/shelly/shelly_device.go:182](../../drivers/shelly/shelly_device.go#L182).

**Suggested fix.** Preserve the existing write-on-read-error behavior even with a pending level. Add that case to AC4 while keeping the shared pending-level behavior for successful lagging reads.

Disposition: Fixed in r10. A failed driver read makes the on write happen even with a pending level, as today (AC4).

#### R9-F7 — Minor — The rejected-expiry guarantee conflicts with the reading rule

The intended outcome promises once-a-minute retries, the write table schedules `min(N, 60 s)`, and AC7(a) says retries continue until accepted. Under the reading table, an eligible off reading clears the scheduled retry. For example, a Wago write can return an error while the cached reading remains usable, and a later successful poll can observe an outside off before the retry. The level-based rule then correctly stops retrying. The current wording would lead a test or implementation to require another off anyway. [plan.md:61](plan.md#L61), [plan.md:195](plan.md#L195), [plan.md:242](plan.md#L242), [plan.md:558](plan.md#L558), [drivers/wago_driver.go:465](../../drivers/wago_driver.go#L465), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:839](../../drivers/wago_driver.go#L839).

**Suggested fix.** State the `min(N, 60 s)` cadence consistently and make AC7(a) conditional on the retry deadline remaining active. Cover an eligible off reading between a rejected expiry and its scheduled retry.

Disposition: Fixed in r10 by wording: retries follow min(N, 60 s) while the deadline stays; an eligible off reading ends them (AC7 a).

### Outcome

Outcome: Blocking finding R9-F1.

Planner follow-up (2026-11-30): all seven findings dispositioned as fixed in r10; none rejected or deferred. r10 goes to Round 10.

## Round 10

Date: 2026-11-30
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r10 @ 0afd2fa

### Round 9 follow-up

- **R9-F1 — Resolved.** Moving subscriptions after all fallible setup work prevents an earlier button from writing when a later button fails resolution. AC9 checks that the emitter was never subscribed. [plan.md:366](plan.md#L366), [plan.md:628](plan.md#L628), [swkit.go:465](../../swkit.go#L465), [swkit.go:470](../../swkit.go#L470), [button.go:120](../../button.go#L120).
- **R9-F2 — Resolved.** An atomic service pointer lets the handler skip HomeKit publication before service initialization and still dispatch the action, including on the no-PIN path in AC14. [plan.md:325](plan.md#L325), [plan.md:662](plan.md#L662), [button.go:139](../../button.go#L139), [button.go:155](../../button.go#L155), [button.go:182](../../button.go#L182), [cmd/app/main.go:94](../../cmd/app/main.go#L94).
- **R9-F3 — Resolved for the callback field.** The proposed registration locks match the existing locks used when Wago invokes the callback and Shelly captures it. [plan.md:332](plan.md#L332), [drivers/wago_driver.go:831](../../drivers/wago_driver.go#L831), [drivers/wago_driver.go:846](../../drivers/wago_driver.go#L846), [drivers/wago_driver.go:857](../../drivers/wago_driver.go#L857), [drivers/shelly_driver.go:693](../../drivers/shelly_driver.go#L693), [drivers/shelly_driver.go:770](../../drivers/shelly_driver.go#L770).
- **R9-F4 — Resolved.** The closed check at result publication prevents a returned Wago read from creating a timer after shutdown cancels timers. AC9 exercises that ordering. [plan.md:245](plan.md#L245), [plan.md:626](plan.md#L626), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [swkit.go:523](../../swkit.go#L523).
- **R9-F5 — Resolved.** Q10 now describes the five minutes as a device-wide idle refresh threshold. Partial updates can keep an unchanged component bit healthy under Q15. [plan.md:84](plan.md#L84), [drivers/shelly_driver.go:31](../../drivers/shelly_driver.go#L31), [drivers/shelly_driver.go:282](../../drivers/shelly_driver.go#L282), [drivers/shelly/shelly_device.go:222](../../drivers/shelly/shelly_device.go#L222), [drivers/shelly/shelly_device.go:305](../../drivers/shelly/shelly_device.go#L305), [drivers/shelly/shelly_device.go:340](../../drivers/shelly/shelly_device.go#L340).
- **R9-F6 — Resolved.** A driver read error forces the analog-only on write even with a pending level, matching the current error-first rule. AC4 covers that case across members. [plan.md:221](plan.md#L221), [plan.md:545](plan.md#L545), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:408](../../dimmable_light.go#L408).
- **R9-F7 — Resolved.** The outcome and AC7(a) agree on `min(N, 60 s)` while the retry deadline remains active. An eligible Wago off sample after a rejected write clears the retry. [plan.md:61](plan.md#L61), [plan.md:245](plan.md#L245), [plan.md:579](plan.md#L579), [drivers/wago_driver.go:465](../../drivers/wago_driver.go#L465), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816), [drivers/wago_driver.go:839](../../drivers/wago_driver.go#L839).

### Findings and dispositions

#### R10-F1 — Major — A forced sync can see partially initialized HomeKit state

The accessory nil guard only covers part of initialization. `startServices` launches the ticker before `StartHomeKit` initializes accessories, and the first tick forces sync. `Light.InitHk` and `Outlet.InitHk` assign `hk` before `fault` and `withCallback`. A tick in that interval can pass the new guard and dereference a nil `fault`, and a tick overlapping later initialization can race those field assignments. Locking the driver callback field addresses R9-F3, while AC14's no-PIN fixture never exercises concurrent accessory initialization. [plan.md:319](plan.md#L319), [plan.md:332](plan.md#L332), [plan.md:662](plan.md#L662), [cmd/app/main.go:82](../../cmd/app/main.go#L82), [swkit.go:494](../../swkit.go#L494), [swkit.go:626](../../swkit.go#L626), [light.go:62](../../light.go#L62), [light.go:115](../../light.go#L115), [outlet.go:68](../../outlet.go#L68), [outlet.go:107](../../outlet.go#L107).

**Suggested fix.** Order the first device sync after synchronous accessory initialization, or publish accessory readiness with synchronization once all fields used by `Sync` are ready. Exercise a forced tick across initialization with a PIN under `-race`.

Disposition: Fixed in r11 as a prerequisite: `startServices` starts the sync ticker only after `StartHomeKit` has returned, so no `Sync` overlaps accessory initialisation (AC14).

#### R10-F2 — Major — Standalone timed control can arm auto-off

`Setup` builds entries even when auto-off is disabled. The timed-control rules route every member through the shared power-write core, whose admission checks `closed` and whose accepted on sets a deadline. The standalone TUI has a timed prompt that calls this path through its state provider. With a five-second configured period and a 60-second request, the member rule can switch the device off at five seconds and cancel the requested revert while the UI says auto-off is inactive. Q12 and AC14 require the inactive behavior. [plan.md:86](plan.md#L86), [plan.md:137](plan.md#L137), [plan.md:180](plan.md#L180), [plan.md:340](plan.md#L340), [plan.md:672](plan.md#L672), [cmd/tui/main.go:65](../../cmd/tui/main.go#L65), [ui/tui/tui.go:874](../../ui/tui/tui.go#L874), [state_provider.go:826](../../state_provider.go#L826).

**Suggested fix.** Apply the managed timed-control path only when auto-off is enabled and the device has an entry. Extend AC14 to verify that a standalone timed on lasts for the requested duration and reverts normally without arming auto-off.

Disposition: Fixed in r11. A controller that is not enabled only holds periods for display; commands and timed control use today's paths (AC14).

#### R10-F3 — Major — A queued command can start a driver read after shutdown

Q13 says queued commands are refused. `Toggle` and `set_for` take the slot and can read effective power before the shared power-write core checks `closed`. An old provider call retains its resolved device across a reload. If the call waits for the slot until after `Close`, the prior-state read can still enter the old driver. A stale Grenton read can start an HTTP refresh after the drain has ended because its driver `Close` leaves that path available. The eventual power write is refused, but the queued command has already started driver work outside the stated drain. [plan.md:87](plan.md#L87), [plan.md:183](plan.md#L183), [plan.md:256](plan.md#L256), [plan.md:345](plan.md#L345), [plan.md:377](plan.md#L377), [state_provider.go:625](../../state_provider.go#L625), [state_provider.go:800](../../state_provider.go#L800), [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/grentonio_driver.go:182](../../drivers/grentonio_driver.go#L182), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349).

**Suggested fix.** Close admission to command-side driver reads as well as writes, and include admitted reads in the bounded drain. Keep the separate closed check before writing. Cover a queued toggle or timed request that resumes after `Close` and makes zero driver calls.

Disposition: Fixed in r11. Every slot holder checks `closed` before any driver call and is counted in flight until it releases the slot (AC9).

#### R10-F4 — Minor — AC10 promises no close delay despite the bounded drain

The observation and shutdown rules wait up to ten seconds for admitted reads. AC10 says a blocked read does not delay `Close`, which contradicts that wait. The driver's own close can add time too, for example Wago takes the same mutex its output reads use. Testing immediate return could lead the implementation to drop the planned drain. [plan.md:298](plan.md#L298), [plan.md:377](plan.md#L377), [plan.md:636](plan.md#L636), [swkit.go:531](../../swkit.go#L531), [drivers/wago_driver.go:610](../../drivers/wago_driver.go#L610), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).

**Suggested fix.** In AC10, verify that the auto-off controller's drain returns at its bound with an admitted read still blocked, using a fake whose driver close returns independently.

Disposition: Fixed in r11 by correcting AC10: `Close` returns at its bound with the read still blocked.

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-30): all four findings dispositioned as fixed in r11; none rejected or deferred.

## Round 11

Date: 2026-11-30
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r11 @ 98e34a8

### Round 10 follow-up

- **R10-F1 — Resolved.** Moving the ticker launch after `StartHomeKit` puts the first forced sync after synchronous accessory initialization, including the server creation error path. [plan.md:327](plan.md#L327), [cmd/app/main.go:86](../../cmd/app/main.go#L86), [swkit.go:505](../../swkit.go#L505), [swkit.go:626](../../swkit.go#L626), [swkit.go:639](../../swkit.go#L639).
- **R10-F2 — Resolved.** The inactive setup path keeps timed requests on the legacy path. AC14 checks that the standalone TUI's timed on lasts 60 seconds and reverts with a five-second auto-off period configured. [plan.md:145](plan.md#L145), [plan.md:691](plan.md#L691), [cmd/tui/main.go:65](../../cmd/tui/main.go#L65), [ui/tui/tui.go:874](../../ui/tui/tui.go#L874), [state_provider.go:826](../../state_provider.go#L826).
- **R10-F3 — Partially resolved.** The closed check now covers the toggle decision and timed prior-state capture before they reach a driver, and counts admitted reads through slot release. The provider's separate toggle readback still escapes that check (R11-F1). [plan.md:214](plan.md#L214), [plan.md:646](plan.md#L646), [light.go:145](../../light.go#L145), [timed_control.go:52](../../timed_control.go#L52), [state_provider.go:661](../../state_provider.go#L661).
- **R10-F4 — Resolved.** AC10 tests the controller's ten-second drain with a fake whose driver close returns independently. The real Wago driver close still waits for the mutex shared with output reads and writes. [plan.md:653](plan.md#L653), [swkit.go:531](../../swkit.go#L531), [drivers/wago_driver.go:610](../../drivers/wago_driver.go#L610), [drivers/wago_driver.go:816](../../drivers/wago_driver.go#L816).

### Findings and dispositions

#### R11-F1 — Major — A refused toggle can still start a driver read after shutdown

The closed check in Commands and AC9 covers the device's `Toggle`. `SwKitProvider.ToggleDevice` keeps the resolved device across reload and unconditionally reads it again to construct `NewState` after `device.Toggle()` returns. A call queued at the slot can therefore resume after `Close`, correctly skip the toggle, then read the old driver outside the drain. On Grenton a stale output read can start an HTTP refresh even after driver close. A device-level AC9 test would miss the provider path. [plan.md:214](plan.md#L214), [plan.md:392](plan.md#L392), [plan.md:646](plan.md#L646), [state_provider.go:625](../../state_provider.go#L625), [state_provider.go:661](../../state_provider.go#L661), [state_provider.go:889](../../state_provider.go#L889), [drivers/grentonio_driver.go:42](../../drivers/grentonio_driver.go#L42), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349).

**Suggested fix.** Give the provider an admission result for managed toggles so it can return a refused result without a driver read. Keep any managed command readback within the admitted operation or give it its own admission check. Exercise the queued toggle through the provider in AC9.

Disposition: Fixed in r12. The provider's readback after a command on a member device goes through the controller and is refused without a driver call once it is closed (AC9).

#### R11-F2 — Major — Dimming down can switch an analog-only light back on after expiry

Command mapping puts the absolute level write in the power slot. The provider's `adjust_brightness` and the shared button and scene dispatcher still calculate the absolute target from a read before that write. A request to dim a light from 60% by 10 points can read 60%, lose the slot to expiry, then write 50% and arm a new period. If the adjustment wins the slot first it should renew the deadline. If expiry wins first the adjustment should start from the off level and clamp to zero. The split operation can instead produce an off followed by a new on, even with immediate driver readback. [plan.md:272](plan.md#L272), [plan.md:282](plan.md#L282), [plan.md:564](plan.md#L564), [state_provider.go:731](../../state_provider.go#L731), [state_provider.go:748](../../state_provider.go#L748), [actions.go:26](../../actions.go#L26), [dimmable_light.go:207](../../dimmable_light.go#L207).

**Suggested fix.** Order the relative level read, target calculation, and level write together under the managed analog-only output slot for both control paths. Respect the trusted off level when an accepted off has yet to appear in readback. Add an AC4 case where expiry wins against a dim-down request.

Disposition: Fixed in r12. Relative brightness on an analog-only member reads, computes and writes under the slot, from the effective level (AC4).

#### R11-F3 — Major — Unmanaged timed requests lose their existing ordering unless the plan preserves it separately

The inactive and unmanaged paths promise current timed behavior. Today `tc.mu` serializes prior-state capture, the initial output write and revert registration. The rework makes `tc.mu` map-only and defines command ordering only for managed entries. On an unmanaged light, a first timed on can write on and pause before registration. A second timed off then sees no pending entry and captures the first request's temporary on state as its revert target. Today the second request waits and inherits the original off target. AC14's single standalone request cannot distinguish the two behaviors. [plan.md:145](plan.md#L145), [plan.md:354](plan.md#L354), [plan.md:517](plan.md#L517), [plan.md:691](plan.md#L691), [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:64](../../timed_control.go#L64), [timed_control_test.go:54](../../timed_control_test.go#L54).

**Suggested fix.** Require unmanaged requests for the same device to retain the ordering from prior-state capture through revert registration while keeping the shared map mutex out of driver calls. Verify with two overlapping unmanaged requests, including the disabled-controller path.

Disposition: Fixed in r12. Devices outside the managed path keep today's per-device ordering of timed requests through a per-device mutex (AC8).

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-30): all three findings dispositioned as fixed in r12; none rejected or deferred. Round 11 reviewed r11 and found no blocking finding. r12 differs from r11 only by the fixes for that round's findings and has not had a review round of its own.

## Round 12

Date: 2026-11-30
Planner: Claude Fable 5.2
Reviewer: gpt-6.2-sol
Plan revision: r12 @ f2cfd2f

### Round 11 follow-up

- **R11-F1 — Resolved.** The controller now gates the provider's separate toggle readback, and AC9 exercises refusal through the provider with zero driver calls. [plan.md:220](plan.md#L220), [plan.md:670](plan.md#L670), [state_provider.go:661](../../state_provider.go#L661), [state_provider.go:889](../../state_provider.go#L889).
- **R11-F2 — Resolved.** Both relative-brightness paths now read, calculate and write under the analog-only output slot. AC4 covers a dim-down on either side of expiry, using the trusted off level when expiry wins. [plan.md:227](plan.md#L227), [plan.md:586](plan.md#L586), [state_provider.go:748](../../state_provider.go#L748), [actions.go:26](../../actions.go#L26), [dimmable_light.go:207](../../dimmable_light.go#L207).
- **R11-F3 — Resolved for overlapping requests.** The per-device mutex preserves ordering from prior-state capture through revert registration, and AC8 checks this on both the unmanaged and disabled-controller paths. [plan.md:368](plan.md#L368), [plan.md:652](plan.md#L652), [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:73](../../timed_control.go#L73).

### Findings and dispositions

#### R12-F1 — Major — An analog-only command can start its write after shutdown closes admission

The power-write core checks `closed` before calling the reused `SetValue` body. On an analog-only light that body can enter a driver read to decide whether to write or to remember the current level. Wago's analog read waits on the driver's mutex, and the subsequent setter acquires it separately. If `Close` runs during the read, the plan lets the old command proceed from that read to its first driver write. With the controller drain exhausted, the write can race driver teardown. Q13 accepts late completion of writes already inside a driver, and AC9 exercises those writes and commands waiting for the slot. A command already holding the slot but still reading is a separate case. [plan.md:87](plan.md#L87), [plan.md:164](plan.md#L164), [plan.md:183](plan.md#L183), [plan.md:418](plan.md#L418), [plan.md:655](plan.md#L655), [dimmable_light.go:267](../../dimmable_light.go#L267), [dimmable_light.go:397](../../dimmable_light.go#L397), [dimmable_light.go:408](../../dimmable_light.go#L408), [drivers/wago_driver.go:874](../../drivers/wago_driver.go#L874), [drivers/wago_driver.go:889](../../drivers/wago_driver.go#L889).

**Suggested fix.** Keep the preliminary read under the slot and require write admission after it, immediately before the driver setter. In AC9, close the controller with an analog-only command held in the preliminary read and verify that releasing the read makes no setter call.

Disposition: Fixed in r13. Admission is checked again after an analog-only command's preliminary read, immediately before the setter (AC9).

#### R12-F2 — Major — The timed rework can register an unmanaged revert after teardown

Today an unmanaged request already in `SetValue` holds `tc.mu` through revert registration. `Close` acquires that same mutex before cancelling all entries, so it sees the revert from that request. The rework makes `tc.mu` map-only and orders unmanaged requests with per-device locks. The closed check at revert registration is specified in the managed power-write path. On the unmanaged path, `Close` can now clear the map while the initial write is still in progress, then the returning request can register a new revert on the old instance. A Grenton revert can still reach the hardware because its driver close leaves writes available. This affects an unmanaged output even when other outputs in the daemon use auto-off. [plan.md:145](plan.md#L145), [plan.md:201](plan.md#L201), [plan.md:368](plan.md#L368), [plan.md:411](plan.md#L411), [timed_control.go:46](../../timed_control.go#L46), [timed_control.go:64](../../timed_control.go#L64), [timed_control.go:78](../../timed_control.go#L78), [swkit.go:523](../../swkit.go#L523), [drivers/grentonio_driver.go:52](../../drivers/grentonio_driver.go#L52), [drivers/grentonio_driver.go:349](../../drivers/grentonio_driver.go#L349).

**Suggested fix.** Apply the registration-versus-close check to unmanaged reverts as well, including when auto-off is disabled. Exercise shutdown during an unmanaged timed write and verify that the returning request leaves no revert.

Disposition: Fixed in r13. The timed controller has its own `closed` flag under `tc.mu`, checked at revert registration for every device (AC9).

#### R12-F3 — Minor — The provider readback rule can change set and timed acknowledgements

Commands groups `set` and `set_for` with toggle and brightness as paths that read the device again. `SetDevice` and `SetDeviceValueFor` currently return the requested state directly. The control server exposes that result as `is_on`, and the agent uses it to report what it set. Implementing the rule literally could make an accepted on report off on a lagging driver and add a blocking read to both paths. [plan.md:220](plan.md#L220), [state_provider.go:690](../../state_provider.go#L690), [state_provider.go:718](../../state_provider.go#L718), [state_provider.go:756](../../state_provider.go#L756), [state_provider.go:826](../../state_provider.go#L826), [server/control_server.go:355](../../server/control_server.go#L355), [agent/tools_device.go:159](../../agent/tools_device.go#L159).

**Suggested fix.** Apply the readback guard to toggle and brightness. Preserve the requested-state acknowledgement for accepted `set` and `set_for` operations and use the managed command result to report refusals.

Disposition: Fixed in r13. The readback guard applies to toggle and brightness; `set` and `set_for` keep the requested-state acknowledgement and report refusals from the command result (AC9).

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-30): all three findings dispositioned as fixed in r13; none rejected or deferred. Round 12 reviewed r12 and found no blocking finding. r13 differs from r12 only by the fixes for that round's findings and has not had a review round of its own.

## Decisions

- **D1 (user, 2026-11-30, plan r12 @ 56e9f3c) — Q3.** Expected behaviour, in the user's words: "timer running, device is set OFF (from whatever source): timer cancelled" and "timer running, device get ON signal - timer is reset, no parallel timer just reset and start again". Source: user message in the planning conversation, 2026-11-30, answering the approval request for r12 @ 56e9f3c.
  Planner's reading (not the user's words): r12 already behaves this way, so the plan is unchanged. One timer exists per power output; an off from swkit or seen in a reading clears it; an on command restarts it. The user did not restate whether a switch-on from outside swkit starts a timer when none is running; r12 keeps that default (yes). Two limits already in r12 apply to "ON signal": an on from outside swkit to a device that is already on produces no change swkit can read, and HomeKit does not deliver a repeated on (Q18, accepted in D2).
- **D2 (user, 2026-11-30, plan r12 @ 56e9f3c) — all other topics.** "Q-all other: defaults accepted": the defaults of Q1, Q2, Q4 to Q9 and Q11 to Q18 as listed in the approval request. Source: user message in the planning conversation, 2026-11-30, answering the approval request for r12 @ 56e9f3c.
  This records decisions on the open topics. It is not recorded as approval to implement: the message did not name a revision to implement.
- **D3 (user, 2026-11-30, plan r12 @ 56e9f3c) — Q3, follow-up to D1.** "confirm - outside swkit switch on signal also starts a timer" and "confirm limits - if swkit cant see on action - it wont act on it". Source: user message in the planning conversation, 2026-11-30, answering the planner's question after D1. This closes the point D1 left open; r12 is unchanged. The same message asked for one more review round before implementation.
- **D4 (user, 2026-11-30) — approval.** Plan r13 @ 57b3b88 approved for implementation, full scope. Source: user message in the planning conversation, 2026-11-30: "approve CHG-001 R13 and CHG-002 R15 / Proceed with implementation." The same message authorised pushing the change records and asked for implementation by orchestrated coding and reviewing agents (Claude), with Codex reviewing larger parts. All open topics were already resolved by earlier decisions. Known at approval and stated in the request: r13 applies the last review round's non-blocking findings and has not had a review round of its own.
