---
routes:
  - /reports
---

# Berichte

Unter **Berichte** erstellst du fertig formatierte Auswertungen für Mitgliederversammlung, Kassenprüfung oder Versicherung, als **PDF** zum Ausdrucken oder als **CSV** bzw. **Excel-Datei** für die Tabellenkalkulation. Die Berichte entstehen auf deinem Rechner; es werden keine Daten an einen Dienst geschickt.

![Die Seite Berichte mit dem Zeitraum oben und je einer Karte pro Bericht](../assets/screenshots/reports.png){ .screenshot }

Oben wählst du den **Zeitraum** (Von/Bis). Er gilt für alle Berichte der Seite außer der Bestandserhebung und der Inventarliste; voreingestellt ist das laufende Kalenderjahr. Ein Zeitraum darf höchstens 3660 Tage (etwa zehn Jahre) lang sein.

Hast du in den [Einstellungen](einstellungen.md#ausdrucke) einen **Vereinsnamen für Ausdrucke** eingetragen, steht er oben auf jeder Seite aller Berichts-PDFs. Ohne Eintrag haben die PDFs keinen Kopf. In den CSV- und Excel-Dateien steht der Name nicht.

### CSV oder Excel?

Jeder Bericht hat drei Schaltflächen: **PDF**, **CSV** und **Als Excel**. CSV- und Excel-Datei enthalten dieselben Zeilen und Spalten. Der Unterschied:

- Die **Excel-Datei** (`.xlsx`) öffnest du direkt in Excel oder LibreOffice Calc, ohne Fragen nach Trennzeichen oder Zeichensatz. Die Zellen haben schon den richtigen Typ: Mitgliedsnummern, Anzahlen und Mengen sind ganze Zahlen, Beträge sind Zahlen mit zwei Nachkommastellen, Datumsangaben sind echte Datumswerte. Du kannst also sofort sortieren, filtern und rechnen. Das Tabellenblatt heißt wie der Bericht.
- Die **CSV-Datei** ist reiner Text und eignet sich, wenn du die Daten in ein anderes Programm übernehmen willst. Beträge stehen dort mit Dezimalpunkt (`85.50`).

## Mitgliederliste

1. Wähle die **Auswahl**:
    - **Mitglieder im Zeitraum**: alle, die irgendwann im Zeitraum Mitglied waren
    - **Eintritte im Zeitraum** / **Austritte im Zeitraum**: nur wer in dieser Zeit ein- oder ausgetreten ist
    - **Alle Mitglieder (auch ausgetretene)**: der Zeitraum spielt keine Rolle
2. Grenze bei Bedarf auf eine **Gruppe oder Abteilung** ein.
3. Hake die **Spalten** an, die in der Liste stehen sollen, z. B. Nr., Name, Eintritt, Gruppen, E-Mail oder Anschrift.
4. Klicke auf **PDF**, **CSV** oder **Als Excel**.

Das PDF nennt Zeitraum, Auswahl, Filter und die Anzahl der Mitglieder. Bei vielen Spalten wird es im Querformat erstellt; bei mehreren Seiten steht die Kopfzeile der Tabelle auf jeder Seite.

!!! info "Apostroph vor manchen Einträgen in der CSV-Datei"
    Beginnt ein Eintrag mit `+`, `-`, `=` oder `@`, setzt Open ClubManager in der CSV-Datei ein `'` davor. Das betrifft vor allem **Telefonnummern im internationalen Format** wie `'+49 170 1234567`. So führt die Tabellenkalkulation den Eintrag nicht als Formel aus. Im PDF und in der Excel-Datei steht die Nummer ohne Apostroph; in der Excel-Datei ist sie als Text gespeichert und wird deshalb ebenfalls nicht als Formel ausgeführt.

## Kassenbericht

Der Kassenbericht fasst das [Kassenbuch](finanzen.md) für den Zeitraum zusammen:

- **Anfangsbestand** am ersten Tag (Summe aller Buchungen davor)
- **Einnahmen** und **Ausgaben** je Kategorie mit Summe; Buchungen ohne Kategorie stehen unter „ohne Kategorie“
- **Ergebnis des Zeitraums** und **Endbestand** am letzten Tag

Maßgeblich ist die Art der Buchung (Einnahme oder Ausgabe), wie im Kassenbuch. Eine Einnahme mit negativem Betrag, etwa eine Rückerstattung, verringert die Einnahmen ihrer Kategorie.

Die CSV-Datei enthält dieselben Zahlen mit Dezimalpunkt (Spalten `type`, `category`, `amount`), damit du sie weiterrechnen kannst. Negative Beträge, z. B. ein negativer Anfangsbestand, stehen dort als Zahl mit Minus (`-50.00`).

## Offene Beiträge

Der Bericht **Offene Beiträge** zeigt, welche Mitglieder noch Beiträge schulden, z. B. für die Vorstandssitzung oder die Kassenprüfung. Er nimmt alle [Mitgliedsbeiträge](finanzen.md#mitgliedsbeitrage), die im Zeitraum **fällig** sind (Fälligkeit vom ersten bis einschließlich zum letzten Tag) und noch nicht vollständig bezahlt sind. Je Mitglied stehen dort:

- **Nr.** und **Name**
- **Forderung**: der Betrag dieser offenen Beiträge
- **bezahlt**: was darauf schon eingegangen ist, etwa bei einer Teilzahlung
- **offen**: was noch fehlt

Darunter steht eine **Summenzeile** für Forderung, bezahlt und offen. Vollständig bezahlte Beiträge zählen nicht mit; ein Mitglied, das alles bezahlt hat, steht nicht in der Liste. Beiträge in einer Lastschrift, deren Eingang du noch nicht bestätigt hast, gelten als offen. Ausgetretene Mitglieder mit offenen Beiträgen stehen weiter in der Liste.

Der Bericht enthält **keine Bankdaten** (IBAN, BIC, Kontoinhaber). Die CSV-Datei hat dieselben Spalten mit den Überschriften in deiner Sprache und Beträgen mit Dezimalpunkt (`85.50`), damit du sie weiterrechnen kannst; die letzte Zeile ist die Summe.

Welche Beiträge im Moment offen sind, siehst du auch im Reiter [Offene Posten](finanzen.md#offene-posten) unter Finanzen.

## Bestandserhebung

![Die Karte Bestandserhebung auf der Seite Berichte](../assets/screenshots/reports-census.png){ .screenshot }

Die **Bestandserhebung** zählt die Mitglieder für die jährliche Meldung an Landessportbund und Fachverband. Sie hat ein eigenes Feld **Jahr**; der Zeitraum oben spielt für sie keine Rolle. Voreingestellt ist das laufende Jahr. Gezählt wird zum **Stichtag 1. Januar** des gewählten Jahres:

- Mitglied ist, wer **am Stichtag oder vorher eingetreten** ist und **nicht vor dem Stichtag ausgetreten** ist. Wer genau am 1. Januar eintritt, zählt mit; wer am 31. Dezember davor ausgetreten ist, nicht. Das Austrittsdatum ist der letzte Tag der Mitgliedschaft. Fehlt das Eintrittsdatum, zählt das Mitglied mit.
- Das **Alter** ist das Alter in vollen Jahren am Stichtag. Wer am 1. Januar Geburtstag hat, ist an diesem Tag schon ein Jahr älter.
- Die **Altersgruppen** sind die des DOSB: bis 6, 7–14, 15–18, 19–26, 27–40, 41–60 und ab 61 Jahre.
- Je Altersgruppe stehen die Zahlen nach **Geschlecht**: weiblich, männlich, divers und **ohne Angabe**, dazu die Summe. Das Geschlecht trägst du bei den [Mitgliedern](mitglieder.md) ein.

Mitglieder **ohne Geburtstag** fehlen nicht, sondern stehen in einer eigenen Zeile „ohne Geburtstag“. Dort steht auch, wessen Geburtstag nach dem Stichtag liegt, denn das kann nur ein Tippfehler sein. Mitglieder ohne Geschlecht zählen in der Spalte „ohne Angabe“. So siehst du vor der Meldung, wo noch Angaben fehlen.

Der Bericht zeigt zuerst den **ganzen Verein** und danach je **Abteilung** eine eigene Tabelle, sortiert nach Namen. Wer in mehreren Abteilungen ist, zählt in jeder davon, im Gesamtverein aber nur einmal. Hat irgendein Mitglied eine Abteilung, folgt am Ende eine Tabelle **ohne Abteilung** für alle anderen. Ohne Abteilungen im Verein gibt es nur die Gesamttabelle.

Der Bericht nennt **keine Namen**, nur Zahlen. Die CSV-Datei hat die Spalten **Bereich** (Gesamt oder der Name der Abteilung), **Altersgruppe**, weiblich, männlich, divers, ohne Angabe und gesamt, mit den Überschriften in deiner Sprache. Die Zahlen überträgst du von dort in das Meldeportal deines Landessportbunds; eine direkte Übermittlung gibt es nicht.

## Inventarliste

Die **Inventarliste** führt alle Gegenstände aus dem [Inventar](inventar.md) auf, z. B. für die Versicherung oder die Kassenprüfung. Sie zeigt den **heutigen Stand**; der Zeitraum oben spielt für sie keine Rolle. Die Karte steht deshalb unter den anderen Berichten. Je Gegenstand stehen dort:

- **Bezeichnung**, **Kategorie** und **Standort**
- **Zustand**: Einsatzbereit, Beschädigt, In Reparatur oder Ausgemustert. Ausgemusterte Gegenstände stehen weiter in der Liste.
- **Menge**, **Kaufdatum** und **Kaufpreis**
- **Ausgeliehen**: an wen und seit wann, solange der Gegenstand nicht zurückgegeben ist. Ist ein Gegenstand an mehrere Mitglieder ausgeliehen, steht im PDF jede Ausleihe in einer eigenen Zeile.

Am Ende steht der **Gesamtwert**: die Summe der eingetragenen Kaufpreise. Der Kaufpreis wird dabei **nicht mit der Menge malgenommen**; trage für zehn Bälle also den Preis aller zehn ein, wenn der Gesamtwert stimmen soll. Gegenstände ohne Kaufpreis zählen nicht mit; das PDF nennt, wie viele es sind.

Die CSV-Datei hat dieselben Spalten mit den Überschriften in deiner Sprache, Kaufpreise mit Dezimalpunkt (`199.99`) und getrennte Spalten für **Ausgeliehen an** und **Ausgeliehen seit**; mehrere Ausleihen eines Gegenstands stehen dort mit `; ` getrennt. Die letzte Zeile ist der Gesamtwert.

## Wer welche Berichte sieht

Jeder Bericht hält sich an die Rechte deiner [Rolle](../erste-schritte/rollen.md):

- Die **Mitgliederliste** und die **Bestandserhebung** stehen allen offen, die Mitglieder sehen dürfen. Kontaktspalten (E-Mail, Telefon, Anschrift) gibt es nur, wenn dein Gerät Kontaktdaten sehen darf.
- Die Spalte **IBAN** gibt es nur für **Administrator** und **Kassenwart**, und nur wenn das Gerät Bankdaten sehen darf. Trainer und Schriftführer bekommen keine Bankdaten.
- Den **Kassenbericht** und die **Offenen Beiträge** sehen nur **Administrator** und **Kassenwart**, und nur wenn das Gerät die Finanzen sehen darf.
- Die **Inventarliste** sieht jeder, dessen Gerät das Inventar sehen darf. Ohne Zusammenarbeit sind das alle; in der Zusammenarbeit haben alle Standardrollen Inventarrechte, eine Rolle ohne sie sieht die Karte nicht.

In der [Zusammenarbeit](../zusammenarbeit/index.md) gilt zusätzlich, welche Bereiche die Rolle des Geräts sehen darf.

!!! note "Noch nicht enthalten"
    Das Vereinslogo im PDF folgt in einer späteren Version.
