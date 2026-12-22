---
routes:
  - /collaboration/recover
---

# Emergency key

The emergency key is generated once when you [set up the club](einrichten.md). With it, you regain access to your club data and administration when **no device with the board role** is available any more, for example because the only board laptop was stolen.

You also need it in two cases in which there still are board devices:

- [after you removed a board device](#after-removing-a-board-device) you no longer trust, and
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

This device is then a **board device**. Next, remove all lost devices under [People & devices](personen-geraete.md#removing-a-device). If one of them was a board device, go on with the next section.

The emergency key stays valid; keep it safe again.

## After removing a board device

If a **board device** was lost or stolen, or you no longer trust its owner, keep to this order:

1. **Remove the device** under [People & devices](personen-geraete.md#removing-a-device).
2. **Take away the person's access to the shared folder**, at your cloud provider or in your network. This isn't done in Open ClubManager. For a stolen device this means: change the password of the cloud account and sign the device out there.
3. **Use the emergency key once more**, under **Collaboration → Emergency** on the same device on which you removed the board device.

The reason: a removed board device can still write a second device list in which it is not removed. Data exchange then stops for the whole club. After step 3 such a list has no effect any more. Step 2 has to come first: whoever can still reach the folder can delete the file from step 3 before all devices have seen it. Those devices can then stop again.

For devices with another role the emergency key isn't needed; they cannot change the device list.

## Several device lists: data exchange has stopped

If Open ClubManager reports **"Security warning: data exchange has stopped because there are several device lists"**, two board devices changed independently who has access. This can be an accident. It can also be a removed board device that wants to undo its removal. The app doesn't decide this by itself.

Until it is decided, all of you can keep working. Changes are kept on each device and are exchanged afterwards. Until then you can't admit new devices, change roles or remove devices.

!!! danger "Without the emergency key there is no way out"
    Only the emergency key can decide which list applies. The Open ClubManager developers can't do it for you either.

![Two device lists to choose from](../assets/screenshots/collaboration-fork.png){ .screenshot }

What to do:

1. **Talk to each other**, ideally on the phone: who last removed or admitted a device or changed a role? Only one person uses the emergency key.
2. Open the warning on a board device and click **Decide with the emergency key**.
3. **Compare the lists.** Each one shows who changed it, which devices have access and which are removed. Devices that differ between the lists are highlighted.
4. **Choose the right list**, enter the emergency key and your password, and click **Use the chosen list**.
5. Then check under [People & devices](personen-geraete.md) whether everything is right. Changes from the other list that you want to keep have to be made there again.

### Recognising the right list

- The right list is the one in which all lost and stolen devices and all devices of people who left are **removed**. If the club has stopped because a removed device wrote a second list, choose the list in which that device is **removed**.
- **"This device follows this list"** is not a recommendation. If this device hasn't heard of a removal yet, it follows the wrong list.
- Don't rely on the **time**. It comes from the clock of the other device and is not verified.
- Names of people and devices can occur twice. Then compare the **ID** next to them.
- If the app warns that there are **more lists than shown**, the right one may be missing. Only choose if you are sure you recognise the right one.
- If **this device** is removed in the right list, use the emergency key on a device that still has access in it.

If the lists have changed in the meantime, Open ClubManager loads them again and you choose once more. If the warning says that the emergency key was **already used for several lists**, two people used it for different lists. Use it once more for the right one.

### "This device switched to another device list"

This note appears on a device that had followed another list until the decision. Which devices have access may have changed for this device. Compare the list under [People & devices](personen-geraete.md) with what you agreed. If none of you used the emergency key, someone else knows it: clear this up at once.

!!! warning "Removed a device recently?"
    If you need the emergency key although the club still has devices, use it on the device where you last **removed** someone, or on one that already knows about it. First check under **People & devices** there that the list is right and the removed device is no longer shown as active.

    The reason: unless the app shows several lists to choose from, the emergency key confirms the list this device knows at that moment. If the removed device was a board device, its owner can hide the removal from other devices. They can also cause a situation on purpose in which you need the emergency key. If you then use it on a device that doesn't know about the removal, they can read the new data again.

## Common errors

| Message | Meaning |
|---|---|
| "The emergency key is incomplete or contains a typo" | check the text, especially the `check` line |
| "This emergency key belongs to a different club" | wrong key or wrong folder |
| "This device is removed in the device list" | use the emergency key on a device that still has access |
| "There is a key file in the storage location that this device did not write" | try again; if the message returns, check who has access to the folder |
