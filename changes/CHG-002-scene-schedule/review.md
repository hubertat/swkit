# Reviews and decisions

## Round 1

Date: 2026-11-29  
Planner: Claude Fable 5.2  
Reviewer: gpt-6.2-sol  
Plan revision: r1 @ 129cd73

### Findings and dispositions

#### R1-F1 — Blocking — Scheduled work can outlive reload or shutdown

The scheduler lifecycle and dispatch (`plan.md:133–157`, step 6) wait for the loop but leave the activation goroutines unspecified. `Scene.activate` publishes state and allocates a ticket before waiting for earlier device work. The `closed` flag suppresses new delayed timers only. A scheduled call which starts after close, or one already waiting for its ticket, can still apply immediate steps using the old devices. Joining every worker instead would make teardown wait behind a wedged call. Repeated due events can also accumulate blocked workers for the same scene and eventually run stale actions in a burst. The app has a reload path and three shutdown paths to cover. `scene.go:295–348`, `scene.go:413–422`, `swkit.go:523–538`, `cmd/app/main.go:125–152`, `cmd/app/main.go:370–410`.

Specify bounded per-scene work and a policy for a new occurrence while the scene is busy. Define cancellation at activation selection and after the ticket wait, including how cancelled tickets advance and where an already-entered device call may finish. Cover nested scene calls and remaining steps after teardown starts. Test cancellation before selection and while queued, with a mock that can block and then be released after replacement. Assert that the old generation starts no further steps and that joining scheduler-owned work does not depend on that mock returning.

**Disposition:** Fixed in r2. Per-scene worker with a queue capped at 16 and a 5-minute staleness drop; `ActivateScheduled` checks closed at selection and before every immediate step (nested calls included); the loop is joined, workers are not ("Per-scene queue and worker"; AC9).

#### R1-F2 — Blocking — Occurrence deduplication and collision rules are underspecified

Q8, the cursor rules, and AC7 (`plan.md:57`, `142–157`, `270–273`) leave several paths to unexpected actuation. Remembering only the last fired occurrence cannot by itself deduplicate a rewind across multiple fired dates. Comparing only with a high-water mark instead would discard previously unattempted earlier occurrences and needs an explicit policy. The plan also leaves the fate of a superseded entry or an `OnlyFromOff` skip after a rewind, the exact-time tie winner, and whether an older unconditional entry gets a chance when the latest entry fails its gate undefined. Reload builds a fresh `SwKit`, so that history would also disappear unless the plan carries it forward. Repeating a scene activation can repeat relative brightness or toggle actions. `cmd/app/main.go:119–152`, `scene.go:300–313`, `actions.go:12–38`. The supporting research identifies consumed occurrences and stable identities across reloads (`research.md:150–156`).

Define occurrence identity and the disposition of dispatched, gated, and superseded occurrences before launching any worker. Specify which identities survive an unchanged reload and how edits affect them. Give exact ties and latest-but-gated collisions deterministic outcomes. Extend AC7 with a rewind across multiple already handled dates, a rewind after an unchanged reload, a tie, and a gated collision.

**Disposition:** Fixed in r2. Occurrence identity is (rule key, anchor date); a handled set records consumed occurrences for the process lifetime and is handed over on reload; late occurrences of one scene run in due order with ties by config order, each with its own `OnlyFromOff` check, replacing r1's latest-only rule ("Occurrences", "Handled set"; AC7 e–g).

#### R1-F3 — Blocking — Invalid hand-edited schedules can take the controller offline

The config section and AC1 (`plan.md:107–119`, `221–235`, `252–256`) put new semantic checks in `NewScene`/`Setup` and the editors. Reload first performs ordinary JSON decoding, then cancels services and closes the old drivers before running `Setup` on the replacement. A well-formed hand edit with, for example, `At: "25:00"` passes the first stage. Its rejection at `Setup` then leaves the controller with no active config. `cmd/app/main.go:69–79`, `cmd/app/main.go:118–149`, `swkit.go:329–339`, `swkit.go:425–431`. `NewScene` also receives only the scene, target resolver and logger, so the existing shared validation call has no top-level `Location`. `scene.go:137–153`, `scene.go:180–201`, `app/config_validate.go:341–349`.

Put schedule and location validation in a hardware-free preflight reused by startup/reload and editor validation. Specify how `Setup` callers get the same checks and where the parsed rules cross into runtime. Use a coordinate representation that distinguishes a missing field from a valid zero, and specify a field-level diagnostic for an invalid global `Location` when there is no schedule to name. Add a reload test that rejects an invalid `At` or missing location and demonstrates that the old controller and its scheduler keep running.

**Disposition:** Fixed in r2. Hardware-free `Preflight` before `performReload` stops anything; `NewScene` unchanged, validation at `SwKit` level where `Location` is available; pointer coordinates distinguish missing from zero; field-level `Location` messages ("Validation and preflight"; AC1, AC2).

#### R1-F4 — Blocking — The solar sampler can miss valid events

The Sun times section (`plan.md:121–129`) describes 15-minute endpoint sampling and sign-change refinement. The referenced method adds extrema checks specifically for crossings between samples (`research.md:63–69`). Evaluating those committed equations for 2026-12-21 at 67.393° N, 1.5° E, with the civil date in UTC and a threshold of −0.833°, gives crossings at about 11:48:19 and 11:55:50 UTC. Both 11:45 and 12:00 samples are below the threshold, so a sign-change-only search would report no sunrise and no sunset for a location the plan accepts. Ordinary reference vectors and whole-day polar cases in AC4 do not detect this.

Make the extrema refinement explicit in the plan and add a short above-threshold interval regression. State how the solver assigns a crossing at the civil-day boundary and selects an event if a civil date contains more than one crossing in a direction. Use the same civil-day boundaries for the fixed-time and solar resolvers.

**Disposition:** Fixed in r2. Extremum refinement is an explicit step of the method; boundary and multiple-crossing rules stated; one `civilDay` helper for both resolvers; the 67.393° N regression is in AC5.

#### R1-F5 — Major — The forward-jump rules give conflicting results

Q8 and AC7 say a long gap or a jump of more than five minutes fires nothing from the past. The loop instead fires anything in `(cursor, now]` no more than five minutes old (`plan.md:57`, `142–146`, `158–159`, `270–273`). A sample at 07:50 followed by 08:02 would therefore fire an 08:00 occurrence under the loop and drop it under the literal AC. The current app uses a context-cancelled duration ticker and has no convention to resolve this policy. `swkit.go:494–515`.

Choose between per-occurrence grace and skipping an entire long interval. Test the example, the exact cutoff, and the transition back from an implausible clock under Q11. Bound work on large wall-clock jumps and define how older misses are summarized. Logging every individual miss can require walking years of dates after one wake.

**Disposition:** Fixed in r2. Per-occurrence 5-minute grace chosen (Q8); the window is bounded to at most three anchor dates; older misses are summarised in one log line; AC7 b–d cover the example, the cutoff and the implausible-clock transition.

#### R1-F6 — Major — AC10 overstates isolation between scenes

Per-scene goroutines (`plan.md:151–157`, AC10) let the scheduler dispatch independent work, but they cannot guarantee device execution independence. Scenes can target the same output or another scene, and a nested activation waits synchronously in the target’s FIFO. Even distinct outputs can share a driver lock held across I/O, as Wago digital outputs do. Concurrent scenes targeting the same device can also race to set its final value. `swkit.go:260–279`, `scene.go:324–345`, `scene.go:435–447`, `actions.go:12–19`, `drivers/wago_driver.go:831–843`.

State the guarantee for scheduler dispatch and scenes with independent device paths. Explicitly choose whether overlapping or nested scenes use the existing concurrent/manual-control semantics or require deterministic arbitration. Test independent progress with separate mock outputs and cover a shared dependency for the chosen behavior.

**Disposition:** Fixed in r2. The guarantee is limited to loop dispatch and per-scene queues; overlapping and nested scenes keep today's manual-activation semantics (Q18; AC10 reworded).

#### R1-F7 — Major — State 0 can have meaningful actions, and editors can promote other states into it

Q14 says an `OnlyFromOff` entry targeting state 0 would only fire when nothing changes (`plan.md:63`, `181`, AC1). In the actual engine, reactivating state 0 can change devices, replace pending timers, and run relative or delayed steps. State 0 is editable, and the Studio, Schema editor, and TUI all have operations that can move a scheduled state into index 0 or delete the previous index 0. With Q14, those existing operations could unexpectedly make a config unsavable. `scene.go:68–73`, `scene.go:300–345`, `app/scene_devices.go:25–29`, `server/web_static/scenes.js:660–675`, `server/web_static/schema.js:2673–2698`, `ui/tui/config_editor_scene.go:250–257`.

Allow the condition on state 0, or surface the restriction as a user decision with its actual consequence and define what each editor does when an affected state is moved or promoted. Specify whether a late occurrence checks the state at its original due time or when the activation selects a state. The proposed lock only supports the latter with the current scene state. Test a late wake with a manual transition between those two times, reactivation of an action-bearing state 0, and the relevant editor operations.

**Disposition:** Fixed in r2. `OnlyFromOff` is allowed on state 0 (Q14); the check is made when the activation selects, stated in the interpretation and tested with a manual transition before a late activation (AC8).

#### R1-F8 — Major — Scene Studio misses location-only edits and needs schedule copy rules

The Scene Studio scope and AC11 (`plan.md:181`, `281–284`) name serialization and the location dialog, but the current dirty signature covers scenes and buttons only. Changing coordinates on an existing installation without editing a rule would leave Save disabled. The editor also constructs duplicate scene/state objects explicitly, and state deletion asks for confirmation only when action steps are present. Without a copy/delete policy, duplication can silently discard schedules or create an additional set of live triggers, and a schedule-only state can be removed without the current confirmation. `server/web_static/scenes.js:302–308`, `server/web_static/scenes.js:383–388`, `server/web_static/scenes.js:415–418`, `server/web_static/scenes.js:568–584`, `server/web_static/scenes.js:647–675`, `server/web_static/scenes.js:1547–1567`.

Include location in the editor’s dirty baseline, discard, and save flow. Specify whether duplicate operations copy schedules and how deletion communicates the loss of scheduled triggers. Exercise a location-only save, a dirty scene round-trip, duplication, and deletion of a schedule-only state. The Schema editor already carries unknown state fields through its working copy and sanitizer, but still needs the explicit top-level location mapping. `server/web_static/schema.js:1880–1899`, `server/web_static/schema.js:2049–2055`.

**Disposition:** Fixed in r2. `Location` joins the Scene Studio dirty baseline, discard and save; duplicates do not copy schedules and deletion confirms (Q17, user-owned assumption); `schema.js` location mapping (UI table; AC13).

#### R1-F9 — Major — Preview and next-occurrence contracts disagree with supported dates

The 366-day search, past-date expiry rule, and preview promise (`plan.md:53`, `105–111`, `160–175`, AC12) give conflicting results for valid rules. A one-time rule can have at most one result, a February 29 rule may have none inside 366 days, and a valid future one-time date beyond that window is indistinguishable from no schedule. A negative or positive solar offset can also make the actual fire date differ from the `Date` field, so expiry based on the anchor date can be premature or late. The existing provider and web responses cannot convey these distinctions implicitly. `state_provider.go:590–602`, `server/web_server.go:215–243`, `server/control_server.go:254–268`.

Specify preview as zero to three actual instants, with a contract for zero results and any finite horizon. Compute expiry from the resolved fire instant and resolve a one-time date directly. Decide what the next value means for far-future rules, a suppressed clock, and a conditional entry. A label such as “next scheduled attempt” can describe its meaning when the scene gate is evaluated later. Test expiry across midnight in both directions, a future one-time rule, a leap-day rule, and a valid preview without solar events. Define weekday query encoding, paired coordinate overrides, draft versus active location, and a response with the controller's local offset. The current state route is a separate typed projection, so cover both APIs and a client set to a different time zone. `server/web_server.go:97–102`, `server/web_server.go:175–196`, `server/web_server.go:215–243`.

**Disposition:** Fixed in r2. Preview returns zero to three instants with a note; one-time dates resolved directly, yearly dates over 8 years, others 366 days; expiry from the fire instant; "next attempt" wording; query encoding, draft vs active location and controller-offset timestamps defined ("State, API and preview"; AC12).

#### R1-F10 — Major — Runtime schedule and editable config need separate publication boundaries

Config plumbing (step 4) and `Next` (`plan.md:116–119`, `133–136`, `160–173`) do not identify which snapshot the loop, state provider and preview read. Saving currently replaces config fields on the live `SwKit` before marshal/write, then requests reload only on success. The state and config providers are swapped separately. Reading mutable config from a scheduler worker or using editable scenes to resolve a runtime `Next` index can race or pair an old scene with a new schedule. A failed save can also leave editable location/schedules in memory ahead of both disk and the active scheduler. `config_provider.go:198–217`, `config_provider.go:259–287`, `cmd/app/main.go:143–152`, `state_provider.go:178–194`, `state_provider.go:252–255`.

Use immutable parsed rules and location for each runtime generation, with synchronized or immutable next-occurrence data for polls. Specify when draft preview uses the editor’s coordinate snapshot and when it uses active data. Make failed schedule saves preserve the prior editable revision and values, or describe a recovery contract that prevents an apparent save or preview from referring to an unapplied update. Deep-copy the nested `Days` slices and any pointer-backed coordinates in both provider directions and in `Clone`. Test a failed write, a location-only revision change, and concurrent state reads during schedule replacement. `app/config.go:49–70`, `ui/tui/config_editor.go:398–415`.

**Disposition:** Fixed in r2. Immutable per-generation rules and location; `Next` published under the scheduler's mutex; deep copies; `saveConfigLocked` restores memory on a failed write ("Runtime data", "Config plumbing"; AC3).

#### R1-F11 — Major — A scheduled attempt can look successful after a device write fails

The scheduler promises to log every fire and error, and AC5 expects steps to be applied (`plan.md:156–159`, `264–267`). The activation engine publishes the selected index before applying steps and returns only errors observable through `applyVerb`. The common power verbs call void methods. For example, `Light.SetValue` drops the output’s error. A scheduled state can therefore be reported as selected while a physical output remains unchanged. `scene.go:260–264`, `scene.go:300–309`, `scene.go:339–348`, `actions.go:12–38`, `light.go:135–151`, `drivers/wago_driver.go:831–843`.

Define what counts as dispatch, skip, and observable action failure. If the scope promises device-write error reporting, include the required error propagation. Otherwise specify that the scheduler reports activation attempts and errors the scene path returns, while retaining the selected index and issuing no retry. Exercise a surfaced failure and verify other actions and later occurrences behave as specified.

**Disposition:** Fixed in r2 by narrowing the claim: the scheduler reports attempts, skips and returned errors; swallowed device write errors stay as today; no retry (Q19, "Reporting"; AC8). No error propagation change is in scope.

#### R1-F12 — Major — Standalone TUI and rollback behavior need a rollout contract

The wiring and TUI scope (`plan.md:133–136`, `183`, steps 6 and 8) name only the main daemon’s `startServices`. The separately built standalone TUI runs `Setup` and opens the editor without starting those services or consuming reload signals. It can consequently show schedules without executing them unless the intended behavior is documented and reflected in its view. Also, an older executable accepts unknown file fields on load but reconstructs typed scenes and rewrites the whole config on save, so an old daemon or standalone editor can strip schedules and location during rollback. `Makefile:23–39`, `cmd/tui/main.go:44–83`, `cmd/app/main.go:69–79`, `config_provider.go:259–286`.

Say which entry points execute schedules and what a read-only display means in the standalone TUI. State the upgrade and rollback behavior for a config that already has schedules and location. Include backup/restore guidance and any required ordering for upgrading binaries that share a config. Verify the intended standalone and daemon behavior separately.

**Disposition:** Fixed in r2. Only the daemon runs schedules; the standalone TUI displays them with a status line (Q16, user-owned assumption); rollout and rollback section (AC14).

#### R1-F13 — Minor — Tighten the acceptance fixtures and dependency order

AC1 says the sample config loads, but the sample names `Porch lamp` without defining it. `NewScene` rejects unresolved devices. AC2 needs a pre-change save output as its byte-level baseline since the existing provider already rewrites and formats the file. AC6 checks the number of autumn occurrences without checking the earlier UTC instant required by Q9. Step 1 also claims it can wire validation before step 4 introduces its data, while steps 2–3 are listed as independent even though step 3 uses the solar function. `plan.md:70–89`, `219–246`, `252–269`, `scene.go:176–201`, `swkit.go:270–279`, `config_provider.go:276–286`, `config_provider.go:356–369`.

Make AC1 a runnable mock-backed fixture, anchor AC2 to the old provider’s output for the same input, and assert 00:30 UTC for the Warsaw fold. Order the steps so each compilation milestone has the types and resolver it consumes. Add output checks for the TUI and both agent tools if they remain in scope, since they project their own fields. `ui/tui/config_editor_scene.go:481–519`, `agent/tools_info.go:72–99`, `agent/tools_device.go:217–235`.

**Disposition:** Fixed in r2. The example is a mock-backed fixture; AC3 is anchored to a golden file from the pre-change provider; AC6 asserts 00:30 UTC; steps reordered so types precede validation and the sun package precedes the resolver; TUI and both agent tools are in AC13.

### Outcome

Outcome: Blocking findings R1-F1, R1-F2, R1-F3, R1-F4.

Planner follow-up (2026-11-29): all 13 findings dispositioned as fixed in r2; none rejected or deferred. r2 goes to Round 2.

## Decisions
