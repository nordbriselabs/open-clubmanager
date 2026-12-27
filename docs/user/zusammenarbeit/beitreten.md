---
routes:
  - /collaboration/join
---

# Einem Verein beitreten

Du wurdest eingeladen und hast einen **Einladungscode** bekommen – persönlich oder am Telefon? So trittst du bei.

![Einem Verein beitreten](../assets/screenshots/collaboration-join.png){ .screenshot }

## Vorher

- **Installiere** Open ClubManager und lege bei der [Ersteinrichtung](../erste-schritte/einrichtung.md) dein Konto an (Auswahl: „Gemeinsam mit anderen – ich habe eine Einladung“).
- **Nimm die Ordnerfreigabe an**, die du von deinem Verein bekommen hast (Nextcloud, OneDrive, Dropbox, Google Drive …), und sorge dafür, dass der Ordner auf deinem Computer synchronisiert wird.

## 1. Einladungscode

Gib den 26-stelligen Code ein. Bindestriche, Leerzeichen und Groß-/Kleinschreibung sind egal. Der Code ist 7 Tage gültig und funktioniert nur einmal.

Hat der Code nur 24 Zeichen, stammt die Einladung von einer älteren App-Version. Dann muss die Person, die dich eingeladen hat, zuerst Open ClubManager aktualisieren und dir eine neue Einladung geben.

## 2. Speicherort

Wähle den freigegebenen Ordner. Open ClubManager zeigt an, welcher Verein darin liegt.

!!! warning "Vorhandene Daten auf diesem Gerät"
    Gibt es auf deinem Gerät schon Vereinsdaten, werden sie durch die Daten des Vereins **ersetzt**. Vorher wird neben der Datenbank automatisch eine Sicherung gespeichert. Du musst dem ausdrücklich zustimmen. Ersetzt wird erst, wenn Passwort, Ordner und Einladungscode geprüft sind. Stimmt etwas davon nicht, bleiben deine Daten, wie sie sind.

    Die Sicherung (`…-vor-beitritt-…`) liegt im Ordner der Datenbank. Sie ist **nicht verschlüsselt** und enthält deine früheren Mitglieder- und Bankdaten. Open ClubManager löscht sie beim ersten Start **nach 30 Tagen**. Brauchst du sie länger, verschiebe sie vorher in einen anderen Ordner, am besten auf ein verschlüsseltes Laufwerk. Brauchst du sie nicht mehr, lösche sie früher. [Mehr dazu](../funktionen/einstellungen.md#automatisch-angelegte-kopien)

## 3. Dein Name

Dein Name und der Name dieses Geräts, damit die anderen dich erkennen. Dazu dein Passwort, das den Schlüssel dieses Geräts schützt.

## 4. Sicherheitscode

Zuerst siehst du **„Warte auf das Admin-Gerät“**. Das Gerät der Person, die dich eingeladen hat, muss deine Anfrage einmal gesehen haben; dafür tauschen beide Geräte über den gemeinsamen Ordner je eine kleine Datei aus. Je nach Sync-Programm dauert das einige Sekunden bis Minuten.

Danach siehst du einen **6-stelligen Sicherheitscode**. Nenne ihn der Person, die dich eingeladen hat – persönlich oder **am Telefon**. Erst wenn sie ihn eingibt, bekommst du Zugriff.

Du kannst Open ClubManager solange schließen. Sobald du bestätigt bist, siehst du „Willkommen! Du bist jetzt dabei“ und deine Rolle.

Falscher Ordner? Mit **Beitritt abbrechen** ziehst du deine Anfrage zurück – auf diesem Bildschirm oder unter *Zusammenarbeit*. Solange noch kein Sicherheitscode angezeigt wird, kann es danach mit demselben Code noch einmal klappen. Meldet der Vorstand „Mehrere Anfragen haben denselben Einladungscode benutzt“, braucht ihr eine **neue Einladung** – das kann passieren, wenn sein Gerät deine erste Anfrage schon gesehen hatte. Wird der Sicherheitscode schon angezeigt, brauchst du für einen neuen Versuch immer eine **neue Einladung**.

!!! note "Dein Computer steht zweimal in der Geräteliste?"
    Bei jedem Beitritt meldet sich dein Computer als neues Gerät an. War er schon einmal im Verein, zum Beispiel weil du eine alte Sicherung geöffnet hast oder ein bestätigter Beitritt abgebrochen wurde, steht er danach zweimal in der Liste. Gib ihm beim Beitritt deshalb einen **anderen Namen** als früher, zum Beispiel „Laptop neu“, damit niemand die Einträge verwechselt. Der alte Eintrag bleibt, bis ihn ein Vorstandsgerät [entfernt](personen-geraete.md#gerat-entfernen). Das sollte es erst tun, wenn dort und bei dir alles **vollständig abgeglichen** ist.

!!! info "Warum ein Sicherheitscode?"
    Der Code stellt sicher, dass wirklich **du** die Einladung benutzt hast und nicht jemand, der den Einladungscode mitbekommen hat und Zugriff auf den gemeinsamen Ordner hat. Er entsteht aus Zufallswerten beider Geräte, die erst nacheinander offengelegt werden. Deshalb kann niemand vorab einen passenden Code erzeugen. Stimmt der Code nicht, lehnt der Vorstand die Anfrage ab.

## Wenn es nicht klappt

| Meldung | Was tun |
|---|---|
| „Diesen Einladungscode kennen wir nicht“ | Code prüfen oder neue Einladung anfordern. Wurde die Einladung gerade erst erstellt, warten, bis das Sync-Programm den Ordner abgeglichen hat, und erneut versuchen |
| „In diesem Ordner ist kein Verein“ | Prüfen, ob du die Freigabe angenommen hast und dein Sync-Programm läuft |
| „Die Einladung ist abgelaufen / wurde schon verwendet“ | Neue Einladung anfordern |
| „Dieses Gerät gehört schon zu einem Verein“ | Ein Gerät kann nur zu einem Verein gehören. Deinen Verein findest du unter *Zusammenarbeit* |
| „Dieses Gerät wurde nicht in den Verein aufgenommen“ | Der Vorstand hat die Anfrage abgelehnt. An ihn wenden; mit „Erneut versuchen“ kannst du neu beitreten |
| „Die Einladung stammt von einer älteren App-Version“ | Die einladende Person aktualisiert Open ClubManager und gibt dir eine neue Einladung |
| „Für diese Einladung ist eine neuere App-Version nötig“ | Open ClubManager auf diesem Gerät aktualisieren. Tritt die Meldung trotzdem auf, den Code auf Tippfehler prüfen |
| „Warte auf das Admin-Gerät“ bleibt lange stehen | Das Sync-Programm muss auf beiden Geräten laufen. Die einladende Person öffnet *Zusammenarbeit* oder klickt auf „Jetzt synchronisieren“ |
| „Diese Beitrittsanfrage stammt von einer älteren App-Version …“ | Die Anfrage wurde vor einem Update oder vor der Wiederherstellung einer Sicherung gestellt. Beitritt abbrechen und mit einer neuen Einladung neu beitreten |
| „Sicherheitswarnung: Im gemeinsamen Ordner liegt eine fremde Datei …“ | Jemand anderes hat im Ordner eine Datei zu deinem Beitritt abgelegt. Code besonders sorgfältig vergleichen; stimmt er nicht, abbrechen und eine neue Einladung anfordern. Dem Vorstand Bescheid geben |
| „Die Vereinsdaten auf diesem Gerät sind bereits geleert, aber ein Schritt danach ist gescheitert …“ | Deine früheren Daten sind nicht verloren: Sie liegen in der Sicherung, deren Namen die Meldung nennt, im Ordner der Datenbank. Prüfen, ob der gemeinsame Ordner erreichbar ist, und noch einmal beitreten. Willst du doch nicht beitreten, hole die Daten aus der Sicherung zurück: siehe [Frühere Daten zurückholen](#fruhere-daten-zuruckholen) |

## Frühere Daten zurückholen

Hat der Beitritt die Vereinsdaten auf diesem Gerät schon ersetzt oder geleert, liegen deine früheren Daten in der Sicherung `…-vor-beitritt-….db` im Ordner der Datenbank. **Direkt einspielen lässt sie sich nicht:** [Sicherung einspielen](../funktionen/einstellungen.md#sicherung-einspielen) nimmt nur `.zip`-Dateien an.

**Nach dem Einspielen ist dieses Gerät nicht mehr im Verein:** Die Sicherung stammt von vor dem Beitritt und enthält keinen Verein. Der Verein erfährt davon nichts. Kläre deshalb vorher:

- **Die Beitrittsanfrage ist noch offen:** Wähle zuerst **Beitritt abbrechen**. Nach dem Einspielen geht das auf diesem Gerät nicht mehr, und die Anfrage bliebe im gemeinsamen Ordner liegen.
- **Der Beitritt wurde schon bestätigt:** Das Gerät steht weiter in der Geräteliste des Vereins und bekommt weiter Schlüssel, bis ein Administrator es unter [Personen & Geräte](personen-geraete.md#gerat-entfernen) entfernt. Bitte den Vorstand darum.

So machst du aus der Sicherung eine Datei, die sich einspielen lässt:

1. Öffne den Ordner der Datenbank. Wo er liegt, steht in den Einstellungen unter [Datenbankpfad](../funktionen/einstellungen.md#datenbankpfad).
2. **Kopiere** die Sicherung in einen anderen Ordner: **nicht** in den gemeinsamen Ordner und nicht in einen Cloud-Ordner, am besten auf ein verschlüsseltes Laufwerk. Die Kopie ist **nicht verschlüsselt**, ebenso die `.zip`-Datei aus Schritt 4. Die Sicherung selbst bleibt unverändert liegen.
3. Benenne die Kopie in `clubmanager.db` um.
4. Packe `clubmanager.db` in eine `.zip`-Datei, im Dateimanager meist per Rechtsklick. Die Datei muss direkt in der `.zip`-Datei liegen, nicht in einem Unterordner.
5. Spiele die `.zip`-Datei in den Einstellungen ein, wie unter [Sicherung einspielen](../funktionen/einstellungen.md#sicherung-einspielen) beschrieben, und starte Open ClubManager neu. Dort steht auch, was das Einspielen ersetzt und was dabei für die Zusammenarbeit gilt. Das Gerät ist danach nicht mehr im Verein (siehe oben).
6. Stimmen deine Daten, lösche die Kopie und die `.zip`-Datei und leere den Papierkorb. Beide sind **nicht verschlüsselt** und enthalten alle Mitglieder- und Bankdaten.
