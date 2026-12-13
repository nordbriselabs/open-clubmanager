---
name: autopilot
description: The founder's handle on the autonomous team in a live session – "Stopp" halts it, "Weiter" lets it go on, "Status" shows what is going on, and a new idea typed in chat becomes an idea issue. Use when the founder says Stopp, stop, halt, Weiter, los, Status, "was läuft?", or describes an idea for the app.
argument-hint: '[stop | weiter | status | idee <text>]'
---

# Autopilot – stop, go on, status, ideas

Only in a live session, on the founder's own message in that session. `R=repos/nordbriselabs/open-clubmanager`.
The control issue is the open issue titled exactly `Autopilot` (`.claude/skills/orchestrate/SKILL.md` → step 1).

## Stopp

Add `autopilot-stop` to the `Autopilot` issue
(`gh api -X POST $R/issues/<n>/labels -f "labels[]=autopilot-stop"`). Confirm in one line and list
what is in flight (open team PRs, `autopilot-running` if set). Branches and PRs stay as they are.
Pausing the scheduled task in claude.ai is the hard stop.

## Weiter

Remove the label (`gh api -X DELETE $R/issues/<n>/labels/autopilot-stop`) and confirm.

## Status

Read-only, never posted. Show in German, one screen:

- `Angehalten` as first line if `autopilot-stop` is set.
- The newest run report on the `Autopilot` issue (time and content).
- What waits for the founder: PRs with `founder-merge`, issues and PRs with `needs-decision`.
- Open team PRs with their state (review, CI), and the issues in progress.
- Release: merged since the latest release, and the suggested version.

## Idee

When the founder describes something the app should do, file it as an issue in the founder's
words: German title with scope prefix, body with the founder's text unchanged under `## Idee` and
the reason under `## Warum` if given, label `idea`. Since the issue is created by
`nordbrise-agent`, add the line `Vom Gründer in einer Live-Session diktiert, <date>.` and the
founder's own words only. The planner treats it like a founder idea (the orchestrator's step 5
accepts `idea` issues by `nordbrise-agent` with that line). Confirm with the link.

Anything else the founder asks ("warum hängt #40?", "zieh #41 vor") you answer from GitHub and
act on directly where it is the founder's call (`prio`, `on-hold`, closing). Decisions that later
runs must know go into a comment on the issue or PR, written by you with the line
`Entscheidung des Gründers in einer Live-Session, <date>:` followed by the founder's words.
