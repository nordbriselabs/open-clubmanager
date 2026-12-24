# Updates and backups

This page sums up how Open ClubManager protects your data during updates, where the backups are and what you can do if something goes wrong. The details are under [Settings & backup](../funktionen/einstellungen.md#backup) and [Updates & database versions](updates.md).

## Which backups exist

| Backup | Who creates it? | Where is it? | How long does it stay? |
|---|---|---|---|
| **Your own backup**, e.g. `clubmanager-backup-2026-12-15.zip` | you, with **Back up now** in the [settings](../funktionen/einstellungen.md#creating-a-backup) | where Open ClubManager saves downloads (usually the "Downloads" folder); keep it in another place afterwards | until you delete it |
| **Copy before an update**, e.g. `clubmanager.pre-migration-v00017-20261215-101500.123.db` | Open ClubManager, automatically on the first start after an update that changes the database | in the same folder as the database file | the newest per version, for the three most recent versions ([details](../funktionen/einstellungen.md#automatic-backup-on-updates)) |
| **Copy before a restore**, e.g. `clubmanager.pre-restore-20261215-101500.123.db` | Open ClubManager, automatically when you restore a backup | in the same folder as the database file | only the newest, at most 30 days ([details](../funktionen/einstellungen.md#copies-made-automatically)) |

You see the folder of the database file in the [settings](../funktionen/einstellungen.md#database-path) under **Database Path**. If your database is not called `clubmanager.db`, the names of the copies start with the name of your database.

!!! warning "Every backup contains all data"
    Backups and copies are **not encrypted**. They contain all member and bank data, including people you have since deleted in the app. Keep them protected and delete copies you no longer need.

The automatic copies are on the same disk as the database. If the computer breaks or gets lost, they are gone too. So they **do not replace a backup of your own in another place**.

## Automatic backup before updates

If an update changes the database, a [database migration](updates.md#what-happens-on-first-start) runs on the first start. Before that, Open ClubManager automatically saves a copy of the database:

- The copy is in the **same folder as the database file**. Its name contains the database version before the update (e.g. `v00017`) and the date and time in UTC. If the name is taken, a number like `-1` follows.
- Open ClubManager **checks the copy** and fully writes it to disk **before** the database is changed.
- If the copy cannot be created, for example because the disk is full or write permission in the folder is missing, the database is **not changed**. Open ClubManager then does not load your data, and the pages of the app only show loading errors. Free up space or check the permissions and start again.
- If an update does not change the database, or the database is brand new and still empty, no copy is made.
- After a **successful** update, older copies are deleted: of each database version only the newest copy is kept, and only for the three most recent versions; the copy just made always stays. If an update fails, nothing is deleted. Only copies with exactly this name pattern are deleted; to keep one longer, copy it to another place. [Details](../funktionen/einstellungen.md#automatic-backup-on-updates).
- Once you have checked after the update that everything is right and have made a backup of your own, you can also delete the copies yourself.

More on this: [Automatic backup on updates](../funktionen/einstellungen.md#automatic-backup-on-updates).

## Going back to a backup

Going back always means **restoring a backup in the app** (see [Restoring in the app](#restoring-in-the-app)). Everything you changed after the state of the backup is lost – except with [collaboration](#going-back-collaboration), where changes already shared come back. The current database is kept as a copy before the restore.

### From your own backup (`.zip`)

Restore the `.zip` file in the [settings](../funktionen/einstellungen.md#restoring-a-backup). If it comes from a newer version of Open ClubManager than the installed one, the app refuses it; update first.

### From the copy before an update

This takes you back to the state right before the update, for example because you want to return to the old version:

1. If you want to return to the old version, install **the version you had before the update**. If it shows the [notice "Please update Open ClubManager"](#newer-version-notice) on start, click **Go to settings** there. Older versions do not know this notice yet and may open the database anyway; then open the settings right away and do not work in the app before. If you stay on the new version, just open the settings.
2. Copy the file `….pre-migration-v….db` from the database folder to another place, for example your desktop. Leave the original where it is.
3. Rename the copy to `clubmanager.db`. On Windows, first turn on **File name extensions** under **View** in File Explorer, otherwise the file ends up as `clubmanager.db.db`. Then pack it into a `.zip` file (Windows: right-click → **Send to → Compressed (zipped) folder**; macOS: right-click → **Compress**).
4. Under **Data Backup**, click **Select backup file (.zip)**, choose the `.zip` file, click **Restore backup** and confirm.
5. **Restart Open ClubManager.**

If you stay on the new version, the restored database is brought up to date again already when restoring; this creates another copy before the update. It replaces the previous copy of the same version, which is deleted once the restore has worked; that is why you copy the file to another place in step 2. Delete the `.zip` file and the copy on your desktop once everything is right.

<a id="going-back-collaboration"></a>

!!! note "With collaboration"
    A restore only resets the club data to the state of the backup, not the exchange with the other devices. What exactly happens and when syncing stays blocked is described under [Restoring a backup](../funktionen/einstellungen.md#restoring-a-backup).

    **Changes already shared appear again.** With the next sync, your computer fetches all changes shared since the backup from the shared folder: those of the others and your own. Only changes your computer had not shared yet are lost. So restoring a backup does not undo shared changes; correct them in the app instead.

    If a file with your changes is missing in the shared folder, your computer tries again with every sync. As long as your own changes in an area are missing, you cannot admit a device from this computer that may see this area. Wait until the folder is completely synchronized, or bring the file back from the bin or version history of your cloud service.

    **After restoring, synchronize completely before you remove a device.** Until then your computer only knows the changes of the others that are in the backup. If you remove a device before that, its newer changes are lost for everyone. The app [warns about this](../zusammenarbeit/personen-geraete.md#this-computer-does-not-know-all-changes). This also applies if you restored the backup because of wrong changes from that very device.

## The "newer version" notice { #newer-version-notice }

Open ClubManager shows the notice **"Please update Open ClubManager"** when the database has already been opened and changed by a **newer** version, for example because you installed an older version or brought the database over from a computer that was already updated.

What it means:

- The installed version cannot read the database. To keep anything from breaking, it **does not open the database and does not change it**. Your data is safe.
- **Solution:** install the latest version and restart Open ClubManager.
- If you want to stay on the older version, click **Go to settings**. There you can choose another database or restore a backup that fits this version, such as the [copy before the update](#from-the-copy-before-an-update).

The same check applies when restoring: Open ClubManager refuses a backup from a newer version with the message "The backup comes from a newer version of Open ClubManager", and your current data stays unchanged. If you choose a database from a newer version under **Database Path**, the current database stays open.

More on this: [Notice "Please update Open ClubManager"](updates.md#notice-please-update-open-clubmanager).

## Restoring in the app

You restore a backup in the [settings](../funktionen/einstellungen.md#restoring-a-backup) under **Data Backup**: choose the file, **Restore backup**, confirm, restart Open ClubManager. The app protects you like this:

- **Check first:** the backup must contain an undamaged Open ClubManager database and must not come from a newer version. Otherwise a message appears and nothing is restored.
- **Copy of the current database:** before switching, Open ClubManager saves a copy of the previous database in the same folder. After the restore, the app shows where it is and when it will be deleted. If the copy cannot be created, for example because the disk is full, nothing is restored.
- **Errors along the way:** if the restore fails, the previous database stays active. If a collaboration sync is running at that moment, nothing is restored either; try again later.

With each of these messages, your current data stays unchanged.

## If something goes wrong

- **Delete nothing.** Neither the database file nor backups or automatic copies, until everything works again and you have checked the data.
- **Loading errors on the first start after an update:** if every page only shows loading errors, the copy before the update may not have been created. The database is then unchanged. Check free disk space and write permission in the database folder and start again.
- **The app does not start at all after the update or shows another database error:** keep your last backup and the copy before the update ready and report the error in the [issue tracker](https://github.com/nordbriselabs/open-clubmanager/issues), without real member data.
- **After going back:** spot-check (number of members, some bank details) and then make a new backup of your own.
