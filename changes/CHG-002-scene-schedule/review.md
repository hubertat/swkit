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

## Round 2

Date: 2026-11-29\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r2 @ 1d76900

### Round 1 follow-up

- **R1-F1 — Partially resolved.** The bounded per-scene queue and FIFO ticket release address accumulation and ticket progress. The scheduled cancellation path still fails for nested activations, and the worker's staleness check misses the scene's own FIFO. See R2-F1, R2-F4 and R2-F5. `scene.go:295–347,378–400,413–447`, `swkit.go:523–538`.
- **R1-F2 — Partially resolved.** Recording consumption before dispatch, handing history over at reload, and sorting by due time then config order address the ordinary rewind and tie cases. The window and history disagree about late drops, and distinct rules can share a key. See R2-F2 and R2-F3. `cmd/app/main.go:118–152`, `swkit.go:425–430`, `scene.go:156–169`.
- **R1-F3 — Resolved.** Preflight runs before service cancellation on reload and before driver setup for direct callers. It has the top-level coordinates that `NewScene` lacks. AC1 and AC2 cover rejection, explicit zero coordinates, and survival of the old runtime. `cmd/app/main.go:118–141`, `swkit.go:283–286,329–339`, `scene.go:137–153`.
- **R1-F4 — Resolved.** The shared civil-day resolver, endpoint ownership, first crossing per direction, and derivative refinement are explicit in r2. AC5 covers the original regression. Evaluating the committed research equations at one-second intervals found crossings within one second of 11:48:19 and 11:55:50 UTC, with both grid endpoints below the threshold. `plan.md:147–168,428–434`, `research.md:44–69`.
- **R1-F5 — Partially resolved.** Q8 and AC7 choose per-occurrence grace and a bounded search after a large jump. The literal window excludes the exact cutoff that AC7(b) includes. See R2-F2. The existing ticker supplies no competing catch-up rule. `swkit.go:494–515`.
- **R1-F6 — Resolved.** Q18 and AC10 scope independent progress to scenes with independent I/O paths and preserve existing behavior for shared outputs and nested scenes. `swkit.go:260–279`, `scene.go:324–347`, `drivers/wago_driver.go:831–843`.
- **R1-F7 — Resolved.** State 0 can have schedules and actions. The gate runs in the selection critical section, so late and concurrent activations use the current scene index. Moving or promoting a state to index 0 no longer makes its rule invalid. `scene.go:295–319`, `server/web_static/scenes.js:660–675`, `server/web_static/schema.js:2673–2698`, `ui/tui/config_editor_scene.go:250–257`.
- **R1-F8 — Resolved.** The Studio now specifies location in the dirty, discard and save flows, and Q17 and AC13 cover duplication without schedules and confirmation on deletion. The Schema editor's state copy preserves schedule fields and gets explicit top-level location mapping. `server/web_static/scenes.js:273–309,383–418,568–584,647–675,1572–1575`, `server/web_static/schema.js:1880–1899,2049–2055`.
- **R1-F9 — Partially resolved.** Direct one-time lookup, expiry by resolved instant, a leap-year horizon, query encoding and controller-offset output close the original date and format issues. The plan still needs to define what the runtime advertises as next during clock suppression or after a rewind, and how zero-result reasons are reported. See R2-F6 and R2-F8. `state_provider.go:186–194,252–255,590–602`, `server/web_server.go:175–196,215–243`, `server/control_server.go:223–268`.
- **R1-F10 — Partially resolved.** Immutable runtime rules and location, deep copies, and a synchronized next snapshot support generation-consistent reads. Restoring memory alone leaves a partial-write failure unaddressed, and AC3 lacks the location revision and generation-swap checks. See R2-F7. `app/config.go:49–70`, `config_provider.go:198–217,259–287`, `state_provider.go:176–194,252–255`.
- **R1-F11 — Resolved.** R2 promises to log an attempt and errors actually returned by the scene path. AC8 can use a relative brightness step whose read fails. The state stays selected and the scheduler does not retry. `scene.go:300–319,339–348`, `actions.go:12–38`, `light.go:140–151`.
- **R1-F12 — Resolved.** Q16, the rollout section and AC14 distinguish the daemon from the standalone TUI and document old-binary saves and backups. The separate question of which times the standalone TUI displays is in R2-F6. `cmd/app/main.go:344–346`, `cmd/tui/main.go:59–83`, `config_provider.go:259–286,303–321`.
- **R1-F13 — Resolved.** The sample uses the same mock driver and output identifier as the existing wiring tests. The byte comparison uses pre-change save output, the fold test names the earlier UTC instant, and the dependency order and output checks are explicit. `scene_wiring_test.go:16–27`, `drivers/mock_io_driver.go:112–127,157–159,179–185`, `config_provider.go:356–369`, `plan.md:380–402,421–425,435–436,483–490`.

### Findings and dispositions

#### R2-F1 — Blocking — Nested scene steps bypass scheduled cancellation

The selection and step checks in `plan.md:246–261` and AC9 apply to the outer scheduled activation. An `on`, `off` or `toggle` step on another scene enters the ordinary `SetValue` or `Toggle` path. That child can wait for its own ticket, then run immediate actions after close because the ordinary path ignores `closed` for immediate work. A scheduled delayed callback enters the same dispatcher. An outer check also leaves a gap between releasing `sc.mu` and calling the step, including after a delayed batch's `isCurrent` check. `actions.go:12–19`, `scene.go:205–207,314–348,378–400,413–447`.

Define when a step is admitted relative to close and carry scheduled cancellation through immediate and delayed nested calls, including child ticket waits. Allow an admitted driver call to finish and keep teardown independent of the scene I/O lock. Extend AC9 with a scheduled parent whose child is already waiting for its ticket when close runs. Release the earlier work after close and verify that the child starts no further step and ticket progress is preserved.

**Disposition:** Fixed in r3. A closed scene does nothing for every caller (selection and per-step checks in `Scene.activate`), so nested children stop too; admission of one step is defined; the existing behaviour change is surfaced as Q20; AC9(b) is the reviewer's case.

#### R2-F2 — Blocking — The catch-up window disagrees with the late-drop and rewind guarantees

The window in `plan.md:212–219` excludes `now − 5 min` when that is the later boundary, so the 08:00 rule at an 08:05 sample is lost despite Q8 and AC7(b). At 08:05:01 the loop also skips the 08:00 occurrence without putting it in the handled set. A rewind to 07:59 can therefore fire the occurrence that Q8 said was dropped and would never replay. The 400-date cap further allows replay of previously consumed dates while the plan promises process-lifetime suppression across reload. The replacement is a fresh instance, so the handover is the only source of old scheduling history. `plan.md:61,222–232,437–447`, `cmd/app/main.go:118–152`. A repeated activation can dispatch non-idempotent verbs. `actions.go:18–38`.

Use the intersection of `(cursor, now]` and `[now − 5 min, now]`. Specify how skipped spans are represented for rewind and which dates remain protected when history is capped. A finite protection window that permits replay changes Q8 and needs explicit acceptance. Add a rewind test for an occurrence skipped by a forward jump and a boundary test for the stated retention guarantee.

**Disposition:** Fixed in r3. The per-rule history is replaced by a single high-water mark: everything at or before it is consumed, including occurrences dropped as too late; the window is the stated intersection with an inclusive 5-minute bound; no cap. The "nothing fires while the clock is behind the mark" and 25 h rules change Q8 and are listed for user acceptance (AC7 b, e–g).

#### R2-F3 — Blocking — Different rules can share one handled-set key

The key in `plan.md:181–183,217–232` collapses two identical entries in the same state. It also collapses entries in different states with the same name and schedule text. The editor rejects duplicate state names, but startup parses raw JSON and `NewScene` accepts such states. If two matching keys target different states, the first consumes the key and silently suppresses the other, regardless of the tie policy. `cmd/app/main.go:69–79`, `scene.go:156–169,180–201`, `app/scene_devices.go:35–80`, `app/config_validate.go:341–359`.

Specify the identity or rejection rules for duplicates in the shared schedule validator and the reload contract for edits that change an occurrence without changing the entry text, such as a coordinate change. Preserve existing schedule-free inputs. Test duplicate entries and a hand-edited config where two matching keys target different states.

**Disposition:** Fixed in r3. No rule identity exists any more; identical entries within one state are a validation error; same-named states in a hand-edited config both fire (AC7 i).

#### R2-F4 — Blocking — A dequeued occurrence can apply after the grace period or during an invalid clock

The worker checks age before calling `ActivateScheduled` (`plan.md:234–257`). The existing scene path selects the state, cancels prior timers and creates new timers before it can block behind a manual or delayed activation. The worker can pass its check at 08:00 and apply its first step after 08:06. The same check accepts negative age after a backward clock step, including a step below the plausible-clock threshold in AC11. The loop's clock guard does not cover a worker holding an item from a previous evaluation. `scene.go:300–347,378–390`, `plan.md:61,64,205–211,452–473`.

Define when an occurrence must still be due, within grace and under a plausible clock, and what happens if it becomes ineligible after being dequeued or selected. Reconcile that policy with FIFO order, state publication and delayed timers. Test a scheduled activation waiting behind blocked manual work and a dequeued item whose clock steps backward before selection.

**Disposition:** Fixed in r3. Eligibility (not stopped, plausible clock, 0 ≤ age ≤ 5 min) is decided once, inside the scene's selection critical section; after selection the activation is an ordinary one and may complete late, which is stated ("Per-scene queue and worker"; AC8).

#### R2-F5 — Major — The scheduler can stop independently of I/O while full teardown still waits

The lifecycle section and AC9 (`plan.md:193–198,243–244,460–467`) can guarantee the scheduler loop stops without joining blocked workers. The actual reload and shutdown paths also wait for a ticker that runs device `Sync` inline, then run `SwKit.Close` synchronously. For example, Wago close needs the same mutex that a blocked scheduled digital output write holds. A fake with a no-op driver close can pass AC9 while the production reload still waits for the driver. `cmd/app/main.go:125–135,370–410`, `swkit.go:494–515,523–538`, `drivers/wago_driver.go:610–635,831–843`.

Scope the non-waiting guarantee and AC9 to scheduler-owned work and scene close, and state the existing dependency on ticker and driver teardown. If full reload must complete despite blocked I/O, include changes to those lifecycle paths and verify with a fake driver whose close takes the blocked write's lock.

**Disposition:** Fixed in r3 by scoping: the non-waiting guarantee covers the scheduler and scene close only; the existing wait on ticker and driver close is stated and AC9 says so.

#### R2-F6 — Major — The published next time cannot support all of the proposed views

`Next` publishes one pair per scene from the scheduler loop (`plan.md:200–220,274–306`). It does not say to exclude handled dates after a rewind or to clear a published time when the clock becomes implausible. Those times can appear as the next attempt on both APIs even though the dispatcher will suppress them. The same pair cannot supply a next time for every entry in the Studio, and the standalone TUI never starts the loop that publishes it. Preview has no rule identity or handled history. `plan.md:327–332,474–493`, `state_provider.go:252–255,590–602`, `server/web_server.go:175–196,215–243`, `server/control_server.go:223–268`, `cmd/tui/main.go:65–83`.

Define the runtime next attempt after rewind or clock suppression. For the Studio and the standalone TUI, specify whether times are forecasts computed from the displayed config or runtime attempts supplied by the daemon, and label them accordingly. Test an already consumed rule after rewind, a transition into the waiting state, and the chosen standalone display. Keep AC12's expiry check tied to the resolved fire instant by adding one-time solar offsets that cross midnight in both directions.

**Disposition:** Fixed in r3. "Next attempt" (runtime, after the mark, none while waiting) and "forecast" (per entry, pure function) are separate and labelled; the standalone TUI shows forecasts; one-time sun offsets across midnight added to AC12.

#### R2-F7 — Major — Restoring editable memory leaves the file exposed to partial writes

`plan.md:316–321` and AC3 restore the editable values on a marshal or write error. The current `os.WriteFile` truncates the live path before writing, so failure after truncation can leave invalid JSON on disk. Even a successful write allows an independently triggered reload to read the file mid-write. The provider mutex covers the save, while reload reads the file directly. `config_provider.go:198–213,276–287,303–321`, `cmd/app/main.go:69–79,118–123,216–223`.

Specify atomic replacement of the config and publication of the editable snapshot only after the replacement succeeds, or define how the old file is recovered on partial failure. Extend AC3 to check disk, memory and revision after an injected write failure. Exercise a location-only revision change and a state or preview read across a generation swap to verify it uses one runtime generation.

**Disposition:** Fixed in r3. Atomic save (temp file, sync, rename, then publish in memory); AC3 injects failures at each stage and checks disk, memory and revision; generation consistency in AC12. Surfaced as Q21 because it changes every save.

#### R2-F8 — Major — Skips without a due instant have no reporting contract

Q10 and the reporting section promise a skip log for missing solar events and DST gaps, but the resolver returns no instant and the loop dispatches only instants within its window (`plan.md:63,172–179,205–220,263–267`). The loop therefore has no defined point at which to log a skip or deduplicate it. Preview has the same gap for a one-time rule on a date with no event: it has no instant from which to compute expiry, and the example 366-day note does not describe direct lookup or an eight-year yearly search. AC5, AC6 and AC12 verify absence of results but cannot verify the promised skip reporting. The existing scene logging runs only after a state or step is selected. `scene.go:295–322,378–390`.

Define when to report an absent event for an eligible anchor date and how often to log it, or revise the contract to surface absence only in preview. Specify the zero-result reason for a one-time missing event and the applicable search horizon for a recurring rule. Verify with a DST gap and a one-time solar date whose event is absent.

**Disposition:** Fixed in r3. Absent events are logged once per rule per local date by the loop; preview notes and horizons are enumerated (AC7 j, AC12).

### Outcome

Outcome: Blocking findings R2-F1, R2-F2, R2-F3, R2-F4.

Planner follow-up (2026-11-29): all 8 findings dispositioned as fixed in r3. None rejected or deferred. r3 goes to Round 3.

## Round 3

Date: 2026-11-29\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r3 @ 70136cb

### Round 2 follow-up

- **R2-F1 — Resolved.** The common close checks reach immediate and delayed nested calls, and the ticket still advances. Scenes can only call earlier scenes, which `SwKit.Close` closes first. AC9(b) covers a child waiting for its ticket. `actions.go:12–19`, `scene.go:327–347,378–400,417–446`, `swkit.go:422–431,523–533`.
- **R2-F2 — Partially resolved.** The inclusive cutoff and handed-over high-water mark fix the scan and reload cases, including late drops that were never enqueued. A pending worker can still select a rule during a rewind. See R3-F1. `cmd/app/main.go:118–152`, `scene.go:300–313,339–348`.
- **R2-F3 — Resolved.** Runtime rules target state indices and the scan has no per-rule deduplication key. The shared schedule validator rejects duplicates within one state, and AC7(i) preserves distinct hand-edited states with the same name. `scene.go:156–169,265–271`, `app/config_validate.go:341–359`.
- **R2-F4 — Resolved.** The scene checks age and plausibility at selection under `sc.mu`, before publishing the state or changing its timers. AC8 explicitly permits late application once selected and checks both forward and backward eligibility failures. `scene.go:295–320,324–348`.
- **R2-F5 — Resolved.** The guarantee and AC9 cover the scheduler and scene close. Full reload and shutdown still wait for inline `Sync` and driver close, including Wago's shared mutex. `cmd/app/main.go:125–135,370–410`, `swkit.go:494–515,523–538`, `drivers/wago_driver.go:610–612,831–843`.
- **R2-F6 — Partially resolved.** The runtime snapshot uses the mark and clears next times when the clock is implausible. Studio entries and standalone TUI have forecast sources, and AC12 covers both midnight-offset directions. The TUI label still conflates a daemon rewind with standalone mode. See R3-F2. `state_provider.go:186–194,252–255`, `cmd/app/main.go:344–352`, `cmd/tui/main.go:65–79`.
- **R2-F7 — Resolved.** Rename before editable publication closes the partial-write window for reload readers. AC3 checks disk, memory and revision on failure, and AC12 pins each read to one generation. See R3-F3 for a separate file-path compatibility issue. `config_provider.go:198–213,276–286`, `cmd/app/main.go:69–79,118–123`, `state_provider.go:176–194`.
- **R2-F8 — Resolved.** The loop logs absence when it evaluates the eligible anchor date, before scene activation needs a due instant. Preview specifies the one-time missing-event reason and recurring horizons. AC7(j) and AC12 cover both paths. `scene.go:295–322,378–390`, `server/web_server.go:175–196,215–243`.

### Findings and dispositions

#### R3-F1 — Blocking — Queued occurrences can still fire while the clock is behind the mark

Q8 and the scan suspend firing during a rewind (`plan.md:61,221–236`, AC7(e–f)). The worker checks only scheduler stop, plausibility and age (`plan.md:247–269`, AC8). If an earlier occurrence is still applying, the worker cannot take the next item. The scene call returns after its immediate steps, and selection of the next state commits the new index and cancels existing timers. `scene.go:295–320,324–348`. For example, the loop queues an 08:00 entry behind blocked work, advances the mark to 08:02, and observes a rewind to 07:59. If the earlier work finishes at the repeated 08:01, the queued entry passes the worker's checks and selects a state while the loop is suppressing that span. An old pending item can also survive a clock reset and compete with a newly queued copy.

Specify what happens to unselected entries at a rewind or implausible-clock transition. For the stated policy, invalidate them when the loop observes the transition, including an item already dequeued but awaiting selection. Keep the existing commitment for activations that have already selected. Extend AC7 or AC8 with a blocked worker that resumes within grace during the repeated span.

**Disposition:** Fixed in r4. A scheduler epoch is bumped on rewind, implausible clock and stop; queued and dequeued-but-unselected occurrences from an older epoch are dropped at selection; already-selected activations keep their commitment (AC7 k).

#### R3-F2 — Major — The daemon TUI labels a runtime next attempt as a forecast

During a short rewind the daemon publishes its next attempt after the mark alongside `"waiting: clock went back"` (`plan.md:306–311,327–333`, AC12). The same paragraph tells the TUI to use the forecast label whenever status is non-empty. The embedded daemon TUI and standalone TUI both use the same model with a state provider, and that model refreshes through `GetState`. The daemon would therefore label its actual next attempt as a forecast precisely when the mark can make the two times differ. `cmd/app/main.go:344–352`, `cmd/tui/main.go:73–79`, `ui/tui/tui.go:862–870`.

Key the forecast label to standalone mode and render the daemon's clock status independently of its next-attempt label. Cover a daemon TUI refresh during a rewind with a next attempt after the mark.

**Disposition:** Fixed in r4. The forecast label is keyed to `ScheduleForecastOnly`, set only by the standalone TUI; the daemon TUI shows the runtime next attempt and the clock status separately (AC12).

#### R3-F3 — Major — Atomic save can replace a config symlink and change file permissions

The new save renames a temporary file over the config path for every edit (`plan.md:362–370`, AC3). Both binaries accept a user-supplied `-config` path. The current save opens that path for writing, which follows a symlink and preserves the existing file's mode. A rename over a symlink replaces the link itself. A temp file's default mode can also remove an existing reader's access. The byte-only compatibility test would pass even if a daemon save split the path from the target used by a standalone editor or by deployment tooling. `cmd/app/main.go:31,69–76,203–204`, `cmd/tui/main.go:23,73–75`, `config_provider.go:276–286,303–320`.

Preserve the linked config path by replacing its resolved target in the target directory, and preserve the existing target's permission bits. Include a symlink and a non-default file mode in the save compatibility checks.

**Disposition:** Fixed in r4. The save resolves symlinks, writes the temporary file beside the resolved target with the existing permission bits and renames over the target; AC3 covers a symlinked path and mode 0600.

### Outcome

Outcome: Blocking finding R3-F1.

Planner follow-up (2026-11-29): all 3 findings dispositioned as fixed in r4. None rejected or deferred. r4 goes to Round 4.

## Round 4

Date: 2026-11-29\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r4 @ 33721e3

### Round 3 follow-up

- **R3-F1 — Resolved.** The epoch check fits in `pick` under `sc.mu`, before state publication and timer cancellation. AC7(k) covers both queued and dequeued work when the scheduler observes a rewind. `scene.go:295–320,324–348`, `plan.md:238–241,258–270,531–535`.
- **R3-F2 — Resolved.** `ScheduleForecastOnly` lets the shared TUI model label standalone forecasts and display daemon rewind status alongside the runtime next time. AC12 covers the daemon case. `cmd/tui/main.go:65–79`, `cmd/app/main.go:344–352`, `server/ssh_server.go:203–214`, `ui/tui/tui.go:862–871`, `plan.md:337–346,580–581`.
- **R3-F3 — Resolved.** Renaming over the resolved target with its existing permission bits preserves the link and target mode of the current write path. AC3 covers both. `config_provider.go:276–286,303–320`, `plan.md:375–387,499–501`.

### Findings and dispositions

#### R4-F1 — Major — Rewind detection and verification disagree with Q8

Q8 and loop step 2 reset the mark after a rewind greater than 25 h, while AC7(e–f) expects a two-day rewind to preserve the mark, including across reload (`plan.md:61,224–228,521–525`). Two ordinary 24-hour days already exceed the threshold. Step 2 also treats `now == mark` as a rewind, so an unchanged clock reading bumps the new epoch and can discard a queued occurrence that is still within grace (`plan.md:224–228,238–241,258–270`). The real reload replaces the runtime, so AC7(f) exercises the same policy through the handover. A dropped occurrence never reaches the scene's state publication or actions. `cmd/app/main.go:118–152`, `scene.go:300–320,339–348`.

Use a rewind of at most 25 h in AC7(e–f), with a previously dropped occurrence inside that span. Keep AC7(g) for the reset case. Let `now == mark` leave the epoch and rewind status as they were, and test two equal samples with work waiting for selection.

**Disposition:** Fixed in r5. AC7(e–f) use a 20-hour rewind with a dropped occurrence in the span; AC7(g) keeps the reset case with a two-day rewind; `now == mark` has no effect and is tested with work waiting for selection.

#### R4-F2 — Major — The next-attempt time omits occurrences still awaiting selection

The scheduler hands occurrences to workers, advances `mark`, and publishes the first instant strictly after it, while the API contract calls that value what the daemon will attempt next (`plan.md:229–236,252–279,316–333`). For example, the 08:00 occurrence can sit behind blocked scene work and still select at 08:03, while the UI already displays tomorrow or omits the field for a one-time rule. This is possible because an activation makes its device calls synchronously and the worker waits for that call to return before taking the next item. The state and control API project whatever the provider publishes. `scene.go:324–348`, `state_provider.go:252–255,590–602`, `server/web_server.go:215–243`, `server/control_server.go:230–268`.

Define the published time as the next occurrence the scheduler can enqueue after its last scan and label it accordingly. If the UI should show the next pending activation, give that status its own contract and cover a blocked worker with an occurrence awaiting selection in AC12.

**Disposition:** Fixed in r5. The published next attempt is the earliest occurrence still awaiting selection, else the next one after the mark; recomputed when a worker selects or drops (AC12).

#### R4-F3 — Major — The new-file mode can override a restrictive umask

The atomic-save recipe specifies mode 0644 for a new file and AC3 checks only the mode of an existing target (`plan.md:375–387,493–501`). The current `os.WriteFile(..., 0644)` applies the process umask when creating a file. The backup path explicitly allows an absent config and a provider test saves to a fresh path. Applying literal 0644 to the temporary file before renaming would make a recreated config containing `HkPin` readable to other local users under an installation's `077` umask, where the current provider creates mode 0600. `config_provider.go:276–286,303–309`, `config_provider_test.go:119–143`, `swkit.go:46`.

Specify that the new-file default is 0644 filtered by the process umask. Extend AC3 to cover creation with a restrictive umask as well as replacement of an existing file.

**Disposition:** Fixed in r5. A new config file is created with 0644 subject to the umask; AC3 covers creation under umask 077.

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-29): the 3 Major findings are dispositioned as fixed in r5; none rejected or deferred. r5 goes to a confirmation round.

## Round 5

Date: 2026-11-29\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r5 @ de84d9a

### Round 4 follow-up

- **R4-F1 — Resolved.** AC7(e–g) separates a 20-hour hold, including across reload, from a two-day reset, and equal samples leave the epoch alone. The reload handover bridges a real runtime replacement, and the epoch check fits before scene state publication. `plan.md:224–246,527–533`, `cmd/app/main.go:118–152`, `scene.go:295–320`.
- **R4-F2 — Resolved for eligible pending work.** `Next` now includes occurrences awaiting selection while immediate steps run synchronously, and AC12 exercises that queue. See R5-F1 for invalidated work. `plan.md:318–327,588–595`, `scene.go:324–348`, `state_provider.go:252–255,590–602`.
- **R4-F3 — Resolved.** First creation uses 0644 filtered by umask, matching the current write path, and AC3 checks mode 0600 under umask 077. `plan.md:385–391,500–508`, `config_provider.go:276–286,303–309`, `config_provider_test.go:119–143`.

### Findings and dispositions

#### R5-F1 — Major — The next-attempt rule can report an occurrence that the scheduler has invalidated

The pending-first rule keeps a queued or dequeued occurrence visible until a worker selects or drops it (`plan.md:318–327,588–595`). A rewind invalidates it immediately through the epoch check, but a worker blocked in the preceding activation cannot reach that check. For example, in AC7(k) the old 08:00 occurrence still wins over the first occurrence after the 08:02 mark while the worker stays blocked. The same rule can republish pending work during clock suppression if a worker recomputes the snapshot after the loop clears it. The real scene call holds the worker until immediate steps return, and both APIs project provider state directly. `plan.md:221–243,254–270,539–543,353–360`, `scene.go:324–348`, `state_provider.go:252–255,590–602`, `server/control_server.go:230–268`, `server/web_server.go:175–196,215–243`.

Give clock suppression precedence in every publication path. Exclude pending occurrences whose epoch is obsolete or whose grace has expired, even when a blocked worker has yet to drop and log them. Extend AC12 to read the published snapshot while the worker stays blocked through a rewind and a transition to an implausible clock.

**Disposition:** Fixed in r6. `Next` is evaluated at read time: clock status takes precedence, and pending occurrences count only while they would still pass eligibility (AC12).

#### R5-F2 — Major — A worker can select during a rewind before the loop observes it

Q8 says a short rewind suppresses firing until the clock passes the mark. The loop samples at intervals, and the worker checks the epoch, clock plausibility and age without checking the mark (`plan.md:61,208–210,224–243,260–270`). If the loop has reached 08:02, an 08:00 occurrence can still be waiting when the clock steps to 08:01. If the worker reaches selection before the next loop sample, all three checks pass. Selection then publishes the state and schedules its delayed steps, so a later epoch bump comes too late. AC7(k) only covers a rewind the loop observes first. `plan.md:539–543`, `scene.go:295–320,324–348`.

Make the worker compare its selection-time clock reading with a consistent view of the scheduler's mark as well as the epoch. Add a fake-clock case where the worker reaches selection before the loop's next post-rewind sample, and state that suppression depends on a clock reading that sees the rewind.

**Disposition:** Fixed in r6. Eligibility at selection also requires the clock reading not to be before the scheduler's mark; AC7(l) is the reviewer's case.

#### R5-F3 — Major — Saving through a symlink adds a target-directory permission requirement

The atomic-save recipe creates a temporary file in the symlink target's directory and renames over the target (`plan.md:381–394,500–508`). Today the backup is created beside the configured link and `os.WriteFile` opens the target in place. A deployment with a writable config target in a directory managed by another account can therefore edit successfully today if the link's directory is writable. The same save will fail when it tries to create the temporary file beside the target, even though the link and target are unchanged. The daemon runs as `swkit` in the supplied service configuration and accepts a configurable path. `config_provider.go:210–214,276–286,303–320`, `cmd/app/main.go:31,39–46,69–76,203–204`.

Record the resolved target-directory write requirement with Q21 and in the rollout guidance. Specify that the save reports the target-path error and preserves disk and memory when the directory prevents atomic replacement. Cover this case alongside the successful symlink save in AC3.

**Disposition:** Fixed in r6. The target-directory requirement is recorded in Q21 and the rollout notes; the save fails with the target path in the error and leaves disk and memory unchanged (AC3).

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-29): the 3 Major findings are dispositioned as fixed in r6; none rejected or deferred. r6 goes to a confirmation round.

## Round 6

Date: 2026-11-29\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r6 @ e5dd5c7

### Round 5 follow-up

- **R5-F1 — Resolved.** Read-time clock and eligibility checks exclude obsolete or expired pending work even while the synchronous scene call keeps the worker blocked. AC12 covers the provider and API path. `plan.md:323–334,612–621`, `scene.go:324–348`, `state_provider.go:252–255`, `server/control_server.go:230–268`, `server/web_server.go:175–196,215–243`.
- **R5-F2 — Resolved for AC7(l).** The worker's mark comparison can reject the rewound sample before selection publishes the state or changes timers. The effect on other pending work and the ordering of samples remain open in R6-F1. `plan.md:260–272,565–567`, `scene.go:295–320`.
- **R5-F3 — Resolved.** Q21 and rollout now disclose the resolved target-directory requirement, and AC3 checks the failure and preserved config. Today the backup is created beside the configured path and the live write follows the link. `plan.md:74,393–411,429–430,525–529`, `config_provider.go:210–214,276–286,303–320`.

### Findings and dispositions

#### R6-F1 — Blocking — Clock eligibility can miss an observed rewind or invent one

The worker compares its clock sample with the mark under the scheduler mutex, but only the loop changes the epoch when it sees a rewind (`plan.md:239–243,260–272`). With the mark at 08:02, a worker can see 08:01 and drop its item, then take another 08:00 item after the clock returns to exactly 08:02. If the loop still has not sampled, the epoch is unchanged and the second item passes. It can select a state during the span Q8 says to suppress until the clock passes the mark. In the other direction, the existing selection path samples the time before invoking `pick`. The loop can advance the mark between that sample and the worker's acquisition of the scheduler mutex, making an ordinary forward clock look like a rewind and dropping a valid activation. A successful `pick` commits the index and timer changes before the FIFO runs. `scene.go:295–320,324–348`.

Define how an observation of a rewind invalidates all unselected work when a worker sees it first. Order the selection-time sample and mark update so a newer mark cannot invalidate an older sample from the same forward clock. Add fake-clock cases for a worker seeing a rewind followed by a return to the mark before the loop wakes, and for the loop advancing the mark during an otherwise normal selection.

**Disposition:** Fixed in r7. All scheduling clock samples are taken under the scheduler mutex, so samples and mark updates are totally ordered; whoever first samples below the mark records the rewind and bumps the epoch, which invalidates every unselected occurrence (AC7 m).

#### R6-F2 — Major — The next-attempt read can skip due work before dispatch

The runtime contract says `Next` reports the next attempt, but with an empty queue it searches strictly after `max(now, mark)` (`plan.md:230–237,323–348`). Take AC7(b)'s 07:50 mark and an 08:00 one-time occurrence. A state poll at 08:02 before the loop wakes omits that occurrence, even though the next scan will hand it to the worker. The same window exists at the due instant before an on-time timer wake. Both HTTP routes independently call `GetState` and project the result, so the read can occur between scans. `state_provider.go:186–194,252–255,590–602`, `server/control_server.go:223–231,257–273`, `server/web_server.go:175–177,215–243`.

Include occurrences within the scan's grace window that are newer than the mark and awaiting a scan, or revise the display contract to disclose their omission. Add an AC12 read before the next scan for a one-time rule that AC7(b) will dispatch.

**Disposition:** Fixed in r7. With an empty queue the next attempt is the earliest occurrence after the mark that is not yet past its grace, so due-but-unscanned occurrences are reported (AC12).

#### R6-F3 — Major — Atomic replacement can overwrite a read-only config

The atomic saver preserves mode bits and applies to every save, while rollout promises unchanged behaviour until a schedule is configured (`plan.md:74,393–411,424–430`). Today the backup can read a mode-0444 config, but the final `os.WriteFile` requires write access to that file. The proposed rename can replace it when the directory is writable, even if the replacement keeps mode 0444. A local filesystem check reproduced the in-place write failing with `EACCES` and the rename succeeding with the mode preserved. This changes whether an editor save can modify a deliberately read-only config, including one with no schedules. `config_provider.go:210–214,276–286,303–321`.

Preserve the existing target write-access requirement or disclose the change in Q21 and rollout. Cover the chosen behavior in AC3 with an existing read-only config in a writable directory.

**Disposition:** Fixed in r7. The save keeps today's requirement that the target file itself is writable and fails otherwise (AC3).

### Outcome

Outcome: Blocking finding R6-F1.

Planner follow-up (2026-11-30): all 3 findings dispositioned as fixed in r7; none rejected or deferred. r7 goes to Round 7.

## Round 7

Date: 2026-11-29\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r7 @ 7e01ff4

### Round 6 follow-up

- **R6-F1 — Resolved for the reported rewind and forward-clock cases.** The worker samples under the scheduler mutex from `pick`, before state publication, and invalidates the old epoch when it sees the rewind first. AC7(m) covers both cases. `scene.go:295–320`, `plan.md:239–248,265–277,579–583`.
- **R6-F2 — Resolved.** `Next` includes due work in the grace window after the mark, so a provider read before dispatch can expose the 08:00 one-time entry through either API. `state_provider.go:186–194,252–255,590–602`, `server/control_server.go:223–231,257–273`, `server/web_server.go:175–177,215–243`, `plan.md:328–340,628–629`.
- **R6-F3 — Resolved.** The existing-target write check preserves the permission check made by `os.WriteFile`, and AC3 covers a mode-0444 target in a writable directory. `config_provider.go:276–286,303–321`, `plan.md:415–419,534–540`.

### Findings and dispositions

#### R7-F1 — Blocking — A worker can observe an implausible clock without preventing catch-up

Q8, Q11 and AC7(c) require a fresh baseline when the clock becomes plausible, with no replay before that baseline. The loop has that transition, but `admit` applies the rewind rule and rejects the implausible sample. The plan leaves it unclear whether the worker also enters the waiting-for-clock state (`plan.md:61,64,219–248,265–277,556–557`). A worker can sample a date before 2026 while admitting a queued 08:00 occurrence with the mark at 08:02. If the clock recovers to 08:04 before the next loop sample, the loop can treat an undispatched 08:03 rule as eligible for catch-up. That occurrence would be assigned the new epoch and could publish its state, replace pending timers and apply actions through the normal scene path. `scene.go:295–320,324–348`.

Have both scheduling paths record the waiting-for-clock transition under the scheduler mutex. Give that transition precedence over the rewind branches, invalidate unselected work, and use the first plausible sample to establish the new mark before scanning. Add a fake-clock case where only a worker observes the implausible sample and a rule due before recovery stays unfired.

**Disposition:** Fixed in r8. Loop and workers run the same `observeClock` under the scheduler mutex: an implausible sample enters the waiting state and bumps the epoch whoever sees it, and the first plausible sample afterwards sets the mark before anything is scanned (AC7 n).

#### R7-F2 — Major — Atomic replacement can change who can access an existing config

Q21 and the rollout notes disclose the target-directory requirement, and the save recipe preserves mode bits only (`plan.md:74,399–420,433–443,528–540`). The current in-place write preserves the existing file's owner and group. The replacement inherits the new file's ownership. The supplied daemon runs as `swkit`, and the config can contain `HkPin`. A local filesystem check confirmed that a mode-0640 file kept its group under an in-place write and changed groups after a same-directory replacement that copied the mode. An editor save can therefore revoke access from an existing reader or grant access to a different group, even with a schedule-free config. `config_provider.go:276–286`, `cmd/app/main.go:31,39–46`, `swkit.go:46–49`.

Specify whether atomic save will preserve the target's ownership and access controls or reject replacement when it cannot preserve them. If a documented ownership change is intended, surface it for decision in Q21 and correct the rollout promise. Extend AC3 with an existing file whose group differs from the temporary file's group.

**Disposition:** Fixed in r8. The save keeps owner, group and mode; where the daemon cannot keep them it falls back to today's in-place write with a warning (Q21; AC3).

### Outcome

Outcome: Blocking finding R7-F1.

Planner follow-up (2026-11-30): both findings dispositioned as fixed in r8; none rejected or deferred. r8 goes to Round 8.

Planner note (2026-11-30): Round 8 on r8 @ fed6ab1 has not been run. The reviewer (Codex) reached its usage limit and fell back to a different model (GPT-6-Luna), whose reply was unusable and is discarded. Last valid outcome: Round 7, blocking finding R7-F1, which r8 addresses but no reviewer has yet confirmed. Rounds 4 and 5 ended Ready for approval.

## Round 8

Date: 2026-11-29\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r8 @ fed6ab1

### Round 7 follow-up

- **R7-F1 — Resolved for AC7(n).** The shared `observeClock` records a worker's implausible sample before state selection can publish an index or change timers, and the next plausible scheduling sample sets the fresh baseline. `plan.md:239–257,274–291,598–601`, `scene.go:295–320`.
- **R7-F2 — Resolved for owner, group and mode.** R8 preserves these attributes on replacement or uses the existing in-place write path. The fallback's failure contract and preservation of file ACLs remain open in R8-F3 and R8-F4. `plan.md:408–437,554–559`, `config_provider.go:276–286`.

### Findings and dispositions

#### R8-F1 — Blocking — Reload loses the clock recovery baseline

The shared clock observer resets the mark on the first plausible sample after entering the waiting state, but reload hands over only the old mark and starts at `max(now, old mark)` (`plan.md:61,64,239–261,575–581,598–601`). Suppose the old scheduler reaches 08:02 and then observes an implausible clock. The clock recovers to 07:59 as reload starts a new generation with a rule due at 08:00. The inherited mark of 08:02 puts that generation into short-rewind suppression, so the rule is silently lost even though it is due after recovery and after reload. Reload constructs a fresh instance and starts services after swapping it into the providers. `cmd/app/main.go:118–152`.

Carry the waiting state with the mark during reload and apply the clock recovery rule before choosing the new baseline. Add a fake-clock reload case where a rule due after recovery but before the old mark is attempted, while deadlines before the replacement baseline remain suppressed.

**Disposition:** Fixed in r9. Reload hands over the waiting state together with the mark, and the new scheduler starts with `observeClock(now)` on that state (AC7 o).

#### R8-F2 — Major — A state read can report an attempt while the scheduler is waiting for the clock

The ordered rules for `Next` test the read-time sample and queued epochs, but omit the waiting state recorded by `observeClock` (`plan.md:239–257,337–354,598–601,651–657`). In AC7(n), take a provider read at 08:04, after the worker recorded an implausible sample and before the loop observes recovery. The read has a plausible time after the 08:02 mark, so step 3 can report the 08:03 occurrence that the dispatcher will skip when it sets the new baseline. Both APIs call `GetState` independently of the scheduler loop and can expose this result. `state_provider.go:186–194,252–255,590–602`, `server/web_server.go:175–177`, `server/control_server.go:223–231`.

Give the recorded waiting state precedence in runtime next-attempt reads until a scheduling sample establishes a fresh mark. Extend AC12 with a read between wall-clock recovery and the scheduler's first plausible sample.

**Disposition:** Fixed in r9. The recorded waiting state takes precedence in `Next` until a scheduling sample sets the fresh mark (AC12).

#### R8-F3 — Major — The ownership fallback contradicts the save failure guarantee

The plan says a failed in-place fallback can damage the live file and immediately promises that the file is unchanged on any failure (`plan.md:74,408–437,545–559`). The existing write can fail after truncation, and reload reads the live path directly, outside the save mutex. A SIGHUP can trigger that read during the fallback, including during a write that eventually succeeds. AC3 exercises an ownership refusal followed by a successful fallback and injects failures on the temporary-file path, leaving the fallback's disk contract unresolved. `config_provider.go:185–205,276–286`, `cmd/app/main.go:69–79,118–123,216–223`.

Choose whether ownership failure rejects the save before truncation or permits a non-atomic fallback. If the fallback stays, state its partial-write and concurrent-read consequences in Q21 and rollout, and test the documented disk, memory and revision outcomes after an injected fallback write failure.

**Disposition:** Fixed in r9. The fallback stays and is stated as non-atomic, as today; its partial-write and concurrent-read consequences are in Q21 (now user-owned) and rollout, and AC3 tests an injected fallback failure.

#### R8-F4 — Major — Atomic replacement can discard an existing file ACL

Preserving owner, group and mode does not preserve an explicit ACL, and the fallback runs only if copying those attributes fails (`plan.md:428–437,554–559`). The current `os.WriteFile` updates the existing inode, and the standalone TUI accepts a configurable path and uses the same provider. A macOS temporary-file check kept an explicit ACL on an in-place write and lost it on same-directory replacement with identical owner, group and mode. An editor save can therefore revoke an existing ACL grant or remove an ACL restriction even when the new ownership check succeeds. `config_provider.go:276–286`, `cmd/tui/main.go:23,73–79`.

Preserve the target's file ACL where supported, or handle an ACL that cannot be preserved under the same explicit policy as an ownership failure. Exercise a save against an ACL-bearing file on a supported platform.

**Disposition:** Fixed in r9. On Linux extended attributes (including POSIX ACLs) are copied, with the in-place fallback when that fails or the file has several hard links; other systems always write in place (Q21; AC3).

### Outcome

Outcome: Blocking finding R8-F1.

Planner follow-up (2026-11-30): all four findings dispositioned as fixed in r9; none rejected or deferred. r9 goes to Round 9.

## Round 9

Date: 2026-11-30\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r9 @ 511a2fd

### Round 8 follow-up

- **R8-F1 — Resolved.** Passing the recorded waiting state across runtime replacement lets the first plausible sample establish the new baseline even below the old mark. AC7(o) checks attempts on both sides of that baseline. `plan.md:259–268,640–643`, `cmd/app/main.go:118–152`.
- **R8-F2 — Resolved.** A read in either API can race with the recovery sample, and `Next` now honors the recorded waiting state until that sample arrives. AC12 checks the intervening read. `plan.md:344–353,699–701`, `state_provider.go:186–194,252–255`, `server/web_server.go:175–177`, `server/control_server.go:223–231`.
- **R8-F3 — Resolved.** Q21 discloses partial writes and independent SIGHUP reads on the in-place path, and AC3 checks that a failed fallback leaves memory and revision unchanged and keeps the backup. `plan.md:74,455–464,590–593`, `config_provider.go:185–205,276–286,303–321`, `cmd/app/main.go:69–79,118–123,216–223`.
- **R8-F4 — Resolved for loss of an explicit ACL.** Copying a source ACL or retaining the inode on fallback preserves that ACL. A replacement can also inherit access that the source lacks. See R9-F1. `plan.md:445–454,593–597`, `config_provider.go:276–286`, `cmd/tui/main.go:73–79`.

### Findings and dispositions

#### R9-F1 — Blocking — Atomic save can give a new reader access to an existing config

The save recipe creates a temporary inode in the target directory and copies the source's extended attributes onto it (`plan.md:419–429,439–454`). On Linux that inode can inherit its own access ACL from a directory default ACL. Take an existing mode-0640 config with no extended ACL and a directory default ACL that grants a named user outside the config's group read access. The source's attribute list has no ACL entry. The inherited named grant can stay effective with mode 0640 because the group mode bits correspond to the ACL mask. After rename that user can read the live config, including `HkPin`. The current `os.WriteFile` updates the existing inode and preserves its access controls. `config_provider.go:276–286`, `swkit.go:46–49`. [Linux acl(5)](https://man7.org/linux/man-pages/man5/acl.5.html#OBJECT_CREATION_AND_DEFAULT_ACLs)

Require private staging and matching access controls before replacement, including removing an inherited access ACL when the source has none. Use Q21's in-place fallback if the saver cannot preserve the source's access controls. Extend AC3 to verify effective access with an explicit source ACL and with an ACL-free source in a directory whose default ACL would give another user access.

**Disposition:** Resolved in r10 by removing atomic replacement from this change (Q21, user-owned): the save stays the in-place write of today, so access to the file cannot change; only the publish order is fixed. The limit R2-F7 raised (a damaged file after a failed write, a reload reading a partial file) is stated in Q21 with its recovery path, the backup.

#### R9-F2 — Major — A large clock correction can hide the actual next attempt

`Next` searches after the old mark for every plausible read below it (`plan.md:344–365,683–685`). The dispatcher resets that mark on its first sample more than 25 hours behind it (`plan.md:224–229,243–251`). For example, with the mark at November 30 08:02, a read at November 28 07:59 before the loop wakes omits a one-time rule due on November 28 at 08:00. The loop can sample at 07:59, reset the mark and attempt that rule on time. Both HTTP handlers can take this read independently, through the provider's scene projection. `state_provider.go:186–194,252–255,590–602`, `server/web_server.go:175–177,215–243`, `server/control_server.go:223–231,257–268`.

Limit the after-old-mark forecast to short rewinds. While a large correction awaits a scheduling sample, report that the next attempt is unavailable until the baseline is reset. Add an AC12 read before and after the reset.

**Disposition:** Fixed in r10. Behind the mark by more than 25 h, `Next` reports no next attempt with a clock-corrected status until the scheduler resets its baseline (AC12).

#### R9-F3 — Major — The symlink permission requirement conflicts with the in-place fallback

Q21 and rollout say that a symlinked config save fails when the daemon cannot write the target directory. The same plan says that every non-Linux save writes in place as today, and that a hard-linked Linux target also uses the in-place path (`plan.md:74,430–438,445–454,482–487,582–597`). Today a write through the link can succeed when the target file and the directory beside the configured link are writable, even if the target's directory is read-only to the process. The standalone TUI accepts the configured path and uses the same provider. `config_provider.go:210–214,276–286,303–320`, `cmd/tui/main.go:23,73–79`.

State whether the directory requirement applies only to replacement or also gates in-place saves. Align Q21, rollout and AC3 with that choice. If fallback keeps today's permissions, cover an in-place save through the link as well as a replacement that fails on the target directory.

**Disposition:** Resolved in r10 with R9-F1: there is no replacement path and no new directory requirement; a save through a symlink behaves as today (AC3).

### Outcome

Outcome: Blocking finding R9-F1.

Planner follow-up (2026-11-30): R9-F2 fixed in r10; R9-F1 and R9-F3 resolved by taking atomic save out of scope, which reopens the residual limit of R2-F7 as a stated, user-owned limit (Q21). None rejected or deferred. r10 goes to Round 10.

## Round 10

Date: 2026-11-30\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r10 @ 0afd2fa

### Round 9 follow-up

- **R9-F1 — Resolved.** R10 retains the existing in-place write, preserving the live file's inode and avoiding inherited ACLs from a replacement file. `plan.md:74,422–437,545–554`, `config_provider.go:276–286`.
- **R9-F2 — Resolved for the next attempt.** The provider read now returns no next attempt until a correction of more than 25 h is sampled, and AC12 checks the result on both sides of the reset. The status field still needs to match this behavior (R10-F3). `plan.md:344–356,658–661`, `state_provider.go:186–194,252–255`, `server/web_server.go:175–180`, `server/control_server.go:223–231`.
- **R9-F3 — Resolved.** The in-place write follows the configured symlink, while the backup remains beside the configured path. This keeps the existing target-directory permission behavior for both binaries. `plan.md:431–437,550–554`, `config_provider.go:210–214,276–286,303–320`, `cmd/tui/main.go:73–79`.

### Findings and dispositions

#### R10-F1 — Major — Scheduler cancellation leaves a window for queued work to select

The worker's admission rule lists the clock state, epoch and age, with `stopped` appearing only as a drop reason. The scene's close check covers a later boundary (`plan.md:202–206,239–268,275–298,309–332,622–631`). On reload the daemon cancels services and waits for the ticker before calling `SwKit.Close`, which is what closes the scenes. During that wait, a worker with an eligible occurrence already dequeued can still pass the listed checks and publish a state, replace its timers and start device steps. The state provider also keeps serving the old generation during teardown and starts serving the replacement before `startServices`, so checking only the clock and queues can expose an attempt even when dispatch is stopped or its new baseline is still unset. `cmd/app/main.go:125–152,370–409`, `swkit.go:523–529`, `scene.go:295–320,339–348`, `state_provider.go:176–194`.

Define when a generation starts admitting and reporting attempts, and make service cancellation invalidate unselected work before the ticker wait. Check the stop state at selection before `observeClock` so an old worker cannot alter the clock state used for handover. Suppress `Next` until the new baseline is initialized and after the old scheduler stops. Exercise a dequeued occurrence after cancellation while ticker shutdown holds `Scene.Close` back.

**Disposition:** Fixed in r11. The scheduler has explicit phases; `StopScheduler` is the first step of reload and shutdown and returns the clock state; outside the running phase `admit` drops before sampling and `Next` reports `"not running"` (AC7 p, AC12).

#### R10-F2 — Major — A retry can overwrite the backup needed for recovery

Q21 and the save contract rely on the backup for recovery after a partial write. AC3 checks a single injected write failure, and rollout points users to a timestamped backup on every save (`plan.md:74,422–437,457–462,545–554`). The existing backup name has one-second resolution and `os.Create` truncates an existing destination. If a write damages the live file and a retry uses the same timestamp, the retry backs up that damaged file over the intact copy. The unchanged revision allows the same request to retry through the normal save path. A same-timestamp file check reproduced the overwrite. `config_provider.go:198–214,276–286,303–321`, `server/config_edit.go:127–135`.

Either preserve distinct backups on timestamp collisions and verify an injected partial write followed by a retry, or state the collision limit in Q21 and the recovery guidance so the user can assess the retained save behavior. Rollback guidance also needs to account for the backup behavior of old binaries.

**Disposition:** Fixed in r11. Backups are created exclusively and never overwritten; the old-binary limit is in the rollout notes (AC3).

#### R10-F3 — Minor — The status contract omits the clock-correction state

`Next` and AC12 require a clock-corrected status with no next attempt before the scheduler samples a rewind of more than 25 h. The `app.AppState.ScheduleStatus` values only cover the normal, implausible-clock, short-rewind and standalone states. The diagnostics handler builds a typed response from the provider snapshot, so the documented states leave its `schedule_status` value for the new branch undefined. `plan.md:344–356,384–401,658–663`, `app/state.go:9–17`, `server/web_server.go:175–204`.

Specify the `ScheduleStatus` value for a correction awaiting a scheduler sample, or explicitly reuse the rewind value. Align AC12 and the diagnostics response contract with that choice.

**Disposition:** Fixed in r11. The rewind status value is reused for a correction awaiting a scheduler sample (AC12).

#### R10-F4 — Minor — One-time expiry conflicts with grace and clock correction

The config section says a one-time entry with a past fire instant never fires. The runtime rules allow grace after the due time and can make the instant future again after a large clock correction. AC12 explicitly expects both a due 08:00 one-time entry at 08:02 and a November 28 entry after resetting a November 30 mark. The scene path publishes the state and replaces timers whenever selection succeeds, so treating an expired forecast as permanent runtime expiry would suppress real activations. `plan.md:125–127,190–192,224–234,281–298,378–380,650–661`, `scene.go:295–320`.

Define expiry as a property of the forecast at the time of the read. Apply the baseline, rewind and grace rules to one-time entries as to other entries.

**Disposition:** Fixed in r11. Expiry is a property of the forecast at read time only; one-time entries follow the same runtime rules as others (AC7 q).

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-30): all four findings dispositioned as fixed in r11; none rejected or deferred.

## Round 11

Date: 2026-11-30\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r11 @ 98e34a8

### Round 10 follow-up

- **R10-F1 — Partially resolved.** Stopping before the ticker wait rejects workers that have yet to enter admission and prevents those workers from changing the handover clock state. The gap between successful admission and scene publication remains (R11-F1). `plan.md:207–221,296–314,628–631`, `cmd/app/main.go:125–134,370–410`, `scene.go:300–320`.
- **R10-F2 — Resolved.** Exclusive creation with a suffix preserves the intact backup when a same-second retry backs up a damaged file. AC3 covers that retry, and rollout records the older binary's overwrite behavior. `plan.md:451–456,481–484,574–585`, `config_provider.go:210–214,282–286,303–321`.
- **R10-F3 — Resolved.** Corrections greater than 25 hours return `"waiting: clock went back"` until sampled. The same value is listed for the diagnostics projection and checked in AC12. `plan.md:365–374,402–421,695–699`, `app/state.go:9–17`, `server/web_server.go:175–204`.
- **R10-F4 — Resolved.** Expiry applies to the forecast only. The runtime resolves the one-time date directly and uses the common scan and selection rules. AC7(q) checks a late one-time attempt that can reach the existing scene activation path. `plan.md:125–132,185–197,245–251,632–633`, `scene.go:265–272,300–320`.

### Findings and dispositions

#### R11-F1 — Major — Stop can return before an admitted occurrence selects its state

The lifecycle promises that nothing selects during the ticker wait, while the worker takes the scheduler mutex in `admit` inside `sc.mu` (`plan.md:207–219,296–321`). The existing activation calls `pick` first, then assigns `sc.current`, replaces the timers and takes a ticket under the scene mutex. `StopScheduler` takes only the scheduler mutex. If `admit` releases that mutex before returning to the scene commit, stop can return in between. The scene can still publish the new state, replace timers and issue device calls while reload waits for the ticker and before `Scene.Close`. AC7(p) covers an occurrence that reaches admission after stop, so it can pass with this gap intact. `scene.go:295–320,324–348,417–422`, `cmd/app/main.go:125–134`, `swkit.go:523–533`, `plan.md:628–631`.

Order stop and the scene's selection commit under the scheduler mutex, with the existing scene-before-scheduler lock order and release before FIFO waits and driver calls. Verify the overlap by pausing an eligible worker between its decision and state publication, then racing stop against the commit.

**Disposition:** Fixed in r12. An admitted occurrence keeps the scheduler mutex until the scene has committed its selection, so `StopScheduler` returns before the admission or after the commit (AC7 r).

#### R11-F2 — Minor — An implausible first sample has two conflicting statuses

The scheduler becomes running when its first observation sets the baseline, but an implausible observation enters waiting without setting a fresh baseline. In that case `Next` gives the not-started phase precedence and returns `"not running"` until the first plausible sample. Q11 and AC11 require `"waiting for clock"` during that interval. Reload exposes the new generation to the provider before starting its services, so the phase distinction also applies to a reload that inherits the waiting state. `plan.md:64,207–221,254–283,360–374,673–676`, `cmd/app/main.go:143–152`, `state_provider.go:176–194`, `server/web_server.go:175–204`.

Enter the running phase after the first observation records either a baseline or the waiting state. Check that a read before start says `"not running"` and that a read after an implausible first sample says `"waiting for clock"`, including after a reload that inherits waiting.

**Disposition:** Fixed in r12. The running phase starts once the first observation has recorded a baseline or the waiting state (AC12).

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-30): both findings dispositioned as fixed in r12; none rejected or deferred. Round 11 reviewed r11 and found no blocking finding. r12 differs from r11 only by the fixes for that round's findings and has not had a review round of its own.

## Round 12

Date: 2026-11-30\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r13 @ 0d8fbd7

### Round 11 follow-up

- **R11-F1 — Resolved.** Holding the scheduler mutex from admission through the scene's `sc.mu` commit orders stop before selection or after publication, timer replacement and ticket allocation. The FIFO and driver calls follow both locks. AC7(r) covers the overlap before the reload's ticker wait. `plan.md:213–222,298–307,657–659`, `scene.go:295–348`, `cmd/app/main.go:125–134`.
- **R11-F2 — Resolved.** The first observation puts the generation in the running phase after recording either a baseline or the waiting state. AC12 distinguishes a provider read before service start from a read after an implausible first sample, including on reload. `plan.md:207–222,276–282,380–389,725–728`, `cmd/app/main.go:143–152`, `state_provider.go:176–194`, `server/web_server.go:175–204`.

### Findings and dispositions

#### R12-F1 — Major — A blocked scene can leave scheduled attempts and drops unlogged

The D2 reporting table and AC17 require one outcome line for every handed-over occurrence, while the worker calls the scene synchronously and teardown leaves workers unjoined (`plan.md:292–296,324–356,358–373,752–755`). The scene publishes its state before it waits for its FIFO and calls devices. If either wait never returns, the selected occurrence produces no scheduler line under a completion-only rule. A second occurrence queued behind it also cannot reach the stopped check or emit its drop line, even after the scheduler stops. The current scene's debug message lacks the schedule entry and due time. Also, a Wago output write error can be discarded by `Light.SetValue` without a failure log, so some unreturned errors are invisible to both the scheduler and device logs. `scene.go:300–348`, `state_provider.go:613–620`, `cmd/app/main.go:370–412`, `actions.go:12–19`, `light.go:140–143`, `drivers/wago_driver.go:831–843`.

Define the record for a selected attempt before the FIFO wait, and emit the completion result if the call returns. Account for queued drops at stop without waiting for a blocked worker, with one owner for each drop. Make AC17 exercise a blocked scene and stop with work still queued. Clarify that Q19 permits a device error to go unreported when the underlying path discards it.

**Disposition:** Fixed in r14. The selected line is logged at selection, a returned error adds a Warn line, and `StopScheduler` logs what is still queued; the plan states that a device path can discard an error unseen (AC17).

#### R12-F2 — Major — Control clients can receive a state acknowledgement for a closed scene

Q20 makes a closed scene return a pre-selection error (`plan.md:73,333–350,685–694`). The control provider releases its lock before calling a resolved scene, so reload can close that scene between lookup and activation. `ToggleDevice` assumes every `ToggleState` error follows a successful selection and returns the index as authoritative. The existing pre-selection error path in `activate` returns index 0. The same provider's `SetDevice` calls the void `SetValue` and returns the requested value regardless of whether the closed scene accepted it. Both become successful HTTP responses even though the old scene selected nothing. `cmd/app/main.go:125–152`, `swkit.go:523–533`, `scene.go:295–309,417–422,435–447`, `state_provider.go:625–627,639–658,673–696`, `server/control_server.go:310–321,355–367`.

Include the control provider in Q20's wiring. Return a control error without a selected-state acknowledgement when a scene rejects selection because it is closed. Preserve the existing acknowledgement for a selection with a subsequent step error, and exercise both paths through the provider.

**Disposition:** Fixed in r14. The control provider returns an error without acknowledgement for a closed scene (AC9 c).

#### R12-F3 — Minor — A next-attempt read can mistake a newer mark for a clock rewind

`Next(scene, now)` receives a clock sample and compares it with `mark` under the scheduler mutex (`plan.md:380–401,703–728`). If the caller samples at 07:59:59 and the loop queues an 08:00 occurrence and advances `mark` before `Next` acquires the mutex, the read reports a rewind and skips the still-eligible queued occurrence. The provider already takes a snapshot timestamp before reading drivers and devices, so reusing that timestamp would widen the gap. Both HTTP handlers can expose the incorrect next attempt, and diagnostics can display the false rewind status. `state_provider.go:186–212,226–255`, `server/control_server.go:223–231,257–268`, `server/web_server.go:175–204,215–243`.

Take the read-only clock sample under the same mutex as the mark and queue snapshot. Exercise a read that overlaps a normally advancing scan, with the newly queued item still awaiting selection.

**Disposition:** Fixed in r14. `Next` samples the clock under the scheduler mutex (AC12).

#### R12-F4 — Minor — Presto can show an old scheduled change while its first poll after wake is pending

The D1 display hides stale schedule data, but the UI table and AC18 omit Presto's wake state (`plan.md:485–495,756–760`). Polling pauses while the screen is off. Wake calls `resume()` and immediately repaints from the cached snapshot, which `freshness()` now reports as `connecting` / `Updating…` regardless of age. A check for the `stale` state alone therefore shows the old schedule line if a scene detail is open, even if the occurrence fired during sleep. A check using the existing model reproduced the status change with the same old snapshot. `presto/src/app.py:185–200,497–512`, `presto/src/model.py:594–616`, `presto/src/ui.py:345–353,986–1009,1055–1072`.

Hide the schedule line while a resumed panel awaits a fresh snapshot, along with the stale and missing-field cases. Add a resume case to AC18 with a cached occurrence that passed while polling was paused.

**Disposition:** Fixed in r14. The Presto line is hidden whenever the snapshot is not live, including after wake (AC18).

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-30): all four findings dispositioned as fixed in r14; none rejected or deferred. Round 12 reviewed r13 and found no blocking finding. r14 differs from r13 only by the fixes for that round's findings and has not had a review round of its own.

## Round 13

Date: 2026-11-30\
Planner: Claude Fable 5.2\
Reviewer: gpt-6.2-sol\
Plan revision: r14 @ f2cfd2f

### Round 12 follow-up

- **R12-F1 — Resolved for blocked activations and items still in the queue.** The selection log precedes the FIFO wait, stop logs the queued drops, and r14 accurately describes the Wago write error that the light path discards. The dequeued shutdown case remains in R13-F1. `plan.md:364–385,772–778`, `scene.go:300–348`, `actions.go:12–19`, `light.go:140–143`, `drivers/wago_driver.go:831–843`.
- **R12-F2 — Resolved.** The closed-scene error comes from the pre-selection path, and both provider actions return it through the existing HTTP error branch while preserving acknowledgement after a selection. `plan.md:333–345,705–709`, `scene.go:295–309,339–348,435–447`, `state_provider.go:625–658,673–696`, `server/control_server.go:310–321,355–367`.
- **R12-F3 — Resolved.** `Next` samples under the scheduler mutex and AC12 covers the overlapping scan. The provider's earlier snapshot timestamp is independent of that sample. `plan.md:392–415,738–741`, `state_provider.go:186–212,226–255`, `server/control_server.go:223–231`, `server/web_server.go:175–182`.
- **R12-F4 — Resolved for the initial wake repaint.** The live-only rule hides the cached line when `resume()` sets `connecting` before repaint. A poll already in flight can clear that gate before a post-wake poll returns (R13-F2). `plan.md:508,779–785`, `presto/src/app.py:185–196,497–512`, `presto/src/model.py:574–616`, `presto/src/ui.py:345–353`.

### Findings and dispositions

#### R13-F1 — Major — Shutdown can exit before a dequeued drop is logged

The reporting table promises a log for every handed-over occurrence, but stop drains only the queues and leaves an item already taken by a worker to that worker. Pause a worker just after dequeue, then shut down with an idle ticker and drivers. The shutdown paths can finish and return while the worker is still paused before its scene call reaches admission. The occurrence was removed from the queue, selected no state and can disappear from the audit log. AC17 covers a second item still in the queue, which the stop path can account for. `plan.md:207–222,292–306,364–379,772–778`, `scene.go:295–309`, `cmd/app/main.go:370–412`, `swkit.go:523–540`.

Have stop account for all unselected occurrences, including any taken by a worker, with ownership ordered against selection and drop reporting so each item is logged once. Pause a worker after dequeue in AC17 and assert that its drop is logged before shutdown can return, with no duplicate after release.

**Disposition:** Fixed in r15. `StopScheduler` logs every unselected occurrence, queued or in a worker's hand, before it returns; the worker then logs nothing (AC17).

#### R13-F2 — Minor — A poll started before wake can restore an old schedule line

The live-only display rule assumes that a live snapshot after wake came from a fresh poll. The polling loop checks `asleep` before starting a request, and sleep leaves an in-flight request running. On wake, `resume()` sets the gate, but `Model.poll()` clears it on receiving any successful response. A held response carrying the pre-sleep schedule reproduced the transition from `connecting` to `live` in the current model. If its schedule fields changed since the cached snapshot, the scene detail is repainted and can show an occurrence that already fired. An identical response also leaves the model version unchanged, and the UI's `connecting` to `live` transition invalidates only the header when the status text is unchanged. `plan.md:508,779–785`, `presto/src/app.py:172–196,497–512`, `presto/src/model.py:518–540,566–616`, `presto/src/ui.py:355–366,414–425`.

Keep the schedule line gated until a successful poll started after wake and invalidate the scene detail when that gate changes. Extend AC18 with an in-flight pre-wake response and a fresh response whose device fields are unchanged.

**Disposition:** Fixed in r15. The Presto line stays hidden until a successful poll started after the wake, and the detail screen is repainted when that gate opens (AC18).

### Outcome

Outcome: Ready for approval

Planner follow-up (2026-11-30): both findings dispositioned as fixed in r15; none rejected or deferred. Round 13 reviewed r14 and found no blocking finding. r15 differs from r14 only by the fixes for that round's findings and has not had a review round of its own.

## Decisions

- **D1 (user, 2026-11-30, plan r12 @ 56e9f3c) — Q13.** "add info regarding scheduled runs on Presto as well". Source: user message in the planning conversation, 2026-11-30, answering the approval request for r12 @ 56e9f3c. Applied in r13: the Presto scene detail screen shows the next scheduled change (UI table, step 12, AC18).
- **D2 (user, 2026-11-30, plan r12 @ 56e9f3c) — Q15.** "confirmed, but something should be logged - I assume scheduled try is logged, success/fail as well". Source: user message in the planning conversation, 2026-11-30, answering the approval request for r12 @ 56e9f3c. Applied in r13: the reporting rule now states one log line per occurrence with level and content (AC17).
  Planner's note (not the user's words): "fail" is limited to errors the scene path returns; device types that swallow a failed driver write log it themselves (Q19, accepted in D3).
- **D3 (user, 2026-11-30, plan r12 @ 56e9f3c) — all other topics.** "Q-all other defaults confirmed": the defaults of Q1 to Q4, Q6 to Q12 and Q16 to Q21 as listed in the approval request. Source: user message in the planning conversation, 2026-11-30, answering the approval request for r12 @ 56e9f3c.
  This records decisions on the open topics. It is not recorded as approval to implement: the message did not name a revision to implement, and r13 is newer than the revision it answered.
- **D4 (user, 2026-11-30, plan r14 @ 1a4b274).** "OK", in reply to the planner's summary of how r14 applies D1 and D2 (Presto line; log lines and levels; the limit that a device path can discard a failed write unseen). Source: user message in the planning conversation, 2026-11-30. The same message asked for one more review round before implementation; it is not recorded as approval to implement.
- **D5 (user, 2026-11-30) — approval.** Plan r15 @ 57b3b88 approved for implementation, full scope. Source: user message in the planning conversation, 2026-11-30: "approve CHG-001 R13 and CHG-002 R15 / Proceed with implementation." The same message authorised pushing the change records and asked for implementation by orchestrated coding and reviewing agents (Claude), with Codex reviewing larger parts. All open topics were already resolved by earlier decisions. Known at approval and stated in the request: r15 applies the last review round's non-blocking findings and has not had a review round of its own.
