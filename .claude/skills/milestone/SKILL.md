---
name: milestone
description: Use when starting, continuing or finishing work on a yotto milestone (M0–M8), e.g. "mach mit M2 weiter", "implementier den Scanner aus M1", "wie weit sind wir mit M5". Covers reading the plan, picking tasks, keeping MILESTONE.md checklists current and committing.
---

# Working on a yotto milestone

1. Read `docs/PLAN.md` (at least the sections touched by the task) and `docs/milestones/<M>/MILESTONE.md`.
   If the task touches legacy compatibility (cache, order files, TVC JSON, yt-dlp flags), read the matching
   file in `docs/reference/` first; those formats must stay byte-compatible.
2. Check that the milestone's dependencies are done (status line at the top of each MILESTONE.md). If not, say so
   before starting.
3. Open questions in `docs/PLAN.md` §8 that block the task: ask the user instead of guessing.
4. Work in small vertical slices (migration → repo → service → handler → templ → TS/CSS). After each slice:
   `make build`, run the relevant tests, and for UI changes look at the page (`make run` + browser, phone width too).
5. Tick the finished checkboxes in MILESTONE.md and update its status line (`offen` → `in Arbeit` → `fertig`).
   If the implementation deviates from the plan, update PLAN.md in the same commit.
6. Commit on the current branch with a short message naming the milestone, e.g. `M1: incremental library scanner`.
7. When a milestone is finished, check its acceptance criteria one by one and report which ones are verified
   and which could not be verified (e.g. need production data).
