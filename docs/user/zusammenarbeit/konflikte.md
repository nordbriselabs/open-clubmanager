---
routes:
  - /collaboration/conflicts
---

# Klärungsbedarf

Weil jedes Gerät auch offline arbeitet, können zwei Personen gleichzeitig denselben eindeutigen Wert vergeben – zum Beispiel beide die Mitgliedsnummer 1042 für zwei verschiedene neue Mitglieder. Open ClubManager erkennt das und zeigt es unter **Zusammenarbeit → Klärungsbedarf** an (auch über den Sync-Status „Bitte ansehen“).

## Was kann doppelt sein?

- **Mitgliedsnummern**
- **E-Mail-Adressen** von Mitgliedern
- **Namen** von Gruppen, Rollen, Abteilungen und Qualifikationen
- **Namen von Beitragsmodellen** und **Mandatsreferenzen**

Fälle zu Beitragsmodellen und Mandatsreferenzen sehen nur **Administrator** und **Kassenwart**, und nur auf einem Gerät, das die Finanzen sehen darf. Für Mandatsreferenzen muss das Gerät auch die Bankdaten sehen dürfen. Fälle zu E-Mail-Adressen erscheinen nur auf einem Gerät, das die Kontaktdaten sehen darf.

Sonst fehlen diese Fälle in der Liste und in der Zahl, die Sync-Status und Glocke anzeigen. Das gilt auch, solange die App meldet, dass die Zusammenarbeit gesperrt ist. Siehe [Benutzer & Rollen](../erste-schritte/rollen.md).

## So löst du es

Für jeden Fall zeigt Open ClubManager, welcher Eintrag den Wert **behält** und welcher **geändert werden muss**. Die Regel: Den Wert behält, wer ihn **zuerst** vergeben hat.

| Fall | Lösung |
|---|---|
| Mitgliedsnummer doppelt | **Nächste freie Nummer vergeben** oder **Nummer selbst wählen** |
| E-Mail-Adresse doppelt | eine neue E-Mail-Adresse eintragen |
| Name doppelt | einen neuen Namen eintragen |

Klicke auf **Übernehmen**. Die Änderung wird an alle verteilt, und der Eintrag verschwindet aus der Liste.

Doppelte Namen von Beitragsmodellen und Qualifikationen sowie doppelte Mandatsreferenzen änderst du dort, wo du sie sonst pflegst: bei den [Beitragsmodellen](../funktionen/finanzen.md#beitragsmodelle), den [Qualifikationen](../funktionen/qualifikationen.md) oder beim [Mitglied](../funktionen/mitglieder.md). Auch dann verschwindet der Eintrag.

Klären kann das jeder, der für den betroffenen Bereich Schreibrecht hat. Wer einen Bereich nur lesen darf, sieht den Hinweis, kann aber nichts ändern.
