# Personen & Geräte

Unter **Zusammenarbeit** findest du die Reiter **Übersicht**, **Personen & Geräte**, **Einladungen**, **Rollen** und **Notfall**. Einladen, Rollen ändern und Geräte entfernen darf nur der **Vorstand**.

## Person einladen

1. **Wer und welche Rolle:** Name der Person und ihre Rolle (Vorstand, Kassierer, Schriftführer, Übungsleiter, Gerätewart). Open ClubManager zeigt, was die Rolle darf.
2. **Zugang zum Ordner:** Gib der Person bei eurem Cloud-Anbieter Schreibzugriff auf den gemeinsamen Ordner. Das geht nicht über Open ClubManager – du bekommst aber eine Schritt-für-Schritt-Anleitung für Nextcloud, OneDrive, Dropbox oder Google Drive.
3. **Einladungscode:** Gib der Person den 26-stelligen Code **nur persönlich oder lies ihn am Telefon vor**. Schicke ihn nicht per E-Mail, Messenger oder SMS: Wer den Code unterwegs verändern kann, könnte sonst den Beitritt angreifen. Open ClubManager bietet deshalb keinen E-Mail-Text an.

Der Code ist **7 Tage** gültig und funktioniert **einmal**. Die Person braucht die **aktuelle Version** von Open ClubManager. Offene Einladungen siehst du im Reiter **Einladungen** und kannst sie dort **zurückziehen**.

!!! tip "Zuerst alle Vorstandsgeräte aktualisieren"
    Aktualisiert Open ClubManager zuerst auf allen Geräten mit der Rolle Vorstand, bevor ihr neue Personen einladet. Ein Vorstandsgerät mit einer älteren Version erstellt Einladungen mit dem alten, schwächeren Sicherheitscode.

Einladungen, die mit einer älteren App-Version oder vor der Wiederherstellung einer Sicherung oder dem [Wechsel auf eine Kopie der Datenbank](../funktionen/einstellungen.md#datenbankpfad) erstellt wurden, zeigt der Reiter **Einladungen** als **veraltet**. Sie funktionieren nicht mehr; erstelle bei Bedarf eine neue.

## Beitrittsanfrage bestätigen

Wenn die eingeladene Person beitritt, erscheint bei dir eine **Beitrittsanfrage**.

1. Steht dort **„Warte auf das neue Gerät“**, tauschen beide Geräte gerade über den gemeinsamen Ordner je eine kleine Datei aus. Das dauert je nach Sync-Programm einige Sekunden bis Minuten; der Dialog aktualisiert sich von selbst.
2. Ruf die Person an (oder sprich persönlich mit ihr) und frag nach dem **Sicherheitscode**, den sie auf ihrem Bildschirm sieht.
3. Gib ihn ein und klicke auf **Zugriff geben**.

Stimmt der Code nicht, **lehne die Anfrage ab** – dann hat jemand anderes die Einladung benutzt. Nach drei falschen Codes wird die Anfrage automatisch abgelehnt.

Für jede Einladung gibt es nur **einen** Versuch: Zieht die Person ihre Anfrage zurück, nachdem ihr Sicherheitscode angezeigt wurde, oder benutzt noch jemand denselben Code, brauchst du eine **neue Einladung**.

| Hinweis bei der Anfrage | Bedeutung |
|---|---|
| „Mehrere Anfragen haben denselben Einladungscode benutzt“ | Jemand anderes kennt den Code. Alle Anfragen ablehnen, neue Einladung erstellen |
| „Diese Anfrage stammt von einer älteren App-Version“ | Die Person aktualisiert Open ClubManager auf ihrem Gerät und tritt mit einer neuen Einladung neu bei |
| „Sicherheitswarnung: Eine fremde Datei liegt im Ordner“ | Im Ordner liegt eine Datei zu diesem Beitritt, die keines der beiden Geräte geschrieben hat. Anfrage ablehnen, neue Einladung erstellen |

Liegen sehr viele fehlerhafte Anfragen im Ordner, zeigt die App nur einen Teil davon. Lehnst du die angezeigten ab, erscheinen die nächsten. Anfragen, die du annehmen kannst, siehst du immer.

## Rollen

Die fünf Rollen sind fest vorgegeben:

| Rolle | Darf |
|---|---|
| **Vorstand** | alles sehen und bearbeiten, andere einladen |
| **Kassierer** | Bankdaten und Finanzen bearbeiten, Mitglieder und Kontakte sehen |
| **Schriftführer** | Mitglieder und Kontaktdaten pflegen |
| **Übungsleiter** | Mitgliederliste und Inventar sehen |
| **Gerätewart** | Inventar bearbeiten, Mitgliederliste sehen |

Die vollständige Tabelle steht unter [Benutzer & Rollen](../erste-schritte/rollen.md#geraterollen-bei-der-zusammenarbeit).

### Rolle ändern

Unter **Personen & Geräte → Rolle ändern**. Das geht, wenn das Gerät mit der neuen Rolle alles weiter bearbeiten darf, was es bisher bearbeiten durfte, zum Beispiel vom Übungsleiter zum Kassierer.

!!! warning "Die Änderung ist mittendrin abgebrochen?"
    Das Gerät kann dann schon Schlüssel für Bereiche haben, die seine Rolle nicht sehen darf. Auf dem Vorstandsgerät steht das beim Synchronisierungsstatus unter „Letzter Fehler“, zurzeit auf Englisch: „a device may still have a key its role does not allow“, mit Bereich und Gerät. Wiederhole die Änderung oder mache eine andere an Rollen oder Geräten, und zwar **auf demselben Computer**. Damit beginnt ein neuer Schlüssel, und der Hinweis verschwindet. Bleibt er stehen, lässt der gemeinsame Ordner das nicht zu: Geh vor wie unter [Etwas im Ordner verhindert das Entfernen](#etwas-im-ordner-verhindert-das-entfernen). Was vor dem neuen Schlüssel geschrieben wurde, bleibt für das Gerät lesbar.

### Rolle mit weniger Rechten

Dürfte das Gerät mit der neuen Rolle in einem Bereich nichts mehr bearbeiten, ändert Open ClubManager die Rolle nicht. Beispiel: Ein Kassierer wird Übungsleiter. Der Grund: Mit einer veränderten App könnte das Gerät seine alten Rechte sonst weiter nutzen. Erst wenn es entfernt ist, gelten seine späteren Änderungen nicht mehr. Der Dialog führt dich durch die Schritte unten.

**Durfte das Gerät früher schon einmal mehr bearbeiten als jetzt?** Dann warnt dich der Dialog. Folge in diesem Fall nicht den Schritten unten, sondern dem Abschnitt [Wurde die Rolle früher schon verkleinert?](#wurde-die-rolle-fruher-schon-verkleinert) Sonst gehen frühere Änderungen verloren, auch wenn ihr der Person vertraut.

1. **Noch einmal abgleichen**, solange ihr der Person vertraut. Was beim Entfernen noch nicht auf deinem Gerät angekommen ist, geht verloren. Vertraut ihr der Person nicht mehr, überspringt diesen Schritt. Warnt der Dialog beim Entfernen, dass dein Computer nicht alle Änderungen kennt, geht nach [Dieser Computer kennt nicht alle Änderungen](#dieser-computer-kennt-nicht-alle-anderungen) vor.
    1. Die Person wartet, bis auf ihrem Gerät **„Alles synchronisiert“** steht. Das heißt nur, dass ihre Änderungen im Ordner auf ihrem Computer liegen.
    2. Wartet, bis das Sync-Programm des Ordners (z. B. Nextcloud oder OneDrive) auf **beiden** Computern fertig ist.
    3. Klicke auf deinem Gerät auf **Jetzt synchronisieren**.
    4. Frag die Person, was sie zuletzt geändert hat, und schau nach, ob du es auf deinem Gerät siehst. Erst dann geht es weiter.
2. **Das Gerät entfernen.** War es ein Vorstandsgerät, beachte den Hinweis unter [Gerät entfernen](#gerat-entfernen).
3. **Die Person mit der neuen Rolle [neu einladen](#person-einladen).**

Auf demselben Computer kann die Person mit der alten Datenbankdatei nicht noch einmal beitreten. Sie trägt vorher unter [Einstellungen → Datenbankpfad](../funktionen/einstellungen.md#datenbankpfad) eine **neue Datei** mit vollständigem Pfad ein, zum Beispiel `C:\Users\Max\Documents\verein-neu.db`, und speichert. Die Datei gehört nicht in den gemeinsamen Ordner. Danach tritt sie [wie ein neues Gerät](beitreten.md) bei. Weitere Benutzerkonten legt sie dort neu an. Die alte Datei enthält noch alle bisherigen Daten: Sie sollte gelöscht werden, sobald der Beitritt geklappt hat.

Was die Person bereits gesehen hat, lässt sich nicht zurückholen.

### Wurde die Rolle früher schon verkleinert?

Frühere Versionen haben eine Rolle auch dann geändert, wenn das Gerät dadurch weniger bearbeiten durfte. Mit einer veränderten App kann ein solches Gerät die alten Rechte weiter nutzen.

- **Ihr vertraut der Person, und das Gerät behält seine jetzige Rolle:** Ihr müsst nichts tun.
- **Ihr vertraut der Person nicht mehr, und das Gerät ist noch aktiv:** Entfernt es, und zwar in der Reihenfolge unten.
- **Das Gerät ist verloren oder gestohlen, wird verkauft, weitergegeben oder ersetzt oder soll noch weniger Rechte bekommen:** Haltet ebenfalls die Reihenfolge unten ein, auch wenn ihr der Person vertraut.

!!! danger "Nicht einfach entfernen"
    Entfernst du das Gerät mit der kleineren Rolle, verschwinden bei allen auch die Änderungen, die es **früher** zu Recht in den entzogenen Bereichen gemacht hat. Das passiert auch, wenn alles abgeglichen ist.

Der Dialog **Gerät entfernen** warnt davor. Er nennt die betroffenen Bereiche und eine Rolle, mit der die Änderungen erhalten bleiben.

- Die App warnt auch dann, wenn das Gerät dort vielleicht nie etwas geändert hat. Sicher feststellen kann sie das nicht.
- **Trotzdem entfernen** geht erst, wenn du den Verlust ausdrücklich bestätigst. Das kann richtig sein, wenn es schnell gehen muss, zum Beispiel nach einem Diebstahl, und euch die früheren Änderungen weniger wichtig sind.
- Hat sich inzwischen etwas geändert, zum Beispiel durch ein anderes Vorstandsgerät, zeigt der Dialog die neuen Bereiche und fragt noch einmal.
- Vorstandsgeräte mit einer älteren App-Version entfernen weiter **ohne Warnung**. Aktualisiert sie zuerst.

![Der Dialog „Gerät entfernen“ mit der Warnung vor verlorenen Änderungen](../assets/screenshots/collaboration-remove-loss.png){ .screenshot }

So bleiben die Änderungen erhalten:

1. **Abgleichen**, falls die Person das Gerät noch hat und ihr ihr vertraut: wie in Schritt 1 unter [Rolle mit weniger Rechten](#rolle-mit-weniger-rechten). Sonst weiter mit Schritt 2.
2. **Dem Gerät den Weg zum gemeinsamen Ordner sperren.**
    1. Nur bei Verlust, Diebstahl, Verkauf oder Weitergabe: Ändert zuerst das Passwort des Cloud-Kontos, mit dem das Gerät angemeldet ist, und meldet das Gerät dort ab. Bei einem Netzlaufwerk ändert ihr die Zugangsdaten. Gebt ihr das Gerät aus der Hand, macht das vorher und setzt den Computer am besten ganz zurück. Sonst meldet darauf zuerst das Sync-Programm ab, damit ihr den Ordner nicht bei allen löscht. Löscht erst dann die alte Datenbankdatei, [ihre Kopien](../funktionen/einstellungen.md#automatisch-angelegte-kopien), den Ordner `keys` daneben und den Sync-Ordner, und leert den Papierkorb.
    2. Entzieht der Person den Zugriff auf den Ordner, beim Cloud-Anbieter oder auf dem Netzlaufwerk. Prüft, dass keines ihrer Geräte mehr an den Ordner kommt. Erst dann geht es weiter. Zwei Sonderfälle:
        - **Der Ordner gehört ihrem Konto:** Dann lässt sich ihr der Zugriff nicht entziehen, und der Ordner muss zuerst in ein anderes Konto umziehen. Stellt dabei **jeden** Computer um: Einer mit dem alten Ordner gleicht weiter mit der Person ab, und die App warnt nicht davor.
            1. Wartet, bis auf allen anderen Geräten des Vereins **„Alles synchronisiert“** steht **und** überall das Sync-Programm fertig ist, auch auf dem Computer, der kopiert. Sonst fehlen Änderungen im neuen Ordner, und die App schickt sie nicht noch einmal. Schließt dann überall Open ClubManager.
            2. Kopiert den ganzen Unterordner „Open ClubManager – *Vereinsname*“ in das andere Konto und gebt ihn dort ohne die Person frei.
            3. Trennt auf jedem Computer die alte Freigabe im Sync-Programm und benennt **danach** den alten Ordner auf dem Computer um. Löscht ihn nicht. Manche Sync-Programme löschen ihn beim Trennen selbst: Macht deshalb vorher eine Kopie.
            4. Richtet auf jedem Computer den neuen Ordner genau unter dem bisherigen Pfad ein, denn die App kann keinen anderen übernehmen. Öffnet sie erst wieder, wenn er dort vollständig ist. Lässt sich der Pfad auf einem Computer nicht einrichten, etwa weil der Anbieter den Kontonamen in den Pfad schreibt, lasst die App dort geschlossen, auch bei den Prüfungen unten. Dieses Gerät gleicht dann vorerst nicht mehr ab.
            5. Behaltet den alten Ordner oder die Kopie, bis alle Geräte über den neuen Ordner die letzten Änderungen der anderen zeigen.
        - **Es ist dein eigenes Zweitgerät, und du entfernst es selbst:** Dein Computer braucht den Ordner weiter. Es genügt, das Passwort zu ändern und das Gerät abzumelden, wenn es beim Cloud-Anbieter danach sicher abgemeldet ist. Bist du nicht sicher, muss dein altes Konto den Zugriff verlieren, auch wenn ein anderes Vorstandsgerät die weiteren Schritte macht. Erst danach geht es mit Schritt 3 weiter:
            - **Der Ordner gehört deinem alten Konto:** Ihn für ein neues Konto freizugeben reicht nicht. Zieht ihn in ein anderes Konto um wie im ersten Sonderfall, und gebt ihn nicht für dein altes frei.
            - **Er gehört jemand anderem:** Lass ihn für ein neues Cloud-Konto von dir freigeben. Warte, bis dein Sync-Programm fertig ist, schließe die App und stelle deinen Computer um wie im ersten Sonderfall, Punkte 3 bis 5. Lass dann deinem alten Konto den Zugriff entziehen.
    3. Warte, bis das Sync-Programm auf **deinem** Computer fertig ist, und klicke dann auf **Jetzt synchronisieren**.
3. **Dem Gerät die frühere Rolle zurückgeben**, unter **Rolle ändern**. Mit ihr muss es alles bearbeiten dürfen, was es jemals durfte und was es jetzt darf. Nehmt die Rolle, die der Dialog **Gerät entfernen** nennt; er führt dich auch zu **Rolle ändern**. Eine andere kann nach mehreren Wechseln zu wenig umfassen, auch wenn die App sie annimmt. Dann warnt der Dialog weiter vor früheren Rechten: Entfernt das Gerät noch nicht, sondern gebt ihm die Rolle, die er jetzt nennt. Sagt er, dass keine Rolle passt, lassen sich die früheren Änderungen in der App nicht vollständig erhalten.

    Nehmt die Rolle **Vorstand** nur, wenn der Dialog sie nennt. Beispiel: Aus einem Kassierer wurde ein Schriftführer. Der Grund für die Vorsicht: Für die Rolle Vorstand liegen danach die Schlüssel zu allen Daten für das Gerät im Ordner, und ihr braucht den Notfallschlüssel (Schritt 5).

    Gebt die Rolle nur auf einem **aktualisierten** Vorstandsgerät zurück. Mit einer veränderten App kann das Gerät schon vorher Änderungen für die neue Rolle vorbereitet haben. Sie werden nicht gültig, wenn die aktuelle App die Rolle vergibt. Vergibt eine [ältere App-Version](../migration/versionshinweise.md#nachste-version-rollen-nur-auf-aktualisierten-vorstandsgeraten-vergeben) die Rolle, werden sie gültig.

4. **Das Gerät sofort danach entfernen**, auch das auf einem aktualisierten Vorstandsgerät. Bist du über den Dialog zu **Rolle ändern** gekommen, erinnert dich ein Hinweis unter **Personen & Geräte** daran, bis das Gerät entfernt ist oder du ihn ausblendest.

    Ist der Ordner in Schritt 2 umgezogen, seht nach dem nächsten Abgleich auf **jedem** Gerät unter **Personen & Geräte** nach, ob das Gerät dort als „entfernt“ steht. Wenn nicht, nutzt dieser Computer vielleicht noch den alten Ordner: Schließt dort die App und stellt ihn um wie in Schritt 2.

5. **[Den Notfallschlüssel noch einmal verwenden](notfallschluessel.md#nach-dem-entfernen-eines-vorstandsgerats)**, wenn das Gerät jemals die Rolle Vorstand hatte, auch nur kurz in Schritt 3. Prüft vorher diese beiden Punkte, denn der Notfallschlüssel bestätigt den Stand:
    - Steht unter **Personen & Geräte** ein Gerät, das ihr nicht kennt? Dann entfernt es.
    - Stimmt der Reiter **Rollen** mit der [Tabelle der Geräterollen](../erste-schritte/rollen.md#geraterollen-bei-der-zusammenarbeit) überein? Wenn nicht, geht nach dem Notfallschlüssel vor wie in Schritt 7 unter [Mehrere Gerätelisten](notfallschluessel.md#mehrere-geratelisten-der-datenaustausch-steht).
6. **Alle Bereiche prüfen, die das Gerät vor Schritt 3 jemals bearbeiten durfte**, die früher entzogenen und die mit der kleineren Rolle. Unerlaubte Änderungen des Geräts können dort gültig geworden sein, denn mit einer veränderten App konnte es seine alten Rechte weiter nutzen. Die App kann sie nicht von erlaubten unterscheiden. Hat in Schritt 3 eine ältere App-Version die Rolle vergeben, oder kam das Gerät danach noch an den Ordner, prüft **alle Bereiche der neuen Rolle**, bei der Rolle Vorstand also alle fünf:
    - **Mitglieder:** auch Gruppen, Abteilungen, Ämter, Haushalte, Ehrungen, Qualifikationen, Aufgaben, Termine, Anwesenheit, Versammlungen und Beschlüsse
    - **Kontaktdaten:** auch Erziehungsberechtigte
    - **Bankdaten:** auch SEPA-Mandate, Lastschriftläufe, die SEPA-Gläubigerdaten des Vereins und Bankangaben zu Buchungen
    - **Finanzen:** auch Beiträge, Beitragsmodelle, Spender, Zuwendungsbestätigungen und die Vereinsdaten dafür in den Einstellungen
    - **Inventar:** auch Ausleihen, Prüfungen und Wartungen

    Prüft auch, ob Einträge **fehlen**. Der Verlauf zeigt nicht, was ein anderes Gerät geändert oder gelöscht hat: Vergleicht mit euren Unterlagen oder früheren Listen. Nur [endgültige Löschungen](loeschungen.md) führt die App in einer Liste.

7. **Den Ordner nur wieder freigeben, wenn das alte Gerät ihn nicht in falschen Händen erreichen kann.** Die Schlüssel aus Schritt 3 liegen weiter dort. Mit ihnen lässt sich auf dem alten Gerät alles bis zum Entfernen lesen, was die zurückgegebene Rolle sehen darf, bei der Rolle Vorstand also alles.
    - **Ihr vertraut der Person nicht mehr:** Der Zugriff bleibt **dauerhaft** entzogen.
    - **Das Gerät ist verloren, gestohlen, verkauft oder weitergegeben:** Gebt den Ordner erst frei, wenn das Gerät beim Cloud-Anbieter sicher abgemeldet ist. Seid ihr nicht sicher, gebt ihn nur für ein neues Cloud-Konto der Person frei.
    - **Die Person hat das Gerät noch, und ihr vertraut ihr:** Ihr könnt den Ordner wieder freigeben.

    Danach [ladet ihr die Person mit der passenden Rolle neu ein](#person-einladen). Tritt sie auf demselben Computer bei, gilt dasselbe wie unter [Rolle mit weniger Rechten](#rolle-mit-weniger-rechten).

## Gerät entfernen

Wenn ein Gerät verloren geht, gestohlen wird oder jemand aus dem Amt ausscheidet: **Personen & Geräte → Gerät entfernen** und den Grund wählen.

**Warnt dich der Dialog vor verlorenen Änderungen?** Dann brich ab und lies zuerst nach. Das gilt für jedes Gerät, auch bei Verlust oder Diebstahl. Entfernen lässt sich nicht rückgängig machen.

- Der Dialog sagt, dass **dieser Computer nicht alle Änderungen kennt**: weiter mit [Dieser Computer kennt nicht alle Änderungen](#dieser-computer-kennt-nicht-alle-anderungen).
- Der Dialog sagt, dass das Gerät **früher mehr bearbeiten durfte als jetzt**: weiter mit [Wurde die Rolle früher schon verkleinert?](#wurde-die-rolle-fruher-schon-verkleinert)
- **Beides:** Klärt zuerst das Erste, danach das Zweite.

Ist das Gerät noch da und vertraut ihr der Person, [gleicht vorher noch einmal ab](#rolle-mit-weniger-rechten).

Danach gilt:

- Das Gerät erhält **keine neuen Daten** mehr.
- Änderungen, die es ab jetzt macht, werden von allen **ignoriert**.
- Was **bereits** auf dem Gerät gespeichert ist, kann nicht gelöscht werden.

!!! warning "War es ein Vorstandsgerät? Danach den Notfallschlüssel verwenden"
    Entferne zuerst hier das Gerät. Ist es verloren gegangen, gestohlen oder nicht mehr vertrauenswürdig, sperre ihm dann beim Cloud-Anbieter den Zugriff auf den gemeinsamen Ordner. Danach in jedem Fall den [Notfallschlüssel noch einmal verwenden](notfallschluessel.md#nach-dem-entfernen-eines-vorstandsgerats). Sonst kann das entfernte Gerät den Datenaustausch für den ganzen Verein anhalten. Hatte das Gerät die Rolle Vorstand nur früher, gilt die Reihenfolge unter [Wurde die Rolle früher schon verkleinert?](#wurde-die-rolle-fruher-schon-verkleinert)

!!! danger "Verlust oder Diebstahl: Datenpanne melden"
    Geht ein Gerät mit Mitgliederdaten verloren, kann das eine Datenpanne sein, die innerhalb von **72 Stunden** der Datenschutzaufsichtsbehörde gemeldet werden muss (Art. 33 DSGVO). Festplattenverschlüsselung senkt das Risiko erheblich.

Dein eigenes Gerät kannst du nicht entfernen. Es muss immer mindestens ein Gerät mit der Rolle Vorstand geben.

### Etwas im Ordner verhindert das Entfernen

Beim Entfernen legt die App neue Schlüssel in den gemeinsamen Ordner, die das entfernte Gerät nicht bekommt. Geht das nicht, bricht sie ab und meldet, dass die Geräteliste **nicht geändert** wurde.

!!! danger "Das Gerät ist dann nicht entfernt"
    Es kann neue Daten weiter lesen, bis das Entfernen klappt. Wer in den Ordner schreiben darf, kann das absichtlich verursachen, auch die Person, deren Gerät ihr entfernen wollt.

Haltet diese Reihenfolge ein:

1. **Zuerst unbefugten Personen den Zugriff auf den Ordner entziehen**, beim Cloud-Anbieter oder im Netzwerk. Bei einem verlorenen oder gestohlenen Gerät heißt das: das Passwort des Cloud-Kontos ändern und das Gerät dort abmelden. Sonst kann das Hindernis gleich wiederkommen.
2. **Den Abgleich fertig laufen lassen und nachfragen.** Wartet, bis das Sync-Programm fertig ist, und fragt die anderen Vorstandsmitglieder, ob sie gerade etwas an der Geräteliste geändert haben. Dann können im Ordner schon Schlüssel liegen, von denen dein Computer noch nichts weiß. Versucht es danach noch einmal und macht nur weiter, wenn die Meldung wieder erscheint.
3. **Dann das Hindernis beseitigen.** Die Meldung nennt den Eintrag, zum Beispiel `keys/members.core/3`. Der Pfad beginnt im Ordner eures Vereins („Open ClubManager – …“) am Speicherort. Was zu tun ist, hängt von der Meldung ab:
    - **Der Eintrag ist „im Weg“:** Löscht genau diesen Eintrag, nichts anderes. Die übrigen Dateien unter `keys` braucht der Verein, um seine Daten zu lesen. Ist der Eintrag eine Verknüpfung, löscht nur sie und nicht ihr Ziel.
    - **Die „Berechtigung“ für den Eintrag fehlt:** Löscht ihn **nicht**, denn darin können Schlüssel liegen, die ihr braucht. Gebt eurem Computer dort wieder Lese- und Schreibrechte, auch für alles, was darin liegt. Gehört der Eintrag nicht zum Verein, überspringt ihn die App danach von selbst.
    - **Steht im Namen des Eintrags „�“ oder am Ende „…“:** Der Name enthält ungewöhnliche Zeichen oder ist zu lang und wird deshalb nicht genau angezeigt. Löscht nichts, was nur so ähnlich heißt.
4. **Warten, bis das Sync-Programm fertig ist**, und das Gerät noch einmal entfernen. Nennt die Meldung einen anderen Eintrag, wiederholt Schritt 3.

**Auf einem Netzlaufwerk mit Rechten für einzelne Personen** kann jemand einen Ordner anlegen, den die anderen nicht öffnen dürfen. Dann muss ihn die Person freigeben, die das Netzlaufwerk verwaltet.

**Meldet die App stattdessen eine Schlüsseldatei, die nicht von diesem Gerät stammt**, und hilft ein neuer Versuch nicht, löscht nichts unter `keys`: Dort liegen Dateien, die Schlüssel des Vereins sein können. Geht nach Schritt 1 und 2 vor. Klappt es dann immer noch nicht, soll es ein anderes Vorstandsmitglied versuchen: Dessen Computer kennt vielleicht schon eine neuere Geräteliste.

Dieselbe Meldung kann erscheinen, wenn du eine Rolle änderst, ein Gerät aufnimmst oder den Notfallschlüssel verwendest. Auch dann hilft diese Reihenfolge.

### Dieser Computer kennt nicht alle Änderungen

Entfernst du ein Gerät, gilt für alle im Verein nur noch, was **dein** Computer bis dahin von ihm kennt. Alles andere verschwindet, auch bei denen, die es schon haben. Kennt dein Computer in einem Bereich nicht alle Änderungen des Geräts, warnt der Dialog **Gerät entfernen** und nennt die Bereiche. Das kommt vor allem vor:

- direkt nach dem [Notfallschlüssel](notfallschluessel.md#verwenden) oder nach dem Beitritt, solange der erste Abgleich nicht fertig ist,
- nachdem du eine [Sicherung eingespielt](../migration/updates-datensicherung.md#zu-einer-sicherung-zuruckgehen) oder eine [andere Datenbankdatei gewählt](../funktionen/einstellungen.md#datenbankpfad) hast, bis zum nächsten vollständigen Abgleich,
- nachdem dein Gerät eine Rolle bekommen hat, die mehr sehen darf,
- wenn im Ordner noch Dateien fehlen oder erst halb angekommen sind,
- wenn dein Gerät einen Bereich gar nicht sehen darf, den das andere bearbeitet.

![Der Dialog „Gerät entfernen“ mit der Warnung vor unbekannten Änderungen](../assets/screenshots/collaboration-remove-unknown.png){ .screenshot }

So bleiben die Änderungen erhalten:

1. **Ist das Gerät verloren oder gestohlen, oder vertraut ihr der Person nicht mehr: Entzieht dem Gerät zuerst den Zugriff auf den gemeinsamen Ordner.** Ändert das Passwort des Cloud-Kontos und meldet das Gerät dort ab. Bei einem Netzlaufwerk ändert ihr die Zugangsdaten. Dann könnt ihr in Ruhe abgleichen.
2. **Hat die Person das Gerät noch und vertraut ihr ihr:** Lasst es noch einmal synchronisieren und wartet, bis das Sync-Programm auf beiden Computern fertig ist.
3. **Vollständig abgleichen.** Warte, bis das Sync-Programm des Ordners auf deinem Computer fertig ist, und klicke im Dialog auf **Jetzt synchronisieren**. Verschwindet die Warnung, kannst du das Gerät entfernen.
4. **Bleibt die Warnung**, entfernt das Gerät von einem anderen Vorstandsgerät aus, das diese Bereiche sehen darf und vollständig abgeglichen ist. Steht im Dialog, dass dieser Computer einen Bereich nicht sehen darf oder dass er dort Dateien mehrmals nicht prüfen konnte oder sie sich widersprechen, geht nur dieser Weg. Abgleichen hilft dann nicht.
5. **Bleibt die Warnung auch dort**, kann das Gerät selbst die Ursache sein: Mit einer veränderten App lässt sie sich absichtlich auslösen. Wartet dann nicht länger und entfernt es trotzdem.

**Muss es schnell gehen**, zum Beispiel weil der Abgleich nicht klappt, könnt ihr das Gerät trotzdem entfernen. **Trotzdem entfernen** geht erst, wenn du den möglichen Verlust ausdrücklich bestätigst. Kommt inzwischen ein Bereich dazu, fragt der Dialog noch einmal.

Habt ihr dem Gerät eben erst [seine frühere Rolle zurückgegeben](#wurde-die-rolle-fruher-schon-verkleinert), geht ebenfalls nach den Schritten oben vor. Änderungen, die es vorher für diese Rolle vorbereitet hat, werden beim Abgleichen nicht gültig. **Ausnahme:** Eine ältere App-Version hat die Rolle vergeben, und ihr hattet vorher vollständig abgeglichen. Dann synchronisiert nicht noch einmal, sondern bestätigt den möglichen Verlust und entfernt das Gerät sofort. Prüft danach in jedem Fall die Bereiche aus Schritt 6 [des Ablaufs dort](#wurde-die-rolle-fruher-schon-verkleinert).

Vorstandsgeräte mit einer älteren App-Version entfernen weiter **ohne Warnung**. Aktualisiert sie zuerst.

## Warnung: Ein Gerät kann vielleicht zu viel lesen

Bricht das Ändern einer Rolle oder das Aufnehmen eines Geräts mittendrin ab, können die Schlüssel für das Gerät schon im gemeinsamen Ordner liegen. Dann kann es vielleicht neue Daten lesen, die seine Rolle nicht sehen darf. Schon die Fehlermeldung der abgebrochenen Änderung nennt das Gerät und die Bereiche. Danach zeigen der Sync-Status und die Seite **Zusammenarbeit** die Warnung, bis das Problem behoben ist. Der Abgleich ist davon nicht betroffen.

Die Warnung erscheint nur auf Vorstandsgeräten. Gerät und Bereiche sehen dort nur Konten mit der Rolle **Administrator**. Andere Konten lesen, dass sich ein Administrator darum kümmern muss.

**Achtet auf die Kennung vor dem Namen.** Personen- und Gerätenamen gibt jedes Gerät beim Beitritt selbst an, deshalb kann ein Gerät wie ein anderes heißen. Die Kennung lässt sich nicht fälschen.

1. **Bleibt an dem Computer, der die Warnung zeigt.** Andere Vorstandsgeräte wissen vielleicht nichts davon.
2. **Macht dort die nächste Änderung:** Wiederholt die abgebrochene Änderung, ändert eine andere Rolle, nehmt ein Gerät auf oder entfernt eines. Steht nichts an, [verwendet den Notfallschlüssel](notfallschluessel.md#verwenden) auf diesem Computer noch einmal. Danach passen die Schlüssel wieder zu den Rollen, und die Warnung verschwindet.
3. **Kennt ihr das Gerät nicht**, gehört es vielleicht zu einer abgebrochenen Aufnahme. Oder jemand hat eine Datei mit einem erfundenen Namen in den Ordner gelegt: Prüft, wer dort schreiben darf.
4. **Bleibt die Warnung**, verhindert etwas im Ordner die neuen Schlüssel. Entzieht unbefugten Personen den Zugriff auf den Ordner, beseitigt das Hindernis [wie beim Entfernen](#etwas-im-ordner-verhindert-das-entfernen) und wiederholt Schritt 2 auf demselben Computer.

Was bis zu den neuen Schlüsseln geschrieben wurde, bleibt für das Gerät lesbar.

**Bricht der Notfallschlüssel ab**, kann die Fehlermeldung auch das Gerät nennen, auf dem du ihn verwendest. Verwende ihn dort noch einmal, dann wird es ein Vorstandsgerät. War es noch keines, zeigt es nach der Fehlermeldung keine Warnung mehr. Soll es doch keinen Zugriff bekommen, entfernt auf einem Vorstandsgerät ein anderes Gerät, das die Bereiche sehen darf, und nehmt es neu auf, wie im nächsten Absatz.

**Gibt es den Computer nicht mehr**, der die Warnung gezeigt hat, entfernt auf einem anderen Vorstandsgerät ein Gerät, das die Bereiche sehen darf, und nehmt es neu auf. Das beginnt immer neue Schlüssel. Lest vorher [Gerät entfernen](#gerat-entfernen).

**Meldet die App, dass sie im Ordner nicht prüfen konnte**, ob ein Gerät zu viele Schlüssel hat, war der Ordner bei der letzten Änderung für einige Bereiche nicht lesbar. Sorgt dafür, dass er erreichbar und das Sync-Programm fertig ist, und macht dann wie in Schritt 2 noch eine Änderung. Nach einem Neustart der App erscheint dieser Hinweis nicht mehr, auch wenn noch nichts geprüft wurde.
