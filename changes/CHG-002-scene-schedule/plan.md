# CHG-002 — Fire a scene state at a scheduled time
Status: Ready for acceptance
Revision: r15
Approved: r15 @ 57b3b88 (D5)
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
| Q1 | Where the schedule lives in the config | On the scene **state** it fires: `States[i].Schedules: [...]`. No state reference to break on rename, reorder or delete. Alternative: a scene-level list with a `State` name per entry (one overview per scene, but a rename can orphan entries). | User | Config shape, all steps | Resolved (D3): default accepted |
| Q2 | Several entries per scene/state | Yes, a list. | User | Config shape | Resolved (D3): default accepted |
| Q3 | Entry notation | Small object with a compact time string: `{"At": "sunset-30m", "Days": ["Mon","Fri"], "OnlyFromOff": true}`. Offsets use Go duration syntax like scene steps (`30m`, `1h30m`), whole minutes, at most 12 h. | User | Config shape | Resolved (D3): default accepted |
| Q4 | "Specific day" | `"Date": "2026-12-24"` fires once; `"Date": "12-24"` fires every year. `Date` and `Days` are mutually exclusive. `02-29` fires in leap years only. | User | Parser, AC3 | Resolved (D3): default accepted |
| Q5 | Sun computation: custom or dependency | Custom, about 150–200 lines, standard library only, NOAA/Meeus equations; within about a minute of NOAA tables. No existing small package handles "no sunrise today" cleanly (research §1). | Agent | Step 3 | Resolved by research.md §1 |
| Q6 | Location | Top-level `"Location": {"Latitude": 52.2297, "Longitude": 21.0122}`, required only when a sun-relative entry exists. No city list in this change: every offline list is either large or too coarse (a Warsaw default is up to 33 min wrong inside Poland, research §2). | User | Config shape, editor | Resolved (D3): default accepted |
| Q7 | Civil twilight keywords | Also accept `dawn` and `dusk` (sun 6° below the horizon; about 40–50 min outside sunrise/sunset in Poland). Same code path, useful for lights. | User | Parser | Resolved (D3): default accepted |
| Q8 | Missed and late fire times | **Per-occurrence grace of 5 min**, judged when the scene selects the state: an occurrence is carried out if that happens within 5 min of its due time (slow wake, clock step forward, suspend); otherwise it is dropped, logged, and never replayed. Nothing due before a process start, a config reload, or the clock becoming plausible (Q11) is ever fired, however recent. If the clock is set back, nothing fires until it passes the point already reached (unless it went back more than 25 h, which is treated as a corrected wrong clock). Several late occurrences of one scene run in due order, each checked separately. | User | Scheduler, AC7 | Resolved (D3): default accepted |
| Q9 | DST | A local time skipped by the spring change does not fire that day; a time repeated in autumn fires once, at the first occurrence. | User | Scheduler, AC6 | Resolved (D3): default accepted |
| Q10 | Days with no sunrise/sunset (polar day/night) or no dawn/dusk | The entry does not fire that day; logged. | Agent | Scheduler | Resolved (D3): default accepted |
| Q11 | Boot with a wrong clock (Raspberry Pi without RTC before NTP) | Nothing fires while the clock is before 2026-01-01; the UIs say the schedule is waiting for the clock. When it becomes plausible the scheduler starts fresh without replay. A wrong but plausible clock cannot be detected. | Agent | Scheduler | Resolved (D3): default accepted |
| Q12 | TUI | Read-only: the scene view lists each state's schedules and the next attempt, like `ToggleTimeoutSeconds` today. Editing in the TUI can be a follow-up. | User | Step 9 | Resolved (D3): default accepted |
| Q13 | Control web UI and Presto | Control UI scene tile shows the next scheduled change ("Evening 16:12"). The Presto panel shows the same on the scene detail screen (r13, D1). | User | Steps 10, 12 | Resolved: D1 |
| Q14 | `OnlyFromOff` on a state-0 entry | Allowed. State 0 can have real actions and re-activating it cancels pending delayed steps, and editors can move any state to index 0; a restriction would make such edits unsavable. | Agent | Validation | Resolved in r2 (R1-F7) |
| Q15 | A scheduled activation and the toggle timeout / delayed steps | It is an ordinary activation: it cancels the previous state's pending `after:` steps, restarts the toggle-timeout clock, and runs its own `after:` steps. | Agent | Nothing | Resolved: D2 (default confirmed; every attempt and its outcome is logged) |
| Q16 | Which binaries run schedules | Only the daemon (`cmd/app`). The standalone TUI (`cmd/tui`) shows schedules and says they are not running there; if it executed them next to a daemon, every entry would fire twice. | User | Step 7, AC14 | Resolved (D3): default accepted |
| Q17 | Duplicating a scene or state in the Scene Studio | Schedules are not copied (a copy would be a second live trigger at the same time); the editor says so. Deleting a state or scene that has schedules asks for confirmation and names them. | User | Step 10 | Resolved (D3): default accepted |
| Q18 | Two scheduled scenes that share a device, a driver, or nest one another | Same semantics as two manual activations today: no arbitration between scenes, last write wins, a nested scene call waits in the target's queue. | Agent | AC10 wording | Resolved (D3): default accepted |
| Q19 | A device write that fails during a scheduled activation | Not retried and not surfaced beyond what the scene path returns today (several device types log and swallow driver errors). The scheduler reports "attempted", "skipped (reason)" and returned errors. | Agent | AC5 wording | Resolved (D3): default accepted |
| Q20 | Activating a scene after its `SwKit` was closed (reload/shutdown) | It does nothing, for every caller, instead of today's "immediate steps still apply". Needed so nested scene steps of a scheduled activation stop at teardown; one existing test is updated. | Agent | `Scene.activate`, AC9 | Resolved (D3): default accepted |
| Q21 | Making the config save atomic (temp file + rename) | **Not in this change** (r10). Replacing the file changes who can access it unless owner, group, mode, ACLs, inherited default ACLs and hard links are all handled, and three review rounds kept finding cases. The save stays the in-place write it is today; only the order changes: memory, revision and reload follow a successful write. Kept limit, as today: a write that fails part-way can leave a damaged config file (the timestamped backup written just before holds the previous content, and backups are no longer overwritten by a retry in the same second), and a reload arriving during a write can read a partial file, fail to parse it and keep the running instance. An atomic save can be its own change. | User | Step 1, AC3 | Resolved (D3): default accepted |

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
- Two entries of one state with the same `At`, `Days` and `Date` are a config
  error (they would only repeat the same activation).
- A one-time `Date` whose resolved fire instant is in the past is valid
  config. "Expired" is a property of a forecast at the moment it is read:
  editors and the preview mark the entry expired, computed from the fire
  instant, not the date field, so offsets across midnight are right. The
  runtime has no notion of expiry (R10-F4): a one-time entry follows the
  same baseline, grace and rewind rules as any other, so one that is just
  past due is still attempted within its grace, and one whose instant lies
  ahead again after a large clock correction fires.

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

Pure functions over immutable rules, a location and a `*time.Location`; no
scheduler state. Used by the scheduler, by `Next`, by the preview endpoint and
by the standalone TUI.

`occurrence(rule, anchorDate) (instant, reason)`:

- `HH:MM`: the instants in `loc` whose wall clock reads that time on that
  date. None (spring gap) → no occurrence, reason `dst gap`. Two (autumn
  fold) → the earlier.
- Sun entry: `sun.Crossings` for the anchor date, plus the offset. Event
  absent → no occurrence, reason `no <event> on that date`.
- `Days`/`Date` filter the anchor date. A one-time date is resolved directly,
  for any year.

`nextOccurrence(rules, after)`: the earliest occurrence strictly after
`after`. Search horizons: one-time dates resolved directly; yearly dates over
the next 8 years (covers `02-29`); everything else day by day up to 366 days.

### Scheduler: `sceneScheduler` (new `scene_schedule.go`)

**Runtime data (R1-F10).** `Setup` builds, per `SwKit` generation, an
immutable slice of parsed rules (each holding its `*Scene` and state index)
and an immutable location. The scheduler, `Next` and the preview's "active
location" read only these, never the mutable config fields the config
provider edits.

**Lifecycle (R10-F1).** A scheduler is in one of three phases, kept under
its mutex: not started, running, stopped. `SwKit.StartScheduler(ctx)` is
launched by `startServices` in `cmd/app/main.go` next to the sync ticker; it
becomes running when its first `observeClock` has recorded either the
baseline or the waiting-for-clock state (R11-F2), so an implausible clock at
start, or a reload that inherits waiting, reads `"waiting for clock"`.
`SwKit.StopScheduler()` sets stopped synchronously and returns the clock
state for the handover (`mark`, waiting). `performReload` and the shutdown
paths call it as their first step, before cancelling services and waiting
for the ticker, so nothing is selected during that wait; cancelling the
context stops it too. Outside the running phase `admit` drops every
occurrence (reason: stopped) before it takes a clock sample, so a late
worker cannot change the clock state already handed over, and `Next`
reports no next attempt with the status `"not running"`. Reload
and the shutdown paths wait for the loop as they wait for `tickerDone`. The
loop does no device I/O, so that wait is immediate. No goroutine is started
when there are no rules. `cmd/tui` does not start it (Q16).

**Loop.** One goroutine, one timer. Sleep `min(time to next occurrence,
15 s)`, then re-read the wall clock (`time.Now().Round(0)`). A single long
timer is avoided because Go timers run on the monotonic clock: they do not
follow wall-clock steps and stop during suspend.

**High-water mark (R1-F2, R2-F2, R2-F3).** The scheduler keeps one instant,
`mark`: everything due at or before it has been dealt with (handed over, or
dropped as too late) and is never considered again. There is no per-rule
history, so rule identity, duplicate rules and edits play no part in
deduplication.

Each wake:

1. If the clock is before 2026-01-01: do nothing, publish no next attempt and
   the status "waiting for clock" (Q11). On the first plausible reading set
   `mark = now` and continue at the next wake.
2. If `now == mark`: nothing is due; no other effect. If `now < mark` (the
   clock went back): nothing is due. If `mark − now`
   is more than 25 h the earlier clock is taken to have been wrong: log at
   Warn and set `mark = now`. Otherwise log once and wait until the clock
   passes `mark` again; schedules that fall in the re-lived span do not fire
   a second time, and ones that had not fired in it do not fire either (Q8).
3. Otherwise evaluate occurrences with due time in `(mark, now]` and
   `>= now − 5 min` (the intersection; an occurrence exactly 5 min old is
   included). Only anchor dates that can produce such an instant are examined
   (at most three), so the work is bounded however far the clock jumped. If
   `mark` was older than `now − 5 min`, log one line with the skipped span.
4. Hand the occurrences found to their scenes' queues in order of due
   instant; ties by state index, then entry index.
5. `mark = now`. Publish each scene's next attempt.

**Clock samples and epoch (R3-F1, R5-F2, R6-F1, R7-F1).** Every clock
reading used for a scheduling decision, by the loop or by a worker at
selection, is taken *while holding the scheduler's mutex* and passed through
one function, `observeClock(now)`, there. Samples and `mark` updates are
therefore totally ordered. `observeClock` applies, in this order:

1. implausible sample (before 2026-01-01) → enter the waiting-for-clock
   state, increment `epoch`;
2. plausible sample while in the waiting state → leave it and set
   `mark = now` (the fresh baseline; nothing due before it is ever scanned);
3. sample below `mark` → a rewind: increment `epoch`, set the rewind status,
   and apply the 25 h rule of step 2 below;
4. otherwise nothing.

The loop's steps 1 and 2 below are this function seen from the loop; a worker
runs the same function, so whichever of them first sees an implausible clock
or a rewind records it for both. Every occurrence handed to a queue carries
the epoch it was found in, so one such observation invalidates all work not
yet selected, and work scanned later starts from the new baseline.

Process start sets `mark = now`. On reload `performReload` passes the old
scheduler's clock state to the new one: its `mark` and whether it was
waiting for the clock (R8-F1). The new scheduler's first act is
`observeClock(now)` on that inherited state, and then, unless that sample
was a rewind, `mark = now`. So an old scheduler that was waiting hands over
"waiting": a clock that has recovered gives the baseline `now` even if that
is below the old mark, and one that has not keeps the new scheduler waiting.
Otherwise the new scheduler continues from `max(now, old mark)`, with the
rewind rule if `now` is below it. So nothing due before a start, a reload
or a clock rewind is fired.

**Absent events (R2-F8).** When the loop first evaluates a new local date
(and at start), it resolves each rule whose date filter matches that day; a
rule with no occurrence that day (`dst gap`, `no sunset on that date`) is
logged once, at Info, with scene, state, entry and reason.

**Per-scene queue and worker (R1-F1, R2-F4).** Each scheduled scene has one
worker goroutine and a queue capped at 16 occurrences (overflow drops the
oldest, logged). The worker takes occurrences in order and calls
`Scene.ActivateScheduled(stateIndex, onlyFromOff, due, eligible)`. Workers are
not joined on reload or shutdown.

Whether an occurrence is still to be carried out is decided **once, at
selection**, inside the scene's selection critical section (`sc.mu`), by
the scheduler's `admit(occurrence)`: it locks the scheduler mutex (a leaf
below `sc.mu`) and, when it admits, keeps it locked until the scene has
committed the selection (current state, `changedAt`, generation, timers and
ticket), still inside `sc.mu`; the scene then releases it, before any FIFO
wait or driver call (R11-F1). `StopScheduler` takes the same mutex, so it
returns either before the admission, and the occurrence is then dropped, or
after the commit, and that activation then runs on like a manual one in
progress at a reload, until `Scene.Close` cancels it. `admit` takes its own clock sample there (the time the scene sampled
for `changedAt` is not used), runs `observeClock` on it, and admits the
occurrence only if the scheduler is running (checked first, before the
sample), the scheduler is not waiting for the clock, the
occurrence's epoch is the current one, and `0 <= now − due <= 5 min`. So suppression takes effect from the first clock
reading that shows the rewind, and stays in effect for every older
occurrence even if the clock has returned to `mark` before the loop wakes. The epoch check
is what drops an occurrence that was queued, or already taken by the worker
but not yet selected, when the loop saw the clock go back or become
implausible; the re-lived span stays silent even for work that was waiting
behind a blocked activation. An activation that had already selected is
unaffected. If not, the occurrence is dropped with no side
effects (reason logged: stopped, clock, too late, clock went back). In the
same critical section: scene closed → dropped; `onlyFromOff` and the current
state is not 0 → skipped. Otherwise the state is selected exactly as a manual
activation would select it.

After selection the activation is an ordinary one: the state is already
published as current, and its immediate steps are applied in ticket order
when the scene's FIFO reaches them. If manual or delayed work ahead of it is
blocked in a driver, those steps can therefore run more than 5 min after the
due time; the grace bounds *selection*, not completion. Abandoning after
selection would leave the published state out of step with the devices, so it
is not done. Later occurrences for the same scene wait in the queue and are
each judged at their own selection.

**Closed scenes do nothing (R2-F1, Q20).** `Scene.activate`, for every caller
(manual, button, nested scene step, scheduled), changes as follows:

- at selection, a closed scene returns an error (`ErrSceneClosed`) with no
  side effects;
- the control provider can reach a scene that a reload closed after it was
  looked up (R12-F2). `ToggleDevice` and `SetDevice` use the error-returning
  scene calls and, on `ErrSceneClosed`, return a control error with no state
  or `scene_index` acknowledgement. A selection followed by a step error is
  acknowledged as today;
- after the ticket wait and before each immediate step, a closed scene stops:
  no further step of that activation starts; the ticket is still released so
  the queue keeps moving;
- delayed batches already check this (`isCurrent`).

A step is *admitted* when that check passes; an admitted step's device or
nested call may run to completion (it cannot be interrupted), so at most one
more step per activation can start after `Close`. A nested scene belongs to
the same `SwKit` and is closed by the same `SwKit.Close`, so a child waiting
for its ticket when `Close` runs starts no step when its turn comes. This
replaces today's documented behaviour "a closed scene still applies immediate
steps" (`scene.go` `Close` comment, asserted in `scene_delay_test.go:118`);
scenes are closed only when their `SwKit` is being torn down, where applying
steps to drivers that are about to close has no use. That test is updated.

**What teardown still waits for (R2-F5).** Stopping the scheduler and closing
scenes never waits for device I/O. Reload and shutdown as a whole still wait
for the sync ticker and for driver `Close`, either of which can wait on a
blocked driver call (CLAUDE.md accepted issue 2). This change does not alter
that.

**Reporting (R1-F11, Q19; D2; R12-F1).** Every occurrence handed over is
logged, with scene, state, the entry (`At` and its day or date filter) and
the due time:

| Event | Level | Logged by |
| --- | --- | --- |
| selected: the scene has switched to the state | Info | the worker, at selection, before it waits for the FIFO or any device |
| the scene path then returned an error | Warn, a second line | the worker, if the call returns |
| skipped: scene not at state 0 (`OnlyFromOff`) | Info | the worker |
| dropped at admission (too late, clock, clock went back, stopped) | Warn | the worker |
| dropped from a queue (overflow) | Warn | the scheduler |
| not yet selected at stop: still queued, or taken by a worker that has not reached admission | Warn | the scheduler: `StopScheduler` logs each such item before it returns, without waiting for a worker |

So an attempt is on record even when the activation then blocks in a device
call and never returns, and work queued behind it is logged at stop. Each
drop is logged once (R13-F1): a worker takes an item from its queue under
the scheduler mutex and the scheduler records it as "in hand" until
admission. `StopScheduler`, under the same mutex, logs every queued and
every in-hand item as dropped and marks it reported; a worker that reaches
admission afterwards finds the scheduler stopped and its item already
reported, and logs nothing.

What the log cannot show: several device paths discard a failed driver write
without returning or logging it (for example `Light.SetValue` on a Wago
write error). Such a failure appears nowhere; changing that is outside this
change (Q19). The selected state stays selected even if a device write
failed; there are no retries.

**Guarantee about independence (R1-F6, Q18).** The loop never waits for a
device, and a scene blocked in device I/O delays only its own queue. Scenes
that share a device, a driver lock or call one another interact exactly as
manual activations do today.

**`Next` (R2-F6, R4-F2, R5-F1).** `Next(scene)` takes its clock sample itself, from the injected clock, after
locking the scheduler's mutex, so the sample can never be older than the
`mark` it is compared with (R12-F3). It is evaluated when the
state provider asks, under the scheduler's own mutex, in this order:

0. the scheduler is not running (not started yet, or stopped) → no next
   attempt, status `"not running"`;
1. the scheduler is in the waiting-for-clock state, the clock at read time
   is implausible, or it is behind `mark` → the status says so. While
   waiting or implausible there is no next attempt; the recorded waiting
   state wins even when the clock at read time is plausible again, until a
   scheduling sample has set the fresh mark (R8-F2). A read never changes
      scheduler state. While behind `mark` by no more than 25 h the next
   attempt is `nextOccurrence(rulesOfScene, mark)`. Behind it by more than
   25 h, the scheduler's next sample will reset the baseline (loop step 2),
   so until then there is no next attempt and the status is the rewind
   value, `"waiting: clock went back"` (R9-F2, R10-F3);
2. otherwise the earliest occurrence handed to the scene's queue and not yet
   selected or dropped, counting only those that would still pass `eligible`
   (current epoch, within grace), even if a blocked worker has not yet
   dropped and logged the others;
3. otherwise the earliest occurrence after `mark` that is not already more
   than 5 min past due at `now`. This includes an occurrence that is due but
   not yet handed over because the loop has not woken since (R6-F2).

So an occurrence waiting behind blocked work is shown as next only while it
can still be carried out. So after a clock rewind the published time is the first one that
will actually be attempted, and while waiting for the clock there is none.
It is the next *attempt*: an `OnlyFromOff` entry may still be skipped.

Clock and timer are injectable (`now`, `afterFunc`), as in `Scene`.

### State, API and preview (R1-F9, R2-F6, R2-F8)

Two kinds of time are shown, and labelled differently:

- **Next attempt** (runtime): what the daemon's scheduler will do next for a
  scene. Source: the `Next` snapshot.
- **Forecast** (per entry): when a given entry would next fall due, computed
  by `nextOccurrence` from the entry as displayed (saved or being edited). It
  ignores `mark`, the clock guard and `OnlyFromOff`.

Fields:

- `app.DeviceState` (scenes): `SceneNextScheduleAt time.Time` and
  `SceneNextScheduleIndex int`; zero time when there is none.
  `app.AppState.ScheduleStatus string`: empty, `"waiting for clock"`,
  `"waiting: clock went back"`, `"not running"` (a daemon scheduler before
  its start or after its stop, normally only for a moment around a reload),
  or `"not running in this program"`.
- `app.AppState.ScheduleForecastOnly bool`: true only in the standalone TUI,
  where the state provider fills the two scene fields with a forecast and
  sets the status to `"not running in this program"`. The TUI model (shared
  by the daemon's SSH TUI and the standalone binary) labels the time
  "forecast" only when this flag is set; in the daemon it always shows the
  runtime next attempt and renders the clock status separately (R3-F2).
- Control API `/api/devices`, scenes only, omitted when there is no next
  attempt: `schedule_next_in_ms` (relative, at least 1),
  `schedule_next_local` (RFC 3339 with the controller's UTC offset) and
  `schedule_next_state` (state name). Clients print the `HH:MM` from
  `schedule_next_local` as text, so a browser in another timezone shows the
  controller's wall time; they add the weekday when it is more than 18 h
  away. Diagnostics `/api/state`: the same three fields plus
  `schedule_status`.
- `GET /api/schedule/preview` on the diagnostics server, read-only, returns a
  forecast for one entry. Parameters: `at` (required), `days`
  (comma-separated weekday codes) or `date`, `lat` and `lon` (both or
  neither; a draft location from the editor). Without `lat`/`lon` the active
  runtime location is used. Response: `{"occurrences":
  ["2026-11-30T15:42:00+01:00", …], "zone": "CET", "note": "…"}` with zero to
  three future instants. `note` when there are none: `expired` (one-time, its
  instant has passed), `no event on that date` (one-time, sun event absent or
  DST gap), `none in the next 366 days`, `none in the next 8 years` (yearly
  date). Invalid input returns 400 with the shared validator's message. The
  Scene Studio calls it once per displayed entry.

### Config plumbing (R1-F10, R2-F7)

- `SwKit.Location`, `SceneStateConfig.Schedules`;
  `app.SceneStateEditConfig.Schedules`, `app.EditableConfig.Location`.
  `Clone` and both provider directions deep-copy `Schedules`, their `Days`
  slices and the location pointers. The revision hash covers them. The save
  endpoint decodes with `DisallowUnknownFields`, so these types must exist
  before any editor sends the fields.
- **Save order (R2-F7; r10).** `saveConfigLocked` today overwrites the
  in-memory config first and then writes the file, so a failed marshal or
  write leaves memory ahead of the file and of the running instance. It is
  changed to: write the backup as today, build the new config in a copy,
  marshal it, write the file with the same in-place `os.WriteFile` call as
  today, and only then publish the new values in memory and trigger the
  reload. On a marshal or write failure the in-memory editable config and
  its revision are unchanged and no reload is triggered. This applies to
  every field.
- **Backups are never overwritten (R10-F2).** `backupConfig` names the
  backup by the second and truncates an existing file of that name, so a
  retry in the same second as a damaging write would replace the good backup
  with the damaged file. It is changed to create the backup exclusively
  (`O_EXCL`) and, when the name exists, to append `-2`, `-3`, … until it is
  free.
- **The write itself is unchanged (Q21).** Same path, same call, same
  inode: owner, group, mode, ACLs, links and symlink behaviour are exactly
  as today, and so are the permissions a save needs. It is not atomic, as
  today: a write that fails after truncation can leave a damaged file, whose
  previous content is in the timestamped backup written just before; a
  reload that reads the file during a write can fail to parse it, in which
  case `performReload` keeps the running instance, as today.

### UI

| Surface | Change |
| --- | --- |
| Scene Studio (`scenes.js`, `scenes.css`) | Per-state "Schedule" section: entries with their forecast time; add/edit dialog with time mode (clock / sunrise / sunset / dawn / dusk), before/after offset, every day / weekday chips / date, "Only when the scene is off", live preview from the endpoint. Location dialog (latitude, longitude), opened from the schedule editor; sun modes ask for it when missing. `Location` is part of the editor's dirty baseline, discard and save, so a location-only change can be saved. `serializeScene`/`sceneFromConfig` carry `Schedules`; untouched scenes still go back verbatim. Duplicate and delete follow Q17. |
| Web config editor (`schema.js`) | No schedule editing. Its working copy already preserves unknown scene and state fields; `Location` is added to the working copy and the payload. |
| TUI (`config_editor_scene.go`, `tui.go`) | Read-only schedule lines per state, next attempt, and the schedule status line (Q12, Q16); saves keep the fields. |
| Diagnostics UI (`app.js`) | Next scheduled change on scene rows; status banner when waiting for the clock. |
| Control UI (`control.js`) | Next scheduled change on the scene tile/row (Q13). |
| Presto (`presto/src`) | Scene detail screen: one line with the next scheduled change, "Evening 16:12" (state name and the `HH:MM` printed from `schedule_next_local`, with the weekday when `schedule_next_in_ms` is more than 18 h), read-only. Nothing is shown when the fields are absent (no schedule, or an older controller), or whenever the snapshot is not live: stale polls, and from waking the panel until a successful poll that was *started after* the wake has arrived (R12-F4, R13-F2). A poll already in flight when the panel went to sleep does not count, although the model turns `live` on it; the panel keeps its own gate for this line and repaints the scene detail when the gate opens, even if the device fields did not change. `model.py` passes the three fields through; the mock server and model test are updated (Q13, D1). It is a separate deployment (`presto/deploy.sh`). |
| Agent tools | Both serializers (`agent/tools_info.go`, `agent/tools_device.go`) include the next attempt for scenes. |

### Rollout and rollback (R1-F12)

- Upgrade: no behaviour change until a schedule is configured.
- Only the daemon runs schedules. The standalone TUI built from the same
  version displays them and states that they are not running there.
- Config saves write the file the same way as before this change (Q21).
  After a failed save, recover from the newest backup that is valid JSON. A
  binary from before this change can overwrite a backup taken in the same
  second, so after a rollback do not retry a failed save at once.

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
- No persistence of the high-water mark across process restarts; no replay of
  missed events (Q8).
- No per-entry timezone; the process's local zone is used. A timezone change
  on the host takes effect after a restart (Go caches `time.Local`).
- No scheduling of plain devices: a schedule belongs to a scene state. A
  one-device scene covers that case.
- No change to how device write errors are reported (Q19). Manual activation
  changes only for scenes that are already closed (Q20).
- No HomeKit exposure. No TUI editing (Q12). No schedule editing on the Presto panel.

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
- **Per-rule history of handled occurrences (r1 last-fired, r2 handled
  set)**: replaced after R2-F2/R2-F3 by the single high-water mark. The
  history needed rule identities, a size cap and hand-over rules, and still
  let a dropped occurrence fire after a rewind.
- **Staleness check in the worker before calling the scene (r2)**: moved into
  the scene's selection critical section after R2-F4.
- **Scene-level schedule list**: see Q1.

## Implementation steps and dependencies

Each step compiles and passes tests on its own, in this order.

1. **Types and plumbing**: config and editable types, `Clone`, provider
   mapping, revision, save order. Round-trip and injected-failure tests.
2. **Grammar, validation, preflight**: `app/scene_schedule.go`,
   `ValidateSchedules`, hook into `ValidateEditableConfig`;
   `(*SwKit).Preflight` and its call sites. Table tests; reload test.
3. **`sun` package** with regression vectors.
4. **Resolver**: `civilDay`, `occurrence`, `nextOccurrence`. Needs 3.
5. **Scene**: closed-scene behaviour in `activate` (Q20) and
   `ActivateScheduled`. Tests next to `scene_toggle_test.go`; update
   `scene_delay_test.go`.
6. **Scheduler**: loop, mark, window, absent-event log, queues and workers,
   `Next`. Needs 4 and 5.
7. **Wiring**: `Setup`, `StartScheduler`, `startServices`/`performReload`
   (mark hand-over), shutdown paths; standalone TUI forecast and status.
8. **State and APIs**: `DeviceState`/`AppState` fields, control and state
   JSON, preview endpoint.
9. **TUI** read-only display.
10. **Web**: Scene Studio schedule editor and Location dialog; diagnostics and
    control UI; `schema.js` location mapping.
11. **Agent tools** and **docs** (CLAUDE.md Scenes section and config example,
    README).
12. **Presto** (Q13): `model.py`/`ui.py`, `sim/mock_swkit.py`,
    `sim/test_model.py`, `presto/README.md`. Needs 8.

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
  change). With a marshal failure and with a write failure injected, the
  save returns an error, the in-memory editable config and the revision are
  unchanged, no reload is triggered, and the backup holds the previous
  content. With a write that truncates the file and fails, followed by a
  retry within the same second, the first backup still holds the intact
  content and the retry's backup has a different name. A location-only edit changes the revision. A save through a
  symlinked config path updates the target and leaves the link in place, and
  an existing config keeps its inode and mode, as today. — config provider
  tests.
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
  07:50 then 08:05:00 attempt it; 07:50 then 08:05:01 drop it;
  (c) process start, reload (mark handed over), and the transition from an
  implausible clock attempt nothing due earlier;
  (d) a jump of a year evaluates only the 5-minute window and logs one line;
  (e) the clock goes back 20 hours, across a date boundary, over a span that
  contains two attempted occurrences and one dropped as too late: nothing
  fires until the clock passes the mark again; then scheduling resumes;
  (f) the same rewind after an unchanged reload behaves the same;
  (g) a rewind of two days (more than 25 h) resets the mark, logs at Warn,
  and scheduling continues from the new time; two equal consecutive clock
  samples change nothing and do not drop an occurrence waiting for selection;
  (h) two occurrences of one scene with the same due instant run in config
  order; an earlier unconditional entry and a later `OnlyFromOff` entry both
  late run in due order, each with its own check;
  (i) two identical entries in one state are rejected by validation; two
  states with the same name and schedule in a hand-edited config both fire;
  (k) an occurrence queued behind a blocked activation at 08:00; the loop
  advances to 08:02, then sees the clock at 07:59; the blocked work finishes
  at the repeated 08:01: the queued occurrence is dropped (epoch), and so is
  one the worker had already taken but not selected; the same for a
  transition to an implausible clock;
  (l) the loop has reached 08:02 with an 08:00 occurrence still queued; the
  clock steps to 08:01 and the worker reaches selection before the loop's
  next sample: the occurrence is dropped (clock behind the mark);
  (n) with the mark at 08:02 and an 08:00 item queued, only the worker
  samples an implausible clock (item dropped, waiting state entered); the
  clock recovers to 08:04 before the loop wakes: a rule due at 08:03 does not
  fire, and scheduling continues from 08:04;
  (p) a worker has taken an eligible occurrence when `StopScheduler` is
  called, and `Scene.Close` is held back: the occurrence is dropped as
  stopped, no state is published, no device is written, and the clock state
  returned by `StopScheduler` is not changed by that worker afterwards;
  (q) a one-time entry due at 08:00 with samples at 07:50 and 08:02 is
  attempted;
  (r) a worker paused between its admission and the state commit while
  `StopScheduler` is called: stop returns only after the commit, never in
  between;
  (o) the old scheduler has its mark at 08:02 and is waiting after an
  implausible sample; the clock recovers to 07:59 and a reload starts a new
  scheduler: a rule due at 08:00 is attempted and one due at 07:58 is not;
  with the clock still implausible at the reload, the new scheduler waits;
  (m) with the mark at 08:02 a worker samples 08:01 (drops its item and
  records the rewind); the clock returns to 08:02 before the loop wakes and
  the worker takes another 08:00 item: dropped (old epoch); separately, the
  loop advances the mark while a worker is between dequeue and admission on a
  normally advancing clock: the occurrence is admitted;
  (j) a rule with no occurrence today (DST gap; no sunset) is logged once for
  that date with its reason.
  — scheduler tests.
- AC8: `ActivateScheduled`: at the due instant the state is selected, its
  immediate steps run, delayed steps are scheduled and the previous state's
  pending steps are cancelled; a returned step error (e.g. a relative
  brightness step whose read fails) is logged and the state stays selected;
  no retry. `OnlyFromOff` is skipped without side effects when the scene is
  not at 0, including when a manual toggle lands between the due time and a
  late activation; racing toggles never produce a scheduled activation on top
  of a non-zero state; re-activating an action-bearing state 0 works.
  Eligibility at selection: an occurrence that reaches selection more than
  5 min after its due time, or after the clock stepped back before its due
  time or below the plausibility threshold, is dropped with no side effects;
  one selected in time behind blocked manual work applies its steps when the
  queue reaches it, however late. — scene tests.
- AC9: Teardown. (a) With a scene's device blocked, one occurrence being
  applied and another queued: cancelling the scheduler and `Scene.Close`
  return without waiting for the blocked call; after release, the old
  instance starts at most the one step already admitted and nothing else;
  the queued occurrence does nothing. (b) A scheduled parent whose nested
  child scene is waiting for its ticket when `Close` runs: after release the
  child starts no step and its ticket queue still advances. (c) A manual
  activation of a closed scene does nothing; through the control provider, a
  toggle and a set on a scene closed after lookup return an error without a
  state acknowledgement, and a selection followed by a step error is still
  acknowledged. (d) The queue never exceeds its
  cap. The test does not claim anything about ticker or driver teardown. —
  scheduler/scene tests with a blocking fake.
- AC10: Two scheduled scenes on separate fake outputs: one blocked does not
  delay the other's attempt. Two scheduled scenes sharing an output behave as
  two manual activations (last write wins); the loop keeps dispatching. —
  scheduler tests.
- AC11: With the clock before 2026-01-01 nothing is attempted, no next
  attempt is published and the status reads "waiting for clock"; a clock that
  steps below the threshold while running does the same. — scheduler and
  state tests.
- AC12: Next attempt, forecast and preview: after a clock rewind the
  published next attempt is the first occurrence after the mark; a future
  one-time date beyond 366 days is reported; an expired one-time date gives
  zero results with `expired`, judged by the fire instant (one-time sun
  entries with offsets crossing midnight in both directions); a one-time sun
  entry on a date without the event gives `no event on that date`; a `02-29`
  rule reports the next leap day; a rule at a polar location with no event in
  366 days gives the 366-day note; an `OnlyFromOff` entry is still reported;
  preview with draft `lat`/`lon` uses them and without uses the active
  location; `lat` without `lon` is a 400; times carry the controller's
  offset. A one-time 08:00 rule with the mark at 07:50, read at 08:02 before
  the loop's next wake, is still reported as the next attempt. With an
  occurrence queued behind a blocked activation, the next
  attempt read from the provider is that occurrence while it is still
  eligible; read again after a rewind, after its grace has passed, and after
  a transition to an implausible clock, with the worker still blocked, it is
  no longer reported. With the waiting state recorded by a worker and the
  clock back at a plausible 08:04 before the loop has sampled it, a read
  reports "waiting for the clock" and no next attempt. A read that overlaps
  a normal scan (the loop queues an 08:00 occurrence and advances the mark
  while the read is waiting for the mutex) reports that occurrence and no
  rewind. With the mark at
  30 Nov 08:02 and a one-time rule due on 28 Nov at 08:00, a read at 28 Nov
  07:59 before the loop has sampled reports no next attempt with the status
  `"waiting: clock went back"`, and a read after the loop's sample reports
  08:00 with an empty status. A read of a generation before its scheduler
  has started, and after `StopScheduler`, reports no next attempt and
  `"not running"`; after an implausible first sample, also in a generation
  that inherited waiting on reload, it reports `"waiting for clock"`.
  In the daemon TUI during a short rewind the scene shows the runtime
  next attempt (after the mark) with the clock status, not a forecast label.
  `/api/devices` and `/api/state` include the three fields for a
  scene with a next attempt and omit them otherwise. A state read and a
  preview during a reload each see one runtime generation. — handler and
  provider tests.
- AC13: Editors: saves from the Scene Studio, the web config editor and the
  TUI keep `Schedules` and `Location`; the TUI scene view and both agent
  tools show schedules/next attempt. In the Scene Studio: add, edit and
  delete an entry; a location-only change enables Save and persists; a dirty
  scene round-trips its schedules; duplicating a state or scene does not copy
  schedules and says so; deleting a schedule-only state asks for
  confirmation. — server, TUI and agent tests; Scene Studio checked in a
  browser by the agent.
- AC14: The standalone TUI attempts no scheduled activation, shows
  "not running in this program" and labels its times as forecasts; the daemon
  attempts them. — test on the wiring, and
  a manual run of both.
- AC15: `go test -race ./...`, `go vet ./...` and the `presto/sim` checks
  pass.
- AC16: On the user's controller, a `sunset`-relative entry and an `HH:MM`
  entry fire at the expected local times over at least one day, and a restart
  does not replay them. — user, on site; cannot be verified by the agent.
- AC17: Log. An occurrence that is selected, one whose scene path returns
  an error, one skipped by `OnlyFromOff`, and one dropped for each drop
  reason produce the lines and levels of the reporting table, naming scene,
  state, entry and due time. With a scene blocked in a device call, its
  selected line is already logged; `StopScheduler` then logs the occurrence
  queued behind it as dropped, once, without waiting. With a worker paused
  just after taking an item, `StopScheduler` logs that item as dropped
  before it returns, and the worker logs nothing more when released. — scheduler tests with
  a captured logger and a blocking fake.
- AC18: Presto. The model test passes with and without the three
  `schedule_next_*` fields; in the simulator the scene detail screen shows
  the next scheduled change, with the weekday when it is more than 18 h
  away, and nothing for a scene without one. After the panel resumes with a
  cached snapshot whose occurrence passed while polling was paused, the line
  is hidden until the first fresh poll: a response to a poll started before
  the wake does not show it, and a response to one started after shows it
  again even when the device fields are unchanged. — `presto/sim` tests and
  screenshots by the agent, user confirms on the panel.
