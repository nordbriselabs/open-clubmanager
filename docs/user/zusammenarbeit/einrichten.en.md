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

!!! info "“The area … holds more data than this app version can hand to other devices”"
    An area such as “Members” or “Finances” can become too large to be handed to other devices, roughly from several tens of thousands of attendances or bookings. Then no club can be set up, and an existing club may not be able to admit another device. Your data stays unchanged, and you can keep working as usual. The exchange with devices that are already part of the club goes on as well. Update the app once there is a new version.

    - **If the message appears while you admit a device, delete nothing in the shared folder.** The subfolder belongs to your running club and holds the data for everyone.
    - Only if **setting up a new club** failed with this message, a subfolder that was started is left over. You can delete the subfolder created by that attempt. If you are not sure which one it is, leave it there. It does no harm.

## 3. Emergency key

Open ClubManager generates an **emergency key**. Without it, nobody can get to the club data again if all board devices are lost.

- **Print it** or save it as a file in a safe place, **not** in the shared folder.
- As a check, you type the last 4 characters of the "check:" line.
- Click **Continue**. Only then is the club in use. If that fails, the key stays visible and you can try again.
- Open ClubManager does **not** keep the key and cannot show it again. So do not leave the page before that.

More under [Emergency key](notfallschluessel.md).

### If setting up stops halfway

If setting up stops before you confirmed the emergency key, the app says: "Setting up the club was not finished." This can happen when the folder suddenly cannot be reached, the computer shuts down or you leave the page with the key, for example. Until you undo it, the app shows no club data. All of it is still there.

1. Open **Collaboration** and click **Undo and set up again**. The app first writes a backup next to the database (`…-vor-neuanlegen-…db`). Then you see your data again.
2. Set up the club once more. The name and the storage location may be the same. The new club then gets a subfolder of its own with a number, for example "Open ClubManager – *club name* (2)".
3. The unfinished subfolder stays, because the app deletes nothing there. Delete it by hand once the new club is ready, so that nobody chooses the wrong folder later. The app shows its path before you undo.
4. The new club gets a **new emergency key**. If you already printed or saved the old one, destroy it once the new club is ready: shred the printout and delete the file. It does not fit the new club, but the data in the unfinished folder can still be read with it.

Do **not** delete the folder or destroy the old key if the app could not check the folder or found files of another device in it. First find out whether another device or another club uses it.

The backup is not encrypted. Delete it once everything is right. Otherwise Open ClubManager deletes it on the first start after 30 days ([more about this](../funktionen/einstellungen.md#copies-made-automatically)).

If the app reports an error while undoing and names a backup, it is not certain whether undoing worked. Your data is still on the device. The backup then stays as well, and the same applies to it as above. If the app still shows "Setting up the club was not finished", undo it once more.

If the app says that the unfinished folder holds files that do not come from this device, it undoes nothing. Then check who has access to the folder. Maybe somebody already used the old emergency key on another device.

Are you sure that nobody did, and does the file come from you or from your sync client, such as a conflict copy? Then rename the unfinished folder or disconnect the drive. Delete nothing in it. The app can then no longer check the folder and offers **Undo without the check** (see below).

!!! warning "The app cannot check the unfinished folder"
    If the drive is not connected or your sync client is not running, the app cannot see whether another device already works with the club. It then undoes nothing at first. Restore the connection and click **Check again and undo**. Choose **Undo without the check** only if the folder is gone and nobody used the emergency key on another device.

## 4. Done

Next, [invite the others](personen-geraete.md#inviting-a-person).
