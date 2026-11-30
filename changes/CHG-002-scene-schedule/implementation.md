# Implementation
Approved plan revision(s): r15 @ 57b3b88 (D5)

## Progress / continuation
All 12 plan steps are implemented on branch `chg-002-scene-schedule` (worktree `../swkit-chg002`, head `a4a50d2`), not pushed, no PR yet. The branch is stacked on `chg-001-device-auto-off` (`5e29172`): 43 commits of its own on top of CHG-001's 34. It cannot be merged before CHG-001.
Open before acceptance: the visual check of the web UIs and the MicroPython check (see "Remaining work"), and the user's on-site check (AC16).

## Delivered behavior
Repository: swkit only.
- Per scene state, `"Schedules": [{"At", "Days" | "Date", "OnlyFromOff"}]`; `At` is `HH:MM` or `sunrise|sunset|dawn|dusk` with an optional offset (whole minutes, at most 12 h); `Date` is `YYYY-MM-DD` (once) or `MM-DD` (yearly). Top-level `"Location": {"Latitude", "Longitude"}` is required only for sun entries.
- Sun times are computed in a new `sun` package (standard library only); within 26 s of the NOAA/USNO reference values used.
- The daemon runs one scheduler per configuration generation: an occurrence is carried out up to 5 minutes late, never replayed after a restart, reload or clock rewind, and nothing fires while the clock is before 2026-01-01 00:00 UTC. The standalone TUI shows forecasts only.
- Every scheduled attempt is logged with scene, state, entry and due time: selected (Info), error returned by the scene (Warn), skipped by `OnlyFromOff` (Info), dropped (Warn).
- A scene whose instance was closed by a reload or shutdown does nothing, for every caller (Q20).
- Config save: memory, revision and reload follow a successful file write; backups are never overwritten. The write itself is in place as before (Q21).
- Schedules are edited in the Scene Studio (with a Location dialog and a live preview from `GET /api/schedule/preview`) and shown read-only in the TUI. The next scheduled change is shown in the TUI, diagnostics UI, control UI, both JSON APIs (`schedule_next_in_ms`, `schedule_next_local`, `schedule_next_state`, `schedule_status`), both agent tools and the Presto scene sheet (D1).

## Acceptance and verification results
Evidence is `go test -race ./...` on the branch head unless stated. JavaScript behaviour is tested by Go tests that run the real `scenes.js`, `control.js`, `app.js` and `schema.js` under node with a stub DOM; they are skipped where node is missing.

| AC ID | Result | Evidence | Limitations |
| --- | --- | --- | --- |
| AC1 | Passed | `TestScheduleAC1_*`, `TestConfigEditAC1_InvalidScheduleRejected`, grammar tables in `app` | |
| AC2 | Passed | `TestScheduleAC2_InvalidReloadKeepsInstanceAndScheduler` | |
| AC3 | Passed | `TestConfigSaveAC3_*`, `TestConfigRevisionAC3_*`, `TestConfigScheduleAC3_*`, `TestConfigSave_ConcurrentWithTickerStart` | Golden file generated from `main` at `ea1a1ad` |
| AC4 | Passed | resolver tests (`TestClockRule*`, `TestNextOccurrence*`, `TestYearEndLeapYear`) | |
| AC5 | Passed | `sun` package tests: 11 reference vectors (largest error 26 s), Tromsø, grazing days | |
| AC6 | Passed | `TestDSTClock*`, `TestCivilDateFallsBackAcrossMidnight` | |
| AC7 | Passed | `TestSchedulerAC7a_*` … `AC7r_*`, `TestSchedulerReloadStoppedBeforeStart`, `TestScheduleWiring_ChainedReloadDoesNotReplay` | Suspend on a real controller not tested |
| AC8 | Passed | `TestSceneAC8_*`, `TestSchedulerAC8_*` | |
| AC9 | Passed | `TestSchedulerAC9a_*` … `AC9d_*`, `TestScheduleAC9c_Provider*` | |
| AC10 | Passed | `TestSchedulerAC10_*` | |
| AC11 | Passed | `TestSchedulerAC11_ImplausibleClock`, `TestScheduleAC11_StateWaitingForClock`, `TestSchedulerPlausibleFromIsAbsolute` | |
| AC12 | Passed | `TestSchedulerAC12_*`, `TestScheduleAC12_*` (state, APIs, preview handler), `TestDashboardSceneScheduleDaemonRewind` | |
| AC13 | Passed in part | TUI, server, agent tests; `TestSceneStudioAC13_ScheduleEditing` and the other `TestSceneStudio*` tests run the real editor script under node | Scene Studio NOT checked in a browser: layout, CSS and native input behaviour are unverified |
| AC14 | Passed | `TestScheduleAC14_*`; both binaries were also run by hand in a pseudo-terminal by the coding agent (standalone: forecast and "not running in this program"; daemon: a scheduled entry fired and was logged) | |
| AC15 | Passed in part | `go build`, `go vet`, `go test -race ./...`; Presto CPython tests (model 31, settings 6, mock 8) | MicroPython check not run: no `micropython` binary on the development machine |
| AC16 | Not run | | Sunset and clock entries over a day on the user's controller, and no replay after a restart: user |
| AC17 | Passed | `TestSchedulerAC17_LogLinesLevelsAndFields`, `TestSchedulerStopWaitsForDecidedOutcome`, `TestSchedulerDoneAfterCancellationDropsWritten` | |
| AC18 | Passed in part | Presto model tests incl. the wake gate; simulator screenshots looked at by the orchestrating agent (line legible) | Real panel: user |

Reviews during implementation: a Claude review of the sun, grammar and resolver code; Codex reviews of the core (15 findings, 2 blocking), of the whole branch (13 findings, 2 blocking) and a confirmation review (8 findings, 1 blocking). All were fixed; the last fix batch (10 commits) has not been through another external review. The Codex reports are kept outside the repository history.

## Deviations and decision references
None of these changes approved behaviour (D1–D5); they are implementation choices, clarifications and discoveries.
- "Clock before 2026" is the fixed instant 2026-01-01T00:00:00Z, not local time (the plan left this open).
- `Scene.ActivateScheduled` takes `admit` and `selected` callbacks instead of a `due` parameter; the hand-over of the scheduler's clock state happens when the next scheduler is constructed, not when it starts (review: a scheduler stopped before it started must not lose the mark).
- The `HH:MM` resolver has its own zone walk instead of using `civilDay`; results were compared against a minute-by-minute scan in 24 zones.
- The "no sun event on this date" log line is once per date for the most recent 400 logged dates of a run.
- The schedule status is empty when a configuration has no schedules, in the standalone TUI as well.
- Additions beyond the plan's tables: `now` in the preview response; at most two forecasts computed at once (a third waits up to 2 s, then 503); `app.DeviceState.SceneSchedules` so the agent tools can list entries; an unnamed state is labelled `State <n>` (1-based) everywhere, which changed some existing Scene Studio, control UI and Presto texts for unnamed states.
- The Scene Studio sends back unchanged any part of an entry the user did not touch, and requires an explicit replacement for a part it cannot fully read.
- Known limit (plan-conformant): a sun event that drifts across local midnight is assigned to the date it falls on, so at far-northern latitudes one evening a year gets no trigger and a weekday filter picks the morning date. Not the case in Poland (checked for Warsaw and Gdańsk, 2026). Documented in README.
- README suggests `After=`/`Wants=time-sync.target` for the service but the installer was not changed to set them.

## Remaining work and unverified behavior
- Visual check of the Scene Studio schedule editor and Location dialog, the diagnostics and control UI additions and the TUI (browser part of AC13): user, or an agent with a browser.
- MicroPython check of the Presto code and the real panel (AC18).
- On-site check (AC16): user.
- Atomic config save was taken out of scope at planning (Q21); it could be its own change.

## Code and delivery references
Branch `chg-002-scene-schedule`, head `a4a50d2`, stacked on `chg-001-device-auto-off` (`5e29172`), local only. Not merged, not deployed.

## Acceptance
Pending.
