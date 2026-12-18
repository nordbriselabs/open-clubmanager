---
routes:
  - /assemblies
---

# Mitgliederversammlung

Bereite die Mitgliederversammlung vor: Termin, Ladungsfrist und Tagesordnung an einem Ort.

![Mitgliederversammlung mit Ladungsfrist und Tagesordnung](../assets/screenshots/assemblies.png){ .screenshot }

## Versammlung anlegen

Eine Mitgliederversammlung ist ein [Termin](termine.md) der Kategorie **Mitgliederversammlung**:

1. Öffne **Termine** und klicke auf **Termin anlegen**.
2. Wähle als Kategorie **Mitgliederversammlung**, trage Titel (z. B. „Jahreshauptversammlung“), Beginn, Ende und Ort ein.
3. Speichern.

Eine Mitgliederversammlung wird nie wiederholt; die Wiederholung ist dafür gesperrt. Für jede Versammlung legst du einen eigenen Termin an.

Die Versammlung erscheint im Kalender wie jeder andere Termin. Im Termin führt **Tagesordnung** direkt zur Seite **Mitgliederversammlung**. Dort kannst du oben zwischen mehreren Versammlungen wechseln; angezeigt wird zuerst die nächste anstehende.

## Ladungsfrist

Die **Ladungsfrist** gibt an, wie viele Tage vor der Versammlung die Einladung bei den Mitgliedern sein muss. Neue Versammlungen haben 14 Tage. Trage den Wert aus eurer Satzung ein (0 bis 365 Tage); er wird gespeichert, sobald du das Feld verlässt.

!!! note "Satzung beachten"
    Open ClubManager prüft die Frist nach dem eingetragenen Wert, nicht nach eurer Satzung.

## Tagesordnung

- **Punkt hinzufügen** hängt einen Tagesordnungspunkt mit Titel und optionaler Erläuterung ans Ende an.
- Mit den Pfeilen **Nach oben** und **Nach unten** änderst du die Reihenfolge. Die Punkte werden automatisch durchnummeriert (TOP 1, TOP 2, …).
- Über den Stift bearbeitest du einen Punkt, über den Papierkorb löschst du ihn.

Hat jemand auf einem anderen Gerät die Tagesordnung gerade geändert, lädt die Seite sie neu, statt eine veraltete Reihenfolge zu speichern. Prüfe dann die Reihenfolge und verschiebe noch einmal.

## Wer darf was?

| Rolle | Versammlung und Tagesordnung |
|---|---|
| **Administrator**, **Schriftführer** | anlegen, ändern, löschen |
| **Kassenwart**, **Trainer**, **Nur lesen** | ansehen |

Bei [Zusammenarbeit](../zusammenarbeit/index.md) braucht das Gerät außerdem Schreibrecht auf die Mitgliederdaten; sonst ist die Seite nur lesbar. Versammlungen und Tagesordnung werden wie Termine verschlüsselt zwischen den Geräten abgeglichen. Ein Gerät mit einer älteren Version von Open ClubManager sieht sie erst nach seinem Update (siehe [Versionshinweise](../migration/versionshinweise.md)).

Wird der Termin gelöscht, verschwinden auch Ladungsfrist und Tagesordnung. Änderst du die Kategorie in eine andere, bleibt die Tagesordnung erhalten und erscheint wieder, wenn du die Kategorie zurückstellst.
