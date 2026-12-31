---
routes:
  - /assemblies
---

# Mitgliederversammlung

Bereite die Mitgliederversammlung vor, leite sie und halte ihre Ergebnisse fest: Termin, Ladungsfrist, Tagesordnung, Einladung, Stimmliste, Beschlussfähigkeit, Beschlüsse und Protokoll an einem Ort.

![Mitgliederversammlung mit Ladungsfrist und Tagesordnung](../assets/screenshots/assemblies.png){ .screenshot }

## Ablauf im Überblick

1. **Vorbereiten:** [Versammlung anlegen](#versammlung-anlegen), [Ladungsfrist](#ladungsfrist), [Stimmrecht](#stimmrecht-und-stimmliste) und [Beschlussfähigkeit](#anwesenheit-und-beschlussfahigkeit) nach eurer Satzung eintragen, die [Tagesordnung](#tagesordnung) aufstellen.
2. **Einladen:** die [Einladung als PDF](#einladung-als-pdf) erstellen und vor Ablauf der Ladungsfrist verschicken.
3. **Durchführen:** die [Stimmliste](#stimmrecht-und-stimmliste) ausdrucken und unterschreiben lassen, die [Anwesenheit erfassen](#anwesenheit-und-beschlussfahigkeit) und die Beschlussfähigkeit ablesen, zu jedem Tagesordnungspunkt die [Beschlüsse und Stimmen](#beschlusse-und-abstimmungsergebnisse) festhalten und [Wahlen als Vereinsamt übernehmen](#wahlen-als-vereinsamt-ubernehmen).
4. **Protokollieren:** das [Protokoll als PDF](#protokoll-als-pdf) erstellen, ausdrucken und von Versammlungsleitung und Protokollführung unterschreiben lassen.

## Versammlung anlegen

Eine Mitgliederversammlung ist ein [Termin](termine.md) der Kategorie **Mitgliederversammlung**:

1. Öffne **Termine** und klicke auf **Termin anlegen**.
2. Wähle als Kategorie **Mitgliederversammlung**, trage Titel (z. B. „Jahreshauptversammlung“), Beginn, Ende und Ort ein.
3. Speichern.

Eine Mitgliederversammlung wird nie wiederholt; die Wiederholung ist dafür gesperrt. Für jede Versammlung legst du einen eigenen Termin an.

Die Versammlung erscheint im Kalender wie jeder andere Termin. Im Termin führt **Tagesordnung** direkt zur Seite **Mitgliederversammlung**. Dort kannst du oben zwischen mehreren Versammlungen wechseln; angezeigt wird zuerst die nächste anstehende.

## Ladungsfrist

Die **Ladungsfrist** gibt an, wie viele Tage vor der Versammlung die Einladung bei den Mitgliedern sein muss. Neue Versammlungen haben 14 Tage. Trage den Wert aus eurer Satzung ein (0 bis 365 Tage); er wird gespeichert, sobald du das Feld verlässt.

Unter Titel und Datum steht, bis wann die Einladung spätestens raus muss: der Versammlungstag minus die Ladungsfrist. Gezählt werden Kalendertage in der Zeitzone des Termins; eine Umstellung auf Sommer- oder Winterzeit ändert daran nichts.

Bleiben bis zum Versammlungstag weniger Tage als die Ladungsfrist, warnt die App: oben auf der Seite **Mitgliederversammlung** und auf der **Übersicht**. Ein Klick auf die Warnung in der Übersicht öffnet die Versammlung. Ist die Versammlung vorbei, verschwindet die Warnung.

!!! note "Satzung beachten"
    Open ClubManager prüft die Frist nach dem eingetragenen Wert, nicht nach eurer Satzung. Ob z. B. der Tag des Versands oder der Zugang bei den Mitgliedern zählt, regelt eure Satzung; plane im Zweifel ein paar Tage Puffer ein.

## Tagesordnung

- **Punkt hinzufügen** hängt einen Tagesordnungspunkt mit Titel und optionaler Erläuterung ans Ende an.
- Mit den Pfeilen **Nach oben** und **Nach unten** änderst du die Reihenfolge. Die Punkte werden automatisch durchnummeriert (TOP 1, TOP 2, …).
- Über den Stift bearbeitest du einen Punkt, über den Papierkorb löschst du ihn. Beim Bearbeiten ändern sich nur die Felder, die du geändert hast.

Hat jemand auf einem anderen Gerät die Tagesordnung gerade geändert, lädt die Seite sie neu, statt eine veraltete Reihenfolge zu speichern. Prüfe dann die Reihenfolge und verschiebe noch einmal.

## Beschlüsse und Abstimmungsergebnisse

Zu jedem Tagesordnungspunkt hältst du während oder nach der Versammlung fest, was beschlossen wurde:

1. Klicke beim Tagesordnungspunkt auf **Beschluss erfassen**.
2. Trage den Wortlaut des Beschlusses ein (z. B. „Der Vorstand wird entlastet.“) und die ausgezählten Stimmen: **Ja**, **Nein** und **Enthaltungen**.
3. Prüfe das **Ergebnis** und speichere.

Die App schlägt das Ergebnis nach **einfacher Mehrheit** vor: angenommen, wenn es mehr Ja- als Nein-Stimmen gibt. Enthaltungen zählen nicht mit; bei Stimmengleichheit ist der Antrag abgelehnt. Verlangt eure Satzung eine andere Mehrheit (z. B. zwei Drittel für eine Satzungsänderung), stellst du das Ergebnis von Hand um. Gespeichert wird immer das Ergebnis, das du bestätigt hast.

Zu einem Tagesordnungspunkt kannst du mehrere Beschlüsse erfassen. Über den Stift änderst du einen Beschluss, über den Papierkorb löschst du ihn. Beim Bearbeiten ändern sich nur die Felder, die du geändert hast; Stimmen und Ergebnis werden immer zusammen gespeichert. Wird ein Tagesordnungspunkt gelöscht, verschwinden auch seine Beschlüsse.

Stimmenzahlen sind ganze Zahlen ab 0. Ist die Anwesenheit der Versammlung erfasst (siehe [Anwesenheit und Beschlussfähigkeit](#anwesenheit-und-beschlussfahigkeit)), warnt die App, wenn mehr Stimmen erfasst sind als **stimmberechtigte Mitglieder anwesend** waren. Gezählt wird wie bei der Beschlussfähigkeit: Anwesende ohne Stimmrecht und Anwesende ohne Geburtstag zählen nicht mit. Der Beschluss wird trotzdem gespeichert; prüfe dann die Auszählung. Ohne erfasste Anwesenheit gibt es diese Prüfung nicht.

Erfasst werden nur die ausgezählten Ergebnisse, keine einzelnen Stimmen. Geheime oder elektronische Abstimmungen bietet Open ClubManager nicht an.

## Wahlen als Vereinsamt übernehmen

Wählt die Versammlung jemanden in ein Amt (z. B. Kassenwart), kannst du das Ergebnis beim Mitglied eintragen lassen:

1. Erfasse den Beschluss wie oben und hake **Dieser Beschluss ist eine Wahl** an.
2. Wähle das **Amt** (eine Rolle der [Vereinsstruktur](vereinsstruktur.md)) und das **gewählte Mitglied** und speichere. Damit ist die Wahl nur festgehalten; am Mitglied ändert sich noch nichts.
3. Ist die Wahl **angenommen**, steht beim Beschluss **Als Amt übernehmen**. Ein Klick öffnet eine Rückfrage: Sie zeigt, wer das Amt bisher hat. Hake **Bisherige Inhaber aus dem Amt entfernen** nur an, wenn sie das Amt abgeben; sonst behalten sie es.
4. Mit **Übernehmen** wird das Amt beim Mitglied eingetragen. Der Beschluss zeigt dann **Im Amt eingetragen**.

Ohne deine Bestätigung wird nichts eingetragen. Abgelehnte Wahlen lassen sich nicht übernehmen. Wurde das Amt oder das Mitglied inzwischen gelöscht, zeigt der Beschluss das an, und die Wahl kann nicht übernommen werden.

!!! note "Nur das Vereinsamt"
    Übernommen wird nur das Amt in der Mitgliederverwaltung. Benutzerkonten, App-Rollen (z. B. Kassierer) und die Rechte in der [Zusammenarbeit](../zusammenarbeit/index.md) ändern sich dadurch nicht. Soll die neue Kassenwartin auch in der App arbeiten, richtet ein Administrator das wie gewohnt ein.

## Einladung als PDF

**Einladung als PDF** erstellt die Einladung direkt auf deinem Rechner: mit Vereinsname, Titel, Datum, Uhrzeit (nicht bei ganztägigen Versammlungen), Ort und der durchnummerierten Tagesordnung samt Erläuterungen. Der Vereinsname steht oben auf jeder Seite. Ist noch keine Tagesordnung angelegt, steht dort „Die Tagesordnung folgt.“ Die Einladung entsteht in der Sprache der App (Deutsch, Englisch oder Französisch).

Für die Einladung braucht die App den **Vereinsnamen** der [Druckvorlage](druckvorlage.md). Fehlt er, meldet sie das; ein Administrator trägt ihn unter **Einstellungen › Ausdrucke › Druckvorlage** ein. Die Druckvorlage gilt nur für die Datenbank auf dem jeweiligen Gerät.

Open ClubManager verschickt die Einladung nicht. Drucke sie aus oder hänge das PDF in deinem eigenen Mailprogramm an.

Die Einladung dürfen alle Rollen erstellen, die die Versammlung sehen dürfen.

## Stimmrecht und Stimmliste

Das **Mindestalter Stimmrecht** gibt an, wie alt ein Mitglied am Versammlungstag mindestens sein muss, um abzustimmen. Neue Versammlungen haben 16 Jahre. Trage den Wert aus eurer Satzung ein (0 bis 100 Jahre); er wird gespeichert, sobald du das Feld verlässt.

Stimmberechtigt ist, wer am Versammlungstag

- Mitglied ist: Eintrittsdatum leer oder am Versammlungstag oder davor, Austrittsdatum leer oder am Versammlungstag oder danach (der Austrittstag ist der letzte Tag der Mitgliedschaft), und
- das Mindestalter hat: Wer am Versammlungstag 16 wird, darf bei einem Mindestalter von 16 schon abstimmen. Wer am 29. Februar geboren ist, wird in Jahren ohne 29. Februar am 1. März ein Jahr älter.

Der Versammlungstag ist das Datum des Termins in seiner Zeitzone. Unter **Stimmliste** siehst du, wie viele Mitglieder stimmberechtigt sind und wie viele das Mindestalter noch nicht haben.

**Mitglieder ohne Geburtstag** (oder mit einem Geburtstag nach dem Versammlungstag) lässt Open ClubManager nicht stillschweigend weg: Sie werden gesondert angezeigt und stehen auf der Stimmliste in einem eigenen Abschnitt „Ohne Geburtstag – Stimmrecht prüfen“. Trage den Geburtstag beim Mitglied nach oder prüfe das Alter vor Ort.

Mit **PDF**, **CSV** und **Als Excel** lädst du die Stimmliste herunter. Sie enthält Mitgliedsnummer, Name und eine Spalte zum Unterschreiben, aber keine Geburtstage, Kontakt- oder Bankdaten. In der CSV-Datei werden Zellen, die eine Tabellenkalkulation als Formel ausführen würde, mit einem Apostroph entschärft. In der Excel-Datei (`.xlsx`) sind Mitgliedsnummern Zahlen und Namen Text; ein Apostroph ist dort nicht nötig.

!!! note "Satzung beachten"
    Open ClubManager prüft nur Mitgliedschaft und Alter. Weitere Regeln eurer Satzung (z. B. kein Stimmrecht für Fördermitglieder oder bei Beitragsrückstand) musst du selbst auf der Liste berücksichtigen.

## Anwesenheit und Beschlussfähigkeit

Unter **Anwesenheit und Beschlussfähigkeit** siehst du während der Versammlung auf einen Blick:

- **Anwesend stimmberechtigt**: wie viele stimmberechtigte Mitglieder als anwesend erfasst sind,
- **Stimmberechtigt gesamt**: wie viele Mitglieder laut Stimmliste stimmberechtigt sind,
- **Beschlussfähig**: ja oder nein.

Die Anzeige aktualisiert sich bei jeder Eingabe.

**Wann die Versammlung beschlussfähig ist**, legst du unter **Beschlussfähig ab** fest. Trage den Wert aus eurer Satzung ein:

| Einstellung | Beschlussfähig, wenn … |
|---|---|
| **Kein Quorum** (Voreinstellung) | immer, unabhängig davon, wie viele da sind |
| **Prozent der Stimmberechtigten** (1 bis 100) | mindestens so viel Prozent der Stimmberechtigten anwesend sind. Open ClubManager rundet auf ganze Personen **auf**: 50 % von 9 Stimmberechtigten sind 4,5, also braucht es 5. |
| **Anzahl Stimmberechtigter** (1 bis 100 000) | mindestens so viele Stimmberechtigte anwesend sind |

Die Einstellung wird gespeichert, sobald du das Feld verlässt.

**Anwesenheit erfassen:** Mit **Anwesenheit erfassen** öffnest du die Anwesenheitsliste des Versammlungstags direkt auf der Seite. Tippe bei jedem Mitglied auf „anwesend“, „entschuldigt“ oder „unentschuldigt“; mit „Alle anwesend“ markierst du alle noch offenen Mitglieder auf einmal. Es ist dieselbe Anwesenheit wie unter [Anwesenheit](anwesenheit.md); du kannst sie also auch dort erfassen. Kann die Beschlussfähigkeit nicht geladen werden, zeigt die Seite einen Hinweis mit **Erneut laden**; die Anwesenheit kannst du trotzdem erfassen.

Mitgezählt werden nur **anwesende Mitglieder mit Stimmrecht**. Nicht mitgezählt werden:

- Anwesende unter dem Mindestalter und Personen, die am Versammlungstag keine Mitglieder sind,
- Anwesende **ohne Geburtstag**: Open ClubManager weist gesondert auf sie hin. Prüfe ihr Stimmrecht vor Ort und trage den Geburtstag nach; danach zählen sie mit.

Wer „entschuldigt“ oder „unentschuldigt“ ist, zählt nicht als anwesend.

!!! note "Nur eine Rechenhilfe"
    Open ClubManager rechnet nur mit den eingetragenen Werten und prüft sie nicht gegen eure Satzung. Ob die Versammlung wirklich beschlussfähig ist, stellt die Versammlungsleitung fest.

## Protokoll als PDF

**Protokoll als PDF** erstellt das Protokoll der Versammlung direkt auf deinem Rechner. Es enthält:

- Vereinsname (oben auf jeder Seite), Titel, Datum, Uhrzeit (nicht bei ganztägigen Versammlungen) und Ort,
- die Zahl der stimmberechtigten Mitglieder, der Anwesenden und der anwesenden Stimmberechtigten, gezählt wie unter [Anwesenheit und Beschlussfähigkeit](#anwesenheit-und-beschlussfahigkeit); Anwesende ohne Geburtstag werden eigens genannt,
- die Beschlussfähigkeit: die nötige Zahl anwesender Stimmberechtigter und ob die Versammlung beschlussfähig ist,
- zu jedem Tagesordnungspunkt, in der Reihenfolge der Tagesordnung, den Wortlaut jedes Beschlusses mit Ja-, Nein-Stimmen und Enthaltungen und dem Ergebnis; ohne Beschluss steht dort „Kein Beschluss.“,
- Unterschriftszeilen für **Versammlungsleitung** und **Protokollführung**.

Namen von Mitgliedern stehen nicht im Protokoll, nur Zahlen. Ist keine Anwesenheit erfasst, steht dort „Keine Anwesenheit erfasst.“ Das Protokoll entsteht in der Sprache der App (Deutsch, Englisch oder Französisch).

Wie die Einladung braucht das Protokoll den **Vereinsnamen** der [Druckvorlage](druckvorlage.md); fehlt er, meldet die App das.

Das Protokoll wird nicht gespeichert, sondern bei jedem Klick aus den aktuellen Daten neu erstellt. Änderst du danach einen Beschluss oder die Anwesenheit, erstelle es neu. Bewahre das unterschriebene Protokoll so auf, wie es eure Satzung verlangt.

Das Protokoll dürfen alle Rollen erstellen, die die Versammlung sehen dürfen.

## Wer darf was?

| Rolle | Versammlung, Tagesordnung, Beschlüsse, Mindestalter und Quorum | Einladung, Stimmliste und Protokoll | Anwesenheit der Versammlung |
|---|---|---|---|
| **Administrator**, **Schriftführer** | anlegen, ändern, löschen | ansehen, herunterladen | erfassen |
| **Kassenwart** | ansehen | ansehen, herunterladen | erfassen |
| **Nur lesen** | ansehen | ansehen, herunterladen | ansehen |
| **Trainer** | ansehen | ansehen, herunterladen | nur die Beschlussfähigkeit sehen |

Wahlen als Vereinsamt übernehmen dürfen wie Beschlüsse nur **Administrator** und **Schriftführer**.

Bei [Zusammenarbeit](../zusammenarbeit/index.md) braucht das Gerät außerdem Schreibrecht auf die Mitgliederdaten; sonst ist die Seite nur lesbar. Versammlungen, Tagesordnung, Beschlüsse, Mindestalter, Quorum und Anwesenheit werden wie Termine verschlüsselt zwischen den Geräten abgeglichen. Ein Gerät mit einer älteren Version von Open ClubManager sieht sie erst nach seinem Update (siehe [Versionshinweise](../migration/versionshinweise.md)).

Wird der Termin gelöscht, verschwinden auch Ladungsfrist, Tagesordnung und Beschlüsse. Änderst du die Kategorie in eine andere, bleibt die Tagesordnung erhalten und erscheint wieder, wenn du die Kategorie zurückstellst.
