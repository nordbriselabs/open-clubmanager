# Versionshinweise

Normalerweise ist ein Update [ohne Handarbeit](updates.md) möglich: Die Datenbank wird beim Start automatisch angepasst.

Erfordert eine Version **ausnahmsweise** einen manuellen Schritt – z. B. weil sich ein Exportformat ändert, eine Einstellung neu gesetzt werden muss oder bei der Zusammenarbeit alle Geräte gleichzeitig aktualisiert werden müssen –, steht hier eine Anleitung.

## Nächste Version – Sicherungen vor einem Beitritt bekommen eine Frist

**Betrifft:** nur Geräte, auf denen beim Beitritt zu einem Verein oder mit dem Notfallschlüssel vorhandene Daten ersetzt wurden oder ein angefangener Verein zurückgenommen wurde
**Aufwand:** ca. 5 Minuten

### Was ändert sich?

Bevor ein Verein die Daten auf deinem Gerät ersetzt, legt Open ClubManager eine Sicherung im Ordner der Datenbank an (`<Name>-vor-beitritt-<Datum>-<Uhrzeit>.db`), vor dem Zurücknehmen eines angefangenen Vereins eine mit `-vor-neuanlegen-` im Namen. Sie ist **nicht verschlüsselt** und blieb bisher für immer liegen. Ab dieser Version wird sie nach 30 Tagen gelöscht (siehe [Einstellungen](../funktionen/einstellungen.md#automatisch-angelegte-kopien)).

**Vorhandene Sicherungen löscht der erste Start nach dem Update nicht**, auch wenn sie alt sind. Er benennt sie um: Sie bekommen das aktuelle Datum, und erst ab dann laufen die 30 Tage. Liegen zwei Datenbanken nebeneinander, deren Namen sich nur in der Endung unterscheiden, bleiben sie [ohne Frist](../funktionen/einstellungen.md#automatisch-angelegte-kopien) liegen. Unter Linux und macOS kann sie danach außerdem nur noch dein Benutzerkonto lesen.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).
2. Enthält eine dieser Sicherungen Daten, die du noch brauchst, verschiebe sie in einen anderen Ordner, am besten auf ein verschlüsseltes Laufwerk. Dort löscht Open ClubManager nichts. Das geht auch noch in den 30 Tagen nach dem Update.

### Nach dem Update

1. Nichts zu tun. Brauchst du die Sicherungen nicht mehr, lösche sie selbst.

### Zusammenarbeit

Die Geräte müssen nicht gleichzeitig aktualisiert werden. Ist auf einem Gerät eine Wiederherstellung mit dem Notfallschlüssel unterbrochen oder die Synchronisierung gesperrt, löscht Open ClubManager dort keine dieser Sicherungen, bis das behoben ist.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren. Die ältere Version löscht diese Sicherungen nicht. Bereits gelöschte kommen nicht zurück.

## Nächste Version – Bankdaten nur für Administrator und Kassenwart

**Betrifft:** Vereine, in denen Konten mit der Rolle „Schriftführer“, „Trainer“ oder „Nur lesen“ das Programm nutzen
**Aufwand:** ca. 5 Minuten

### Was ändert sich?

Bisher zeigte die Mitgliederverwaltung die Bankdaten der Mitglieder jedem Konto, wenn das Gerät sie sehen durfte. Ohne Zusammenarbeit war das immer so. Ab dieser Version sehen und ändern sie nur noch **Administrator** und **Kassenwart**. Speichert ein anderes Konto ein Mitglied, bleiben die Bankdaten unverändert. Auch die [gemeinsame Bankverbindung](../funktionen/haushalte.md#gemeinsame-bankverbindung) eines Haushalts schalten nur noch diese beiden Rollen ein. Die [Datenauskunft](../funktionen/mitglieder.md#datenauskunft-dsgvo) enthält auch Bankdaten. Sie erstellt nur noch ein **Administrator**, nicht mehr der Schriftführer.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).

### Nach dem Update

1. Pflegt bei euch der Schriftführer die Bankdaten, übergib das an den Kassenwart. Oder ein Administrator gibt dem Konto in der [Benutzerverwaltung](../funktionen/benutzer.md) die passende [Rolle](../erste-schritte/rollen.md).
2. Prüft, ob Personen ohne diese Rollen noch exportierte Mitgliederlisten mit Bankdaten haben, und löscht sie. Das Update ändert bereits exportierte Dateien nicht.

### Zusammenarbeit

Die Geräte müssen nicht gleichzeitig aktualisiert werden. Auf einem Gerät mit der alten Version sehen alle Konten die Bankdaten aber weiterhin, sofern das Gerät es darf. Aktualisiert deshalb diese Geräte bald.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren. Danach sehen wieder alle Konten die Bankdaten.

## Nächste Version – Fragezeichen im Datenbankpfad

**Betrifft:** nur Linux und macOS, und nur, wenn im eingestellten Datenbankpfad ein Ordner- oder Dateiname ein Fragezeichen enthält
**Aufwand:** ca. 5 Minuten

### Was ändert sich?

Frühere Versionen haben den Pfad am ersten Fragezeichen abgeschnitten. Für `/home/max/Verein?/club.db` lag die Datenbank deshalb in der Datei `/home/max/Verein`, und nach einem Neustart war meist keine Datenbank geöffnet. Ab dieser Version verwendet Open ClubManager genau den eingestellten Pfad. Liegt am abgeschnittenen Namen noch eine Datenbank, öffnet es keine und legt keine neue an, damit deine Daten nicht verloren scheinen. Es verschiebt oder löscht nichts von selbst.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern). Ist nach einem Neustart keine Datenbank geöffnet, stelle vorher den bisherigen Datenbankpfad **unverändert** noch einmal ein und klicke auf **Speichern**. Prüfe vor der Sicherung, ob deine Daten zu sehen sind.

### Nach dem Update

1. Es ist keine Datenbank geöffnet. Versuchst du in den Einstellungen, den Pfad zu speichern, erscheint nur „Fehler beim Speichern der Einstellungen!“. Richte nichts neu ein und stelle keinen anderen Pfad ein. Deine Datenbank ist die Datei, deren Pfad **vor dem ersten Fragezeichen** endet: bei `/home/max/Verein?/club.db` also `/home/max/Verein`, bei `/home/max/Verein/club?.db` die Datei `/home/max/Verein/club`. Eine Dateiendung hat sie meist nicht. Gibt es dort keine Datei, ist dieser Abschnitt nicht die Ursache; verschiebe dann nichts.
2. Schließe Open ClubManager.
3. Liegt am eingestellten Pfad schon eine Datei, verschiebe sie samt gleichnamiger `-wal`-, `-shm`- und `-journal`-Dateien in einen anderen Ordner. Lösche sie erst, wenn alles stimmt.
4. Verschiebe die gefundene Datei an den eingestellten Pfad, im Beispiel `/home/max/Verein` nach `/home/max/Verein?/club.db`. Gibt es daneben Dateien mit demselben Namen und der Endung `-wal`, `-shm` oder `-journal`, verschiebe sie mit: `/home/max/Verein-wal` nach `/home/max/Verein?/club.db-wal`. In der `-wal`-Datei können deine letzten Änderungen stehen.
5. Starte Open ClubManager und prüfe, ob alle Daten da sind.

### Zusammenarbeit

Die Geräte müssen nicht gleichzeitig aktualisiert werden.

### Zurück zur alten Version

Schließe Open ClubManager und verschiebe die Datenbank an einen Pfad ohne Fragezeichen, samt gleichnamiger `-wal`-, `-shm`- und `-journal`-Dateien und dem Unterordner `keys`. Installiere dann die ältere Version, stelle diesen Pfad ein und spiele die Datensicherung von vor dem Update ein. Änderungen seit dem Update gehen dabei verloren.

## Nächste Version – Datenbankpfad ist ein symbolischer Link

**Betrifft:** nur, wenn der eingestellte Datenbankpfad ein symbolischer Link ist oder war, etwa auf ein verschlüsseltes Laufwerk
**Aufwand:** ca. 10 Minuten

### Was ändert sich?

Beim Einspielen einer Sicherung haben frühere Versionen den Link durch die eingespielte Datenbank ersetzt. Die bisherige Datenbank blieb dort liegen, wohin der Link zeigte: **unverschlüsselt** und ohne Frist. Ab dieser Version bleibt der Link erhalten, und die Datenbank an seinem Ziel wird ersetzt (siehe [Einstellungen](../funktionen/einstellungen.md#automatisch-angelegte-kopien)). Alte Dateien am früheren Ziel löscht Open ClubManager nicht von selbst, weil es nicht wissen kann, wem sie gehören.

**Windows:** Bisher lagen die letzten Änderungen dort oft in einer Datei mit der Endung `-wal` neben dem Link. Beim ersten Start übernimmt die neue Version sie in die Datenbank. Links als Datenbankpfad sind unter Windows **nicht an einem echten System getestet**, auch nicht mit Laufwerken, die in einem Ordner eingehängt sind, oder mit Netzlaufwerken. Sichere deshalb vor dem Update und prüfe danach deine letzten Eingaben.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern). Merke dir, was du zuletzt eingegeben hast.

### Nach dem Update

1. Prüfe, ob deine letzten Eingaben da sind. Fehlt etwas oder öffnet sich die Datenbank nicht, gib nichts Neues ein und stelle keinen anderen Datenbankpfad ein. Lösche nichts, vor allem keine Datei mit der Endung `-wal`. Geh dann so vor:
    1. Schließe Open ClubManager. Kopiere den Ordner mit dem Link und den Ordner mit der Datenbank auf ein verschlüsseltes Laufwerk. Die Kopien enthalten Mitglieder- und Bankdaten und sind selbst **nicht verschlüsselt**.
    2. Geh erst danach zurück zur alten Version, wie es weiter unten im Abschnitt „Zurück zur alten Version“ steht. In der neuen Version kannst du womöglich auch keine Sicherung einspielen: Passt eine `-wal`-Datei neben dem Link nicht zur Datenbank, lehnt sie das ab.
    3. Sind alle Daten wieder da, lösche die beiden Kopien.

Die folgenden Schritte brauchst du nur, wenn du mit einer früheren Version schon einmal eine Sicherung eingespielt hast:

1. Sieh im Ordner nach, auf den der Link früher gezeigt hat. Liegt dort noch eine alte Datenbank, enthält sie Mitglieder- und Bankdaten.
2. Prüfe in den Einstellungen, welche Datenbank Open ClubManager verwendet, und ob an diesem Pfad noch ein Link liegt. Zeigt er auf die gefundene Datei, ist sie **deine aktuelle Datenbank: Lösche sie nicht.** Dann ist nichts zu tun.
3. Liegt am eingestellten Pfad kein Link mehr, sondern die Datenbank selbst, ist die Datei am früheren Ziel ein alter Stand. Prüfe zuerst, ob in Open ClubManager alle Daten da sind. Brauchst du den alten Stand nicht mehr, lösche ihn samt gleichnamiger `-wal`-, `-shm`- und `-journal`-Dateien.
4. Deine aktuelle Datenbank liegt in diesem Fall womöglich nicht mehr auf dem verschlüsselten Laufwerk. Willst du sie wieder dort haben, schließe Open ClubManager, verschiebe die Datenbank samt gleichnamiger `-wal`-, `-shm`- und `-journal`-Dateien dorthin und lege den Link neu an. Liegt dort schon eine Datei mit demselben Namen, überschreibe sie nicht, sondern gib den verschobenen Dateien alle denselben neuen Namen vor der Endung (z. B. `verein.db` und `verein.db-wal`). Den Unterordner `keys` lässt du, wo er ist.

### Zusammenarbeit

Die Geräte müssen nicht gleichzeitig aktualisiert werden.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren. Die ältere Version ersetzt dabei den Link wieder durch die Datenbank.

**Windows:** Schließe Open ClubManager, bevor du zurückgehst. Liegt danach am Ziel des Links neben der Datenbank noch eine Datei mit der Endung `-wal`, kann sie deine letzten Änderungen enthalten. Die ältere Version sucht sie nur neben dem Link und sieht sie nicht. Verschiebe und lösche sie nicht. So kommen die Änderungen in die Datenbank:

1. Starte noch einmal die neue Version. Melde dich **nicht** an und gib nichts ein, denn schon das Anmelden schreibt wieder in die `-wal`-Datei. Warte etwa eine Minute und schließe Open ClubManager.
2. Sieh nach, wie groß die `-wal`-Datei ist. Hat sie **0 Byte** oder gibt es sie nicht mehr, stehen alle Änderungen in der Datenbank. Eine leere Datei darf liegen bleiben.
3. Ist sie größer, wiederhole Schritt 1 und 2. Bleibt sie auch nach mehreren Versuchen größer, geh nicht zurück und hebe die Datenbank und die `-wal`-Datei auf.

## Nächste Version – Rollen nur auf aktualisierten Vorstandsgeräten vergeben

**Betrifft:** nur Zusammenarbeit. Schritt 1 nach dem Update betrifft nur Vereine mit mehreren Vorstandsgeräten, Schritt 2 auch Vereine mit nur einem
**Aufwand:** ca. 5 Minuten pro Vorstandsgerät

### Was ändert sich?

Mit einer veränderten App kann ein Gerät Änderungen vorbereiten, die es noch nicht machen darf. Bekam es später eine Rolle mit mehr Rechten, wurden sie bisher gültig. Ab dieser Version beginnt mit der größeren Rolle ein neuer Schlüssel für die betroffenen Bereiche. Was vorher vorbereitet wurde, gilt dann nicht. Alle bisherigen Daten bleiben lesbar.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).

### Nach dem Update

1. **Aktualisiert zuerst alle Vorstandsgeräte.** Ändert Rollen und entfernt Geräte ab jetzt nur noch dort. Vergibt ein Vorstandsgerät mit einer älteren Version eine größere Rolle, werden vorbereitete Änderungen weiter gültig, und zwar auf allen Geräten. Das lässt sich nachträglich nicht reparieren. Auch beim Entfernen kann eine ältere Version noch einen Schlüssel von vor der größeren Rolle verwenden.
2. Größere Rollen, die ihr **vor** diesem Update vergeben habt, schützt die neue Version nicht nachträglich. Die App kann vorbereitete Änderungen nicht von erlaubten unterscheiden. Vertraut ihr einer Person nicht mehr, die eine solche Rolle bekommen hat, prüft die Bereiche, die sie damit bearbeiten darf.

### Zusammenarbeit

Die übrigen Geräte müssen nicht gleichzeitig aktualisiert werden. Geräte mit einer älteren Version kommen mit den neuen Schlüsseln zurecht und bekommen sie wie bisher nach dem Entfernen eines Geräts.

Gibt es [mehrere Gerätelisten](../zusammenarbeit/notfallschluessel.md#mehrere-geratelisten-der-datenaustausch-steht) und bekam in einer davon ein Gerät eine größere Rolle, gelten nach der Entscheidung mit dem Notfallschlüssel öfter als bisher Änderungen nicht mehr, die nach der nicht gewählten Liste verschickt wurden. Das Gerät, auf dem sie gemacht wurden, sendet sie nach der Entscheidung beim nächsten Abgleich selbst noch einmal, wenn es den Bereich in der gewählten Liste bearbeiten darf. Darf es das nicht mehr, **gibt es sie nur noch auf diesem Gerät**, bis es das Recht wieder bekommt. In seltenen Fällen kann die App sie noch nicht erneut senden, zum Beispiel wenn im Ordner eine Datei des Geräts fehlt. Geht das Gerät dann verloren, sind sie weg. Sprecht euch deshalb ab, bevor zwei Vorstandsgeräte Rollen oder Geräte ändern, und sichert ein solches Gerät.

Aktualisiert nach einer solchen Entscheidung zuerst die Vorstandsgeräte, und installiert auf neuen Geräten gleich die neue Version. Ein Gerät mit einer älteren Version bleibt bei den nicht mehr gültigen Änderungen stehen und bekommt die erneut gesendeten erst nach seinem Update.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren.

## Nächste Version – neue Schlüssel nach einer abgebrochenen Änderung, alle Geräte aktualisieren

**Betrifft:** nur Zusammenarbeit
**Aufwand:** ca. 5 Minuten pro Gerät

### Was ändert sich?

Bricht das Ändern einer Rolle oder das Aufnehmen eines Geräts mittendrin ab, können die Schlüssel für das Gerät schon im gemeinsamen Ordner liegen. Bekam es danach eine kleinere Rolle, konnte es bisher auch neue Daten weiter lesen, die es nicht sehen darf. Ab dieser Version beginnt die nächste Änderung an Rollen oder Geräten für diese Bereiche einen neuen Schlüssel. Was bis dahin geschrieben wurde, bleibt für das Gerät lesbar.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).

### Nach dem Update

1. **Aktualisiert zuerst alle Vorstandsgeräte, danach alle übrigen Geräte.** Auf Geräten mit einer älteren Version kann der Abgleich nach einem neuen Schlüssel stehen bleiben. Er läuft nach dem Update weiter, es geht nichts verloren.
2. Ist euch schon einmal eine solche Änderung abgebrochen? Ändert dann auf **demselben** Vorstandsgerät eine Rolle oder nehmt ein Gerät auf. Liegen die Schlüssel noch im Ordner, beginnt damit ein neuer. Abbrüche vor diesem Update merkt sich die App nicht. Bleibt ein Verdacht, entfernt ein Gerät, das den Bereich sehen darf, und nehmt es neu auf: Das beginnt immer neue Schlüssel.
3. Bricht ab jetzt eine solche Änderung ab, nennt die App das Gerät und die Bereiche: [Was dann zu tun ist](../zusammenarbeit/personen-geraete.md#warnung-ein-gerat-kann-vielleicht-zu-viel-lesen).

### Zusammenarbeit

Die Geräte müssen nicht gleichzeitig aktualisiert werden. Vergibt ein Vorstandsgerät mit einer älteren Version Rollen, schützt es nicht vor diesem Fall.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren.

## Nächste Version – mehrere Gerätelisten halten den Datenaustausch an

**Betrifft:** nur Zusammenarbeit, und nur Vereine, in denen zwei Vorstandsgeräte früher einmal unabhängig voneinander Geräte oder Rollen geändert haben oder die einem Gerät den Zugriff oder Rechte entzogen haben
**Aufwand:** ca. 10 Minuten, ihr braucht den Notfallschlüssel

### Was ändert sich?

Haben zwei Vorstandsgeräte unabhängig voneinander geändert, wer Zugriff hat, gibt es zwei Gerätelisten. Frühere Versionen haben sich stillschweigend für eine davon entschieden. Das konnte die falsche sein, zum Beispiel die eines entfernten Geräts. Ab dieser Version hält der Datenaustausch in diesem Fall an, bis jemand mit dem [Notfallschlüssel](../zusammenarbeit/notfallschluessel.md#mehrere-geratelisten-der-datenaustausch-steht) die richtige Liste gewählt hat.

Das gilt auch, wenn es in eurem Verein schon früher dazu gekommen ist: Dann steht der Datenaustausch nach dem Update, bis der Notfallschlüssel einmal verwendet wurde. Bis dahin arbeitet jedes Gerät mit seinen Daten weiter und behält seine Änderungen. Die Änderungen eines Geräts, das in der gewählten Liste entfernt ist oder weniger Rechte hat, übernehmen die anderen danach nicht oder nur zum Teil.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).
2. Nachsehen, wo der Notfallschlüssel liegt. Ohne ihn lässt sich ein angehaltener Datenaustausch nicht wieder starten.
3. Aktualisiert zuerst alle Vorstandsgeräte. Ändert bis dahin keine Rollen: Eine ältere Version verkleinert eine Rolle noch, ohne das Gerät zu entfernen.

### Nach dem Update

1. Zeigt die App „Der Datenaustausch steht, weil es mehrere Gerätelisten gibt“, geht nach der [Anleitung zum Notfallschlüssel](../zusammenarbeit/notfallschluessel.md#mehrere-geratelisten-der-datenaustausch-steht) vor. Sonst ist nichts zu tun.
2. Habt ihr früher ein Gerät entfernt, das jemals die Rolle Vorstand hatte: Vertraut ihr der Person nicht mehr oder ist das Gerät weg, prüft zuerst, dass es keinen Zugriff mehr auf den Ordner hat. [Verwendet dann den Notfallschlüssel noch einmal](../zusammenarbeit/notfallschluessel.md#nach-dem-entfernen-eines-vorstandsgerats).
3. Habt ihr einem Gerät früher eine Rolle mit weniger Rechten gegeben, ihm zum Beispiel die Rolle Vorstand entzogen: Mit einer veränderten App kann es seine alten Rechte weiter nutzen. Vertraut ihr der Person nicht mehr, entfernt es. Haltet dabei immer [die beschriebene Reihenfolge](../zusammenarbeit/personen-geraete.md#wurde-die-rolle-fruher-schon-verkleinert) ein, auch wenn ihr ein solches Gerät später aus einem anderen Grund entfernt. Sonst gehen Daten verloren. Prüft danach alle Bereiche, die das Gerät **früher** bearbeiten durfte: Unerlaubte Änderungen des Geräts können dort gültig geworden sein. Habt ihr ihm vor dem Entfernen mit einer älteren Version eine Rolle gegeben, prüft alle Bereiche dieser Rolle. Bei der Rolle Vorstand sind das alle, auch Mitglieder, Kontaktdaten und Inventar. Ab dieser Version ändert die App eine Rolle nicht mehr, wenn das Gerät dadurch weniger bearbeiten dürfte. Und sie warnt, bevor beim Entfernen eines solchen Geräts Änderungen verloren gehen. Vorstandsgeräte mit einer älteren Version warnen nicht.
4. Entfernt Geräte nur noch von aktualisierten Vorstandsgeräten aus. Ab dieser Version warnt die App auch, wenn dein Computer [nicht alle Änderungen des Geräts kennt](../zusammenarbeit/personen-geraete.md#dieser-computer-kennt-nicht-alle-anderungen), zum Beispiel direkt nach dem Notfallschlüssel oder nach dem Einspielen einer Sicherung. Ältere Versionen entfernen es ohne Warnung, und die unbekannten Änderungen gehen bei allen verloren. Gleicht dort vor dem Entfernen vollständig ab. Das gilt auch, wenn du auf deinem Gerät schon vor diesem Update eine Sicherung eingespielt und seitdem nicht abgeglichen hast: Dann kann die App nicht warnen.

### Zusammenarbeit

Die Geräte müssen nicht gleichzeitig aktualisiert werden, aber möglichst bald. Liegt im Ordner eine störende Schlüsseldatei, überspringen aktualisierte Geräte beim Entfernen eines Geräts eine Schlüsselnummer. Ein Vorstandsgerät mit einer älteren Version kann danach unter Umständen keine neuen Geräte mit Leserecht aufnehmen, bis es selbst aktualisiert ist. Der übrige Abgleich läuft weiter.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren. Die ältere Version hält bei mehreren Gerätelisten nicht an.

## Nächste Version – sicherer Beitritt, zuerst alle Vorstandsgeräte aktualisieren

**Betrifft:** nur Zusammenarbeit, und nur wenn gerade jemand eingeladen ist oder beitritt
**Aufwand:** ca. 5 Minuten

### Was ändert sich?

Der Sicherheitscode beim Beitritt wird jetzt aus Zufallswerten beider Geräte berechnet, damit niemand mit einem abgefangenen Einladungscode einen passenden Code erzeugen kann (siehe [Einem Verein beitreten](../zusammenarbeit/beitreten.md)). Dafür hat der Einladungscode jetzt 26 statt 24 Zeichen, und vor dem Sicherheitscode tauschen beide Geräte über den gemeinsamen Ordner je eine kleine Datei aus. Einladungen und Beitrittsanfragen der alten Version funktionieren nicht mehr. Den Einladungscode gibst du nur noch persönlich oder am Telefon weiter; Open ClubManager bietet keinen E-Mail-Text mehr an.

Geräte, die schon beigetreten sind, sind nicht betroffen: Sie synchronisieren unverändert weiter und müssen nicht neu beitreten.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).
2. Wenn möglich: offene Beitrittsanfragen vorher bestätigen oder ablehnen.

### Nach dem Update

1. **Zuerst alle Geräte mit der Rolle Vorstand aktualisieren**, dann erst neue Personen einladen.
2. Offene Einladungen der alten Version zeigt der Reiter *Zusammenarbeit → Einladungen* als **veraltet**. Erstelle bei Bedarf eine neue Einladung.
3. Wartete ein Gerät beim Update noch auf seine Aufnahme, zeigt es „Diese Beitrittsanfrage stammt von einer älteren App-Version …“. Dort **Beitritt abbrechen** und mit einer neuen Einladung eines aktualisierten Vorstandsgeräts neu beitreten.
4. Ein aktualisiertes Vorstandsgerät zeigt Anfragen alter App-Versionen mit „Diese Anfrage stammt von einer älteren App-Version“ und bietet nur das Ablehnen an. Die Person aktualisiert ihre App und tritt neu bei.

### Zusammenarbeit

Bereits beigetretene Geräte arbeiten unabhängig von der Version weiter wie bisher. Für einen Beitritt müssen das einladende Vorstandsgerät **und** das neue Gerät die neue Version haben: Ein neues Gerät nimmt keinen 24-stelligen Code eines alten Vorstandsgeräts an, und ein aktualisiertes Vorstandsgerät bestätigt keine Anfrage einer alten App. Solange noch ein Vorstandsgerät die alte Version hat, erstellt es Einladungen mit dem alten, schwächeren Sicherheitscode – deshalb zuerst alle Vorstandsgeräte aktualisieren.

Wird eine Sicherung eingespielt, gelten danach alle offenen Einladungen als veraltet, und ein Gerät, das gerade beitrat, bricht den Beitritt ab. Erstelle dann eine neue Einladung.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren. Einladungen der neuen Version funktionieren mit der alten Version nicht.

## Nächste Version – neue Felder für Mitglieder, Aufgaben und Gruppen, alle Geräte aktualisieren

**Betrifft:** nur Zusammenarbeit (mehrere Geräte)
**Aufwand:** ca. 5 Minuten pro Gerät

### Was ändert sich?

- Am Mitglied kann jetzt das Geschlecht erfasst werden (weiblich, männlich, divers oder „Keine Angabe“). Bestehende Mitglieder haben „Keine Angabe“.
- Eine Aufgabe lässt sich jetzt mit dem Termin verknüpfen, den sie vorbereitet (siehe [Aufgaben](../funktionen/aufgaben.md#aufgaben-zu-einem-termin)). Bestehende Aufgaben haben keinen verknüpften Termin.
- Für jede Gruppe lässt sich jetzt festlegen, dass mindestens eine Person mit gültiger Qualifikation dabei sein muss (siehe [Qualifikationen](../funktionen/qualifikationen.md#mindestqualifikation-je-gruppe)).
- Neue Terminart „Mitgliederversammlung“ mit Ladungsfrist und Tagesordnung (siehe [Mitgliederversammlung](../funktionen/mitgliederversammlung.md)). Ein Gerät mit der alten Version sieht solche Termine erst nach seinem Update.
- Jede Mitgliederversammlung hat jetzt ein Mindestalter für das Stimmrecht und eine Stimmliste zum Unterschreiben (siehe [Mitgliederversammlung](../funktionen/mitgliederversammlung.md#stimmrecht-und-stimmliste)). Bestehende Versammlungen haben das Mindestalter 16.
- Die Seite Mitgliederversammlung zeigt jetzt, ob die Versammlung beschlussfähig ist, und erfasst die Anwesenheit direkt dort (siehe [Mitgliederversammlung](../funktionen/mitgliederversammlung.md#anwesenheit-und-beschlussfahigkeit)). Bestehende Versammlungen haben kein Quorum eingetragen.
- Zu jedem Tagesordnungspunkt lassen sich jetzt Beschlüsse mit Ja-, Nein- und Enthaltungsstimmen erfassen (siehe [Mitgliederversammlung](../funktionen/mitgliederversammlung.md#beschlusse-und-abstimmungsergebnisse)). Ein Gerät mit der alten Version sieht sie erst nach seinem Update.
- Eine Aufgabe lässt sich jetzt mit dem Inventargegenstand verknüpfen, um den es geht, zum Beispiel eine Reparatur oder Prüfung (siehe [Aufgaben](../funktionen/aufgaben.md#aufgaben-zu-einem-inventargegenstand)). Bestehende Aufgaben haben keinen verknüpften Gegenstand. Ein Gerät, dessen Rolle das Inventar nicht sehen darf, zeigt nur, dass ein Gegenstand verknüpft ist, nicht welcher.
- Ein Beschluss lässt sich jetzt als Wahl markieren und nach ausdrücklicher Bestätigung als Vereinsamt beim Mitglied eintragen (siehe [Mitgliederversammlung](../funktionen/mitgliederversammlung.md#wahlen-als-vereinsamt-ubernehmen)). Bestehende Beschlüsse sind keine Wahlen.

Dafür hat sich das Format der Änderungsdateien geändert: Ein Gerät mit der alten Version kann Änderungen von bereits aktualisierten Geräten nicht mehr übernehmen, bis es selbst aktualisiert ist. **Damit der Abgleich für alle weiterläuft, müssen alle Geräte des Vorstands aktualisiert werden.**

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).

### Nach dem Update

1. Alle anderen Geräte des Vereins ebenfalls aktualisieren, am besten am selben Tag.

### Zusammenarbeit

Die Geräte müssen nicht gleichzeitig aktualisiert werden, und es gehen keine Änderungen verloren. Ein Gerät mit der alten Version arbeitet mit seinen Daten weiter, und seine Änderungen kommen bei den aktualisierten Geräten an. Die Änderungen der aktualisierten Geräte hält es aber zurück, bis es selbst aktualisiert ist; danach übernimmt es sie beim nächsten Abgleich automatisch.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren.

## Nächste Version – Kopien vor dem Einspielen werden aufgeräumt

**Betrifft:** alle, die schon einmal eine Sicherung eingespielt oder eine Datenbank aus einer sehr alten Version übernommen haben
**Aufwand:** ca. 5 Minuten

### Was ändert sich?

Beim Einspielen einer Sicherung legt Open ClubManager eine Kopie der bisherigen Datenbank an (`<Name>.pre-restore-<Datum>-<Uhrzeit>.db` im Ordner der Datenbank). Bisher blieben diese Kopien für immer liegen. Ab dieser Version bleibt nur die neueste Kopie erhalten, und sie wird nach 30 Tagen gelöscht (siehe [Einstellungen](../funktionen/einstellungen.md#automatisch-angelegte-kopien)). Dasselbe gilt für die Dateien eines abgebrochenen Einspielens (`.restore-old-`, `.restore-failed-`) und für die Kopie einer Datenbank aus einer sehr alten Version (`.pre-uuid-`). Schon beim **ersten Start nach dem Update** werden vorhandene Kopien gelöscht, die älter als 30 Tage sind – außer solange die Synchronisierung nach einem Einspielen gesperrt ist. Kopien vor Updates (`.pre-migration-`) bleiben liegen.

Nach einem abgebrochenen Einspielen kann neben deiner Datenbank auch eine Datei liegen, deren Name auf `.restore-old` endet, **ohne** Datum und Uhrzeit. Sie enthält die Datenbank von vor dem Einspielen. Beim ersten Start nach dem Update bekommt sie Datum und Uhrzeit dieses Starts und wird 30 Tage später gelöscht.

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).
2. Im Ordner der Datenbank nach Dateien suchen, deren Name `.pre-restore-`, `.restore-old-`, `.restore-failed-` oder `.pre-uuid-` enthält. Willst du eine davon behalten, verschiebe sie samt gleichnamiger `-wal`-, `-shm`- und `-journal`-Dateien in einen anderen Ordner. Dort löscht Open ClubManager nichts. Eine Datei mit `.restore-old` ohne Datum und Uhrzeit verschiebst du nur, wenn deine Datenbank selbst (z. B. `clubmanager.db`) daneben liegt. Fehlt sie, ist die Datei deine Datenbank, und Open ClubManager holt sie beim Start zurück.

### Nach dem Update

1. Nichts zu tun. Kopien, die du verschoben hast, bleiben erhalten.

### Zusammenarbeit

Die Geräte müssen nicht gleichzeitig aktualisiert werden. Ist die Synchronisierung nach einem Einspielen gesperrt, löscht Open ClubManager keine Kopie, bis die Sperre aufgehoben ist.

### Zurück zur alten Version

Ältere Version installieren und die Datensicherung von vor dem Update einspielen.
Änderungen seit dem Update gehen dabei verloren. Bereits gelöschte Kopien kommen dadurch nicht zurück.

Die vollständige Liste der Änderungen jeder Version findest du auf der [Release-Seite](https://github.com/nordbriselabs/open-clubmanager/releases).

<!--
Neue Einträge oben einfügen, hier und in versionshinweise.en.md (englisch). Vorlage: docs/templates/migration-guide.md
-->
