# Release notes

Normally an update needs [no manual steps](updates.md): the database is adjusted automatically on start.

If a version **exceptionally** needs a manual step (e.g. because an export format changes, a setting has to be set again, or with collaboration all devices must update at the same time), you'll find instructions here.

## Next version – copies made before restoring are cleaned up

**Affects:** everyone who has restored a backup before or took over a database from a very old version
**Effort:** about 5 minutes

### What changes?

When you restore a backup, Open ClubManager keeps a copy of the previous database (`<name>.pre-restore-<date>-<time>.db` in the folder of the database). Until now these copies stayed forever. From this version on, only the newest copy is kept, and it is deleted after 30 days (see [Settings](../funktionen/einstellungen.md#copies-made-automatically)). The same applies to the files of a restore that was cut off (`.restore-old-`, `.restore-failed-`) and to the copy of a database from a very old version (`.pre-uuid-`). Already on the **first start after the update**, existing copies older than 30 days are deleted, except while sync is blocked after a restore. Copies made before updates (`.pre-migration-`) are kept.

### Before the update

1. Create a backup (Settings → Back up now).
2. Look in the folder of the database for files whose name contains `.pre-restore-`, `.restore-old-`, `.restore-failed-` or `.pre-uuid-`. If you want to keep one of them, move it together with the files of the same name ending in `-wal`, `-shm` and `-journal` to another folder. Open ClubManager deletes nothing there.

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
