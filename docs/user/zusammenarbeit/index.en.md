---
routes:
  - /collaboration
---

# Collaboration

With collaboration, several board members work with the same club data, each on their own computer, even if you are not on the same network.

![Collaboration](../assets/screenshots/collaboration.png){ .screenshot }

!!! warning "Still in development"
    Collaboration is new. Try it out, but only rely on it for real bank details once version 1.0 is released and the design has been reviewed by cryptography experts.

## How it works

```
 Chair's laptop            Treasurer's PC           Coach's laptop
 ┌──────────────┐          ┌──────────────┐          ┌──────────────┐
 │  own data    │          │  own data    │          │  own data    │
 └──────┬───────┘          └──────┬───────┘          └──────┬───────┘
        │      encrypted, signed changes                    │
        └───────────────►  shared folder  ◄─────────────────┘
               (Nextcloud, OneDrive, Dropbox, Google Drive, network drive)
```

- **Every device has its own database.** You always work locally and fast, even without internet.
- **Changes are exchanged, not the database.** Every change is encrypted, signed by the device and stored as a file in the shared folder. The other devices pick it up from there.
- **The folder only sees encrypted data.** Neither your cloud provider nor anyone opening the folder can read member or bank data.
- **Permissions are enforced technically.** A device with the coach role never receives the key for bank details, so it can't read them even if someone opens the files directly.
- **Regular snapshots.** Devices with admin rights regularly store an encrypted complete state in the folder on their own: when more than 1,000 change files were added since the last one, or when it is older than a month and there were changes since. They are the basis for new devices starting faster in the future and for tidying up the folder. You don't have to do anything for this.
- **No server needed.** You use a folder the club already has.

## What you need

1. A **shared folder** that everyone involved can write to and that is synchronised to their computers by the sync app of Nextcloud, OneDrive, Dropbox or Google Drive. A network drive works too if everyone can reach it (e.g. via VPN).
2. Open ClubManager on every device.
3. One board member who [sets up](einrichten.md) the club and [invites](personen-geraete.md#inviting-a-person) the others.
4. On every computer, an account with the [role](../erste-schritte/rollen.md) **Administrator**. Only this account can set up or join collaboration and manage devices. All other accounts see its state and can synchronise.

!!! info "Did another account set up collaboration, or start to?"
    Synchronisation goes on. If something was not finished, an administrator goes on with it. Other accounts only see a note about it.

    - **Interrupted setup:** The administrator [undoes it](einrichten.md#if-setting-up-stops-halfway) and sets up the club again.
    - **Pending request to join:** The administrator sees the safety code and waits for the approval, or [cancels the join](beitreten.md).
    - **Recovery that was started:** The administrator [starts it again](notfallschluessel.md#the-recovery-was-interrupted), with the same emergency key and the same folder. It cannot be cancelled.

    If the app says that collaboration is locked, first log in with the account that set it up and then as an administrator, without closing the app in between. The app shows administrators which account that is. If it is your own, log out and in again. If the name is missing, that account has not logged in since the update, its password was reset, or it was deleted.

## Sync status

An icon in the header shows the state of collaboration:

| Display | Meaning |
|---|---|
| **Everything is in sync** | Your changes are in the folder, the others' changes have arrived. |
| **Synchronizing …** | Open ClubManager is exchanging changes (automatically every 30 seconds). |
| **Storage location not reachable** | The folder isn't available right now (e.g. offline). You can keep working; your changes wait and are transferred later. You also see this if the folder was [moved or renamed](#the-folder-was-moved-or-renamed). |
| **Please have a look** | There are [conflicts to resolve](konflikte.md), join requests, a security warning about [final erasures](loeschungen.md) or about [devices that may be able to read too much](personen-geraete.md#warning-a-device-may-be-able-to-read-too-much), or another problem. |
| **Waiting for your request to be approved** | You asked to join and the board still has to approve. |

!!! warning "“… device(s) sent changes they were not allowed to make”"
    Only devices with the **board** role see this security warning. The changes were **not applied**, your data is unchanged. Check under [People & devices](personen-geraete.md) whether all devices still belong to the club, and remove a device you don't know. If the [recovery kit](notfallschluessel.md) was used recently, they may also be honest changes: ask the person before you remove the device.

!!! danger "“Data exchange has stopped because there are several device lists”"
    All devices see this security warning. You can keep working, and every device keeps its changes. Data is only exchanged again once someone has decided with the emergency key which list applies: [what to do](notfallschluessel.md#several-device-lists-data-exchange-has-stopped).

!!! warning "“After a backup was restored, earlier changes made on this device are missing here”"
    You only see this message if you [restored a backup](../funktionen/einstellungen.md#restoring-a-backup) and someone decided between several device lists with the [emergency key](notfallschluessel.md). Your earlier changes are still in the folder, encrypted, but the key file for them is missing. Nothing is deleted, and you can keep working.

    1. **Bring the key file back.** Open the bin or version history at your cloud provider and restore deleted files from the folder the message names. With the next exchange the changes come back by themselves and go to the others.
    2. **If the file is gone,** you may still have a newer backup or the [copy from before the restore](../funktionen/einstellungen.md#copies-made-automatically). First make a backup of the current state, then restore the newer one.
    3. **If neither helps,** make a backup, have the device [removed](personen-geraete.md#removing-a-device) and [join again](beitreten.md). You then have to enter the missing changes again, and also any changes of yours that had not reached the others yet.

**Synchronize now** starts the exchange immediately.

!!! info "How fast do changes arrive?"
    Open ClubManager itself checks every 30 seconds. How quickly a change reaches the others' folders depends on your cloud provider's sync app, usually seconds to a few minutes.

### The folder was moved or renamed

Open ClubManager always looks for your club's folder at the same path. If it is no longer there, or another folder is there, the app exchanges nothing and reports **Storage location not reachable**. The path it looks at is shown under the icon in the header.

- **Move the folder back to this path** or give it its old name. Synchronisation then goes on by itself, and your waiting changes are transferred.
- **If your sync client makes the folder anew**, for example after a new login, wait until it has downloaded all files. The app recognises your club and goes on there.
- **Do not delete the moved folder** until you are sure that your sync client had uploaded everything before. Otherwise changes you made shortly before the move can be missing.

## Simultaneous changes

If two people change **different fields** of the same member at the same time (one the address, the other the IBAN), both changes are kept. If both change **the same field**, the later change wins.

Values that must be unique (membership numbers, email addresses, names of groups and sections) can end up assigned twice. This is shown under [Needs attention](konflikte.md).

## Pages in this section

- [Set up a club](einrichten.md)
- [Join a club](beitreten.md)
- [Manage people & devices](personen-geraete.md)
- [Needs attention](konflikte.md)
- [Final erasures](loeschungen.md)
- [Emergency key](notfallschluessel.md)
