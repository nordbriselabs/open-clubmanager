# FAQ

## General

??? question "Does Open ClubManager cost anything?"
    No. Open ClubManager is free software under the AGPL-3.0 license. There is no paid version, no member limit and no subscription.

??? question "Is there a web version or a mobile app?"
    No, and none is planned. Open ClubManager is a desktop program by design: the data stays on your devices and nobody has to run a server. The downside: without a computer that has Open ClubManager installed, you can't get to the data.

??? question "Can members change their own data?"
    No. Open ClubManager is meant for the club's volunteers, not for the members themselves.

??? question "How many members can Open ClubManager handle?"
    It is designed for clubs with a few dozen to a few thousand members. The database (SQLite) can handle far more.

??? question "Do I need the internet?"
    Only for downloading, updates and collaboration. In "Only on this device" mode you work completely offline.

## Start

Before the login or the setup appears, Open ClubManager checks that its own background service answers on your computer. Only then does it send your password there. If the check fails, you see one of these messages instead of the login. It disappears by itself as soon as the right service answers.

The message can also appear later, when the service no longer answers. What you typed stays in place. Two special cases:

- If it appears during the setup after the admin account was already created, you see the login afterwards. Log in with the new account. If you wanted to share a club, join one or recover it, you continue there after the login.
- While you create, join or recover a club, the window then says "Open ClubManager could not reach its server on this computer. Nothing was sent." Simply repeat the step.

??? question "\"Another program is using the port of Open ClubManager\": what should I do?"
    Open ClubManager and its background service talk to each other on your computer through port 3001. If another program already uses it, the service cannot work. Close the other program (often a developer tool) or restart the computer, then start Open ClubManager again. The message also appears if the old version is still running after an update: close it first.

    If someone else is logged in on the same computer, Open ClubManager may also be running in their user account. It can only run in one user account at a time. Close it there, or log the other account out.

    Your club data is not affected.

??? question "\"Open ClubManager cannot reach its server\": what should I do?"
    The background service does not answer. After an update the first start can take longer, so wait a moment. If the message stays, close Open ClubManager and start it again. If that does not help either, restart the computer.

??? question "Does the check also protect against malware?"
    Only in part. It detects another program that uses the port at the moment of the check. If a program steps in after that, Open ClubManager does not always notice. Malware that runs under your own user account can read your files and therefore pretend to be the service. Keep your operating system up to date, and do not share your user account on the computer with others.

## Data

??? question "Where is my data?"
    In the database file whose location you chose during setup. You can see the path in the [settings](../funktionen/einstellungen.md).

??? question "Can I put the database file in my Dropbox/OneDrive folder so others can access it?"
    Please don't. Simultaneous synchronisation can corrupt the file, and anyone with access to the folder could read all the data. Use [collaboration](../zusammenarbeit/index.md) instead: it only puts encrypted change files into the folder.

??? question "What happens if the project is discontinued?"
    The installed program keeps working. Your data is in an open SQLite file and can be exported at any time. See [Exporting your data](../migration/daten-mitnehmen.md).

??? question "How do I back up my data?"
    Via **Settings → Data Backup → Back up now**. See [Backup](../funktionen/einstellungen.md#backup).

??? question "\"The member list could not be loaded\": what should I do?"
    The message appears where you choose members, for example for households, tasks or donations. Click **Try again**. Your entries stay in place, and nothing that is already saved is lost.

## Collaboration

??? question "I don't see my colleague's changes."
    Check that your cloud provider's sync program is running and the folder is up to date. Then click **Synchronize now** in the sync status. Other people's data only arrives once your sync program has downloaded it.

??? question "Can I manage several clubs?"
    Not with collaboration at the moment: one club per device is supported. In local mode you can switch between database files in the [settings](../funktionen/einstellungen.md).

??? question "A laptop was stolen. What should I do?"
    Change the password of the cloud account at once and sign the device out there. Then remove it under [People & devices](../zusammenarbeit/personen-geraete.md#removing-a-device); if the dialog warns you, read on there first. If it ever had the board role, you need the [emergency key](../zusammenarbeit/notfallschluessel.md#after-removing-a-board-device) afterwards. Also check whether you need to notify the data protection authority (72 hours, Art. 33 GDPR).

## Reporting problems

Found a bug or have an idea? Get in touch via the [issue tracker on GitHub](https://github.com/nordbriselabs/open-clubmanager/issues). Please **don't include real member data**.
