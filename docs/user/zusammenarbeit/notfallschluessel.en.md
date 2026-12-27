---
routes:
  - /collaboration/recover
---

# Emergency key

The emergency key is generated once when you [set up the club](einrichten.md). With it, you regain access to your club data and administration when **no device with the board role** is available any more, for example because the only board laptop was stolen.

You also need it in two cases in which there still are board devices:

- every time [after you removed a board device](#after-removing-a-board-device), even if you trust the person or the device only had the board role earlier, and
- when [data exchange has stopped because there are several device lists](#several-device-lists-data-exchange-has-stopped).

## Keeping it safe

- Keep it like a **safe key**: printed in the club's files, in a bank deposit box, at the chair's home.
- **Don't** store it in the shared cloud folder: whoever has the folder and the emergency key has full access.
- Nobody else can restore it, not even the Open ClubManager developers.

## Using it

Only use it in the three cases above. The device you use it on has the board role afterwards, and with it access to everything.

1. Install Open ClubManager on a device and start setup with **Use the emergency key** (or under **Collaboration → Emergency**).
2. Paste or type the whole text of the emergency key. The lines `club-id`, `root-sign-key`, `root-age-key` and `check` are the important ones.
3. Click **Restore club**.

This device is then a **board device**. If another device was lost or stolen, now keep to this order:

1. **Take away the lost device's access to the shared folder:** change the password of the cloud account and sign the device out there.
2. **Synchronize completely.** Wait until the sync program of the folder has finished, and click **Synchronize now** until everything is in sync.
3. **Only then remove the device**, under [People & devices](personen-geraete.md#removing-a-device).

If your device does not know all changes of the other one yet when you remove it, they are lost for everyone. The app [warns about this](personen-geraete.md#this-computer-does-not-know-all-changes). If synchronizing does not work, you can still remove the device. If one of them was a board device, go on with the next section.

**Is your computer in the device list twice now?** Without a club, it signs up as a new device when it restores one. If it was in the club before, the old entry stays. First synchronize completely, then [remove](personen-geraete.md#removing-a-device) the old entry. You can't mix them up on this computer: the new entry has no menu for removing it, because you can't remove your own device. If the old entry was a board device, go on with the next section.

The emergency key stays valid; keep it safe again.

!!! warning "Removed a device recently?"
    If you need the emergency key although the club still has devices, use it on the device where you last **removed** someone, or on one that already knows about it. First check under **People & devices** there that the list is right and the removed device is no longer shown as active.

    The reason: unless the app shows several lists to choose from, the emergency key confirms the list this device knows at that moment. If the removed device was a board device, its owner can hide the removal from other devices. They can also cause a situation on purpose in which you need the emergency key. If you then use it on a device that doesn't know about the removal, they can read the new data again.

### The recovery was interrupted

On a new device the recovery can stop halfway, for example because the folder could not be reached or the app was closed. Open ClubManager then says: **"The recovery with the emergency key is not finished yet"**. This also applies to devices that got stuck with an earlier version.

To continue, also after a restart:

1. Make sure that the shared folder can be reached.
2. Click **Use the emergency key**.
3. Enter **the same emergency key** and choose **the same folder** as the first time. For another club the app refuses and changes nothing.

Until then the app shows no club data on this device, and you can neither join nor set up a club. If the device had club data of its own before and it was already replaced, its backup (`…-vor-beitritt-…`) is still next to the database. If the recovery stops after the data was replaced, the message names this backup. The backup is a `.db` file and **cannot be restored as it is**, because restoring accepts `.zip` files only. If you need the earlier data again: copy the backup to another folder, not to the shared folder and not to a cloud folder, best to an encrypted drive. Rename the copy to `clubmanager.db`, pack it into a `.zip` file and restore that file in the settings. Afterwards delete the copy and the `.zip` file and empty the trash. After the restore this device is no longer in the club. If it is already in the club's device list, it stays there until an administrator removes it. The steps in detail, and what to settle first, are under [Getting your earlier data back](beitreten.md#getting-your-earlier-data-back). If there still is data, the app asks before it replaces it, and makes another backup first.

These backups are **not encrypted**. As long as the recovery is not finished, the app deletes none of them, and after that not before 30 days are over. This also applies if the recovery worked right away. If you need the data for longer, move the backup to another folder before that ([more about this](../funktionen/einstellungen.md#copies-made-automatically)).

## After removing a board device

If you remove a **board device**, keep to this order. You can skip step 2 only if the device is still there and you trust its owner.

1. **Remove the device** under [People & devices](personen-geraete.md#removing-a-device).
2. **Take away the person's access to the shared folder**, at your cloud provider or in your network. This isn't done in Open ClubManager. For a stolen device this means: change the password of the cloud account and sign the device out there. If the folder belongs to the person's account, or if it is your own second device, there is more to do: see step 2 under [Was the role already reduced earlier?](personen-geraete.md#was-the-role-already-reduced-earlier) If the folder moves in the process, change something about a member **afterwards** and check on **every** other device that the change arrives. This excludes devices on which the app has to stay closed after the move: don't open it there for this either. If it is missing on a computer, that one may still use the old folder: close the app there and switch it over. Whether the removed device is shown as "removed" there says nothing here, because the computer may have known that before the move.
3. **Use the emergency key once more**, under **Collaboration → Emergency** on the same device on which you removed the board device.

The reason: a former board device can still write a second device list in which it keeps the board role. Data exchange then stops for the whole club. After step 3 such a list has no effect any more. Step 2 has to come first: whoever can still reach the folder can delete the file from step 3 before all devices have seen it. Those devices can then stop again.

**The board role can only be taken away by removing the device** and, if needed, [inviting it again with the smaller role](personen-geraete.md#a-role-with-fewer-permissions). Earlier versions also changed the role directly. When you remove such a device, the app warns that its earlier changes will be lost, and names the areas. If you want to remove such a device, you need the emergency key as well and keep to this order: [Was the role already reduced earlier?](personen-geraete.md#was-the-role-already-reduced-earlier)

Only for devices that **never** had the board role, not even briefly, is the emergency key not needed. They cannot write a device list that counts.

## Several device lists: data exchange has stopped

If Open ClubManager reports **"Security warning: data exchange has stopped because there are several device lists"**, two board devices changed independently who has access. This can be an accident. It can also be a former board device that wants to undo its removal or the loss of its role. The app doesn't decide this by itself.

Until it is decided, all of you can keep working, and every device keeps its changes. Afterwards they are exchanged. This doesn't apply to a device that is removed or has fewer permissions in the chosen list: the others then don't take over its changes, or only some of them. If a device was removed or got a larger role in one of the lists, other devices can be affected too: what they already sent under the list you didn't choose no longer counts. The device it was made on sends it again with the next sync, if it may edit the area. Otherwise it stays only on that device. Until the decision you can't admit new devices, change roles or remove devices.

!!! danger "Without the emergency key there is no way out"
    Only the emergency key can decide which list applies. The Open ClubManager developers can't do it for you either.

![Two device lists to choose from](../assets/screenshots/collaboration-fork.png){ .screenshot }

What to do:

1. **Talk to each other**, ideally on the phone: who last removed or admitted a device or changed a role? Only one person uses the emergency key.
2. **If a removed or no longer trusted device could be the cause**, first take away that person's access to the folder at your cloud provider. Otherwise they can write more lists, or delete your decision before all devices have seen it.
3. Open the warning on a board device and click **Decide with the emergency key**.
4. **Compare the lists** as described in the next section. Each one shows who changed it first, which devices have access and which are removed. Differences in access, role and names are highlighted.
5. **Choose the right list**, enter the emergency key and your password, and click **Use the chosen list**.
6. Then check under [People & devices](personen-geraete.md) whether the devices and their roles are right. Changes to devices and roles from the other list that you want to keep have to be made there again.
7. **Compare the permissions of the roles**: **Collaboration → Roles** must show the same as the table [Device roles in collaboration](../erste-schritte/rollen.md#device-roles-in-collaboration); the app says "see" for "view" and "change" for "edit". If a role differs or isn't in the table, the list changed it. This can't be reset in the app, and it applies to every device with that role, including newly invited ones. So immediately give each affected device a role whose permissions match the table under [People & devices](personen-geraete.md#changing-a-role). If the app refuses because the device could then edit less, [remove it and invite it again with the right role](personen-geraete.md#a-role-with-fewer-permissions). If the device could edit more in the past than it can now, for example because the list reduced its role, read [Was the role already reduced earlier?](personen-geraete.md#was-the-role-already-reduced-earlier) before removing it. Don't assign the changed role any more. If the **board** role itself was changed, the app has no replacement for it. If another changed role could edit the **administration** area, [After removing a board device](#after-removing-a-board-device) applies to these devices as well.

### Recognising the right list

A list is only right if **both** are true:

- All lost and stolen devices and all devices of people who left are **removed**.
- You know **every** device with access, it still belongs to the club and it has the right role. An unknown or duplicate device speaks against the list.

That one particular device is removed is not enough on its own. Someone who writes a false list can remove their old device and admit a new one under a familiar name.

**Compare the IDs, not the names.** A list can also change the names of people and devices, including the name of the person who changed it. The ID of a device can't be forged. This is how you check it:

1. Each person opens the warning on their **own** device and clicks **Decide with the emergency key**. This only shows the lists and changes nothing.
2. Their device is marked **"This device"** there. They read out the whole ID below it on the phone.
3. Whoever uses the emergency key compares it with the ID in the list they want to choose.

This only works on devices that already show the warning. If it is missing on a device, its sync app still has to sync the folder, or the app is not up to date yet.

Also note:

- **"This device follows this list"** is not a recommendation. If this device hasn't heard of a removal yet, it follows the wrong list.
- **"First changed by"** only names who made the first change. Further changes in the same list can come from other devices.
- Don't rely on the **time**. It comes from the clock of the other device and is not verified. If that device gave no usable date, the app says that it is unknown.
- **What the app doesn't show yet:** whether a list changed the permissions of a role, and whether it enters a different key for a newly admitted device.
- If the app warns that there are **more lists than shown**, the right one may be missing. Only choose if you are sure you recognise the right one.
- If **this device** is removed in the right list, use the emergency key on a device that still has access in it.

### If no list is completely right

- **Never** choose a list in which an unknown device has access.
- If you know all devices with access in a list and only a removal is missing, choose that list and then remove the device under [People & devices](personen-geraete.md#removing-a-device). If it was a board device, keep to the order under [After removing a board device](#after-removing-a-board-device).
- If an unknown device has access in every list, don't choose yet. First find out who admitted it. In the meantime every device keeps working with its own data.

### If the lists change

If the lists have changed in the meantime, Open ClubManager loads them again and you choose once more. On a device that isn't part of the club yet you have to click once more for this and confirm it first: if there is only one list left by then, the club is restored with it at once, without you seeing it first. Check it afterwards under **People & devices**.

If the warning says that the emergency key was **already used for several lists**, two people used it for different lists. Use it once more for the right one.

### "This device switched to another device list"

This note appears on a device that had followed another list until the decision. Which devices have access may have changed for this device. Compare the list under [People & devices](personen-geraete.md) with what you agreed. If none of you used the emergency key, someone else knows it: clear this up at once.

## Common errors

| Message | Meaning |
|---|---|
| "The emergency key is incomplete or contains a typo" | check the text, especially the `check` line |
| "This emergency key belongs to a different club" | wrong key or wrong folder |
| "The recovery with the emergency key is not finished yet" | [start it again](#the-recovery-was-interrupted), with the same key and folder |
| "This folder belongs to a different club than the recovery you started" | choose the folder from the first time |
| "This device is removed in the device list" | use the emergency key on a device that still has access |
| "… in the club folder in the storage location is in the way" or "This computer has no permission for …" | nothing was changed; [keep to this order](personen-geraete.md#something-in-the-folder-prevents-the-removal) |
| "There is a key file in the storage location that this device did not write" | try again; if the message returns, check who has access to the folder |
