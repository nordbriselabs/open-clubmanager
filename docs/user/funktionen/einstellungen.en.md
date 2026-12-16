---
routes:
  - /settings
---

# Settings & backup

![Settings](../assets/screenshots/settings.png){ .screenshot }

## Database path

Shows which database file Open ClubManager uses. You can switch to another file here, e.g. after [moving to a new computer](../migration/neuer-computer.md). Open ClubManager checks whether the path is a valid database or whether one can be created there.

## Language

German, English or French. The setting applies to this device.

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

If an update changes the database, Open ClubManager first saves a copy of the database in the same folder on the first start, e.g. `clubmanager.pre-migration-v00017-20261215-101500.123.db` (schema version and time in UTC with milliseconds). The copy is checked and fully written to disk before the database is changed. While it is being created, its name ends in `.tmp`. If such a `.tmp` file is left after a crash or power failure, it may be complete and then holds all member and bank data unencrypted. Open ClubManager deletes it automatically as soon as the next update has created a new copy; you can also delete it yourself. If it cannot be created, for example because the disk is full or write permission is missing, the database stays unchanged and Open ClubManager reports an error.

Open ClubManager deletes older copies only after an update has completed successfully; if it fails, all copies stay. After that, the newest copy of each of the last three schema versions is kept. It never touches other files, including your own backups. The copies contain all member and bank data. They do not replace a backup of your own in another place.

### Restoring a backup

1. Click **Select backup file (.zip)** and choose the backup.
2. Click **Restore backup** and confirm.
3. **Restart Open ClubManager.**

Restoring **overwrites** the current data completely. So that nothing gets lost:

- Open ClubManager **checks the backup first**: it must contain an undamaged database and must not come from a newer version of the app. If it fails a check, you see a message and your current data stays unchanged. Restore a backup from a newer version after you have updated the app.
- Before switching, Open ClubManager keeps a **copy of the current database** in the same folder, e.g. `clubmanager.pre-restore-20261215-101500.123.db`. If you need the old state back, copy the file, rename the copy to `clubmanager.db`, put it into a `.zip` file and restore that. If there are files with the same name ending in `-wal` or `-journal` next to the copy (this only happens if the previous database could not be opened), they belong to the copy and hold part of its data: only move or delete them together with the copy. Delete the copy once you no longer need it, as it contains all member and bank data.
- If restoring fails, the previous database stays active.
- **With [collaboration](../zusammenarbeit/index.md)**, restoring does not turn the sync back: Open ClubManager carries the state of roles and devices, the number of changes you already shared, used invites and the keys over from the previous database into the restored one. The data itself (members, fees …) is then at the state of the backup. If the backup cannot be matched safely – for example because it belongs to another club or another device, or because the sync state of the previous database could not be read – **sync stays blocked** and a notice appears at the top. You can keep working locally, but nothing is shared. To lift the block, restore the copy made before restoring. If the device is still waiting for its join to be approved, you can also cancel the join and join again with a new invite. There is currently no other way to lift the block, so keep the copy until sync works again. If a sync is running that does not finish within 30 seconds (for example because the shared folder cannot be reached), nothing is restored and your data stays unchanged; try again later.
- If restoring is cut off half-way, for example by a crash or power loss, Open ClubManager usually starts next time with either the previous or the restored database; the copy made before restoring is always kept. Check which state you see and restore the backup again if needed.
- After a restore that was cut off, there may be further files in the same folder whose name contains `.restore-old` or `.restore-failed`. Restoring a backup from an older version can also create a file with `.pre-uuid-` or `.pre-migration-` in its name (see [Automatic backup on updates](#automatic-backup-on-updates)). They contain member and bank data. Once the restore has worked and your data is correct, you can delete them.
