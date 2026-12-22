---
routes:
  - /collaboration/recover
---

# Notfallschlüssel

Der Notfallschlüssel wird beim [Einrichten des Vereins](einrichten.md) einmalig erzeugt. Mit ihm kommt ihr wieder an eure Vereinsdaten und die Verwaltung, wenn **kein Gerät mit der Rolle Vorstand** mehr verfügbar ist – zum Beispiel, weil der einzige Vorstandslaptop gestohlen wurde.

## Aufbewahren

- Bewahre ihn auf wie einen **Tresorschlüssel**: ausgedruckt im Vereinsordner, im Bankschließfach, beim Vorsitzenden zu Hause.
- **Nicht** im gemeinsamen Cloud-Ordner speichern – wer Ordner und Notfallschlüssel hat, hat vollen Zugriff.
- Niemand sonst kann ihn wiederherstellen – auch nicht die Entwickler von Open ClubManager.

## Verwenden

Nur verwenden, wenn wirklich kein Vorstandsgerät mehr da ist.

1. Installiere Open ClubManager auf einem Gerät und starte die Einrichtung mit **Notfallschlüssel verwenden** (oder unter **Zusammenarbeit → Notfall**).
2. Füge den ganzen Text des Notfallschlüssels ein oder tippe ihn ab. Wichtig sind die Zeilen `club-id`, `root-sign-key`, `root-age-key` und `check`.
3. Klicke auf **Verein wiederherstellen**.

Dieses Gerät ist danach ein **Vorstandsgerät**. Entferne als Nächstes unter [Personen & Geräte](personen-geraete.md#gerat-entfernen) alle Geräte, die verloren gegangen sind.

Der Notfallschlüssel bleibt gültig – bewahre ihn wieder sicher auf.

!!! warning "Vor Kurzem ein Gerät entfernt?"
    Braucht ihr den Notfallschlüssel, obwohl noch Geräte des Vereins da sind, benutzt ihn auf dem Gerät, auf dem ihr zuletzt jemanden **entfernt** habt, oder auf einem, das davon schon weiß. Schau dort vorher unter **Personen & Geräte** nach, ob die Liste stimmt und das entfernte Gerät nicht mehr als aktiv gilt.

    Der Grund: Der Notfallschlüssel bestätigt die Liste, die das Gerät gerade kennt. War das entfernte Gerät ein Vorstandsgerät, kann sein Besitzer die Entfernung vor anderen Geräten verbergen. Er kann auch absichtlich dafür sorgen, dass ihr den Notfallschlüssel braucht. Benutzt ihr ihn dann auf einem Gerät, das nichts von der Entfernung weiß, kann er die neuen Daten wieder lesen.

## Häufige Fehler

| Meldung | Bedeutung |
|---|---|
| „Der Notfallschlüssel ist unvollständig oder enthält einen Tippfehler“ | Text prüfen, besonders die Zeile `check` |
| „Dieser Notfallschlüssel gehört zu einem anderen Verein“ | falscher Schlüssel oder falscher Ordner |
