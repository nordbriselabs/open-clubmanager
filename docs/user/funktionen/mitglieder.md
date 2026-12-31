---
routes:
  - /members
  - /members/mail
---

# Mitglieder

Die Mitgliederverwaltung ist das Herzstück von Open ClubManager.

![Mitgliederliste](../assets/screenshots/members.png){ .screenshot }

## Mitgliederliste

Die Tabelle zeigt alle Mitglieder. Über das Suchfeld findest du Mitglieder nach Name, E-Mail oder Mitgliedsnummer. Über die Spaltenköpfe sortierst und filterst du; nicht benötigte Spalten (z. B. IBAN) blendest du über das Spaltenmenü aus.

Über der Tabelle findest du die Aktionen für die ausgewählten Mitglieder:

| Symbol | Aktion |
|---|---|
| :material-pencil: | Ausgewähltes Mitglied bearbeiten |
| :material-delete: | Ausgewählte Mitglieder löschen |
| :material-shield-outline: | [Datenauskunft](#datenauskunft-dsgvo) für das ausgewählte Mitglied erstellen (nur Administrator) |
| :material-download: | Mitgliederliste als Excel-Datei exportieren |
| :material-upload: | Mitglieder aus einer Excel-Datei importieren |

## Mitglied anlegen oder bearbeiten

Klicke auf **Mitglied hinzufügen** oder wähle ein Mitglied aus und klicke auf das Stift-Symbol.

![Dialog „Neues Mitglied anlegen“](../assets/screenshots/member-dialog.png){ .screenshot }

Die Angaben sind in aufklappbare Abschnitte gegliedert:

| Abschnitt | Inhalt |
|---|---|
| **Persönliche Informationen** | Mitgliedsnummer, E-Mail (Pflichtfeld), Vor- und Nachname, Geburtstag, Geschlecht (weiblich, männlich, divers oder „Keine Angabe“), Telefon, Mobil, Kommentar |
| **Adresse** | Straße, PLZ, Stadt, Bundesland |
| **Bankinformationen** | Kontoinhaber, IBAN, BIC, Bank, Datum des SEPA-Mandats, Mandatsreferenz (für die [Lastschrift](finanzen.md#lastschrift-sepa), bis 35 Zeichen ohne Leerzeichen, eindeutig). Nur für **Administrator** und **Kassenwart** |
| **Mitgliedschaft** | Eintritts- und Austrittsdatum; bei bestehenden Mitgliedern das [Beitragsmodell](finanzen.md#welches-mitglied-zahlt-welches-modell) (automatisch nach Alter, ein bestimmtes Modell oder beitragsfrei – ändern dürfen es nur Administratoren und Kassenwarte) |
| **Vereinsverwaltung** | Zuordnung zu [Abteilungen, Gruppen und Rollen](vereinsstruktur.md) |
| **Familie & Erziehungsberechtigte** | [Haushalt](haushalte.md) und Erziehungsberechtigte (bei Minderjährigen) |

!!! info "Eingaben prüfen"
    Beim Speichern prüft Open ClubManager die Angaben und markiert fehlerhafte Felder direkt im Dialog: Vor- und Nachname sind Pflicht, die Mitgliedsnummer muss mindestens 1 sein, die IBAN muss zur Länge ihres Landes passen und eine stimmige Prüfziffer haben (Leerzeichen und Kleinbuchstaben sind egal), eine BIC muss 8 oder 11 Zeichen haben, der Austritt darf nicht vor dem Eintritt und der Geburtstag nicht in der Zukunft liegen. Texte sind in der Länge begrenzt (Namen 100, Kommentar 2000 Zeichen).

!!! info "„Dieses Mitglied wurde inzwischen geändert“"
    Open ClubManager speichert nicht, wenn sich ein Mitglied seit dem Öffnen des Dialogs geändert hat, zum Beispiel weil sein Haushalt eine neue Adresse oder Bankverbindung bekommen hat oder der Abgleich neue Daten gebracht hat. So überschreibst du keine neueren Angaben mit alten. Deine Eingaben bleiben im Dialog stehen. Notiere dir, was du übernehmen willst, klicke auf **Aktuellen Stand laden** (deine Eingaben gehen dabei verloren), trage die Änderung noch einmal ein und speichere.

!!! info "Mitgliedsnummern"
    Mitgliedsnummern und E-Mail-Adressen müssen eindeutig sein. Bei der [Zusammenarbeit](../zusammenarbeit/index.md) kann es passieren, dass zwei Personen gleichzeitig dieselbe Nummer vergeben – das wird dann unter [Klärungsbedarf](../zusammenarbeit/konflikte.md) angezeigt.

!!! info "Wer sieht und ändert Bankdaten?"
    Bankdaten sehen und ändern nur Konten mit der [Rolle](../erste-schritte/rollen.md) **Administrator** oder **Kassenwart**. Allen anderen fehlen der Abschnitt „Bankinformationen“, die Bankspalten in der Tabelle und im Excel-Export und die Bankfelder beim Import. Speichern sie ein Mitglied, bleiben die gespeicherten Bankdaten unverändert.

    Hat sich deine Rolle geändert, während ein Mitglied geöffnet war, schließe den Dialog und öffne ihn neu. Erst dann erscheinen die Bankdaten.

!!! info "Fehlen E-Mail, Telefon und Adresse?"
    Bei der [Zusammenarbeit](../zusammenarbeit/index.md) siehst du Kontaktdaten nur auf einem Gerät, dessen [Geräterolle](../erste-schritte/rollen.md#geraterollen-bei-der-zusammenarbeit) sie sehen darf. Sonst fehlen sie in der Tabelle, in der Suche, im Dialog und im Excel-Export. Sie sind **nur ausgeblendet, nicht gelöscht**: Speicherst du ein Mitglied, bleiben sie unverändert.

    Meldet die App, dass die Zusammenarbeit gesperrt ist, sind Kontaktdaten auf jedem Gerät ausgeblendet. Melde dich mit dem Konto neu an, mit dem die Zusammenarbeit auf diesem Computer eingerichtet wurde. Darf das Gerät sie sehen, erscheinen sie danach wieder. War ein Mitglied dabei geöffnet, schließe den Dialog und öffne ihn neu.

!!! info "Rechte bei der Zusammenarbeit"
    Bei der [Zusammenarbeit](../zusammenarbeit/index.md) bestimmt die Rolle deines Geräts, was du an Mitgliedern ändern darfst. Neue Mitglieder anlegen kann nur, wer die Stammdaten (Name, Nummer, Daten der Mitgliedschaft) ändern darf. Darf deine Rolle Kontaktdaten (E-Mail, Telefon, Adresse) oder Bankdaten nicht ändern, lass diese Felder beim Anlegen leer; sonst lehnt Open ClubManager das Speichern ab und legt nichts an.

### Neue IBAN: Mandat prüfen

Ein SEPA-Mandat gilt für ein bestimmtes Konto. Änderst du bei einem Mitglied die IBAN und lässt das Mandatsdatum stehen, zeigt der Dialog einen Hinweis. Speichern kannst du trotzdem, denn das Datum kann richtig sein, zum Beispiel wenn du nur einen Tippfehler in der IBAN korrigierst. Der [Lastschriftlauf](finanzen.md#lastschrift-sepa) prüft nur, ob ein Datum eingetragen ist, nicht, ob es zum Konto passt.

| Situation | Was tun? |
|---|---|
| Das Mandat gilt auch für die neue IBAN | Datum stehen lassen und speichern |
| Es gibt ein neues Mandat | Unter **SEPA Mandat Datum** eintragen, wann es unterschrieben wurde. Hat es eine eigene Mandatsreferenz, trage auch sie ein. |
| Das neue Mandat fehlt noch | Datum leeren. Der Lastschriftlauf zeigt die Beiträge des Mitglieds dann unter **Nicht einziehbar**, bis du das neue Datum einträgst. |

Gehört das Mitglied zu einem Haushalt, lies auch, [was für die anderen Mitglieder gilt](haushalte.md#gemeinsame-bankverbindung).

## Mitglieder löschen und austreten lassen

- **Austritt:** Trage ein Austrittsdatum ein. Das Mitglied bleibt erhalten und zählt in den Statistiken als Austritt. Open ClubManager löscht ausgetretene Mitglieder nie von selbst: Sind die Aufbewahrungsfristen deines Vereins abgelaufen, musst du sie selbst löschen.
- **Löschen:** Entfernt das Mitglied vollständig. Nutze das, wenn die Daten nicht mehr aufbewahrt werden müssen (Datenschutz: Daten nicht länger als nötig speichern). Sicherungen und automatisch angelegte Kopien der Datenbank enthalten das Mitglied weiter: deine eigenen Sicherungen, bis du sie löschst, die automatischen Kopien, bis Open ClubManager sie löscht (Kopien vor Updates nach einigen weiteren Updates, siehe [Automatische Sicherung bei Updates](einstellungen.md#automatische-sicherung-bei-updates); die übrigen in der Regel nach 30 Tagen, siehe [Automatisch angelegte Kopien](einstellungen.md#automatisch-angelegte-kopien)).

## Excel-Import

Mit dem Import übernimmst du vorhandene Mitgliederlisten. Ausführlich beschrieben unter [Von Excel umsteigen](../migration/von-excel.md).

1. **Excel-Datei auswählen** (`.xlsx`).
2. **Spalten zuordnen:** Ordne jeder Spalte deiner Datei ein Feld in Open ClubManager zu oder wähle „Ignorieren“. Lege fest, ob bestehende Mitglieder über **E-Mail** oder **Mitgliedsnummer** erkannt und aktualisiert werden. Das Geschlecht darf als `w`/`m`/`d` (oder englisch `f`/`m`/`d`) in der Datei stehen; unbekannte Werte meldet der Import als Fehler der Zeile. Sind die Kontaktdaten auf dem Gerät ausgeblendet, kannst du sie nicht zuordnen, und der Import erkennt bestehende Mitglieder nur an der **Mitgliedsnummer**.
3. **Vorschau prüfen:** Doppelte Werte werden markiert. Danach importieren.

Bekommt ein vorhandenes Mitglied durch den Import eine neue IBAN und bleibt das alte Mandatsdatum, wird die Zeile gespeichert. Eine Benachrichtigung nennt danach die betroffenen Zeilen der Datei. Prüfe bei diesen Mitgliedern [das Mandat](#neue-iban-mandat-prufen).

## Excel-Export

Exportiert die Mitgliederliste als `memberlist.xlsx`, z. B. für Serienbriefe oder als Liste für die Jahreshauptversammlung.

!!! warning "Exportierte Dateien sind nicht geschützt"
    Eine exportierte Excel-Datei enthält personenbezogene Daten und unterliegt nicht mehr dem Schutz von Open ClubManager. Gib sie nur weiter, wenn nötig, und lösche sie, wenn du sie nicht mehr brauchst.

## Mitglieder anschreiben

Für Einladungen, Infos oder Beitragserinnerungen stellst du hier die Empfänger zusammen und gibst sie an dein eigenes Mailprogramm weiter. Open ClubManager verschickt selbst keine E-Mails und braucht dafür keine Einrichtung.

Klicke in der Mitgliederliste auf **Anschreiben** und wähle die Empfänger aus:

| Filter | Wirkung |
|---|---|
| **Gruppen, Abteilungen, Rollen** | Mitglieder, die in mindestens einer der gewählten Gruppen (Abteilungen, Rollen) sind. Leer heißt: kein Filter. |
| **Status** | Aktive Mitglieder (ohne Austritt oder mit Austritt in der Zukunft), ausgetretene oder alle |
| **Nur mit offenem Beitrag** | Mitglieder mit mindestens einem unbezahlten [Beitrag](finanzen.md). Nur für Rollen, die die Finanzen sehen dürfen. |

Mehrere Filter gelten zusammen, z. B. „Gruppe Jugend“ und „Abteilung Fußball“ ergibt die Jugendlichen der Fußballabteilung.

Für die Mitglieder **mit E-Mail-Adresse** hast du drei Wege:

- **BCC-Liste kopieren:** kopiert alle Adressen in die Zwischenablage. Füge sie in deinem Mailprogramm in das Feld **BCC** ein. Outlook erwartet ein Semikolon als Trennzeichen; stelle es vorher unter **Trennzeichen** ein.
- **Im Mailprogramm öffnen:** öffnet eine neue E-Mail mit allen Adressen in BCC. Bei sehr vielen Adressen ist das nicht möglich, weil Mailprogramme lange Links abschneiden; dann kopierst du die Liste.
- **E-Mail-Liste (CSV):** speichert Nummer, Name und E-Mail-Adresse als Datei.

!!! warning "Immer BCC verwenden"
    Setze die Adressen nie in **An** oder **CC**. Sonst sieht jeder Empfänger die Adressen aller anderen Mitglieder.

Darunter stehen die ausgewählten Mitglieder **ohne E-Mail-Adresse**, mit ihrer Anschrift. Über **Briefliste (CSV)** speicherst du sie als Datei, z. B. für einen Serienbrief.

Wer die Kontaktdaten der Mitglieder nicht sehen darf (siehe [Personen und Geräte](../zusammenarbeit/personen-geraete.md)), bekommt keine Empfängerliste. Gesendete E-Mails protokolliert Open ClubManager nicht; das übernimmt dein Mailprogramm.

!!! warning "Exportierte Listen sind nicht geschützt"
    Kopierte Adressen und CSV-Dateien unterliegen nicht mehr dem Schutz von Open ClubManager. Lösche die Dateien, wenn du sie nicht mehr brauchst.

## Datenauskunft (DSGVO)

Jedes Mitglied hat das Recht zu erfahren, welche Daten der Verein über es speichert (Art. 15 DSGVO), und sie in einem maschinenlesbaren Format zu bekommen (Art. 20 DSGVO).

Die Datenauskunft muss vollständig sein und enthält deshalb auch Bankdaten und Beiträge. Erstellen kann sie nur ein **Administrator**, und nur auf einem Gerät, das alle diese Daten sehen darf.

Wähle das Mitglied aus und klicke auf das Schild-Symbol → **Datenauskunft erstellen**:

- **Lesbarer Bericht (PDF)** – zum Ausdrucken oder Verschicken an das Mitglied
- **Maschinenlesbare Daten (JSON)** – für die Datenübertragbarkeit

Mehr unter [Datenschutz](../datenschutz.md).
