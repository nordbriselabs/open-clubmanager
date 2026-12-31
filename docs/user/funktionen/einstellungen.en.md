---
routes:
  - /settings
---

# Settings & backup

![Settings](../assets/screenshots/settings.png){ .screenshot }

## Database path

Shows which database file Open ClubManager uses. You can switch to another file here, e.g. after [moving to a new computer](../migration/neuer-computer.md). Open ClubManager checks whether the path is a valid database or whether one can be created there.

**Database not found:** If there is no file at the path in the settings, for example because the drive with the database is not connected, Open ClubManager creates nothing by itself. After you log in, the message **Database not found** appears. Connect the drive and restart Open ClubManager.

If in this state you click **Save** without changing the database path, or [restore a backup](#restoring-a-backup), Open ClubManager asks first (**Database not found: continue anyway?**). Until you confirm, nothing is created. Only confirm if the file is really lost. If the folder belongs to a drive that is not connected, the data is otherwise on another disk, possibly unencrypted. As soon as the drive is connected again, it hides this file: you see the old database again, and everything you entered in the meantime seems to be gone. If in doubt, click **Abort**.

During the first-time setup and when you switch to another path, Open ClubManager does not ask.

While a sync of the [collaboration](../zusammenarbeit/index.md) is running, the switch waits until it is done. If the sync does not end within 30 seconds (for example because the shared folder is not reachable), the database is not switched and the previous one stays active; try again later.

With collaboration, this applies to the switch:

- **Older copy of the same database:** Afterwards the data (members, fees and so on) is that of the copy at first; with the next sync, all changes shared since come back, your own too. The switch does not turn the sync back: Open ClubManager takes the state of roles and devices, the number of changes you have already shared, used invites and the keys over into the copy. Invites that were still open no longer work. The previous file is not changed. Leave the copy in the folder of the previous database: its subfolder `keys` holds the keys of your device, and without them it cannot sync.
- **Sync completely first, and only then remove devices.** Until then your computer may not know all changes of the others, and the **Remove device** dialog [warns you](../zusammenarbeit/personen-geraete.md#this-computer-does-not-know-all-changes). This warning comes after every switch to another file with a club.
- **Sync blocked:** If the state of the copy cannot be safely matched with the previous database, nothing is shared from the copy, and a notice appears at the top. Then choose the previous file again.
- **Switch refused:** If sync is already blocked in the previous database, for example [after restoring a backup](#restoring-a-backup), and the chosen file cannot be safely matched with it, Open ClubManager does not switch. The chosen file is not blocked by this. Lift the block of the previous database first and switch only then. Switching to a file that is already blocked can also be refused, if it knows a sync state that would otherwise be lost. Then sync completely first and try again.
- **Another club or a new file:** The switch takes nothing from one file into the other.
- **Switch directly** to the copy, not by way of another file, and do not replace the database file outside the app. Otherwise Open ClubManager cannot take the state over, and your next changes may not reach the others.

**Replacing the database by hand:** It is best to [restore a backup in the app](#restoring-a-backup) instead of putting the file at the database path yourself. If you have to do it by hand, close Open ClubManager first. Then move the **previous** database **together with** its files ending in `-wal`, `-shm` and `-journal`, as far as they exist, to another folder. If one of them stays, it can damage the new database. Delete nothing, and use a folder on an encrypted drive, not the shared folder or another cloud folder: the files can contain member and bank data in plain text.

### Empty database file with a journal

There can be journal files next to a database. They are named after the database and end in `-wal`, `-shm` or `-journal`. They can hold the latest changes before these reach the database.

If the database file is **empty** (0 bytes) or missing while such a journal file is still next to it, Open ClubManager cannot tell what that file belongs to. It could be the last trace of your club data. So Open ClubManager **creates no database there and restores no backup**, not even after a confirmation. It shows a message and changes nothing. This applies to every database path you choose, also during the first-time setup.

If the database is normally on a drive that is not connected right now, connect it first and restart Open ClubManager. If the folder of the database also contains a file `clubmanager.db.restore-old` (with no further ending), follow the steps under [Copies made automatically](#copies-made-automatically) instead: it is your previous database. Otherwise do this:

1. Close Open ClubManager.
2. Copy **all** files of the folder to an encrypted drive, not to the shared folder or another cloud folder. The copies can contain member and bank data, are **not encrypted** themselves and are not deleted automatically.
3. Move the empty `clubmanager.db`, if it is there, **together with** its journal files to another folder: `clubmanager.db-wal`, `clubmanager.db-shm` and `clubmanager.db-journal`, and also `clubmanager.db.restore-old-wal` and `clubmanager.db.restore-old-journal`, as far as they exist. The journal files can contain member and bank data in plain text: use a folder on an encrypted drive, not the shared folder or another cloud folder. Delete none of the files. All other files and the folder `keys` stay where they are.
4. If the database path is a symbolic link, the files are in the folder it points to. Look next to the link as well: if there is a file with its name and the ending `-wal` or `-journal`, copy and move it in the same way, again only to an encrypted drive. The link itself stays.
5. Start Open ClubManager and [restore your backup](#restoring-a-backup). Open ClubManager asks, because there is no file at the database path any more. Click **Restore here anyway**.
    - **No `.zip` backup?** Check whether there is still a [copy made automatically](#copies-made-automatically) in the folder. Copy it, rename the copy to `clubmanager.db`, put it into a `.zip` file and restore that, as described under [Restoring a backup](#restoring-a-backup). Do this on an encrypted drive.
    - **With [collaboration](../zusammenarbeit/index.md),** do **not set such a copy as the database path**. Without the previous database, Open ClubManager then cannot tell that the copy has an older sync state, and blocks nothing: your next changes may not reach the others.
    - If the backup or copy you restore is from the time of the collaboration, **sync is blocked afterwards**, because the previous database is missing to check the sync state against. You can go on working locally, but nothing is shared.
6. Check that everything is there, and enter what is missing by hand. Keep the copies and the files you moved until you are sure that nothing is missing. Only then delete them and empty the trash.

Data can usually not be recovered from a journal file **alone**, and Open ClubManager has no function for it. So do not rely on it.

## Language

German, English or French. The setting applies to this device.

## Printouts

Club name, logo, accent colour, font, footer and page numbers of the PDFs are set in the [print template](druckvorlage.md). Click **Open print template**. The former **club name for printouts** is now part of it.

## SEPA direct debit

Only visible to administrators and treasurers. Here you enter the details for [collecting fees by direct debit](finanzen.md#direct-debit-sepa):

- **Club name (creditor)**
- **Creditor identifier**, issued by your national bank, e.g. `DE98ZZZ09999999999`
- **IBAN of the club account** and optionally the **BIC** (not needed for domestic payments)
- **Remittance template**, with placeholders that are replaced by the member's and fee's data in each run

Saving changes only the fields you edited. If the data could not be loaded, a message with **Try again** appears instead of the fields.

## Donation receipts

Only visible to administrators and treasurers. Here you enter the details for [donation receipts](finanzen.md#donation-receipts) after the official template:

- **club name and address**, **tax office** and **tax number**
- **kind of notice** (exemption notice or annex to the corporate tax assessment, or assessment under § 60a AO), its **date** and, for an exemption notice, the **last assessment period**
- **privileged purposes** as in the notice
- **place** and **signatory** for the signature line
- whether **membership fees are tax-deductible** (not for sports clubs)

If the notice is older than 5 years (assessment under § 60a AO: 3 years), a warning appears.

Saving changes only the fields you edited. If the details could not be loaded, a message with **Try again** appears instead of the fields.

## Collaboration

A short status of [collaboration](../zusammenarbeit/index.md) and a link to its settings.

## Backup

!!! danger "You are responsible for backups"
    Open ClubManager only stores the data on your computer. If the disk fails or the laptop is stolen and there is no backup, the data is gone. With collaboration the other devices also have the data, but that still doesn't replace a backup.

### Creating a backup

Click **Back up now**. Open ClubManager creates a `.zip` file with the complete database. Below the button you see when the last backup was made.

Recommendations:

- back up **regularly**, e.g. monthly and before every update
- keep the backup **in another place** (USB stick, external drive, encrypted cloud storage)
- **protect** the backup: it contains all member and bank data

### Automatic backup on updates

If an update changes the database, Open ClubManager first saves a copy of the database in the same folder on the first start, e.g. `clubmanager.pre-migration-v00017-20261215-101500.123.db` (schema version and time in UTC with milliseconds; if the name is taken, a number like `-1` follows). The copy is checked and fully written to disk before the database is changed. While it is being created, its name ends in `.tmp`. If it cannot be created, for example because the disk is full or write permission is missing, the database stays unchanged and Open ClubManager reports an error.

The copies contain all member and bank data, also of people you have deleted in the app since. So that they do not pile up, Open ClubManager cleans up after a **successful** update:

- Of each database version (the number after `v` in the name) only the **newest copy** is kept, and only for the **three most recent versions**. The copy just made before the update always stays, even if the computer's clock was set back.
- Older copies are deleted, together with the files of the same name ending in `-wal`, `-shm` or `-journal`.
- **If an update fails**, nothing is deleted. Even if it fails on several starts in a row, the copy from before the update is kept that way.
- **Restoring a backup** from an older version also makes a copy before the update. Older copies are cleaned up only once the restore has worked. If it fails and the previous database stays in use, no older copy is deleted.
- If you want to open one of these copies as your database (via the database path), **copy it to another place or give it another name first**. If you open it under its name in the same folder, it can be deleted on the next successful update of the original database. With collaboration, give it another name in the same folder; [Database path](#database-path) says what happens to the sync.
- Only files in the folder of the database whose name is built exactly as above are deleted. Files ending in `.tmp`, the copies made before a restore (`.pre-restore-`), copies with `.pre-uuid-`, copies of other databases and your own copies are left alone. To keep a copy longer, copy it to another place or give it another name.
- If a copy cannot be deleted, Open ClubManager still starts; the other old copies are deleted, and the next successful update tries again.

If you no longer need a copy, you can also delete it yourself earlier. They do not replace a backup of your own in another place.

If creating a copy is cut off, for example by a crash or power failure, a file ending in `.tmp` can be left over (perhaps with files of the same name ending in `-wal`, `-shm` or `-journal`). It is **not encrypted** and can contain all member and bank data. Open ClubManager takes care of it itself **on the next start**, even if no new copy is made then or the disk is full: if the database was not changed since, the `.tmp` file is deleted, because the database then holds everything it holds. If the database was changed since, the `.tmp` file may be the only copy from before (for example after a power failure on Windows or on a network drive). It is then checked and kept as a finished copy without `.tmp`; if that is not possible, it stays as it is and you can delete it yourself if you do not need it. Only files whose name is exactly such an automatic copy plus `.tmp` are affected; finished copies without `.tmp` stay.

### Restoring a backup

1. Click **Select backup file (.zip)** and choose the backup.
2. Click **Restore backup** and confirm.
3. **Restart Open ClubManager.**

Restoring **overwrites** the current data completely. So that nothing gets lost:

- Open ClubManager **checks the backup first**: it must contain an undamaged database and must not come from a newer version of the app. If it fails a check, you see a message and your current data stays unchanged. Restore a backup from a newer version after you have updated the app.
- Before switching, Open ClubManager keeps a **copy of the current database** in the same folder, e.g. `clubmanager.pre-restore-20261215-101500.123.db`. If you need the old state back, copy the file, rename the copy to `clubmanager.db`, put it into a `.zip` file and restore that. If there are files with the same name ending in `-wal` or `-journal` next to the copy (this only happens if the previous database could not be opened), they belong to the copy and hold part of its data: only move or delete them together with the copy.
- After restoring, Open ClubManager shows **where the copy is** below the button. The copy is **not encrypted** and contains all member and bank data, including people you later delete in the app. That is why Open ClubManager does not keep it forever:
    - Only the **newest copy** is kept. When you restore a backup again, older copies are deleted; the confirmation before restoring points this out.
    - The copy is deleted **after 30 days**, on the first start of Open ClubManager after that. The date is shown in the notice after restoring.
    - Exception: as long as **sync is blocked after the restore** (see below), or whether it is blocked cannot be read, Open ClubManager deletes **none** of these copies, neither after 30 days nor when you restore again. To lift the block you need the copy from before the block, and that need not be the newest one. Once the block is lifted, the rules above apply again.
    - Only files whose name matches exactly one of the patterns under [Copies made automatically](#copies-made-automatically) are deleted (with their `-wal`, `-shm` and `-journal` files), and only in the folder of the database. Your database itself, your `.zip` backups, the copies made before updates (`.pre-migration-`) and other files are left alone.
    - To keep the old state for longer, create a backup with **Back up now** before restoring, or copy the file to a safe place. If you no longer need the copy, you can also delete it yourself earlier.
- If Open ClubManager asks **Database not found: continue anyway?**, there is no file at the database path in the settings, and nothing has been restored yet. If the database is on a drive that is not connected right now, click **Abort**, connect the drive and restart Open ClubManager. Only click **Restore here anyway** if the file is really lost. See [Database path](#database-path) for more.
- If Open ClubManager reports that the file at the database path is **empty or missing, but there is a journal file next to it**, nothing was restored and nothing was changed. Delete none of the files and follow the steps under [Empty database file with a journal](#empty-database-file-with-a-journal).
- If restoring fails, the previous database stays active.
- If Open ClubManager says that **there is a journal file next to the database** and nothing was restored because of it, that file may hold your last changes from before an earlier restore that was cut off. It only fits the previous database. So Open ClubManager replaces that one only once it could keep the two together. Your data stays unchanged. Free up space on the drive of the database, at least as much as the size of the database, restart Open ClubManager and restore the backup again. Do not delete or move the journal file. There is more about this under [Copies made automatically](#copies-made-automatically).
- If the **database path** is changed while a backup is being restored, nothing is restored and neither database is changed. Open ClubManager then uses the newly chosen database; restore the backup again if you want it in that database.
- **With [collaboration](../zusammenarbeit/index.md)**, restoring does not turn the sync back: Open ClubManager carries the state of roles and devices, the number of changes you already shared, used invites and the keys over from the previous database into the restored one. The data itself (members, fees …) is then at the state of the backup at first; with the next sync, all changes shared since come back, your own too ([more about this](../migration/updates-datensicherung.md#going-back-collaboration)). If the backup cannot be matched safely – for example because it belongs to another club or another device, or because the sync state of the previous database could not be read – **sync stays blocked** and a notice appears at the top. You can keep working locally, but nothing is shared. To lift the block, restore the copy made before restoring. If the device is still waiting for its join to be approved, you can also cancel the join and join again with a new invite. There is currently no other way to lift the block, so keep the copy until sync works again. If you restored further backups while blocked, use the copy made by the restore that caused the block, not the newest one. Open ClubManager deletes no copy while the block lasts. If a sync is running that does not finish within 30 seconds (for example because the shared folder cannot be reached), nothing is restored and your data stays unchanged; try again later.
- **With collaboration, synchronize completely after restoring before you remove a device.** Otherwise its newer changes can be lost for everyone ([more about this](../migration/updates-datensicherung.md#going-back-to-a-backup)).
- If restoring is cut off half-way, for example by a crash or power loss, Open ClubManager starts next time with either the unchanged previous database or the completely restored one. With collaboration, everything described above has been carried over in that case too. Check which state you see and restore the backup again if needed. A copy made before restoring that was already finished is kept (until it is deleted as described above).
- After a restore that was cut off, there may be further files in the same folder whose name contains `.restore-old`, `.restore-failed`, `.restore-aside` or `.discarded-restore`, after a failed one a file with `.discarded-restore`. Restoring a backup from an older version can also create a file with `.pre-uuid-` or `.pre-migration-` in its name (see [Automatic backup on updates](#automatic-backup-on-updates)). They contain member and bank data. Once the restore has worked and your data is correct, you can delete them. What Open ClubManager deletes itself, and when, is in the next section.

### Copies made automatically

In some cases Open ClubManager itself makes copies of the database in the folder of the database. All of them are **not encrypted** and contain member and bank data, including people you have since deleted in the app. So that deletions in the app reach these copies too at some point, Open ClubManager deletes most of them after 30 days:

| File (example for `clubmanager.db`) | When is it made? | How long is it kept? |
|---|---|---|
| `clubmanager.pre-restore-<date>-<time>.db` | when you restore a backup: the previous database | only the newest one, at most 30 days |
| `clubmanager.db.restore-old-<date>-<time>` | after a restore that was cut off, or at the end of which the previous database could not be deleted (for example because a virus scanner kept it open): files of the previous database | 30 days |
| `clubmanager.db.restore-failed-<date>-<time>-wal` (or `-shm`, `-journal`) | after a restore that was cut off: parts of the restored or the previous database, or a `-journal` file that was not put back. Also when opening the database or before a restore: a `-journal` file next to the database that was left over from creating an empty database and would have emptied yours; it holds none of your data | 30 days |
| `clubmanager.db.restore-failed-<date>-<time>` | only with a symbolic link: the database from before Open ClubManager took over changes from a `-wal` file next to the link (see below) | 30 days |
| `clubmanager.db.restore-aside-<date>-<time>-wal` (or `-shm`, `-journal`) | after a restore that was cut off: a file of the previous database that Open ClubManager could not match for sure and so did not put back (see below) | 30 days |
| `clubmanager.db.restore-aside-<date>-<time>` | a copy of the database file that goes with the `-wal` or `-journal` file with the same date and time: the state when Open ClubManager did not put that file back. It is always in the folder of the database | 30 days |
| `clubmanager.db.discarded-restore-<date>-<time>` | after a failed or cut-off restore of a backup from an older version: the copy before the update of the restored database, made while restoring. This way it does not push out the copy of your own database from before an update | 30 days |
| `clubmanager.pre-uuid-<date>-<time>.db` | when a database from a very old version is converted | 30 days, but only once the conversion has worked |
| `clubmanager-vor-beitritt-<date>-<time>.db` | before your club data on this device is replaced by that of a club: when [joining](../zusammenarbeit/beitreten.md) or with the [emergency key](../zusammenarbeit/notfallschluessel.md) | 30 days, with the emergency key at least that (see below) |
| `clubmanager-vor-neuanlegen-<date>-<time>.db` | before you [undo an unfinished club](../zusammenarbeit/einrichten.md#if-setting-up-stops-halfway) | 30 days |
| `clubmanager.pre-migration-v<version>-<date>-<time>.db` | before an update that changes the database (see [above](#automatic-backup-on-updates)) | the newest per version, for the three most recent versions; deleted after a successful update |

This is how Open ClubManager goes about it:

- The age comes from the date and time in the file name (in UTC). A copy is deleted on the **first start** after the 30 days are over, together with the files of the same name ending in `-wal`, `-shm` or `-journal`. Files whose name is not built exactly like this are left alone.
- If the date in the file name lies **more than one day in the future**, the computer's clock was ahead when the copy was made. Open ClubManager then renames the copy on start: it gets the current date, and the 30 days run from then on. If the clock shows a date **before December 2026**, it is slow, and Open ClubManager renames nothing. Open ClubManager does not notice a wrong clock that shows a later date: a copy can then be kept for **less or more than 30 days**. So check the date and time of the computer before you restore a backup.
- Copies with `-vor-beitritt-` ("before joining") or `-vor-neuanlegen-` ("before creating again") can be **all that is left of your former data**. If the time in the name has no milliseconds (`…-101500.db`, not `…-101500.123.db`), no time limit runs yet: copies of earlier versions, those made with the emergency key and all those made while the clock showed a date before December 2026 have such names. On the next start with a right clock Open ClubManager gives them the current date, and only then do the 30 days begin. As long as a recovery with the emergency key is [interrupted](../zusammenarbeit/notfallschluessel.md#the-recovery-was-interrupted), it deletes none of these copies. After that, the copies from this recovery stay for at least another 30 days. For an older copy this only holds if you restarted Open ClubManager during the interruption. Otherwise it keeps the time limit it had. To keep one longer, move it to another folder, ideally on an encrypted drive.
- If **two databases** lie next to each other whose names differ only in the ending (such as `clubmanager.db` and `clubmanager.sqlite`), Open ClubManager cannot tell for certain which of them a copy without a time limit belongs to. The same holds if the second database is damaged, or if only other files of it are left. Such copies then stay **without a time limit**. They are **not encrypted**: delete them yourself if you no longer need them, or put the second database with its files into a folder of its own. If one of the copies belongs to it, move that one along first, because for copies left behind the 30 days begin on the next start. A file that never was a database counts as a second one too if its name is the same except for the ending and it has no ending or `.db`, `.db3`, `.sqlite` or `.sqlite3`: give it a completely different name or move it, and the time limit begins on the next start.
- If the renaming is cut off, an empty file with `.restamp-` in its name is left. Do not delete it: it tells Open ClubManager which files belong together. On the next start Open ClubManager finishes the renaming and then deletes the file itself.
- As long as **sync is blocked after a restore**, or whether it is blocked cannot be read, **nothing** is deleted or renamed.
- If a file cannot be deleted, Open ClubManager starts anyway and tries again on the next start.
- A file `clubmanager.db.restore-old` **without** date and time is the previous database of a restore that was cut off. If `clubmanager.db` is next to it, the restore was finished: on the next start the file gets the date and time of that start, and the 30 days run from then on. If `clubmanager.db` is missing, the file **is your database – do not delete it**: Open ClubManager brings it back on the next start. If that fails, for example because another program keeps it open, Open ClubManager does not create a new database in that place or restore a backup either. Then close the other program and restart Open ClubManager. The same applies to a file `clubmanager.db.restore-old-wal` or `clubmanager.db.restore-old-journal`: it can hold your latest changes, so do not delete it. Open ClubManager puts a `-wal` file back next to the database on the next start. It normally does not put a `-journal` file back, because that file probably does not belong to your database and could empty it; it gets a date and time and is deleted after 30 days. If putting a file back is no longer possible, because the database was used without it in the meantime or has such a file of its own, it gets a date and time (the item after next), so that it does not stay without a time limit.
- If it says **"Your last changes are not secured yet" at the top of every page**, Open ClubManager could not keep such a file `clubmanager.db.restore-old-wal` (or `-journal`) together with a copy of the database, mostly because there is not enough disk space. Only administrators see the notice; it names the files. They stay as they are and are **not** deleted after 30 days. Free up space on the drive of the database and restart Open ClubManager: it tries again on every start, and also before every restore of a backup. Once it works, the notice from the next item appears instead. Until then, enter nothing new if possible, and do not delete or move the files. If you close the notice, it comes back after a restart. If it stays although there is enough disk space, check whether another program keeps the files open or the folder is write-protected.
- A file `clubmanager.db.restore-aside-<date>-<time>-wal` (or `-journal`) can hold your **latest changes** too: after a restore that was cut off, Open ClubManager puts it aside if it does not seem to fit the database. This cannot be told for sure: if the database was last filled from this file only in part, it looks newer but still needs the file. So Open ClubManager first copies the database file to the same name without the ending (`clubmanager.db.restore-aside-<date>-<time>`). The two belong together. Administrators then see **a notice at the top of every page** with the file names and the day from which the files are deleted. If you close it, it stays closed on this computer; the files stay where they are. Such a file from an earlier version is called `clubmanager.db.restore-failed-<date>-<time>-wal` and has no copy of the database next to it; no notice appears for it. The same goes for a `-shm` file alone: it holds no changes, and Open ClubManager makes no copy of the database for it. If the database path is a **symbolic link** and the file was next to the link, it stays there and is named after the link. Open ClubManager still puts the copy of the database **into the folder of the database**, never next to the link: it holds all member and bank data unencrypted. The notice names both places. In any case, check that your latest entries are there. If something is missing:
    1. Enter nothing new and close Open ClubManager.
    2. Copy the files with `.restore-aside-` in their name **together with** `clubmanager.db` and, if they exist, `clubmanager.db-wal` and `clubmanager.db-journal` to an encrypted drive, not to a cloud folder, before they are deleted after 30 days. The copies are **not encrypted** and are not deleted automatically: delete them and empty the trash once all data is back.
    3. Do not rename the `-wal` file to `clubmanager.db-wal` yourself: it could overwrite newer data. Do not rename a `-journal` file to `clubmanager.db-journal` either: it could overwrite newer data or empty the database completely.
    4. **If you use [collaboration](../zusammenarbeit/index.md),** do not swap any files and do not open the copies with Open ClubManager. Otherwise the sync of this device can stop for good. Keep the copies.
    5. **Without collaboration** you can look at what the pair holds: create an empty folder on the encrypted drive. Copy the file without the ending into it as `check.db` and the `-wal` file as `check.db-wal`. Set `check.db` under [Database path](#database-path). You then see the state with the changes from the `-wal` file, but without anything you entered afterwards. If in step 2 there was a `clubmanager.db-wal` or `clubmanager.db-journal` of its own next to `clubmanager.db`, the copy lacks what is in it: the database for checking can then contradict itself or fail to open. It is only for looking things up; enter nothing there and do not go on working with it. Then set the previous database path again and enter what is missing there by hand.
- If the **first-time setup appears although a database already existed**, do **not set up anything anew**. Close Open ClubManager and all programs that use the folder of the database, and restart Open ClubManager.
- If that does not help, look in the folder of the database. If there is an **empty** `clubmanager.db` (0 bytes) next to `clubmanager.db.restore-old`, together with a file `clubmanager.db-wal`, `clubmanager.db-shm` or `clubmanager.db-journal`, Open ClubManager cannot tell which database that file belongs to and changes nothing. If only `clubmanager.db.restore-old` is missing there, follow the steps under [Empty database file with a journal](#empty-database-file-with-a-journal). If it is there, this is how you get your database back:
    1. Close Open ClubManager.
    2. First copy **all** files of the folder to an encrypted drive, not to the shared folder or another cloud folder. The copies contain member and bank data, are **not encrypted** themselves and are not deleted automatically.
    3. Move the empty `clubmanager.db` and, if it exists, `clubmanager.db-shm` to another folder. In step 4 you may also move files there that contain member and bank data in plain text, so use a folder on an encrypted drive, not the shared folder or another cloud folder. Leave all files with `.restore-old` in their name where they are, except a `clubmanager.db.restore-old-journal` (step 4).
    4. Check which of these files exist. More than one point can apply:
        - **`clubmanager.db-wal`, but no `clubmanager.db.restore-old-wal`:** do not put `clubmanager.db-wal` away. It very probably belongs to your previous database and holds your latest changes. Rename it to `clubmanager.db.restore-old-wal`.
        - **`clubmanager.db-wal` and `clubmanager.db.restore-old-wal`:** move `clubmanager.db-wal` to the other folder.
        - **`clubmanager.db-journal` or `clubmanager.db.restore-old-journal`, with or without a `-wal` file:** **do not rename** the `-journal` file. Move it to the other folder and keep it together with the copies from step 2. It probably comes from creating the empty `clubmanager.db`, because Open ClubManager normally uses no such file for your previous database. If it is next to your previous database when that is opened, it can **empty it completely**.
    5. Start Open ClubManager. It brings the previous database back. Check that your latest changes are there. Only when everything is correct, delete the copies and the files you moved to other folders, and empty the trash.
    6. If something is missing or the database does not open, do not enter anything new and close Open ClubManager. **Keep all copies and moved files and delete nothing.** What comes next depends:
        - **You use [collaboration](../zusammenarbeit/index.md):** do not swap any files, and keep Open ClubManager closed. Otherwise the sync of this device can stop for good.
        - **The database opens, but something is missing:** do not repeat the steps. If you renamed the `-wal` file in step 4, probably even more would be missing without it. Do not put a moved `-journal` file back either: it brings nothing back and can empty the database.
        - **You renamed nothing in step 4:** do not repeat the steps, the result would be the same.
        - **Only if the database does not open, you do not use collaboration and you renamed the `-wal` file in step 4,** try once without it: move all files whose name starts with `clubmanager.db` to a further folder on the encrypted drive. From the copies made in step 2, copy back **all** files whose name starts like that, including `clubmanager.db.restore-old`. Then repeat steps 3 to 5, but move the `-wal` file to the other folder instead of renaming it.
- If the database path in the settings is a **symbolic link**, for example to an encrypted drive, Open ClubManager works with the file it points to:
    - All copies are **there** and are named after that file, not after the link. The link is kept, also when you restore a backup. Only the subfolder `keys` with the keys of the collaboration stays next to the link.
    - Copies an earlier version made next to the link are deleted by the same rules. The same goes for `-wal`, `-shm` and `-journal` files with `.restore-aside-` or `.restore-failed-` in their name that Open ClubManager leaves next to the link (see above and below): the copy of the database that goes with them is always with the database.
    - If the link leads in a circle, or the folder it points to is missing (for example because the drive is not connected), Open ClubManager opens no database and creates none. Connect the drive and restart Open ClubManager.
    - If the drive is not connected, but the folder is there and **empty**, Open ClubManager cannot tell that a drive is missing. It reports **Database not found** and asks before it creates a database or restores a backup at the path in the settings (see [Database path](#database-path)). Do not confirm that: otherwise a second database is created in the empty folder, possibly unencrypted. First connect the drive, then restart Open ClubManager. Only as long as the first-time setup is not finished, it does not ask: if the setup appears although you already had a database, do **not set up anything anew**.
    - If there is a file ending in `-wal` or `-journal` next to the **link**, it can hold your latest changes. Open ClubManager takes over a `-wal` file on start if all checks suggest that it belongs to the database. It copies the database first. The copy and the `-wal` file stay for 30 days under a name with `.restore-failed-`. Administrators then see a notice at the top of every page with both file names and the day from which they are deleted. If data is missing after that, or you see a wrong state, copy both to a safe place at once: the copy holds the state from before. If the `-wal` file does not fit, also because the link was made or changed **after** it, Open ClubManager does not open the database and changes nothing. In that case first copy the database and this file to a safe place, and delete neither of them. If you made the link again and the `-wal` file next to it does belong to the database, there is no tested way yet to take it over by hand: keep all files.
    - As long as there is a `-wal` file with content next to the link, do **not set the target** of the link directly as the database path. Open ClubManager then no longer looks for the file, and your latest changes are missing.
- **Linux and macOS:** If the database path contains a **question mark**, earlier versions put the database under the part of the name **before** the question mark: for `/home/max/Club?/club.db` in the file `/home/max/Club`. If Open ClubManager finds a database there, it opens none and creates no new one. The [release notes](../migration/versionshinweise.md#next-version-question-mark-in-the-database-path) say how to move it to the right place.
- To keep one of these copies for longer, move it together with its `-wal`, `-shm` and `-journal` files to another folder. Open ClubManager deletes nothing there.
