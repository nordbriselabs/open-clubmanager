---
routes:
  - /settings
---

# Einstellungen & Datensicherung

![Einstellungen](../assets/screenshots/settings.png){ .screenshot }

## Datenbankpfad

Zeigt, welche Datenbankdatei Open ClubManager verwendet. Du kannst hier auf eine andere Datei umstellen, z. B. nach einem [Umzug auf einen neuen Computer](../migration/neuer-computer.md). Open ClubManager prüft, ob der Pfad eine gültige Datenbank ist oder dort eine angelegt werden kann.

## Sprache

Deutsch, Englisch oder Französisch. Die Einstellung gilt für dieses Gerät.

## SEPA-Lastschrift

Nur sichtbar für Administratoren und Kassenwarte. Hier hinterlegst du die Daten für den [Beitragseinzug per Lastschrift](finanzen.md#lastschrift-sepa):

- **Name des Vereins (Zahlungsempfänger)**
- **Gläubiger-ID** – von der Deutschen Bundesbank vergeben, z. B. `DE98ZZZ09999999999`
- **IBAN des Vereinskontos** und optional die **BIC** (für Inlandszahlungen nicht nötig)
- **Vorlage Verwendungszweck** – mit Platzhaltern, die beim Lauf durch die Daten des Mitglieds und Beitrags ersetzt werden

## Zuwendungsbestätigungen

Nur sichtbar für Administratoren und Kassenwarte. Hier hinterlegst du die Angaben für [Zuwendungsbestätigungen](finanzen.md#zuwendungsbestatigungen) nach amtlichem Muster:

- **Name und Anschrift des Vereins**, **Finanzamt** und **Steuernummer**
- **Art des Bescheids** (Freistellungsbescheid bzw. Anlage zum Körperschaftsteuerbescheid, oder Feststellungsbescheid nach § 60a AO), **Datum** und beim Freistellungsbescheid den **letzten Veranlagungszeitraum**
- **Begünstigte Zwecke** wie im Bescheid
- **Ort** und **Unterzeichner** für die Unterschriftszeile
- ob **Mitgliedsbeiträge steuerlich abziehbar** sind (bei Sportvereinen nicht)

Ist der Bescheid älter als 5 Jahre (Feststellung nach § 60a AO: 3 Jahre), erscheint eine Warnung.

## Zusammenarbeit

Kurzinfo zum Stand der [Zusammenarbeit](../zusammenarbeit/index.md) und Link zu ihren Einstellungen.

## Datensicherung

!!! danger "Du bist für die Sicherung verantwortlich"
    Open ClubManager speichert die Daten nur auf deinem Computer. Geht die Festplatte kaputt oder wird der Laptop gestohlen und es gibt keine Sicherung, sind die Daten weg. Bei eingeschalteter Zusammenarbeit haben zwar auch die anderen Geräte die Daten – eine Sicherung ersetzt das trotzdem nicht.

### Sicherung erstellen

Klicke auf **Jetzt sichern**. Open ClubManager erstellt eine `.zip`-Datei mit der kompletten Datenbank. Darunter siehst du, wann zuletzt gesichert wurde.

Empfehlung:

- **regelmäßig** sichern, z. B. monatlich und vor jedem Update
- die Sicherung **an einem anderen Ort** aufbewahren (USB-Stick, externe Festplatte, verschlüsselter Cloud-Speicher)
- die Sicherung **schützen** – sie enthält alle Mitglieder- und Bankdaten

### Automatische Sicherung bei Updates

Bringt ein Update Änderungen an der Datenbank mit, legt Open ClubManager beim ersten Start vorher automatisch eine Kopie der Datenbank im selben Ordner an, z. B. `clubmanager.pre-migration-v00017-20261215-101500.db` (Schemastand und Uhrzeit in UTC). Die Kopie wird geprüft, bevor die Datenbank umgestellt wird. Lässt sie sich nicht anlegen, etwa weil die Festplatte voll ist oder das Schreibrecht fehlt, bleibt die Datenbank unverändert und Open ClubManager meldet einen Fehler.

Ältere Kopien löscht Open ClubManager erst, nachdem ein Update erfolgreich durchgelaufen ist; scheitert es, bleiben alle Kopien liegen. Danach bleibt die jeweils neueste Kopie der letzten drei Schemastände erhalten. Andere Dateien, auch deine eigenen Sicherungen, rührt es nicht an. Die Kopien enthalten alle Mitglieder- und Bankdaten. Sie ersetzen keine eigene Sicherung an einem anderen Ort.

### Sicherung einspielen

1. Klicke auf **Backup-Datei auswählen (.zip)** und wähle die Sicherung.
2. Klicke auf **Backup einspielen** und bestätige.
3. **Starte Open ClubManager neu.**

Das Einspielen **überschreibt** die aktuellen Daten vollständig. Damit dabei nichts verloren geht:

- Open ClubManager **prüft die Sicherung vorher**: Sie muss eine unbeschädigte Datenbank enthalten und darf nicht aus einer neueren Version der App stammen. Ist das nicht der Fall, erscheint eine Meldung, und deine aktuellen Daten bleiben unverändert. Eine Sicherung aus einer neueren Version spielst du ein, nachdem du die App aktualisiert hast.
- Vor dem Umschalten legt Open ClubManager eine **Kopie der aktuellen Datenbank** im selben Ordner an, z. B. `clubmanager.pre-restore-20261215-101500.123.db`. Brauchst du den alten Stand wieder, kopiere die Datei, benenne die Kopie in `clubmanager.db` um, packe sie in eine `.zip`-Datei und spiele diese ein. Liegen neben der Kopie Dateien mit demselben Namen und der Endung `-wal` oder `-journal` (das kommt nur vor, wenn sich die bisherige Datenbank nicht öffnen ließ), gehören sie zur Kopie und enthalten einen Teil ihrer Daten: Verschiebe oder lösche sie nur zusammen mit der Kopie. Lösche die Kopie, wenn du sie nicht mehr brauchst – sie enthält alle Mitglieder- und Bankdaten.
- Schlägt das Einspielen fehl, bleibt die bisherige Datenbank aktiv.
- Bricht das Einspielen mittendrin ab, etwa durch einen Absturz oder Stromausfall, startet Open ClubManager beim nächsten Mal in der Regel mit der bisherigen oder schon mit der eingespielten Datenbank; die Kopie vor dem Einspielen bleibt immer erhalten. Prüfe dann den Stand und spiele die Sicherung bei Bedarf erneut ein.
- Nach einem abgebrochenen Einspielen können im selben Ordner weitere Dateien liegen, deren Name `.restore-old` oder `.restore-failed` enthält. Nach dem Einspielen einer Sicherung aus einer älteren Version kann außerdem eine Datei mit `.pre-uuid-` oder `.pre-migration-` im Namen entstehen (siehe [Automatische Sicherung bei Updates](#automatische-sicherung-bei-updates)). Sie enthalten Mitglieder- und Bankdaten. Sobald das Einspielen geklappt hat und deine Daten stimmen, kannst du sie löschen.
