---
routes:
  - /collaboration/create
---

# Setting up a club for collaboration

**One** board member does this, once. They get the role **Board** and can then invite the others.

![Set up club](../assets/screenshots/collaboration-create.png){ .screenshot }

Start via **Collaboration → Turn on collaboration** (or during first-run setup with "Together with others – set up a new club").

## 1. Storage location

Choose the shared folder. Open ClubManager lists Nextcloud, OneDrive, Dropbox and Google Drive folders it finds on your computer. **Enter another folder …** lets you enter your own path or a network drive (e.g. `\\clubserver\board` or `/Volumes/Club`).

Open ClubManager checks the folder:

- **is synchronised**: fine
- **network drive**: fine, if everyone can access it
- **doesn't seem to be synchronised**: then others can't access the data
- **not writable** or **doesn't exist**: check the path and your permissions

A subfolder "Open ClubManager – *club name*" is created in the folder.

## 2. Club and you

- **Club name**
- **Your name**: how the others see you
- **Name of this device**: e.g. "Laptop" or "Office PC"
- **Your password**: the password you log in to Open ClubManager with. It protects this device's key.

The data already on this device becomes the club's starting state.

## 3. Emergency key

Open ClubManager generates an **emergency key**. Without it, nobody can get to the club data again if all board devices are lost.

- **Print it** or save it as a file in a safe place, **not** in the shared folder.
- As a check, you type the last 4 characters of the "check:" line.
- After that step Open ClubManager does **not** keep the key.

More under [Emergency key](notfallschluessel.md).

### If setting up stops halfway

If setting up stops before the emergency key was shown, the app says: "Setting up the club was not finished." This can happen when the folder suddenly cannot be reached or the computer shuts down, for example. Until you undo it, the app shows no club data. All of it is still there.

1. Open **Collaboration** and click **Undo and set up again**. The app first writes a backup next to the database (`…-vor-neuanlegen-…db`). Then you see your data again.
2. Set up the club once more. The name and the storage location may be the same. The new club then gets a subfolder of its own with a number, for example "Open ClubManager – *club name* (2)".
3. The unfinished subfolder stays, because the app deletes nothing there. Delete it by hand once the new club is ready, so that nobody chooses the wrong folder later. The app shows its path before you undo.

The backup is not encrypted. Delete it once everything is right.

If the app says that the unfinished folder holds files that do not come from this device, it undoes nothing. Then check who has access to the folder.

!!! warning "You did not see the emergency key, but the club works"
    If the app closes at the very moment it shows the emergency key, the club may already be complete. You can use it then, but you have no emergency key. The app does not notice this yet and cannot show the key again. In this case do not invite anyone and do not rely on this club. Back up your data regularly.

## 4. Done

Next, [invite the others](personen-geraete.md#inviting-a-person).
