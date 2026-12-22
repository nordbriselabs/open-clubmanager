# Personen & Geräte

Unter **Zusammenarbeit** findest du die Reiter **Übersicht**, **Personen & Geräte**, **Einladungen**, **Rollen** und **Notfall**. Einladen, Rollen ändern und Geräte entfernen darf nur der **Vorstand**.

## Person einladen

1. **Wer und welche Rolle:** Name der Person und ihre Rolle (Vorstand, Kassierer, Schriftführer, Übungsleiter, Gerätewart). Open ClubManager zeigt, was die Rolle darf.
2. **Zugang zum Ordner:** Gib der Person bei eurem Cloud-Anbieter Schreibzugriff auf den gemeinsamen Ordner. Das geht nicht über Open ClubManager – du bekommst aber eine Schritt-für-Schritt-Anleitung für Nextcloud, OneDrive, Dropbox oder Google Drive.
3. **Einladungscode:** Gib der Person den 26-stelligen Code **nur persönlich oder lies ihn am Telefon vor**. Schicke ihn nicht per E-Mail, Messenger oder SMS: Wer den Code unterwegs verändern kann, könnte sonst den Beitritt angreifen. Open ClubManager bietet deshalb keinen E-Mail-Text an.

Der Code ist **7 Tage** gültig und funktioniert **einmal**. Die Person braucht die **aktuelle Version** von Open ClubManager. Offene Einladungen siehst du im Reiter **Einladungen** und kannst sie dort **zurückziehen**.

!!! tip "Zuerst alle Vorstandsgeräte aktualisieren"
    Aktualisiert Open ClubManager zuerst auf allen Geräten mit der Rolle Vorstand, bevor ihr neue Personen einladet. Ein Vorstandsgerät mit einer älteren Version erstellt Einladungen mit dem alten, schwächeren Sicherheitscode.

Einladungen, die mit einer älteren App-Version oder vor der Wiederherstellung einer Sicherung erstellt wurden, zeigt der Reiter **Einladungen** als **veraltet**. Sie funktionieren nicht mehr; erstelle bei Bedarf eine neue.

## Beitrittsanfrage bestätigen

Wenn die eingeladene Person beitritt, erscheint bei dir eine **Beitrittsanfrage**.

1. Steht dort **„Warte auf das neue Gerät“**, tauschen beide Geräte gerade über den gemeinsamen Ordner je eine kleine Datei aus. Das dauert je nach Sync-Programm einige Sekunden bis Minuten; der Dialog aktualisiert sich von selbst.
2. Ruf die Person an (oder sprich persönlich mit ihr) und frag nach dem **Sicherheitscode**, den sie auf ihrem Bildschirm sieht.
3. Gib ihn ein und klicke auf **Zugriff geben**.

Stimmt der Code nicht, **lehne die Anfrage ab** – dann hat jemand anderes die Einladung benutzt. Nach drei falschen Codes wird die Anfrage automatisch abgelehnt.

Für jede Einladung gibt es nur **einen** Versuch: Zieht die Person ihre Anfrage zurück, nachdem ihr Sicherheitscode angezeigt wurde, oder benutzt noch jemand denselben Code, brauchst du eine **neue Einladung**.

| Hinweis bei der Anfrage | Bedeutung |
|---|---|
| „Mehrere Anfragen haben denselben Einladungscode benutzt“ | Jemand anderes kennt den Code. Alle Anfragen ablehnen, neue Einladung erstellen |
| „Diese Anfrage stammt von einer älteren App-Version“ | Die Person aktualisiert Open ClubManager auf ihrem Gerät und tritt mit einer neuen Einladung neu bei |
| „Sicherheitswarnung: Eine fremde Datei liegt im Ordner“ | Im Ordner liegt eine Datei zu diesem Beitritt, die keines der beiden Geräte geschrieben hat. Anfrage ablehnen, neue Einladung erstellen |

## Rollen

Die fünf Rollen sind fest vorgegeben:

| Rolle | Darf |
|---|---|
| **Vorstand** | alles sehen und bearbeiten, andere einladen |
| **Kassierer** | Bankdaten und Finanzen bearbeiten, Mitglieder und Kontakte sehen |
| **Schriftführer** | Mitglieder und Kontaktdaten pflegen |
| **Übungsleiter** | Mitgliederliste und Inventar sehen |
| **Gerätewart** | Inventar bearbeiten, Mitgliederliste sehen |

Die vollständige Tabelle steht unter [Benutzer & Rollen](../erste-schritte/rollen.md#geraterollen-bei-der-zusammenarbeit).

### Rolle ändern

Unter **Personen & Geräte → Rolle ändern**. Bekommt jemand weniger Rechte, sieht er **neue** Daten aus den entzogenen Bereichen ab sofort nicht mehr. Was er bereits gesehen hat, bleibt auf seinem Gerät.

## Gerät entfernen

Wenn ein Gerät verloren geht, gestohlen wird oder jemand aus dem Amt ausscheidet: **Personen & Geräte → Gerät entfernen** und den Grund wählen.

Danach gilt:

- Das Gerät erhält **keine neuen Daten** mehr.
- Änderungen, die es ab jetzt macht, werden von allen **ignoriert**.
- Was **bereits** auf dem Gerät gespeichert ist, kann nicht gelöscht werden.

!!! warning "War es ein Vorstandsgerät? Danach den Notfallschlüssel verwenden"
    Ist ein **Vorstandsgerät** verloren gegangen, gestohlen oder nicht mehr vertrauenswürdig: zuerst hier das Gerät entfernen, dann der Person beim Cloud-Anbieter den Zugriff auf den gemeinsamen Ordner entziehen, danach den [Notfallschlüssel noch einmal verwenden](notfallschluessel.md#nach-dem-entfernen-eines-vorstandsgerats). Sonst kann das entfernte Gerät den Datenaustausch für den ganzen Verein anhalten. Das gilt auch, wenn das Gerät nur früher die Rolle Vorstand hatte oder du sie ihm entziehst, weil ihr der Person nicht mehr vertraut.

!!! danger "Verlust oder Diebstahl: Datenpanne melden"
    Geht ein Gerät mit Mitgliederdaten verloren, kann das eine Datenpanne sein, die innerhalb von **72 Stunden** der Datenschutzaufsichtsbehörde gemeldet werden muss (Art. 33 DSGVO). Festplattenverschlüsselung senkt das Risiko erheblich.

Dein eigenes Gerät kannst du nicht entfernen. Es muss immer mindestens ein Gerät mit der Rolle Vorstand geben.
