# Updates & Datenbankversionen

## Ein Update installieren

1. **Datensicherung erstellen** ([Einstellungen → Jetzt sichern](../funktionen/einstellungen.md#datensicherung)).
2. Open ClubManager **schließen**.
3. Die neue Version von der [Release-Seite](https://github.com/nordbriselabs/open-clubmanager/releases) herunterladen und **über die alte Version installieren**. Deine Datenbankdatei und Einstellungen bleiben erhalten.
4. Open ClubManager starten.
5. In den [Versionshinweisen](versionshinweise.md) nachsehen, ob die neue Version Handarbeit erfordert (selten).

## Was beim ersten Start passiert

Neue Versionen bringen manchmal neue Funktionen mit, für die die Datenbank erweitert werden muss (z. B. neue Tabellen für Haushalte oder Termine). Diese **Datenbank-Migration** läuft beim Start **automatisch**:

- Du musst nichts tun.
- Bestehende Daten werden nicht gelöscht, sondern übernommen.
- Bei großen Datenbanken kann der erste Start ein paar Sekunden länger dauern.

```
Version 1.2 → 1.3 → 1.4
  Datenbank   Schritt 13   Schritt 14   (werden beim Start nacheinander ausgeführt)
```

Du kannst Versionen auch **überspringen**: Von 1.1 direkt auf 1.4 zu aktualisieren ist kein Problem, alle fehlenden Schritte laufen nacheinander.

## Zurück zur alten Version?

Nach einer Migration kann eine **ältere** Programmversion die Datenbank nicht mehr öffnen (siehe [Hinweis „Bitte aktualisiere Open ClubManager“](#hinweis-bitte-aktualisiere-open-clubmanager)). Willst du zurück:

1. Ältere Version installieren. Zeigt sie beim Start den Hinweis „Bitte aktualisiere Open ClubManager“, klicke auf **Zu den Einstellungen**. Ältere Versionen kennen diesen Hinweis noch nicht und öffnen die Datenbank womöglich trotzdem; öffne dann sofort die Einstellungen und arbeite vorher nicht in der App weiter.
2. Die **Datensicherung von vor dem Update** einspielen.

Änderungen, die du nach dem Update gemacht hast, gehen dabei verloren. Hast du vor dem Update keine eigene Sicherung erstellt, nimm die automatische Kopie von vor dem Update; wie das geht, steht unter [Updates und Datensicherung](updates-datensicherung.md#aus-der-kopie-vor-einem-update).

## Hinweis „Bitte aktualisiere Open ClubManager“

Diesen Hinweis zeigt Open ClubManager, wenn die Datenbank schon von einer **neueren** Version geöffnet und erweitert wurde, zum Beispiel:

- Du hast auf einem anderen Computer schon aktualisiert und die Datenbankdatei hierher mitgenommen.
- Du hast eine ältere Version über eine neuere installiert.

Die ältere Version kennt die neuen Teile der Datenbank nicht. Damit nichts kaputtgeht, **öffnet sie die Datenbank nicht und verändert sie nicht**. Deine Daten sind also sicher.

So geht es weiter:

1. Open ClubManager schließen.
2. Die neueste Version von der [Release-Seite](https://github.com/nordbriselabs/open-clubmanager/releases) installieren.
3. Open ClubManager starten. Deine Daten sind wieder da.

Willst du bei der älteren Version bleiben, zum Beispiel nach dem Weg [zurück zur alten Version](#zuruck-zur-alten-version), klicke im Hinweis auf **Zu den Einstellungen**. Zeigt deine ältere Version diesen Hinweis nicht, weil sie ihn noch nicht kennt, öffne sofort die Einstellungen und arbeite vorher nicht in der App weiter. Dort kannst du trotz des Hinweises:

- eine **Datensicherung wiederherstellen**, etwa die von vor dem Update. Die Datenbank aus der neueren Version wird dabei nicht gelöscht, sondern als Kopie daneben aufbewahrt.
- eine **andere Datenbank wählen**.

Danach arbeitet Open ClubManager wieder normal.

Wählst du in den Einstellungen oder bei der Einrichtung eine Datenbank aus einer neueren Version, erscheint ein entsprechender Hinweis; die bisherige Datenbank bleibt dann geöffnet.

## Updates bei der Zusammenarbeit

Bei der Zusammenarbeit tauschen alle Geräte Änderungen in einem gemeinsamen Format aus. Deshalb:

- **Alle Geräte zeitnah aktualisieren.** Ein Gerät mit einer **älteren** Version nimmt Änderungen von neueren Versionen nicht an und fordert zum Update auf. Seine eigenen Änderungen gehen dabei nicht verloren; sie werden übertragen, sobald es aktualisiert ist.
- Neuere Versionen verstehen Änderungen älterer Versionen immer.
- Absprache im Vorstand: Wer aktualisiert zuerst? Am besten alle innerhalb weniger Tage.

## Bei Problemen

- Startet das Programm nach dem Update nicht oder zeigt eine Fehlermeldung zur Datenbank: **nichts löschen**, Datensicherung bereithalten und im [Issue-Tracker](https://github.com/nordbriselabs/open-clubmanager/issues) melden (ohne echte Mitgliederdaten).
