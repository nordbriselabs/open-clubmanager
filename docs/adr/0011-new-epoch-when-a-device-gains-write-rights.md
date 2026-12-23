# ADR 0011: A new epoch when a device gains write rights

- **Status:** Accepted; not implemented yet (#559)
- **Date:** 2026-12-23
- **Issue:** #559
- **Refines:** §9, §13.2 and §17.3 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1). The
  specification changes with the implementation.
- **Builds on:** [ADR 0009](0009-acl-fork-decision-and-skipped-epochs.md); makes
  its exception for own files of an aborted attempt (section 2) narrower.
  Corrects one line of
  [ADR 0010](0010-own-stream-after-lost-acl-branch.md), see "Context"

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
rule. Neither is part of this PR. **Read** means: only read in the code.

| # | Finding | How |
|---|---|---|
| 1 | Today a prepared segment counts after an ordinary raise from `r` to `rw` (coach becomes secretary, `members.core`) and also when the device raises itself with the recovery kit. | tested |
| 2 | Coach to treasurer is different: the coach cannot read `finance`, has no key, and its prepared segment is void today (`wrong_key`). It counts if another reader gave it the key before. | tested |
| 3 | **The planned rule misses rights that come from `admin`.** A secretary has `rw` on `members.core` already. When it becomes a board member, that scope would get no new epoch. A purge prepared before then counts (with the purge gate open), and a prepared snapshot of the scope is usable. | tested |
| 4 | **The planned rule fails after an aborted attempt.** `rotate` uses the files of an own attempt again if all recipients remain. The raised device may have read its key file since that attempt. A segment prepared with it counts, whether the aborted change was the raise or the revocation of somebody else. With section 2 of the decision it is void in both cases. | tested |
| 5 | A segment whose epoch is not the one of the named version is void **before** the key is looked up. The stream goes on, also on a device without any key of that epoch. | tested |
| 6 | A segment that names the right epoch waits on a device that has no key for it yet. With the key it is void if the key does not open it, and the stream goes on. | tested |
| 7 | A segment that names a version still above the head waits and holds up its own stream, as today. Once the version exists, 5 and 6 apply. A rightful segment behind the prepared ones is applied. | tested |
| 8 | A change that another device wrote offline under the version before still counts. A device that joins later reads all data. | tested |
| 9 | After a fork a rightful change written on the losing branch after a raise there no longer counts on the chosen one; today it does (see "ACL fork"). | tested |
| 10 | Epochs may grow at any ACL change: `checkEpochs` refuses only a lower number and changed `key_checks`. So older apps accept such versions. No old app was run. | read |
| 11 | A prepared ACL version or enrollment checkpoint is no way around this: both name the hash of an ACL version, which nobody knows in advance. | read |

## Decision

**The planned way is confirmed, with two changes**: it also covers rights that
come from `admin`, and a key the raised device may already have is never used. No
file format and no rule for readers changes.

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

### 2. The key must be new for the raised device

An own aborted attempt (ADR 0009, section 2) MUST NOT be used again if it has a
stored key file text for a device that gains rights by section 1. Its epoch is
then skipped like any other occupied one, and its key is never a current one.

- The locally **stored texts** decide, not what the folder shows: the device can
  read its file and delete it.
- For all other changes, a repeated revocation for example, the exception stays.
- A raise aborted after the keys were stored therefore uses up one epoch per
  attempt and scope. At most 64 are skipped (ADR 0009). After that every new epoch
  of the scope fails, also one for a revocation, until the leftover key files are
  removed. The counter starts anew with each published epoch. We accept that:
  it takes 64 failed attempts in a row, and nothing is disclosed.
- All other rules of ADR 0009 stay: files first, read back, then the ACL version.
  If anything fails, no version is published.

### 3. Why no prepared segment counts

A segment counts only if the device has the right in the version it names, the
epoch is the one of that version, and the committed key opens it. From the raise
on, every version with the new right has the new epoch or a later one. Its key is
random and appears in no file before the attempt that is published. So the
segment was made after the key files of the raise were written.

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
  that too. A key passed on **before** the raise no longer helps. What helps is a
  revocation with cutoffs from before the raise (see "Alternatives").
- **Old versions.** Segments naming an old version in which the device had the
  right still count until it is revoked (#550).
- **Raises that already happened.** Segments prepared for them count or go on
  counting. The app cannot tell them from rightful ones, and a new epoch now does
  not change versions of the past.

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

## ACL fork and recovery kit

- "Before" is the version the change follows: on a fork the end of the chosen
  branch, not what a losing one gave the device. A raise repeated there takes the
  next epoch without files and a new key (tested: epoch 2 on the losing branch,
  3 on the chosen one). A key from the losing branch opens nothing.
- **More changes of a losing branch stop counting.** If a raise there started a new
  epoch, everything written under it is void on the chosen branch, also by devices
  whose rights are the same on both. Today it counts if number and epoch fit. In
  the test the change stayed on its author's device and disappeared from the
  others; new changes worked everywhere. Nothing is deleted, but sending it again
  (ADR 0010, section 2) **is not implemented yet**. This is not new, since any
  revocation on a losing branch does the same, and it needs two competing versions
  and a use of the kit. We accept it instead of leaving prepared segments valid.
  The version notes and the specification have to name it.
- **Kit:** a listed device that gives itself an admin role gains rights like any
  other, so the rule applies (tested). A new device starts none. Further versions
  without changes that the kit signs start none either.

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
- The rule has to ship before the purge gate opens (`applyPurges`). Until then a
  prepared purge waits, and would be applied later.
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
   also if the device deleted its key file from the folder.
3. The ordinary raise from `r` to `rw` uses coach to **secretary**. With coach to
   treasurer today's behaviour cannot be shown (finding 2).
4. A fork with a raise on the losing branch: the author keeps its change.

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
| Raise `clock_epochs` as well | They order conflicts and decide nothing about validity. Changes by offline devices would lose against older values. |
| Send the raised device its key only after the ACL version | Closes the short window, but a crash in between would leave a listed reader without a key, which §9 avoids by writing keys first. |

## Hard limits

- **User data belongs to the user.** Only age-encrypted key files are added to the
  folder the club already uses.
- **Security first.** A raise is not published unless all new keys were read back.
  Changes that lose their validity after a fork stay on the device of their author.
- **No cost.** No service, account or dependency.
