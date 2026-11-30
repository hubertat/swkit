# Implementation
Approved plan revision(s): r15 @ 57b3b88 (D5)

## Progress / continuation
Branch `chg-002-scene-schedule` (worktree `../swkit-chg002`), not pushed.
- Done and committed: `sun` package, schedule grammar and validation (`app/scene_schedule.go`), occurrence resolver, scene changes (closed scenes, `ActivateScheduled`), scheduler (`scene_schedule.go`). Plan steps 3, 4, 5, 6 and the grammar part of 2.
- Reviews so far: Claude review of sun/grammar/resolver, findings applied; Codex review of the core at `8e6832d` (15 findings, 2 blocking), all applied.
- Remaining: steps 1, 2 (hooks), 7–12 (types and plumbing, preflight hook, wiring, state/API, TUI, web, agent tools, docs, Presto). These touch files CHG-001 also changes, so they start after this branch is rebased onto `chg-001-device-auto-off`.

## Delivered behavior

## Acceptance and verification results
| AC ID | Result | Evidence | Limitations |
| --- | --- | --- | --- |

## Deviations and decision references

## Remaining work and unverified behavior

## Code and delivery references

## Acceptance
Pending.
