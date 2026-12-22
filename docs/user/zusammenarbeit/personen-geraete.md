# Personen & Geräte

Unter **Zusammenarbeit** findest du die Reiter **Übersicht**, **Personen & Geräte**, **Einladungen**, **Rollen** und **Notfall**. Einladen, Rollen ändern und Geräte entfernen darf nur der **Vorstand**.

## Person einladen

1. **Wer und welche Rolle:** Name der Person und ihre Rolle (Vorstand, Kassierer, Schriftführer, Übungsleiter, Gerätewart). Open ClubManager zeigt, was die Rolle darf.
2. **Zugang zum Ordner:** Gib der Person bei eurem Cloud-Anbieter Schreibzugriff auf den gemeinsamen Ordner. Das geht nicht über Open ClubManager – du bekommst aber eine Schritt-für-Schritt-Anleitung für Nextcloud, OneDrive, Dropbox oder Google Drive.
3. **Einladungscode:** Gib der Person den 26-stelligen Code **nur persönlich oder lies ihn am Telefon vor**. Schicke ihn nicht per E-Mail, Messenger oder SMS: Wer den Code unterwegs verändern kann, könnte sonst den Beitritt angreifen. Open ClubManager bietet deshalb keinen E-Mail-Text an.

Der Code ist **7 Tage** gültig und funktioniert **einmal**. Die Person braucht die **aktuelle Version** von Open ClubManager. Offene Einladungen siehst du im Reiter **Einladungen** und kannst sie dort **zurückziehen**.

!!! tip "Zuerst alle Vorstandsgeräte aktualisieren"
    Aktualisiert Open ClubManager zuerst auf allen Geräten mit der Rolle Vorstand, bevor ihr neue Personen einladet. Ein Vorstandsgerät mit einer älteren Version erstellt Einladungen mit dem alten, schwächeren Sicherheitscode.

Einladungen, die mit einer älteren App-Version oder vor der Wiederherstellung einer Sicherung erstellt wurden, zeigt der Reiter **Einladungen** als **veraltet**. Sie funktionieren nicht mehr; erstelle bei Bedarf eine neue.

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

### Rolle mit weniger Rechten

Dürfte das Gerät mit der neuen Rolle in einem Bereich nichts mehr bearbeiten, ändert Open ClubManager die Rolle nicht. Beispiel: Ein Kassierer wird Übungsleiter. Der Grund: Mit einer veränderten App könnte das Gerät seine alten Rechte sonst weiter nutzen. Erst wenn es entfernt ist, gelten seine späteren Änderungen nicht mehr. Der Dialog führt dich durch die Schritte unten.

**Durfte das Gerät früher schon einmal mehr bearbeiten als jetzt?** Dann folge nicht dem Dialog, sondern dem Abschnitt [Wurde die Rolle früher schon verkleinert?](#wurde-die-rolle-fruher-schon-verkleinert) Sonst gehen frühere Änderungen verloren, auch wenn ihr der Person vertraut.

1. **Noch einmal abgleichen**, solange ihr der Person vertraut. Was beim Entfernen noch nicht auf deinem Gerät angekommen ist, geht verloren. Vertraut ihr der Person nicht mehr, entfernt das Gerät sofort.
    1. Die Person wartet, bis auf ihrem Gerät **„Alles synchronisiert“** steht. Das heißt nur, dass ihre Änderungen im Ordner auf ihrem Computer liegen.
    2. Wartet, bis das Sync-Programm des Ordners (z. B. Nextcloud oder OneDrive) auf **beiden** Computern fertig ist.
    3. Klicke auf deinem Gerät auf **Jetzt synchronisieren**.
    4. Frag die Person, was sie zuletzt geändert hat, und schau nach, ob du es auf deinem Gerät siehst. Erst dann geht es weiter.
2. **Das Gerät entfernen.** War es ein Vorstandsgerät und ihr vertraut der Person nicht mehr, beachte den Hinweis unter [Gerät entfernen](#gerat-entfernen).
3. **Die Person mit der neuen Rolle [neu einladen](#person-einladen).**

Auf demselben Computer kann die Person mit der alten Datenbankdatei nicht noch einmal beitreten. Sie trägt vorher unter [Einstellungen → Datenbankpfad](../funktionen/einstellungen.md#datenbankpfad) eine **neue Datei** mit vollständigem Pfad ein, zum Beispiel `C:\Users\Max\Documents\verein-neu.db`, und speichert. Die Datei gehört nicht in den gemeinsamen Ordner. Danach tritt sie [wie ein neues Gerät](beitreten.md) bei. Weitere Benutzerkonten legt sie dort neu an. Die alte Datei enthält noch alle bisherigen Daten: Sie sollte gelöscht werden, sobald der Beitritt geklappt hat.

Was die Person bereits gesehen hat, lässt sich nicht zurückholen.

### Wurde die Rolle früher schon verkleinert?

Frühere Versionen haben eine Rolle auch dann geändert, wenn das Gerät dadurch weniger bearbeiten durfte. Mit einer veränderten App kann ein solches Gerät die alten Rechte weiter nutzen.

- **Ihr vertraut der Person, und das Gerät behält seine jetzige Rolle:** Ihr müsst nichts tun.
- **Das Gerät soll entfernt werden oder noch weniger Rechte bekommen:** Haltet die Reihenfolge unten ein. Das gilt auch, wenn ihr der Person vertraut oder das Gerät nur ersetzt wird.

!!! danger "Nicht einfach entfernen"
    Entfernst du das Gerät mit der kleineren Rolle, verschwinden bei allen auch die Änderungen, die es **früher** zu Recht in den entzogenen Bereichen gemacht hat. Das passiert auch, wenn alles abgeglichen ist.

1. **Abgleichen**, falls ihr der Person vertraut: wie in Schritt 1 unter [Rolle mit weniger Rechten](#rolle-mit-weniger-rechten). Sonst weiter mit Schritt 2.
2. **Der Person den Zugriff auf den gemeinsamen Ordner entziehen**, beim Cloud-Anbieter oder auf dem Netzlaufwerk. Prüft, dass sie auf keinem ihrer Geräte mehr an den Ordner kommt. Erst dann geht es weiter. Klicke danach auf deinem Gerät noch einmal auf **Jetzt synchronisieren**.
3. **Dem Gerät die frühere Rolle zurückgeben**, unter **Rolle ändern**. Mit ihr muss es alles bearbeiten dürfen, was es jemals durfte und was es jetzt darf.

    **Sonderfall:** Lehnt die App das ab, hatte das Gerät mehrere frühere Rollen oder seid ihr unsicher, gebt ihm stattdessen kurz die Rolle **Vorstand**. Folgt nicht dem Dialog, der zum Entfernen führt. Beispiel: Aus einem Kassierer wurde ein Schriftführer. Keine der beiden Rollen deckt die andere ab.

4. **Das Gerät sofort danach entfernen.**
5. **[Den Notfallschlüssel noch einmal verwenden](notfallschluessel.md#nach-dem-entfernen-eines-vorstandsgerats)**, wenn das Gerät jemals die Rolle Vorstand hatte, auch nur kurz in Schritt 3.
6. **Die früher entzogenen Bereiche prüfen**, vor allem Bankdaten und Buchungen. Was das Gerät dort nach der Verkleinerung mit einer veränderten App geändert hat, bleibt gültig, wenn es vor dem Entfernen bei dir angekommen ist. Die App kann es nicht von erlaubten Änderungen unterscheiden.
7. **Soll die Person weiter mitarbeiten**, gebt ihr wieder Zugriff auf den Ordner und [ladet sie mit der passenden Rolle neu ein](#person-einladen). Für ihren Computer gilt dasselbe wie unter [Rolle mit weniger Rechten](#rolle-mit-weniger-rechten).

Vertraut ihr der Person nicht, muss der Zugriff auf den Ordner **dauerhaft** entzogen bleiben: Die Schlüssel aus Schritt 3 liegen weiter dort. Wer den Ordner wieder erreicht und die alte Datenbankdatei noch hat, könnte damit alles bis zum Entfernen lesen, was die zurückgegebene Rolle sehen darf. Bei der Rolle Vorstand ist das alles.

## Gerät entfernen

Wenn ein Gerät verloren geht, gestohlen wird oder jemand aus dem Amt ausscheidet: **Personen & Geräte → Gerät entfernen** und den Grund wählen.

**Vorher prüfen:** Durfte das Gerät früher mit einer anderen Rolle mehr bearbeiten als jetzt? Dann lies zuerst [Wurde die Rolle früher schon verkleinert?](#wurde-die-rolle-fruher-schon-verkleinert) Das gilt für jedes Gerät, auch bei Verlust oder Diebstahl. Entfernen lässt sich nicht rückgängig machen. Ist das Gerät noch da und vertraut ihr der Person, [gleicht vorher noch einmal ab](#rolle-mit-weniger-rechten).

Danach gilt:

- Das Gerät erhält **keine neuen Daten** mehr.
- Änderungen, die es ab jetzt macht, werden von allen **ignoriert**.
- Was **bereits** auf dem Gerät gespeichert ist, kann nicht gelöscht werden.

!!! warning "War es ein Vorstandsgerät? Danach den Notfallschlüssel verwenden"
    Ist ein **Vorstandsgerät** verloren gegangen, gestohlen oder nicht mehr vertrauenswürdig: zuerst hier das Gerät entfernen, dann der Person beim Cloud-Anbieter den Zugriff auf den gemeinsamen Ordner entziehen, danach den [Notfallschlüssel noch einmal verwenden](notfallschluessel.md#nach-dem-entfernen-eines-vorstandsgerats). Sonst kann das entfernte Gerät den Datenaustausch für den ganzen Verein anhalten. Hatte das Gerät die Rolle Vorstand nur früher, gilt die Reihenfolge unter [Wurde die Rolle früher schon verkleinert?](#wurde-die-rolle-fruher-schon-verkleinert)

!!! danger "Verlust oder Diebstahl: Datenpanne melden"
    Geht ein Gerät mit Mitgliederdaten verloren, kann das eine Datenpanne sein, die innerhalb von **72 Stunden** der Datenschutzaufsichtsbehörde gemeldet werden muss (Art. 33 DSGVO). Festplattenverschlüsselung senkt das Risiko erheblich.

Dein eigenes Gerät kannst du nicht entfernen. Es muss immer mindestens ein Gerät mit der Rolle Vorstand geben.
