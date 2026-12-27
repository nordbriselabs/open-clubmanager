---
routes:
  - /settings
---

# Einstellungen & Datensicherung

![Einstellungen](../assets/screenshots/settings.png){ .screenshot }

## Datenbankpfad

Zeigt, welche Datenbankdatei Open ClubManager verwendet. Du kannst hier auf eine andere Datei umstellen, z. B. nach einem [Umzug auf einen neuen Computer](../migration/neuer-computer.md). Open ClubManager prüft, ob der Pfad eine gültige Datenbank ist oder dort eine angelegt werden kann.

**Datenbank nicht gefunden:** Liegt am eingestellten Pfad keine Datei, zum Beispiel weil das Laufwerk mit der Datenbank nicht verbunden ist, legt Open ClubManager von sich aus nichts an. Nach der Anmeldung erscheint die Meldung **Datenbank nicht gefunden**. Verbinde das Laufwerk und starte Open ClubManager neu.

Klickst du in diesem Zustand auf **Speichern**, ohne den Datenbankpfad zu ändern, oder [spielst du eine Sicherung ein](#sicherung-einspielen), fragt Open ClubManager vorher nach (**Datenbank nicht gefunden: trotzdem fortfahren?**). Bis du bestätigst, wird nichts angelegt. Bestätige nur, wenn die Datei wirklich verloren ist. Gehört der Ordner zu einem Laufwerk, das nicht verbunden ist, liegen die Daten sonst auf einem anderen Datenträger, womöglich unverschlüsselt. Sobald das Laufwerk wieder verbunden ist, verdeckt es diese Datei: Du siehst wieder die alte Datenbank, und alles, was du inzwischen eingegeben hast, scheint weg zu sein. Brich im Zweifel mit **Abbrechen** ab.

Bei der Ersteinrichtung und beim Wechsel auf einen anderen Pfad fragt Open ClubManager nicht nach.

Läuft gerade ein Abgleich der [Zusammenarbeit](../zusammenarbeit/index.md), wartet der Wechsel, bis er fertig ist. Endet der Abgleich nicht innerhalb von 30 Sekunden (etwa weil der gemeinsame Ordner nicht erreichbar ist), wird die Datenbank nicht gewechselt und die bisherige bleibt aktiv; versuche es dann später erneut.

Das gilt für den Wechsel bei der Zusammenarbeit:

- **Ältere Kopie derselben Datenbank:** Die Daten (Mitglieder, Beiträge …) haben danach zunächst den Stand der Kopie; beim nächsten Abgleich kommen alle Änderungen zurück, die seitdem geteilt wurden, auch deine eigenen. Den Abgleich dreht der Wechsel nicht zurück: Den Stand von Rollen und Geräten, die Zahl deiner bereits geteilten Änderungen, benutzte Einladungen und die Schlüssel übernimmt Open ClubManager in die Kopie. Einladungen, die noch offen waren, gelten nicht mehr. Die bisherige Datei wird nicht verändert. Lass die Kopie im Ordner der bisherigen Datenbank: Dort liegen im Unterordner `keys` die Schlüssel deines Geräts, ohne die es nicht abgleichen kann.
- **Gleicht danach erst vollständig ab und entfernt erst dann Geräte.** Bis dahin kennt dein Computer vielleicht nicht alle Änderungen der anderen, und der Dialog **Gerät entfernen** [warnt davor](../zusammenarbeit/personen-geraete.md#dieser-computer-kennt-nicht-alle-anderungen). Diese Warnung kommt nach jedem Wechsel zu einer anderen Datei mit einem Verein.
- **Synchronisierung gesperrt:** Passt der Stand der Kopie nicht sicher zu dem der bisherigen Datenbank, wird in der Kopie nichts geteilt, und oben erscheint ein Hinweis. Stelle dann wieder die bisherige Datei ein.
- **Wechsel abgelehnt:** Ist die Synchronisierung schon in der bisherigen Datenbank gesperrt, etwa [nach dem Einspielen einer Sicherung](#sicherung-einspielen), und passt die gewählte Datei nicht sicher dazu, wechselt Open ClubManager nicht. Die gewählte Datei wird dabei nicht gesperrt. Hebe zuerst die Sperre der bisherigen Datenbank auf und wechsle erst danach. Auch der Wechsel zu einer schon gesperrten Datei kann abgelehnt werden, wenn sie einen Sync-Stand kennt, der sonst verloren ginge. Gleiche dann erst vollständig ab und versuche es erneut.
- **Anderer Verein oder neue Datei:** Der Wechsel überträgt nichts von einer Datei in die andere.
- **Wechsle direkt** zu der Kopie, nicht über eine andere Datei dazwischen, und tausche die Datenbankdatei nicht außerhalb der App aus. Sonst kann Open ClubManager den Stand nicht übernehmen, und deine nächsten Änderungen kommen bei den anderen vielleicht nicht an.

### Leere Datenbankdatei mit Journal

Neben einer Datenbank können Journaldateien liegen. Sie heißen wie die Datenbank und enden auf `-wal`, `-shm` oder `-journal`. In ihnen können die letzten Änderungen stecken, bevor sie in der Datenbank ankommen.

Ist die Datenbankdatei **leer** (0 Byte) oder fehlt sie, während noch eine solche Journaldatei daneben liegt, kann Open ClubManager nicht erkennen, wozu diese gehört. Sie könnte die letzte Spur deiner Vereinsdaten sein. Deshalb legt Open ClubManager dort **keine Datenbank an und spielt keine Sicherung ein**, auch nicht nach einer Bestätigung. Es zeigt eine Meldung und verändert nichts. Das gilt für jeden Datenbankpfad, den du wählst, auch bei der Ersteinrichtung.

Liegt die Datenbank sonst auf einem Laufwerk, das gerade nicht verbunden ist, verbinde es zuerst und starte Open ClubManager neu. Liegt im Ordner der Datenbank auch eine Datei `clubmanager.db.restore-old` (ohne weitere Endung), folge stattdessen den Schritten unter [Automatisch angelegte Kopien](#automatisch-angelegte-kopien): Sie ist deine bisherige Datenbank. Sonst gehst du so vor:

1. Schließe Open ClubManager.
2. Kopiere **alle** Dateien des Ordners auf ein verschlüsseltes Laufwerk, nicht in den gemeinsamen oder einen anderen Cloud-Ordner. Die Kopien können Mitglieder- und Bankdaten enthalten, sind selbst **nicht verschlüsselt** und werden nicht automatisch gelöscht.
3. Verschiebe die leere `clubmanager.db`, falls sie da ist, **zusammen mit** ihren Journaldateien in einen anderen Ordner: `clubmanager.db-wal`, `clubmanager.db-shm` und `clubmanager.db-journal`, dazu `clubmanager.db.restore-old-wal` und `clubmanager.db.restore-old-journal`, soweit vorhanden. Lösche keine davon. Alle anderen Dateien und der Ordner `keys` bleiben, wo sie sind.
4. Ist der Datenbankpfad ein symbolischer Link, liegen die Dateien im Ordner, auf den er zeigt. Sieh auch neben dem Link nach: Liegt dort eine Datei mit seinem Namen und der Endung `-wal` oder `-journal`, kopiere und verschiebe sie ebenso. Der Link selbst bleibt.
5. Starte Open ClubManager und [spiele deine Sicherung ein](#sicherung-einspielen). Open ClubManager fragt nach, weil am Datenbankpfad jetzt keine Datei mehr liegt. Klicke auf **Trotzdem hier einspielen**. Hast du keine `.zip`-Sicherung, sieh nach, ob im Ordner noch eine [automatisch angelegte Kopie](#automatisch-angelegte-kopien) liegt.
6. Prüfe, ob alles da ist, und trage Fehlendes von Hand nach. Hebe die Kopien und die verschobenen Dateien auf, bis du sicher bist, dass nichts fehlt. Lösche sie erst dann und leere den Papierkorb.

Aus einer Journaldatei **allein** lassen sich Daten meist nicht wiederherstellen, und Open ClubManager hat dafür keine Funktion. Verlass dich deshalb nicht darauf.

## Sprache

Deutsch, Englisch oder Französisch. Die Einstellung gilt für dieses Gerät.

## Ausdrucke

Vereinsname, Logo, Akzentfarbe, Schrift, Fußzeile und Seitenzahlen der PDFs legst du in der [Druckvorlage](druckvorlage.md) fest. Klicke dazu auf **Druckvorlage öffnen**. Der frühere **Vereinsname für Ausdrucke** ist dort aufgegangen.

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

Bringt ein Update Änderungen an der Datenbank mit, legt Open ClubManager beim ersten Start vorher automatisch eine Kopie der Datenbank im selben Ordner an, z. B. `clubmanager.pre-migration-v00017-20261215-101500.123.db` (Schemastand und Uhrzeit in UTC mit Millisekunden; ist der Name schon belegt, folgt eine Zahl wie `-1`). Die Kopie wird geprüft und vollständig auf die Festplatte geschrieben, bevor die Datenbank umgestellt wird. Solange sie entsteht, endet ihr Name auf `.tmp`. Lässt sie sich nicht anlegen, etwa weil die Festplatte voll ist oder das Schreibrecht fehlt, bleibt die Datenbank unverändert und Open ClubManager meldet einen Fehler.

Die Kopien enthalten alle Mitglieder- und Bankdaten, auch von Personen, die du inzwischen in der App gelöscht hast. Damit sie sich nicht unbegrenzt ansammeln, räumt Open ClubManager nach einem **gelungenen** Update auf:

- Von jedem Datenbankstand (die Zahl nach `v` im Namen) bleibt nur die **neueste Kopie**, und das für die **drei jüngsten Stände**. Die Kopie, die gerade vor dem Update entstanden ist, bleibt immer, auch wenn die Uhr des Computers zurückgestellt wurde.
- Ältere Kopien werden gelöscht, zusammen mit den gleichnamigen Dateien mit der Endung `-wal`, `-shm` oder `-journal`.
- **Scheitert ein Update**, wird nichts gelöscht. Auch wenn es bei mehreren Starts hintereinander scheitert, bleibt so die Kopie von vor dem Update erhalten.
- Beim **Einspielen einer Sicherung** aus einer älteren Version entsteht ebenfalls eine Kopie vor dem Update. Aufgeräumt wird dabei erst, wenn das Einspielen gelungen ist. Scheitert es und bleibt die bisherige Datenbank in Gebrauch, wird keine ältere Kopie gelöscht.
- Willst du eine dieser Kopien als Datenbank öffnen (über den Datenbankpfad), **kopiere sie vorher an einen anderen Ort oder gib ihr einen anderen Namen**. Öffnest du sie unter ihrem Namen im selben Ordner, kann sie beim nächsten gelungenen Update der ursprünglichen Datenbank gelöscht werden. Bei der Zusammenarbeit gib ihr einen anderen Namen im selben Ordner; was dabei mit dem Abgleich passiert, steht unter [Datenbankpfad](#datenbankpfad).
- Gelöscht werden nur Dateien im Ordner der Datenbank, deren Name genau so aufgebaut ist wie oben. Dateien mit `.tmp` am Ende, die Kopien vor dem Einspielen (`.pre-restore-`), Kopien mit `.pre-uuid-`, Kopien anderer Datenbanken und deine eigenen Kopien bleiben unberührt. Willst du eine Kopie länger aufheben, kopiere sie an einen anderen Ort oder gib ihr einen anderen Namen.
- Lässt sich eine Kopie nicht löschen, startet Open ClubManager trotzdem; die übrigen alten Kopien werden gelöscht, und beim nächsten gelungenen Update wird es erneut versucht.

Brauchst du eine Kopie nicht mehr, kannst du sie auch selbst früher löschen. Sie ersetzen keine eigene Sicherung an einem anderen Ort.

Bricht das Anlegen ab, etwa durch einen Absturz oder Stromausfall, kann eine Datei mit `.tmp` am Ende übrig bleiben (dazu vielleicht gleichnamige Dateien mit `-wal`, `-shm` oder `-journal`). Sie ist **nicht verschlüsselt** und kann alle Mitglieder- und Bankdaten enthalten. Open ClubManager kümmert sich **beim nächsten Start** selbst darum, auch wenn dabei keine neue Kopie entsteht oder die Festplatte voll ist: Wurde die Datenbank seitdem nicht umgestellt, wird die `.tmp`-Datei gelöscht, denn die Datenbank enthält dann alles, was auch in ihr steht. Wurde die Datenbank seitdem umgestellt, kann die `.tmp`-Datei die einzige Kopie von vorher sein (etwa nach einem Stromausfall unter Windows oder auf einem Netzlaufwerk). Dann wird sie geprüft und als fertige Kopie ohne `.tmp` behalten; geht das nicht, bleibt sie unverändert liegen und du kannst sie selbst löschen, wenn du sie nicht brauchst. Betroffen sind nur Dateien, deren Name genau eine solche automatische Kopie mit `.tmp` ist; fertige Kopien ohne `.tmp` bleiben liegen.

### Sicherung einspielen

1. Klicke auf **Backup-Datei auswählen (.zip)** und wähle die Sicherung.
2. Klicke auf **Backup einspielen** und bestätige.
3. **Starte Open ClubManager neu.**

Das Einspielen **überschreibt** die aktuellen Daten vollständig. Damit dabei nichts verloren geht:

- Open ClubManager **prüft die Sicherung vorher**: Sie muss eine unbeschädigte Datenbank enthalten und darf nicht aus einer neueren Version der App stammen. Ist das nicht der Fall, erscheint eine Meldung, und deine aktuellen Daten bleiben unverändert. Eine Sicherung aus einer neueren Version spielst du ein, nachdem du die App aktualisiert hast.
- Vor dem Umschalten legt Open ClubManager eine **Kopie der aktuellen Datenbank** im selben Ordner an, z. B. `clubmanager.pre-restore-20261215-101500.123.db`. Brauchst du den alten Stand wieder, kopiere die Datei, benenne die Kopie in `clubmanager.db` um, packe sie in eine `.zip`-Datei und spiele diese ein. Liegen neben der Kopie Dateien mit demselben Namen und der Endung `-wal` oder `-journal` (das kommt nur vor, wenn sich die bisherige Datenbank nicht öffnen ließ), gehören sie zur Kopie und enthalten einen Teil ihrer Daten: Verschiebe oder lösche sie nur zusammen mit der Kopie.
- Nach dem Einspielen zeigt Open ClubManager unter der Schaltfläche, **wo die Kopie liegt**. Die Kopie ist **nicht verschlüsselt** und enthält alle Mitglieder- und Bankdaten, auch von Personen, die du später in der App löschst. Deshalb hebt Open ClubManager sie nicht unbegrenzt auf:
    - Es bleibt nur die **neueste Kopie** erhalten. Spielst du erneut eine Sicherung ein, werden ältere Kopien gelöscht; darauf weist auch die Abfrage vor dem Einspielen hin.
    - Die Kopie wird **nach 30 Tagen** gelöscht, und zwar beim ersten Start von Open ClubManager danach. Das Datum steht im Hinweis nach dem Einspielen.
    - Ausnahme: Solange die **Synchronisierung nach dem Einspielen gesperrt** ist (siehe unten) oder sich nicht lesen lässt, ob sie gesperrt ist, löscht Open ClubManager **keine** dieser Kopien – weder nach 30 Tagen noch beim erneuten Einspielen. Zum Aufheben der Sperre brauchst du die Kopie von vor der Sperre, und das muss nicht die neueste sein. Sobald die Sperre aufgehoben ist, gelten wieder die Regeln oben.
    - Gelöscht werden nur Dateien, deren Name genau einem der Muster unter [Automatisch angelegte Kopien](#automatisch-angelegte-kopien) entspricht (mit ihren `-wal`-, `-shm`- und `-journal`-Dateien), und nur im Ordner der Datenbank. Deine Datenbank selbst, deine `.zip`-Sicherungen, die Kopien vor Updates (`.pre-migration-`) und andere Dateien bleiben unberührt.
    - Willst du den alten Stand länger aufheben, erstelle vor dem Einspielen eine Sicherung über **Jetzt sichern** oder kopiere die Datei an einen sicheren Ort. Brauchst du die Kopie nicht mehr, kannst du sie auch selbst früher löschen.
- Fragt Open ClubManager **Datenbank nicht gefunden: trotzdem fortfahren?**, liegt am eingestellten Datenbankpfad keine Datei, und es wurde noch nichts eingespielt. Liegt die Datenbank auf einem Laufwerk, das gerade nicht verbunden ist, klicke auf **Abbrechen**, verbinde das Laufwerk und starte Open ClubManager neu. Klicke nur dann auf **Trotzdem hier einspielen**, wenn die Datei wirklich verloren ist. Mehr dazu steht unter [Datenbankpfad](#datenbankpfad).
- Meldet Open ClubManager, dass die Datei am Datenbankpfad **leer ist oder fehlt, aber eine Journaldatei daneben liegt**, wurde nichts eingespielt und nichts verändert. Lösche keine der Dateien und folge den Schritten unter [Leere Datenbankdatei mit Journal](#leere-datenbankdatei-mit-journal).
- Schlägt das Einspielen fehl, bleibt die bisherige Datenbank aktiv.
- Meldet Open ClubManager, dass **neben der Datenbank eine Journaldatei liegt** und deshalb nichts eingespielt wurde, steckt in ihr vielleicht deine letzte Änderung aus der Zeit vor einem früheren, abgebrochenen Einspielen. Sie passt nur zur bisherigen Datenbank. Deshalb ersetzt Open ClubManager diese erst, wenn es beide zusammen aufheben konnte. Deine Daten bleiben unverändert. Schaffe freien Speicherplatz auf dem Laufwerk der Datenbank, mindestens so viel, wie sie groß ist, starte Open ClubManager neu und spiele die Sicherung erneut ein. Lösche und verschiebe die Journaldatei nicht. Mehr dazu steht unter [Automatisch angelegte Kopien](#automatisch-angelegte-kopien).
- Wird während des Einspielens der **Datenbankpfad** geändert, wird nichts eingespielt und keine der beiden Datenbanken verändert. Open ClubManager verwendet dann die neu gewählte Datenbank; spiele die Sicherung erneut ein, wenn du sie dort haben willst.
- **Bei der [Zusammenarbeit](../zusammenarbeit/index.md)** dreht das Einspielen den Abgleich nicht zurück: Den Stand von Rollen und Geräten, die Zahl deiner bereits geteilten Änderungen, benutzte Einladungen und die Schlüssel übernimmt Open ClubManager aus der bisherigen Datenbank in die eingespielte. Die Daten selbst (Mitglieder, Beiträge …) haben danach zunächst den Stand der Sicherung; beim nächsten Abgleich kommen alle Änderungen zurück, die seitdem geteilt wurden, auch deine eigenen ([mehr dazu](../migration/updates-datensicherung.md#zuruckgehen-zusammenarbeit)). Lässt sich die Sicherung nicht sicher abgleichen – etwa weil sie zu einem anderen Verein oder einem anderen Gerät gehört, oder weil sich der Sync-Stand der bisherigen Datenbank nicht lesen ließ –, bleibt die **Synchronisierung gesperrt**, und oben erscheint ein Hinweis. Du kannst lokal weiterarbeiten, aber nichts wird geteilt. Die Sperre hebst du auf, indem du die Kopie von vor dem Einspielen wieder einspielst. Wartet das Gerät noch auf die Bestätigung seines Beitritts, kannst du den Beitritt auch abbrechen und mit einer neuen Einladung erneut beitreten. Einen anderen Weg, die Sperre aufzuheben, gibt es derzeit nicht; bewahre die Kopie deshalb auf, bis der Abgleich wieder läuft. Hast du während der Sperre weitere Sicherungen eingespielt, nimm dafür die Kopie, die beim Einspielen entstanden ist, das die Sperre ausgelöst hat – nicht die neueste. Open ClubManager löscht keine Kopie, solange die Sperre besteht. Läuft gerade ein Abgleich, der nicht innerhalb von 30 Sekunden endet (etwa weil der gemeinsame Ordner nicht erreichbar ist), wird nichts eingespielt und deine Daten bleiben unverändert; versuche es dann später erneut.
- **Gleicht bei der Zusammenarbeit nach dem Einspielen erst vollständig ab, bevor ihr ein Gerät entfernt.** Sonst können dessen neuere Änderungen bei allen verloren gehen ([mehr dazu](../migration/updates-datensicherung.md#zu-einer-sicherung-zuruckgehen)).
- Bricht das Einspielen mittendrin ab, etwa durch einen Absturz oder Stromausfall, startet Open ClubManager beim nächsten Mal entweder mit der unveränderten bisherigen oder mit der fertig eingespielten Datenbank. Auch dann ist bei der Zusammenarbeit alles übernommen, was oben beschrieben ist. Prüfe, welchen Stand du siehst, und spiele die Sicherung bei Bedarf erneut ein. Eine Kopie vor dem Einspielen, die schon fertig war, bleibt erhalten (bis sie wie oben beschrieben gelöscht wird).
- Nach einem abgebrochenen Einspielen können im selben Ordner weitere Dateien liegen, deren Name `.restore-old`, `.restore-failed`, `.restore-aside` oder `.discarded-restore` enthält, nach einem fehlgeschlagenen eine mit `.discarded-restore`. Nach dem Einspielen einer Sicherung aus einer älteren Version kann außerdem eine Datei mit `.pre-uuid-` oder `.pre-migration-` im Namen entstehen (siehe [Automatische Sicherung bei Updates](#automatische-sicherung-bei-updates)). Sie enthalten Mitglieder- und Bankdaten. Sobald das Einspielen geklappt hat und deine Daten stimmen, kannst du sie löschen. Was Open ClubManager selbst wann löscht, steht im nächsten Abschnitt.

### Automatisch angelegte Kopien

Open ClubManager legt in einigen Fällen selbst Kopien der Datenbank im Ordner der Datenbank an. Alle sind **nicht verschlüsselt** und enthalten Mitglieder- und Bankdaten, auch von Personen, die du inzwischen in der App gelöscht hast. Damit Löschungen in der App diese Kopien irgendwann auch erreichen, löscht Open ClubManager die meisten davon nach 30 Tagen:

| Datei (Beispiel für `clubmanager.db`) | Wann entsteht sie? | Wie lange bleibt sie? |
|---|---|---|
| `clubmanager.pre-restore-<Datum>-<Uhrzeit>.db` | beim Einspielen einer Sicherung: die bisherige Datenbank | nur die neueste, höchstens 30 Tage |
| `clubmanager.db.restore-old-<Datum>-<Uhrzeit>` | nach einem Einspielen, das abgebrochen ist oder bei dem sich die bisherige Datenbank am Ende nicht löschen ließ (etwa weil ein Virenscanner sie offen hielt): Dateien der bisherigen Datenbank | 30 Tage |
| `clubmanager.db.restore-failed-<Datum>-<Uhrzeit>-wal` (oder `-shm`, `-journal`) | nach einem abgebrochenen Einspielen: Teile der eingespielten oder der bisherigen Datenbank | 30 Tage |
| `clubmanager.db.restore-failed-<Datum>-<Uhrzeit>` | nur bei einem symbolischen Link: die Datenbank, bevor Open ClubManager Änderungen aus einer `-wal`-Datei neben dem Link übernommen hat (siehe unten) | 30 Tage |
| `clubmanager.db.restore-aside-<Datum>-<Uhrzeit>-wal` (oder `-shm`, `-journal`) | nach einem abgebrochenen Einspielen: eine Datei der bisherigen Datenbank, die Open ClubManager nicht sicher zuordnen konnte und deshalb nicht zurückgelegt hat (siehe unten) | 30 Tage |
| `clubmanager.db.restore-aside-<Datum>-<Uhrzeit>` | eine Kopie der Datenbankdatei, die zu der `-wal`- oder `-journal`-Datei mit demselben Datum und derselben Uhrzeit gehört: der Stand, als Open ClubManager diese Datei nicht zurückgelegt hat. Sie liegt immer im Ordner der Datenbank | 30 Tage |
| `clubmanager.db.discarded-restore-<Datum>-<Uhrzeit>` | nach einem fehlgeschlagenen oder abgebrochenen Einspielen einer Sicherung aus einer älteren Version: die beim Einspielen angelegte Kopie vor dem Update der eingespielten Datenbank. So verdrängt sie nicht die Kopie deiner eigenen Datenbank vor einem Update | 30 Tage |
| `clubmanager.pre-uuid-<Datum>-<Uhrzeit>.db` | beim Umstellen einer Datenbank aus einer sehr alten Version | 30 Tage, aber erst, wenn die Umstellung geklappt hat |
| `clubmanager-vor-beitritt-<Datum>-<Uhrzeit>.db` | bevor deine Vereinsdaten auf diesem Gerät durch die eines Vereins ersetzt werden: beim [Beitritt](../zusammenarbeit/beitreten.md) oder mit dem [Notfallschlüssel](../zusammenarbeit/notfallschluessel.md) | 30 Tage, beim Notfallschlüssel mindestens (siehe unten) |
| `clubmanager-vor-neuanlegen-<Datum>-<Uhrzeit>.db` | bevor du [einen angefangenen Verein zurücknimmst](../zusammenarbeit/einrichten.md#wenn-das-einrichten-abbricht) | 30 Tage |
| `clubmanager.pre-migration-v<Stand>-<Datum>-<Uhrzeit>.db` | vor einem Update, das die Datenbank ändert (siehe [oben](#automatische-sicherung-bei-updates)) | je Stand die neueste, für die drei jüngsten Stände; gelöscht wird nach einem gelungenen Update |

So geht Open ClubManager dabei vor:

- Das Alter ergibt sich aus Datum und Uhrzeit im Dateinamen (in UTC). Gelöscht wird beim **ersten Start** nach Ablauf der 30 Tage, zusammen mit den gleichnamigen Dateien mit der Endung `-wal`, `-shm` oder `-journal`. Dateien, deren Name nicht genau so aufgebaut ist, bleiben liegen.
- Liegt das Datum im Dateinamen **mehr als einen Tag in der Zukunft**, ging die Uhr des Computers beim Anlegen vor. Open ClubManager benennt die Kopie dann beim Start um: Sie bekommt das aktuelle Datum, und ab dann laufen die 30 Tage. Zeigt die Uhr ein Datum **vor Dezember 2026**, geht sie nach, und Open ClubManager benennt nichts um. Eine falsche Uhr, die ein späteres Datum zeigt, erkennt Open ClubManager nicht: Dann kann eine Kopie **kürzer oder länger als 30 Tage** liegen bleiben. Prüfe deshalb Datum und Uhrzeit des Computers, bevor du eine Sicherung einspielst.
- Kopien mit `-vor-beitritt-` oder `-vor-neuanlegen-` können der **einzige Rest deiner früheren Daten** sein. Steht die Uhrzeit im Namen ohne Millisekunden (`…-101500.db`, nicht `…-101500.123.db`), läuft noch keine Frist: So heißen Kopien aus früheren Versionen, die Kopien beim Notfallschlüssel und alle, bei deren Anlegen die Uhr ein Datum vor Dezember 2026 zeigte. Open ClubManager gibt ihnen beim nächsten Start mit richtiger Uhr das aktuelle Datum, und erst ab dann laufen die 30 Tage. Solange eine Wiederherstellung mit dem Notfallschlüssel [unterbrochen](../zusammenarbeit/notfallschluessel.md#die-wiederherstellung-wurde-unterbrochen) ist, löscht es keine dieser Kopien. Danach bleiben die Kopien aus dieser Wiederherstellung noch mindestens 30 Tage. Für eine ältere Kopie gilt das nur, wenn du Open ClubManager während der Unterbrechung neu gestartet hast. Sonst behält sie ihre bisherige Frist. Willst du eine länger behalten, verschiebe sie in einen anderen Ordner, am besten auf ein verschlüsseltes Laufwerk.
- Liegen **zwei Datenbanken** nebeneinander, deren Namen sich nur in der Endung unterscheiden (etwa `clubmanager.db` und `clubmanager.sqlite`), kann Open ClubManager Kopien ohne Frist keiner von beiden sicher zuordnen. Dasselbe gilt, wenn die zweite Datenbank beschädigt ist oder nur noch andere Dateien von ihr da sind. Diese Kopien bleiben dann **ohne Frist** liegen. Sie sind **nicht verschlüsselt**: Lösche sie selbst, wenn du sie nicht mehr brauchst, oder lege die zweite Datenbank mit ihren Dateien in einen eigenen Ordner. Gehört eine der Kopien zu ihr, verschiebe diese vorher mit, denn für zurückgelassene Kopien laufen ab dem nächsten Start die 30 Tage. Auch eine Datei, die nie eine Datenbank war, zählt als zweite, wenn sie bis auf die Endung genauso heißt und keine Endung oder `.db`, `.db3`, `.sqlite` oder `.sqlite3` hat: Gib ihr einen ganz anderen Namen oder verschiebe sie, dann beginnt die Frist beim nächsten Start.
- Bricht das Umbenennen ab, bleibt eine leere Datei mit `.restamp-` im Namen liegen. Lösche sie nicht: Open ClubManager erkennt daran, welche Dateien zusammengehören, bringt das Umbenennen beim nächsten Start zu Ende und löscht sie dann selbst.
- Solange die **Synchronisierung nach dem Einspielen gesperrt** ist oder sich nicht lesen lässt, ob sie gesperrt ist, wird **nichts** gelöscht oder umbenannt.
- Lässt sich eine Datei nicht löschen, startet Open ClubManager trotzdem und versucht es beim nächsten Start erneut.
- Eine Datei `clubmanager.db.restore-old` **ohne** Datum und Uhrzeit ist die bisherige Datenbank eines abgebrochenen Einspielens. Liegt `clubmanager.db` daneben, war das Einspielen fertig: Die Datei bekommt beim nächsten Start Datum und Uhrzeit dieses Starts, und ab dann laufen die 30 Tage. Fehlt `clubmanager.db`, ist sie **deine Datenbank – lösche sie nicht**: Open ClubManager holt sie beim nächsten Start zurück. Gelingt das nicht, etwa weil ein anderes Programm sie offen hält, legt Open ClubManager an dieser Stelle auch keine neue Datenbank an und spielt keine Sicherung ein. Schließe dann das andere Programm und starte Open ClubManager neu. Dasselbe gilt für eine Datei `clubmanager.db.restore-old-wal` oder `clubmanager.db.restore-old-journal`: Sie kann deine letzten Änderungen enthalten, lösche sie nicht. Open ClubManager legt sie beim nächsten Start zurück neben die Datenbank. Geht das nicht mehr, weil die Datenbank inzwischen ohne sie weiterverwendet wurde oder eine eigene solche Datei hat, bekommt sie Datum und Uhrzeit (übernächster Punkt) und bleibt so nicht ohne Frist liegen.
- Steht **oben auf jeder Seite „Letzte Änderungen sind noch nicht gesichert“**, konnte Open ClubManager eine solche Datei `clubmanager.db.restore-old-wal` (oder `-journal`) nicht zusammen mit einer Kopie der Datenbank aufheben, meist weil der Speicherplatz nicht reicht. Den Hinweis sehen nur Administratoren; er nennt die Dateien. Sie bleiben unverändert liegen und werden **nicht** nach 30 Tagen gelöscht. Schaffe freien Speicherplatz auf dem Laufwerk der Datenbank und starte Open ClubManager neu: Es versucht es bei jedem Start erneut und auch vor jedem Einspielen einer Sicherung. Gelingt es, erscheint stattdessen der Hinweis aus dem nächsten Punkt. Gib bis dahin möglichst nichts Neues ein, und lösche und verschiebe die Dateien nicht. Schließt du den Hinweis, kommt er nach einem Neustart wieder. Bleibt er trotz genug Speicherplatz, prüfe, ob ein anderes Programm die Dateien offen hält oder der Ordner schreibgeschützt ist.
- Auch eine Datei `clubmanager.db.restore-aside-<Datum>-<Uhrzeit>-wal` (oder `-journal`) kann deine **letzten Änderungen** enthalten: Open ClubManager legt sie nach einem abgebrochenen Einspielen beiseite, wenn sie nicht zur Datenbank zu passen scheint. Sicher erkennen lässt sich das nicht: Wurde die Datenbank zuletzt nur teilweise aus dieser Datei aufgefüllt, sieht sie neuer aus, braucht die Datei aber noch. Deshalb kopiert Open ClubManager vorher die Datenbankdatei unter denselben Namen ohne Endung (`clubmanager.db.restore-aside-<Datum>-<Uhrzeit>`). Beide gehören zusammen. Administratoren sehen danach **oben auf jeder Seite einen Hinweis** mit den Dateinamen und dem Tag, ab dem die Dateien gelöscht werden. Schließt du ihn, bleibt er auf diesem Computer zu; die Dateien bleiben liegen. Eine solche Datei aus einer früheren Version heißt `clubmanager.db.restore-failed-<Datum>-<Uhrzeit>-wal` und hat keine Kopie der Datenbank neben sich; für sie erscheint kein Hinweis. Dasselbe gilt für eine `-shm`-Datei allein: Sie enthält keine Änderungen, und Open ClubManager legt für sie keine Kopie der Datenbank an. Ist der Datenbankpfad ein **symbolischer Link** und lag die Datei neben dem Link, bleibt sie dort und heißt wie der Link. Die Kopie der Datenbank legt Open ClubManager trotzdem **in den Ordner der Datenbank**, nie neben den Link: Sie enthält alle Mitglieder- und Bankdaten unverschlüsselt. Der Hinweis nennt beide Orte. Prüfe in jedem Fall, ob deine letzten Eingaben da sind. Fehlt etwas:
    1. Gib nichts Neues ein und schließe Open ClubManager.
    2. Kopiere die Dateien mit `.restore-aside-` im Namen **zusammen mit** `clubmanager.db` und, falls vorhanden, `clubmanager.db-wal` und `clubmanager.db-journal` auf ein verschlüsseltes Laufwerk, nicht in einen Cloud-Ordner, bevor sie nach 30 Tagen gelöscht werden. Die Kopien sind **nicht verschlüsselt** und werden nicht automatisch gelöscht: Lösche sie und leere den Papierkorb, sobald alle Daten wieder da sind.
    3. Benenne die `-wal`-Datei nicht selbst in `clubmanager.db-wal` um: Sie könnte neuere Daten überschreiben.
    4. **Nutzt ihr die [Zusammenarbeit](../zusammenarbeit/index.md),** tausche keine Dateien aus und öffne die Kopien nicht mit Open ClubManager. Sonst kann der Abgleich dieses Geräts dauerhaft stehen bleiben. Hebe die Kopien auf.
    5. **Ohne Zusammenarbeit** kannst du nachsehen, was in dem Paar steckt: Lege auf dem verschlüsselten Laufwerk einen leeren Ordner an. Kopiere die Datei ohne Endung als `pruefung.db` und die `-wal`-Datei als `pruefung.db-wal` hinein. Stelle `pruefung.db` unter [Datenbankpfad](#datenbankpfad) ein. Du siehst dann den Stand mit den Änderungen aus der `-wal`-Datei, aber ohne alles, was du danach eingegeben hast. Lag in Schritt 2 neben `clubmanager.db` eine eigene `clubmanager.db-wal` oder `clubmanager.db-journal`, fehlt der Kopie deren Inhalt: Die Datenbank zum Prüfen kann dann in sich widersprüchlich sein oder sich nicht öffnen lassen. Sie ist nur zum Nachsehen da; gib dort nichts ein und arbeite nicht mit ihr weiter. Stelle danach wieder den bisherigen Datenbankpfad ein und trage Fehlendes dort von Hand nach.
- Erscheint die **Ersteinrichtung, obwohl es schon eine Datenbank gab**, richte **nichts neu ein**. Schließe Open ClubManager und alle Programme, die auf den Ordner der Datenbank zugreifen, und starte Open ClubManager neu.
- Bleibt es dabei, sieh im Ordner der Datenbank nach. Liegt dort neben `clubmanager.db.restore-old` eine **leere** `clubmanager.db` (0 Byte) und dazu eine Datei `clubmanager.db-wal`, `clubmanager.db-shm` oder `clubmanager.db-journal`, kann Open ClubManager nicht erkennen, zu welcher Datenbank diese gehört, und ändert nichts. Fehlt dort nur `clubmanager.db.restore-old`, folge den Schritten unter [Leere Datenbankdatei mit Journal](#leere-datenbankdatei-mit-journal). Ist sie da, holst du deine Datenbank so zurück:
    1. Schließe Open ClubManager.
    2. Kopiere zuerst **alle** Dateien des Ordners auf ein verschlüsseltes Laufwerk, nicht in den gemeinsamen oder einen anderen Cloud-Ordner. Die Kopien enthalten Mitglieder- und Bankdaten, sind selbst **nicht verschlüsselt** und werden nicht automatisch gelöscht.
    3. Verschiebe die leere `clubmanager.db` und, falls vorhanden, `clubmanager.db-shm` in einen anderen Ordner. Lass alle Dateien mit `.restore-old` im Namen liegen.
    4. Liegt dort eine Datei `clubmanager.db-wal`, sieh nach, ob es auch `clubmanager.db.restore-old-wal` gibt:
        - **Nein:** Räume die `clubmanager.db-wal` nicht weg. Sie gehört sehr wahrscheinlich zu deiner bisherigen Datenbank und enthält deine letzten Änderungen. Benenne sie in `clubmanager.db.restore-old-wal` um.
        - **Ja:** Verschiebe die `clubmanager.db-wal` in den anderen Ordner.
        - Mach es mit `clubmanager.db-journal` und `clubmanager.db.restore-old-journal` genauso. Ob diese Datei zu deiner Datenbank gehört, ist aber unsicher, denn Open ClubManager verwendet sie normalerweise nicht. Die Kopien aus Schritt 2 sind dann unverzichtbar.
    5. Starte Open ClubManager. Es holt die bisherige Datenbank zurück. Prüfe, ob deine letzten Änderungen da sind. Erst wenn alles stimmt, lösche die Kopien und die Dateien, die du in andere Ordner verschoben hast, und leere den Papierkorb.
    6. Fehlt etwas oder öffnet sich die Datenbank nicht, gib nichts Neues ein und schließe Open ClubManager. **Hebe alle Kopien und verschobenen Dateien auf und lösche nichts.** Danach kommt es darauf an:
        - **Ihr nutzt die [Zusammenarbeit](../zusammenarbeit/index.md):** Tausche keine Dateien aus und lass Open ClubManager geschlossen. Sonst kann der Abgleich dieses Geräts dauerhaft stehen bleiben.
        - **Die Datenbank öffnet sich, aber es fehlt etwas:** Wiederhole die Schritte nicht. Ohne die umbenannte Datei würde wahrscheinlich noch mehr fehlen.
        - **Du hast in Schritt 4 nichts umbenannt:** Wiederhole die Schritte nicht, das Ergebnis wäre dasselbe.
        - **Nur wenn sich die Datenbank nicht öffnet, ihr keine Zusammenarbeit nutzt und du in Schritt 4 eine Datei umbenannt hast,** versuche es einmal ohne diese Datei: Verschiebe alle Dateien, deren Name mit `clubmanager.db` beginnt, in einen weiteren Ordner. Kopiere aus den Kopien von Schritt 2 **alle** Dateien zurück, deren Name so beginnt, auch `clubmanager.db.restore-old`. Wiederhole dann die Schritte 3 bis 5, aber verschiebe die Datei in den anderen Ordner, statt sie umzubenennen.
- Ist der eingestellte Datenbankpfad ein **symbolischer Link**, etwa auf ein verschlüsseltes Laufwerk, arbeitet Open ClubManager mit der Datei, auf die er zeigt:
    - Alle Kopien liegen **dort** und heißen wie diese Datei, nicht wie der Link. Der Link bleibt auch beim Einspielen einer Sicherung erhalten. Nur der Unterordner `keys` mit den Schlüsseln der Zusammenarbeit liegt weiter neben dem Link.
    - Kopien, die eine frühere Version neben dem Link angelegt hat, werden nach denselben Regeln gelöscht. Dasselbe gilt für `-wal`-, `-shm`- und `-journal`-Dateien mit `.restore-aside-` oder `.restore-failed-` im Namen, die Open ClubManager neben dem Link liegen lässt (siehe oben und unten): Die Kopie der Datenbank dazu liegt immer bei der Datenbank.
    - Führt der Link im Kreis oder fehlt der Ordner, auf den er zeigt (etwa weil das Laufwerk nicht verbunden ist), öffnet Open ClubManager keine Datenbank und legt keine an. Verbinde das Laufwerk und starte Open ClubManager neu.
    - Ist das Laufwerk nicht verbunden, der Ordner aber da und **leer**, kann Open ClubManager nicht erkennen, dass ein Laufwerk fehlt. Es meldet **Datenbank nicht gefunden** und fragt nach, bevor es am eingestellten Pfad eine Datenbank anlegt oder eine Sicherung einspielt (siehe [Datenbankpfad](#datenbankpfad)). Bestätige das nicht: Sonst entsteht in dem leeren Ordner eine zweite Datenbank, womöglich unverschlüsselt. Verbinde zuerst das Laufwerk und starte dann Open ClubManager neu. Nur solange die Ersteinrichtung noch nicht abgeschlossen ist, fragt es nicht nach: Erscheint sie, obwohl du schon eine Datenbank hattest, richte **nichts neu ein**.
    - Liegt neben dem **Link** eine Datei mit der Endung `-wal` oder `-journal`, kann sie deine letzten Änderungen enthalten. Open ClubManager übernimmt eine `-wal`-Datei beim Start, wenn alle Prüfungen dafür sprechen, dass sie zur Datenbank gehört. Vorher kopiert es die Datenbank. Die Kopie und die `-wal`-Datei bleiben 30 Tage unter einem Namen mit `.restore-failed-` liegen. Administratoren sehen danach oben auf jeder Seite einen Hinweis mit beiden Dateinamen und dem Tag, ab dem sie gelöscht werden. Fehlen nach der Übernahme Daten oder siehst du einen falschen Stand, kopiere beide sofort an einen sicheren Ort: In der Kopie ist der Stand von vorher. Passt die `-wal`-Datei nicht, auch weil der Link **nach** ihr angelegt oder geändert wurde, öffnet Open ClubManager die Datenbank nicht und ändert nichts. Kopiere dann zuerst die Datenbank und diese Datei an einen sicheren Ort und lösche keine von beiden. Hast du den Link neu angelegt und gehört die `-wal`-Datei daneben doch zur Datenbank, gibt es noch keinen geprüften Weg, sie von Hand zu übernehmen: Hebe alle Dateien auf.
    - Solange neben dem Link eine `-wal`-Datei mit Inhalt liegt, stelle **nicht direkt das Ziel** des Links als Datenbankpfad ein. Open ClubManager sucht die Datei dann nicht mehr, und deine letzten Änderungen fehlen.
- **Linux und macOS:** Enthält der Datenbankpfad ein **Fragezeichen**, haben frühere Versionen die Datenbank unter dem Teil des Namens **vor** dem Fragezeichen abgelegt: für `/home/max/Verein?/club.db` in der Datei `/home/max/Verein`. Findet Open ClubManager dort eine Datenbank, öffnet es keine und legt keine neue an. Unter [Versionshinweise](../migration/versionshinweise.md#nachste-version-fragezeichen-im-datenbankpfad) steht, wie du sie an den richtigen Ort verschiebst.
- Willst du eine dieser Kopien länger aufheben, verschiebe sie samt ihrer `-wal`-, `-shm`- und `-journal`-Dateien in einen anderen Ordner. Dort löscht Open ClubManager nichts.
