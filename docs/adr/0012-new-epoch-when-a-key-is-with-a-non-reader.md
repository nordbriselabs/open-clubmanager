# ADR 0012: A new epoch when a non-reader may have the current key

- **Status:** Accepted; not implemented yet (#615)
- **Date:** 2026-12-23
- **Issue:** #615
- **Refines:** §9 and §17.3 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0009](0009-acl-fork-decision-and-skipped-epochs.md) and
  [ADR 0011](0011-new-epoch-when-a-device-gains-write-rights.md); adds a third
  reason for a new epoch

## Context

`mutate` writes all key files before the version of the access list (ACL), so
that a listed device always finds its keys. If a device is to read a scope for
the first time, the key of the **current** epoch is among them. If the version is
then not published, or loses against a competing one, the files stay in the
folder.

The next version is compared only with the version it follows. The device was no
reader there, so it "loses" nothing and no epoch starts. It keeps a key its role
does not allow and can read **new** data of the scope. Nobody is told.

### What was checked

Code of `main` at `6da6e20`. **Tested** means: throwaway tests against real
nodes, with today's code and with a prototype of the rule below. Neither is part
of this PR. **Read** means: only read in the code.

| # | Finding | How |
|---|---|---|
| 1 | Role change to treasurer fails at the ACL version, then the device becomes secretary: it has the current key of `finance` and `members.bank`. The same if another admin device, or the first one after a restore, makes the second attempt. | tested |
| 2 | The same after resetting the roles with the recovery kit, and after a version that failed with `ErrLostConcurrent`. | tested |
| 3 | The same if admitting a device fails and another version follows: a device nobody lists has the current keys of its whole role. | tested |
| 4 | With the rule, no file that existed before the second attempt opens the current epoch, in all cases of 1 to 3, also if the device deleted its files. **One exception:** another admin device that does not know the attempt (section 4). Readers and `root` had all current keys. | tested |
| 5 | Repeating the change with the same role starts no epoch beyond the one it starts today. Three versions, each with a new foreign file, started three epochs; the next one started none. | tested |
| 6 | A version may admit a device and start an epoch at once. All devices agreed, and a change written offline before it still counted. | tested |
| 7 | **An existing bug gets in the way.** `startPinned` in `engine/pinned.go` demands the keys of all epochs, also of skipped ones, which a device may lack (ADR 0009, section 2). A scope then never starts on a new device and is never rebuilt after a fork. Today's code does this already, also without a fork. | tested |
| 8 | `checkEpochs` allows epochs to grow in any version. Older apps were not run. | read |

## Decision

### 1. When a new epoch starts

In **every** new ACL version, whatever it changes and whether an admin device or
the root key signs it, `mutate` checks each scope `S`. If `S` gets no new epoch
for another reason and **a device that may not read `S` in the new version may
have the key of its current epoch**, `S` gets a new epoch.

- "Current" is the epoch in the version the new one follows: on a fork, the end of
  the chosen branch.
- "May not read" includes devices that are revoked or not listed at all. `root`
  always may.
- Several reasons in one version start one epoch.
- Keys of earlier epochs are no reason. They open only data from before.
- A change with the same role finds the device among the readers, and removing a
  device starts an epoch anyway. Neither gets an additional one.

The epoch follows the rules of ADR 0009, section 2, and ADR 0011, section 2. An own
aborted attempt may be used again under their conditions: all recipients of its
files must still be readers.

### 2. Who may have the key

A device counts if one of these three sources names it:

1. **The folder.** `keys/<S>/<current epoch>/` holds a key file or key copy (§6)
   with its id. Only the name counts, since nobody else can open the file.
   Names that do not match §6 exactly are ignored, or a file of the operating
   system would start an epoch with every version.
2. **The device's own record.** Before it writes the first key file, the device
   that makes the change stores for each file the scope, the recipient and the
   `key_checks` entry of the key. If that fails, nothing is written. The entry
   identifies the key; the epoch number may stand for another key on another
   branch. Rows are kept until the device leaves the club. An old one does no
   harm, because its entry is never the current one again on that branch.
3. **Known ACL versions**, in the chain or beside it: one that has the same
   `key_checks` entry for the epoch and lets the device read `S`. This covers
   `ErrLostConcurrent` and forks on every device that knows the lost version.

Source 2 closes the case that the device reads its file and deletes it. Source 3
does the same for lost versions, also on other admin devices.

### 3. Foreign files must not stop the club

Anyone with write access to the folder can create a file under the name of a
device. It is not possible to tell it from a real one, so it counts. The new epoch
is the first one without any file, so the same file never counts twice: **at most
one new epoch per scope and version**.

Today a version that changes no rights needs no new epoch and works also if the
next 64 epochs are occupied. That has to stay so, above all for the kit at a fork.
So if the epoch is needed **only** by this ADR and fails with `ErrKeyConflict`
(more than 64 occupied epochs, or the files read back are not the own ones):

- the same change is published without the new epoch for these scopes,
- the caller MUST be told the scopes and devices; it is never silent,
- the next version tries again, because the sources still name the device.

If the epoch has another reason as well, or anything else fails, nothing is
published, as today. The limit of 64 was tested, the read-back was not.

### 4. Another admin device, or a restored one

- **Another admin device** has sources 1 and 3. It misses the device only if
  **both** hold: the version was never published, and the file is not in the
  folder, because it was deleted or has not arrived. Then no epoch starts, and the
  device can read on. The next version made on the device of the first attempt ends
  it, whatever it changes (tested).
- **A restored database** takes over the records of the replaced one and keeps its
  own. They become part of the marks of §8.4, also of those kept for a later
  restore. Without a readable replaced database sync stays blocked, so such a
  device makes no version at all.
- A **new device**, also one recovered with the kit, is like another admin device.

We accept the rest. It needs an aborted change, a manipulated app that reads and
deletes the file, and another admin device for everything that follows. The guide
says: after a failed change, make the next one on the same device.

### 5. Clubs that are already in this state

There is no separate repair. The first version of any kind made on an updated
device ends it if the file is still in the folder or the lost version is known.
Nothing records earlier attempts. If a deleted file is suspected, removing a device
that could read the scope starts a new epoch.

No device writes a version on its own for this: two admin devices doing so at the
same time would cause an ACL fork and stop the club.

## Relation to other rules

- **ADR 0009:** its rules stay. Its rejected alternative "another epoch when the kit
  decides" is not taken up as a way to distribute keys. But the version of the kit
  is a version like any other, and may now start an epoch.
- **ADR 0011:** "a new device starts none" still holds for its rights. The version
  that admits it may start an epoch for another device (finding 6). Kit versions
  "without changes" start none, unless one of the sources names a device.
- **`ErrLostConcurrent`:** the error and its meaning stay. The author has the record
  and usually the lost version.
- **Admitting a device:** it needs no rule of its own. If admission fails and is
  repeated at once, the device is a reader and no epoch starts. If another version
  comes in between, that one starts an epoch, and the device later gets all keys.
- **Resetting the roles:** same. The kit has no memory of its own, so section 4
  applies if the second attempt runs on another device.
- **#515:** more epochs start, so two branches may more often start the same one if
  the folder is synced late. Section 5 of ADR 0009 covers that. If #515 lets the kit
  continue an earlier version of a branch, that version is the one followed.
- **#554:** a higher epoch without a loss of read access is normal. The report
  has to stay neutral, as planned there.

**After a fork more changes of the losing branch stop counting.** If the losing
branch gave a device keys, the chosen one now starts an epoch. Changes written on the
losing branch that name this version number or a later one have the old epoch and
are void. They stay only on the device of their author until sending them again is
implemented (ADR 0010, section 2; ADR 0011, "ACL fork and recovery kit").

## Format, migration, older apps

- **No file format and no rule for readers changes.** Only when a writer starts an
  epoch is new. §8.2 rule 4 allows it already.
- **A new migration** adds a local table for the record of section 2: scope,
  `key_checks` entry, recipient. It holds nothing secret, is never synced and starts
  empty. It is emptied with the other tables of a club. `sync_key_files` cannot hold
  it: it has only files of new epochs, and a restore or an accepted version deletes
  them.
- **Finding 7 has to be fixed first**, as its own change: a missing key of a skipped
  epoch must not keep a scope from starting. This ADR causes more skipped epochs.
  With the prototype and that fix, one of the engine tests still failed, for the
  reason named above under "After a fork".
- **Older apps as readers** accept the versions. They still have finding 7.
- **Older apps as admin devices** follow no part of this and record nothing. Updated
  devices accept their versions. So the admin devices are updated first, as in
  ADR 0011.

## Limits

- Data of earlier epochs, and everything written before the new epoch, stays
  readable for the device.
- If **no** version follows the aborted attempt, the current epoch stays readable too.
- The case of section 4, and a file that arrives after the check: the next version
  sees it.
- Someone with write access to the folder can prevent the new epoch by section 3 and
  so keep a key usable. Such a person can stop revocations already today. The
  message is what tells the club; the way out is that of ADR 0011 for the 64 epochs.
- A reader can pass on any key. No epoch prevents that.

## Consequences

- The check sits in `mutate`; `ChangeRole`, `Approve`, the kit and `ResetRoles` need
  no rule of their own.
- Each version lists the key files of up to six scopes. An additional epoch costs one
  file per reader and one for `root`, and an entry in `key_checks`.
- Specification §9, §17.3 and §20, `docs/data-model.md` and the guide change with the
  implementation.
- With the prototype two tests in `sync/club` changed their result:
  `TestRotationKeepsNoKeyWithoutReadRight` takes a right away without a new epoch,
  which now starts one later. `TestKeyCopyNotWritable` uses the kit in a folder that
  takes no key files, where the kit now fails if an epoch is needed.
- **Tests besides those in #615:** another admin device with and without the file; a
  restore, also over a blocked database; the read-back of section 3; the kit at a fork
  with more than 64 occupied epochs; an aborted admission; a device that lacks the
  key of a skipped epoch joins and rebuilds.

## Alternatives considered

| Alternative | Why not |
|---|---|
| Delete the files of the aborted attempt | The device may have read them. |
| Only look into the folder | The device can delete its file. |
| Only the own record | Misses other admin devices and clubs that are affected already. |
| A new epoch in every version | Closes section 4 too, but every admission and role change would rewrite the keys of all scopes, and more changes would stop counting after each fork. |
| Mark the attempt in the folder | Who deletes the key file can delete the mark. A mark in the ACL needs a version, which is what failed. |
| Take files under a **later** epoch as a sign of an attempt | They would go the same way as the deleted file, admissions leave none, and an aborted revocation would cost an epoch at every other change. |
| Every admin device remembers all key files it sees | Six more listings in every sync, and it helps only if it synced between writing and deleting. |
| Publish the ACL version first, then the keys | A crash in between leaves a listed reader without keys, which §9 avoids. ADR 0011 rejected it for the same reason. |
| Fail the change if the epoch cannot be started | A few files in the folder would stop admissions and the kit. |

## Hard limits

- **User data belongs to the user.** Only age-encrypted key files are added to the
  folder the club already uses. The record stays on the device.
- **Security first.** A doubt about who has a key starts a new epoch; where that is not
  possible, the club is told.
- **No cost.** No service, account or dependency.
