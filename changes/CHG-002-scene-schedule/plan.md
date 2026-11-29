# CHG-002 — Fire a scene state at a scheduled time
Status: Draft
Revision: r1
Approved: None
Related: None
Blocked on: None
Planner: Claude Fable 5.2 (claude-fable-5-2)

## Understanding and intended outcome

Source: conversation with the user on 2026-11-29 (no `input.md`). CHG-001
(device auto-off) was requested in the same message and is planned separately;
the two do not depend on each other. Supporting research by a second model is
in [research.md](research.md).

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
  hand leave the scene at 0, and after a restart every scene is at 0.
- Schedules are edited in the Scene Studio (web) and by hand; other views show
  them read-only.

Intended outcome: scenes change state on their own at configured wall-clock or
sun-relative times, with no network dependency, and the UIs show what is
scheduled and when it fires next.

## Open topics and uncertainty

| ID | Topic | Recommendation or next action | Owner | Blocks | State / resolution |
| --- | --- | --- | --- | --- | --- |
| Q1 | Where the schedule lives in the config | On the scene **state** it fires: `States[i].Schedules: [...]`. No state reference to break on rename, reorder or delete. Alternative: a scene-level list with a `State` name per entry (one overview per scene, but a rename can orphan entries). | User | Config shape, all steps | Assumed: per state |
| Q2 | Several entries per scene/state | Yes, a list. | User | Config shape | Assumed |
| Q3 | Entry notation | Small object with a compact time string: `{"At": "sunset-30m", "Days": ["Mon","Fri"], "OnlyFromOff": true}`. Offsets use Go duration syntax like scene steps (`30m`, `1h30m`), whole minutes, at most 12 h. | User | Config shape | Assumed |
| Q4 | "Specific day" | `"Date": "2026-12-24"` fires once; `"Date": "12-24"` fires every year. `Date` and `Days` are mutually exclusive. `02-29` fires in leap years only. | User | Parser, AC3 | Assumed: both forms |
| Q5 | Sun computation: custom or dependency | Custom, about 150 lines, standard library only, NOAA/Meeus equations; within about a minute of NOAA tables. No existing small package handles "no sunrise today" cleanly (see research §1). | Agent | Step 2 | Resolved by research.md §1 |
| Q6 | Location | Top-level `"Location": {"Latitude": 52.2297, "Longitude": 21.0122}`, required only when a sun-relative entry exists. No city list in this change: every offline list is either large or too coarse (a Warsaw default is up to 33 min wrong inside Poland, research §2). | User | Config shape, editor | Assumed: coordinates only |
| Q7 | Civil twilight keywords | Also accept `dawn` and `dusk` (sun 6° below the horizon; about 40–50 min outside sunrise/sunset in Poland). Same code path, useful for lights. | User | Parser | Assumed: include |
| Q8 | Missed fire times | Never replay after a restart, a config reload or a long gap. While running, fire up to 5 min late (clock step, suspend, slow wake); older misses are dropped and logged. If several entries of one scene fall due together, only the latest fires. | User | Scheduler, AC7 | Assumed |
| Q9 | DST | A local time skipped by the spring change does not fire that day; a time repeated in autumn fires once, at the first occurrence. | User | Scheduler, AC6 | Assumed |
| Q10 | Days with no sunrise/sunset (polar day/night) or no dawn/dusk | The entry does not fire that day; logged. | Agent | Scheduler | Assumed |
| Q11 | Boot with a wrong clock (Raspberry Pi without RTC before NTP) | Nothing fires while the clock is before 2026-01-01; when it becomes plausible the scheduler starts fresh without replay. A wrong but plausible clock cannot be detected. | Agent | Scheduler | Assumed |
| Q12 | TUI | Read-only: the scene view lists each state's schedules and the next fire time, like `ToggleTimeoutSeconds` today. Editing in the TUI can be a follow-up. | User | Step 8 | Assumed: read-only |
| Q13 | Control web UI and Presto | Control UI scene tile shows the next scheduled change ("Evening at 16:12"). Presto unchanged in this change. | User | Step 9 | Assumed |
| Q14 | `OnlyFromOff` on a state-0 entry | Rejected by validation (it would only ever fire when nothing changes). | Agent | Validation | Assumed |
| Q15 | A scheduled activation and the toggle timeout / delayed steps | It is an ordinary activation: it cancels the previous state's pending `after:` steps, restarts the toggle-timeout clock, and runs its own `after:` steps. | Agent | Nothing | Assumed |

## Proposed solution and scope

### Config

```json
{
  "Location": { "Latitude": 52.2297, "Longitude": 21.0122 },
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

Entry fields:

| Field | Required | Meaning |
| --- | --- | --- |
| `At` | yes | `HH:MM` (24 h, local time), or `sunrise` / `sunset` / `dawn` / `dusk`, optionally followed by `+` or `-` and a duration (`sunset-30m`, `sunrise+1h15m`). Case-insensitive, stored lower-case. |
| `Days` | no | Weekdays the entry applies to: `Mon` … `Sun`. Absent = every day. An empty list is an error. |
| `Date` | no | `YYYY-MM-DD` (once) or `MM-DD` (every year). Not together with `Days`. |
| `OnlyFromOff` | no | Fire only if the scene is in state 0 at that moment. |

Rules:

- All fields are optional additions; a config without them behaves as today.
  `Schedules` and `Location` are omitted from the file when empty.
- For a sun-relative entry, `Days`/`Date` select the day of the sun event; the
  offset may move the actual fire time across midnight.
- `Location`: both values required together, latitude −90..90, longitude
  −180..180 (east positive). A sun-relative entry without `Location` is a
  config error naming the scene and state.
- A one-time `Date` in the past is valid and simply never fires (the editor
  marks it as expired).
- Parsing and validation live in `app` (`app/scene_schedule.go`) and are used
  by both `swkit.NewScene` and `app.ValidateEditableConfig`, as
  `ValidateSceneConfig` is today, so the runtime and the editors cannot
  disagree.
- `app.SceneStateEditConfig` gains `Schedules`, `app.EditableConfig` gains
  `Location`; `Clone`, the config provider (both directions) and the revision
  hash cover them. The save endpoint decodes with `DisallowUnknownFields`, so
  the editable types must carry the fields before any editor can send them.

### Sun times: new package `sun`

Standard library only. `sun.Crossings(day, lat, lon, altitude)` returns, for a
local civil date, the instants the sun's centre crosses the given altitude
upward and downward, each with a presence flag. Sunrise/sunset use −0.833°,
dawn/dusk −6°. Method per research.md §1: NOAA worksheet equations evaluated
at absolute instants across the local day (so 23/25-hour DST days and any
longitude work), sign change found on a 15-minute grid and refined by
bisection to one second. No elevation correction.

### Scheduler: `sceneScheduler` (new `scene_schedule.go`)

Owned by `SwKit`. Built in `Setup` from the scenes' parsed entries; run by a
new `SwKit.StartScheduler(ctx)` that `startServices` in `cmd/app/main.go`
launches next to the sync ticker and that stops on the same cancel (reload
waits for it like `tickerDone`). No goroutine is started when no entry exists.

- One loop, one timer. Sleep `min(time to next occurrence, 15 s)`, then re-read
  the wall clock (`time.Now().Round(0)`). A long single timer is avoided
  because Go timers run on the monotonic clock: they do not follow wall-clock
  steps and stop during suspend.
- A cursor holds the last instant evaluated. Each wake fires the occurrences
  in `(cursor, now]` that are no older than 5 min (Q8), then sets
  `cursor = now`. Start, reload and "clock became plausible" (Q11) set
  `cursor = now` without firing. A backward clock step rebases the cursor;
  each entry remembers its last fired occurrence so it is not fired twice.
- Occurrences for an entry are computed per local date: `HH:MM` through a
  resolver that returns no instant for a DST gap and the earlier instant for a
  fold (Q9); sun entries through `sun.Crossings` plus the offset (Q10). Sun
  results are cached per date.
- Firing never blocks the loop: each due scene is activated on its own
  goroutine through a new `Scene.ActivateScheduled(stateIndex, onlyFromOff)`.
  It goes through the existing `activate(pick)` path, so the "is the scene at
  0" check and the state selection are one critical section under `sc.mu`,
  and ordering against concurrent toggles follows the existing ticket rules.
  A skipped `OnlyFromOff` has no side effects. No retries: a state may contain
  toggles or relative brightness steps.
- Every fire, skip (not at 0, no sun event, DST gap, too late) and error is
  logged with scene, state and entry.
- `Next(scene)` reports the next occurrence (instant, state index) for the
  state provider, looking ahead up to 366 days.
- Clock and timer are injectable (`now`, `afterFunc`), as in `Scene`.

### State, API and preview

- `app.DeviceState` (scenes): `SceneNextScheduleAt time.Time` and
  `SceneNextScheduleIndex int`; zero time when nothing is scheduled.
- Control API `/api/devices`: `schedule_next_in_ms` and `schedule_next_state`
  (state name), omitted when unset; relative time for the same reason as
  `last_event_age_ms`. Diagnostics `/api/state`: the same.
- `GET /api/schedule/preview?at=…&days=…&date=…[&lat=…&lon=…]` on the
  diagnostics server: validates an entry with the shared parser and returns
  its next three occurrences in local time, or the error. Read-only. It lets
  the Scene Studio show "next: today 15:42" for `sunset-30m` without a second
  implementation of the sun maths in JavaScript.

### UI

| Surface | Change |
| --- | --- |
| Scene Studio (`scenes.js`, `scenes.css`) | Per-state "Schedule" section: list of entries with their next fire time; add/edit dialog with time mode (clock / sunrise / sunset / dawn / dusk), before/after offset, every day / weekday chips / date, "Only when the scene is off" (hidden for state 0), live preview. A Location dialog (latitude, longitude) opened from the schedule editor; sun modes ask for it when missing. `serializeScene`/`sceneFromConfig` carry `Schedules`; untouched scenes still go back verbatim. |
| Web config editor (`schema.js`) | No editing. Its working copy already preserves unknown scene fields (`Object.assign`); `Location` is added to the copy it sends back. A test guards that a save from this editor keeps `Schedules` and `Location`. |
| TUI (`config_editor_scene.go`, `tui.go`) | Read-only schedule lines per state and next fire time (Q12); saves keep the fields. |
| Diagnostics UI (`app.js`) | Next scheduled change on scene rows. |
| Control UI (`control.js`) | Next scheduled change on the scene tile/row (Q13). |
| Agent tools | `list_devices` / `get_device_state` include the next scheduled change for scenes. |

### Exclusions

- No city list or geocoding; no location from the timezone (Q6).
- No cron-style expressions, no "every N minutes", no random offsets, no
  holiday calendars.
- No persistence of "already fired" across restarts; no replay of missed
  events (Q8).
- No per-entry timezone; the process's local zone is used. A timezone change
  on the host takes effect after a restart (Go caches `time.Local`).
- No scheduling of plain devices: a schedule belongs to a scene state. A
  one-device scene covers that case.
- No HomeKit exposure. No TUI editing (Q12). No Presto change (Q13).

### Alternatives considered

- **Dependency for sun times** (`nathan-osman/go-sunrise`, MIT, no deps, about
  250 lines): acceptable accuracy (up to 2 min), but it returns zero times for
  both events when either is missing and has had no release since 2022. The
  others are larger, archived, LGPL, or mishandle missing events. Custom code
  is about the same size as the adapter and tests a dependency would need.
- **Single string per entry** (`"sunset-30m Mon..Fri"`): compact, but weekday
  and date selection map poorly to form controls, and a structured `Days`
  list round-trips without a second grammar.
- **Fully structured time** (`{"Event":"sunset","OffsetMinutes":-30}`): easy
  for forms, verbose by hand and not the readable notation asked for.
- **One `time.AfterFunc` per occurrence**: simplest, but wrong after NTP steps
  and suspend (see Scheduler).
- **Scene-level schedule list**: see Q1.

## Implementation steps and dependencies

Each step compiles and passes tests on its own.

1. **Grammar and validation** (`app/scene_schedule.go`): entry type, `At`
   parser and formatter, `Days`/`Date` parsing, `ValidateSceneSchedules`,
   location validation; hooked into `ValidateSceneConfig` /
   `ValidateEditableConfig`. Table tests including malformed inputs.
2. **`sun` package** with the regression vectors from research.md §1 (NOAA and
   USNO rows, ±60 s) and the Tromsø no-event cases.
3. **Occurrence resolver**: local-date iteration, DST gap/fold handling, sun
   entries with offsets, `Days`/`Date` filters. Tests in `Europe/Warsaw` for
   2026-03-29 and 2026-10-25, midnight-crossing offsets, leap day.
4. **Config plumbing**: `SwKit.Location`, `SceneStateConfig.Schedules`,
   editable types, `Clone`, provider mapping, revision. Round-trip tests.
5. **Scene**: `ActivateScheduled` with the atomic from-off check; tests
   alongside `scene_toggle_test.go` (concurrent toggle vs scheduled fire).
6. **Scheduler**: loop, cursor, grace, clock guard, dedupe, `Next`; wiring in
   `Setup`, `StartScheduler`, `Close`, `startServices`/`performReload`.
   Fake-clock tests for every case in AC5–AC9.
7. **State and APIs**: `DeviceState` fields, control and state JSON, preview
   endpoint. Handler tests.
8. **TUI** read-only display; test that a TUI save keeps schedules.
9. **Web**: Scene Studio schedule editor and Location dialog; diagnostics and
   control UI next-change display; `schema.js` round-trip.
10. **Agent tools** and **docs**: CLAUDE.md (Scenes section, config example),
    README, a note on Raspberry Pi clock/RTC and `time-sync.target`.

Dependencies: none outside the repository; no new Go modules. Steps 1–3 are
independent of each other; 6 needs 3–5; 7–10 need 6.

## Acceptance and verification

Verifier is the implementing agent unless stated; AC14 needs the user.

- AC1: The example config above loads. Each malformed case fails `Setup` and
  editor validation with a message naming scene, state and entry: bad `At`,
  offset over 12 h or not whole minutes, unknown weekday, empty `Days`,
  `Days` with `Date`, bad `Date`, sun entry without `Location`, incomplete or
  out-of-range `Location`, `OnlyFromOff` on state 0. — unit tests.
- AC2: A config without `Schedules`/`Location` loads and saves byte-identical
  to today. — config provider test.
- AC3: `HH:MM` fires on the right local dates for no filter, `Days`,
  one-time `Date` and yearly `Date`. — resolver tests.
- AC4: Sun times match the reference vectors within 60 s; `sunset-30m` and
  `sunrise+1h15m` fire at the computed instants; a day without the event does
  not fire. — `sun` and resolver tests.
- AC5: At the scheduled instant the scene's state changes and its immediate
  steps are applied; delayed steps are scheduled; pending steps of the
  previous state are cancelled. — scheduler test on a fake clock with the
  mock driver.
- AC6: Europe/Warsaw: 02:30 on 2026-03-29 does not fire; 02:30 on 2026-10-25
  fires once. — resolver test.
- AC7: Process start, config reload and a jump of more than 5 min fire
  nothing from the past; a wake up to 5 min late fires once; a backward step
  does not fire an occurrence twice; two due entries of one scene fire only
  the latest. — scheduler tests.
- AC8: `OnlyFromOff` fires when the scene is at 0 and is skipped, with no
  side effects and a log line, when it is not; racing a toggle never yields a
  scheduled activation on top of a non-zero state. — scene tests with `-race`.
- AC9: With the clock before 2026-01-01 nothing fires; after it becomes
  plausible, past occurrences are not replayed. — scheduler test.
- AC10: A wedged driver in one scene does not delay another scene's scheduled
  fire. — scheduler test with a blocking mock output.
- AC11: Saves from the Scene Studio, the web config editor and the TUI keep
  `Schedules` and `Location`; the Scene Studio can add, edit and delete
  entries and set the location, and shows a preview from the preview
  endpoint. — server/TUI tests; browser check by the agent.
- AC12: `/api/devices` and `/api/state` report the next scheduled change for
  a scene and omit it when none; the preview endpoint returns three
  occurrences or a validation error. — handler tests.
- AC13: `go test -race ./...` and `go vet ./...` pass.
- AC14: On the user's controller, a `sunset`-relative entry and an `HH:MM`
  entry fire at the expected local times over at least one day, and survive a
  restart without replay. — user, on site; cannot be verified by the agent.
