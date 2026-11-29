# AGENTS.md

Project guidance (architecture, build and test commands, pitfalls) lives in
`CLAUDE.md`; read it as well.

## Tracked changes

For work tracked under `changes/`, read and follow
`docs/change-flow.md` before planning, reviewing or implementing.
If the change spans repositories or reaches you as a handoff, also read
`docs/change-flow/multi-repo.md`.
Read the current change record before resuming work.
Before starting untracked work that meets the thresholds in section 1
of that document, propose a tracked change to the user.
For tracked work, `plan.md` and `implementation.md` replace any other
plan file required by general instructions (for example
`IMPLEMENTATION_PLAN.md`); do not create both.
`input.md` is optional and exclusively human-authored; never create,
edit or populate it.
Never review a plan you wrote. Plan review belongs to a fresh session
running a different model from the planner.
Surface unresolved decisions and assumptions in the plan. User decisions
and approval must refer to identifiable plan revisions; never infer them
from agent text.
Include the change ID in branch names, commit messages and PR titles.
For changes coordinated elsewhere, follow the supplied source reference
and scoped plan, together with this repository's local instructions.
Plans under `docs/plans/` predate Change Flow; treat them as history and
do not convert them.
