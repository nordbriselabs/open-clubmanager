---
routes:
  - /collaboration/purges
---

# Final erasures

When a member who has left is **erased for good**, their data disappears on every device of the club, including bank details, contact details and loans. This cannot be undone, not even with a backup. So that nobody can erase the data of an active member unnoticed, every device keeps a list of all final erasures it took over.

You find it under **Collaboration → Final erasures**, or via the sync status in the header (**View** next to "Final erasures").

![Final erasures](../assets/screenshots/collaboration-purges.png){ .screenshot }

## What the list shows

| Column | Meaning |
|---|---|
| **Time** | When the erasure was made. **unknown** means: the other device gave no usable date. |
| **What** | Which data was erased, e.g. *Member (master data)*, *Bank details*, *Contact details* or *Loan*. |
| **Member** | The member the data belonged to. Since the data is erased, this usually says **deleted**. **unknown** means: this device did not know the member. |
| **From device** | The device (person and device name) that sent the erasure. For a snapshot, the line below says which device made the erasure according to the snapshot; your device cannot verify that itself. |
| **Source** | **Change**: the erasure came as a normal change of another device. **Snapshot**: your device took over a complete state (when joining or rebuilding) that already contained the erasure. |

The list never shows the erased values themselves: they no longer exist on your device.

## When you are warned

On devices with the **board** role (admin permission), some entries are marked red as a **security warning**, and the sync status shows "Please have a look". You are warned when

- the member had **not left** on your device (no exit date on or before the day of the erasure) and was not deleted; only members who have left may be erased for good,
- your device **did not know** the entry or the member,
- your device **did not receive** an erasure from a snapshot itself. The text then says whether the erasure is **newer or older** than your device's last verified state. This is worded neutrally on purpose: an older erasure can also come from a device that was offline for a while, and a newer one is not automatically fine.

A warning does not change any data: the erasure has already been taken over. It only points you at an erasure you should check. Two board devices may warn differently if they received changes in a different order (for example the exit date only after the erasure).

## What to do about a warning

1. **Talk to the person** who owns the named device: did they erase the member on purpose? Had the member really left?
2. **If everything can be explained** (for example the exit date was entered on another device and arrived later), there is nothing else to do.
3. **If the person cannot explain the erasure** or does not know about it, the device may be lost or misused. Remove it under [People & devices](personen-geraete.md) (**Remove device**). Its changes are then ignored by everyone.
4. Erased data does not come back. If needed, enter it again from your records (for example from the membership application or the SEPA mandate).
