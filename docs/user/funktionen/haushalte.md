---
routes:
  - /households
---

# Familien & Haushalte

Fasse Mitglieder, die zusammen wohnen oder gemeinsam bezahlen, zu einem Haushalt zusammen – typisch für Familienmitgliedschaften.

![Familien & Haushalte](../assets/screenshots/households.png){ .screenshot }

## Haushalt anlegen

1. Klicke auf **Haushalt anlegen**.
2. Gib einen Namen ein, z. B. „Familie Müller“.
3. Wähle die Mitglieder aus. Ein Mitglied kann nur zu **einem** Haushalt gehören.
4. Bestimme den **Hauptzahler**. Er zahlt die Beiträge für den ganzen Haushalt (z. B. per Lastschrift).
5. Optional: **Gemeinsame Adresse**. Dann wird die Adresse des Hauptzahlers für alle Mitglieder des Haushalts übernommen. Ändert sich die Adresse eines Mitglieds, gilt das für alle.
6. Optional: **Gemeinsame Bankverbindung**, siehe unten.

Wird ein Haushalt gelöscht, bleiben die Mitglieder erhalten.

!!! info "„Dieser Haushalt wurde inzwischen geändert“"
    Open ClubManager speichert nicht, wenn sich der Haushalt seit dem Öffnen des Dialogs geändert hat, zum Beispiel weil der Abgleich neue Daten gebracht hat oder ein Mitglied gelöscht wurde. So machst du keine neueren Änderungen rückgängig, und es werden keine Bankdaten versehentlich überschrieben. Deine Eingaben bleiben im Dialog stehen. Notiere dir, was du übernehmen willst, klicke auf **Aktuellen Stand laden** (deine Eingaben gehen dabei verloren), trage die Änderung noch einmal ein und speichere.

## Gemeinsame Bankverbindung

Einschalten kann sie nur ein Konto mit der [Rolle](../erste-schritte/rollen.md) **Administrator** oder **Kassenwart**. Bei der [Zusammenarbeit](../zusammenarbeit/index.md) muss außerdem das Gerät Mitglieder und Bankdaten ändern dürfen (Geräterolle „Vorstand“).

Open ClubManager übernimmt die Bankdaten des Hauptzahlers (Kontoinhaber, IBAN, BIC, Bank, Mandatsdatum) nur in diesen Fällen:

| Änderung | Wer bekommt die Bankdaten des Hauptzahlers? |
|---|---|
| Gemeinsame Bankverbindung einschalten | alle anderen Mitglieder des Haushalts |
| Hauptzahler bestimmen oder wechseln | alle anderen Mitglieder des Haushalts |
| Mitglied hinzufügen | nur das neue Mitglied |

!!! warning "Bisherige Bankdaten werden ersetzt"
    Hat ein Mitglied, das die Bankdaten bekommt, schon eigene, werden sie überschrieben. Weicht seine IBAN von der des Hauptzahlers ab, fragt Open ClubManager vorher nach (siehe unten). Die Mandatsreferenz jedes Mitglieds bleibt.

Gibt es keinen Hauptzahler oder ist bei ihm keine IBAN eingetragen, bleiben alle Bankdaten, wie sie sind. Das Speichern eines Haushalts löscht nie Bankdaten. Auch beim Umbenennen und beim Ausschalten bleiben sie unverändert.

Ändert oder löscht ein Administrator oder Kassenwart bei eingeschalteter gemeinsamer Bankverbindung die Bankdaten **eines Mitglieds**, kommt es auf die IBAN an:

| Änderung am Mitglied | Was gilt für die anderen Mitglieder des Haushalts? |
|---|---|
| IBAN eingetragen, geändert oder gelöscht | Alle bekommen die Bankdaten dieses Mitglieds. Eine abweichende IBAN wird erst ersetzt, wenn du es bestätigst (siehe unten). Das Mandatsdatum bekommen sie nur, wenn du es beim selben Speichern mit geändert hast. |
| IBAN gleich, aber Kontoinhaber, BIC, Bank oder Mandatsdatum geändert | Nur Mitglieder mit **derselben IBAN** bekommen die geänderten Angaben. Bei allen anderen, auch bei denen ohne IBAN, bleiben die Bankdaten, wie sie sind. |

Eine andere Schreibweise derselben IBAN, z. B. mit Leerzeichen, zählt nicht als Änderung. Andere Änderungen am Mitglied, z. B. am Kommentar, übertragen keine Bankdaten.

!!! info "Nachfrage „Abweichende IBANs ersetzen?“"
    Open ClubManager nennt die betroffenen Mitglieder und fragt nach, bevor es eine abweichende IBAN ersetzt:

    - **Beim Speichern eines Haushalts**, wenn ein Mitglied, das die Bankdaten bekommt, eine andere IBAN hat als der Hauptzahler.
    - **Beim Speichern eines Mitglieds**, wenn ein anderes Mitglied des Haushalts eine IBAN hat, die weder der alten noch der neuen entspricht.

    Mit **Ersetzen und speichern** bekommen sie die gemeinsamen Bankdaten; ihre bisherigen bewahrt das Programm nicht auf. Hast du bei einem Mitglied die IBAN gelöscht, haben auch sie danach keine mehr. **Abbrechen** führt zurück in den Dialog, und deine Eingaben bleiben stehen. Hast du bei einem Mitglied auch die Mandatsreferenz oder das Beitragsmodell geändert, können diese schon gespeichert sein. Der Dialog sagt es dir dann.

    Sollen die Mitglieder verschiedene Konten behalten, lass im Haushalt die gemeinsame Bankverbindung aus oder schalte sie aus, bevor du die IBAN änderst.

    Der [Excel-Import](mitglieder.md#excel-import) fragt nicht nach: Er übernimmt eine solche Zeile nicht und meldet sie am Ende mit dem Grund. Die übrigen Zeilen werden importiert. Ändere die IBAN dann im Dialog **Mitglied bearbeiten**.

Hat ein Mitglied die neue IBAN schon, behält es seine Angaben dazu, soweit sie beim geänderten Mitglied fehlen. Sein Mandatsdatum bleibt, wenn du beim geänderten Mitglied kein neues eingetragen hast.

!!! warning "Nach einer neuen IBAN fehlt bei den anderen das Mandatsdatum"
    Ein Mandat gilt für ein bestimmtes Konto. Hast du das Mandatsdatum nicht zusammen mit der IBAN geändert, ist es bei den Mitgliedern, die dadurch eine andere IBAN bekommen, danach leer. Der [Lastschriftlauf](finanzen.md#lastschrift-sepa) zeigt ihre Beiträge dann unter **Nicht einziehbar** mit „Kein Mandat“.

    So trägst du es nach: Öffne ein Mitglied, bei dem das Datum fehlt, und trage unter **Bankinformationen** bei **SEPA Mandat Datum** ein, wann das Mandat für das neue Konto unterschrieben wurde. Beim Speichern bekommen es alle Mitglieder des Haushalts mit derselben IBAN.

Beim geänderten Mitglied selbst bleibt das Mandatsdatum so, wie es im Dialog steht. Prüfe deshalb nach einer neuen IBAN auch dort das Mandat und das Datum, bevor du den nächsten Lastschriftlauf startest. Der Dialog und der Import [weisen dich darauf hin](mitglieder.md#neue-iban-mandat-prufen).

Beim **Hauptzahler** ist das besonders wichtig, denn sein Mandatsdatum geht zusammen mit seinen Bankdaten auch an andere Mitglieder: wenn du ein Mitglied zum Haushalt hinzufügst, die gemeinsame Bankverbindung aus- und wieder einschaltest oder den Hauptzahler wechselst (dann gilt das Datum des neuen Hauptzahlers). Steht dort noch das alte Datum, bekommen es auch Mitglieder, bei denen es nach der neuen IBAN geleert wurde, und der Lastschriftlauf nimmt sie damit wieder an.

**Ohne das Recht, Bankdaten zu ändern** (z. B. als Schriftführer), kannst du einen Haushalt mit gemeinsamer Bankverbindung umbenennen, die Adresse teilen und andere Mitglieder als den Hauptzahler entfernen. Mitglieder hinzufügen und den Hauptzahler ändern kannst du erst, wenn du die gemeinsame Bankverbindung ausschaltest. Dabei bleiben alle Bankdaten erhalten. Danach wieder einschalten kann sie nur ein Administrator oder Kassenwart.

## Wenn der Hauptzahler austritt

Tritt der Hauptzahler aus dem Verein aus, warnt Open ClubManager: Die übrigen Mitglieder hätten dann keinen Hauptzahler mehr. Bestimme im Haushalt einen neuen Hauptzahler. Haushalte ohne aktiven Hauptzahler erscheinen auch als Hinweis auf der [Übersicht](dashboard.md).

## Erziehungsberechtigte

Im Mitglieder-Dialog unter **Familie & Erziehungsberechtigte** hinterlegst du für Minderjährige ihre Erziehungsberechtigten:

- **Vereinsmitglied** – eine erziehungsberechtigte Person, die selbst Mitglied ist
- **Andere Person** – mit Name und Beziehung (z. B. „Mutter“)

Ist ein Mitglied minderjährig und ohne Erziehungsberechtigte, weist Open ClubManager darauf hin.
