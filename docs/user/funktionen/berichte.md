---
routes:
  - /reports
---

# Berichte

Unter **Berichte** erstellst du fertig formatierte Auswertungen für Mitgliederversammlung, Kassenprüfung oder Versicherung, als **PDF** zum Ausdrucken oder als **CSV** für die Tabellenkalkulation. Die Berichte entstehen auf deinem Rechner; es werden keine Daten an einen Dienst geschickt.

Oben wählst du den **Zeitraum** (Von/Bis). Er gilt für alle Berichte der Seite; voreingestellt ist das laufende Kalenderjahr. Ein Zeitraum darf höchstens 3660 Tage (etwa zehn Jahre) lang sein.

Hast du in den [Einstellungen](einstellungen.md#ausdrucke) einen **Vereinsnamen für Ausdrucke** eingetragen, steht er oben auf jeder Seite aller Berichts-PDFs. Ohne Eintrag haben die PDFs keinen Kopf. In den CSV-Dateien steht der Name nicht.

## Mitgliederliste

1. Wähle die **Auswahl**:
    - **Mitglieder im Zeitraum**: alle, die irgendwann im Zeitraum Mitglied waren
    - **Eintritte im Zeitraum** / **Austritte im Zeitraum**: nur wer in dieser Zeit ein- oder ausgetreten ist
    - **Alle Mitglieder (auch ausgetretene)**: der Zeitraum spielt keine Rolle
2. Grenze bei Bedarf auf eine **Gruppe oder Abteilung** ein.
3. Hake die **Spalten** an, die in der Liste stehen sollen, z. B. Nr., Name, Eintritt, Gruppen, E-Mail oder Anschrift.
4. Klicke auf **PDF** oder **CSV**.

Das PDF nennt Zeitraum, Auswahl, Filter und die Anzahl der Mitglieder. Bei vielen Spalten wird es im Querformat erstellt; bei mehreren Seiten steht die Kopfzeile der Tabelle auf jeder Seite.

!!! info "Apostroph vor manchen Einträgen in der CSV-Datei"
    Beginnt ein Eintrag mit `+`, `-`, `=` oder `@`, setzt Open ClubManager in der CSV-Datei ein `'` davor. Das betrifft vor allem **Telefonnummern im internationalen Format** wie `'+49 170 1234567`. So führt die Tabellenkalkulation den Eintrag nicht als Formel aus. Im PDF steht die Nummer ohne Apostroph.

## Kassenbericht

Der Kassenbericht fasst das [Kassenbuch](finanzen.md) für den Zeitraum zusammen:

- **Anfangsbestand** am ersten Tag (Summe aller Buchungen davor)
- **Einnahmen** und **Ausgaben** je Kategorie mit Summe; Buchungen ohne Kategorie stehen unter „ohne Kategorie“
- **Ergebnis des Zeitraums** und **Endbestand** am letzten Tag

Maßgeblich ist die Art der Buchung (Einnahme oder Ausgabe), wie im Kassenbuch. Eine Einnahme mit negativem Betrag, etwa eine Rückerstattung, verringert die Einnahmen ihrer Kategorie.

Die CSV-Datei enthält dieselben Zahlen mit Dezimalpunkt (Spalten `type`, `category`, `amount`), damit du sie weiterrechnen kannst. Negative Beträge, z. B. ein negativer Anfangsbestand, stehen dort als Zahl mit Minus (`-50.00`).

## Wer welche Berichte sieht

Jeder Bericht hält sich an die Rechte deiner [Rolle](../erste-schritte/rollen.md):

- Die **Mitgliederliste** steht allen offen, die Mitglieder sehen dürfen. Kontaktspalten (E-Mail, Telefon, Anschrift) gibt es nur, wenn dein Gerät Kontaktdaten sehen darf.
- Die Spalte **IBAN** gibt es nur für **Administrator** und **Kassenwart**, und nur wenn das Gerät Bankdaten sehen darf. Trainer und Schriftführer bekommen keine Bankdaten.
- Den **Kassenbericht** sehen nur **Administrator** und **Kassenwart**.

In der [Zusammenarbeit](../zusammenarbeit/index.md) gilt zusätzlich, welche Bereiche die Rolle des Geräts sehen darf.

!!! note "Noch nicht enthalten"
    Bestandserhebung für den Landessportbund, offene Beiträge, Inventarliste, Excel-Ausgabe (XLSX) sowie das Vereinslogo im PDF folgen in einer späteren Version.
