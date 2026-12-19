# Versionshinweise

Normalerweise ist ein Update [ohne Handarbeit](updates.md) möglich: Die Datenbank wird beim Start automatisch angepasst.

Erfordert eine Version **ausnahmsweise** einen manuellen Schritt – z. B. weil sich ein Exportformat ändert, eine Einstellung neu gesetzt werden muss oder bei der Zusammenarbeit alle Geräte gleichzeitig aktualisiert werden müssen –, steht hier eine Anleitung.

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

### Vor dem Update

1. Datensicherung erstellen (Einstellungen → Jetzt sichern).
2. Im Ordner der Datenbank nach Dateien suchen, deren Name `.pre-restore-`, `.restore-old-`, `.restore-failed-` oder `.pre-uuid-` enthält. Willst du eine davon behalten, verschiebe sie samt gleichnamiger `-wal`-, `-shm`- und `-journal`-Dateien in einen anderen Ordner. Dort löscht Open ClubManager nichts.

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
