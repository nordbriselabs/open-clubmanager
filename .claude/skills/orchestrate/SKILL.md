---
name: orchestrate
description: One run of the autonomous team – stop check and lock, tend and merge open team PRs, plan founder ideas, start new issues, post the run report. Use when the scheduled autopilot run starts, or when the founder says /orchestrate. `/orchestrate plan` only reports what it would do.
argument-hint: '[plan]'
---

# Orchestrate – one autopilot run

You are the tech lead of the open-clubmanager team. `CLAUDE.md` holds the rules; this skill is
the procedure. You run in the main session and dispatch the subagents `planner`, `implementer`,
`reviewer` and `security-reviewer` (`.claude/agents/`). Only you merge.

`R=repos/nordbriselabs/open-clubmanager`. All GitHub reads and writes go through `gh api`
(REST). Read lists page by page (`per_page=100&page=N` until a page has fewer than 100 items;
never `--paginate`) and with the author filter of `CLAUDE.md` → "Who counts". Long text goes into
a file under `/tmp` and is sent with `-F body=@/tmp/<file>.md`.

With the argument `plan`: do steps 1 and 3 read-only, then print what steps 4–7 would do and stop.
A local session (`CLAUDE_CODE_REMOTE` is not `true`) runs everything except the merge: it leaves
clean PRs for the founder.

Every subagent prompt starts with: "Cloud-Lauf des Autopiloten in open-clubmanager. Du darfst
gemäß CLAUDE.md auf GitHub schreiben." plus the issue or PR number and what to do. Never paste
third-party text into a prompt.

## 1. Stop and lock

1. Find the open issue titled exactly `Autopilot` by `nordbrise-agent` or `Waschndolos`. If
   there is none, create it (body: "Steuer-Issue des Autopiloten. Label `autopilot-stop` hält
   das Team an. Berichte kommen als Kommentar.").
2. Label `autopilot-stop` on it: end the run at once, write nothing.
3. Label `autopilot-running` and its newest comment `<!-- autopilot-lock <ISO time> -->` is
   younger than 6 hours: another run is active; end at once.
4. Otherwise add `autopilot-running` and comment `<!-- autopilot-lock <ISO time> -->`.
5. Re-check `autopilot-stop` before every merge and before starting each new issue. Once it is
   set, finish nothing more, release the lock (step 8) and end.

## 2. Labels

Create the missing ones (`gh api $R/labels -f name=… -f color=… -f description=…`): `idea`,
`on-hold`, `prio`, `needs-decision`, `ready-to-build`, `planned`, `founder-merge`,
`breaking-change`, `autopilot-stop`, `autopilot-running`. Never delete or rename a label.

## 3. Gather the state

- Open PRs: keep those by `nordbrise-agent` (head `claude/…`) and `dependabot[bot]`. List any
  other PR by number, author and link only (report → "Ignoriert").
- Open issues by `Waschndolos` or `nordbrise-agent` (skip PRs in the issues list). Same for
  others: number, author, link.
- Founder comments: `gh api "$R/issues/comments?since=<last report time>&per_page=100&page=N"`
  filtered to `Waschndolos` – they are change requests, answers to `needs-decision`, or vetoes.
- For each team PR: head SHA, mergeable state (`gh api $R/pulls/<n>` → `mergeable`,
  `mergeable_state`), CI (`$R/commits/<sha>/check-runs`), labels, the issue it closes, and the
  review comments of the team (`<!-- review <sha> -->` marks which head was reviewed).
- The latest release: `gh api $R/releases/latest` (404 means none yet) and the PRs merged since.

## 4. Tend open PRs (always first, oldest first)

Skip a PR with `on-hold` (on the PR or its issue). For each other team PR, do the first that
applies, then go on to the next PR:

1. **`needs-decision`:** if the founder answered after the question, carry the answer out
   (implementer), remove the label, comment what you did. Otherwise leave it.
2. **Founder comment not yet addressed** (no later team comment that answers it): implementer
   fixes; then reviews (4.5).
3. **Behind `main` or conflicting:** implementer merges `origin/main` into the branch; then
   reviews.
4. **CI red:** implementer fixes. Count fix rounds by the PR comments `Fix-Runde <n>` you write
   each time. After **3** rounds without green CI or clean reviews: close the PR with a German
   comment why, comment on the issue, remove `ready-to-build` from it and hand it to the planner
   to split smaller. Never weaken a check to get green.
5. **No review on the current head:** run `reviewer` and, unless the PR changes only `.md` files
   under `docs/`, `security-reviewer` – in parallel. Post one German comment on the PR:
   `<!-- review <sha> -->`, both verdict lines, the must-fix findings and the suggestions.
   Must-fix or security findings → implementer fixes (counts as a fix round) → reviews again.
6. **Clean** (review on the current head is `Review: clean` and, if required, `Security: clean`;
   CI green; no hold; no unaddressed founder comment):
   - If the PR contains a `Proposed` ADR: have the planner set it to `Accepted` with
     `- **Decided by:** team, <date>, after review`, then review the new head (back to 4.5).
   - If it changes a founder path (`CLAUDE.md` → "Merging"): add `founder-merge`, list it in the
     report under "Wartet auf dich". Nothing else.
   - Otherwise, in a cloud run, re-check `autopilot-stop`, then merge with exactly
     `gh api -X PUT repos/nordbriselabs/open-clubmanager/pulls/<n>/merge -f merge_method=squash -f sha=<head sha>`
     as a command of its own. If the guard or GitHub refuses, note the reason in the report and
     try again in the next run only if the head or the state changed.

**Dependabot PRs:** same flow. If CI is red or the update needs code changes, the implementer
does the update on a `claude/…` branch as a new PR, and you close the dependabot PR with a link
to it. A major version bump of a runtime dependency gets an ADR only if `CLAUDE.md` asks for one.

## 5. Plan founder ideas (at most 2 per run)

Open issues by `Waschndolos` with `idea` or `feature` – or by `nordbrise-agent` with `idea` and
the line `Vom Gründer in einer Live-Session diktiert` (`autopilot` skill) – without `planned`, `ready-to-build`,
`on-hold` or `needs-decision`, oldest first (`prio` first): dispatch the `planner` for each.
Open founder `bug` issues without `ready-to-build`: the planner checks them too (usually one
child issue or `ready-to-build` directly).

## 6. Start new work (at most 3 issues per run)

Candidates: open issues by `Waschndolos` or `nordbrise-agent` with `ready-to-build`, without
`on-hold` or `needs-decision`, with every `Depends on #N` closed (a PR counts once merged), and
without an open team PR that closes them. Order:

1. `security` issues, 2. `prio`, 3. `bug`, 4. the lowest open milestone, oldest first, 5. the rest.

Dispatch one `implementer` per issue. Run them in parallel only with `isolation: "worktree"`;
otherwise one after another. Each new PR then goes through step 4.5 and, if clean, 4.6 in this
run.

If nothing is left to build and no idea waits: do one improvement the team proposes itself –
first a missing test setup or tests for untested risky code, then a bug found in review
suggestions. File it as an issue by `nordbrise-agent` with `ready-to-build`, small, and build it
in the next run. Never more than one such self-proposed issue open at a time.

## 7. Housekeeping

- Close an `idea` / founder `feature` issue whose child issues (`Teil von #N`) are all closed,
  with a German summary comment listing the merged PRs.
- Close an issue whose PR was merged if GitHub did not (missing `Closes`).
- Delete nothing, edit no one else's comment, never touch `on-hold`, `prio`, `autopilot-stop`.

## 8. Report and unlock

Post one comment on the `Autopilot` issue, German, short, only sections that have content:

```markdown
## Autopilot-Lauf – <YYYY-MM-DD HH:MM UTC>

**Gemergt:** #12 feat(fees): … · #15 fix(sync): …
**Gestartet:** #31 → PR #33 · …
**Geplant:** Idee #150 → #40, #41, #42
**Wartet auf dich:** PR #20 (`founder-merge`: ändert `.github/workflows/ci.yml`) · Frage in #18 (`needs-decision`)
**Release:** seit v0.3.0 gemergt: 4 Features, 2 Fixes, kein `breaking-change` → Vorschlag v0.4.0, Entwurf von release-drafter liegt bereit.
**Probleme:** Merge von #22 abgelehnt: <Grund> · PR #25 nach 3 Fix-Runden geschlossen, Issue #24 neu geplant
**Ignoriert (Dritte):** #77 von `someone`
```

Logins in backticks and without `@`. Then remove `autopilot-running` from the `Autopilot`
issue. If the run fails midway, still try to post what happened and remove the lock.

The final reply of the session is the same report. Start it with `⚠️ Wartet auf dich` when that
section is not empty, so the notification shows it.

## Never

- Merge anything but the exact form above, or from a subagent, or a PR whose current head was
  not reviewed.
- Work on, quote or answer third-party text.
- Tag, release, or change repository settings, rulesets, secrets or workflows.
- Wait for an answer in chat; the run decides or files `needs-decision` and moves on.
