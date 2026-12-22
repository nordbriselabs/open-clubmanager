---
routes:
  - /collaboration/recover
---

# Notfallschlüssel

Der Notfallschlüssel wird beim [Einrichten des Vereins](einrichten.md) einmalig erzeugt. Mit ihm kommt ihr wieder an eure Vereinsdaten und die Verwaltung, wenn **kein Gerät mit der Rolle Vorstand** mehr verfügbar ist – zum Beispiel, weil der einzige Vorstandslaptop gestohlen wurde.

Ihr braucht ihn außerdem in zwei Fällen, in denen noch Vorstandsgeräte da sind:

- [nachdem ihr ein Vorstandsgerät entfernt habt](#nach-dem-entfernen-eines-vorstandsgerats), dem ihr nicht mehr vertraut, und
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

Dieses Gerät ist danach ein **Vorstandsgerät**. Entferne als Nächstes unter [Personen & Geräte](personen-geraete.md#gerat-entfernen) alle Geräte, die verloren gegangen sind. War ein Vorstandsgerät dabei, geht es mit dem nächsten Abschnitt weiter.

Der Notfallschlüssel bleibt gültig – bewahre ihn wieder sicher auf.

## Nach dem Entfernen eines Vorstandsgeräts

Ging ein **Vorstandsgerät** verloren, wurde es gestohlen oder vertraut ihr seinem Besitzer nicht mehr, haltet diese Reihenfolge ein:

1. **Gerät entfernen** unter [Personen & Geräte](personen-geraete.md#gerat-entfernen).
2. **Der Person den Zugriff auf den gemeinsamen Ordner entziehen**, bei eurem Cloud-Anbieter oder im Netzwerk. Das geht nicht über Open ClubManager. Bei einem gestohlenen Gerät heißt das: das Passwort des Cloud-Kontos ändern und das Gerät dort abmelden.
3. **Den Notfallschlüssel noch einmal verwenden**, unter **Zusammenarbeit → Notfall** auf demselben Gerät, auf dem du das Vorstandsgerät entfernt hast.

Der Grund: Ein entferntes Vorstandsgerät kann noch eine zweite Geräteliste schreiben, in der es nicht entfernt ist. Dann steht der Datenaustausch für den ganzen Verein. Nach Schritt 3 hat eine solche Liste keine Wirkung mehr. Schritt 2 muss vorher passieren: Wer noch in den Ordner kommt, kann die Datei aus Schritt 3 löschen, bevor alle Geräte sie gesehen haben. Diese Geräte können dann wieder anhalten.

Für Geräte mit einer anderen Rolle ist der Notfallschlüssel nicht nötig, sie können die Geräteliste nicht ändern.

## Mehrere Gerätelisten: Der Datenaustausch steht

Meldet Open ClubManager **„Sicherheitswarnung: Der Datenaustausch steht, weil es mehrere Gerätelisten gibt“**, haben zwei Vorstandsgeräte unabhängig voneinander geändert, wer Zugriff hat. Das kann ein Versehen sein. Es kann auch ein entferntes Vorstandsgerät sein, das seine Entfernung rückgängig machen will. Die App entscheidet das nicht selbst.

Bis zur Entscheidung könnt ihr alle weiterarbeiten. Änderungen bleiben auf jedem Gerät erhalten und werden danach ausgetauscht. Neue Geräte aufnehmen, Rollen ändern und Geräte entfernen geht so lange nicht.

!!! danger "Ohne Notfallschlüssel gibt es keinen Ausweg"
    Nur mit dem Notfallschlüssel lässt sich entscheiden, welche Liste gilt. Auch die Entwickler von Open ClubManager können das nicht für euch tun.

![Zwei Gerätelisten zur Auswahl](../assets/screenshots/collaboration-fork.png){ .screenshot }

So geht ihr vor:

1. **Sprecht euch ab**, am besten am Telefon: Wer hat zuletzt ein Gerät entfernt, aufgenommen oder eine Rolle geändert? Nur eine Person verwendet den Notfallschlüssel.
2. Öffne auf einem Vorstandsgerät die Warnung und klicke auf **Mit Notfallschlüssel entscheiden**.
3. **Vergleiche die Listen.** Bei jeder steht, wer sie geändert hat, welche Geräte Zugriff haben und welche entfernt sind. Geräte, bei denen sich die Listen unterscheiden, sind hervorgehoben.
4. **Wähle die richtige Liste**, gib den Notfallschlüssel und dein Passwort ein und klicke auf **Gewählte Liste verwenden**.
5. Prüfe danach unter [Personen & Geräte](personen-geraete.md), ob alles stimmt. Änderungen aus der anderen Liste, die ihr behalten wollt, macht ihr dort noch einmal.

### Die richtige Liste erkennen

- Richtig ist die Liste, in der alle verlorenen, gestohlenen und ausgeschiedenen Geräte **entfernt** sind. Steht der Verein, weil ein entferntes Gerät eine zweite Liste geschrieben hat, wähle die Liste, in der dieses Gerät **entfernt** ist.
- **„Dieses Gerät folgt dieser Liste“** ist keine Empfehlung. Hat dieses Gerät von einer Entfernung noch nichts erfahren, folgt es der falschen Liste.
- Verlasst euch nicht auf die **Uhrzeit**. Sie stammt von der Uhr des anderen Geräts und ist nicht geprüft.
- Namen von Personen und Geräten können doppelt vorkommen. Vergleicht dann die **Kennung** dahinter.
- Warnt die App, dass es **mehr Listen gibt, als zu sehen sind**, kann die richtige fehlen. Wählt nur, wenn ihr die richtige sicher erkennt.
- Ist **dieses Gerät** in der richtigen Liste entfernt, verwendet den Notfallschlüssel auf einem Gerät, das darin noch Zugriff hat.

Haben sich die Listen inzwischen geändert, lädt Open ClubManager sie neu, und du wählst noch einmal. Sagt die Warnung, dass der Notfallschlüssel **schon für mehrere Listen verwendet** wurde, haben ihn zwei Personen für verschiedene Listen benutzt. Verwendet ihn dann einmal für die richtige.

### „Dieses Gerät hat zu einer anderen Geräteliste gewechselt“

Diesen Hinweis zeigt ein Gerät, das bis zur Entscheidung einer anderen Liste gefolgt war. Welche Geräte Zugriff haben, kann sich für dieses Gerät geändert haben. Vergleiche die Liste unter [Personen & Geräte](personen-geraete.md) mit dem, was ihr vereinbart habt. Hat niemand von euch den Notfallschlüssel verwendet, kennt ihn jemand anderes: Klärt das sofort.

!!! warning "Vor Kurzem ein Gerät entfernt?"
    Braucht ihr den Notfallschlüssel, obwohl noch Geräte des Vereins da sind, benutzt ihn auf dem Gerät, auf dem ihr zuletzt jemanden **entfernt** habt, oder auf einem, das davon schon weiß. Schau dort vorher unter **Personen & Geräte** nach, ob die Liste stimmt und das entfernte Gerät nicht mehr als aktiv gilt.

    Der Grund: Zeigt die App nicht mehrere Listen zur Auswahl, bestätigt der Notfallschlüssel die Liste, die das Gerät gerade kennt. War das entfernte Gerät ein Vorstandsgerät, kann sein Besitzer die Entfernung vor anderen Geräten verbergen. Er kann auch absichtlich dafür sorgen, dass ihr den Notfallschlüssel braucht. Benutzt ihr ihn dann auf einem Gerät, das nichts von der Entfernung weiß, kann er die neuen Daten wieder lesen.

## Häufige Fehler

| Meldung | Bedeutung |
|---|---|
| „Der Notfallschlüssel ist unvollständig oder enthält einen Tippfehler“ | Text prüfen, besonders die Zeile `check` |
| „Dieser Notfallschlüssel gehört zu einem anderen Verein“ | falscher Schlüssel oder falscher Ordner |
| „Dieses Gerät ist in der Geräteliste entfernt“ | den Notfallschlüssel auf einem Gerät verwenden, das noch Zugriff hat |
| „Im Speicherort liegt eine Schlüsseldatei, die nicht von diesem Gerät stammt“ | noch einmal versuchen; kommt die Meldung wieder, prüfen, wer auf den Ordner zugreifen kann |
