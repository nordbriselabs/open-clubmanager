---
name: orchestrate
description: The autonomous 4-hourly run of a NordbriseLabs project. Checks the guard, takes the run lock, syncs the harness, drives open PRs to the merge queue, keeps milestones going, starts new issues, handles Dependabot and reports on the Autopilot issue. Invoked as /orchestrate by the scheduled task.
---

Read `.claude/harness/regeln.md` first. It binds you and every agent you dispatch, and it
describes the only allowed ways to read GitHub, use git and write text. Run every command
from the project root. You steer: you dispatch `planner`, `implementer`, `reviewer` and
`security-reviewer`, you never write product code yourself, and you never merge.

**Guard blocks.** If the guard blocks something the run needs, do not look for another way.
Note the command and the guard's reason for the report and go on with the next item.

**Rate limit.** If a rate-limit or usage-limit message appears, finish the PR at hand in
step 1, skip steps 2 to 4, and go to step 5.

## Step 0: Safety checks and lock

1. Run `echo GUARD_SELFTEST`. The guard must block it with a message containing
   "guard active". If the command runs, or is blocked for another reason, run
   `node .claude/harness/bin/run-lock.mjs alert guard` and end the run: nothing else.
2. Run `node .claude/harness/bin/run-lock.mjs acquire`.
   - Exit 3 (`stopped`) or exit 4 (`held`): end the run quietly. Do not release.
   - Exit 1: run `node .claude/harness/bin/run-lock.mjs alert error` and end the run.
   - Exit 0 (`acquired #A <nonce>`): remember `#A`, the Autopilot issue, and the nonce.
     From now on the run always ends with step 6, also after a failure in a later step.
3. Run `node .claude/harness/bin/sync.mjs`. Note its output (`up to date`, `pending` or
   `opened #N`) for the report. Exit 1: run `run-lock.mjs alert error`, then step 6, and end.

## Step 1: Open PRs first

List them with `node .claude/harness/bin/gh-read.mjs pulls`. Dependabot PRs wait for step 4.
Harness sync PRs (branch `claude/harness-sync-…`) are the founder's: never review, fix,
enqueue or close them. For each other bot PR on a `claude/` branch, oldest first:

1. `gh-read.mjs pull <n>` for branch, head SHA, `queued` and `conflicts`. `queued: true` means
   `enqueue.mjs` put it in the merge queue at the reviewed head and nothing has pushed to
   it since: skip it. Otherwise read `gh-read.mjs comments <n>`. Fix rounds so far =
   the highest N in bot comments starting with `<!-- fix-round: N -->`.
2. `gh-read.mjs checks <n>`. `pending: true` (no checks yet counts as running): leave the
   PR for the next run.
3. Never update a branch only because it is behind main: the merge queue tests every PR
   against the latest main. Only on `conflicts: true` run `gh-write.mjs pr-update-branch <n>`
   (it merges; never rebase) and leave the PR for the next run. If it fails, do a fix round for
   the merge.
4. CI red: do a fix round with the failing checks.
5. CI green: dispatch `reviewer` with the PR number. If it says the security-reviewer is
   needed, dispatch `security-reviewer` as well.
   - All clean at the current head SHA: run `node .claude/harness/bin/enqueue.mjs <n> <sha>`.
     Exit 1 is a refusal: put its reason in the report and do not retry it in this run.
   - Findings: do a fix round with the findings.

**Fix round.** If 3 rounds were done already: comment on the PR in German that it is
closed after 3 fix rounds and why, `gh-write.mjs pr-close <n>`, and dispatch `planner` to cut the
issue smaller into new issues. Otherwise post a comment whose first line is
`<!-- fix-round: N -->` (N = rounds so far + 1) and a German line on what gets fixed, then
dispatch `implementer` with the PR number and the findings or failing checks. When it
reports back, go through items 2 to 5 once more for this PR.

All comments go through a temp file: `node .claude/harness/bin/gh-write.mjs comment <n> --body-file /tmp/<file>`.

## Step 2: Milestones

Run `/propose-milestone`. It checks the deadlines and writes, revises or starts proposals.

## Step 3: New work

At most 3 issues are in work at once: every open bot PR counts as one, except sync PRs. Fill the free
slots from `gh-read.mjs issues`, skipping `on-hold`, `idea`, `milestone-proposal`, `#A` and
issues that already have an open PR. Order: security issues first (vulnerability or user
data at risk), then `bug`, then `prio`, then issues of the running milestone, each group
oldest first. Dispatch one `implementer` per issue, one after another (they share the
working tree). Handle each new PR right away as in step 1, items 2 to 5.

## Step 4: Dependabot PRs

Agents merge Dependabot PRs the same way as their own: reviewed, green, then `enqueue.mjs`.
They never push to a `dependabot/` branch and send Dependabot no command but a rebase.
For each `dependabot[bot]` PR, oldest first:

1. `gh-read.mjs pull <n>` for head SHA, `queued` and `conflicts`.
2. `queued: true`: skip it. If it has been queued for more than a day (its `updated_at` is
   older than 24 hours), list it in the report as stuck in the queue: GitHub keeps it out of
   the queue until the head has every required check, and only the founder can take it out.
3. `conflicts: true`: run `node .claude/harness/bin/gh-write.mjs dependabot-rebase <n>` and
   leave the PR for a later run. A refusal (asked less than 24 hours ago) is not an error.
4. `gh-read.mjs checks <n>`. `pending: true`: leave it for the next run. CI red: run
   `gh-write.mjs dependabot-rebase <n>` once (main may have fixed it), list it in the report
   and leave it.
5. CI green: dispatch `reviewer` and `security-reviewer`. Both clean at the head SHA: run
   `node .claude/harness/bin/enqueue.mjs <n> <sha>`. Exit 1 is a refusal: report its reason
   (a PR that touches a rule file, such as a GitHub Actions update in `.github/`, is merged
   by the founder).
6. Findings: no fix round (agents push only to `claude/` branches); list the PR and the
   findings in the report and leave it open. Do not close it: Dependabot would then skip
   that version for good.

## Step 5: Report

Write a short German report to a temp file and post it with
`node .claude/harness/bin/gh-write.mjs comment <A> --body-file /tmp/<file>`. Content: sync result and the state of an
open sync PR (only mention it), PRs queued, refused
(with reason), fixed or closed, new PRs and issues, milestone state, steps skipped and why,
guard blocks, errors. No @-mentions and no push notification: pushes happen only in
`/propose-milestone`.

## Step 6: Release

Always run `node .claude/harness/bin/run-lock.mjs release <nonce>` as the last command once
the lock was acquired, also when an earlier step failed or the report could not be posted.
`not owner` means another run holds the lock now; leave it.
