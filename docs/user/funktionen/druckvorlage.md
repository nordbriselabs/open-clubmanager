---
routes:
  - /settings/print-template
---

# Druckvorlage

Mit der Druckvorlage sehen die PDFs von Open ClubManager aus wie Briefe deines Vereins: mit Logo, Vereinsname, Akzentfarbe, Schrift, Fußzeile und Seitenzahlen. Sie gilt für die [Berichte](berichte.md) und die anderen PDFs, etwa die [Einladung zur Mitgliederversammlung](mitgliederversammlung.md#einladung-als-pdf).

Du öffnest sie unter **Einstellungen › Ausdrucke › Druckvorlage öffnen**.

![Druckvorlage](../assets/screenshots/settings-print-template.png){ .screenshot }

## Wer darf was?

- Ändern dürfen die Vorlage nur **Administratoren**, weil sie für alle gilt, die mit dieser Datenbank drucken.
- Alle anderen Rollen sehen die Vorlage nur an.

## Logo

Klicke auf **Logo hochladen** und wähle eine Bilddatei. Erlaubt sind:

- **PNG** oder **JPEG** – andere Formate wie SVG, GIF, WebP oder HEIC werden abgelehnt. Entscheidend ist der Inhalt der Datei, nicht ihre Endung.
- höchstens **1 MB** groß
- höchstens **2000 × 2000 Pixel**

Open ClubManager verkleinert das Bild auf höchstens 800 Pixel an der längeren Seite und speichert nur eine **neu erstellte Kopie**. Die Originaldatei wird nicht gespeichert. Angaben, die in Fotos oft versteckt sind – etwa Aufnahmeort, Kamera oder Autor –, landen so weder in der Datenbank noch in einem PDF.

Im PDF steht das Logo oben links, höchstens etwa 1,3 cm hoch; der Vereinsname steht rechts daneben.

Passt die Datei nicht, erscheint eine Meldung, und das bisherige Logo bleibt unverändert:

| Meldung | Was tun? |
|---|---|
| Die Datei ist zu groß | Bild verkleinern oder stärker komprimieren, z. B. als JPEG speichern |
| Das Dateiformat wird nicht unterstützt | Bild als PNG oder JPEG speichern |
| Das Bild ist zu groß (Pixel) | Bild auf höchstens 2000 Pixel Breite und Höhe verkleinern |
| Die Datei ist beschädigt | Bild in einem Bildprogramm öffnen und neu speichern |
| Gerade wird ein anderes Logo verarbeitet | kurz warten und erneut versuchen |

Mit **Logo ersetzen** lädst du ein anderes Bild hoch, mit **Logo entfernen** löschst du es; die übrigen Angaben bleiben dabei erhalten.

Zeigt die Seite **Logo ungültig**, ist das gespeicherte Logo beschädigt, etwa nach dem Einspielen einer veränderten Sicherung. Es wird dann nicht gedruckt. Ersetze oder entferne es.

## Kopf, Fußzeile und Aussehen

- **Vereinsname** – steht oben auf jeder Seite, z. B. `TV Musterstadt 1880 e.V.`. Höchstens 120 Zeichen, kein Zeilenumbruch. Lässt du ihn leer, tragen die PDFs keinen Vereinsnamen; die [Einladung zur Mitgliederversammlung](mitgliederversammlung.md#einladung-als-pdf) lässt sich dann nicht erstellen.
- **Fußzeile** – eine Zeile unten auf jeder Seite, z. B. Anschrift oder Bankverbindung. Höchstens 200 Zeichen, kein Zeilenumbruch. Leer lassen für keine Fußzeile.
- **Akzentfarbe verwenden** – färbt die Linie unter dem Kopf und die Linien der Tabellenköpfe. Ohne Akzentfarbe werden keine Linien gezeichnet, wie bisher.
- **Schrift** – **Helvetica** (ohne Serifen) oder **Times** (mit Serifen). Beide sind in jedem PDF-Programm vorhanden; eigene Schriften lassen sich nicht hochladen.
- **Seitenzahlen** – unten auf jeder Seite steht dann „Seite 1 von 3“, in der Sprache des PDFs.

Leerzeichen am Anfang und Ende der Texte werden entfernt. Klicke zum Schluss auf **Speichern**. Ein Logo wird schon beim Hochladen gespeichert, die übrigen Angaben erst mit **Speichern**.

## Beispielseite

Mit **Beispielseite als PDF** siehst du, wie die Berichte mit deiner Vorlage aussehen. Open ClubManager erstellt dazu eine Seite mit Logo, Vereinsname, Akzentfarbe, Schrift, Fußzeile und Seitenzahlen, genau wie bei den [Berichten](berichte.md). Das PDF wird wie ein Bericht heruntergeladen (`print-template-sample.pdf`).

- Die Seite enthält nur **Platzhaltertext**, keine Mitglieds- oder Bankdaten. Alle Rollen können sie erstellen.
- Sie zeigt die **gespeicherte** Vorlage. Hast du etwas geändert und noch nicht gespeichert, weist die Seite darauf hin: Klicke zuerst auf **Speichern**.
- Erscheint **Gerade wird ein anderes Logo verarbeitet**, warte kurz und versuche es erneut.

## Gilt für diese Datenbank

- Die Vorlage wird **in der Datenbank** gespeichert und ist damit in jeder [Datensicherung](einstellungen.md#datensicherung) enthalten.
- Arbeitest du mit mehreren Datenbanken, hat jede ihre eigene Vorlage.
- Bei der [Zusammenarbeit](../zusammenarbeit/index.md) wird die Vorlage **nicht** an andere Geräte weitergegeben. Jedes Vorstandsmitglied richtet sie auf seinem Gerät selbst ein.
- Solange für eine Datenbank noch keine Vorlage gespeichert ist, sehen die PDFs aus wie bisher, und als Vereinsname steht der bisherige **Vereinsname für Ausdrucke** im Feld. Mit dem ersten Speichern oder dem ersten hochgeladenen Logo wird er in die Vorlage übernommen.
- Spielst du eine Sicherung aus einer Version **ohne** Druckvorlage ein, hat die eingespielte Datenbank keine Vorlage. Richte sie dann neu ein; der bisherige Vereinsname für Ausdrucke wird weiter gedruckt.
- Ist eine gespeicherte Angabe ungültig (etwa nach dem Einspielen einer veränderten Sicherung), nennt die Seite sie in einem Hinweis. Sie wird im PDF weggelassen, das PDF entsteht trotzdem. Korrigiere sie und speichere.
