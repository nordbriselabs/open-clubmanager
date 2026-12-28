# ADR 0011: A new epoch when a device gains write rights

- **Status:** Accepted; implemented with #559
- **Date:** 2026-12-23
- **Issue:** #559
- **Refines:** §9, §13.2 and §17.3 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0009](0009-acl-fork-decision-and-skipped-epochs.md); makes
  its exception for own files of an aborted attempt (section 2) narrower: they are
  never used for an epoch that starts because a device gains rights, and otherwise
  only while the epoch they were made under is still the current one.
  Corrects one line of
  [ADR 0010](0010-own-stream-after-lost-acl-branch.md), see "Context"
- **Extended by:** [ADR 0012](0012-new-epoch-when-a-key-is-with-a-non-reader.md)
  (another reason for a new epoch)

## Context

A segment names its version of the access list (ACL) only by number, and one
above the head waits. A manipulated device can therefore prepare segments for a
version that does not exist yet. If that version gives it `rw` on the scope, they
count. ADR 0010 says of a device that gets `rw` later that its old segments stay
void "because they name a version without the right". That holds only for
segments that name such a version, not for these.

A device that keeps the role gains little: it may write anything there now. It
matters when the right is not meant to be used, above all when a device gets a
role back only so that it can be revoked with cutoffs (§17.3).

**Today a new epoch starts only when a device loses read access.** The planned
way in #559 is to start one also in every scope where an admitted, active device
newly gets `rw`.

### What was checked

Code of `main` at `db7e838`. **Tested** means: run for this ADR with throwaway
tests against real nodes, once with today's code and once with a prototype of the
rule. Neither is part of this PR. **Read** means: only read in the code. The
prototype refused an aborted attempt only if the raised device had got a key file
in it. The stricter section 2 below came out of the review and was not run.

| # | Finding | How |
|---|---|---|
| 1 | Today a prepared segment counts after an ordinary raise from `r` to `rw` (coach becomes secretary, `members.core`) and also when the device raises itself with the recovery kit. | tested |
| 2 | Coach to treasurer is different: the coach cannot read `finance`, has no key, and its prepared segment is void today (`wrong_key`). It counts if another reader gave it the key before. | tested |
| 3 | **The planned rule misses rights that come from `admin`.** A secretary has `rw` on `members.core` already. When it becomes a board member, that scope would get no new epoch. A purge prepared before then counts (with the purge gate open), and a prepared snapshot of the scope is usable. | tested |
| 4 | **The planned rule fails after an aborted attempt.** `rotate` uses the files of an own attempt again if all recipients remain. The raised device may have read its key file since that attempt. A segment prepared with it counts, whether the aborted change was the raise or the revocation of somebody else. | tested |
| 4a | **It is not enough to look at who got a file in that attempt.** `ownAttempt` allows new recipients, and `rotate` then only adds the missing file. So a raised device without a stored file there may know the key all the same: another reader passed it on, or the device made the attempt itself for a scope its role may not read, and now raises itself with the kit. **Since #765** new recipients are only devices that could not read the scope in the version the attempt was made on (section 2). | read |
| 4b | **An attempt from before the raise may also be used after it**, by a later revocation, if it lies in a higher epoch than the raise got. `rotate` does not look at when an attempt was made. The epoch number alone does not tell either: after a fork the current epoch may have the same number on both branches and be from a raise only on one. | read |
| 5 | A segment whose epoch is not the one of the named version is void **before** the key is looked up. The stream goes on, also on a device without any key of that epoch. | tested |
| 6 | A segment that names the right epoch waits on a device that has no key for it yet. With the key it is void if the key does not open it, and the stream goes on. | tested |
| 7 | A segment that names a version still above the head waits and holds up its own stream, as today. Once the version exists, 5 and 6 apply. A rightful segment behind the prepared ones is applied. | tested |
| 8 | A change that another device wrote offline under the version before still counts. A device that joins later reads all data. | tested |
| 9 | After a fork a rightful change written on the losing branch after a raise there no longer counts on the chosen one; today it does (see "ACL fork"). | tested |
| 10 | Epochs may grow at any ACL change: `checkEpochs` refuses only a lower number and changed `key_checks`. So older apps accept such versions. No old app was run. | read |
| 11 | A prepared ACL version or enrollment checkpoint is no way around this: both name the hash of an ACL version, which nobody knows in advance. | read |

## Decision

**The planned way is confirmed, with two changes**: it also covers rights that
come from `admin`, and an epoch that starts because of a raise always gets a new
key, never the one of an aborted attempt. Attempts from before a raise are not
used after it either. No file format and no rule for readers changes.

### 1. When a new epoch starts

`mutate` compares the draft with the version it follows. It starts a new epoch of
scope `S` if a device lost read access to `S` (as today), or if a device that is
**listed and active in the version followed**

- has `rw` on `S` in the draft and did not have it before, **or**
- has `rw` on `S` **and** on `admin` in the draft and did not have `rw` on
  `admin` before.

The second line covers everything that needs both rights: purges (§13.2 rule 11)
and snapshots (§15.1). With the default roles, a device that gets the board role
starts a new epoch in all six scopes, whatever it could write before.

- The rule compares rights, not roles. So it holds for a change of role, for
  changed permissions of a role (#551) and for the recovery kit.
- Several reasons in one change start one epoch per scope.
- It also applies if the device could not read `S` before. Normally it then lacks
  the key anyway, but another reader may have passed it on (finding 2).
- **A new device starts none.** Its first segment may arrive before the version
  that admits it, waits and then counts (ADR 0010, section 1). It is meant to use
  its rights at once.

The new key goes to every reader in the new version, the raised device included,
and to `root`. A device that newly reads `S` also gets the older keys, as today.

### 2. No key from before the raise

**For the raise itself the key is always new.** If an epoch of `S` starts because
of section 1, alone or together with a lost read access, an own aborted attempt
(ADR 0009, section 2) MUST NOT be used again, **whoever its recipients were**. The
key of the new epoch is always generated anew. If files of the attempt are still in
the folder, its epoch is skipped like any other occupied one, and its key is never
a current one.

- Neither the folder nor the locally stored texts show who knows the key of an
  aborted attempt (finding 4a), so the rule does not depend on them.
- The exception of ADR 0009 stays only for changes in which no device gains
  rights in that scope by section 1, for example a repeated revocation. The next
  rule limits it further.

**After the raise no older attempt is used.** An attempt may lie above the epoch the
raise gets, if a skipped epoch became free again. A later revocation could then
use it, although its key is older than the raise (finding 4b). So every attempt is
bound to the epoch it was made under:

- With the texts of an attempt the device stores its **base**: the `key_checks`
  entry of the current epoch of `S` in the version the attempt follows.
- `rotate` MUST use an attempt again only if its base equals that entry in the
  version it now follows. Otherwise the epoch is skipped if the folder has files
  there, else used with a new key.
- Texts without a base, stored by an app from before this rule, are never used
  again.

**No attempt that left a reader out (addendum, #765).** The version of an attempt
may have been published right before a crash and be gone from the folder. The base
does not tell whom it removed. So the device also stores the number and hash of the
version the attempt follows, and `rotate` MUST NOT use the attempt again if a device
that could read `S` in that version has no text and is a reader now. Devices
admitted since the attempt, or that could not read `S` then, still get the missing
file. Texts without such a version, from before migration 59, are never used again.
Reasons and details: [ADR 0009](0009-acl-fork-decision-and-skipped-epochs.md),
section 5.

Why this is enough (read in the code, not run):

- **The entry identifies the key, not only the number.** It is a hash of scope,
  epoch and key, the key is random, and an entry never changes along a chain
  (`checkEpochs`). Two branches with epoch 2 have different entries unless they
  share that key.
- **Keys only get younger along a chain.** The key of a raise is generated for it.
  An attempt with that key as its base was made later, and so was its own key. The
  same holds for every following epoch. So after the raise no current key is older
  than the key of the raise.
- **It does not depend on when a device learns of the raise.** Only the stored base
  and the version followed count. That covers attempts on other admin devices, a
  change of branch, an app update after the raise was accepted, and an open fork.
  There `mutate` follows the chosen branch before the device has accepted it. Today
  only `Recover` can do that; `RevokeWithRoot` follows the device's own branch.
- **A repeated revocation still uses its own files**, as ADR 0009 intends: an
  aborted attempt changes no version, so the base stays the same. That also holds
  if a version without a new epoch of `S` came in between, such as an admission. If
  a new epoch did come in between, the attempt is given up. That costs at most one
  skipped epoch for each such attempt.
- A device that may not read `S` can apply the rule too, since `key_checks` is
  public.

All other rules of ADR 0009 stay: files first, read back, then the ACL version. If
anything fails, no version is published.

**The limit of 64 skipped epochs** (ADR 0009, section 2). A raise aborted after its
key files were written uses up one epoch per attempt and scope. If more than 64
would have to be skipped, every new epoch of the scope fails, also one for a
revocation.

- It does not take that many failed attempts: anyone with write access to the
  folder can put files under more than 64 epochs at once (ADR 0009,
  "Consequences").
- Removing these files does not always help. If the read-back of the key files
  failed, or a backup was restored, the device keeps a draft without texts. For
  this device the epoch then stays used even if the folder is empty.
- The way out is to remove the files and make the change on **another admin device
  that has no such drafts**. A newly admitted one will do, since admitting a
  device starts no epoch.
- We accept that. Nothing is disclosed, and someone who can write to the folder
  can stop revocations this way already today.

### 3. Why no prepared segment counts

A segment counts only if the device has the right in the version it names, the
epoch is the one of that version, and the committed key opens it. From the raise
on, every version with the new right has the new epoch or a later one. By section 2
the key of the new epoch is random and generated for the very attempt that is
published, so it is in no file and on no device before that. The key of a later
epoch is younger still: it is new, or comes from an attempt whose base is an epoch
from the raise on. So the segment was made after the key of the raise was
generated. This holds as long as updated devices make the raise and the later
changes (see "Older apps").

| Prepared segment names | Result |
|---|---|
| a version without the right | void (`no_write`), as today |
| the version of the raise or a later one, old or wrongly guessed epoch | void (`wrong_epoch`), key not needed |
| the version of the raise or a later one, right epoch, any other key | waits without the key, else void (`wrong_key`) |
| a version still above the head | waits; then one of the lines above |

All updated devices agree, whatever the order of arrival, because only the chain
and the committed key decide. Admin devices show a security warning about such a
void segment as long as its device is active.

## What this does not solve

- **The key files are written shortly before the ACL version.** In that window
  the raised device can already write segments that will count. The club has
  decided to give the right by then. If the right is not to be used, the
  device's access to the folder has to end first, as §17.3 says.
- **Another device passes the new key on.** Every reader of `S` can read it. If a
  reader gives it to the locked-out device, or puts that device's segments into
  the folder, they count when they lie below the cutoff. No rule for keys can
  prevent that, and neither can an ACL hash in the header: the accomplice knows
  that too. A key passed on **before** the raise no longer helps, not even one from
  an aborted attempt, if the raise and the later new epochs are made on updated
  devices: section 2 then uses it neither for the raise nor later. Against one
  passed on afterwards, a revocation with cutoffs from before the raise helps
  (see "Alternatives").
- **Old versions.** Segments naming an old version in which the device had the
  right still count until it is revoked (#550).
- **Raises that already happened.** Segments prepared for them count or go on
  counting. The app cannot tell them from rightful ones, and a new epoch now does
  not change versions of the past.
- **Purges that already wait for the purge gate** (`purgegate.go`, read). A purge
  prepared for a raise that already happened, or for one granted by an older app,
  fits that version. It waits today and would be applied as soon as the gate
  opens. The values would then be **gone for good**. So purges that were pending
  before the gate opens MUST NOT be applied unchecked, and all devices have to
  decide alike, not by when a file arrived. How they do it belongs to the
  issue that opens the gate (#507).

So the advice to check the content stays in the guide, but only for scopes the
device could write **earlier**, and for raises made with an older app.

## Older apps

- **As reader:** it accepts the new versions (finding 10) and gets its key file
  like today after a revocation. An app from before ADR 0010 stops at the first
  void segment. It applies nothing wrong and goes on after its update.
- **As admin device: a raise made there starts no new epoch, and prepared segments
  count on all devices.** Updated devices MUST NOT refuse such a version or treat
  segments under it differently. Older apps would decide otherwise, and all
  existing chains hold such raises. `min_schema` does not help: it only stops an
  old app from writing segments, not from writing an ACL version.
- So the version notes say: update the admin devices first, and give roles only on
  an updated device. Nothing in a chain can be repaired afterwards; if in doubt,
  the scopes have to be checked as today.
- An older app does not follow section 2 either: a later revocation made there may
  still use an attempt from before the raise. So revocations belong on an updated
  device too.
- **After the update** the device uses none of the attempts its old app stored,
  because they have no base. So it does not matter whether it accepted a raise
  before the update. A revocation that was aborted before the update takes a new
  key when repeated, and a further epoch if its files are still in the folder.
- After a raise made by an **older app** the current epoch is still the old one, so
  an updated device may use an attempt from before that raise. This opens nothing
  new: changes prepared for such a raise count anyway.

## ACL fork and recovery kit

- "Before" is the version the change follows: on a fork the end of the chosen
  branch, not what a losing one gave the device. A raise repeated there takes the
  next epoch without files and a new key (tested: epoch 2 on the losing branch,
  3 on the chosen one). A key from the losing branch opens nothing.
- The base of an attempt (section 2) is compared with the same version, the end of
  the chosen branch. If the losing branch had started an epoch of its own, an
  attempt made under it does not match, even if the current epoch has the same
  number on both.
- **More changes of a losing branch stop counting, in both directions.** Today they
  count if number and epoch fit.
  - A raise on the **losing** branch: everything written under its new epoch is
    void on the chosen branch, also by devices whose rights are the same on both.
    In the test the change stayed on its author's device and disappeared from the
    others; new changes worked everywhere.
  - A raise on the **chosen** branch: a segment from the losing branch that names
    the number of the raise or a later one has the old epoch and is void
    (`wrong_epoch`, read).
- **Until such changes can be sent again, they live only on their author's
  device and are lost with it.** Sending them again (ADR 0010, section 2) **is not
  implemented yet**. The version notes and the specification have to say so.
- This is not new in kind: a revocation on either branch does the same. It needs
  two competing versions and a use of the kit. We accept it instead of leaving
  prepared segments valid.
- **Kit:** a listed device that gives itself an admin role gains rights like any
  other, so the rule applies (tested). By section 2 it then uses no key from its
  own drafts as a current one. This does not help against a manipulated device
  that has the kit, since it generates the new key itself. A new device starts no
  epoch. Further versions without changes that the kit signs start none either.

## Cost

- A new epoch writes one key file per reader and one for `root`. In the test with
  three devices, a coach got the board role: 28 files instead of 4 (6 new epochs
  with 4 files each, and the 4 older keys the coach lacked).
- Each epoch adds one entry to `key_checks` in every later ACL version, and one key
  file for every device that is later admitted to the scope.
- Existing segments and snapshots are not encrypted again. Changes of roles are
  rare, a few per year in a club, so we set no limit.
- A raise takes longer in slow folders, because all key files are read back. Until
  its key file has arrived, a device waits at segments of the new epoch, as after a
  revocation.

## Consequences

- `ChangeRole` and the kit need no rule of their own; the check sits in `mutate`.
- The rule has to ship before the purge gate opens (`applyPurges`). It does not
  cover purges prepared for earlier raises (see "What this does not solve").
- **A new migration is needed** for the base of an attempt: it adds a column to
  `sync_key_files` that may be empty. All rows of an attempt hold the same value.
  Existing rows stay as they are, without a value, and are never used again. The
  table is local and never synced, so other devices notice nothing.
- Both rules of section 2 sit in `rotate`, next to the check for an own attempt.
  Nothing has to happen when a version is accepted.
- Tests that expect no new epoch on a raise change: `TestMultiDeviceLifecycle`,
  `TestChangeRoleWriteLoss`, `TestPreparedSegmentWhileRaised`, and three fork tests
  that use a raise only as "some version" (`TestBranchLeftSnapshotUncheckable`,
  `TestBranchLeftWithoutEffect`, `TestBranchLeftSegmentMissing`). Those three
  need a lost version without a new epoch, otherwise they no longer test what
  they were written for. All other tests in `sync/club` and `sync/engine` passed
  with the prototype of section 1.

**Tests the implementation needs**, besides those in #559:

1. A secretary becomes a board member: a purge and a snapshot prepared before do
   not count.
2. An aborted raise, and an aborted revocation of another device, followed by a
   raise: a segment made with the key from the aborted attempt does not count,
   also if the device deleted its key file from the folder. Further cases:
   - **The raised device had no file in the attempt.** A revocation aborts after
     its key files for `finance` were written. Another reader passes that key to a
     coach, who prepares a `finance` segment for the next version and that epoch
     and then becomes treasurer. The segment does not count.
   - An admin device whose role may not read `finance` makes the aborted attempt
     and then raises itself with the kit. The new epoch has a new key.
   - The attempt lies in a higher epoch than the raise gets, once on the device
     that makes the raise and once on another admin device. A later revocation
     does not use its key.
   - The same with an **open fork**: the attempt is from before the raise and in a
     higher epoch, a competing version arrives after the raise, and a device is
     revoked with the kit on the branch of the raise. The key of the attempt is
     not used.
   - **The same epoch number on both branches**: the current epoch is 2 on both,
     on the chosen one through a raise. The device made an attempt in epoch 3 on
     the losing branch. The kit chooses the other one, then a device is revoked.
     The key of the attempt is not used.
   - **Update after an accepted raise**: a text without a base lies in a higher
     epoch than the raise. The migration keeps the row, and a later revocation
     does not use its key.
   - Without a raise, a repeated revocation still uses its own files again, also
     if a new device was admitted in between.
3. The ordinary raise from `r` to `rw` uses coach to **secretary**. With coach to
   treasurer today's behaviour cannot be shown (finding 2).
4. A fork with a raise on the losing branch, and one with a raise on the chosen
   branch: the author keeps its change.

## Alternatives considered

| Alternative | Why not |
|---|---|
| **Bind segments to the ACL hash** (new header field) | Headers are decoded strictly, so older apps reject the segment and stop the stream. Segments without the field have to stay valid, so an attacker leaves it out. That ends only with a signed date from which it is required, which needs every device to be updated first and a new ACL field that older apps refuse as well. It would also stop only prepared segments, not a passed-on key. |
| Hash inside the encrypted part | Same transition, and only a device with the key could decide. |
| **Wait or reject depending on when the segment arrives** | Devices see files at different times and would disagree for good. The first segment of a new device looks the same (ADR 0010, section 1). |
| **Give the role back and revoke in one step, with the cutoffs from before the raise** | Good against exactly that case, also against a passed-on key, but no replacement: it does nothing for a device that keeps the role. A single ACL version cannot do it, since a cutoff is allowed only for scopes with `rw` in the version before (§8.2 rule 9, read in `checkDevices`). Two versions can, and `Revoke` already takes given cutoffs. It drops everything that had not arrived before the raise. Useful as an addition (see #557); this ADR neither needs nor decides it. |
| **Only the advice in the guide** (PR #556) | Nothing tells prepared changes from rightful ones, so the club has to check every scope by eye. It stays the fallback for older apps. |
| New epoch only where `rw` is new (the plan in #559) | Leaves purges and snapshots open (finding 3). |
| New epoch only if the device could read the scope before | Saves files, but a key passed on earlier would work (finding 2). |
| Use an aborted attempt again unless the raised device got a key file in it | Saves an epoch, but the device may know the key without a file (finding 4a). |
| Delete the texts of higher epochs when a version with a new epoch is accepted | Fails where nothing was deleted in time: `mutate` follows a chosen branch before accepting it, an old app deletes nothing, and after a change of branch the epoch number may be the same. |
| Compare the epoch number of an attempt with the current one | The same number may stand for different keys on two branches (finding 4b). |
| Never use an aborted attempt again | Needs no migration, but each failed try in a slow or unreliable folder would use up an epoch, also for a revocation, and at most 64 can be skipped. |
| Raise `clock_epochs` as well | They order conflicts and decide nothing about validity. Changes by offline devices would lose against older values. |
| Send the raised device its key only after the ACL version | Closes the short window, but a crash in between would leave a listed reader without a key, which §9 avoids by writing keys first. |

## Hard limits

- **User data belongs to the user.** Only age-encrypted key files are added to the
  folder the club already uses.
- **Security first.** A raise is not published unless all new keys were read back.
  Changes that lose their validity after a fork stay on the device of their author,
  for now only there (see "ACL fork and recovery kit").
- **No cost.** No service, account or dependency.
