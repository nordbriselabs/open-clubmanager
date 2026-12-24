# Updates und Datensicherung

Diese Seite fasst zusammen, wie Open ClubManager deine Daten bei Updates schützt, wo die Sicherungen liegen und was du tun kannst, wenn etwas schiefgeht. Die Einzelheiten stehen unter [Einstellungen & Datensicherung](../funktionen/einstellungen.md#datensicherung) und [Updates & Datenbankversionen](updates.md).

## Welche Sicherungen es gibt

| Sicherung | Wer legt sie an? | Wo liegt sie? | Wie lange bleibt sie? |
|---|---|---|---|
| **Eigene Sicherung**, z. B. `clubmanager-backup-2026-12-15.zip` | du, über **Jetzt sichern** in den [Einstellungen](../funktionen/einstellungen.md#sicherung-erstellen) | dort, wo Open ClubManager Downloads speichert (meist der Ordner „Downloads“); bewahre sie danach an einem anderen Ort auf | bis du sie löschst |
| **Kopie vor einem Update**, z. B. `clubmanager.pre-migration-v00017-20261215-101500.123.db` | Open ClubManager, automatisch beim ersten Start nach einem Update, das die Datenbank ändert | im selben Ordner wie die Datenbankdatei | je Stand die neueste, für die drei jüngsten Stände ([Einzelheiten](../funktionen/einstellungen.md#automatische-sicherung-bei-updates)) |
| **Kopie vor dem Einspielen**, z. B. `clubmanager.pre-restore-20261215-101500.123.db` | Open ClubManager, automatisch beim Einspielen einer Sicherung | im selben Ordner wie die Datenbankdatei | nur die neueste, höchstens 30 Tage ([Einzelheiten](../funktionen/einstellungen.md#automatisch-angelegte-kopien)) |

Den Ordner der Datenbankdatei siehst du in den [Einstellungen](../funktionen/einstellungen.md#datenbankpfad) unter **Datenbankpfad**. Heißt deine Datenbank nicht `clubmanager.db`, beginnen die Namen der Kopien mit dem Namen deiner Datenbank.

!!! warning "Alle Sicherungen enthalten alle Daten"
    Sicherungen und Kopien sind **nicht verschlüsselt**. Sie enthalten alle Mitglieder- und Bankdaten, auch von Personen, die du inzwischen in der App gelöscht hast. Bewahre sie geschützt auf und lösche Kopien, die du nicht mehr brauchst.

Die automatischen Kopien liegen auf derselben Festplatte wie die Datenbank. Geht der Computer kaputt oder verloren, sind sie mit weg. Sie ersetzen deshalb **keine eigene Sicherung an einem anderen Ort**.

## Automatische Sicherung vor Updates

Bringt ein Update Änderungen an der Datenbank mit, läuft beim ersten Start eine [Datenbank-Migration](updates.md#was-beim-ersten-start-passiert). Vorher legt Open ClubManager automatisch eine Kopie der Datenbank an:

- Die Kopie liegt im **selben Ordner wie die Datenbankdatei**. Im Namen stehen der Stand der Datenbank vor dem Update (z. B. `v00017`) sowie Datum und Uhrzeit in UTC. Ist der Name schon belegt, folgt eine Zahl wie `-1`.
- Open ClubManager **prüft die Kopie** und schreibt sie vollständig auf die Festplatte, **bevor** die Datenbank umgestellt wird.
- Lässt sich die Kopie nicht anlegen, etwa weil die Festplatte voll ist oder das Schreibrecht im Ordner fehlt, wird die Datenbank **nicht verändert**. Open ClubManager lädt deine Daten dann nicht, und die Seiten der App zeigen nur Ladefehler. Schaffe dann Platz oder prüfe die Rechte und starte erneut.
- Ändert ein Update die Datenbank nicht, oder ist die Datenbank ganz neu und noch leer, entsteht keine Kopie.
- Nach einem **gelungenen** Update werden ältere Kopien gelöscht: Von jedem Datenbankstand bleibt nur die neueste Kopie, und das für die drei jüngsten Stände; die gerade angelegte Kopie bleibt immer. Scheitert ein Update, wird nichts gelöscht. Gelöscht werden nur Kopien mit genau diesem Namensmuster; willst du eine länger aufheben, kopiere sie an einen anderen Ort. [Einzelheiten](../funktionen/einstellungen.md#automatische-sicherung-bei-updates).
- Sobald du nach dem Update geprüft hast, dass alles stimmt, und eine eigene Sicherung erstellt hast, kannst du die Kopien auch selbst löschen.

Mehr dazu: [Automatische Sicherung bei Updates](../funktionen/einstellungen.md#automatische-sicherung-bei-updates).

## Zu einer Sicherung zurückgehen

Zurückgehen heißt immer: eine Sicherung **in der App einspielen** (siehe [Wiederherstellung über die App](#wiederherstellung-uber-die-app)). Alles, was du nach dem Stand der Sicherung geändert hast, geht dabei verloren – außer bei der [Zusammenarbeit](#zuruckgehen-zusammenarbeit): Dort kommen bereits geteilte Änderungen zurück. Die aktuelle Datenbank bleibt als Kopie vor dem Einspielen erhalten.

### Aus einer eigenen Sicherung (`.zip`)

Spiele die `.zip`-Datei in den [Einstellungen](../funktionen/einstellungen.md#sicherung-einspielen) ein. Stammt sie aus einer neueren Version von Open ClubManager als der installierten, lehnt die App sie ab; aktualisiere dann zuerst.

### Aus der Kopie vor einem Update

So kommst du auf den Stand von direkt vor dem Update, zum Beispiel weil du zur alten Version zurückwillst:

1. Willst du zur alten Version zurück, installiere **die Version, die du vor dem Update hattest**. Zeigt sie beim Start den [Hinweis „Bitte aktualisiere Open ClubManager“](#hinweis-neuere-version), klicke dort auf **Zu den Einstellungen**. Ältere Versionen kennen diesen Hinweis noch nicht und öffnen die Datenbank womöglich trotzdem; öffne dann sofort die Einstellungen und arbeite vorher nicht in der App weiter. Bleibst du bei der neuen Version, öffne einfach die Einstellungen.
2. Kopiere die Datei `….pre-migration-v….db` aus dem Ordner der Datenbank an einen anderen Ort, zum Beispiel auf den Schreibtisch. Lass das Original liegen.
3. Benenne die Kopie in `clubmanager.db` um. Unter Windows schalte vorher im Explorer unter **Ansicht** die **Dateinamenerweiterungen** ein, sonst heißt die Datei am Ende `clubmanager.db.db`. Packe sie dann sie in eine `.zip`-Datei (Windows: Rechtsklick → **Senden an → ZIP-komprimierter Ordner**; macOS: Rechtsklick → **Komprimieren**).
4. Klicke unter **Datensicherung** auf **Backup-Datei auswählen (.zip)**, wähle die `.zip`-Datei, klicke auf **Backup einspielen** und bestätige.
5. **Starte Open ClubManager neu.**

Bleibst du bei der neuen Version, wird die eingespielte Datenbank schon beim Einspielen wieder auf den neuen Stand gebracht; dabei entsteht erneut eine Kopie vor dem Update. Sie ersetzt die bisherige Kopie desselben Stands, die gelöscht wird, sobald das Einspielen gelungen ist; deshalb kopierst du die Datei in Schritt 2 an einen anderen Ort. Lösche die `.zip`-Datei und die Kopie vom Schreibtisch, sobald alles stimmt.

<a id="zuruckgehen-zusammenarbeit"></a>

!!! note "Bei der Zusammenarbeit"
    Das Einspielen setzt nur die Vereinsdaten auf den Stand der Sicherung zurück, nicht den Abgleich mit den anderen Geräten. Was dabei genau passiert und wann die Synchronisierung gesperrt bleibt, steht unter [Sicherung einspielen](../funktionen/einstellungen.md#sicherung-einspielen).

    **Bereits geteilte Änderungen erscheinen wieder.** Beim nächsten Abgleich holt sich dein Computer alle Änderungen aus dem gemeinsamen Ordner zurück, die seit der Sicherung geteilt wurden: die der anderen und deine eigenen. Verloren gehen nur Änderungen, die dein Computer noch nicht geteilt hatte. Eine Sicherung einzuspielen macht geteilte Änderungen also nicht rückgängig; korrigiere sie stattdessen in der App.

    Fehlt im gemeinsamen Ordner eine Datei mit deinen Änderungen, versucht es dein Computer bei jedem Abgleich erneut. Solange deine eigenen Änderungen in einem Bereich fehlen, kannst du von diesem Computer aus kein Gerät aufnehmen, das diesen Bereich sehen darf. Warte, bis der Ordner vollständig abgeglichen ist, oder hole die Datei aus dem Papierkorb oder Versionsverlauf eures Cloud-Dienstes zurück.

    **Gleicht nach dem Einspielen erst vollständig ab, bevor ihr ein Gerät entfernt.** Dein Computer kennt bis dahin nur die Änderungen der anderen aus der Sicherung. Entfernst du vorher ein Gerät, gehen seine neueren Änderungen bei allen verloren. Die App [warnt davor](../zusammenarbeit/personen-geraete.md#dieser-computer-kennt-nicht-alle-anderungen). Das gilt auch, wenn du die Sicherung wegen falscher Änderungen genau dieses Geräts eingespielt hast.

## Hinweis „neuere Version“ { #hinweis-neuere-version }

Open ClubManager zeigt den Hinweis **„Bitte aktualisiere Open ClubManager“**, wenn die Datenbank schon von einer **neueren** Version geöffnet und umgestellt wurde, etwa weil du eine ältere Version installiert oder die Datenbank von einem schon aktualisierten Computer mitgenommen hast.

Das bedeutet:

- Die installierte Version kann die Datenbank nicht lesen. Damit nichts kaputtgeht, **öffnet sie die Datenbank nicht und verändert sie nicht**. Deine Daten sind sicher.
- **Lösung:** die neueste Version installieren und Open ClubManager neu starten.
- Willst du bei der älteren Version bleiben, klicke auf **Zu den Einstellungen**. Dort kannst du eine andere Datenbank wählen oder eine Sicherung einspielen, die zu dieser Version passt, etwa die [Kopie vor dem Update](#aus-der-kopie-vor-einem-update).

Dieselbe Prüfung gilt beim Einspielen: Eine Sicherung aus einer neueren Version lehnt Open ClubManager mit der Meldung „Die Sicherung stammt aus einer neueren Version von Open ClubManager“ ab, und deine aktuellen Daten bleiben unverändert. Wählst du unter **Datenbankpfad** eine Datenbank aus einer neueren Version, bleibt die bisherige Datenbank geöffnet.

Mehr dazu: [Hinweis „Bitte aktualisiere Open ClubManager“](updates.md#hinweis-bitte-aktualisiere-open-clubmanager).

## Wiederherstellung über die App

Eine Sicherung spielst du in den [Einstellungen](../funktionen/einstellungen.md#sicherung-einspielen) unter **Datensicherung** ein: Datei auswählen, **Backup einspielen**, bestätigen, Open ClubManager neu starten. Dabei schützt dich die App so:

- **Prüfung vorher:** Die Sicherung muss eine unbeschädigte Datenbank von Open ClubManager enthalten und darf nicht aus einer neueren Version stammen. Sonst erscheint eine Meldung, und es wird nichts eingespielt.
- **Kopie der aktuellen Datenbank:** Vor dem Umschalten legt Open ClubManager eine Kopie der bisherigen Datenbank im selben Ordner an. Wo sie liegt und wann sie gelöscht wird, zeigt die App nach dem Einspielen an. Lässt sich die Kopie nicht anlegen, etwa weil die Festplatte voll ist, wird nichts eingespielt.
- **Fehler unterwegs:** Schlägt das Einspielen fehl, bleibt die bisherige Datenbank aktiv. Läuft gerade ein Abgleich der Zusammenarbeit, wird ebenfalls nichts eingespielt; versuche es dann später erneut.

Bei jeder dieser Meldungen bleiben deine aktuellen Daten unverändert.

## Wenn etwas schiefgeht

- **Nichts löschen.** Weder die Datenbankdatei noch Sicherungen oder automatische Kopien, bis alles wieder läuft und du die Daten geprüft hast.
- **Ladefehler beim ersten Start nach einem Update:** Zeigen alle Seiten nur Ladefehler, kann es sein, dass die Kopie vor dem Update nicht angelegt werden konnte. Die Datenbank ist dann unverändert. Prüfe freien Speicherplatz und Schreibrechte im Ordner der Datenbank und starte erneut.
- **Startet die App nach dem Update gar nicht oder zeigt einen anderen Datenbankfehler:** Halte deine letzte Sicherung und die Kopie vor dem Update bereit und melde den Fehler im [Issue-Tracker](https://github.com/nordbriselabs/open-clubmanager/issues), ohne echte Mitgliederdaten.
- **Nach dem Zurückgehen:** Stichproben machen (Mitgliederzahl, einige Bankdaten) und danach eine neue eigene Sicherung erstellen.
