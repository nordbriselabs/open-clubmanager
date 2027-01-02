---
routes:
  - /qualifications
---

# Qualifikationen & Lizenzen

Übungsleiterlizenzen, Erste-Hilfe-Kurse, Trainerscheine und Führungszeugnisse – mit Warnung, bevor etwas abläuft. Sichtbar nur für **Administratoren** und **Schriftführer**.

![Qualifikationen](../assets/screenshots/qualifications.png){ .screenshot }

## Typen anlegen

Lege im Reiter **Typen** zuerst fest, welche Qualifikationen dein Verein erfasst, z. B.:

| Typ | Gültigkeit |
|---|---|
| Übungsleiter-C-Lizenz | 48 Monate |
| Erste-Hilfe-Kurs | 24 Monate |
| Erweitertes Führungszeugnis | 60 Monate, *nur Einsichtsdatum* |
| Bootsführerschein | leer (unbegrenzt) |

Bleibt die Gültigkeit leer, läuft die Qualifikation nicht ab. Beim Bearbeiten eines Typs ändern sich nur die Felder, die du geändert hast.

Steht bei einem Typ **ungültig**, hat ein anderes Gerät eine Gültigkeit gespeichert, mit der die App nicht rechnen kann: Trage beim Typ eine neue Zahl von 1 bis 1200 ein; bis dahin musst du beim Erfassen das Ablaufdatum selbst angeben.

## Qualifikation erfassen

Klicke auf **Qualifikation erfassen**, wähle Mitglied und Typ und gib das Ausstellungsdatum ein. Das Ablaufdatum wird aus der Gültigkeit berechnet; du kannst es überschreiben. Es darf nicht vor dem Ausstellungsdatum liegen. Wechselst du von einem Typ mit **ungültiger** Gültigkeit zu einem anderen, leert die App das Ablaufdatum.

Der **Status** zeigt: **Gültig**, **Läuft bald ab** oder **Abgelaufen**. Bald ablaufende Qualifikationen erscheinen auch auf der [Übersicht](dashboard.md).

## Mindestqualifikation je Gruppe

Im Reiter **Gruppenregeln** legst du fest, dass in einer Gruppe mindestens eine Person mit gültiger Qualifikation sein muss, z. B. „In der Gruppe *Jugend* braucht mindestens eine Person einen gültigen *Erste-Hilfe-Kurs*“. Klicke auf **Regel anlegen** und wähle Gruppe und Qualifikation. Die Gruppen legst du unter [Vereinsstruktur](vereinsstruktur.md) an.

Es zählen nur aktuelle Mitglieder der Gruppe (ohne Austritt). Der Status der Regel zeigt:

| Status | Bedeutung |
|---|---|
| **Erfüllt** | Mindestens eine Person der Gruppe hat die Qualifikation, und sie ist nicht abgelaufen. Eine Qualifikation, die bald abläuft, zählt noch. |
| **Nur abgelaufen** | Personen der Gruppe haben die Qualifikation, aber bei allen ist sie abgelaufen. |
| **Fehlt** | Niemand in der Gruppe hat die Qualifikation. |

Ist eine Regel nicht erfüllt, warnt die App oben auf dieser Seite und auf der [Übersicht](dashboard.md). Löschst du eine Gruppe oder einen Qualifikationstyp, werden ihre Regeln mit gelöscht.

## Führungszeugnisse (§ 72a SGB VIII)

Vereine in der Kinder- und Jugendarbeit müssen erweiterte Führungszeugnisse einsehen, dürfen aber den Inhalt nicht speichern. Aktiviere beim Typ deshalb **Nur Einsichtsdatum speichern**. Dann wird bei neuen Einträgen nur festgehalten, **dass** und **wann** das Führungszeugnis eingesehen wurde. Eine Notiz kannst du bei diesem Typ nicht mehr eingeben.

### Wenn es schon Notizen gibt

Gibt es zu dem Typ schon Notizen, fragt die App beim Speichern nach. Sie zeigt alle betroffenen Notizen mit Mitglied und Datum, auch die zu abgelösten Qualifikationen und ausgetretenen Mitgliedern, die in der **Übersicht** nicht stehen. Du hast die Wahl:

- **Notizen behalten**: Nur der Typ wird geändert.
- **Notizen entfernen**: Der Typ wird geändert, und genau die gezeigten Notizen werden entfernt. Die Qualifikationen bleiben mit allen Daten bestehen. Kommt inzwischen eine Notiz dazu, speichert die App nichts und fragt erneut.
- **Abbrechen**: Es wird nichts geändert.

Solange es zu einem solchen Typ Notizen gibt, steht im Reiter **Typen** ein Hinweis mit ihrer Zahl. Das gilt auch, wenn du sie behalten hast, wenn jemand den Typ auf einem anderen Gerät umgestellt hat oder wenn eine Notiz erst später von einem anderen Gerät ankommt. Der Abgleich allein entfernt nie eine Notiz. Über **Notizen ansehen** kannst du sie prüfen und auch später noch entfernen.

!!! warning "Entfernen ist kein endgültiges Löschen"
    Entfernte Notizen zeigt die App nicht mehr an. Der alte Text steht aber weiter im Verlauf des Abgleichs auf euren Geräten, in noch nicht gesendeten Änderungen, in den verschlüsselten Änderungsdateien im gemeinsamen Ordner und in [Sicherungen](../migration/updates-datensicherung.md). Einzelne Notizen endgültig löschen kann die App bisher nicht.
