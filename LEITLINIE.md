# Leitlinie Open ClubManager

> **ENTWURF** des Teams, abgeleitet aus `README.md` und `docs/user/datenschutz.md`. Der Gründer
> korrigiert ihn; danach gilt nur seine Fassung.

Diese Datei schreibt und ändert nur der Gründer. Das Team plant jeden Milestone innerhalb
dieser Leitlinie. Etwa eine halbe Seite reicht.

## Was die App ist

Open ClubManager ist ein kostenloses Desktop-Programm (Windows, macOS, Linux) für die
Vereinsverwaltung: Mitglieder, Beiträge und Finanzen, Termine, Anwesenheit und Inventar, auf dem
eigenen Rechner, ohne Abo und ohne Cloud-Konto. Mehrere Vorstandsmitglieder können optional
zusammenarbeiten: Jedes Gerät hat seine eigene Kopie, Änderungen gehen verschlüsselt und signiert
über einen Ordner, den der Verein schon hat. Wer was sehen darf, sichert Kryptografie ab.

## Für wen

Ehrenamtliche in kleinen bis mittleren Vereinen (zehn bis einige tausend Mitglieder):
Vorstand, Kassenwart, Schriftführer, Trainer. Vereine, die heute mit ein paar Excel-Tabellen,
einer Word-Vorlage und dem Gedächtnis des Kassenwarts arbeiten.

## Was sie nie wird

- Keine Web-App und kein SaaS: keine gehostete Version, kein Browser-Login, keine Handy-URL.
- Kein Mitgliederportal: Mitglieder melden sich nicht an, nur Funktionsträger nutzen die App.
- Keine Buchhaltung für das Finanzamt (keine doppelte Buchführung, kein DATEV-Export).
- Kein Kommunikationswerkzeug: keine Newsletter, keine Massenmails, kein Chat.
- Kein Website-Baukasten und kein Online-Anmeldeformular.
- Keine Lösung für große Verbände mit Hunderten Untervereinen.
- Keine Telemetrie; kein Server, der Vereinsdaten im Klartext sieht.

## Woran wir merken, dass sie fertig ist

- Version 1.0 ist veröffentlicht, mit Installern für Windows, macOS und Linux auf der
  Releases-Seite.
- Die Zusammenarbeit (Abgleich zwischen Vorstandsgeräten) ist fertig, und die geplante Prüfung
  der Kryptografie ist durchgeführt; erst dann ist die App für echte Bankdaten gedacht.
- Datenformat und Migrationen sind stabil: Updates übernehmen bestehende Daten automatisch.
