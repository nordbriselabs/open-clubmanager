---
routes:
  - /tasks
---

# Aufgaben

Wer kümmert sich um was? Aufgaben für den Vorstand und für Rollen im Verein.

![Aufgaben](../assets/screenshots/tasks.png){ .screenshot }

## Aufgabe anlegen

Klicke auf **Aufgabe anlegen** und gib an:

- **Titel** und **Beschreibung**
- **Fällig** – das Fälligkeitsdatum. Ein unvollständiges oder ungültiges Datum wird markiert, und die Aufgabe wird nicht gespeichert.
- **Zuständig** – niemand, ein **Mitglied** oder eine **Rolle** (z. B. „Kassenwart“). Bei einer Rolle sind alle zuständig, die diese Rolle haben.
- **Wiederholung** – einmalig, wöchentlich, monatlich oder jährlich. Wiederkehrende Aufgaben brauchen ein Fälligkeitsdatum. Wird eine wiederkehrende Aufgabe erledigt, entsteht automatisch die nächste.
- **Verknüpftes Mitglied** (optional) – z. B. „Ehrennadel für Anna besorgen“
- **Verknüpfter Termin** (optional) – der [Termin](termine.md), den die Aufgabe vorbereitet, z. B. „Zelt für das Sommerfest bestellen“. Zur Auswahl stehen die Termine vom letzten Monat bis ein Jahr im Voraus; bei einer Serie wird die ganze Serie verknüpft.
- **Verknüpfter Inventargegenstand** (optional) – der Gegenstand aus dem [Inventar](inventar.md), um den es geht, z. B. „Bootsanhänger zum TÜV bringen“ oder „Neue Rettungswesten bestellen“.

## Aufgaben zu einem Termin

Die Spalte **Termin** zeigt, zu welchem Termin eine Aufgabe gehört. Klickst du im [Kalender](termine.md) auf einen Termin, siehst du unter **Aufgaben zur Vorbereitung** alle verknüpften Aufgaben mit Fälligkeit und Status – so ist die Vorbereitung an einer Stelle sichtbar.

Wird der Termin gelöscht, bleibt die Aufgabe erhalten. Die Verknüpfung wird dann nur noch als **Termin entfernt** angezeigt, ohne Titel und Datum des gelöschten Termins. Um sie zu lösen, öffne die Aufgabe mit **Aufgabe bearbeiten**, leere das Feld **Verknüpfter Termin** und speichere.

## Aufgaben zu einem Inventargegenstand

Die Spalte **Gegenstand** zeigt, um welchen Inventargegenstand es in einer Aufgabe geht. Im [Inventar](inventar.md#aufgaben-zu-einem-gegenstand) siehst du unter **Prüfung & Wartung** alle Aufgaben, die mit dem Gegenstand verknüpft sind, und kannst dort direkt eine neue anlegen.

Um die Verknüpfung zu lösen, öffne die Aufgabe mit **Aufgabe bearbeiten**, leere das Feld **Verknüpfter Inventargegenstand** und speichere.

Wird der Gegenstand gelöscht, bleibt die Aufgabe erhalten. Die Verknüpfung wird dann nur noch als **Gegenstand entfernt** angezeigt, ohne den Namen. Dasselbe siehst du auf einem Gerät, dessen Rolle das Inventar nicht sehen darf: Es zeigt nur, dass ein Gegenstand verknüpft ist, nicht welcher.

!!! note "Wer darf verknüpfen?"
    Aufgaben gehören zu den Mitgliederdaten. Anlegen, bearbeiten und mit einem Gegenstand verknüpfen darf nur, wer Mitgliederdaten bearbeiten darf, mit den Standardrollen also **Vorstand** und **Schriftführer**. Der **Gerätewart** sieht die Aufgaben zu einem Gegenstand, kann aber keine anlegen.

## Status und Filter

Eine Aufgabe ist **Offen**, **In Arbeit** oder **Erledigt**. Überfällige Aufgaben sind markiert. Beim Bearbeiten einer Aufgabe ändern sich nur die Felder, die du geändert hast, beim Umstellen des Status in der Liste nur der Status.

Mit den Filtern oben zeigst du **Alle**, nur **Meine**, nur **Überfällig** oder nur **Erledigt**. Deine offenen Aufgaben siehst du auch auf der [Übersicht](dashboard.md).

!!! example "Beispiele für wiederkehrende Aufgaben"
    - Jährlich: Beitragseinzug vorbereiten, Jahreshauptversammlung einladen, Zuschussantrag beim Landessportbund
    - Monatlich: Kontoauszug importieren
    - Wöchentlich: Hallenschlüssel zurückgeben
