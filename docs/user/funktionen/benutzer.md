---
routes:
  - /users
---

# Benutzerverwaltung

Hier legen **Administratoren** die Konten an, mit denen man sich an diesem Open ClubManager anmeldet.

![Benutzerverwaltung](../assets/screenshots/users.png){ .screenshot }

## Benutzer anlegen

1. Klicke auf **Benutzer anlegen**.
2. Gib E-Mail-Adresse, ein Startpasswort (mindestens 8 Zeichen) und die [Rolle](../erste-schritte/rollen.md) ein.
3. Teile der Person die Zugangsdaten auf sicherem Weg mit.

Jede E-Mail-Adresse kann nur ein Konto haben – auch die des Administrators aus der Einrichtung kann kein zweites Mal vergeben werden. Groß- und Kleinschreibung spielen dabei keine Rolle.

## Rolle ändern und Benutzer löschen

Über die Aktionen in der Liste änderst du die Rolle oder löschst ein Konto. Gelöschte Konten können sich nicht mehr anmelden; ihre Änderungen bleiben im [Verlauf](verlauf.md) sichtbar.

### Benutzer löschen, wenn ihr zusammenarbeitet { #benutzer-loschen-zusammenarbeit }

Ist die [Zusammenarbeit](../zusammenarbeit/index.md) eingeschaltet, schützt das Passwort **eines** Kontos den Geräteschlüssel dieses Computers. Meist ist es das Konto, mit dem ihr den Verein eingerichtet habt oder ihm beigetreten seid. Willst du dieses Konto löschen oder weiß die App nicht, welches es ist, fragt sie nach.

**Der Schlüssel ist offen**, weil sich das Konto seit dem letzten Start der App schon angemeldet hat. Dann übernimmst du ihn:

1. Klicke beim Benutzer auf **Löschen** und bestätige.
2. Gib **dein eigenes** Passwort ein und klicke auf **Übernehmen und löschen**. Klappt das Übernehmen nicht, wird der Benutzer nicht gelöscht.
3. Ab jetzt muss sich nach jedem Start der App zuerst **dein** Konto anmelden. Vorher können auch andere Konten auf diesem Computer die Vereinsdaten nicht ändern oder abgleichen.

Dein eigenes Konto kannst du so nicht löschen. Das macht ein anderer Administrator.

!!! warning "Ältere Kopien der Schlüsseldatei"
    Nach dem Übernehmen öffnet nur noch dein Passwort den Schlüssel auf diesem Computer. Eine **Kopie** der Schlüsseldatei von vorher, zum Beispiel aus einer Sicherung des Computers, lässt sich weiter mit dem Passwort des gelöschten Kontos öffnen. Dasselbe gilt für die Schlüssel früherer Einträge dieses Computers in der Geräteliste. Denkt daran, wenn jemand den Vorstand verlässt. Könnte die Person eine solche Datei haben, hilft sicher nur, den Eintrag dieses Geräts zu entfernen und es neu aufzunehmen. Sendet vorher die eigenen Änderungen. Die Schritte stehen unter [Kennt jemand dein altes Passwort?](../erste-schritte/anmelden.md#altes-passwort-bekannt)

**Der Schlüssel ist gesperrt.** Dann kann ihn niemand übernehmen. Brich das Löschen ab. Melde dich zuerst mit dem betroffenen Konto an und danach wieder mit deinem. Beende die App dazwischen nicht. Danach geht es wie oben.

!!! danger "Trotzdem löschen"
    Löschst du das Konto bei gesperrtem Schlüssel, bleibt er gesperrt. Mitglieder, Finanzen, Inventar und Termine lassen sich auf diesem Computer dann nicht mehr ändern, Bankdaten und Berichte fehlen, und es wird nichts mehr abgeglichen. Noch nicht gesendete Änderungen kommen bei den anderen nie an; das Fenster nennt ihre Zahl. Auch der Notfallschlüssel hilft auf diesem Computer nicht. Ein offener Beitritt oder eine angefangene Wiederherstellung lässt sich weder fortsetzen noch beenden.

**Das Konto ist schon gelöscht und der Schlüssel gesperrt?** Kennt noch jemand das alte Passwort, lässt sich der Schlüssel wieder öffnen:

1. Lege ein neues Konto mit genau dem **alten Passwort** an. Die Rolle **Nur Lesen** genügt.
2. Melde dich mit diesem Konto an und danach wieder mit deinem. Beende die App dazwischen nicht.
3. Lösche das neue Konto wieder und übernimm dabei den Schlüssel wie oben.

!!! info "Benutzer oder Zusammenarbeit?"
    Benutzerkonten gelten nur für **dieses eine Gerät** – z. B. wenn sich mehrere Personen einen Vereins-PC teilen. Sollen mehrere Personen auf **ihren eigenen Geräten** arbeiten, nutzt die [Zusammenarbeit](../zusammenarbeit/index.md).
