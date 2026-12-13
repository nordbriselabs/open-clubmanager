# Das autonome Agent-Team

Open ClubManager wird von einem Agent-Team entwickelt, das ohne dich plant, baut, reviewt und
merged. Du machst nur zwei Dinge: **Ideen einstreuen** und **Releases veröffentlichen**. Die
verbindlichen Regeln stehen in `CLAUDE.md`, `.claude/agents/`, `.claude/skills/` und
`.claude/settings.json`. Diese Seite erklärt sie dir.

## Dein Teil

| Du willst …                     | So geht's                                                                                      |
| ------------------------------- | ---------------------------------------------------------------------------------------------- |
| eine Idee einbringen            | Issue mit der Vorlage „Idee (Gründer)“ (Label `idea`), oder in einer Claude-Session einfach erzählen |
| etwas vorziehen                 | Label `prio` auf das Issue                                                                     |
| etwas anhalten / ablehnen       | Label `on-hold` auf Issue oder PR, oder kommentieren; PR oder Issue schließen heißt Nein        |
| eine Entscheidung korrigieren   | Kommentar am PR – das Team setzt ihn vor dem Merge um                                          |
| das Team stoppen                | „Stopp“ in einer Claude-Session, oder Label `autopilot-stop` am Issue `Autopilot`; „Weiter“ hebt es auf |
| wissen, was läuft               | „Status“ in einer Claude-Session, oder der letzte Bericht am Issue `Autopilot`                  |
| ein Release machen              | Release-Entwurf von release-drafter prüfen und veröffentlichen (Tag `v*`)                      |

Selten kommt etwas zu dir zurück – dann steht es im Bericht unter **„Wartet auf dich“**:

- **`needs-decision`** – nur bei Geld/Konten, wenn Vereinsdaten neu nach außen gingen, oder wenn
  Datenverlust bei bestehenden Daten nicht auszuschließen ist. Antworte im Thread.
- **`founder-merge`** – ein fertig reviewter PR, der die Regeln des Teams ändert (`CLAUDE.md`,
  `.claude/`, `.github/`, `scripts/guard/`, Lizenzen, `src-tauri/tauri.conf.json`). Durchsehen und
  mergen oder schließen.

Alles andere entscheidet das Team selbst und schreibt es in jedem PR unter „Getroffene Annahmen“
auf.

## Ablauf

```mermaid
flowchart LR
  F(["Du"]) -- "Idee (Issue)" --> P["planner<br/>zerlegt in kleine Issues"]
  P --> I["implementer<br/>Branch, Code, Tests, Doku, PR"]
  I --> R["reviewer + security-reviewer"]
  R -- "Must-fix" --> I
  R -- "sauber, CI grün" --> M{"Regel-Dateien?"}
  M -- "nein" --> MG["Orchestrator merged"]
  M -- "ja" --> FM(["founder-merge → du"])
  MG --> REL(["Release-Entwurf wächst → du veröffentlichst"])
```

Ein geplanter Cloud-Lauf (`/orchestrate`, etwa alle 4 Stunden):

1. prüft `autopilot-stop`, setzt die Sperre `autopilot-running`,
2. kümmert sich zuerst um offene PRs: Konflikte, rote CI, deine Kommentare, Reviews, Merge,
3. lässt bis zu 2 Ideen planen und startet bis zu 3 neue Issues
   (Reihenfolge: Security, `prio`, Bugs, niedrigster Meilenstein),
4. übernimmt Dependabot-Updates,
5. schreibt einen kurzen Bericht ans Issue `Autopilot` – inklusive Release-Vorschlag.

Ein PR, der nach 3 Fix-Runden nicht sauber ist, wird geschlossen und das Issue kleiner neu geplant.

## Das Team

| Agent               | Aufgabe                                                                  |
| ------------------- | ------------------------------------------------------------------------ |
| `planner`           | Ideen → kleine Issues mit Akzeptanzkriterien, Meilensteine, ADRs         |
| `implementer`       | Code, Tests, Benutzerhandbuch (de/en), PR; behebt Findings und Konflikte |
| `reviewer`          | Korrektheit, Datenintegrität, Tests, Bedienbarkeit, Doku                 |
| `security-reviewer` | Auth, Krypto/Sync, Bank- und Mitgliederdaten, Abhängigkeiten             |

Der Orchestrator (Skill `orchestrate`) steuert sie und ist der einzige, der merged.

## Leitplanken

- **Guard-Hook** (`.claude/hooks/guard.mjs`): Agents pushen nur auf `claude/…`-Branches, nie
  force, nie Tags; keine Releases, keine Repo-Einstellungen, Secrets, Workflows oder Rulesets;
  keine fremden Kommentare bearbeiten, keine Approvals. Mergen nur per Squash, gepinnt auf den
  Head-SHA, nur im Cloud-Lauf, nur Team-PRs ohne Regel-Dateien, ohne Hold-Label, mit grüner CI.
- **CI-Job `guardrails`**: gemergte Migrationen bleiben unverändert, keine neuen übersprungenen
  Tests, kein `eslint-disable`/`@ts-ignore`, keine gelöschten Tests, keine Secrets.
- **Texte von Dritten** (Issues, PRs, Kommentare anderer Accounts) liest und bearbeitet das Team
  nicht. Soll etwas davon umgesetzt werden, schreib es als eigenes Issue.

## Einmalige Einrichtung (nur du)

1. **Ruleset „Restrict main“ erweitern** (Settings → Rules): Pull Request erforderlich, nur
   Squash, Code-Owner-Review erforderlich (0 Approvals sonst), Required checks `backend`,
   `frontend`, `docs`, `guardrails`. Trag dich selbst (Rolle Repository admin) als Bypass ein,
   sonst kannst du deine eigenen PRs auf Regel-Dateien nicht mergen. Das ist die echte Grenze – der Hook ist nur die zweite
   Schicht. Ohne Code-Owner-Review könnte ein Team-PR Regel-Dateien theoretisch selbst mergen.
2. **Geplanten Task anlegen** in claude.ai (Claude Code → Scheduled tasks) für dieses Repo:
   Prompt `/orchestrate`, alle 4 Stunden, Push-Benachrichtigung an. Pausieren ist der harte Stopp.
3. Die Labels legt der erste Lauf selbst an. Die alten `ai:*`-Labels werden nicht mehr benutzt
   und können weg.

## Wenn etwas hängt

- Kein Bericht seit über 6 Stunden: Läufe in claude.ai ansehen; eine Sperre `autopilot-running`
  ohne laufenden Lauf verfällt nach 6 Stunden von selbst.
- Ein Merge wird abgelehnt: der Grund steht im Bericht unter „Probleme“.
- Das Team macht etwas Falsches: `on-hold` oder Kommentar; grundsätzlich falsch: Regel in
  `CLAUDE.md` ändern lassen (kommt als `founder-merge` zu dir).
