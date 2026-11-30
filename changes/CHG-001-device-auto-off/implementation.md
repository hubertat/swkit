# Implementation
Approved plan revision(s): r13 @ 57b3b88 (D4)

## Progress / continuation
All 11 plan steps are implemented on branch `chg-001-device-auto-off` (worktree `../swkit-chg001`, head `057b6d1`, 33 commits over `main`), not pushed, no PR yet. CHG-002's branch is stacked on it.
Open before acceptance: the visual check of the web UIs and the MicroPython check (see "Remaining work"), and the user's hardware check (AC16).

## Delivered behavior
Repository: swkit only.
- `AutoOffSeconds` (0–86400, omitted when 0) on Light, DimmableLight, ColorLight and Outlet. After a switch-on through swkit, or once swkit reads the device as on after an outside switch-on, the device is switched off when the period ends. Off from any source cancels the timer; on again restarts it; one timer per power output.
- Runs only in the daemon. The standalone TUI shows the setting and says timers are not running there.
- `set_for`: auto-off is the upper bound and removes a pending revert when its off is accepted.
- Config is checked before a reload tears anything down (`Preflight`).
- Editable as a duration (`30m`) in the TUI and web config editors (not for ColorLights). Remaining time is shown in the TUI dashboard, diagnostics UI, control UI (three styles), control and state JSON APIs (`auto_off_seconds`, `auto_off_in_ms`), both agent tools and the Presto detail sheet.
- Prerequisite fixes to existing code: GPIO access fenced against use after close; sync ticker starts after HomeKit accessories exist; buttons subscribe after the rest of setup succeeded and no longer panic without a HomeKit service; synchronised driver state in the mock, Grenton, Shelly, Wago and GPIO drivers; two lock-order deadlocks around button event detectors (Wago close, detector stop).

## Acceptance and verification results
Evidence is `go test -race ./...` on the branch head unless stated. Coverage ratings follow the last external review (Codex, `8254bd3`), updated for the fixes made after it.

| AC ID | Result | Evidence | Limitations |
| --- | --- | --- | --- |
| AC1 | Passed | `TestSetupAcceptsAutoOffSeconds`, `TestPreflightRejectsAutoOffOutOfRange`, `TestValidateEditableConfigAutoOffRange`, `TestHomeKitRestartSameInstanceNoAutoOff` | |
| AC2 | Passed | `TestPerformReloadKeepsInstanceOnPreflightError`, `TestAutoOffAC2_FailedReloadKeepsTimers` | |
| AC3 | Passed | `TestAutoOffAC3_*` (all five device wirings) | |
| AC4 | Passed | `TestAutoOffAC4_*` | Colour renewal is tested through the device's handler, not a HomeKit client |
| AC5 | Passed | `TestAutoOffAC5_*` | |
| AC6 | Passed | `TestAutoOffAC6_*` | Wago polling is simulated by a fake |
| AC7 | Passed | `TestAutoOffAC7a_*`, `AC7b_*`, `AC7c_*` | |
| AC8 | Passed | `TestAutoOffAC8_*` | |
| AC9 | Passed | `TestAutoOffAC9_*`, `TestGpioFenceAccessHeldAcrossClose` | |
| AC10 | Passed | `TestAutoOffAC10_*`, Grenton and Shelly race tests | |
| AC11 | Passed | `TestAutoOffAC11_*` | |
| AC12 | Passed in part | TUI, provider and server tests; JS duration parser checked against 80 shared cases under node | Web editor and Scene Studio round trip NOT checked in a browser |
| AC13 | Passed | `TestStateProviderAutoOffFields`, `TestControlDeviceListAutoOffFields`, `TestApiStateAutoOffFields`, agent tool tests, Presto model tests | |
| AC14 | Passed | `TestAutoOffAC14_*` in the root package and `cmd/app` | The exact window between provider swap and service start has no dedicated test |
| AC15 | Passed in part | `go build`, `go vet`, `go test -race -count=5 ./...`; Presto CPython tests (model, settings, mock) | MicroPython `mp_check` not run: no `micropython` binary on the development machine |
| AC16 | Not run | | Real Shelly and Wago hardware: user |
| AC17 | Not run | Presto simulator screenshot looked at by the orchestrating agent (legible) | Web editor, diagnostics UI, control UI styles and TUI layouts not looked at: no browser available to the agents; user confirms |

Reviews during implementation: Claude reviews of steps 1–2 and of the controller (62 mutations); Codex reviews of the core (13 findings), of the whole branch (10 findings) and a confirmation review (7 findings, none blocking). All findings were fixed or decided as recorded below; the Codex reports are kept outside the repository history.

## Deviations and decision references
None of these changes approved behaviour (D1–D4); they are implementation choices and discoveries.
- The managed `set_for` revert is stored on the controller's entry, not in the timed controller's map (plan "Timed control"); same behaviour.
- Analog-only outputs: the pending level and the level to restore are kept per output and shared by all devices on it, and are updated by every successful reading; an auto-off does not read the device first (found in review: a stalled read must not delay the off).
- A repeated on that writes nothing invalidates every overlapping reading, a little wider than the plan's wording; the next observation pass corrects it.
- The countdown is hidden while any command is pending, brightness included (plan: power commands).
- A Shelly dimmer component used both as `d_out` and as analog-only `a_out`, and one analog output in two roles, are warned about at setup (Q11); in the second case the brightness-role device skips its `DefaultSetpoint` write at startup.
- Extra, additive fields: `auto_off_running` on `/api/state`, `auto_off_not_running` in the agent tools.
- Known issue that predates this change and is not fixed: a data race inside `github.com/brutella/hap` v0.0.35 (a notification reads a characteristic value without its lock). Auto-off expiry is one more source of local updates next to Sync and driver callbacks. A workaround was written during implementation and removed again after review because it could deadlock on a HomeKit restart. Recorded in `CLAUDE.md` (Accepted Open Issues 3); reproduction: `SWKIT_HAP_RACE=1 go test -race -run TestHapRace .`.

## Remaining work and unverified behavior
- Visual check of the web config editor, diagnostics UI, control UI (tiles, list, compact) and TUI (AC17, browser part of AC12): user, or an agent with a browser.
- MicroPython check of the Presto code (`presto/sim/mp_check.sh`): needs a `micropython` binary.
- Hardware check (AC16): user.
- The `brutella/hap` race needs a fix in or a replacement of that library: proposed as a follow-up change if the user wants it.

## Code and delivery references
Branch `chg-001-device-auto-off`, head `057b6d1`, 33 commits, local only. Not merged, not deployed.

## Acceptance
Pending.
