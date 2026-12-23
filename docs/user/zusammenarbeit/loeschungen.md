---
routes:
  - /collaboration/purges
---

# Endgültige Löschungen

Wird ein ausgetretenes Mitglied **endgültig gelöscht**, verschwinden seine Daten auf allen Geräten des Vereins – auch die Bankdaten, Kontaktdaten und Ausleihen. Das lässt sich nicht rückgängig machen, auch nicht mit einer Datensicherung. Damit niemand unbemerkt Daten eines aktiven Mitglieds löschen kann, führt jedes Gerät eine Liste aller endgültigen Löschungen, die es übernommen hat.

Du findest sie unter **Zusammenarbeit → Endgültige Löschungen**, oder über den Sync-Status in der Kopfzeile (**Ansehen** neben „Endgültige Löschungen“).

![Endgültige Löschungen](../assets/screenshots/collaboration-purges.png){ .screenshot }

## Was die Liste zeigt

| Spalte | Bedeutung |
|---|---|
| **Zeitpunkt** | Wann die Löschung vorgenommen wurde. **unbekannt** heißt: Das andere Gerät hat kein brauchbares Datum angegeben. |
| **Was** | Welche Daten gelöscht wurden, z. B. *Mitglied (Stammdaten)*, *Bankdaten*, *Kontaktdaten* oder *Ausleihe*. |
| **Mitglied** | Das Mitglied, zu dem die Daten gehörten. Weil die Daten gelöscht sind, steht hier meist **gelöscht**. **unbekannt** heißt: Dieses Gerät kannte das Mitglied nicht. |
| **Von Gerät** | Das Gerät (Person und Gerätename), das die Löschung geschickt hat. Bei einer Momentaufnahme steht darunter, welches Gerät die Löschung laut Momentaufnahme vorgenommen hat – das kann dein Gerät nicht selbst prüfen. |
| **Quelle** | **Änderung**: Die Löschung kam als normale Änderung eines anderen Geräts. **Momentaufnahme**: Dein Gerät hat einen Gesamtstand übernommen (beim Beitritt oder beim Neuaufbau), in dem die Löschung schon enthalten war. |

Die gelöschten Werte selbst zeigt die Liste nie – sie sind auf deinem Gerät nicht mehr vorhanden.

## Wann gewarnt wird

Auf Geräten mit der Rolle **Vorstand** (Verwaltungsrecht) sind manche Einträge rot als **Sicherheitswarnung** markiert, und der Sync-Status zeigt „Bitte ansehen“. Gewarnt wird, wenn

- das Mitglied auf deinem Gerät **nicht ausgetreten** (kein Austrittsdatum am oder vor dem Löschtag) und nicht gelöscht war – endgültig löschen darf man nur ausgetretene Mitglieder,
- dein Gerät den Eintrag oder das Mitglied **nicht kannte**,
- dein Gerät eine Löschung aus einer Momentaufnahme **nicht selbst erhalten** hat. Der Text sagt dann, ob die Löschung **neuer oder älter** ist als der letzte geprüfte Stand deines Geräts. Das ist bewusst neutral formuliert: Eine ältere Löschung kann auch von einem Gerät stammen, das länger offline war, und eine neuere ist nicht automatisch in Ordnung.

Eine Warnung ändert nichts an den Daten: Die Löschung ist bereits übernommen. Sie soll dich nur auf eine Löschung hinweisen, die du prüfen solltest. Zwei Vorstandsgeräte können unterschiedlich warnen, wenn sie Änderungen in anderer Reihenfolge erhalten haben (z. B. das Austrittsdatum erst nach der Löschung).

## Was du bei einer Warnung tun solltest

1. **Mit der Person sprechen**, der das genannte Gerät gehört: Hat sie das Mitglied bewusst endgültig gelöscht? War das Mitglied wirklich ausgetreten?
2. **Ist alles erklärbar** (z. B. das Austrittsdatum wurde auf einem anderen Gerät eingetragen und kam später an), musst du nichts weiter tun.
3. **Kann die Person die Löschung nicht erklären** oder kennt sie sie gar nicht, ist das Gerät womöglich verloren oder missbraucht. Entferne es unter [Personen & Geräte](personen-geraete.md) (**Gerät entfernen**). Danach werden seine Änderungen von allen ignoriert.
4. Gelöschte Daten kommen nicht zurück. Trage sie bei Bedarf aus euren Unterlagen neu ein (z. B. vom Aufnahmeantrag oder SEPA-Mandat).
