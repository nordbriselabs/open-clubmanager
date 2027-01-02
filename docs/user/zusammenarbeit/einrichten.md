---
routes:
  - /collaboration/create
---

# Verein für Zusammenarbeit einrichten

Das macht **eine** Person aus dem Vorstand, einmalig. Sie bekommt dabei die Rolle **Vorstand** und kann danach die anderen einladen.

![Verein einrichten](../assets/screenshots/collaboration-create.png){ .screenshot }

Starte über **Zusammenarbeit → Zusammenarbeit einschalten** (oder bei der Ersteinrichtung mit „Gemeinsam mit anderen – neuen Verein einrichten“).

## 1. Speicherort

Wähle den gemeinsamen Ordner. Open ClubManager zeigt Ordner von Nextcloud, OneDrive, Dropbox und Google Drive an, die es auf deinem Computer findet. Mit **Anderen Ordner angeben …** gibst du einen eigenen Pfad oder ein Netzlaufwerk an (z. B. `\\vereinsserver\vorstand` oder `/Volumes/Verein`).

Open ClubManager prüft den Ordner:

- **wird synchronisiert** – passt
- **Netzlaufwerk** – passt, wenn alle darauf zugreifen können
- **scheint nicht synchronisiert zu werden** – andere können dann nicht auf die Daten zugreifen
- **nicht beschreibbar** oder **existiert nicht** – Pfad und Berechtigung prüfen

Im Ordner wird ein Unterordner „Open ClubManager – *Vereinsname*“ angelegt.

## 2. Verein und du

- **Vereinsname**
- **Dein Name** – so sehen dich die anderen
- **Name dieses Geräts** – z. B. „Laptop“ oder „Büro-PC“
- **Dein Passwort** – das Passwort, mit dem du dich in Open ClubManager anmeldest. Es schützt den Schlüssel dieses Geräts.

Die Daten, die schon auf diesem Gerät sind, werden zum Startstand des Vereins.

!!! info "„Der Bereich … enthält mehr Daten, als diese App-Version an andere Geräte übergeben kann“"
    Ein Bereich wie „Mitglieder“ oder „Finanzen“ kann zu groß werden, um ihn an andere Geräte zu übergeben, grob ab mehreren zehntausend Anwesenheiten oder Buchungen. Dann lässt sich kein Verein einrichten, und ein bestehender Verein kann vielleicht kein weiteres Gerät aufnehmen. Deine Daten bleiben unverändert, und du kannst normal weiterarbeiten. Auch der Abgleich mit Geräten, die schon dabei sind, läuft weiter. Aktualisiere die App, sobald es eine neue Version gibt.

    - **Kommt die Meldung beim Aufnehmen eines Geräts, lösche nichts im gemeinsamen Ordner.** Der Unterordner gehört zu eurem laufenden Verein und enthält die Daten für alle.
    - Nur wenn das **Einrichten eines neuen Vereins** mit dieser Meldung gescheitert ist, bleibt ein angefangener Unterordner übrig. Den gerade dabei angelegten Unterordner kannst du löschen. Bist du nicht sicher, welcher das ist, lass ihn liegen. Er stört nicht.

## 3. Notfallschlüssel

Open ClubManager erzeugt einen **Notfallschlüssel**. Ohne ihn kommt niemand mehr an die Vereinsdaten, wenn alle Vorstandsgeräte verloren gehen.

- **Drucke ihn aus** oder speichere ihn als Datei an einem sicheren Ort – **nicht** im gemeinsamen Ordner.
- Zur Kontrolle tippst du die letzten 4 Zeichen der Zeile „check:“ ab.
- Klicke auf **Weiter**. Erst damit ist der Verein in Benutzung. Klappt das nicht, bleibt der Schlüssel sichtbar, und du kannst es noch einmal versuchen.
- Open ClubManager speichert den Schlüssel **nicht** und kann ihn nicht noch einmal anzeigen. Verlass die Seite deshalb nicht vorher.

Mehr dazu unter [Notfallschlüssel](notfallschluessel.md).

### Wenn das Einrichten abbricht

Bricht das Einrichten ab, bevor du den Notfallschlüssel bestätigt hast, meldet die App: „Das Einrichten des Vereins ist nicht fertig geworden.“ Das kann zum Beispiel passieren, wenn der Ordner plötzlich nicht mehr erreichbar ist, der Computer ausgeht oder du die Seite mit dem Schlüssel verlässt. Bis du es zurücknimmst, zeigt die App keine Vereinsdaten. Sie sind aber noch alle da.

1. Öffne **Zusammenarbeit** und klicke auf **Zurücknehmen und neu einrichten**. Die App legt zuerst eine Sicherung neben der Datenbank an (`…-vor-neuanlegen-…db`). Danach siehst du deine Daten wieder.
2. Richte den Verein noch einmal ein. Name und Speicherort dürfen dieselben sein. Der neue Verein bekommt dann einen eigenen Unterordner mit einer Nummer, zum Beispiel „Open ClubManager – *Vereinsname* (2)“.
3. Der angefangene Unterordner bleibt liegen, denn die App löscht dort nichts. Lösche ihn von Hand, sobald der neue Verein fertig ist. So wählt später niemand den falschen Ordner. Den Pfad zeigt die App vor dem Zurücknehmen an.
4. Der neue Verein bekommt einen **neuen Notfallschlüssel**. Hast du den alten schon ausgedruckt oder gespeichert, vernichte ihn, sobald der neue Verein fertig ist: Schreddere den Ausdruck und lösche die Datei. Er passt nicht zum neuen Verein, aber mit ihm lassen sich die Daten im angefangenen Ordner weiter lesen.

Lösche den Ordner und vernichte den alten Schlüssel **nicht**, wenn die App den Ordner nicht prüfen konnte oder darin Dateien eines anderen Geräts gefunden hat. Kläre zuerst, ob ein anderes Gerät oder ein anderer Verein ihn benutzt.

Die Sicherung ist nicht verschlüsselt. Lösche sie, wenn alles stimmt. Sonst löscht Open ClubManager sie beim ersten Start nach 30 Tagen ([mehr dazu](../funktionen/einstellungen.md#automatisch-angelegte-kopien)).

Meldet die App beim Zurücknehmen einen Fehler und nennt dabei eine Sicherung, ist nicht sicher, ob das Zurücknehmen geklappt hat. Deine Daten sind weiter auf dem Gerät. Die Sicherung bleibt dann ebenfalls liegen, und für sie gilt dasselbe wie oben. Zeigt die App noch „Das Einrichten des Vereins ist nicht fertig geworden“, nimm es noch einmal zurück.

Meldet die App, dass in dem angefangenen Ordner Dateien liegen, die nicht von diesem Gerät stammen, nimmt sie nichts zurück. Prüfe dann, wer Zugriff auf den Ordner hat. Vielleicht hat jemand den alten Notfallschlüssel schon auf einem anderen Gerät verwendet.

Bist du sicher, dass das niemand getan hat, und stammt die Datei von dir oder von deinem Sync-Programm, etwa eine Konfliktkopie? Dann benenne den angefangenen Ordner um oder trenne das Laufwerk. Lösche darin nichts. Die App kann den Ordner danach nicht mehr prüfen und bietet **Ohne Prüfung zurücknehmen** an (siehe unten).

!!! warning "Die App kann den angefangenen Ordner nicht prüfen"
    Ist das Laufwerk nicht verbunden oder läuft dein Sync-Programm nicht, sieht die App nicht, ob schon ein anderes Gerät mit dem Verein arbeitet. Sie nimmt dann erst einmal nichts zurück. Stelle die Verbindung her und klicke auf **Noch einmal prüfen und zurücknehmen**. Wähle **Ohne Prüfung zurücknehmen** nur, wenn der Ordner nicht mehr da ist und niemand den Notfallschlüssel auf einem anderen Gerät verwendet hat.

## 4. Fertig

Als Nächstes [lädst du die anderen ein](personen-geraete.md#person-einladen).
