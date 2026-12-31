# Häufige Fragen

## Allgemein

??? question "Kostet Open ClubManager etwas?"
    Nein. Open ClubManager ist freie Software unter der Lizenz AGPL-3.0. Es gibt keine kostenpflichtige Version, keine Mitgliederobergrenze und kein Abo.

??? question "Gibt es eine Web-Version oder eine Handy-App?"
    Nein, und das ist auch nicht geplant. Open ClubManager ist bewusst ein Desktop-Programm: Die Daten bleiben auf euren Geräten, und niemand muss einen Server betreiben. Der Nachteil: Ohne einen Computer mit Open ClubManager kommst du nicht an die Daten.

??? question "Können Mitglieder ihre Daten selbst ändern?"
    Nein. Open ClubManager ist für die Ehrenamtlichen im Verein gedacht, nicht für die Mitglieder selbst.

??? question "Wie viele Mitglieder verträgt Open ClubManager?"
    Ausgelegt ist es für Vereine mit einigen Dutzend bis einigen Tausend Mitgliedern. Die Datenbank (SQLite) kommt auch mit deutlich mehr zurecht.

??? question "Brauche ich Internet?"
    Nur für Download, Updates und die Zusammenarbeit. Im Modus „Nur auf diesem Gerät“ arbeitest du komplett offline.

## Start

Bevor die Anmeldung oder Einrichtung erscheint, prüft Open ClubManager, ob auf deinem Computer sein eigener Hintergrunddienst antwortet. Erst dann schickt es ihm dein Passwort. Klappt die Prüfung nicht, siehst du statt der Anmeldung eine dieser Meldungen. Sie verschwindet von selbst, sobald der eigene Dienst antwortet.

Die Meldung kann auch später erscheinen, wenn der Dienst nicht mehr antwortet. Deine Eingaben bleiben dabei stehen. Zwei Besonderheiten:

- Erscheint sie in der Einrichtung, nachdem das Admin-Konto schon angelegt wurde, siehst du danach die Anmeldung. Melde dich mit dem neuen Konto an. Wolltest du einen Verein teilen, einem beitreten oder ihn wiederherstellen, geht es nach der Anmeldung dort weiter.
- Beim Anlegen, Beitreten oder Wiederherstellen eines Vereins steht danach im Fenster „Open ClubManager hat seinen Server auf diesem Computer nicht erreicht. Es wurde nichts gesendet.“ Wiederhole den Schritt einfach.

??? question "„Ein anderes Programm belegt den Port von Open ClubManager“ – was tun?"
    Open ClubManager und sein Hintergrunddienst sprechen auf deinem Computer über den Port 3001 miteinander. Nutzt ihn schon ein anderes Programm, kann der Dienst nicht arbeiten. Beende das andere Programm (oft ein Entwicklungswerkzeug) oder starte den Computer neu, und starte dann Open ClubManager neu. Die Meldung erscheint auch, wenn nach einem Update noch die alte Version läuft: Beende sie zuerst.

    Ist auf demselben Computer noch jemand anderes angemeldet, kann Open ClubManager auch in dessen Benutzerkonto laufen. Es kann immer nur in einem Benutzerkonto gleichzeitig laufen. Beende es dort, oder melde das andere Konto ab.

    Deine Vereinsdaten sind davon nicht betroffen.

??? question "„Open ClubManager erreicht seinen Server nicht“ – was tun?"
    Der Hintergrunddienst antwortet nicht. Nach einem Update kann der erste Start länger dauern, warte dann einen Moment. Bleibt die Meldung, beende Open ClubManager und starte es neu. Hilft auch das nicht, starte den Computer neu.

??? question "Schützt die Prüfung auch vor Schadsoftware?"
    Nur zum Teil. Sie erkennt ein fremdes Programm, das den Port belegt, wenn geprüft wird. Schiebt sich ein Programm erst danach dazwischen, bemerkt Open ClubManager das nicht immer. Ein Schadprogramm, das unter deinem eigenen Benutzerkonto läuft, kann deine Dateien lesen und sich deshalb als der Dienst ausgeben. Halte dein Betriebssystem aktuell, und teile dein Benutzerkonto am Computer nicht mit anderen.

## Daten

??? question "Wo liegen meine Daten?"
    In der Datenbankdatei, deren Ort du bei der Einrichtung gewählt hast. Du siehst den Pfad in den [Einstellungen](../funktionen/einstellungen.md).

??? question "Kann ich die Datenbankdatei in meinen Dropbox-/OneDrive-Ordner legen, damit andere darauf zugreifen?"
    Bitte nicht. Gleichzeitige Synchronisation kann die Datei beschädigen, und jeder mit Zugriff auf den Ordner könnte alle Daten lesen. Nutze stattdessen die [Zusammenarbeit](../zusammenarbeit/index.md) – sie legt nur verschlüsselte Änderungsdateien in den Ordner.

??? question "Was passiert, wenn das Projekt eingestellt wird?"
    Das installierte Programm funktioniert weiter. Deine Daten liegen in einer offenen SQLite-Datei und lassen sich jederzeit exportieren. Siehe [Daten exportieren & mitnehmen](../migration/daten-mitnehmen.md).

??? question "Wie sichere ich meine Daten?"
    Über **Einstellungen → Datensicherung → Jetzt sichern**. Siehe [Datensicherung](../funktionen/einstellungen.md#datensicherung).

??? question "„Die Mitgliederliste konnte nicht geladen werden“ – was tun?"
    Die Meldung erscheint dort, wo du Mitglieder auswählst, zum Beispiel bei Haushalten, Aufgaben oder Spenden. Klicke auf **Erneut versuchen**. Deine Eingaben bleiben dabei stehen, und was schon gespeichert ist, geht nicht verloren.

## Zusammenarbeit

??? question "Ich sehe die Änderungen meiner Kollegin nicht."
    Prüfe, ob das Sync-Programm deines Cloud-Anbieters läuft und der Ordner aktuell ist. Klicke dann im Sync-Status auf **Jetzt synchronisieren**. Neue Daten anderer kommen erst an, wenn dein Sync-Programm sie heruntergeladen hat.

??? question "Kann ich mehrere Vereine verwalten?"
    Im Moment nicht gleichzeitig mit Zusammenarbeit – pro Gerät wird ein Verein unterstützt. Im lokalen Modus kannst du in den [Einstellungen](../funktionen/einstellungen.md) zwischen Datenbankdateien wechseln.

??? question "Ein Laptop wurde gestohlen. Was tun?"
    Ändere sofort das Passwort des Cloud-Kontos und melde das Gerät dort ab. Entferne es dann unter [Personen & Geräte](../zusammenarbeit/personen-geraete.md#gerat-entfernen); warnt der Dialog, lies dort zuerst nach. Hatte es jemals die Rolle Vorstand, braucht ihr danach den [Notfallschlüssel](../zusammenarbeit/notfallschluessel.md#nach-dem-entfernen-eines-vorstandsgerats). Prüfe außerdem, ob eine Meldung an die Datenschutzaufsicht nötig ist (72 Stunden, Art. 33 DSGVO).

## Probleme melden

Fehler gefunden oder eine Idee? Melde dich im [Issue-Tracker auf GitHub](https://github.com/nordbriselabs/open-clubmanager/issues). Bitte schicke dabei **keine echten Mitgliederdaten** mit.
