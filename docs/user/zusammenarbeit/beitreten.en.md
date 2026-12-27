---
routes:
  - /collaboration/join
---

# Joining a club

You were invited and received an **invite code** – in person or on the phone? Here's how to join.

![Join a club](../assets/screenshots/collaboration-join.png){ .screenshot }

## Before you start

- **Install** Open ClubManager and create your account during [first-run setup](../erste-schritte/einrichtung.md) (option: "Together with others – I have an invite").
- **Accept the folder share** you received from your club (Nextcloud, OneDrive, Dropbox, Google Drive …) and make sure the folder is synchronised to your computer.

## 1. Invite code

Type the 26-character code. Hyphens, spaces and upper/lower case don't matter. The code is valid for 7 days and works only once.

If the code has only 24 characters, the invite comes from an older app version. The person who invited you must first update Open ClubManager and give you a new invite.

## 2. Storage location

Choose the shared folder. Open ClubManager shows which club is in it.

!!! warning "Existing data on this device"
    If there is already club data on your device, it is **replaced** by the club's data. A backup is saved next to the database beforehand automatically. You have to agree to this explicitly. It is replaced only once your password, the folder and the invite code have been checked. If one of them is wrong, your data stays as it is.

    The backup (`…-vor-beitritt-…`) is in the folder of the database. It is **not encrypted** and contains your former member and bank data. Open ClubManager deletes it on the first start **after 30 days**. If you need it for longer, move it to another folder before that, ideally on an encrypted drive. If you no longer need it, delete it earlier. [More about this](../funktionen/einstellungen.md#copies-made-automatically)

## 3. Your name

Your name and the name of this device, so the others recognise you. Plus your password, which protects this device's key.

## 4. Safety code

First you see **"Waiting for the admin device"**. The device of the person who invited you must have seen your request once; for this both devices exchange one small file each through the shared folder. Depending on the sync app this takes a few seconds to minutes.

Then you see a **6-digit safety code**. Tell it to the person who invited you – in person or **on the phone**. You only get access once they enter it.

You can close Open ClubManager in the meantime. As soon as you are approved, you see "Welcome! You're in" and your role.

Wrong folder? **Cancel joining** withdraws your request – on this screen or under *Collaboration*. As long as no safety code is shown yet, trying again with the same code may still work. If the board sees "Several requests used the same invite code", you need a **new invite** – this can happen when their device had already seen your first request. Once the safety code is shown, a new attempt always needs a **new invite**.

!!! note "Your computer is in the device list twice?"
    Each time you join, your computer signs up as a new device. If it was in the club before, for example because you opened an old backup or an approved join was cancelled, it is in the list twice afterwards. So give it **another name** than before when you join, for example "Laptop new", so that nobody mixes up the entries. The old entry stays until a board device [removes it](personen-geraete.md#removing-a-device). It should do so only once everything is **completely in sync** there and on your computer.

!!! info "Why a safety code?"
    The code makes sure that it really is **you** who used the invite, and not someone who overheard the invite code and has access to the shared folder. It is made from random values of both devices that are revealed one after the other, so nobody can produce a matching code in advance. If the code does not match, the board rejects the request.

## If it doesn't work

| Message | What to do |
|---|---|
| "We don't know this invite code" | Check the code or ask for a new invite. If the invite was created just now, wait until your sync app has updated the folder and try again |
| "There is no club in this folder" | Check that you accepted the share and your sync app is running |
| "The invite has expired / was already used" | Ask for a new invite |
| "This device already belongs to a club" | A device can belong to only one club. You find your club under *Collaboration* |
| "This device was not admitted to the club" | The board rejected the request. Contact them; "Try again" lets you join anew |
| "This invitation comes from an older app version" | The person who invited you updates Open ClubManager and gives you a new invite |
| "This invitation needs a newer app version" | Update Open ClubManager on this device. If the message stays, check the code for typos |
| "Waiting for the admin device" does not go away | The sync app must run on both devices. The person who invited you opens *Collaboration* or clicks "Sync now" |
| "This join request comes from an older app version …" | The request was made before an update or before a backup was restored. Cancel the join and join again with a new invite |
| "Security warning: a foreign file for your join is in the shared folder …" | Someone else put a file for your join into the folder. Compare the code with extra care; if it does not match, cancel and ask for a new invite. Tell the board |
| "The club data on this device has already been cleared, but a later step failed …" | Your earlier data is not lost: it is in the backup the message names, in the folder of the database. Check that the shared folder can be reached and join again. If you do not want to join after all, get the data back from the backup: see [Getting your earlier data back](#getting-your-earlier-data-back) |

## Getting your earlier data back

If joining has already replaced or cleared the club data on this device, your earlier data is in the backup `…-vor-beitritt-….db` in the folder of the database. **It cannot be restored as it is:** [Restoring a backup](../funktionen/einstellungen.md#restoring-a-backup) accepts `.zip` files only.

**After the restore this device is no longer in the club:** the backup is from before joining and holds no club. The club does not learn about this. So settle this first:

- **The join request is still open:** choose **Cancel joining** first. After the restore this is no longer possible on this device, and the request would stay in the shared folder.
- **Joining was already confirmed:** the device stays in the club's device list and keeps getting keys until an administrator removes it under [People & devices](personen-geraete.md#removing-a-device). Ask the board to do so.

This is how you turn the backup into a file that can be restored:

1. Open the folder of the database. The settings show where it is, under [Database path](../funktionen/einstellungen.md#database-path).
2. **Copy** the backup to another folder: **not** to the shared folder and not to a cloud folder, best to an encrypted drive. The copy is **not encrypted**, and neither is the `.zip` file from step 4. The backup itself stays where it is, unchanged.
3. Rename the copy to `clubmanager.db`.
4. Pack `clubmanager.db` into a `.zip` file, in most file managers with a right click. The file must be directly in the `.zip` file, not in a subfolder.
5. Restore the `.zip` file in the settings as described under [Restoring a backup](../funktionen/einstellungen.md#restoring-a-backup), and restart Open ClubManager. That section also says what restoring replaces and what applies to collaboration. The device is no longer in the club afterwards (see above).
6. Once your data is right, delete the copy and the `.zip` file and empty the trash. Both are **not encrypted** and contain all member and bank data.
