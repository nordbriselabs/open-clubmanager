---
routes:
  - /inventory
---

# Inventar

Behalte den Überblick über das Material des Vereins: was ihr habt, wo es ist, wer es ausgeliehen hat und wann es geprüft werden muss.

![Inventarverwaltung](../assets/screenshots/inventory.png){ .screenshot }

## Gegenstände

Mit **Gegenstand hinzufügen** erfasst du Name, Beschreibung, Seriennummer, Kategorie, Menge, Standort, Kaufdatum und Kaufpreis.

Über das Suchfeld und den **Kategorie-Filter** findest du Gegenstände schnell wieder. **Nur fällige** zeigt nur Gegenstände, deren Prüfung bald fällig oder überfällig ist.

## Ausleihen

1. Klicke auf **Ausleihe erfassen**.
2. Wähle Gegenstand und Mitglied, das Ausleihdatum und optional ein Rückgabedatum.
3. Bei Rückgabe: **Als zurückgegeben markieren**.

Oben siehst du alle **aktuell ausgeliehenen Gegenstände**. Nur Gegenstände im Zustand **Einsatzbereit** können ausgeliehen werden.

## Prüfung & Wartung

Für Material, das regelmäßig geprüft werden muss (Rettungswesten, Kletterseile, Erste-Hilfe-Kasten, Sportgeräte), öffnest du beim Gegenstand **Prüfung & Wartung**:

- **Zustand:** Einsatzbereit, Beschädigt, In Reparatur oder Ausgemustert
- **Intervall (Monate):** wie oft geprüft werden muss
- **Nächste Prüfung:** wird nach jeder erfassten Prüfung automatisch um das Intervall verschoben

Beim Speichern ändern sich nur die Felder, die du geändert hast. Ist ein Datum oder eine Zahl unvollständig oder ungültig, wird das Feld markiert und nichts gespeichert. Um einen Wert zu löschen, leere das Feld ganz.

Mit **Prüfung / Wartung erfassen** dokumentierst du Datum, wer geprüft hat, Kosten, Notiz und den Zustand danach. Die Kosten kannst du mit einem Häkchen direkt als **Ausgabe im Kassenbuch** buchen.

In der Liste zeigt eine Markierung den Prüfstatus: **Im Plan**, **Bald fällig** oder **Überfällig**. Fällige Prüfungen erscheinen auch auf der [Übersicht](dashboard.md).

Die **Wartungshistorie** zeigt alle bisherigen Prüfungen – nützlich als Nachweis, z. B. gegenüber Versicherungen. Die Kosten sieht jeder, der das Inventar sehen darf. Den Zusatz **im Kassenbuch gebucht** sehen nur **Administrator** und **Kassenwart**, und nur auf einem Gerät, das die Finanzen sehen darf. Siehe [Benutzer & Rollen](../erste-schritte/rollen.md).

Eine **Inventarliste** mit Zustand, Ausleihen und Gesamtwert als PDF, CSV oder Excel-Datei, z. B. für die Versicherung, erstellst du unter [Berichte](berichte.md#inventarliste).

## Aufgaben zu einem Gegenstand

Was an einem Gegenstand noch zu tun ist, z. B. eine Reparatur, eine Prüfung beim TÜV oder eine Neuanschaffung, hältst du als [Aufgabe](aufgaben.md#aufgaben-zu-einem-inventargegenstand) fest. Unter **Prüfung & Wartung** stehen bei **Aufgaben zu diesem Gegenstand** alle verknüpften Aufgaben mit Status und Fälligkeit, auch erledigte.

![Aufgaben zu einem Gegenstand](../assets/screenshots/inventory-tasks.png){ .screenshot }

Mit **Aufgabe anlegen** öffnest du den Aufgabendialog, in dem der Gegenstand schon ausgewählt ist. Über das Stift-Symbol bearbeitest du eine verknüpfte Aufgabe.

Aufgaben gehören zu den Mitgliederdaten: Anlegen und bearbeiten darf nur, wer Mitgliederdaten bearbeiten darf. Mit den Standardrollen sieht der **Gerätewart** die Aufgaben, die Schaltfläche **Aufgabe anlegen** ist für ihn aber ausgegraut, mit einem Hinweis darunter.
