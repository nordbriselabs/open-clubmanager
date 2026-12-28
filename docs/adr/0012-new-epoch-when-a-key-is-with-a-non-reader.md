# ADR 0012: A new epoch when a non-reader may have the current key

- **Status:** Accepted; implemented with #615. The app shows the warning of section 3
  (`keyWarning` in the sync status) and the hint of section 4 (`keyHolders` in the
  error). Still open: the count of invented ids beyond the 16 stored ones
  (section 3)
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
| 9 | A normal file or a dead link named `keys/<S>/<next epoch>` in a local folder makes every new epoch of `S` fail, with an error that is not `ErrKeyConflict` (today's code, with a revocation). A version without a new epoch is not affected. | tested |
| 10 | Leaving out the files of the skipped epoch only when an epoch starts is not enough. With a normal file there, the revocation then worked, but the next admission failed: `mutate` writes a new reader the keys of skipped epochs too. With those left out as well, the sync of the new device failed as a whole, because reading its key file ends in an error that is not `ErrNotExist`. | tested |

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

1. **The folder.** `keys/<S>/<current epoch>/` holds a key file (§6) with its id, or
   a key copy whose `<check>` is that of the current key. A copy with another check
   holds the key of another branch. Only the name counts, since nobody else can open
   the file. Names that do not match §6 exactly are ignored, or a file of the
   operating system would start an epoch with every version.
2. **The device's own record.** Before it writes the first key file, the device
   that makes the change stores for each file the scope, the recipient and the
   `key_checks` entry of the key. If that fails, nothing is written. The entry
   identifies the key; the epoch number may stand for another key on another
   branch. Rows are kept until the device leaves the club. An old one does no
   harm, because its entry is never the current one again on that branch. The
   device leaves itself out for the key of a skipped epoch it only receives, a key
   no known version has in use ([ADR 0009](0009-acl-fork-decision-and-skipped-epochs.md),
   section 5, #770); if that key file is written but the version is not published,
   only the file in the folder (source 1) tells that the device has the key.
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

Today a version that changes no rights needs no new epoch, so nothing in the way of
one can stop it (finding 9). That has to stay so, above all for admissions and the
kit at a fork. What counts is therefore the **purpose** of the epoch, not the error.

**What #626 provides.** It is implemented before this ADR and applies to every
version, whatever the reason for an epoch:

- An epoch whose name in the folder is anything but a directory counts as occupied,
  also a dead link, which `List` does not show.
- A key file that cannot be written is left out if its epoch is **skipped**: no version
  of the followed chain, nor the new one, has it as the current one. That also holds
  for new readers, who get the keys of all earlier epochs. Nobody needs such a key.
- When reading keys, a blocked path counts as a missing file and does not stop the
  sync.
- A write error that may pass uses up no epoch. The next try takes the same one.

**The fallback.** If the epoch of a scope is needed **only** by this ADR and listing,
creating, writing or reading back its files in the folder still fails:

1. The device tries **once more**, with the first epoch that is free then. That is the
   next one if the read-back failed (a file may only have been missing for a moment)
   or something stands in the way by now, else the same one. With more than 64
   occupied epochs there is no second try.
2. If that fails too, the change goes on **without** the new epoch for this scope.
   **Before it is published**, the listed devices the folder named are added to the own
   record, so that a crash afterwards loses neither the record nor the warning. Of ids
   no version lists, at most 16 are stored per scope and key; the rest are only
   counted, since anybody can invent them. One row is enough for the next version to
   try again, even if the files are gone by then.
3. The caller MUST be told the scopes and devices, or that the folder could not be
   checked.

Everything else still stops the change and publishes nothing:

- an epoch that has another reason as well, above all a revocation. It never falls
  back (#626),
- an error of the local database,
- a file the change itself needs: a new reader's key of an epoch that is or was
  **used**, so not skipped,
- a cancelled or expired context. It is no error of the folder. `LocalFolder.Create`
  does not look at it (tested), so `mutate` checks it before each step above and
  before publishing.

**Signing again.** The files are written after signing, so a second try and the
fallback need a new signature. The version signed first is discarded and never leaves
the device. `fn` and `ready` (`MakeRoom`) run only once per change, so nothing is
planned or cleared twice; what `fn` made of the draft is kept, and so are the epochs of other scopes.
Before each signature the state the person confirmed is checked again, and directly
before publishing all files of new epochs are read back again.

**The state stays visible.** The sync status of admin devices names scope and device
as long as the own record or a known version says that a non-reader has the current
key. It ends when a new epoch has begun or the device may read the scope, not when a
message is closed. That also shows an aborted attempt that no version followed. Only
"could not be checked" is told once, as no device is known then.

Of this section only the limit of 64, without the second try, and leaving out files of
skipped epochs (finding 10) were run.

### 4. Another admin device, or a restored one

- **Another admin device** has sources 1 and 3. It misses the device if **both** hold:
  - it sees no key file of it: deleted, not arrived yet, or renamed by the cloud
    client;
  - it does not know the version: never published, not arrived, or deleted before it
    was read. Of a fork that was already decided a device also does not remember every
    lost version (`saveBranches`), so it may have to be in the folder.

  Then no epoch starts, nothing is reported there, and the device can read on. The
  next version made on the device of the first attempt ends it, whatever it changes
  (tested).
- **A restored database** takes over the records of the replaced one and keeps its
  own. They become part of the marks of §8.4, also of those kept for a later
  restore. Without a readable replaced database sync stays blocked, so such a
  device makes no version at all.
- **Another database file** (`CarryOverSwitched`): if it is a copy of the same club and
  device, the same holds. If none was open before, or one of another club or
  device, nothing is blocked and an older copy lacks later records. It is then like
  another admin device. `goesOnFrom` compares the records: marks that lack a row of the
  other ones do not go on from them, as with stored keys, because rows are never
  deleted.
- A **new device**, also one recovered with the kit, is like another admin device.

We accept the rest, but it is not only an accident:

- The device can **force** the abort. If it deletes a file of the new epoch before
  the read-back, the change fails after the current key was written for it.
- It need not delete its own file; a slow or renaming cloud client is enough.
- The first device may be lost or removed. Then nothing ends the state by itself.

So already **the error of an aborted change** that wrote a current key for a new
reader has to say: this device may have keys now, and the next change belongs on
**this** computer. If that is not possible, section 5 gives the way out. This includes
the device the recovery kit is used on, if it was no reader: whoever enters the kit
may not be the one who uses the device later. The app shows the device id with the
names, because a device chooses its names itself.

### 5. Clubs that are already in this state

There is no separate repair. The first version of any kind made on an updated
device ends it if the file is still in the folder or the lost version is known.
Nothing records earlier attempts.

**The way out without the record**, for a suspected device or if the first device is
gone: on an updated admin device make a change that surely starts a new epoch of the
scope. Removing a device that may read it does; it can be admitted again as a new one.
Such an epoch has a reason of its own, so it never falls back silently.

No device writes a version on its own for this: two admin devices doing so at the
same time would cause an ACL fork and stop the club.

## Relation to other rules

- **ADR 0009, section 2:** one rule changes. "Free paths under the epoch are written"
  now has the exception of section 3: what cannot be written there is left out. #626
  adds it there together with the occupied names. Its rejected alternative "another
  epoch when the kit decides" is not taken up as a way to distribute keys. But the version of the kit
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
- **Order: #625, #626, then this ADR.** A missing key of a skipped epoch must not keep
  a scope from starting (finding 7), and an unreadable path there must not stop the
  sync (finding 10). This ADR causes more skipped epochs. With the prototype and a fix
  for finding 7, one of the engine tests still failed, for the reason named above under
  "After a fork".
- **Older apps as readers** accept the versions, but still have findings 7 and 10: a
  scope may not start there, or the sync stops.
- **Older apps as admin devices** follow no part of this and record nothing. Updated
  devices accept their versions.
- So the version notes say: update the admin devices first, as in ADR 0011, and then
  **all member devices too**.

## Limits

- Data of earlier epochs, and everything written before the new epoch, stays
  readable for the device.
- If **no** version follows the aborted attempt, the current epoch stays readable too.
- The case of section 4. A file that arrives after the check is seen by the next
  version.
- Someone with write access to the folder can prevent the new epoch by section 3 and
  so keep a key usable. Such a person can stop revocations already today. The sync
  status tells the club. **The way out:** withdraw that person's access to the folder,
  remove the files in the way, and make the next version **on the same device**, which
  has the record. The way of ADR 0011 for the 64 epochs, another admin device, is not
  enough here: it may lack the record, and then starts no epoch and reports nothing.
  If only another device is left, use the way out of section 5 there.
- A reader can pass on any key. No epoch prevents that.

## Consequences

- The check sits in `mutate`; `ChangeRole`, `Approve`, the kit and `ResetRoles` need
  no rule of their own.
- Each version lists the key files of up to six scopes. An additional epoch costs one
  file per reader and one for `root`, and an entry in `key_checks`.
- Specification §8.4, §9, §17.3 and §20, `docs/data-model.md` and the guide change with the
  implementation.
- With the prototype two tests in `sync/club` changed their result:
  `TestRotationKeepsNoKeyWithoutReadRight` takes a right away without a new epoch,
  which now starts one later. `TestKeyCopyNotWritable` uses the kit in a folder that
  takes no key files. The kit failed there only because the prototype falls back on
  `ErrKeyConflict` alone; with section 3 it has to work and report the scopes.
- **Tests besides those in #615:**
  - What stands in the way: a normal file and a dead link in place of the epoch's
    directory, a key directory that cannot be written or listed, and more than 64
    occupied epochs. **Each with an admission and with the kit at a fork**: both succeed,
    and report if no epoch could start. Revocations: see #626; they never fall back.
  - A normal file blocks epoch 2 and epoch 3 starts. **After that** an admission and a
    new read right succeed, and the new readers sync.
  - A context that ends during the second try: nothing is published. A crash right
    after publishing: record and status are there. Many invented ids: the number of
    rows stays limited, and no listed device is missing.
  - A file missing once at the read-back: the second try succeeds. The state changing
    between two signatures: nothing is published. `fn` and `MakeRoom` run once.
  - The status stays after a restart and ends with the new epoch.
  - Another admin device with and without the file; a restore, also over a blocked
    database; another database file with fewer records; an aborted admission; a copy
    with another check starts no epoch.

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
| Fail the change if the epoch cannot be started, or fall back only on `ErrKeyConflict` | One file in the folder would stop admissions and the kit (finding 9). |

## Hard limits

- **User data belongs to the user.** Only age-encrypted key files are added to the
  folder the club already uses. The record stays on the device.
- **Security first.** A doubt about who has a key starts a new epoch; where that is not
  possible, the club is told.
- **No cost.** No service, account or dependency.
