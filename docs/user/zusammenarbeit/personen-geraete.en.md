# People & devices

Under **Collaboration** you find the tabs **Overview**, **People & devices**, **Invites**, **Roles** and **Emergency**. Only the **board** may invite people, change roles and remove devices.

## Inviting a person

1. **Who and which role:** the person's name and their role (board, treasurer, secretary, coach, equipment manager). Open ClubManager shows what the role may do.
2. **Folder access:** give the person write access to the shared folder at your cloud provider. This isn't done in Open ClubManager, but you get step-by-step instructions for Nextcloud, OneDrive, Dropbox or Google Drive.
3. **Invite code:** give the person the 26-character code **only in person or read it out on the phone**. Don't send it by e-mail, messenger or text message: someone who can change the code on its way could otherwise attack the join. That is why Open ClubManager offers no e-mail text.

The code is valid for **7 days** and works **once**. The person needs the **current version** of Open ClubManager. Open invites are listed in the **Invites** tab, where you can **withdraw** them.

!!! tip "Update all board devices first"
    Update Open ClubManager on all devices with the board role before you invite new people. A board device with an older version creates invites with the old, weaker safety code.

Invites created with an older app version or before a backup was restored are shown as **outdated** in the **Invites** tab. They no longer work; create a new one if needed.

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

### A role with fewer permissions

If the new role would no longer let the device edit an area, Open ClubManager doesn't change the role. Example: a treasurer becomes a coach. The reason: with a modified app the device could otherwise go on using its old permissions. Only once it is removed do its later changes no longer count. The dialog guides you through these steps:

1. **Sync once more**, as long as you trust the person: they wait until their device shows **"Everything is in sync"**. Then click **Synchronize now** on your device and wait until that has finished too. Whatever hasn't reached your device when you remove theirs is lost. If you no longer trust the person, remove the device at once.
2. **Remove the device.** If it was a board device and you no longer trust the person, follow the note under [Removing a device](#removing-a-device).
3. **[Invite the person again](#inviting-a-person) with the new role.**

On the same computer the person can't join again with the old database file. They first enter a **new file** under [Settings → Database path](../funktionen/einstellungen.md#database-path), for example `club-new.db`, and save. Then they join [like a new device](beitreten.md). They create further user accounts there again. The old file still contains all previous data: it should be deleted once joining has worked.

What the person has already seen can't be taken back.

### Was the role already reduced earlier?

Earlier versions changed a role even if it let the device edit less than before. With a modified app such a device can go on using the old permissions. If you trust the person, there is nothing to do. If you no longer trust them, remove the device in this order:

1. **Take away the person's access to the shared folder** at your cloud provider.
2. **Give the device its former role back** under **Change role**.
3. **Remove the device** right after that. If it had the board role, then [use the emergency key once more](notfallschluessel.md#after-removing-a-board-device).

!!! danger "Don't skip step 2"
    If you remove the device while it has the smaller role, the changes it rightly made **earlier** in the areas it lost disappear for everyone too. Step 1 has to come first, so that the person can't read new data with the old role.

## Removing a device

If a device is lost or stolen, or someone leaves their position: **People & devices → Remove device**, and choose the reason.

Afterwards:

- The device receives **no new data**.
- Changes it makes from now on are **ignored** by everyone.
- What is **already** stored on the device cannot be deleted.

!!! warning "Was it a board device? Use the emergency key afterwards"
    If a **board device** was lost or stolen or is no longer trusted: first remove the device here, then take away the person's access to the shared folder at your cloud provider, then [use the emergency key once more](notfallschluessel.md#after-removing-a-board-device). Otherwise the removed device can stop data exchange for the whole club. This also applies if the device only had the board role earlier. In that case read [Was the role already reduced earlier?](#was-the-role-already-reduced-earlier) first.

!!! danger "Loss or theft: report the data breach"
    If a device with member data gets lost, this may be a data breach that must be reported to the data protection authority within **72 hours** (Art. 33 GDPR). Disk encryption reduces the risk considerably.

You can't remove your own device. There must always be at least one device with the board role.
