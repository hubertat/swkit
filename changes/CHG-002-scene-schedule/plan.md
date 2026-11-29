# CHG-002 — Fire a scene state at a scheduled time
Status: Draft
Revision: r2
Approved: None
Related: None
Blocked on: None
Planner: Claude Fable 5.2 (claude-fable-5-2)

## Understanding and intended outcome

Source: conversation with the user on 2026-11-29 (no `input.md`). CHG-001
(device auto-off) was requested in the same message and is planned separately;
the two do not depend on each other. Both add a hardware-free config preflight
(see "Validation and preflight"); whichever is implemented first introduces it
and the other extends it. Supporting research by a second model is in
[research.md](research.md).

Explicit requirements:

- A scene can be set to switch to a specific state at a specific date/time.
- Date is optional: a specific day, or day(s) of the week.
- Time is mandatory: `HH:MM`, or sunrise/sunset with an optional before/after
  offset as the alternative (e.g. at sunset, 30 minutes before sunrise).
- The config notation is readable, like `sunrise+30m`.
- Research the best way to define sunrise/sunset: location from the config
  (an official city notation/list, or coordinates); custom code or a
  dependency (a dependency is acceptable if small and simple).
- Depends on the system clock; assumes the local timezone.
- Option to work only from the "zero" state: do not fire unless the scene is
  in state 0 at that time.

Planner's interpretation (not stated by the user):

- A scene can have several schedule entries (e.g. on at sunset, off at 23:00),
  each targeting one state.
- "Specific day" is a calendar date, either one-time (`2026-12-24`) or every
  year (`12-24`).
- "Current state is zero" refers to the scene's own state index, which is
  what swkit tracks. It is not a reading of the devices: lights switched on by
  hand leave the scene at 0, and after a restart every scene is at 0. The
  check is made at the moment the activation is carried out, which can be up
  to 5 min after the nominal time on a late wake (Q8).
- Schedules are edited in the Scene Studio (web) and by hand; other views show
  them read-only.

Intended outcome: scenes change state on their own at configured wall-clock or
sun-relative times, with no network dependency, and the UIs show what is
scheduled and when it is next attempted.

## Open topics and uncertainty

| ID | Topic | Recommendation or next action | Owner | Blocks | State / resolution |
| --- | --- | --- | --- | --- | --- |
| Q1 | Where the schedule lives in the config | On the scene **state** it fires: `States[i].Schedules: [...]`. No state reference to break on rename, reorder or delete. Alternative: a scene-level list with a `State` name per entry (one overview per scene, but a rename can orphan entries). | User | Config shape, all steps | Assumed: per state |
| Q2 | Several entries per scene/state | Yes, a list. | User | Config shape | Assumed |
| Q3 | Entry notation | Small object with a compact time string: `{"At": "sunset-30m", "Days": ["Mon","Fri"], "OnlyFromOff": true}`. Offsets use Go duration syntax like scene steps (`30m`, `1h30m`), whole minutes, at most 12 h. | User | Config shape | Assumed |
| Q4 | "Specific day" | `"Date": "2026-12-24"` fires once; `"Date": "12-24"` fires every year. `Date` and `Days` are mutually exclusive. `02-29` fires in leap years only. | User | Parser, AC3 | Assumed: both forms |
| Q5 | Sun computation: custom or dependency | Custom, about 150–200 lines, standard library only, NOAA/Meeus equations; within about a minute of NOAA tables. No existing small package handles "no sunrise today" cleanly (research §1). | Agent | Step 3 | Resolved by research.md §1 |
| Q6 | Location | Top-level `"Location": {"Latitude": 52.2297, "Longitude": 21.0122}`, required only when a sun-relative entry exists. No city list in this change: every offline list is either large or too coarse (a Warsaw default is up to 33 min wrong inside Poland, research §2). | User | Config shape, editor | Assumed: coordinates only |
| Q7 | Civil twilight keywords | Also accept `dawn` and `dusk` (sun 6° below the horizon; about 40–50 min outside sunrise/sunset in Poland). Same code path, useful for lights. | User | Parser | Assumed: include |
| Q8 | Missed and late fire times | **Per-occurrence grace of 5 min.** An occurrence is carried out if the scheduler gets to it within 5 min of its due time (slow wake, clock step, suspend); otherwise it is dropped, logged, and never replayed. Nothing due before a process start, a config reload, or the clock becoming plausible (Q11) is ever fired, however recent. Several late occurrences of one scene run in due order, each checked separately. | User | Scheduler, AC7 | Assumed (R1-F5) |
| Q9 | DST | A local time skipped by the spring change does not fire that day; a time repeated in autumn fires once, at the first occurrence. | User | Scheduler, AC6 | Assumed |
| Q10 | Days with no sunrise/sunset (polar day/night) or no dawn/dusk | The entry does not fire that day; logged. | Agent | Scheduler | Assumed |
| Q11 | Boot with a wrong clock (Raspberry Pi without RTC before NTP) | Nothing fires while the clock is before 2026-01-01; the UIs say the schedule is waiting for the clock. When it becomes plausible the scheduler starts fresh without replay. A wrong but plausible clock cannot be detected. | Agent | Scheduler | Assumed |
| Q12 | TUI | Read-only: the scene view lists each state's schedules and the next attempt, like `ToggleTimeoutSeconds` today. Editing in the TUI can be a follow-up. | User | Step 9 | Assumed: read-only |
| Q13 | Control web UI and Presto | Control UI scene tile shows the next scheduled change ("Evening 16:12"). Presto unchanged in this change. | User | Step 10 | Assumed |
| Q14 | `OnlyFromOff` on a state-0 entry | Allowed. State 0 can have real actions and re-activating it cancels pending delayed steps, and editors can move any state to index 0; a restriction would make such edits unsavable. | Agent | Validation | Resolved in r2 (R1-F7) |
| Q15 | A scheduled activation and the toggle timeout / delayed steps | It is an ordinary activation: it cancels the previous state's pending `after:` steps, restarts the toggle-timeout clock, and runs its own `after:` steps. | Agent | Nothing | Assumed |
| Q16 | Which binaries run schedules | Only the daemon (`cmd/app`). The standalone TUI (`cmd/tui`) shows schedules and says they are not running there; if it executed them next to a daemon, every entry would fire twice. | User | Step 7, AC14 | Assumed (R1-F12) |
| Q17 | Duplicating a scene or state in the Scene Studio | Schedules are not copied (a copy would be a second live trigger at the same time); the editor says so. Deleting a state or scene that has schedules asks for confirmation and names them. | User | Step 10 | Assumed (R1-F8) |
| Q18 | Two scheduled scenes that share a device, a driver, or nest one another | Same semantics as two manual activations today: no arbitration between scenes, last write wins, a nested scene call waits in the target's queue. | Agent | AC10 wording | Assumed (R1-F6) |
| Q19 | A device write that fails during a scheduled activation | Not retried and not surfaced beyond what the scene path returns today (several device types log and swallow driver errors). The scheduler reports "attempted", "skipped (reason)" and returned errors. | Agent | AC5 wording | Assumed (R1-F11) |

## Proposed solution and scope

### Config

```json
{
  "FakeDriver": {},
  "Location": { "Latitude": 52.2297, "Longitude": 21.0122 },
  "Lights": [ { "Name": "Porch lamp", "DigitalOutName": "mock_driver|d_out|1" } ],
  "Scenes": [
    {
      "Name": "Porch",
      "Devices": ["Porch lamp"],
      "States": [
        { "Name": "Off", "Actions": ["off:Porch lamp"],
          "Schedules": [ { "At": "23:30" }, { "At": "sunrise+15m" } ] },
        { "Name": "On", "Actions": ["on:Porch lamp"],
          "Schedules": [
            { "At": "sunset-30m", "OnlyFromOff": true },
            { "At": "06:00", "Days": ["Mon", "Tue", "Wed", "Thu", "Fri"] },
            { "At": "16:00", "Date": "12-24" }
          ] }
      ]
    }
  ]
}
```

(The driver block is whatever the installation uses; the exact mock driver
keys for the test fixture are taken from `drivers/mock_io_driver.go`.)

| Field | Required | Meaning |
| --- | --- | --- |
| `At` | yes | `HH:MM` (24 h, local time), or `sunrise` / `sunset` / `dawn` / `dusk`, optionally followed by `+` or `-` and a duration (`sunset-30m`, `sunrise+1h15m`). Case-insensitive, stored lower-case. |
| `Days` | no | Weekdays the entry applies to: `Mon` … `Sun`. Absent = every day. An empty list is an error. |
| `Date` | no | `YYYY-MM-DD` (once) or `MM-DD` (every year). Not together with `Days`. |
| `OnlyFromOff` | no | Carry out only if the scene is in state 0 when the activation runs. |

- All fields are optional additions; a config without them behaves as today.
  `Schedules` and `Location` are omitted from the file when empty.
- The **anchor date** of an occurrence is the local civil date the rule is
  evaluated for. `Days`/`Date` select anchor dates. For a sun entry the event
  is the one on the anchor date; the offset may move the fire time into the
  previous or next day.
- `Location` is `{Latitude, Longitude}` held as pointers internally so a
  missing value differs from a valid `0`. Both required together, latitude
  −90..90, longitude −180..180 (east positive).
- A one-time `Date` whose resolved fire instant is in the past is valid and
  never fires; editors mark it expired (expiry is computed from the fire
  instant, not the date field, so offsets across midnight are right).

### Validation and preflight (R1-F3)

Today `performReload` parses JSON, tears the running instance down and only
then runs `Setup`; a semantic error found in `Setup` leaves the controller
with no active config (`cmd/app/main.go:118-141`). So:

- Parsing and rules live in `app/scene_schedule.go`:
  `ParseScheduleAt`, `ValidateSchedules(scenes, location) []error`.
- A hardware-free `(*SwKit).Preflight() error` (shared with CHG-001) runs
  them on the raw config. It is called by `performReload` after parsing and
  **before stopping anything**, by `loadSwKit` before `Setup`, by `cmd/tui`,
  and at the top of `Setup` for direct callers. An invalid hand edit keeps the
  old instance and its scheduler running.
- `app.ValidateEditableConfig` calls the same `ValidateSchedules` with the
  editable config's `Location`.
- `NewScene` keeps its signature and does not validate schedules (it has no
  access to `Location`). `Setup` turns the validated entries into immutable
  runtime rules (below).
- Messages name scene, state and entry (`scene "Porch" state "On" schedule #1
  ("sunset-30m")`); a `Location` problem names the field
  (`Location.Latitude`) and does not need a schedule to refer to.

### Sun times: new package `sun` (R1-F4)

Standard library only. `sun.Crossings(dayStart, dayEnd, lat, lon, altitude)`
returns the first upward and first downward crossing of the given solar
altitude within `[dayStart, dayEnd)`, each with a presence flag. Sunrise and
sunset use −0.833°, dawn and dusk −6°. No elevation correction.

Method (research.md §1, all of it, not only the sign-change search):

1. NOAA worksheet equations evaluated at absolute instants, so 23/25-hour DST
   days and any longitude work.
2. Sample the altitude function on a 15-minute grid plus both interval ends.
3. **Extremum refinement**: between grid samples, locate the function's local
   extrema (sign change of its derivative, bisected) and add them as sample
   points, so a short above-threshold interval that falls between two grid
   points is found.
4. Bisect each sign change to one second. A crossing exactly at `dayStart`
   belongs to this day, one at `dayEnd` to the next. If a day has more than
   one crossing in a direction, the first is used.

Civil-day boundaries come from one helper, `civilDay(date, loc)`, used by both
the sun and the `HH:MM` resolver.

### Occurrences (resolver)

`occurrence(rule, anchorDate) (instant, ok)`:

- `HH:MM`: the instants in `loc` whose wall clock reads that time on that
  date. None (spring gap) → no occurrence. Two (autumn fold) → the earlier.
- Sun entry: `sun.Crossings` for the anchor date, plus the offset. Event
  absent → no occurrence.
- `Days`/`Date` filter the anchor date. A one-time date is resolved directly,
  for any year.

An occurrence's **identity** is (rule key, anchor date). The rule key is the
scene name, state name and the entry's canonical text, so an unchanged rule
keeps its identity across a reload and an edited rule is a new rule.

### Scheduler: `sceneScheduler` (new `scene_schedule.go`)

**Runtime data (R1-F10).** `Setup` builds, per `SwKit` generation, an
immutable slice of parsed rules (each holding its `*Scene` and state index)
and an immutable location. The scheduler, `Next` and the preview's "active
location" read only these, never the mutable config fields the config
provider edits.

**Lifecycle.** `SwKit.StartScheduler(ctx)` is launched by `startServices` in
`cmd/app/main.go` next to the sync ticker and stops on the same cancel; reload
and all three shutdown paths wait for the loop exactly as they wait for
`tickerDone`. The loop does no device I/O, so that wait is immediate. No
goroutine is started when there are no rules. `cmd/tui` does not start it
(Q16).

**Loop.** One goroutine, one timer. Sleep `min(time to next occurrence,
15 s)`, then re-read the wall clock (`time.Now().Round(0)`). A single long
timer is avoided because Go timers run on the monotonic clock: they do not
follow wall-clock steps and stop during suspend.

Each wake, with `cursor` = the previous evaluation instant:

1. If the clock is before 2026-01-01: do nothing, mark the scheduler
   "waiting for clock" (Q11). On the first plausible reading set
   `cursor = now` and continue next wake.
2. If `now < cursor` (backward step): set `cursor = now`. Nothing else; the
   handled set (below) prevents repeats.
3. Evaluate the window `(max(cursor, now − 5 min), now]`. Only anchor dates
   that can produce an instant in that window are examined (at most three),
   so the work is bounded however far the clock jumped. If `cursor` was older
   than the window, log one line with the skipped span; individual misses are
   not enumerated.
4. Every occurrence in the window that is not in the handled set is added to
   the handled set and handed to its scene's queue, in order of due instant;
   ties are ordered by state index, then entry index.
5. `cursor = now`. Publish each scene's next occurrence (see `Next`).

Start and reload set `cursor = now`, so nothing earlier is evaluated.

**Handled set (R1-F2).** Per rule key, the anchor dates already handed over
or dropped, kept for the life of the process (capped at the 400 most recent
dates per rule). An occurrence is *consumed* the moment it is handed over or
found too late, whatever happens afterwards (carried out, skipped by
`OnlyFromOff`, dropped as stale in the queue, failed). A consumed occurrence
is never attempted again; after a backward clock step, occurrences that were
never consumed fire normally when their time comes again. The set lives in a
small history object that `performReload` passes from the old `SwKit` to the
new one, so a clock rewind after a reload cannot repeat an unchanged rule.

**Per-scene queue and worker (R1-F1).** Each scheduled scene has one worker
goroutine and a queue capped at 16 occurrences (overflow drops the oldest,
logged). The worker takes occurrences in order and for each:

1. drops it if the scheduler is stopped, or if it is now more than 5 min past
   its due time (so a scene stuck behind a wedged driver does not later run a
   burst of stale actions);
2. calls `Scene.ActivateScheduled(stateIndex, onlyFromOff)`.

So at most one scheduled activation per scene is in progress, and pending
work is bounded. Workers are not joined on reload or shutdown.

`Scene.ActivateScheduled` uses the existing `activate(pick)` path with two
additions that apply to scheduled activations only:

- **At selection** (under `sc.mu`): if the scene is closed, return without
  side effects; if `onlyFromOff` and the current state is not 0, return
  "skipped" without side effects. The check and the selection are one critical
  section, so a concurrent toggle cannot slip between them.
- **After the ticket wait, before each immediate step**: if the scene has
  been closed meanwhile, stop; no further step of this activation starts. The
  ticket is still released, so queued activations are not wedged. A step that
  is already inside a driver call finishes (it cannot be interrupted); nested
  scene calls are steps and follow the same rule.

`SwKit.Close` closes scenes before drivers, as today, so once `Close` has run
no scheduled activation from the old instance starts a new step. Manual
activations keep their current behaviour.

**Reporting (R1-F11, Q19).** Each occurrence ends in exactly one log line:
attempted (with any error the scene path returned), skipped: not at state 0,
skipped: no sun event / DST gap, dropped: too late, dropped: superseded by
queue overflow, dropped: stopped. The selected state stays selected even if a
device write failed; there are no retries.

**Guarantee about independence (R1-F6, Q18).** The loop never waits for a
device, and a scene blocked in device I/O delays only its own queue. Scenes
that share a device, a driver lock or call one another interact exactly as
manual activations do today.

**`Next`.** After each evaluation the loop computes, per scene, the earliest
future occurrence over its rules and publishes it under the scheduler's own
mutex; the state provider reads that snapshot. Search: one-time dates are
resolved directly; yearly dates over the next 8 years (covers `02-29`);
everything else day by day up to 366 days. No result within the horizon is
reported as "none". The value is the next *attempt*: an `OnlyFromOff` entry
may still be skipped when its time comes.

Clock and timer are injectable (`now`, `afterFunc`), as in `Scene`.

### State, API and preview (R1-F9)

- `app.DeviceState` (scenes): `SceneNextScheduleAt time.Time` and
  `SceneNextScheduleIndex int`; zero time when there is none.
  `app.AppState.ScheduleStatus string`: empty, `"waiting for clock"`, or
  `"not running in this program"` (standalone TUI).
- Control API `/api/devices`, scenes only, omitted when there is no next
  attempt: `schedule_next_in_ms` (relative, at least 1),
  `schedule_next_local` (RFC 3339 with the controller's UTC offset) and
  `schedule_next_state` (state name). Clients print the `HH:MM` from
  `schedule_next_local` as text, so a browser in another timezone shows the
  controller's wall time; they add the weekday when it is more than 18 h
  away. Diagnostics `/api/state`: the same three fields plus
  `schedule_status`.
- `GET /api/schedule/preview` on the diagnostics server, read-only.
  Parameters: `at` (required), `days` (comma-separated weekday codes) or
  `date`, `lat` and `lon` (both or neither; a draft location from the
  editor). Without `lat`/`lon` the active runtime location is used. Response:
  `{"occurrences": ["2026-11-30T15:42:00+01:00", …], "zone": "CET",
  "note": "…"}` with zero to three future instants using the same search
  horizons as `Next`, and a note when there are none (`expired`,
  `no occurrence in the next 366 days`). Invalid input returns 400 with the
  shared validator's message.

### Config plumbing (R1-F10)

- `SwKit.Location`, `SceneStateConfig.Schedules`;
  `app.SceneStateEditConfig.Schedules`, `app.EditableConfig.Location`.
  `Clone` and both provider directions deep-copy `Schedules`, their `Days`
  slices and the location pointers. The revision hash covers them. The save
  endpoint decodes with `DisallowUnknownFields`, so these types must exist
  before any editor sends the fields.
- `saveConfigLocked` today overwrites the in-memory config and then writes
  the file; if the write fails, memory is ahead of both the disk and the
  running instance. It is changed to restore the previous in-memory values
  when marshal or write fails, so the editable config, its revision and the
  preview's view stay consistent with what is active. This applies to every
  field, not only the new ones.

### UI

| Surface | Change |
| --- | --- |
| Scene Studio (`scenes.js`, `scenes.css`) | Per-state "Schedule" section: entries with their next attempt; add/edit dialog with time mode (clock / sunrise / sunset / dawn / dusk), before/after offset, every day / weekday chips / date, "Only when the scene is off", live preview from the endpoint. Location dialog (latitude, longitude), opened from the schedule editor; sun modes ask for it when missing. `Location` is part of the editor's dirty baseline, discard and save, so a location-only change can be saved. `serializeScene`/`sceneFromConfig` carry `Schedules`; untouched scenes still go back verbatim. Duplicate and delete follow Q17. |
| Web config editor (`schema.js`) | No schedule editing. Its working copy already preserves unknown scene and state fields; `Location` is added to the working copy and the payload. |
| TUI (`config_editor_scene.go`, `tui.go`) | Read-only schedule lines per state, next attempt, and the schedule status line (Q12, Q16); saves keep the fields. |
| Diagnostics UI (`app.js`) | Next scheduled change on scene rows; status banner when waiting for the clock. |
| Control UI (`control.js`) | Next scheduled change on the scene tile/row (Q13). |
| Agent tools | Both serializers (`agent/tools_info.go`, `agent/tools_device.go`) include the next attempt for scenes. |

### Rollout and rollback (R1-F12)

- Upgrade: no behaviour change until a schedule is configured.
- Only the daemon runs schedules. The standalone TUI built from the same
  version displays them and states that they are not running there.
- An older binary (daemon or standalone TUI) loads a config with schedules,
  ignores them, and removes `Schedules` and `Location` from the file on any
  editor save. Upgrade both binaries together; after a rollback restore the
  timestamped backup the provider writes next to the config on every save.
  README documents this, plus the Raspberry Pi clock notes (RTC,
  `time-sync.target`).

### Exclusions

- No city list or geocoding; no location from the timezone (Q6).
- No cron-style expressions, no "every N minutes", no random offsets, no
  holiday calendars.
- No persistence of the handled set across process restarts; no replay of
  missed events (Q8).
- No per-entry timezone; the process's local zone is used. A timezone change
  on the host takes effect after a restart (Go caches `time.Local`).
- No scheduling of plain devices: a schedule belongs to a scene state. A
  one-device scene covers that case.
- No change to how device write errors are reported (Q19), and no change to
  manual activation behaviour after `Close`.
- No HomeKit exposure. No TUI editing (Q12). No Presto change (Q13).

### Alternatives considered

- **Dependency for sun times** (`nathan-osman/go-sunrise`, MIT, no deps, about
  250 lines): acceptable accuracy (up to 2 min), but it returns zero times for
  both events when either is missing and has had no release since 2022. The
  others are larger, archived, LGPL, or mishandle missing events. Custom code
  is about the size of the adapter and tests a dependency would need.
- **Single string per entry** (`"sunset-30m Mon..Fri"`): compact, but weekday
  and date selection map poorly to form controls.
- **Fully structured time** (`{"Event":"sunset","OffsetMinutes":-30}`): easy
  for forms, verbose by hand and not the readable notation asked for.
- **One `time.AfterFunc` per occurrence**: wrong after NTP steps and suspend.
- **Only the latest of several late occurrences fires (r1)**: replaced after
  R1-F2 by "run in due order": with an `OnlyFromOff` entry the latest-only
  rule gave a different end state than on-time execution.
- **Remember only the last fired occurrence (r1)**: replaced by the handled
  set; it could not deduplicate a rewind across several dates.
- **Scene-level schedule list**: see Q1.

## Implementation steps and dependencies

Each step compiles and passes tests on its own, in this order.

1. **Types and plumbing**: config and editable types, `Clone`, provider
   mapping, revision, failed-save restore. Round-trip and failed-write tests.
2. **Grammar, validation, preflight**: `app/scene_schedule.go`,
   `ValidateSchedules`, hook into `ValidateEditableConfig`;
   `(*SwKit).Preflight` and its call sites. Table tests; reload test.
3. **`sun` package** with regression vectors.
4. **Resolver**: `civilDay`, occurrences, identities. Needs 3.
5. **Scene**: `ActivateScheduled`. Tests next to `scene_toggle_test.go`.
6. **Scheduler**: loop, window, handled set and its hand-over on reload,
   queues and workers, `Next`. Needs 4 and 5.
7. **Wiring**: `Setup`, `StartScheduler`, `startServices`/`performReload`,
   shutdown paths; standalone TUI status.
8. **State and APIs**: `DeviceState`/`AppState` fields, control and state
   JSON, preview endpoint.
9. **TUI** read-only display.
10. **Web**: Scene Studio schedule editor and Location dialog; diagnostics and
    control UI; `schema.js` location mapping.
11. **Agent tools** and **docs** (CLAUDE.md Scenes section and config example,
    README).

Dependencies: none outside the repository; no new Go modules.

## Acceptance and verification

Verifier is the implementing agent unless stated; AC16 needs the user. Go
tests run with `-race`.

- AC1: The example config above (with the mock driver) passes `Preflight` and
  `Setup`. Each malformed case fails `Preflight` and editor validation with a
  message naming scene, state and entry or the `Location` field: bad `At`
  (`25:00`, `sunset+`), offset over 12 h or not whole minutes, unknown
  weekday, empty `Days`, `Days` with `Date`, bad `Date`, sun entry without
  `Location`, one coordinate missing, coordinate out of range. `Latitude: 0,
  Longitude: 0` is valid. `OnlyFromOff` on state 0 is valid. — unit tests.
- AC2: `performReload` with a hand-edited invalid `At`, and with a sun entry
  but no `Location`, keeps the old instance and its scheduler running and
  logs the entry. — reload test with the mock driver.
- AC3: For a schedule-free input config, the file written by the new
  provider's save is byte-identical to the file written by the pre-change
  provider for the same input (golden file generated on `main` before the
  change). A failed write leaves the in-memory editable config and revision
  unchanged. — config provider tests.
- AC4: `HH:MM` occurrences fall on the right local dates for no filter,
  `Days`, one-time `Date`, yearly `Date` and `02-29`. — resolver tests.
- AC5: Sun: the NOAA/USNO vectors in research.md §1 within 60 s; Tromsø
  2026-06-21 and 2026-12-21 have no sunrise/sunset, and December has
  dawn/dusk; 67.393° N, 1.5° E on 2026-12-21 yields both crossings (about
  11:48 and 11:56 UTC), which a grid-only search misses; `sunset-30m` and
  `sunrise+1h15m` resolve to the computed instants; offsets crossing midnight
  in both directions keep the anchor date's filter. — `sun` and resolver
  tests.
- AC6: Europe/Warsaw: `02:30` has no occurrence on 2026-03-29; on 2026-10-25
  it has exactly one, at 00:30 UTC. — resolver test.
- AC7: Scheduler, fake clock:
  (a) on time: the occurrence is attempted once;
  (b) samples at 07:50 then 08:02 attempt an 08:00 occurrence; samples at
  07:50 then 08:05:01 drop it; exactly 5 min late is attempted;
  (c) process start, reload, and the transition from an implausible clock
  attempt nothing due earlier;
  (d) a jump of a year evaluates only the 5-minute window and logs one line;
  (e) a backward step across three already-handled dates repeats none of
  them, and an occurrence not yet handled fires when reached;
  (f) the same after an unchanged reload (history handed over); an edited
  rule is treated as new;
  (g) two occurrences of one scene with the same due instant run in config
  order; an earlier unconditional entry and a later `OnlyFromOff` entry both
  late run in due order, each with its own check.
  — scheduler tests.
- AC8: `ActivateScheduled`: at the due instant the state is selected, its
  immediate steps run, delayed steps are scheduled and the previous state's
  pending steps are cancelled; a returned step error is logged and the state
  stays selected; no retry. `OnlyFromOff` is skipped without side effects
  when the scene is not at 0, including when a manual toggle lands between
  the due time and a late activation; racing toggles never produce a
  scheduled activation on top of a non-zero state; re-activating an
  action-bearing state 0 works. — scene tests.
- AC9: Teardown: with a scene's device blocked, an occurrence queued and
  another due, cancelling the scheduler and closing the `SwKit` returns
  without waiting for the blocked call; after it is released, the old
  instance starts no further step (including a nested scene step), and a
  scheduled activation that had not yet selected does nothing. The queue
  never exceeds its cap and stale items are dropped when the device
  recovers after more than 5 min. — scheduler/scene tests with a blocking
  fake.
- AC10: Two scheduled scenes on separate fake outputs: one blocked does not
  delay the other's attempt. Two scheduled scenes sharing an output behave as
  two manual activations (last write wins); the loop keeps dispatching. —
  scheduler tests.
- AC11: With the clock before 2026-01-01 nothing is attempted and the status
  reads "waiting for clock". — scheduler and state tests.
- AC12: `Next` and preview: a future one-time date beyond 366 days is
  reported; an expired one-time date gives zero results with `expired`; a
  `02-29` rule reports the next leap day; a rule at a polar location with no
  event in 366 days gives zero results with the note; an `OnlyFromOff` entry
  is still reported; preview with draft `lat`/`lon` uses them and without
  uses the active location; `lat` without `lon` is a 400; times carry the
  controller's offset. `/api/devices` and `/api/state` include the three
  fields for a scene with a next attempt and omit them otherwise. — handler
  tests.
- AC13: Editors: saves from the Scene Studio, the web config editor and the
  TUI keep `Schedules` and `Location`; the TUI scene view and both agent
  tools show schedules/next attempt. In the Scene Studio: add, edit and
  delete an entry; a location-only change enables Save and persists; a dirty
  scene round-trips its schedules; duplicating a state or scene does not copy
  schedules and says so; deleting a schedule-only state asks for
  confirmation. — server, TUI and agent tests; Scene Studio checked in a
  browser by the agent.
- AC14: The standalone TUI attempts no scheduled activation and shows
  "not running in this program"; the daemon does. — test on the wiring, and
  a manual run of both.
- AC15: `go test -race ./...` and `go vet ./...` pass.
- AC16: On the user's controller, a `sunset`-relative entry and an `HH:MM`
  entry fire at the expected local times over at least one day, and a restart
  does not replay them. — user, on site; cannot be verified by the agent.
