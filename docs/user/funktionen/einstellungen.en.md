---
routes:
  - /settings
---

# Settings & backup

![Settings](../assets/screenshots/settings.png){ .screenshot }

## Database path

Shows which database file Open ClubManager uses. You can switch to another file here, e.g. after [moving to a new computer](../migration/neuer-computer.md). Open ClubManager checks whether the path is a valid database or whether one can be created there.

While a sync of the [collaboration](../zusammenarbeit/index.md) is running, the switch waits until it is done. If the sync does not end within 30 seconds (for example because the shared folder is not reachable), the database is not switched and the previous one stays active; try again later.

## Language

German, English or French. The setting applies to this device.

## Printouts

Under **Club name for printouts** you enter the name that appears at the top of every page of the [report PDFs](berichte.md), e.g. `TV Musterstadt 1880 e.V.`. This lets you use the member list and the cash report as they are for the general meeting, the audit or the federation.

- The name applies **to this device only** and is not passed on to other devices in the [collaboration](../zusammenarbeit/index.md). Each board member enters it on their own device.
- If you leave the field empty, the PDFs have no header, as before. The [invitation to the general meeting](mitgliederversammlung.md#invitation-as-pdf) cannot be created then.
- The name may be at most 120 characters long and must not contain a line break. Spaces at the start and end are removed.
- Only **administrators** may change it, because it applies to all printouts on this device; the other roles only see it.

## SEPA direct debit

Only visible to administrators and treasurers. Here you enter the details for [collecting fees by direct debit](finanzen.md#direct-debit-sepa):

- **Club name (creditor)**
- **Creditor identifier**, issued by your national bank, e.g. `DE98ZZZ09999999999`
- **IBAN of the club account** and optionally the **BIC** (not needed for domestic payments)
- **Remittance template**, with placeholders that are replaced by the member's and fee's data in each run

## Donation receipts

Only visible to administrators and treasurers. Here you enter the details for [donation receipts](finanzen.md#donation-receipts) after the official template:

- **club name and address**, **tax office** and **tax number**
- **kind of notice** (exemption notice or annex to the corporate tax assessment, or assessment under § 60a AO), its **date** and, for an exemption notice, the **last assessment period**
- **privileged purposes** as in the notice
- **place** and **signatory** for the signature line
- whether **membership fees are tax-deductible** (not for sports clubs)

If the notice is older than 5 years (assessment under § 60a AO: 3 years), a warning appears.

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
- If you want to open one of these copies as your database (via the database path), **copy it to another place or give it another name first**. If you open it under its name in the same folder, it can be deleted on the next successful update of the original database.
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
- If restoring fails, the previous database stays active.
- If the **database path** is changed while a backup is being restored, nothing is restored and neither database is changed. Open ClubManager then uses the newly chosen database; restore the backup again if you want it in that database.
- **With [collaboration](../zusammenarbeit/index.md)**, restoring does not turn the sync back: Open ClubManager carries the state of roles and devices, the number of changes you already shared, used invites and the keys over from the previous database into the restored one. The data itself (members, fees …) is then at the state of the backup. If the backup cannot be matched safely – for example because it belongs to another club or another device, or because the sync state of the previous database could not be read – **sync stays blocked** and a notice appears at the top. You can keep working locally, but nothing is shared. To lift the block, restore the copy made before restoring. If the device is still waiting for its join to be approved, you can also cancel the join and join again with a new invite. There is currently no other way to lift the block, so keep the copy until sync works again. If you restored further backups while blocked, use the copy made by the restore that caused the block, not the newest one. Open ClubManager deletes no copy while the block lasts. If a sync is running that does not finish within 30 seconds (for example because the shared folder cannot be reached), nothing is restored and your data stays unchanged; try again later.
- If restoring is cut off half-way, for example by a crash or power loss, Open ClubManager usually starts next time with either the previous or the restored database; the copy made before restoring is kept (until it is deleted as described above). Check which state you see and restore the backup again if needed.
- After a restore that was cut off, there may be further files in the same folder whose name contains `.restore-old` or `.restore-failed`, after a failed one also `.discarded-restore`. Restoring a backup from an older version can also create a file with `.pre-uuid-` or `.pre-migration-` in its name (see [Automatic backup on updates](#automatic-backup-on-updates)). They contain member and bank data. Once the restore has worked and your data is correct, you can delete them. What Open ClubManager deletes itself, and when, is in the next section.

### Copies made automatically

In some cases Open ClubManager itself makes copies of the database in the folder of the database. All of them are **not encrypted** and contain member and bank data, including people you have since deleted in the app. So that deletions in the app reach these copies too at some point, Open ClubManager deletes most of them after 30 days:

| File (example for `clubmanager.db`) | When is it made? | How long is it kept? |
|---|---|---|
| `clubmanager.pre-restore-<date>-<time>.db` | when you restore a backup: the previous database | only the newest one, at most 30 days |
| `clubmanager.db.restore-old-<date>-<time>` | after a restore that was cut off: files of the previous database | 30 days |
| `clubmanager.db.restore-failed-<date>-<time>-wal` (or `-shm`, `-journal`) | after a restore that was cut off: parts of the restored database | 30 days |
| `clubmanager.db.discarded-restore-<date>-<time>` | after a failed restore of a backup from an older version: the copy before the update of the restored database, made while restoring. This way it does not push out the copy of your own database from before an update | 30 days |
| `clubmanager.pre-uuid-<date>-<time>.db` | when a database from a very old version is converted | 30 days, but only once the conversion has worked |
| `clubmanager.pre-migration-v<version>-<date>-<time>.db` | before an update that changes the database (see [above](#automatic-backup-on-updates)) | the newest per version, for the three most recent versions; deleted after a successful update |

This is how Open ClubManager goes about it:

- The age comes from the date and time in the file name (in UTC). A copy is deleted on the **first start** after the 30 days are over, together with the files of the same name ending in `-wal`, `-shm` or `-journal`. Files whose name is not built exactly like this are left alone.
- As long as **sync is blocked after a restore**, or whether it is blocked cannot be read, **nothing** is deleted.
- If a file cannot be deleted, Open ClubManager starts anyway and tries again on the next start.
- To keep one of these copies for longer, move it together with its `-wal`, `-shm` and `-journal` files to another folder. Open ClubManager deletes nothing there.
