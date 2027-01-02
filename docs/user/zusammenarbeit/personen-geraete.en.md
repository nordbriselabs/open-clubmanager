# People & devices

Under **Collaboration** you find the tabs **Overview**, **People & devices**, **Invites**, **Roles** and **Emergency**. Only the **board** may invite people, change roles and remove devices.

## Inviting a person

1. **Who and which role:** the person's name and their role (board, treasurer, secretary, coach, equipment manager). Open ClubManager shows what the role may do.
2. **Folder access:** give the person write access to the shared folder at your cloud provider. This isn't done in Open ClubManager, but you get step-by-step instructions for Nextcloud, OneDrive, Dropbox or Google Drive.
3. **Invite code:** give the person the 26-character code **only in person or read it out on the phone**. Don't send it by e-mail, messenger or text message: someone who can change the code on its way could otherwise attack the join. That is why Open ClubManager offers no e-mail text.

The code is valid for **7 days** and works **once**. The person needs the **current version** of Open ClubManager. Open invites are listed in the **Invites** tab, where you can **withdraw** them.

!!! tip "Update all board devices first"
    Update Open ClubManager on all devices with the board role before you invite new people. A board device with an older version creates invites with the old, weaker safety code.

Invites created with an older app version or before a backup was restored or a [copy of the database was chosen](../funktionen/einstellungen.md#database-path) are shown as **outdated** in the **Invites** tab. They no longer work; create a new one if needed.

## Approving a join request

When the invited person joins, a **join request** appears for you.

1. If it says **"Waiting for the new device"**, both devices are exchanging one small file each through the shared folder. Depending on the sync app this takes a few seconds to minutes; the dialog updates by itself.
2. Call the person (or talk to them in person) and ask for the **safety code** shown on their screen.
3. Enter it and click **Give access**.

If the code doesn't match, **reject the request**: someone else used the invite. After three wrong codes, the request is rejected automatically.

Each invite allows only **one** attempt: if the person withdraws their request after their safety code was shown, or someone else uses the same code, you need a **new invite**.

| Note on the request | Meaning |
|---|---|
| "Several requests used the same invite code" | Someone else knows the code. Reject all requests, create a new invite |
| "This request comes from an older app version" | The person updates Open ClubManager on their device and joins again with a new invite |
| "Security warning: a foreign file is in the folder" | A file for this join is in the folder that neither device wrote. Reject the request, create a new invite |

If there are very many faulty requests in the folder, the app shows only some of them. Once you reject those, the next ones appear. You always see the requests you can accept.

## Roles

The five roles are fixed:

| Role | May |
|---|---|
| **Board** | see and edit everything, invite others |
| **Treasurer** | edit bank details and finances, see members and contacts |
| **Secretary** | maintain members and contact details |
| **Coach** | see the member list and inventory |
| **Equipment manager** | edit the inventory, see the member list |

The full table is under [Users & roles](../erste-schritte/rollen.md#device-roles-in-collaboration).

### Changing a role

Under **People & devices → Change role**. This works if the new role still lets the device edit everything it could edit before, for example from coach to treasurer.

!!! warning "Did the change stop halfway?"
    The device may then already have keys for areas its role can't see. The board device says so in the sync status under "Last error": "a device may still have a key its role does not allow", with the area and the device. Repeat the change, or make another one to roles or devices, **on the same computer**. That starts a new key, and the message disappears. If it stays, the shared folder doesn't allow it: follow [Something in the folder prevents the removal](#something-in-the-folder-prevents-the-removal). What was written before the new key stays readable for the device.

### A role with fewer permissions

If the new role would no longer let the device edit an area, Open ClubManager doesn't change the role. Example: a treasurer becomes a coach. The reason: with a modified app the device could otherwise go on using its old permissions. Only once it is removed do its later changes no longer count. The dialog guides you through the steps below.

**Could the device edit more at some time in the past than it can now?** Then the dialog warns you. In this case don't follow the steps below, but the section [Was the role already reduced earlier?](#was-the-role-already-reduced-earlier) Otherwise earlier changes are lost, even if you trust the person.

1. **Sync once more**, as long as you trust the person. Whatever hasn't reached your device when you remove theirs is lost. If you no longer trust the person, skip this step. If the dialog warns when removing the device that your computer does not know all changes, follow [This computer does not know all changes](#this-computer-does-not-know-all-changes).
    1. The person waits until their device shows **"Everything is in sync"**. This only means that their changes are in the folder on their computer.
    2. Wait until the sync program of the folder (such as Nextcloud or OneDrive) has finished on **both** computers.
    3. Click **Synchronize now** on your device.
    4. Ask the person what they changed last, and check that you can see it on your device. Only then go on.
2. **Remove the device.** If it was a board device, follow the note under [Removing a device](#removing-a-device).
3. **[Invite the person again](#inviting-a-person) with the new role.**

On the same computer the person can't join again with the old database file. They first enter a **new file** with its full path under [Settings → Database path](../funktionen/einstellungen.md#database-path), for example `C:\Users\Max\Documents\club-new.db`, and save. The file doesn't belong in the shared folder. Then they join [like a new device](beitreten.md). They create further user accounts there again. The old file still contains all previous data: it should be deleted once joining has worked.

What the person has already seen can't be taken back.

### Was the role already reduced earlier?

Earlier versions changed a role even if it let the device edit less than before. With a modified app such a device can go on using the old permissions.

- **You trust the person, and the device keeps its present role:** there is nothing to do.
- **You no longer trust the person, and the device is still active:** remove it, in the order below.
- **The device is lost or stolen, is being sold, passed on or replaced, or is to get even fewer permissions:** keep to the order below as well, even if you trust the person.

!!! danger "Don't simply remove it"
    If you remove the device while it has the smaller role, the changes it rightly made **earlier** in the areas it lost disappear for everyone too. This happens even if everything is in sync.

The dialog **Remove device** warns about this. It names the affected areas and a role that keeps the changes.

- The app also warns if the device perhaps never changed anything there. It can't find that out for certain.
- **Remove anyway** only works once you explicitly confirm the loss. This can be right if it has to be quick, for example after a theft, and the earlier changes matter less to you.
- If something has changed meanwhile, for example through another board device, the dialog shows the new areas and asks again.
- Board devices with an older app version go on removing devices **without a warning**. Update them first.

![The dialog "Remove device" with the warning about lost changes](../assets/screenshots/collaboration-remove-loss.png){ .screenshot }

This is how the changes are kept:

1. **Sync**, if the person still has the device and you trust them: as in step 1 under [A role with fewer permissions](#a-role-with-fewer-permissions). Otherwise go on with step 2.
2. **Block the device's way to the shared folder.**
    1. Only if the device is lost, stolen, sold or passed on: first change the password of the cloud account the device is signed in with, and sign the device out there. For a network drive, change the login details. If you hand the device over, do this beforehand, and ideally reset the computer completely. Otherwise first sign out of the sync program on it, so that you don't delete the folder for everyone. Only then delete the old database file, [its copies](../funktionen/einstellungen.md#copies-made-automatically), the folder `keys` next to it and the sync folder, and empty the trash.
    2. Take away the person's access to the folder, at your cloud provider or on the network drive. Check that none of their devices can reach the folder any more. Only then go on. Two special cases:
        - **The folder belongs to their account:** then their access can't be taken away, and the folder has to move to another account first. Switch over **every** computer: one with the old folder goes on syncing with the person, and the app doesn't warn about it.
            1. Wait until all other devices of the club show **"Everything is in sync"** **and** the sync program has finished everywhere, including on the computer that copies. Otherwise changes are missing from the new folder, and the app doesn't send them again. Then close Open ClubManager everywhere.
            2. Copy the whole subfolder "Open ClubManager – *club name*" to the other account and share it there without the person.
            3. On every computer, disconnect the old share in the sync program and **then** rename the old folder on the computer. Don't delete it. Some sync programs delete it themselves when disconnecting, so make a copy beforehand.
            4. On every computer, set up the new folder under exactly the same path as before, because the app can't switch to another one. Open the app again only when the folder is complete there. If the path can't be set up on a computer, for example because the provider puts the account name into it, keep the app closed there, also during the checks below. This device then doesn't sync any more for the time being.
            5. Keep the old folder or the copy until all devices show each other's latest changes through the new folder.
        - **It is your own second device, and you remove it yourself:** your computer still needs the folder. It is enough to change the password and sign the device out, if it is certainly signed out at the cloud provider afterwards. If you aren't sure, your old account has to lose its access, even if another board device does the remaining steps. Only then go on with step 3:
            - **The folder belongs to your old account:** sharing it with a new account is not enough. Move it to another account as in the first special case, and don't share it with your old one.
            - **It belongs to someone else:** have it shared with a new cloud account of yours. Wait until your sync program has finished, close the app and switch over your computer as in the first special case, points 3 to 5. Then have your old account's access taken away.
    3. Wait until the sync program on **your** computer has finished, then click **Synchronize now**.
3. **Give the device its former role back** under **Change role**. With this role it must be able to edit everything it ever could and everything it can edit now. Use the role the dialog **Remove device** names; it also leads you to **Change role**. After several changes another role may cover too little, even if the app accepts it. The dialog then goes on warning about earlier permissions: don't remove the device yet, but give it the role the dialog names now. If it says that no role fits, the earlier changes can't be kept completely in the app.

    Use the **board** role only if the dialog names it. Example: a treasurer was made a secretary. The reason for this caution: with the board role, the keys to all data are then in the folder for the device, and you need the emergency key (step 5).

    Give the role back only on an **updated** board device. With a modified app the device can have prepared changes for the new role beforehand. They do not become valid if the current app gives the role. If an [older app version](../migration/versionshinweise.md#next-version-give-roles-only-on-updated-board-devices) gives the role, they do.

4. **Remove the device** right after that, also on an updated board device. If the dialog led you to **Change role**, a reminder under **People & devices** stays until the device is removed or you dismiss it.

    If the folder moved in step 2, check on **every** device under **People & devices** after the next sync that the device is shown as "removed". If it isn't, that computer may still use the old folder: close the app there and switch it over as in step 2.

5. **[Use the emergency key once more](notfallschluessel.md#after-removing-a-board-device)** if the device ever had the board role, even if only briefly in step 3. Check these two points first, because the emergency key confirms the present state:
    - Is there a device under **People & devices** that you don't know? Then remove it.
    - Does the **Roles** tab match the [table of device roles](../erste-schritte/rollen.md#device-roles-in-collaboration)? If not, after using the emergency key proceed as in step 7 under [Several device lists](notfallschluessel.md#several-device-lists-data-exchange-has-stopped).
6. **Check all areas the device could ever edit before step 3**, those it had lost and those of the smaller role. Changes the device wasn't allowed to make can have become valid there, because with a modified app it could go on using its old permissions. The app can't tell them apart from permitted ones. If an older app version gave the role in step 3, or if the device could still reach the folder afterwards, check **all areas of the new role**, so with the board role all five:
    - **Members:** also groups, sections, club positions, households, honours, qualifications, tasks, events, attendance, assemblies and resolutions
    - **Contact details:** also guardians
    - **Bank details:** also SEPA mandates, direct debit runs, the club's SEPA creditor details and bank details of transactions
    - **Finances:** also fees, fee models, donors, donation receipts and the club's data for them in the settings
    - **Inventory:** also loans, inspections and maintenance

    Also check whether entries are **missing**. The history doesn't show what another device changed or deleted: compare with your records or earlier lists. Only [final erasures](loeschungen.md) are kept in a list by the app.

7. **Share the folder again only if the old device can't reach it in the wrong hands.** The keys from step 3 remain there. With them, the old device can read everything up to the removal that the restored role may see, so with the board role everything.
    - **You no longer trust the person:** their access stays withdrawn **for good**.
    - **The device is lost, stolen, sold or passed on:** share the folder only once the device is certainly signed out at the cloud provider. If you aren't sure, share it only with a new cloud account of the person.
    - **The person still has the device, and you trust them:** you can share the folder again.

    Then [invite the person with the right role](#inviting-a-person). If they join on the same computer, the same applies as under [A role with fewer permissions](#a-role-with-fewer-permissions).

## Removing a device

If a device is lost or stolen, or someone leaves their position: **People & devices → Remove device**, and choose the reason.

**Does the dialog warn you about lost changes?** Then cancel and read on first. This applies to every device, also after loss or theft. A removal can't be undone.

- The dialog says that **this computer does not know all changes**: go on with [This computer does not know all changes](#this-computer-does-not-know-all-changes).
- The dialog says that the device **could change more in the past than it can now**: go on with [Was the role already reduced earlier?](#was-the-role-already-reduced-earlier)
- **Both:** first settle the first one, then the second.

If the device is still there and you trust the person, [sync once more before](#a-role-with-fewer-permissions).

Afterwards:

- The device receives **no new data**.
- Changes it makes from now on are **ignored** by everyone.
- What is **already** stored on the device cannot be deleted.

!!! warning "Was it a board device? Use the emergency key afterwards"
    First remove the device here. If it was lost or stolen or is no longer trusted, then block its access to the shared folder at your cloud provider. After that, in any case, [use the emergency key once more](notfallschluessel.md#after-removing-a-board-device). Otherwise the removed device can stop data exchange for the whole club. If the device only had the board role earlier, keep to the order under [Was the role already reduced earlier?](#was-the-role-already-reduced-earlier)

!!! danger "Loss or theft: report the data breach"
    If a device with member data gets lost, this may be a data breach that must be reported to the data protection authority within **72 hours** (Art. 33 GDPR). Disk encryption reduces the risk considerably.

You can't remove your own device. There must always be at least one device with the board role.

### Something in the folder prevents the removal

When you remove a device, the app puts new keys into the shared folder that the removed device does not get. If that does not work, it stops and says that the device list was **not changed**.

!!! danger "The device is not removed then"
    It can go on reading new data until the removal works. Anyone who may write to the folder can cause this on purpose, also the person whose device you want to remove.

Keep to this order:

1. **First take away unauthorised people's access to the folder**, at your cloud provider or in the network. For a lost or stolen device this means: change the password of the cloud account and sign the device out there. Otherwise the obstacle can come back at once.
2. **Let syncing finish and ask.** Wait until the sync program has finished, and ask the other board members whether they have just changed something in the device list. The folder can then already hold keys your computer knows nothing about yet. Try again after that, and go on only if the message returns.
3. **Then clear the obstacle.** The message names the entry, for example `keys/members.core/3`. The path starts in the folder of your club ("Open ClubManager – …") in the storage location. What to do depends on the message:
    - **The entry is "in the way":** delete exactly this entry, nothing else. The club needs the other files under `keys` to read its data. If the entry is a link, delete only the link and not what it leads to.
    - **There is "no permission" for the entry:** do **not** delete it, because it can hold keys you need. Give your computer read and write permission there again, also for everything in it. If the entry does not belong to the club, the app then skips it by itself.
    - **The name of the entry contains "�" or ends with "…":** the name has unusual characters or is too long, so it is not shown exactly. Do not delete anything that only has a similar name.
4. **Wait until the sync program has finished**, and remove the device again. If the message names another entry, repeat step 3.

**On a network drive with permissions for individual people**, someone can create a folder that the others may not open. Then the person who manages the network drive has to release it.

**If the app reports a key file that this device did not write instead**, and trying again does not help, delete nothing under `keys`: there are files that can be keys of the club. Follow steps 1 and 2. If it still does not work, another board member should try it: their computer may already know a newer device list.

The same message can appear when you change a role, admit a device or use the emergency key. The same order helps there too.

### This computer does not know all changes

When you remove a device, only what **your** computer knows of it by then counts for everyone in the club. Everything else disappears, also for those who already have it. If your computer does not know all changes of the device in an area, the dialog **Remove device** warns you and names the areas. This happens mainly:

- right after the [emergency key](notfallschluessel.md#using-it) or after joining, as long as the first sync has not finished,
- after you [restored a backup](../migration/updates-datensicherung.md#going-back-to-a-backup) or chose [another database file](../funktionen/einstellungen.md#database-path), until the next complete sync,
- after your device got a role that may see more,
- if files are still missing in the folder or have arrived only in part,
- if your device may not see an area at all that the other one edits.

![The dialog "Remove device" with the warning about unknown changes](../assets/screenshots/collaboration-remove-unknown.png){ .screenshot }

This is how the changes are kept:

1. **If the device is lost or stolen, or you no longer trust the person: first take away the device's access to the shared folder.** Change the password of the cloud account and sign the device out there. For a network drive, change the login details. Then you can synchronize without hurry.
2. **If the person still has the device and you trust them:** let it synchronize once more, and wait until the sync program has finished on both computers.
3. **Synchronize completely.** Wait until the sync program of the folder has finished on your computer, and click **Synchronize now** in the dialog. If the warning disappears, you can remove the device.
4. **If the warning stays**, remove the device from another board device that may see these areas and is completely in sync. If the dialog says that this computer may not see an area, or that it could not verify files there several times or they contradict each other, this is the only way. Synchronizing does not help then.
5. **If the warning stays there as well**, the device itself can be the cause: with a modified app the warning can be triggered on purpose. Then don't wait any longer and remove it anyway.

**If it has to be quick**, for example because synchronizing does not work, you can still remove the device. **Remove anyway** only works once you explicitly confirm the possible loss. If an area is added meanwhile, the dialog asks again.

If you have just [given the device its former role back](#was-the-role-already-reduced-earlier), follow the steps above as well. Changes it prepared for this role beforehand do not become valid when you synchronize. **Exception:** an older app version gave the role, and you had synchronized completely before that. Then do not synchronize again, but confirm the possible loss and remove the device at once. In any case, afterwards check the areas from step 6 [of the procedure there](#was-the-role-already-reduced-earlier).

Board devices with an older app version go on removing devices **without a warning**. Update them first.

## Warning: a device may be able to read too much

If changing a role or adding a device stops halfway, the keys for the device can already be in the shared folder. It may then be able to read new data its role is not allowed to see. The error message of the interrupted change already names the device and the areas. After that, the sync status and the **Collaboration** page show the warning until the problem is fixed. Syncing is not affected.

The warning appears on board devices only. There, only accounts with the role **Administrator** see the device and the areas. Other accounts read that an administrator has to look after it.

**Look at the ID in front of the name.** Each device states its person and device name itself when it joins, so one device can be called like another. The ID cannot be forged.

1. **Stay at the computer that shows the warning.** Other board devices may not know about it.
2. **Make the next change there:** repeat the interrupted change, change another role, add a device or remove one. If there is nothing to change, [use the emergency key](notfallschluessel.md#using-it) on this computer once more. After that the keys match the roles again, and the warning disappears.
3. **If you do not know the device**, it may belong to an interrupted admission. Or someone put a file with an invented name into the folder: check who may write there.
4. **If the warning stays**, something in the folder prevents the new keys. Take away unauthorised people's access to the folder, clear the obstacle [as when removing a device](#something-in-the-folder-prevents-the-removal), and repeat step 2 on the same computer.

What was written before the new keys stays readable for the device.

**If using the emergency key stops halfway**, the error message can also name the device you use it on. Use it there once more, and the device becomes a board device. If it was not one before, it shows no warning after the error message. If it is not to get access after all, remove another device that may see the areas on a board device, and add it again, as in the next paragraph.

**If the computer that showed the warning is gone**, remove a device that may see the areas on another board device, and add it again. That always starts new keys. Read [Removing a device](#removing-a-device) first.

**If the app says that it could not check in the folder** whether a device has too many keys, the folder could not be read for some areas at the last change. Make sure that it can be reached and the sync program has finished, and then make another change as in step 2. After a restart of the app this note no longer appears, even if nothing has been checked yet.
