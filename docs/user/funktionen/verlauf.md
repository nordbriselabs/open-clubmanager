---
routes:
  - /history
---

# Verlauf

Der Verlauf zeigt, wer auf **diesem Computer** wann was angelegt, geändert oder gelöscht hat.

!!! warning "Bei der Zusammenarbeit: nur dieser Computer"
    Nutzt ihr die [Zusammenarbeit](../zusammenarbeit/index.md), zeigt der Verlauf nur, was auf **diesem** Computer geändert wurde. Was andere Geräte geändert oder gelöscht haben, steht hier nicht.

![Verlauf](../assets/screenshots/history.png){ .screenshot }

Jeder Eintrag enthält:

| Spalte | Inhalt |
|---|---|
| **Zeitstempel** | wann die Änderung gemacht wurde |
| **Aktion** | CREATE (angelegt), UPDATE (geändert) oder DELETE (gelöscht) |
| **Entität** | was geändert wurde, z. B. Member, Event, InventoryLoan |
| **ID** | die interne Kennung des Eintrags |
| **Benutzer** | wer die Änderung gemacht hat |
| **Details** | bei neuen Einträgen leer; nur Einträge aus sehr alten Programmversionen können hier Angaben haben |

Der Verlauf hilft bei Rückfragen wie „Wer hat an diesem Computer zuletzt Mitglieder geändert?“. Er zeigt, **dass** ein Mitglied geändert wurde, aber nicht, **was** daran geändert wurde, zum Beispiel ob es die Adresse war.

Als vollständiger Nachweis für die Kassenprüfung reicht der Verlauf nicht: Änderungen anderer Geräte fehlen, und nicht jede Aktion wird festgehalten. So stehen **Kassenbuch komplett löschen** und Änderungen an Benutzerkonten nicht darin. In der App lässt sich der Verlauf nicht bearbeiten.

Einträge zu Finanzen – Buchungen, Beiträge und Beitragsmodelle, Lastschriften, Zahlungsabgleich und Zuwendungsbestätigungen – sehen nur Rollen, die auch die Finanzen sehen dürfen (Administrator und Kassenwart). Siehe [Benutzer & Rollen](../erste-schritte/rollen.md).
