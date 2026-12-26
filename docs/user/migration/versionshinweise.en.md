# Release notes

Normally an update needs [no manual steps](updates.md): the database is adjusted automatically on start.

If a version **exceptionally** needs a manual step (e.g. because an export format changes, a setting has to be set again, or with collaboration all devices must update at the same time), you'll find instructions here.

## Next version – backups made before joining get a time limit

**Affects:** only devices on which existing data was replaced when joining a club or with the emergency key, or on which an unfinished club was undone
**Effort:** about 5 minutes

### What changes?

Before a club replaces the data on your device, Open ClubManager writes a backup into the folder of the database (`<name>-vor-beitritt-<date>-<time>.db`), and before undoing an unfinished club one with `-vor-neuanlegen-` in its name. It is **not encrypted** and until now stayed for good. From this version on, it is deleted after 30 days (see [Settings](../funktionen/einstellungen.md#copies-made-automatically)).

**The first start after the update does not delete existing backups**, even if they are old. It renames them: they get the current date, and only then do the 30 days begin. If two databases lie next to each other whose names differ only in the ending, they stay [without a time limit](../funktionen/einstellungen.md#copies-made-automatically). On Linux and macOS, only your user account can read them after that, too.

### Before the update

1. Create a backup (Settings → Back up now).
2. If one of these backups holds data you still need, move it to another folder, ideally on an encrypted drive. Open ClubManager deletes nothing there. You can still do this in the 30 days after the update.

### After the update

1. Nothing to do. If you no longer need the backups, delete them yourself.

### Collaboration

The devices do not have to be updated at the same time. If a recovery with the emergency key is interrupted on a device or its sync is blocked, Open ClubManager deletes none of these backups there until that is solved.

### Back to the old version

Install the older version and restore the backup made before the update.
Changes since the update are lost. The older version does not delete these backups. Those already deleted do not come back.

## Next version – bank details only for Administrator and Treasurer

**Affects:** clubs in which accounts with the role "Secretary", "Trainer" or "Read Only" use the program
**Effort:** about 5 minutes

### What changes?

Until now, the member management showed the members' bank details to every account if the device was allowed to see them. Without collaboration, that was always the case. From this version on, only **Administrator** and **Treasurer** see and change them. When another account saves a member, the bank details stay unchanged. Only these two roles can now switch on the [shared bank details](../funktionen/haushalte.md#shared-bank-details) of a household, too. The [data export](../funktionen/mitglieder.md#data-export-gdpr) contains bank details too. Only an **Administrator** can create it now, no longer the secretary.

### Before the update

1. Create a backup (Settings → Back up now).

### After the update

1. If the secretary maintains the bank details in your club, hand this over to the treasurer. Or an administrator gives the account the right [role](../erste-schritte/rollen.md) in the [user management](../funktionen/benutzer.md).
2. Check whether people without these roles still have exported member lists with bank details, and delete them. The update does not change files that were already exported.

### Collaboration

The devices do not have to be updated at the same time. On a device with the old version, however, all accounts still see the bank details if the device may. So update these devices soon.

### Back to the old version

Install the older version and restore the backup made before the update.
Changes since the update are lost. After that, all accounts see the bank details again.

## Next version – question mark in the database path

**Affects:** only Linux and macOS, and only if a folder or file name in the database path contains a question mark
**Effort:** about 5 minutes

### What changes?

Earlier versions cut the path off at the first question mark. For `/home/max/Club?/club.db` the database was therefore in the file `/home/max/Club`, and after a restart usually no database was open. From this version on, Open ClubManager uses exactly the path in the settings. If there is still a database under the shortened name, it opens none and creates no new one, so that your data does not seem to be lost. It moves and deletes nothing by itself.

### Before the update

1. Create a backup (Settings → Back up now). If no database is open after a restart, first enter the previous database path again **unchanged** and click **Save**. Check that you can see your data before you create the backup.

### After the update

1. No database is open. If you try to save the path in the settings, only "Failed to save settings!" appears. Do not set anything up again and do not set another path. Your database is the file whose path ends **before the first question mark**: for `/home/max/Club?/club.db` that is `/home/max/Club`, for `/home/max/Club/club?.db` it is the file `/home/max/Club/club`. It usually has no file extension. If there is no file there, this section is not the cause; do not move anything then.
2. Close Open ClubManager.
3. If there already is a file at the path in the settings, move it to another folder, together with the files of the same name ending in `-wal`, `-shm` and `-journal`. Delete it only once everything is correct.
4. Move the file that was found to the path in the settings, in the example `/home/max/Club` to `/home/max/Club?/club.db`. If there are files of the same name ending in `-wal`, `-shm` or `-journal` next to it, move them too: `/home/max/Club-wal` to `/home/max/Club?/club.db-wal`. The `-wal` file can hold your latest changes.
5. Start Open ClubManager and check that all data is there.

### Collaboration

The devices do not have to update at the same time.

### Back to the old version

Close Open ClubManager and move the database to a path without a question mark, together with the files of the same name ending in `-wal`, `-shm` and `-journal` and the subfolder `keys`. Then install the older version, set this path and restore the backup made before the update. Changes since the update are lost.

## Next version – the database path is a symbolic link

**Affects:** only if the database path in the settings is or was a symbolic link, for example to an encrypted drive
**Effort:** about 10 minutes

### What changes?

When restoring a backup, earlier versions replaced the link with the restored database. The previous database stayed where the link pointed: **not encrypted** and without a time limit. From this version on, the link is kept and the database at its target is replaced (see [Settings](../funktionen/einstellungen.md#copies-made-automatically)). Open ClubManager does not delete old files at the former target by itself, because it cannot know whom they belong to.

**Windows:** Until now, the latest changes were often in a file ending in `-wal` next to the link there. On the first start, the new version takes them over into the database. Links as the database path have **not been tested on a real Windows system**, nor with drives mounted in a folder or network drives. So back up before the update and check your latest entries after it.

### Before the update

1. Create a backup (Settings → Back up now). Note what you entered last.

### After the update

1. Check that your latest entries are there. If something is missing or the database does not open, do not enter anything new and do not set another database path. Do not delete anything, above all no file ending in `-wal`. Then do this:
    1. Close Open ClubManager. Copy the folder with the link and the folder with the database to an encrypted drive. The copies contain member and bank data and are **not encrypted** themselves.
    2. Only then go back to the old version, as described below in the section "Back to the old version". You may not be able to restore a backup in the new version either: if a `-wal` file next to the link does not fit the database, it refuses to.
    3. Once all data is back, delete the two copies.

You only need the following steps if you have restored a backup with an earlier version before:

1. Look in the folder the link used to point to. If there is still an old database, it holds member and bank data.
2. Check in the settings which database Open ClubManager uses, and whether there is still a link at that path. If it points to the file you found, that file is **your current database: do not delete it.** There is nothing to do then.
3. If there is no longer a link at the path in the settings, but the database itself, the file at the former target is an old state. First check that all data is there in Open ClubManager. If you no longer need the old state, delete it together with the files of the same name ending in `-wal`, `-shm` and `-journal`.
4. In this case your current database may no longer be on the encrypted drive. If you want it back there, close Open ClubManager, move the database there together with the files of the same name ending in `-wal`, `-shm` and `-journal`, and create the link again. If there is already a file with the same name, do not overwrite it, but give all moved files the same new name before the ending (e.g. `club.db` and `club.db-wal`). Leave the subfolder `keys` where it is.

### Collaboration

The devices do not have to update at the same time.

### Back to the old version

Install the older version and restore the backup made before the update.
Changes since the update are lost. The older version replaces the link with the database again when it restores the backup.

**Windows:** Close Open ClubManager before you go back. If there is still a file ending in `-wal` next to the database at the target of the link after that, it can hold your latest changes. The older version looks for it only next to the link and does not see it. Do not move or delete it. This is how the changes get into the database:

1. Start the new version once more. Do **not** sign in and do not enter anything, because signing in alone writes to the `-wal` file again. Wait for about a minute and close Open ClubManager.
2. Check the size of the `-wal` file. If it has **0 bytes** or no longer exists, all changes are in the database. An empty file can stay where it is.
3. If it is larger, repeat steps 1 and 2. If it stays larger after several attempts, do not go back, and keep the database and the `-wal` file.

## Next version – give roles only on updated board devices

**Affects:** collaboration only. Step 1 after the update only concerns clubs with several board devices, step 2 also clubs with just one
**Effort:** about 5 minutes per board device

### What changes?

With a modified app a device can prepare changes it isn't allowed to make yet. If it later got a role with more permissions, they became valid until now. From this version on, the larger role starts a new key for the areas concerned. What was prepared before does not count then. All existing data stays readable.

### Before the update

1. Create a backup (Settings → Back up now).

### After the update

1. **Update all board devices first.** From now on, change roles and remove devices only there. If a board device with an older version gives a larger role, prepared changes still become valid, on all devices. This can't be repaired afterwards. When removing a device, an older version can also still use a key from before the larger role.
2. The new version doesn't protect larger roles you gave **before** this update. The app can't tell prepared changes from permitted ones. If you no longer trust a person who got such a role, check the areas they can edit with it.

### Collaboration

The other devices don't have to update at the same time. Devices with an older version can handle the new keys and get them as they did before when a device was removed.

If there are [several device lists](../zusammenarbeit/notfallschluessel.md#several-device-lists-data-exchange-has-stopped) and a device got a larger role in one of them, more changes than before no longer count after the decision with the emergency key: those that were sent under the list you didn't choose. After the decision, the device they were made on sends them again by itself with the next sync, if it may edit the area in the chosen list. If it no longer may, **they exist only on this device** until it gets the permission back. In rare cases the app can't send them again yet, for example if a file of the device is missing from the folder. If the device is lost then, they are gone. So agree with each other before two board devices change roles or devices, and back up such a device.

After such a decision, update the board devices first, and install the new version on new devices right away. A device with an older version stops at the changes that no longer count, and gets the ones sent again only after its update.

### Back to the old version

Install the older version and restore the backup from before the update.
Changes since the update are lost.

## Next version – new keys after an interrupted change, update all devices

**Affects:** collaboration only
**Effort:** about 5 minutes per device

### What changes?

If changing a role or adding a device stops halfway, the keys for the device can already be in the shared folder. If it then got a smaller role, until now it could go on reading new data it isn't allowed to see. From this version on, the next change of roles or devices starts a new key for these areas. What was written until then stays readable for the device.

### Before the update

1. Create a backup (Settings → Back up now).

### After the update

1. **Update all board devices first, then all other devices.** On devices with an older version, syncing can stop after a new key. It goes on after the update, and nothing is lost.
2. Has such a change ever been interrupted in your club? Then change a role or add a device on the **same** board device. If the keys are still in the folder, that starts a new one. The app has no record of interruptions before this update. If you still have a suspicion, remove a device that may see the area and add it again: that always starts new keys.
3. If such a change is interrupted from now on, the app names the device and the areas: [what to do then](../zusammenarbeit/personen-geraete.md#warning-a-device-may-be-able-to-read-too-much).

### Collaboration

The devices don't have to update at the same time. A board device with an older version doesn't protect against this case when it gives roles.

### Back to the old version

Install the older version and restore the backup from before the update.
Changes since the update are lost.

## Next version – several device lists stop data exchange

**Affects:** collaboration only, and only clubs in which two board devices once changed devices or roles independently of each other, or that took access or permissions away from a device
**Effort:** about 10 minutes, you need the emergency key

### What changes?

If two board devices changed independently who has access, there are two device lists. Earlier versions silently settled on one of them. That could be the wrong one, for example the list of a removed device. From this version on, data exchange stops in this case until someone has chosen the right list with the [emergency key](../zusammenarbeit/notfallschluessel.md#several-device-lists-data-exchange-has-stopped).

This also applies if it happened in your club earlier: data exchange then stops after the update until the emergency key was used once. Until then every device keeps working with its data and keeps its changes. If a device is removed or has fewer permissions in the chosen list, the others afterwards don't take over its changes, or only some of them.

### Before the update

1. Create a backup (Settings → Back up now).
2. Check where the emergency key is kept. Without it, stopped data exchange cannot be started again.
3. Update all board devices first. Don't change any roles until then: an older version still reduces a role without removing the device.

### After the update

1. If the app shows "Data exchange has stopped because there are several device lists", follow the [instructions for the emergency key](../zusammenarbeit/notfallschluessel.md#several-device-lists-data-exchange-has-stopped). Otherwise there is nothing to do.
2. If you removed a device earlier that ever had the board role: if you no longer trust the person or the device is gone, first check that it can no longer reach the folder. Then [use the emergency key once more](../zusammenarbeit/notfallschluessel.md#after-removing-a-board-device).
3. If you gave a device a role with fewer permissions earlier, for example took the board role away from it: with a modified app it can go on using its old permissions. If you no longer trust the person, remove it. Always keep to [the order described](../zusammenarbeit/personen-geraete.md#was-the-role-already-reduced-earlier), also if you remove such a device later for another reason. Otherwise data is lost. Then check all areas the device could edit **earlier**: changes it wasn't allowed to make can have become valid there. If you gave it a role with an older version before the removal, check all areas of that role. With the board role that is all of them, including members, contact details and inventory. From this version on, the app no longer changes a role if the device could then edit less. It also warns before removing such a device loses changes. Board devices with an older version don't warn.
4. From now on, remove devices only from updated board devices. From this version on, the app also warns if your computer [does not know all changes of the device](../zusammenarbeit/personen-geraete.md#this-computer-does-not-know-all-changes), for example right after the emergency key or after restoring a backup. Older versions remove it without a warning, and the unknown changes are lost for everyone. Synchronize completely there before you remove a device. This also applies if you restored a backup on your device before this update and have not synchronized since: the app cannot warn you then.

### Collaboration

The devices don't have to update at the same time, but should do so soon. If a key file in the folder is in the way, updated devices skip a key number when a device is removed. After that, a board device with an older version may not be able to admit new devices with read access until it is updated itself. The rest of the sync goes on.

### Back to the old version

Install the older version and restore the backup from before the update.
Changes since the update are lost. The older version does not stop when there are several device lists.

## Next version – safer joining, update all board devices first

**Affects:** collaboration only, and only while someone is invited or joining
**Effort:** about 5 minutes

### What changes?

The safety code when joining is now computed from random values of both devices, so nobody with an intercepted invite code can produce a matching code (see [Joining a club](../zusammenarbeit/beitreten.md)). For this the invite code now has 26 instead of 24 characters, and before the safety code both devices exchange one small file each through the shared folder. Invites and join requests of the old version no longer work. You pass the invite code on only in person or on the phone; Open ClubManager no longer offers an e-mail text.

Devices that have already joined are not affected: they keep syncing as before and do not have to join again.

### Before the update

1. Create a backup (Settings → Back up now).
2. If possible: approve or reject open join requests first.

### After the update

1. **Update all devices with the board role first**, and only then invite new people.
2. Open invites of the old version are shown as **outdated** in *Collaboration → Invites*. Create a new invite if needed.
3. If a device was still waiting to be admitted during the update, it shows "This join request comes from an older app version …". **Cancel joining** there and join again with a new invite from an updated board device.
4. An updated board device shows requests of old app versions with "This request comes from an older app version" and offers only to reject them. The person updates their app and joins again.

### Collaboration

Devices that have already joined keep working as before, whatever their version. For a join, both the inviting board device **and** the new device need the new version: a new device does not accept a 24-character code of an old board device, and an updated board device does not approve a request of an old app. As long as a board device still runs the old version, it creates invites with the old, weaker safety code – so update all board devices first.

When a backup is restored, all open invites count as outdated afterwards, and a device that was joining stops its join. Create a new invite then.

### Back to the old version

Install the older version and restore the backup from before the update.
Changes since the update are lost. Invites of the new version do not work with the old version.

## Next version – new fields for members, tasks and groups, update all devices

**Affects:** collaboration only (several devices)
**Effort:** about 5 minutes per device

### What changes?

- A member's gender can now be recorded (female, male, diverse or "Not stated"). Existing members have "Not stated".
- A task can now be linked to the event it prepares (see [Tasks](../funktionen/aufgaben.md#tasks-for-an-event)). Existing tasks have no linked event.
- For each group you can now require at least one person with a valid qualification (see [Qualifications](../funktionen/qualifikationen.md#minimum-qualification-per-group)).
- New event category "General meeting" with period of notice and agenda (see [General meeting](../funktionen/mitgliederversammlung.md)). A device with the old version only sees such events after its update.
- Every general meeting now has a minimum voting age and a voting roll to sign (see [General meeting](../funktionen/mitgliederversammlung.md#voting-rights-and-voting-roll)). Existing meetings have the minimum age 16.
- The general meeting page now shows whether the meeting has a quorum and records attendance right there (see [General meeting](../funktionen/mitgliederversammlung.md#attendance-and-quorum)). Existing meetings have no quorum set.
- Resolutions with yes, no and abstention votes can now be recorded for each agenda item (see [General meeting](../funktionen/mitgliederversammlung.md#resolutions-and-voting-results)). A device with the old version only sees them after its update.
- A task can now be linked to the inventory item it is about, for example a repair or inspection (see [Tasks](../funktionen/aufgaben.md#tasks-for-an-inventory-item)). Existing tasks have no linked item. A device whose role may not see the inventory only shows that an item is linked, not which one.
- A resolution can now be marked as an election and, after explicit confirmation, assigned to the member as club office (see [General meeting](../funktionen/mitgliederversammlung.md#take-over-elections-as-club-office)). Existing resolutions are no elections.

For this, the format of the change files has changed: a device with the old version cannot take over changes from devices that are already updated until it is updated itself. **For sync to keep working for everyone, all board devices must be updated.**

### Before the update

1. Create a backup (Settings → Back up now).

### After the update

1. Update all other devices of the club as well, preferably on the same day.

### Collaboration

The devices don't have to be updated at the same time, and no changes are lost. A device with the old version keeps working with its data, and its changes reach the updated devices. It holds back the changes of the updated devices, though, until it is updated itself; after that it takes them over automatically at the next sync.

### Back to the old version

Install the older version and restore the backup made before the update.
Changes made since the update are lost.

## Next version – copies made before restoring are cleaned up

**Affects:** everyone who has restored a backup before or took over a database from a very old version
**Effort:** about 5 minutes

### What changes?

When you restore a backup, Open ClubManager keeps a copy of the previous database (`<name>.pre-restore-<date>-<time>.db` in the folder of the database). Until now these copies stayed forever. From this version on, only the newest copy is kept, and it is deleted after 30 days (see [Settings](../funktionen/einstellungen.md#copies-made-automatically)). The same applies to the files of a restore that was cut off (`.restore-old-`, `.restore-failed-`) and to the copy of a database from a very old version (`.pre-uuid-`). Already on the **first start after the update**, existing copies older than 30 days are deleted, except while sync is blocked after a restore. Copies made before updates (`.pre-migration-`) are kept.

After a restore that was cut off, there can also be a file next to your database whose name ends in `.restore-old`, **without** date and time. It holds the database from before the restore. On the first start after the update it gets the date and time of that start, and it is deleted 30 days later.

### Before the update

1. Create a backup (Settings → Back up now).
2. Look in the folder of the database for files whose name contains `.pre-restore-`, `.restore-old-`, `.restore-failed-` or `.pre-uuid-`. If you want to keep one of them, move it together with the files of the same name ending in `-wal`, `-shm` and `-journal` to another folder. Open ClubManager deletes nothing there. Only move a file with `.restore-old` without date and time if your database itself (e.g. `clubmanager.db`) is next to it. If it is missing, the file is your database, and Open ClubManager brings it back on start.

### After the update

1. Nothing to do. Copies you moved are kept.

### Collaboration

The devices do not have to update at the same time. While sync is blocked after a restore, Open ClubManager deletes no copy until the block is lifted.

### Back to the old version

Install the older version and restore the backup made before the update.
Changes since the update are lost. Copies that were already deleted do not come back.

The full list of changes in each version is on the [releases page](https://github.com/nordbriselabs/open-clubmanager/releases).

<!--
Add new entries at the top, in both versionshinweise.md (German) and this file.
Template: docs/templates/migration-guide.md
-->
