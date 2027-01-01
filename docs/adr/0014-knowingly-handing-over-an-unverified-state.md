# ADR 0014: Knowingly handing over a state that cannot be verified

- **Status:** Accepted; not implemented yet (#945 sync engine, #946 API, #947
  UI and user guide)
- **Date:** 2027-01-01
- **Issue:** #942
- **Refines:** §8.3, §8.4, §15.1 and §15.2 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0005](0005-enrollment-checkpoint.md), sections 2, 6 and 7,
  and [ADR 0010](0010-own-stream-after-lost-acl-branch.md), section 4. It adds an
  exception to both
- **Condition for:** #341 (compaction), see section 7

## Context

After a fork of the access list (ACL), the snapshot a scope started from (its
*base*) may stem from the branch that lost. It may then hold changes of a device
that had no right to make them. The device checks this with the files in the
folder. If a file is gone, it can show neither that the state is fine nor that it
is wrong: the state is **not checkable**. The scope goes on receiving and sending,
but an approval that would need this state fails (#937; #938 and #939 add cases).

If every admin device is in this situation and the files never come back, the
club can admit nobody. The recovery kit on a fresh device helps only while the
folder holds a snapshot that can be checked. Anybody who may write to the folder
can delete that one too.

There is no proof to be had. Field clocks name authors, but a manipulated device
that was an admin only on the lost branch can have written a snapshot with any
authors in it. So only a person can decide to go on. This ADR says how, and makes
sure that nobody later takes that decision for a check.

### What was checked

Code of `main` at `6b04681`. **Tested** means throwaway tests against real
nodes, based on `hiddenVoid` of `basedue_approve_test.go`. They are not part of
this PR. In tests 1 to 4, `base_due` was cleared by hand, which stands for a
handover without any mark. **Read** means only read in the code.

| # | Finding | How |
|---|---|---|
| 1 | The new device knows the lost ACL version: it accepts the state as `unproven`. If the files of that version are gone from the folder: it accepts it as **`accepted`**, like any good one. | tested |
| 2 | In both cases the new device, an admin, then wrote ordinary snapshots from this state and approved a third device. That one got the unauthorised member as well. So `unproven` alone stops neither. | tested |
| 3 | When all files came back, the new device kept the unauthorised member. Nothing there checks an `unproven` base again. | tested |
| 4 | If the files come back between the approval and the first sync, the scope stays incomplete with the security warning `pinned_snapshot_invalid`. | tested |
| 5 | Today's app treats a snapshot with an unknown `type` in its header as invalid, for an approval as well as in a checkpoint. In a checkpoint it loads nothing and warns (`pinned_snapshot_invalid`). | tested: `checkSnapshot`, `signedSnapshot` and `startPinned`, no whole approval or join |
| 6 | If the folder holds no snapshot of the scope at all, an approval with `base_due = 1` **succeeds**, with `kind: "streams"`. The new device gets nothing wrong, but has no base and did not start. The approval also succeeds if the only one left is invalid. | tested |
| 7 | `recheckBase` passes a base at once if the device knows no lost version. So `base_due` alone would not last on the new device of finding 1. | read |
| 8 | A rebuild accepts no other base in place of a pinned snapshot that is only not checkable (ADR 0005, section 7). | read |
| 9 | The checkpoint is decoded strictly: an unknown field or another `v` makes the join fail for good. | read |
| 10 | Recovery kit on a fresh device: it works with a good snapshot in the folder and not without one (`TestBaseDueAllAffectedKit`, branch of #938). | tested by the implementer of #938, test read here |

Findings 1 to 3 answer the main question of #942: **the new device cannot be left
to find out by itself.** It needs a signed statement.

## Decision

An admin may hand over a state that is not checkable to one new device, after
seeing what is not known about it. We call this an **unverified handover**. It
changes no verdict anywhere: the state stays unverified on the approving device,
on the new one and in the folder.

### 1. When it is offered

All of this must hold. The device checks it again when the consent arrives.

1. **No start that can be checked.** The ordinary rules (§8.4) find none from which
   the new device reaches every floor (#943). If there is one, the app uses it and
   does not ask. A consent sent anyway is ignored.
2. **Not checkable, not wrong.** At least one scope the new device may read is
   concerned for one of these reasons:
   - its base is due to be checked and neither verdict is possible (§8.3);
   - the state lies over a **known** void segment (#751), or may lack changes that
     count, and no replay is possible (§15.1);
   - the base may hold values of a device that could write snapshots only on the
     lost branch (#944), and no replay is possible;
   - the approving device got its own state by an unverified handover.
3. **Nothing else is in the way.** Every other condition for a snapshot that is
   written to be pinned still holds: no open fork, no block after a restore, no
   pending check after a change of branch, no own change missing, own streams
   settled, floors reached, no stream that waits, nothing unsent. A snapshot owed
   after a restore (§8.4) is no obstacle if it is owed only for a reason of point 2;
   the debt stays.

**There is no consent for a state shown to be wrong.** That is the case if

- the check says so (`baseLacks`): a replay differs, or the base covers an invalid
  segment or names a void one as a position;
- a position the device would sign is known to be a void segment;
- an invalid segment below the base is on record (`sync_base_invalid`) while the
  base is due;
- the scope is in `sync_rebuild_pending`, for whatever reason.

A known void segment **below** the positions is different. It shows that somebody
wrote without the right, not that the state holds the change: an honest device
passed over it. So it may be handed over, and the person is told that the segment
exists, not only that it may.

With a base in doubt, `kind: "streams"` is no start either (finding 6). Such an
approval fails or takes the way of this ADR.

### 2. What the person sees and confirms

The refused approval names, without any content of the data and without full
local paths:

- the scopes;
- per scope the missing files, by their path in the folder, and known void segments;
- the devices whose changes may be there without the right: those that could write
  only on a known lost branch, and those that could write snapshots only there. If
  the device knows no lost version, it cannot narrow this down. It then names every
  device with a missing segment and says so;
- that the list may be **incomplete**. A manipulated former admin device may have
  put in anything, under any name;
- the **state ID** (below).

Before the handover the app names the better ways, in this order: bring the files
back; approve with an admin device that is not affected; use the recovery kit on a
fresh device, if the folder still holds a snapshot that can be checked. For the
first one it says: bring back **all** missing files, older snapshots too. A
segment alone may only show that the state is wrong. Then there is no handover any
more, and without a snapshot to rebuild from the scope can stop receiving.

The handover is a step of its own and never preselected. No text says "checked"
or "safe".

**State ID.** `sha256:<b64>` over the domain string
`ocm.unverified-handover.v1\0` and the canonical JSON of:

- club, approving device, new device and the hash of its pinned request;
- the scopes the new device may read, and for each concerned scope the reason, path
  and hash of the base, the missing and the known void segments, and the devices
  named;
- the hashes of the ACL versions the device knows outside its chain.

It is no secret and no permission, only a comparison: consent counts for exactly
what was shown. The safety code and the count of wrong attempts (§17.2) work as
before, also on the second call.

Not part of it, on purpose:

- **Ordinary positions.** Changes that arrive meanwhile are verified segments.
  Asking again for each could go on forever in a busy club. A new *missing* file
  does change the ID.
- **The ACL head.** The approval itself moves it, and an interrupted approval has to
  go on with the same consent.

### 3. Per approval, and after an interruption

- The state ID is stored with the planned checkpoint (`sync_issued_checkpoints`)
  before the ACL version is written. It is not valid for any other device.
- Once the checkpoint is stored, it is uploaded unchanged, as today.
- If the approval stops before that, resuming works out the ID again. If it is the
  same, the approval goes on. If a start that can be checked exists by then, it is
  used. Otherwise **nothing is written**, and the admin is asked again. The device is
  in the ACL by then: the admin confirms the new state or revokes the device.
- A restore drops a stored consent that has no checkpoint yet. The restored data is
  another state.

There is no standing consent, no setting, and none for the whole club.

### 4. How the state is marked: a snapshot type of its own

The approving device writes a new snapshot of its present state for each concerned
scope. Its header has

```
"type": "snapshot-unverified"
```

instead of `"snapshot"`. Everything else is as in §15.1: path, fields, encryption,
signature. The checkpoint stays at version 1 and pins path and hash.

- **Signed and confirmed.** The header is covered by the signature of the approving
  device and bound to the content. The file hash is in the checkpoint, and so in the
  confirmation code. Nobody with access to the folder can add or remove the mark.
- **It does not depend on what the new device knows** (finding 1).
- **Code that does not know the type refuses it** (finding 5). That holds for old
  apps and for every place in our own code that nobody thought of. A flag in an
  ordinary snapshot would fail the other way round: whoever forgets to read it takes
  the state for a good one.

Only these uses are allowed, and only on a device whose checkpoint pins exactly this
file and was written by the author of the snapshot:

| Use | Result |
|---|---|
| Start of the scope on joining | yes, marked (section 5) |
| Comparison when that device checks its base again | yes |
| Rebuild of that device for another reason, such as a revocation | only if no other base is usable; the mark stays |

For everything else, and for **every other device**, it is no valid snapshot. It is
never S0, never a base for joining or for a rebuild, and never a reason for or
against another snapshot, even if a replay would match. It does not stop another
admin device from approving, and it does not count when a device decides whether a
snapshot is due. The approving device does not record it in `sync_own_snapshots`, and
may not use it for its next approval either: that needs a new consent and writes a
new file.

On the approving device nothing changes: `base_due` and every record stay, and it
still writes no other snapshot of the scope.

### 5. The new device

In the transaction that loads the snapshot, the device records that the base is
**unverified**: `accepted = 'unproven'`, `base_due = 1`, and a mark that says why
(new column, set by #945). While that mark is set:

- The scope works: it receives, sends and may be written. The floors are reached,
  since the snapshot was written at the positions they name.
- The status names the scope as *not verified*, with the device that handed it over.
  It is never shown as simply complete.
- **The device vouches for nothing.** It writes no periodic snapshot, no ordinary one
  for an approval, and has no settled state (§15.1).
- **Its positions prove nothing** in any stream the base covers, later ones included.
  Another snapshot is checkable only if every segment it covers can be read. The
  narrower rule of #938 (a missing file alone is no suspicion) does not apply here:
  this device may not know the lost version that makes a file suspicious.
- The purge marks of the snapshot are listed as on every join (§15.1).

**The mark goes only** in the transaction that rebuilds the scope from another base
by the ordinary rules, or when a replay from a snapshot that provably covers no void
segment (S0) yields exactly this state. All segments in between have to be read for
that. It does **not** go because no lost version is known, no void segment is found,
the base is missing, the base names an early version, or after a restart, a new ACL
version or a rebuild from the same base. `recheckBase` must not use its short cuts
here (finding 7). A restore takes the mark with the data it belongs to.

**When the files come back.** Both devices check again on every sync.

- The approving device does what §8.3 says already: it rebuilds without the
  unauthorised changes and keeps its own.
- The new device does the same. For this, its pinned entry counts as
  `kind: "streams"` once the pinned snapshot is an unverified one: any valid base
  may replace it, older ones too. The floors stay. That is safe, as a base for
  `streams` is checked just as strictly and every later segment is read. Without this
  rule the device could never recover (finding 8).
- The same rule holds if the state turns out to be wrong **before** the first sync, or
  the replay on joining differs. Here that is no sign of an attack by the approving
  admin, who had said so. So there is no security warning against that device
  (finding 4). Any other deviation of ADR 0005, section 7, warns as before.

"Files" means the missing segments **and** a base that can be checked. Without such
a base nothing can be rebuilt (section 8).

### 6. An admin device that started this way

It may use the same way, with the same conditions and a new consent for each new
device. Otherwise the club would depend on one device again. It cannot always tell
which devices are in doubt; section 2 says what it shows then. The new snapshot is
marked like the first. So a state may pass through several hands, and the mark goes
with it every time.

### 7. Compaction (#341)

- An unverified snapshot is never the base C and never S0 of a compaction.
- A device whose base is unverified or due deletes nothing in that scope.
- It is kept like a valid one while it is newer than C, and its frontiers go into
  `L[d]`. A join may still need it and the segments after it (ADR 0010, section 4).
- The way out has to work before compaction does: #945 to #947 come before #341.

**Open for #341:** an admin device that is not affected may delete segments that an
affected one would need to lose its mark. The addendum to ADR 0004 has to say how
such a device recovers, or that it is invited again.

### 8. What it does not cover

- **#934** (a device *followed* the lost branch, and its base is gone). Its scope is
  in `sync_rebuild_pending`, its positions are unchecked themselves, and they must
  not become floors. So there is no handover. #934 separates "wrong" from "not
  checkable". What then leaves the pending state and is due like a base here is
  covered by section 1 without a new rule. What stays pending is not, and #934 has to
  name it as a limit.
- **#761** (an own segment is missing). The state may lack changes the position
  claims. #759 settles that by sending them again. Where that way is closed, this ADR
  opens none.
- **Shown to be wrong, and no base left.** There is no way to admit a device. The app
  must not hand over what it knows to be wrong. The club has to find an older
  snapshot, for example in the version history of the folder, or start anew.
- **Devices admitted before this ADR.** If an older app version handed such a state
  on, it carries no mark. Migration 65 makes the base due on a device that knows a
  lost version (§8.3). One that knows none cannot notice.
- **An admin device that does not know the lost version at all** (§8.3, "Memory";
  #753). It cannot see that anything is in doubt, and its approval is an ordinary
  one. This is an existing limit of snapshots in general. It does not concern a state
  that was handed over under this ADR: that one is marked for every device.

## What a new device may receive

The app and the user guide have to say this plainly. In the concerned scopes the
state may

- hold rows, values and bank details written by a device without the right;
- lack what such a device deleted, or what it finally erased. Nobody can restore an
  erased value from it;
- lack changes that do count, and still hold values that were erased by a purge that
  counts;
- name false authors, so that the history does not help to find them.

It may also be completely correct. The app cannot tell, and says that.

- **It spreads no further by itself.** Other devices get segments, not this state.
  But a person who saves a value seen there writes it under the own name, and then it
  counts everywhere.
- Until the files are back, the two devices may differ from the others. Changes to a
  row only they have wait on the others.
- The new device gets only keys of scopes its role may read. That does not change.
- The person should go through the data before using it: bank details first, then new,
  changed and missing members.

## Honest clubs

- A club whose files are all there never sees the question: a replay decides. The
  same goes for a missing file that cannot be a void segment (#938).
- It can hit an honest club: a fork, then files deleted by mistake or lost by the
  cloud client. Nothing unauthorised may ever have happened. The club can then admit
  devices again and loses nothing.
- **The price is lasting.** If the files never come back and every admin device is
  affected, each approval asks again, no ordinary snapshot of the scope is written,
  and it is not compacted. Erased values then stay in the folder, encrypted.
  An affected device gets rid of the mark by being revoked and invited again by an
  admin device that is not affected, if there is one.
- **Open:** a club without any such device has no guided way to start over with its
  data. The app cannot leave a confirmed club and keep the data. This needs an issue
  of its own, and it is not a reason to drop the mark.

## Old app versions in the same club

| Old app is | What happens |
|---|---|
| a member, any role | It ignores the unverified snapshot and syncs as before. Nobody is stopped. |
| the new device | The join succeeds, but it refuses the pinned snapshot: nothing of the scope is loaded, it is incomplete, with a security warning. After the update it starts, marked. |
| the recovery kit on a fresh device | Does not start from it. The same holds for new apps. |
| an admin device that is not affected | It approves from its own state, which is the better way anyway. |
| an **affected** admin device | It does not know this ADR. A version without #938 and #939 may hand on the same state **without a question and without a mark**. Nothing in the folder can prevent that. |

So update all admin devices first, and install the current version on the new device
before inviting it. The dialog says the second, and the version notes say both. The
approving device cannot see the version of the new one.

- The protocol version, the schema version and the checkpoint version stay. A higher
  schema version would be wrong: older admin devices would stop every approval at such
  a file (`ErrSnapshotNewer`).
- **For #571:** here "an older app refuses the new format" is the wanted behaviour,
  not "it waits". Whatever #571 decides for snapshot headers, a device must never use
  an unverified snapshot as an ordinary one. The type is to be listed there.

## Threats

| Attempt | Result |
|---|---|
| Delete files until all admin devices are affected | Causes the question, which a person decides. It cannot cause a handover. |
| Delete the files of the lost ACL version too, so that the new device suspects nothing | No effect, the mark is in the snapshot. |
| Remove the mark, or add it to an ordinary snapshot | Breaks signature and hash. |
| Point other devices to the unverified snapshot | It counts only for the device whose checkpoint pins it. |
| Get a consent used for another device or after files changed | The state ID differs; nothing is written. |
| Delete more files after the consent | The same, as long as no checkpoint is stored. After that the handed-over state is fixed by its hash. |
| A manipulated approving admin leaves the mark out | Possible, and no new power: an admin with `rw` can sign any state already (§15.1). |
| The device that lost its rights wants its changes to live on | It can gain: after a consent they reach one more device. That is the **accepted risk** of this ADR. It stays visible, per device, and ends when the files are back. |

Anybody who can read the folder sees from the header type that a handover took
place, not for which person. We accept this.

## Consequences

- The club can admit devices again in every case of section 1, also without any
  snapshot that can be checked.
- No state becomes verified by a decision. The mark has one way in and two ways out.
- New code in sensitive places: a second snapshot type, a local column and its
  migration, the rule for `streams` in a rebuild, and the consent in the approval.
  #945 gets the `security-reviewer`.
- Each handover writes one more full snapshot per concerned scope.
- **Assumed, to be shown by the tests of #945:** that the new device reaches all
  floors; that both devices lose the unauthorised change and keep their own once all
  files are back, also if the new one does not know the lost version and if a floor
  names the void segment; and that an app from before this ADR behaves as in the
  table above over a whole join, not only for the single checks of finding 5.

### Changes to other documents

This ADR changes no other rule text, as nothing of it is built. §8.3, §8.4, §15.1,
§15.2 and §20 of the specification and `docs/data-model.md` follow with #945. ADR
0005 and ADR 0010 point here.

### The issues that follow

- **#943:** a scope whose base is in doubt must not be approved with
  `kind: "streams"` (finding 6). Checking the files from segment 1 on does not catch
  it if they are all there.
- **#945:** the type of section 4, the mark and its two ways out, `streams` for a
  rebuild, no false warning, the test that a new admin device writes no ordinary
  snapshot and approves nobody without a new consent (finding 2), and the tests with
  an older app. "Complete" there means "all floors reached"; the status says *not
  verified*. It also needs #939, which changes the same check.
- **#946:** the answer also names known void segments, and says if the list of devices
  could not be narrowed down.
- **#947:** also says to bring back older snapshots together with the segments, that
  the new device needs the current version, and what to look at afterwards.
- **#944:** no change.

## Alternatives considered

| Alternative | Why not |
|---|---|
| Recovery kit only | Works only while the folder holds a good snapshot, and anybody with access to the folder can delete that. It stays the better way where it works. |
| Prove it with the clocks of the fields | A manipulated former admin device can name any author. A wrong proof would turn into a verified state. |
| Clear `base_due` on request | One click would make the state verified for good: for snapshots, for all later approvals, and for compaction, which would then delete the evidence. Nothing would be corrected when the files come back. |
| Start a new club | Gives up history, devices, keys and the recovery kit, and the app has no guided way for it. The state taken along would be just as unverified, but nobody could see it any more. It remains for the cases of section 8. |
| Let the new device find out by itself (`unproven` as today) | Fails without the files of the lost version, and does not stop snapshots and approvals (findings 1 and 2). |
| A new field in the checkpoint (version 2) | Only the new device reads it. The snapshot in the folder would look ordinary to all others. An older app on the new device would fail the join for good (finding 9). |
| A flag in the ordinary snapshot header | Old apps refuse it as well. But in our own code one forgotten check would make it a good snapshot. |
| A directory of its own | Old apps would not see it, but the checkpoint accepts only snapshot paths, so it would need version 2. |
| Consent once for all devices, or for a period | The state in question changes, and the question would be forgotten. |
| Ask for the recovery kit or a second admin as well | Neither can check the data. Many clubs have one admin device, and the kit should leave its safe as rarely as possible. |
| Lower the floors so that an older snapshot will do | The new device would silently lack changes the admin has seen (#943). |
| Hand over without the changes of the doubtful devices | Nobody can separate them: authors may be false, and overwritten values are gone. |

## Hard limits

- **User data belongs to the user.** The snapshot is encrypted and goes only to the
  folder the club already uses. Nothing is discarded on any device. Dialog, status and
  log name scopes, files and devices, never contents.
- **Security first.** Every doubt stops the approval until a person decides, and every
  other device ignores the result. What is known to be wrong is never handed over.
- **No cost.** No service, account or dependency. No new network traffic.
