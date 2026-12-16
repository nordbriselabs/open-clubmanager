# Updates & database versions

## Installing an update

1. **Create a backup** ([Settings → Back up now](../funktionen/einstellungen.md#backup)).
2. **Close** Open ClubManager.
3. Download the new version from the [releases page](https://github.com/nordbriselabs/open-clubmanager/releases) and **install it over the old version**. Your database file and settings are kept.
4. Start Open ClubManager.
5. Check the [release notes](versionshinweise.md) to see whether the new version needs manual steps (rare).

## What happens on first start

New versions sometimes bring features that need the database to be extended (e.g. new tables for households or events). This **database migration** runs **automatically** on start:

- You don't have to do anything.
- Existing data is not deleted, it is carried over.
- With large databases, the first start may take a few seconds longer.

```
Version 1.2 → 1.3 → 1.4
  database    step 13      step 14   (run one after another on start)
```

You can also **skip** versions: updating from 1.1 straight to 1.4 is no problem, all missing steps run one after another.

## Going back to the old version?

After a migration, an **older** program version can no longer open the database (see [notice "Please update Open ClubManager"](#notice-please-update-open-clubmanager)). To go back:

1. Install the older version. If it shows the notice "Please update Open ClubManager" on start, click **Go to settings**. Older versions do not know this notice yet and may open the database anyway; then open the settings right away and do not work in the app before.
2. Restore the **backup from before the update**.

Changes you made after the update are lost. If you did not make a backup of your own before the update, use the automatic copy from before the update; how to do that is described under [Updates and backups](updates-datensicherung.md#from-the-copy-before-an-update).

## Notice "Please update Open ClubManager"

Open ClubManager shows this notice when the database has already been opened and extended by a **newer** version, for example:

- You already updated on another computer and brought the database file over.
- You installed an older version over a newer one.

The older version does not know the new parts of the database. To keep anything from breaking, it **does not open the database and does not change it**. Your data is safe.

What to do:

1. Close Open ClubManager.
2. Install the latest version from the [releases page](https://github.com/nordbriselabs/open-clubmanager/releases).
3. Start Open ClubManager. Your data is back.

If you want to stay on the older version, for example after [going back to the old version](#going-back-to-the-old-version), click **Go to settings** in the notice. If your older version does not show this notice because it does not know it yet, open the settings right away and do not work in the app before. There you can, despite the notice:

- **restore a backup**, such as the one from before the update. The database from the newer version is not deleted but kept as a copy next to it.
- **choose another database**.

After that, Open ClubManager works normally again.

If you choose a database from a newer version in the settings or during setup, a corresponding notice appears; the current database then stays open.

## Updates with collaboration

With collaboration, all devices exchange changes in a shared format. Therefore:

- **Update all devices promptly.** A device with an **older** version does not accept changes from newer versions and asks for an update. Its own changes are not lost; they are transferred once it is updated.
- Newer versions always understand changes from older versions.
- Agree within the board who updates first. Ideally everyone within a few days.

## If something goes wrong

- If the program doesn't start after the update or shows a database error: **don't delete anything**, keep the backup at hand and report it in the [issue tracker](https://github.com/nordbriselabs/open-clubmanager/issues) (without real member data).
