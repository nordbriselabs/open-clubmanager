# Release notes

Normally an update needs [no manual steps](updates.md): the database is adjusted automatically on start.

If a version **exceptionally** needs a manual step (e.g. because an export format changes, a setting has to be set again, or with collaboration all devices must update at the same time), you'll find instructions here.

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
