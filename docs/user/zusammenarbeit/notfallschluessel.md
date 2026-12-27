---
routes:
  - /collaboration/recover
---

# Notfallschlüssel

Der Notfallschlüssel wird beim [Einrichten des Vereins](einrichten.md) einmalig erzeugt. Mit ihm kommt ihr wieder an eure Vereinsdaten und die Verwaltung, wenn **kein Gerät mit der Rolle Vorstand** mehr verfügbar ist – zum Beispiel, weil der einzige Vorstandslaptop gestohlen wurde.

Ihr braucht ihn außerdem in zwei Fällen, in denen noch Vorstandsgeräte da sind:

- jedes Mal, [nachdem ihr ein Vorstandsgerät entfernt habt](#nach-dem-entfernen-eines-vorstandsgerats), auch wenn ihr der Person vertraut oder das Gerät die Rolle Vorstand nur früher hatte, und
- wenn [der Datenaustausch steht, weil es mehrere Gerätelisten gibt](#mehrere-geratelisten-der-datenaustausch-steht).

## Aufbewahren

- Bewahre ihn auf wie einen **Tresorschlüssel**: ausgedruckt im Vereinsordner, im Bankschließfach, beim Vorsitzenden zu Hause.
- **Nicht** im gemeinsamen Cloud-Ordner speichern – wer Ordner und Notfallschlüssel hat, hat vollen Zugriff.
- Niemand sonst kann ihn wiederherstellen – auch nicht die Entwickler von Open ClubManager.

## Verwenden

Verwende ihn nur in den drei Fällen oben. Das Gerät, auf dem du ihn verwendest, hat danach die Rolle Vorstand und damit Zugriff auf alles.

1. Installiere Open ClubManager auf einem Gerät und starte die Einrichtung mit **Notfallschlüssel verwenden** (oder unter **Zusammenarbeit → Notfall**).
2. Füge den ganzen Text des Notfallschlüssels ein oder tippe ihn ab. Wichtig sind die Zeilen `club-id`, `root-sign-key`, `root-age-key` und `check`.
3. Klicke auf **Verein wiederherstellen**.

Dieses Gerät ist danach ein **Vorstandsgerät**. Ist ein anderes Gerät verloren gegangen oder gestohlen, haltet jetzt diese Reihenfolge ein:

1. **Dem verlorenen Gerät den Zugriff auf den gemeinsamen Ordner entziehen:** das Passwort des Cloud-Kontos ändern und das Gerät dort abmelden.
2. **Vollständig abgleichen.** Warte, bis das Sync-Programm des Ordners fertig ist, und klicke auf **Jetzt synchronisieren**, bis alles synchronisiert ist.
3. **Erst dann das Gerät entfernen**, unter [Personen & Geräte](personen-geraete.md#gerat-entfernen).

Kennt dein Gerät beim Entfernen noch nicht alle Änderungen des anderen, gehen diese bei allen verloren. Die App [warnt davor](personen-geraete.md#dieser-computer-kennt-nicht-alle-anderungen). Klappt der Abgleich nicht, könnt ihr das Gerät trotzdem entfernen. War ein Vorstandsgerät dabei, geht es mit dem nächsten Abschnitt weiter.

**Steht dein Computer jetzt zweimal in der Geräteliste?** Ohne Verein meldet er sich bei der Wiederherstellung als neues Gerät an. War er vorher schon im Verein, bleibt der alte Eintrag stehen. Gleicht zuerst vollständig ab und [entfernt](personen-geraete.md#gerat-entfernen) dann den alten Eintrag. Verwechseln kannst du sie auf diesem Computer nicht: Der neue Eintrag hat kein Menü zum Entfernen, denn das eigene Gerät lässt sich nicht entfernen. War der alte Eintrag ein Vorstandsgerät, geht es mit dem nächsten Abschnitt weiter.

Der Notfallschlüssel bleibt gültig – bewahre ihn wieder sicher auf.

!!! warning "Vor Kurzem ein Gerät entfernt?"
    Braucht ihr den Notfallschlüssel, obwohl noch Geräte des Vereins da sind, benutzt ihn auf dem Gerät, auf dem ihr zuletzt jemanden **entfernt** habt, oder auf einem, das davon schon weiß. Schau dort vorher unter **Personen & Geräte** nach, ob die Liste stimmt und das entfernte Gerät nicht mehr als aktiv gilt.

    Der Grund: Zeigt die App nicht mehrere Listen zur Auswahl, bestätigt der Notfallschlüssel die Liste, die das Gerät gerade kennt. War das entfernte Gerät ein Vorstandsgerät, kann sein Besitzer die Entfernung vor anderen Geräten verbergen. Er kann auch absichtlich dafür sorgen, dass ihr den Notfallschlüssel braucht. Benutzt ihr ihn dann auf einem Gerät, das nichts von der Entfernung weiß, kann er die neuen Daten wieder lesen.

### Die Wiederherstellung wurde unterbrochen

Auf einem neuen Gerät kann die Wiederherstellung mittendrin abbrechen, zum Beispiel weil der Ordner nicht erreichbar war oder die App beendet wurde. Open ClubManager meldet dann: **„Die Wiederherstellung mit dem Notfallschlüssel ist noch nicht abgeschlossen“**. Das gilt auch für Geräte, die mit einer früheren Version hängen geblieben sind.

So setzt du sie fort, auch nach einem Neustart:

1. Sorge dafür, dass der gemeinsame Ordner erreichbar ist.
2. Klicke auf **Notfallschlüssel verwenden**.
3. Gib **denselben Notfallschlüssel** ein und wähle **denselben Ordner** wie beim ersten Mal. Bei einem anderen Verein lehnt die App ab und ändert nichts.

Bis dahin zeigt die App auf diesem Gerät keine Vereinsdaten, und du kannst weder einem Verein beitreten noch einen einrichten. Hatte das Gerät vorher eigene Vereinsdaten und wurden sie schon ersetzt, liegt die Sicherung davon (`…-vor-beitritt-…`) weiter neben der Datenbank. Bricht die Wiederherstellung nach dem Ersetzen ab, nennt die Meldung den Namen dieser Sicherung. Die Sicherung ist eine `.db`-Datei und lässt sich **nicht direkt einspielen**, denn das Einspielen nimmt nur `.zip`-Dateien an. Brauchst du die früheren Daten wieder: Kopiere die Sicherung in einen anderen Ordner, nicht in den gemeinsamen Ordner und nicht in einen Cloud-Ordner, am besten auf ein verschlüsseltes Laufwerk. Benenne die Kopie in `clubmanager.db` um, packe sie in eine `.zip`-Datei und spiele diese in den Einstellungen ein. Lösche danach die Kopie und die `.zip`-Datei und leere den Papierkorb. Nach dem Einspielen ist dieses Gerät nicht mehr im Verein. Steht es schon in der Geräteliste des Vereins, bleibt es dort, bis ein Administrator es entfernt. Die Schritte im Einzelnen und was vorher zu klären ist, stehen unter [Frühere Daten zurückholen](beitreten.md#fruhere-daten-zuruckholen). Sind noch Daten da, fragt die App, bevor sie sie ersetzt, und legt vorher eine weitere Sicherung an.

Diese Sicherungen sind **nicht verschlüsselt**. Solange die Wiederherstellung nicht abgeschlossen ist, löscht die App keine davon, danach frühestens nach 30 Tagen. Das gilt auch, wenn die Wiederherstellung gleich geklappt hat. Brauchst du die Daten länger, verschiebe die Sicherung vorher in einen anderen Ordner ([mehr dazu](../funktionen/einstellungen.md#automatisch-angelegte-kopien)).

## Nach dem Entfernen eines Vorstandsgeräts

Entfernt ihr ein **Vorstandsgerät**, haltet diese Reihenfolge ein. Schritt 2 könnt ihr nur auslassen, wenn das Gerät noch da ist und ihr seinem Besitzer vertraut.

1. **Gerät entfernen** unter [Personen & Geräte](personen-geraete.md#gerat-entfernen).
2. **Der Person den Zugriff auf den gemeinsamen Ordner entziehen**, bei eurem Cloud-Anbieter oder im Netzwerk. Das geht nicht über Open ClubManager. Bei einem gestohlenen Gerät heißt das: das Passwort des Cloud-Kontos ändern und das Gerät dort abmelden. Gehört der Ordner dem Konto der Person oder ist es dein eigenes Zweitgerät, gilt mehr: siehe Schritt 2 unter [Wurde die Rolle früher schon verkleinert?](personen-geraete.md#wurde-die-rolle-fruher-schon-verkleinert) Zieht der Ordner dabei um, ändert **danach** etwas an einem Mitglied und prüft auf **jedem** anderen Gerät, ob die Änderung ankommt. Ausgenommen sind Geräte, auf denen die App nach dem Umzug geschlossen bleiben muss: Öffnet sie dort auch dafür nicht. Fehlt sie auf einem Computer, nutzt er vielleicht noch den alten Ordner: Schließt dort die App und stellt ihn um. Ob das entfernte Gerät dort als „entfernt“ steht, sagt hier nichts aus, denn das wusste der Computer vielleicht schon vor dem Umzug.
3. **Den Notfallschlüssel noch einmal verwenden**, unter **Zusammenarbeit → Notfall** auf demselben Gerät, auf dem du das Vorstandsgerät entfernt hast.

Der Grund: Ein früheres Vorstandsgerät kann noch eine zweite Geräteliste schreiben, in der es weiter die Rolle Vorstand hat. Dann steht der Datenaustausch für den ganzen Verein. Nach Schritt 3 hat eine solche Liste keine Wirkung mehr. Schritt 2 muss vorher passieren: Wer noch in den Ordner kommt, kann die Datei aus Schritt 3 löschen, bevor alle Geräte sie gesehen haben. Diese Geräte können dann wieder anhalten.

**Die Rolle Vorstand lässt sich nur entziehen, indem ihr das Gerät entfernt** und bei Bedarf [mit der kleineren Rolle neu einladet](personen-geraete.md#rolle-mit-weniger-rechten). Frühere Versionen haben die Rolle auch so geändert. Beim Entfernen eines solchen Geräts warnt die App, dass seine früheren Änderungen verloren gehen, und nennt die Bereiche. Wollt ihr ein solches Gerät entfernen, braucht ihr den Notfallschlüssel ebenfalls und haltet diese Reihenfolge ein: [Wurde die Rolle früher schon verkleinert?](personen-geraete.md#wurde-die-rolle-fruher-schon-verkleinert)

Nur für Geräte, die **nie** die Rolle Vorstand hatten, auch nicht kurz, ist der Notfallschlüssel nicht nötig. Sie können keine Geräteliste schreiben, die gilt.

## Mehrere Gerätelisten: Der Datenaustausch steht

Meldet Open ClubManager **„Sicherheitswarnung: Der Datenaustausch steht, weil es mehrere Gerätelisten gibt“**, haben zwei Vorstandsgeräte unabhängig voneinander geändert, wer Zugriff hat. Das kann ein Versehen sein. Es kann auch ein früheres Vorstandsgerät sein, das seine Entfernung oder den Verlust der Rolle rückgängig machen will. Die App entscheidet das nicht selbst.

Bis zur Entscheidung könnt ihr alle weiterarbeiten, und jedes Gerät behält seine Änderungen. Danach werden sie ausgetauscht. Das gilt nicht für ein Gerät, das in der gewählten Liste entfernt ist oder weniger Rechte hat: Seine Änderungen übernehmen die anderen dann nicht oder nur zum Teil. Wurde in einer der Listen ein Gerät entfernt oder bekam eines eine größere Rolle, kann es auch andere Geräte treffen: Was sie schon nach der nicht gewählten Liste verschickt haben, gilt dann nicht mehr. Das Gerät, auf dem es gemacht wurde, sendet es beim nächsten Abgleich noch einmal, wenn es den Bereich bearbeiten darf. Sonst bleibt es nur auf diesem Gerät. Neue Geräte aufnehmen, Rollen ändern und Geräte entfernen geht bis zur Entscheidung nicht.

!!! danger "Ohne Notfallschlüssel gibt es keinen Ausweg"
    Nur mit dem Notfallschlüssel lässt sich entscheiden, welche Liste gilt. Auch die Entwickler von Open ClubManager können das nicht für euch tun.

![Zwei Gerätelisten zur Auswahl](../assets/screenshots/collaboration-fork.png){ .screenshot }

So geht ihr vor:

1. **Sprecht euch ab**, am besten am Telefon: Wer hat zuletzt ein Gerät entfernt, aufgenommen oder eine Rolle geändert? Nur eine Person verwendet den Notfallschlüssel.
2. **Könnte ein entferntes oder nicht mehr vertrauenswürdiges Gerät die Ursache sein**, entzieht der Person zuerst beim Cloud-Anbieter den Zugriff auf den Ordner. Sonst kann sie weitere Listen schreiben oder eure Entscheidung löschen, bevor alle Geräte sie gesehen haben.
3. Öffne auf einem Vorstandsgerät die Warnung und klicke auf **Mit Notfallschlüssel entscheiden**.
4. **Vergleiche die Listen**, wie im nächsten Abschnitt beschrieben. Bei jeder steht, wer sie zuerst geändert hat, welche Geräte Zugriff haben und welche entfernt sind. Unterschiede bei Zugriff, Rolle und Namen sind hervorgehoben.
5. **Wähle die richtige Liste**, gib den Notfallschlüssel und dein Passwort ein und klicke auf **Gewählte Liste verwenden**.
6. Prüfe danach unter [Personen & Geräte](personen-geraete.md), ob die Geräte und ihre Rollen stimmen. Änderungen an Geräten und Rollen aus der anderen Liste, die ihr behalten wollt, macht ihr dort noch einmal.
7. **Vergleiche die Rechte der Rollen**: Unter **Zusammenarbeit → Rollen** muss dasselbe stehen wie in der Tabelle [Geräterollen bei der Zusammenarbeit](../erste-schritte/rollen.md#geraterollen-bei-der-zusammenarbeit). Weicht eine Rolle ab oder steht sie nicht in der Tabelle, hat die Liste sie geändert. In der App lässt sich das nicht zurücksetzen, und es gilt für jedes Gerät mit dieser Rolle, auch für neu eingeladene. Gib deshalb jedem betroffenen Gerät unter [Personen & Geräte](personen-geraete.md#rolle-andern) sofort eine Rolle, deren Rechte mit der Tabelle übereinstimmen. Lehnt die App das ab, weil das Gerät dann weniger bearbeiten dürfte, [entferne es und lade es mit der passenden Rolle neu ein](personen-geraete.md#rolle-mit-weniger-rechten). Durfte das Gerät früher mehr bearbeiten als jetzt, zum Beispiel weil die Liste seine Rolle verkleinert hat, lies vor dem Entfernen [Wurde die Rolle früher schon verkleinert?](personen-geraete.md#wurde-die-rolle-fruher-schon-verkleinert) Vergib die geänderte Rolle nicht mehr. Ist die Rolle **Vorstand** selbst geändert, gibt es in der App keinen Ersatz für sie. Durfte eine andere geänderte Rolle den Bereich **Verwaltung** bearbeiten, gilt für diese Geräte auch [Nach dem Entfernen eines Vorstandsgeräts](#nach-dem-entfernen-eines-vorstandsgerats).

### Die richtige Liste erkennen

Eine Liste ist nur richtig, wenn **beides** stimmt:

- Alle verlorenen, gestohlenen und ausgeschiedenen Geräte sind **entfernt**.
- **Jedes** Gerät mit Zugriff ist euch bekannt, gehört noch dazu und hat die richtige Rolle. Ein unbekanntes oder doppeltes Gerät spricht gegen die Liste.

Dass ein bestimmtes Gerät entfernt ist, reicht allein nicht. Wer eine falsche Liste schreibt, kann sein altes Gerät entfernen und ein neues mit einem vertrauten Namen aufnehmen.

**Vergleicht die Kennungen, nicht die Namen.** Eine Liste kann auch die Namen von Personen und Geräten ändern, auch den Namen der Person, die sie geändert hat. Die Kennung eines Geräts lässt sich nicht fälschen. So prüft ihr sie:

1. Jede Person öffnet auf ihrem **eigenen** Gerät die Warnung und klickt auf **Mit Notfallschlüssel entscheiden**. Das zeigt nur die Listen an und ändert nichts.
2. Dort steht bei ihrem Gerät **„Dieses Gerät“**. Sie liest die ganze Kennung darunter am Telefon vor.
3. Wer den Notfallschlüssel verwendet, vergleicht sie mit der Kennung in der Liste, die er wählen will.

Das geht nur auf Geräten, die die Warnung schon zeigen. Fehlt sie auf einem Gerät, muss sein Sync-Programm den Ordner erst abgleichen, oder die App ist noch nicht aktuell.

Achtet außerdem darauf:

- **„Dieses Gerät folgt dieser Liste“** ist keine Empfehlung. Hat dieses Gerät von einer Entfernung noch nichts erfahren, folgt es der falschen Liste.
- **„Zuerst geändert von“** nennt nur, wer die erste Änderung gemacht hat. Weitere Änderungen in derselben Liste können von anderen Geräten stammen.
- Verlasst euch nicht auf die **Uhrzeit**. Sie stammt von der Uhr des anderen Geräts und ist nicht geprüft. Hat das Gerät kein brauchbares Datum angegeben, steht dort, dass sie unbekannt ist.
- **Was die App noch nicht zeigt:** ob eine Liste die Rechte einer Rolle geändert hat, und ob sie bei einem neu aufgenommenen Gerät einen anderen Schlüssel einträgt.
- Warnt die App, dass es **mehr Listen gibt, als zu sehen sind**, kann die richtige fehlen. Wählt nur, wenn ihr die richtige sicher erkennt.
- Ist **dieses Gerät** in der richtigen Liste entfernt, verwendet den Notfallschlüssel auf einem Gerät, das darin noch Zugriff hat.

### Wenn keine Liste ganz stimmt

- Wählt **nie** eine Liste, in der ein unbekanntes Gerät Zugriff hat.
- Sind in einer Liste alle Geräte mit Zugriff bekannt und fehlt nur eine Entfernung, wählt diese Liste und entfernt das Gerät danach unter [Personen & Geräte](personen-geraete.md#gerat-entfernen). War es ein Vorstandsgerät, haltet die Reihenfolge unter [Nach dem Entfernen eines Vorstandsgeräts](#nach-dem-entfernen-eines-vorstandsgerats) ein.
- Hat in jeder Liste ein unbekanntes Gerät Zugriff, wählt noch nicht. Klärt erst, wer es aufgenommen hat. So lange arbeitet jedes Gerät mit seinen eigenen Daten weiter.

### Wenn sich die Listen ändern

Haben sich die Listen inzwischen geändert, lädt Open ClubManager sie neu, und du wählst noch einmal. Auf einem Gerät, das noch nicht zum Verein gehört, musst du dafür noch einmal klicken und das vorher bestätigen: Gibt es dann nur noch eine Liste, wird der Verein sofort mit ihr wiederhergestellt, ohne dass du sie vorher siehst. Prüfe sie danach unter **Personen & Geräte**.

Sagt die Warnung, dass der Notfallschlüssel **schon für mehrere Listen verwendet** wurde, haben ihn zwei Personen für verschiedene Listen benutzt. Verwendet ihn dann einmal für die richtige.

### „Dieses Gerät hat zu einer anderen Geräteliste gewechselt“

Diesen Hinweis zeigt ein Gerät, das bis zur Entscheidung einer anderen Liste gefolgt war. Welche Geräte Zugriff haben, kann sich für dieses Gerät geändert haben. Vergleiche die Liste unter [Personen & Geräte](personen-geraete.md) mit dem, was ihr vereinbart habt. Hat niemand von euch den Notfallschlüssel verwendet, kennt ihn jemand anderes: Klärt das sofort.

## Häufige Fehler

| Meldung | Bedeutung |
|---|---|
| „Der Notfallschlüssel ist unvollständig oder enthält einen Tippfehler“ | Text prüfen, besonders die Zeile `check` |
| „Dieser Notfallschlüssel gehört zu einem anderen Verein“ | falscher Schlüssel oder falscher Ordner |
| „Die Wiederherstellung mit dem Notfallschlüssel ist noch nicht abgeschlossen“ | [noch einmal starten](#die-wiederherstellung-wurde-unterbrochen), mit demselben Schlüssel und Ordner |
| „Dieser Ordner gehört zu einem anderen Verein als die begonnene Wiederherstellung“ | den Ordner vom ersten Mal wählen |
| „Dieses Gerät ist in der Geräteliste entfernt“ | den Notfallschlüssel auf einem Gerät verwenden, das noch Zugriff hat |
| „Im Vereinsordner am Speicherort ist … im Weg“ oder „fehlt … die Berechtigung“ | nichts wurde geändert; [in dieser Reihenfolge vorgehen](personen-geraete.md#etwas-im-ordner-verhindert-das-entfernen) |
| „Im Speicherort liegt eine Schlüsseldatei, die nicht von diesem Gerät stammt“ | noch einmal versuchen; kommt die Meldung wieder, prüfen, wer auf den Ordner zugreifen kann |
