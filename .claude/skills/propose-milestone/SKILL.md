---
name: propose-milestone
description: Milestone flow of a NordbriseLabs project. Writes the final report of a finished milestone, checks the deadline of the open proposal (reminder on day 5, start on day 7, revision on a correction, nothing on on-hold) and has the planner write the next proposal. Invoked as /propose-milestone by /orchestrate step 2.
---

Read `.claude/harness/regeln.md` first; it binds you. Proposal format and revisions are the
`planner`'s (`.claude/agents/planner.md`); dispatch it, do not repeat its work. Run every
command from the project root. The caller holds the run lock: do not take or release it.
Do the steps in order. A failed command: note it for the orchestrator's report and stop
this skill; the next run picks up from the markers below.

**Pushes.** Only with the `PushNotification` tool and only at these four moments, with
exactly these texts and nothing added (no titles, no user data):
proposal "Neuer Milestone-Vorschlag", reminder "Startet in 2 Tagen", start "Gestartet",
final report "Milestone abgeschlossen". The reminder text assumes the production days (5 and 7).

**Proposal title.** The milestone's name is the proposal issue's title without a leading
`Milestone-Vorschlag:` and the spaces after it, if present. Use this rule wherever a
proposal is matched to a milestone or a milestone is named.

**Writes.** Every write goes through `node .claude/harness/bin/gh-write.mjs` (short: `gh-write.mjs`).
Body text always goes through a file in `/tmp/`, written with the Write tool.
Comments: `gh-write.mjs comment <n> --body-file /tmp/<file>`.
Marker comments start with their marker as the first line, then one German sentence.

## Step 1: Read the state

- Milestones: `gh api "repos/{owner}/{repo}/milestones?state=all"`. Use `number`, `title`,
  `state`, `open_issues`, `closed_issues`. The running milestone is the open one with the
  highest number.
- Open proposals: `node .claude/harness/bin/gh-read.mjs issues --label milestone-proposal`.

## Step 2: Final report

For each open milestone with `open_issues` 0 and `closed_issues` > 0:

1. Its proposal is the issue from
   `gh-read.mjs issues --label milestone-proposal --state closed` by `nordbrise-agent` whose
   title equals the milestone title (after dropping the prefix, see "Proposal title"). No such issue (a milestone from before the harness or
   made by the founder): leave the milestone alone, never report on it or close it, and
   name it once in your report. Read `gh-read.mjs comments <p>`. If a bot comment starts with
   `<!-- milestone: final-report -->`, skip to item 4 (never report twice).
2. Collect, starting from the `created_at` of the bot comment starting with
   `<!-- milestone: started -->` (call it `<since>`):
   - Features: `gh-read.mjs issues --milestone <number> --state closed`.
   - PRs: `git fetch origin`, then `git log --oneline --since=<since> origin/main`; read
     each PR named as `(#N)` with `gh-read.mjs pull <N>` and take its "Getroffene Annahmen".
   - New ADRs: `git log --since=<since> --diff-filter=A --name-only --format= origin/main -- docs/adr`
     (or the ADR folder `CLAUDE.md` names).
3. Post a German comment on the proposal issue: first line `<!-- milestone: final-report -->`,
   then the sections "Gebaut", "Neue ADRs", "Getroffene Annahmen" and "Release-Vorschlag"
   (suggested version and why; the founder releases, never you). Then push
   "Milestone abgeschlossen".
4. Close the milestone: `gh-write.mjs milestone-close <number>`.

## Step 3: Open proposal

For the open proposal `<p>` (if several, the oldest), run
`node .claude/harness/bin/milestone-state.mjs <p>`. It prints one word. Exit 1 or 2: note it
for the report, do nothing else for it. Then:

- `none` or `hold`: nothing.
- `close`: a start that did not finish; the milestone exists. `gh-write.mjs issue-close <p>`, no push.
- `remind`: comment with first line `<!-- milestone: reminded -->` and the sentence that the
  milestone starts in 2 days unless the founder objects. Push "Startet in 2 Tagen".
- `revise`: dispatch `planner` with the issue number to revise the proposal. It posts the
  full revised proposal as a new bot comment whose first line is
  `<!-- revised-at: <ISO-8601 UTC> -->`; this restarts the deadline. No push.
- `start`: see Step 4.

## Step 4: Start

The plan is the newest bot comment starting with `<!-- revised-at: `, else the issue body
(from `gh-read.mjs comments <p>` and `gh-read.mjs issue <p>`). Its sections are those of
`planner.md`: **Ziel**, **Umfang**, **Nicht dabei**, **Geplante Issues**,
**Eigene Idee des Teams**, **Abgelehnt (harte Grenzen)**, **Offene Punkte aus dem alten Ablauf**.
The milestone title is the proposal issue's title without the `Milestone-Vorschlag:` prefix.

1. If Step 1 lists no milestone with that title, create it:
   `gh-write.mjs milestone-create --title "<title>"`. If one exists, reuse it
   (a rerun after a half-done start): never create a second one.
2. Read the issues already in it with `gh-read.mjs issues --milestone <number> --state all`.
   For each entry under **Geplante Issues** without an issue of the same title, write the
   body as `planner.md` describes for issues and run
   `gh-write.mjs issue-create --title "<title>" --label <feature|bug|chore> --milestone "<milestone title>" --body-file /tmp/<file>`.
   Only these issues; **Eigene Idee des Teams** items become issues only if they are also
   listed under **Geplante Issues**. Nothing under **Abgelehnt (harte Grenzen)** or
   **Nicht dabei** becomes an issue.
3. Comment with first line `<!-- milestone: started -->` and the list of created issue
   numbers. Push "Gestartet".
4. Close the proposal: `gh-write.mjs issue-close <p>`.

## Step 5: New proposal

Only if no proposal is open and either no milestone is open or the running milestone has
`open_issues + closed_issues` > 0 and `closed_issues` ≥ 70 % of that sum: dispatch `planner` to write the next proposal from
`LEITLINIE.md`, the `idea` issues and the last final report. When it reports the new issue
number, push "Neuer Milestone-Vorschlag".

## Report

Return to the orchestrator in German: final reports posted, milestones closed, milestones left alone (no bot proposal), the proposal
number with its action, issues created, the new proposal number, failures and guard blocks.
