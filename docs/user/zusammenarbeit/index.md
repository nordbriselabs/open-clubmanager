---
routes:
  - /collaboration
---

# Zusammenarbeit

Mit der Zusammenarbeit arbeiten mehrere Personen aus dem Vorstand mit denselben Vereinsdaten – jede auf ihrem eigenen Computer, auch wenn ihr nicht im selben Netzwerk seid.

![Zusammenarbeit](../assets/screenshots/collaboration.png){ .screenshot }

!!! warning "Noch in Entwicklung"
    Die Zusammenarbeit ist neu. Probiere sie aus, aber verlasse dich für echte Bankdaten erst darauf, wenn Version 1.0 erschienen ist und das Verfahren von Fachleuten für Kryptografie geprüft wurde.

## So funktioniert es

```
 Laptop Vorstand           PC Kassierer            Laptop Übungsleiterin
 ┌──────────────┐          ┌──────────────┐          ┌──────────────┐
 │ eigene Daten │          │ eigene Daten │          │ eigene Daten │
 └──────┬───────┘          └──────┬───────┘          └──────┬───────┘
        │   verschlüsselte, unterschriebene Änderungen      │
        └───────────────►  gemeinsamer Ordner  ◄────────────┘
                (Nextcloud, OneDrive, Dropbox, Google Drive, Netzlaufwerk)
```

- **Jedes Gerät hat seine eigene Datenbank.** Du arbeitest immer lokal und schnell, auch ohne Internet.
- **Änderungen werden ausgetauscht, nicht die Datenbank.** Jede Änderung wird verschlüsselt, vom Gerät unterschrieben und als Datei im gemeinsamen Ordner abgelegt. Die anderen Geräte holen sie sich von dort.
- **Der Ordner sieht nur verschlüsselte Daten.** Weder euer Cloud-Anbieter noch jemand, der den Ordner öffnet, kann Mitglieder- oder Bankdaten lesen.
- **Rechte sind technisch abgesichert.** Ein Gerät mit der Rolle Übungsleiter bekommt den Schlüssel für Bankdaten gar nicht – es kann sie also auch nicht lesen, wenn jemand die Dateien direkt öffnet.
- **Regelmäßige Momentaufnahmen.** Geräte mit Admin-Rechten legen von selbst regelmäßig einen verschlüsselten Gesamtstand im Ordner ab: wenn seit dem letzten mehr als 1.000 Änderungsdateien dazugekommen sind, oder wenn er älter als ein Monat ist und es seitdem Änderungen gab. Sie sind die Grundlage dafür, dass neue Geräte künftig schneller starten und der Ordner aufgeräumt werden kann. Du musst dafür nichts tun.
- **Kein Server nötig.** Ihr nutzt einen Ordner, den der Verein schon hat.

## Was ihr braucht

1. Einen **gemeinsamen Ordner**, auf den alle Beteiligten Schreibzugriff haben und der auf ihren Computern synchronisiert wird – über das Sync-Programm von Nextcloud, OneDrive, Dropbox oder Google Drive. Ein Netzlaufwerk geht auch, wenn alle es erreichen (z. B. per VPN).
2. Open ClubManager auf jedem Gerät.
3. Eine Person aus dem Vorstand, die den Verein [einrichtet](einrichten.md) und die anderen [einlädt](personen-geraete.md#person-einladen).
4. Auf jedem Computer ein Konto mit der [Rolle](../erste-schritte/rollen.md) **Administrator**. Nur damit richtest du die Zusammenarbeit ein, trittst bei oder verwaltest Geräte. Alle anderen Konten sehen den Stand und können synchronisieren.

!!! info "Ein anderes Konto hat die Zusammenarbeit eingerichtet oder damit angefangen?"
    Der Abgleich läuft weiter. Ist etwas nicht fertig geworden, macht ein Administrator weiter. Andere Konten sehen nur einen Hinweis darauf.

    - **Abgebrochenes Einrichten:** Er nimmt es [zurück](einrichten.md#wenn-das-einrichten-abbricht) und richtet den Verein neu ein.
    - **Offener Beitritt:** Er sieht den Sicherheitscode und wartet auf die Bestätigung, oder er [bricht den Beitritt ab](beitreten.md).
    - **Angefangene Wiederherstellung:** Er [startet sie noch einmal](notfallschluessel.md#die-wiederherstellung-wurde-unterbrochen), mit demselben Notfallschlüssel und demselben Ordner. Abbrechen lässt sie sich nicht.

    Meldet die App, dass die Zusammenarbeit gesperrt ist, meldet sich zuerst das Konto an, mit dem sie eingerichtet wurde, und danach ein Administrator, ohne die App dazwischen zu beenden. Administratoren zeigt die App, welches Konto das ist. Ist es dein eigenes, melde dich ab und wieder an. Fehlt der Name, hat sich dieses Konto seit dem Update noch nicht angemeldet, sein Passwort wurde zurückgesetzt oder es wurde gelöscht.

## Der Sync-Status

Oben in der Kopfzeile zeigt ein Symbol den Stand der Zusammenarbeit:

| Anzeige | Bedeutung |
|---|---|
| **Alles synchronisiert** | Deine Änderungen sind im Ordner, die der anderen sind da. |
| **Wird synchronisiert …** | Open ClubManager tauscht gerade Änderungen aus (automatisch alle 30 Sekunden). |
| **Speicherort nicht erreichbar** | Der Ordner ist gerade nicht da (z. B. offline). Du kannst normal weiterarbeiten; deine Änderungen warten und werden später übertragen. Die Meldung kommt auch, wenn der Ordner [verschoben oder umbenannt](#der-ordner-wurde-verschoben-oder-umbenannt) wurde. |
| **Bitte ansehen** | Es gibt [Klärungsbedarf](konflikte.md), Beitrittsanfragen, eine Sicherheitswarnung zu [endgültigen Löschungen](loeschungen.md) oder zu [Geräten, die vielleicht zu viel lesen können](personen-geraete.md#warnung-ein-gerat-kann-vielleicht-zu-viel-lesen), oder ein anderes Problem. |
| **Warte auf Bestätigung** | Du hast den Beitritt angefragt, der Vorstand muss noch zustimmen. |

!!! warning "„… Gerät(e) haben Änderungen geschickt, die sie nicht machen durften“"
    Diese Sicherheitswarnung sehen nur Geräte mit der Rolle **Vorstand**. Die Änderungen wurden **nicht übernommen**, deine Daten sind unverändert. Prüfe unter [Personen & Geräte](personen-geraete.md), ob alle Geräte noch zum Verein gehören, und entferne ein Gerät, das du nicht kennst. Wurde vor Kurzem der [Notfallschlüssel](notfallschluessel.md) benutzt, können es auch ehrliche Änderungen sein: Frag nach, bevor du das Gerät entfernst.

!!! danger "„Der Datenaustausch steht, weil es mehrere Gerätelisten gibt“"
    Diese Sicherheitswarnung sehen alle Geräte. Ihr könnt weiterarbeiten, und jedes Gerät behält seine Änderungen. Ausgetauscht wird erst wieder, wenn jemand mit dem Notfallschlüssel entschieden hat, welche Liste gilt: [So geht ihr vor](notfallschluessel.md#mehrere-geratelisten-der-datenaustausch-steht).

!!! warning "„Nach dem Einspielen einer Sicherung fehlen hier frühere Änderungen von diesem Gerät“"
    Die Meldung kommt nur, wenn du eine [Sicherung eingespielt](../funktionen/einstellungen.md#sicherung-einspielen) hast und jemand mit dem [Notfallschlüssel](notfallschluessel.md) zwischen mehreren Gerätelisten entschieden hat. Deine früheren Änderungen liegen noch verschlüsselt im Ordner, aber die Schlüsseldatei dazu fehlt. Es wird nichts gelöscht, und du kannst weiterarbeiten.

    1. **Hol die Schlüsseldatei zurück.** Öffne beim Cloud-Anbieter den Papierkorb oder Versionsverlauf und stelle gelöschte Dateien aus dem Ordner wieder her, den die Meldung nennt. Beim nächsten Abgleich kommen die Änderungen von selbst zurück und gehen an die anderen.
    2. **Ist die Datei nicht mehr da,** hast du vielleicht noch eine neuere Sicherung oder die [Kopie von vor dem Einspielen](../funktionen/einstellungen.md#automatisch-angelegte-kopien). Mach zuerst eine Sicherung vom jetzigen Stand und spiele dann die neuere ein.
    3. **Hilft beides nicht,** mach eine Sicherung, lass das Gerät [entfernen](personen-geraete.md#gerat-entfernen) und [tritt neu bei](beitreten.md). Die fehlenden Änderungen musst du danach noch einmal eintragen, ebenso eigene Änderungen, die noch nicht bei den anderen angekommen sind.

Mit **Jetzt synchronisieren** stößt du den Austausch sofort an.

!!! info "Wie schnell kommen Änderungen an?"
    Open ClubManager selbst schaut alle 30 Sekunden nach. Wie schnell eine Änderung im Ordner der anderen ankommt, hängt aber vom Sync-Programm eures Cloud-Anbieters ab – meist Sekunden bis wenige Minuten.

### Der Ordner wurde verschoben oder umbenannt

Open ClubManager sucht den Ordner eures Vereins immer am selben Pfad. Liegt er nicht mehr dort, oder liegt dort ein anderer Ordner, tauscht die App nichts aus und meldet **Speicherort nicht erreichbar**. Unter dem Symbol in der Kopfzeile steht der Pfad, an dem sie sucht.

- **Verschiebe den Ordner an diesen Pfad zurück** oder gib ihm seinen alten Namen. Der Abgleich läuft dann von selbst weiter, und deine wartenden Änderungen werden übertragen.
- **Legt dein Sync-Programm den Ordner selbst neu an**, etwa nach einer neuen Anmeldung, wartest du, bis es alle Dateien geladen hat. Die App erkennt euren Verein und macht dort weiter.
- **Lösche den verschobenen Ordner nicht**, solange du nicht sicher bist, dass dein Sync-Programm vorher alles hochgeladen hatte. Sonst können Änderungen fehlen, die du kurz vor dem Verschieben gemacht hast.

## Gleichzeitige Änderungen

Ändern zwei Personen gleichzeitig **unterschiedliche Felder** desselben Mitglieds (z. B. die eine die Adresse, der andere die IBAN), bleiben beide Änderungen erhalten. Ändern beide **dasselbe Feld**, gewinnt die zeitlich spätere Änderung.

Werte, die eindeutig sein müssen – Mitgliedsnummern, E-Mail-Adressen, Namen von Gruppen und Abteilungen – können dabei doppelt vergeben werden. Das wird unter [Klärungsbedarf](konflikte.md) angezeigt.

## Seiten in diesem Abschnitt

- [Verein einrichten](einrichten.md)
- [Einem Verein beitreten](beitreten.md)
- [Personen & Geräte verwalten](personen-geraete.md)
- [Klärungsbedarf](konflikte.md)
- [Endgültige Löschungen](loeschungen.md)
- [Notfallschlüssel](notfallschluessel.md)
