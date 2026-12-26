---
routes:
  - /login
  - /forgot-password
  - /reset-password
  - /profile
---

# Anmelden & Passwort

![Anmeldeseite](../assets/screenshots/login.png){ .screenshot }

Melde dich mit der E-Mail-Adresse und dem Passwort an, die du bei der [Einrichtung](einrichtung.md) oder von deinem Administrator bekommen hast.

Die Anmeldung gilt, solange das Programm geöffnet ist – auch über ein Neuladen der Seite hinweg. Wird das Programm länger als 12 Stunden nicht benutzt, oder ändern sich dein Passwort oder deine Rolle, endet die Sitzung: Du landest mit dem Hinweis „Sitzung abgelaufen“ auf der Anmeldeseite und nach dem erneuten Anmelden wieder auf der Seite, auf der du warst. Abmelden kannst du dich über dein Konto unten links in der Seitenleiste → **Abmelden**.

## Passwort ändern

Dein eigenes Passwort änderst du auf deiner Profilseite:

![Profilseite mit dem Formular zum Passwortändern](../assets/screenshots/profile.png){ .screenshot }

1. Klicke unten links in der Seitenleiste auf dein Konto → **Profil**.
2. Gib unter **Passwort ändern** dein **aktuelles Passwort** ein – das gilt für alle Rollen, auch für Administratoren.
3. Gib das **neue Passwort** zweimal ein und klicke auf **Passwort ändern**.

Das neue Passwort muss mindestens 8 Zeichen lang sein. Nach der Änderung bleibst du auf diesem Gerät angemeldet; alle anderen Anmeldungen mit deinem Konto enden.

Gibst du das aktuelle Passwort mehrmals falsch ein, wird dein Konto wie bei der Anmeldung für kurze Zeit gesperrt. Warte dann einen Moment und versuche es erneut.

!!! warning "Zusammenarbeit: Passwort schützt den Geräteschlüssel"
    Wenn die [Zusammenarbeit](../zusammenarbeit/index.md) eingeschaltet ist, schützt dein Passwort auch den Schlüssel dieses Geräts. Merke es dir gut. Änderst du dein Passwort auf der Profilseite, wird der Geräteschlüssel automatisch mit dem neuen Passwort geschützt. Beim **Zurücksetzen** über „Passwort vergessen?“ geht das nur, solange der Schlüssel [noch offen ist](#zurucksetzen-zusammenarbeit).

    Selten kann das neue Passwort nicht gespeichert werden, nachdem der Geräteschlüssel schon umgestellt ist, und der Schlüssel lässt sich nicht zurückstellen. Dann meldet die Profilseite, dass das Passwort nicht geändert wurde, der Geräteschlüssel aber schon mit dem neuen Passwort geschützt ist. Du meldest dich weiter mit dem alten Passwort an. Ändere das Passwort dann gleich noch einmal auf **dasselbe neue Passwort**; danach passen Anmeldung und Geräteschlüssel wieder zusammen.

    **Steht dieser Computer mehrmals in der Geräteliste**, zum Beispiel nach einem zweiten Beitritt, werden auch die Schlüssel seiner früheren Einträge umgestellt, wenn dein altes Passwort sie schützt. Klappt das bei einem nicht, gilt dein neues Passwort trotzdem, und die Profilseite weist dich darauf hin. Gleicht dann vollständig ab und lasst den alten Eintrag von einem Vorstandsgerät [entfernen](../zusammenarbeit/personen-geraete.md#gerat-entfernen).

### Kennt jemand dein altes Passwort? { #altes-passwort-bekannt }

Mit eingeschalteter Zusammenarbeit reicht es dann nicht immer, das Passwort zu ändern oder zurückzusetzen. **Ältere Kopien** der Schlüsseldatei, zum Beispiel in einer Sicherung des Computers, lassen sich weiter mit dem Passwort von damals öffnen. Beim Zurücksetzen gilt das auch für die Schlüssel früherer Einträge dieses Computers: Sie lassen sich nur mit dem alten Passwort umstellen.

Könnte jemand eine solche Datei **und** das alte Passwort haben, hilft sicher nur, den Eintrag dieses Geräts zu entfernen und es neu aufzunehmen:

1. Gleiche vollständig ab, damit alle deine Änderungen gesendet sind.
2. Lass den Eintrag von einem anderen Vorstandsgerät [entfernen](../zusammenarbeit/personen-geraete.md#gerat-entfernen), ebenso frühere Einträge dieses Computers.
3. [Tritt dem Verein neu bei](../zusammenarbeit/beitreten.md).

Daten, die vor dem Entfernen im gemeinsamen Ordner lagen, kann die Person trotzdem noch lesen, wenn sie an den Ordner kam.

## Passwort vergessen

Über **Passwort vergessen?** kannst du dir einen Link zum Zurücksetzen per E-Mail schicken lassen. Das funktioniert nur, wenn für Open ClubManager ein E-Mail-Versand (SMTP) eingerichtet ist – bei einer normalen Desktop-Installation ist das in der Regel **nicht** der Fall.

Der Link gilt eine Stunde und nur einmal; forderst du einen neuen an, wird der alte ungültig. Nach dem Zurücksetzen werden alle bestehenden Anmeldungen dieses Kontos beendet.

### Zurücksetzen, wenn ihr zusammenarbeitet { #zurucksetzen-zusammenarbeit }

Schützt dein altes Passwort den Geräteschlüssel, kommt es darauf an, ob er offen ist:

- **Offen:** Du hast dich seit dem letzten Start der App schon einmal angemeldet. Dann schützt nach dem Zurücksetzen dein neues Passwort den Schlüssel. Beende die App deshalb nicht, bevor du das Passwort zurückgesetzt hast.
- **Gesperrt:** Das neue Passwort gilt für die Anmeldung, öffnet den Schlüssel aber nicht. Auf diesem Computer lassen sich die Vereinsdaten dann nicht ändern, und nichts wird abgeglichen. Bewahre das alte Passwort auf, falls es wieder auftaucht: Nur damit lässt sich der Schlüssel öffnen.

Stimmt etwas mit dem Schlüssel nicht, steht das nach dem Zurücksetzen auf der Seite. Prüfe dann nach dem Anmelden den Stand unter **Zusammenarbeit**. Rät die Seite, die App **nicht zu beenden**, ist der Schlüssel noch offen, konnte aber nicht mit dem neuen Passwort gespeichert werden. Prüfe, ob der Datenträger voll oder schreibgeschützt ist, fordere einen neuen Link an und setze das Passwort noch einmal zurück.

### Ohne E-Mail-Versand

Ohne E-Mail-Versand gilt:

- **Du bist nicht der einzige Administrator:** Bitte einen anderen Administrator, dein Benutzerkonto in der [Benutzerverwaltung](../funktionen/benutzer.md) zu löschen und neu anzulegen. Nutzt ihr die Zusammenarbeit, lest zuerst den Hinweis darunter.
- **Du bist der einzige Administrator:** Spiele eine [Datensicherung](../funktionen/einstellungen.md#datensicherung) ein, deren Passwort du noch kennst, oder wende dich an die [Community](https://github.com/nordbriselabs/open-clubmanager/issues).

!!! warning "Zusammenarbeit: Beendet die App nicht, bevor ihr das Konto löscht"
    Schützt das vergessene Passwort den Geräteschlüssel, ist er nach dem nächsten Start der App gesperrt. Dann lassen sich die Vereinsdaten auf diesem Computer nicht mehr ändern, und noch nicht gesendete Änderungen kommen bei den anderen nie an. Hast du dich seit dem letzten Start der App schon einmal angemeldet, ist der Schlüssel noch offen: Lasst die App laufen. Der andere Administrator übernimmt den Schlüssel, wenn er dein Konto löscht. Wie das geht und was hilft, wenn der Schlüssel schon gesperrt ist, steht unter [Benutzer löschen, wenn ihr zusammenarbeitet](../funktionen/benutzer.md#benutzer-loschen-zusammenarbeit).
