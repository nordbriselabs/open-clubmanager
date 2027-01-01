# ADR 0014: Knowingly handing over a state that cannot be verified

- **Status:** Accepted; not implemented yet (#945 sync engine, #946 API, #947
  UI and user guide). So far the app knows the type of section 4 and refuses it
  everywhere (#969), it stores the local state of section 5 (#970), a device vouches
  for nothing in a marked scope (#971), and it warns about two first snapshots of the
  club that contradict each other (#972, in part). Nothing sets or ends the mark yet, and
  no base is chosen by section 5
- **Date:** 2027-01-01
- **Issue:** #942
- **Refines:** §8.3, §8.4, §15.1 and §15.2 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0005](0005-enrollment-checkpoint.md), sections 2 and 6 to 8,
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

Without the files there is no proof to be had. Field clocks name authors, but a
manipulated device that was an admin only on the lost branch can have written a
snapshot with any authors in it. So only a person can decide to go on. This ADR says
how, and makes sure that nobody later takes that decision for a check.

### What was checked

Code of `main` at `6b04681`. Since then #949 (`5acf43a`) only added that a device
writes no periodic snapshot of a scope whose base is due; no finding depends on
that. #952 (`596f236`) added that such a base is no evidence for another snapshot that
covers a segment which may be void and cannot be read, and that a rebuild for another
reason may still use it if no other base is left; it stays due then. **Tested** means throwaway tests against real nodes, based on `hiddenVoid`
of `basedue_approve_test.go` and, for 11 to 14, on `omitted` (`omitted_test.go`) and
`newBranchClub` (`branch_test.go`). They are not part of this PR. In tests 1 to 4,
`base_due` was cleared by hand, which stands for a handover without any mark.
**Read** means only read in the code. *T* is a snapshot of the lost branch by an
admin device that is still an admin.

| # | Finding | How |
|---|---|---|
| 1 | The new device knows the lost ACL version: it accepts the state as `unproven`. If the files of that version are gone from the folder: it accepts it as **`accepted`**, like any good one. | tested |
| 2 | In both cases the new device, an admin, then wrote ordinary snapshots from this state and approved a third device. That one got the unauthorised member as well. So `unproven` alone stops neither. | tested |
| 3 | When all files came back, the new device kept the unauthorised member. Nothing there checks an `unproven` base again. | tested |
| 4 | If the files come back between the approval and the first sync, the scope stays incomplete with the security warning `pinned_snapshot_invalid`. | tested |
| 5 | Today's app treats a snapshot with an unknown `type` in its header as invalid, for an approval as well as in a checkpoint. In a checkpoint it loads nothing and warns (`pinned_snapshot_invalid`). | tested: `checkSnapshot`, `signedSnapshot` and `startPinned`, no whole approval or join |
| 6 | If the folder holds no snapshot of the scope at all, an approval with `base_due = 1` **succeeds**, with `kind: "streams"`. The new device gets nothing wrong, but has no base and did not start. The approval also succeeds if the only one left is invalid. | tested |
| 7 | `recheckBase` passes a base at once if the device knows no lost version. So `base_due` alone would not last on the new device of finding 1: set by hand, it was gone after one sync. | tested |
| 8 | A rebuild accepts no other base in place of a pinned snapshot that is only not checkable (ADR 0005, section 7). | read |
| 9 | The checkpoint is decoded strictly: an unknown field or another `v` makes the join fail for good. | read |
| 10 | Recovery kit on a fresh device: it works with a good snapshot in the folder and not without one (`TestBaseDueAllAffectedKit`, branch of #938). | tested by the implementer of #938, test read here |
| 11 | T lacks a change that counts (`mayOmit`). All segments are there, the first snapshot of the club and the files of the lost versions are gone. The approving device holds T for not checkable. The new device holds it for good. With `kind: "streams"` it starts from T as `accepted`, without the change. | tested |
| 12 | The same with T holding a value made up by a device that was an admin only on the lost branch (#944). Here the approving device holds T for good too. The new device shows the made-up value, and takes T as S0 too. | tested |
| 13 | The pinned snapshot is deleted before the first sync, and the lost branch is longer than the selected one. A T with a later clock then passes as the replacement of ADR 0005, section 7, once the selected chain has reached its version number. The new device starts from it as `accepted`. | tested |
| 14 | A snapshot of the lost branch without any frontier passes as well, although the device knows the lost version: a base that covers no segment is never looked at further (`coversNothing`). | tested: `checkSnapshot` and `recheckBase` |
| 15 | A rebuild chooses its base by the same rules as a start, but needs one that reaches every floor and every position the device verified, with the segments in the folder (`rebuildNeed`, `bridge`). So a scope that started from an older base with segments missing can come to rest on T later. | read |
| 16 | A floor lowered by a revocation counts as not reached again at once (`syncFloors`), in the same sync and **before** the rebuild for that revocation. So the floors as stored do not show whether the scope had ever reached them all. | read |
| 17 | A device that loses the right to read a scope keeps the state of it, its row in `sync_scopes` included. If it gets the right back, it goes on from there. | read |

Findings 1 to 3 answer the main question of #942: **the new device cannot be left
to find out by itself.** It needs a signed statement. Findings 11 to 15 show that
it cannot be left to find out either when the statement **no longer** holds: what
the ordinary rules call a good base depends on the lost versions a device knows.

## Decision

An admin may hand over a state that is not checkable to one new device, after
seeing what is not known about it. We call this an **unverified handover**. It
changes no verdict anywhere: the state stays unverified on the approving device,
on the new one and in the folder.

### 1. When it is offered

All of this must hold. The device checks it again when the consent arrives.

1. **No start that can be checked.** The ordinary rules (§8.4) find none from which
   the new device reaches every floor (#943). If there is one, the app uses it and
   does not ask. A consent sent anyway is ignored. In a scope that is marked on the
   approving device itself (section 5), what the ordinary rules find is not enough:
   it would hold T for good (finding 11). There, only the end of the mark spares the
   question.
2. **Not checkable, not wrong.** At least one scope the new device may read is
   concerned for one of these reasons:
   - its base is due to be checked and neither verdict is possible (§8.3);
   - the state lies over a **known** void segment (#751), or may lack changes that
     count, and no replay is possible (§15.1);
   - the base may hold values of a device that could write snapshots only on the
     lost branch, and no replay is possible. Only the rule of #944 can see this;
     until it is there, such an approval is an ordinary one (finding 12);
   - the scope is marked on the approving device (section 5).
3. **Nothing else is in the way.** Every other condition for a snapshot that is
   written to be pinned still holds: no open fork, no block after a restore, no
   pending check after a change of branch, no own change missing, own streams
   settled, floors reached, nothing unsent, and no stream that stops a snapshot.
   As for any snapshot, a stream that waits or is quarantined only because of a
   segment of a known lost branch does not stop it (§15.1, #522). A snapshot owed
   after a restore (§8.4) is no obstacle if it is owed only for a reason of point 2;
   the debt stays.

**There is no consent for a state shown to be wrong.** That is the case if

- the check says so (`baseLacks`): a replay differs, or the base covers an invalid
  segment or names a void one as a position;
- a position the device would sign is known to be a void segment;
- an invalid segment below the base is on record (`sync_base_invalid`) while the
  base is due;
- the scope is in `sync_rebuild_pending`, for whatever reason.

In a scope marked on the approving device, only a replay from the anchor counts for the
first point (section 5).

A known void segment **below** the positions is different. It shows that somebody
wrote without the right, not that the state holds the change: an honest device
passed over it. So it may be handed over, and the person is told that the segment
exists, not only that it may.

With a base in doubt, `kind: "streams"` is no start either (finding 6). Such an
approval fails or takes the way of this ADR.

### 2. What the person sees and confirms

The refused approval names, without any content of the data and without full
local paths:

- the new device with its person and its **role**, since the role decides what it may
  pass on: an admin device may hand the state over again;
- the scopes;
- per scope the missing files, by their path in the folder, and known void segments;
- the devices whose changes may be there without the right: those that could write
  only on a known lost branch, and those that could write snapshots only there. If
  the device knows no lost version, it cannot narrow this down. It then names every
  device with a missing segment and says so. If the list is empty, it says that the
  changes may come from **any** device. An empty list is never shown as "none";
- that the list may be **incomplete**. A manipulated former admin device may have
  put in anything, under any name;
- the **state ID** (below).

Before the handover the app names the better ways, in this order: bring the files
back; approve with an admin device that is not affected; use the recovery kit on a
fresh device, if the folder still holds the first snapshot of the club (the *anchor*
of section 5) **and every segment after it**. Without the anchor the fresh device might
take T for good itself, and without a segment it stays behind. For the first way it
says: bring back **all** missing files, older snapshots too, above all the first one of
the club. A segment alone may only show that the state is wrong. Then there is no
handover any more, and without a snapshot to rebuild from the scope can stop receiving.

The handover is a step of its own and never preselected. No text says "checked"
or "safe".

**State ID.** `sha256:<b64>` over the domain string
`ocm.unverified-handover.v1\0` and the canonical JSON of:

- club, approving device, new device, its role and the hash of its pinned request;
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
- **Resuming takes the same snapshot file.** Path and hash of each unverified snapshot
  are stored with the consent, in the transaction that queues the file. Today the
  planned checkpoint is stored only after the starts were worked out, so #945 has to
  turn that round. The file is taken again if it is still in the folder or the upload
  queue with that hash, passes every check, and the new device reaches every floor
  from it (#943). Otherwise, for example after a revocation with a cutoff below its
  position, the device writes a new one under the same state ID. The old one stays
  where it is. No checkpoint names it, so it counts for nobody.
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
  confirmation code. Nobody with access to the folder can add or remove the type.
- **What the new device knows plays no part** (finding 1): the type tells it.
  Section 5 makes sure that the same holds for the end of the mark.
- **Code that does not know the type refuses it** (finding 5). That holds for old
  apps and for every place in our own code that nobody thought of. A flag in an
  ordinary snapshot would fail the other way round: whoever forgets to read it takes
  the state for a good one.

Only these uses are allowed, and only on a device whose checkpoint pins exactly this
file and was written by the author of the snapshot. What they do to the mark is in the
table of section 5.

| Use | Allowed |
|---|---|
| Start of the scope on joining | yes |
| Comparison with a replay from the anchor (section 5), while the scope rests on it | yes, also if its author lost the right to write it since: the state is part of this device's own already |
| Rebuild of that device for another reason, such as a revocation | only if no other base is usable **and its author may still write it** |

**If the author is revoked later or loses the right,** the snapshot is no start and no
base for a rebuild any more, as for every snapshot (§15.1; ADR 0010, section 4). We
make no exception: the author may have been revoked because it was manipulated. A
running device keeps its data and its mark and goes on. If it then needs a rebuild and
no other base is usable, the scope stays as it is, incomplete, and the way out is a new
invitation (ADR 0010, section 4, "No S0 left"). If it had not started yet, it needs
another base. This is a limit we accept.

For everything else, and for **every other device**, it is no valid snapshot. It is
never S0, never a base for joining or for a rebuild, and never a reason for or
against another snapshot, even if a replay would match. It does not stop another
admin device from approving, and it does not count when a device decides whether a
snapshot is due. The approving device does not record it in `sync_own_snapshots`, and
may not use it for its next approval either: that needs a new consent and writes a
new file.

On the approving device nothing changes: `base_due` and every record stay, and it
still writes no other snapshot of the scope.

### 5. The mark on the new device

A scope of a device can be **marked** as not verified. The mark belongs to the scope,
not to a snapshot file. It means `accepted = 'unproven'`, `base_due = 1`, and a local
mark of its own with one of two reasons: a **handover**, if the pinned file is known to be
an unverified snapshot, or else **another base** than one the checkpoint vouches for. The
local mark alone decides, as today's code may change the other two meanwhile.

#### The table

A base gets under a scope in two ways. The scope **starts**, if the device has no state
of it (no row in `sync_scopes`). Or it is **rebuilt**, for whatever reason. **Only three
things decide about the mark, in the transaction that loads the base: what the checkpoint
says about the scope, which base it is, and whether the scope had ever reached all
floors.** This table is the one place that says how. Everywhere else this ADR only refers
to it.

| What happens | Pinned, ordinary | Pinned, unverified or type not known | `streams` | Not named by a checkpoint |
|---|---|---|---|---|
| Start or rebuild from the **pinned file** | not marked | **marked** | – | – |
| Start or rebuild from the **anchor** | not marked | not marked | not marked | not marked |
| **Start** from any other base | **marked** | **marked** | **marked** | not marked |
| **Rebuild** from any other base, **before** the scope ever reached all floors | **marked** | **marked** | **marked** | not marked |
| **Rebuild** from any other base, **after** that | as before | **marked** | **marked** | not marked |
| No base is loaded, but a **full replay from the anchor** yields the state | not marked | not marked | not marked | not marked |
| **Anything else** | as before | as before | as before | not marked |

"Not marked" ends a mark that is there. "As before" keeps one and sets none. The anchor,
the full replay and what they need are below.

Why the device did not take the pinned file does not matter, nor how good the other
base looks. So there is no list of cases that could have a gap.

- **Pinned, ordinary.** An admin vouched for that file, so it ends a mark as well. Until
  the scope has reached all floors, the device never held what the admin had seen, and
  another base decides what it gets, like a start. After that, a rebuild from another
  base is the situation of every device today. A mark there would hit each of them at the
  first rebuild after its pinned file was compacted. That is a limit (section 8).
- **Pinned, unverified, and `streams`.** Nobody ever vouched for a base. So reaching the
  floors changes nothing, and neither does an earlier proof: if the anchor is gone later
  and the scope is rebuilt from T, it is marked again.
- **Type not known.** The device records the type of the pinned file the first time it
  reads bytes with the pinned hash, also if it does not load them. Until then it cannot
  say that the file is ordinary. Otherwise deleting an unverified snapshot early enough
  would turn it into an ordinary one. The one exception are scopes that rest on the
  pinned file itself since before the update (below).
- **Not named.** A limit (section 8).

**"Ever reached all floors"** is a fact the device records for the scope, once since its
start, at the end of a sync in which the scope has a state, every floor is reached and it
waits for no rebuild. While the device may not read the scope it records nothing, as its
state does not follow the folder then; what is recorded stays. A rebuild goes by what was
recorded **before** that sync. Neither a
rebuild nor a floor that is lowered or found forked later takes it back. The floors as
stored would give a wrong answer: a revocation that lowers one opens it again just before
the rebuild it causes (finding 16), and loading a base judges all of them anew
(`floorsFromBase`).

**Anything else** is, among others:

- a **restore**: the state of the backup comes back with its mark, or without one. If the
  backup has no state of the scope, that scope starts. The checkpoint is carried over
  (§8.4), and so is the type of the pinned file, if either database knows it. All floors
  count as reached once only if both databases say so, like the floors themselves
  (ADR 0005, section 8);
- a scope the device could not read for a while: its state stays (finding 17), and so
  does the mark. If it had never started, it starts;
- the recovery kit on a device that has started already; a restart; a new ACL version; a
  change of branch without a rebuild;
- that no lost version is known, that no void segment is found, that there is nothing to
  replay (`ReplayNotApplicable`), or an equal replay from any other base than the anchor.

**Devices from before the update.** The pinned file counts as ordinary if `sync_scopes`
names exactly that file, by path and hash, as the base of the scope: the old app could
load no other type. Otherwise its type is not known. The old app may have refused the file
and started from a replacement, or rebuilt the scope from another base since. If the file
is still there, the device reads it once after the update and then knows the type. Whether
all floors were reached is taken from the rows as they stand; a floor of the checkpoint
without a row counts as not reached until the next sync has looked. The update itself
marks nothing.

#### What the mark does

- The scope works: it receives, sends and may be written. After a start from the
  unverified snapshot the floors are reached, since that was written at the positions
  they name. Otherwise the floors decide as ever whether the scope is complete.
- The status names the scope as *not verified*, with the reason and, for a handover,
  the device that made it. It is never shown as simply complete.
- **The device vouches for nothing.** It writes no periodic snapshot, no ordinary one
  for an approval, has no settled state (§15.1), and pins no other snapshot without
  the question (section 1).
- **Its positions prove nothing** in any stream the base covers, later ones included.
  A snapshot other than the pinned file is a possible base for it only if every segment
  that covers can be read. The narrower rule of #938 (a missing file alone is no
  suspicion) does not apply here: this device may not know the lost version that makes a
  file suspicious.
- **Its base is no S0** (§15.1), however it was accepted, and also if it lies in the
  folder as a valid snapshot like any other. T would otherwise prove another snapshot like
  it, and an honest one would count as wrong. What a replay from it showed before the mark
  does not count any more. Another snapshot that is not the base may still be T and serve
  as S0 (finding 12).
- **A cutoff does not rest on its positions without a question.** *(Added with #972.)*
  A removal takes the cutoffs from the positions of the device that signs it (§17.4),
  and they count for **every** device, for good. The positions of a marked scope may
  come from T: one that is too low, or has a made-up hash, discards changes of the removed
  device that all others have applied. So a marked scope counts as one whose position is
  **not known**, also in streams the device has read further since. The warning of §17.4
  comes, syncing does not help, and the better way is an admin device without the mark.
  The mark never **prevents** a removal: with the consent of §17.4 the position is used as
  it is. Otherwise a stolen device could stay in the club. A rule that trusts a position
  again once the device has read a segment there would ask less often, but it would be a
  second rule beside "its positions prove nothing", for a question a club sees rarely.
- The purge marks of the base are listed as on every join (§15.1).

#### The anchor and the proof

The *anchor* of a scope is a valid snapshot (§15.1, its author still allowed to write
it) that

- names ACL version **1**, and
- has no frontier above 0, so it covers no segment.

That is the first snapshot of the club (§15.4). Version 1 has no predecessor and has to
be signed by the root key (§8.2, rule 1), so no admin device can write a competitor of
it, on any branch. So no fork lies before the anchor, known or not. Both conditions are
needed: a snapshot without frontiers may also come from a lost branch and hold made-up
values (finding 14), and one that names an early version but covers segments would have
to be believed for these.

**Two anchors.** An honest club has one per scope, or several with the same content. If
the device finds two with different content (compared like a replay), it cannot tell
which one is true. Then **none** serves as the anchor, and a security warning names the
authors. The warning comes in **every** scope the device can read, marked or not, and
also if the second one turns up after the start. It sets no mark by itself: a scope that
rests on one of them stays as it is until the next rebuild. Only a device that was an
admin in version 1 and still is can cause this, and it can sign any state already.

**What counts as a proof:**

1. a **rebuild from the anchor** with every segment after it up to the floors and the
   positions of the device, in the transaction of that rebuild. No rebuild does with
   less (finding 15); or
2. a **full replay from the anchor** up to the frontiers of the base the scope rests on
   **now** (`sync_scopes`) that yields exactly the state of that base. After a rebuild
   this is no longer the one the scope started from.

In both, every segment in between has to be read and judged. If one is missing, or its
key is, or it names a version above the head, there is no proof. If the replay yields
another state, the state is wrong, and case 1 follows.

"Exactly" has the one exception of every replay comparison (§15.1, "Values filled in
locally"): a `created_at` without a field clock on both sides is not compared. So after
case 2 such a time may still come from T. We accept that: it is no proof of anything,
and honest devices differ in it too.

**A start from the anchor** proves nothing and needs no proof. What the device has then
is the anchor and the segments it read and judged itself. If some up to a floor are
missing, the scope is incomplete as ever, but not unverified.

**Why this holds against the attack** (findings 11 to 13). The anchor holds what the
club had before any fork. Whether a segment after it counts follows from its bytes, the
selected chain and the committed key, and not from what a device knows about a fork
(ADR 0010, section 1). So the result is the same on every device, and T plays no part
in it: a change that T lacks is applied from its segment, and a value that only T holds
does not appear. By deleting files an attacker can only **prevent** the proof. Then the
mark stays.

Today `base_due` goes in more than one place, and none of them may touch the mark but as
the table says:

- `recheckBase` with its short cuts (findings 7 and 14), through `recheckBases`;
- `revalidate`, which calls `settleBases` for all scopes once the check after a change
  of branch is done, with or without a rebuild;
- every rebuild, which deletes the row of `sync_scopes` and writes a new one.

#### Which base the scope may use

This is a second question, apart from the mark.

- **Pinned, ordinary or type not known:** ADR 0005, section 7, unchanged. If the pinned
  file cannot be used, only a replacement at or beyond the floors may follow, never an
  older one. So the anchor is no replacement there; it only ends a mark. The strict rule
  alone is not enough (finding 13), hence the table.
- **Pinned and known to be unverified:** the entry counts as `kind: "streams"`. A base
  older than the pinned one is allowed, and the floors stay. Otherwise the device could
  never recover (finding 8).

For a scope known to be unverified and for `streams`, the order is:

1. the **anchor**, if every segment up to the floors and the positions of the device is
   there;
2. at a start, the pinned file;
3. at a start, the anchor also if the **last** segments up to a floor are missing, as
   long as it is usable (§15.1: no gap below the newest segment present). The scope is
   incomplete until they come. That T is there too changes nothing, also if T would reach
   the floors;
4. another base by the ordinary rules. At a start this is the case without an anchor, or
   if a segment in the **middle** is missing, which makes the anchor unusable. At a
   rebuild it is the case as soon as any segment of point 1 is missing;
5. at a rebuild, the pinned file last (section 4).

A base of point 4 or 5 is used only if the scope has to be started or rebuilt anyway:
after a revocation, after a change of branch, or when its state is shown to be wrong.
`replaceBases`, which takes any other base as soon as one is there, leaves a marked scope
alone. If it replaces the base of `members.core`, every scope has to be rebuilt with that,
a marked one too.

In **every marked scope** the device looks for the anchor on each sync and tries the
proof, whatever the reason of the mark. It repeats a failed replay only after a file, a
key or the ACL has changed. Unless the pinned file is known to be unverified, it looks for
that one too, and rebuilds the scope from it if it is an ordinary one that passes every
check.

**Shown to be wrong** is for an unverified snapshot only what does not depend on known
lost versions: a replay from the anchor differs, or the snapshot covers an invalid
segment or names a void one as a position. A replay from any other S0 says nothing about
it, neither for nor against: that S0 may be T. In this case, also before the first sync,
there is **no security warning** against the approving device, which had said that the
state is unverified (finding 4). Any other deviation of ADR 0005, section 7, warns as
before.

**When the files come back,** the approving device does what §8.3 says already: it
rebuilds without the unauthorised changes and keeps its own. The new device does the
same as soon as the anchor and all segments are there. It can need more files than the
approving one, since that one may also use a later snapshot from before a fork it knows.

### 6. An admin device with a marked scope

It may hand the scope over in the same way, with the same conditions and a new consent
for each new device. Otherwise the club would depend on one device again. It cannot
always tell which devices are in doubt; section 2 says what it shows then. The new
snapshot has the type of section 4 like the first. So a state may pass through several
hands, and the statement goes with it every time. Every device in such a chain has the
same way out, and none needs to know what the one before it knew.

### 7. Compaction (#341)

- An unverified snapshot is never the base C and never S0 of a compaction.
- A device whose base is marked or due deletes nothing in that scope.
- An unverified snapshot is kept like a valid one while it is newer than C, and its
  frontiers go into `L[d]`. A join may still need it and the segments after it
  (ADR 0010, section 4).
- The way out has to work before compaction does: #945 to #947 come before #341.

**Open for #341:** an admin device that is not affected may delete segments that an
affected one would need. For a **marked** scope the first compaction is final, as it
deletes the anchor: afterwards only a new invitation helps, or the pinned file if that is
an ordinary one. The anchor is not kept for this, since erased values have to leave the
folder. The addendum to ADR 0004 has to say so, and how a device whose base is only due
recovers.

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
- **Scopes that carry no mark by the table, and a device that does not know the lost
  version** (§8.3, "Limits"; #753). It cannot see that anything is in doubt. It may take T
  for good, and its approvals are ordinary ones. This is the existing limit of snapshots
  in general. A device it approves gets an ordinary pinned file, and no mark either. In
  this ADR the limit remains in two places:
  - **A scope with an ordinary pinned file that had reached all its floors** and is
    rebuilt from another base. This is the situation of every device that joined with a
    checkpoint so far.
  - **Scopes that no checkpoint names:** those a device gains later by a change of its
    role (ADR 0005, section 6), and all scopes of a fresh device with the recovery kit,
    of the founding device and of devices from before the checkpoint. They start and are
    rebuilt by the ordinary rules. We keep that on purpose: no admin said what
    they should start from, so only the anchor could spare them the mark. After a
    compaction, or once the founding device is no admin any more, every such start would
    be marked for good, and after a recovery no other admin device would be there to
    invite the device again. So the app names the recovery kit only under the condition
    of section 2, and warns before a role is extended to a scope whose base is due or
    marked on the device that does it.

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

- A club whose files are all there does not see the question on an unmarked device: a
  replay decides. The same goes for a missing file that cannot be a void segment (#938).
  A **marked** admin device can ask even with all files there: if the founding device is
  no admin any more, its first snapshot is no anchor, and there is no proof.
- It can hit an honest club: a fork, then files deleted by mistake or lost by the
  cloud client. Nothing unauthorised may ever have happened. The club can then admit
  devices again and loses nothing.
- **The price is lasting.** If the files never come back and every admin device is
  affected, each approval asks again, no ordinary snapshot of the scope is written,
  and it is not compacted. Erased values then stay in the folder, encrypted.
- **Ordinary joins pay too,** without any fork, if the pinned snapshot cannot be used and
  a replacement takes its place, at the start or in a rebuild before all floors were
  reached. That takes a vanished file, or an author removed between approval and first
  sync, and is rare. With the anchor and all segments there the mark goes by itself.
  Otherwise the device carries it until the pinned file is back and usable, with the
  segments after it, or until it is invited again. A right to read that is taken away and
  given back costs nothing.
- **Joins with `kind: "streams"` mostly pay for good.** Nothing was pinned because the
  folder held no valid snapshot at the approval, so no valid anchor either. Unless that
  one comes back or its author becomes an admin again, only a new invitation helps, once
  there is a valid snapshot to pin. The same can hit a device that joined this way before
  the update, at its next rebuild. This is the time between the removal of the only
  author and the next snapshot. To make it rarer still, the approval first tries to
  write a snapshot itself (#943, #945).
- **What the strict way out costs.** Nothing, if the files come back with the first
  snapshot of the club and its author is still an admin device. Otherwise the new device
  stays marked although nothing may be wrong, also if the approving device could clear
  its own state in the meantime: if the first snapshot is gone for good, if the device
  that created the club was revoked or is no admin any more, or after a compaction. The
  device goes on working, but is shown as not verified and, as an admin, asks at every
  approval. The remedy is to revoke it and invite it again with an admin device that is
  not affected, if there is one; its changes are sent before that. We take this price:
  the looser rules would save an honest club one invitation and hand an attacker a
  state that counts as good.
- **Open:** a club without any such device has no guided way to start over with its
  data. The app cannot leave a confirmed club and keep the data. This needs an issue
  of its own, and it is not a reason to drop the mark.

## Old app versions in the same club

| Old app is | What happens |
|---|---|
| a member, any role | It ignores the unverified snapshot and syncs as before. Nobody is stopped. |
| the new device | The join succeeds, but it refuses the pinned snapshot: nothing of the scope is loaded, it is incomplete, with a security warning. After the update it starts by the table. But if a replacement of ADR 0005, section 7, turns up before the update, it starts from that **without a mark**. The update sets none either, but it does not take the pinned file for an ordinary one: its type is not known, or read from the file if that is still there ("Devices from before the update" in section 5). So a later rebuild sets the mark by the table. The same holds for a start with `kind: "streams"`, where no file is pinned. |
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

*The table* is the one of section 5. None of its answers depends on known lost versions.

| Attempt | Result |
|---|---|
| Delete files until all admin devices are affected | Causes the question, which a person decides. It cannot cause a handover. |
| Delete the files of the lost ACL version too, so that the new device suspects nothing | Changes nothing in the table. |
| Leave T, all segments and no first snapshot in the folder, so that the new device rebuilds from T or takes it for S0 | T is no anchor. The scope stays marked, whether the device uses T or not. |
| Delete the unverified snapshot before the new device has read it, so that T replaces it | T has to reach every floor and not be older than the pinned one. If it does, the scope is marked, also in every later rebuild from T: the type stays unknown. |
| Let the new device read the unverified snapshot but not load it, for example since its author is removed, so that it starts from T | Marked. |
| Delete all snapshots before an approval, so that nothing is pinned, and put T back afterwards | Marked. |
| Hold back the last segments, so that the device starts from the anchor or the pinned ordinary snapshot, and cause a rebuild from T later, for example by a revocation | Marked, as the scope had never reached all floors. |
| Let the device prove its state, then delete the anchor and wait for a rebuild from T | Marked again after a handover or with `streams`. With an ordinary pinned file see the next row. |
| Delete the pinned ordinary snapshot of a device that has reached its floors, and wait for a rebuild | Works, if T is valid by the ordinary rules, reaches every position of the device, and the device does not know the lost version. Limit of section 8, as today. |
| Delete the first snapshot and wait for a change of role or a recovery on a fresh device | The same limit. |
| Delete the first snapshot for good | The mark of a handover can never go on the device. It costs a new invitation, not a check. |
| Name made-up positions in T, so that a marked admin device discards changes of a device it removes | The app asks first, as the position counts as not known. With consent they can be lost (§17.4). |
| Put a forged anchor there | It needs the key of a device that is an admin in version 1 and now. Such a device can sign any state already (§15.1). Beside the true one it proves nothing and causes a warning on every device that can read the scope. |
| Change the type of a snapshot | Breaks signature and hash. |
| Point other devices to the unverified snapshot | It counts only for the device whose checkpoint pins it. |
| Get a consent used for another device or after files changed | The state ID differs; nothing is written. |
| Delete more files after the consent | The same, as long as no checkpoint is stored. After that the handed-over state is fixed by its hash. |
| A manipulated approving admin writes the state as an ordinary snapshot | Possible, and no new power: an admin with `rw` can sign any state already (§15.1). |
| The device that lost its rights wants its changes to live on | It can gain: after a consent they reach one more device. That is the **accepted risk** of this ADR. It stays visible, per device, and ends when the anchor and all segments are back. |

**Metadata.** Anybody who can read the folder sees from the header type that a handover
took place. Mostly also for whom: the header names the author, the time and the scope in
clear text, and the access list next to it names the devices admitted at that time, with
person and role. So the folder shows that this person started with an unverified state.
It shows nothing of the data. We accept this, since the access list shows the admission
itself already.

## Consequences

- The club can admit devices again in every case of section 1, also without any
  snapshot that can be checked.
- No state becomes verified by a decision. The table of section 5 alone says when a scope
  is marked and when that ends.
- After the first compaction (#341), or without the first snapshot, a marked device can
  only be invited again, unless a pinned ordinary snapshot comes back.
- New code in sensitive places: a second snapshot type, local columns and their
  migration, the replay from the anchor, the order of bases in section 5, and the
  consent in the approval. #945 gets the `security-reviewer`.
- Each handover writes one more full snapshot per concerned scope. A marked device may
  have to replay the whole history of the scope.
- **Assumed, to be shown by the tests of #945:** that the new device reaches all
  floors; that both devices lose the unauthorised change and keep their own once the
  anchor and all segments are back, also if the new one does not know the lost version
  and if a floor names the void segment; that the replay from the anchor yields an honest
  state exactly; that findings 15 to 17, which were only read, hold; and that an app from
  before this ADR behaves as in the table above over a whole join, not only for the
  single checks of finding 5.

### Changes to other documents

This ADR changes no other rule text, as nothing of it is built. §8.3, §8.4, §15.1,
§15.2 and §20 of the specification and `docs/data-model.md` follow with #945. ADR
0005 and ADR 0010 point here.

### The issues that follow

- **#943:**
  - A scope whose base is in doubt must not be approved with `kind: "streams"`
    (finding 6). Checking the files from segment 1 on does not catch it if they are all
    there.
  - An admin device does not pass on a scope in which it has not reached all floors
    itself, also not with a snapshot of another device, which `pinNewest` would take.
  - Before it names `kind: "streams"`, the approval tries to write a snapshot itself
    (`writeToPin`). Whichever of #943 and #945 comes first does this.
  - *Built (#966):* all three. An approval is refused for a base in doubt
    (`ErrScopeUnchecked`) and for an own floor not reached (`ErrFloorsOpen`), and it
    writes a snapshot before it names `kind: "streams"`. #967 added that floors also hold
    over several approvals ([§8.4](../sync-protocol.md#84-rollback-protection), "Floors of
    earlier approvals"). A handover (#945) has to record its floors the same way.
- **#945:** the type of section 4; the mark, the record that all floors were reached and
  the type of the pinned file as local state that outlasts a rebuild and a restore; the
  table, applied in one place for every start and every rebuild; the anchor, the proof and
  the order of bases; no false warning; consent and snapshot file stored together before
  the ACL version; and the tests with an older app. "Complete" there means "all floors
  reached"; the status says *not verified*. It also needs #939, which changes the same
  check. Tests it needs beyond the issue; unless they say otherwise, T is in the folder,
  the anchor is not, and the device does not know the lost branch:
  - **every cell of the table**, and the cases listed under "anything else", among them a
    backup from before and one from after the start of the scope, and a right to read that
    is taken away and given back, before and after the start;
  - the anchor is gone, all segments are there: once with a **change missing** in T, once
    with a **value made up** as in #944 (findings 11 and 12). The mark stays over more
    syncs, a restart and a rebuild for a revocation, and an approval asks. Then the
    anchor comes back: the mark goes, and the state is right;
  - **start from the anchor with the end of a stream missing, then a revocation with a
    rebuild**, with `streams` and with an unverified pinned file. Without the anchor the
    scope rests on T, marked. With the anchor but still without the segments too. With
    both it is rebuilt from the anchor, not marked;
  - the same **with an ordinary pinned file** as the start. If that file or the missing
    segments are gone at the rebuild: T, marked. The mark goes once the segments are
    there with the anchor or with the pinned file. If all of it is there at the rebuild:
    rebuilt from the pinned file, not marked;
  - a scope with an ordinary pinned file **had reached all floors**, and a revocation
    lowers one of them and causes a rebuild from another base in the same sync: no mark
    (finding 16);
  - the **proof was given, the anchor is gone, rebuild from T**: marked again after a
    handover, with `streams`, and if the pinned file was never read; as before with an
    ordinary one;
  - an anchor with a gap, at a start, for `streams`: if the **last** segments are missing,
    the scope starts from the anchor, incomplete and not marked. If one in the **middle**
    is missing, it starts from T, marked;
  - the pinned file is gone before the first sync (finding 13) and comes back later: as an
    ordinary one the mark goes, as an unverified one it stays;
  - a pinned ordinary snapshot was read but not loaded (author removed, later cutoff):
    starts from T, marked;
  - the author of the unverified snapshot is revoked. Before the first sync, after the
    file was read: starts from T, marked, **no security warning**. After it: data and mark
    stay;
  - the unverified snapshot is **shown to be wrong before the first sync** (it covers an
    invalid segment, or names a void one as a position): starts from T, marked, no
    security warning. With the anchor and all segments there: from the anchor, not marked;
  - a marked device **leaves a branch of the ACL**, with and without a rebuild: the mark
    stays (`revalidate`, `settleBases`);
  - a base without frontiers that names a later version is no anchor (finding 14);
  - two anchors with different content: neither serves, and there is a warning, also in a
    scope that is not marked and if the second one comes after the start;
  - a scope rebuilt from another base is compared by that base, not by the first one;
  - a new admin device writes no ordinary snapshot and approves nobody without a new
    consent (finding 2), and the same one further on in the chain;
  - a resumed approval takes the same file, or a new one if that does not serve any more;
  - an existing database is updated: nothing is marked by that.
- **#946:** the answer also names role and person of the new device and known void
  segments, and says if the list of devices could not be narrowed down or is empty. The
  status tells the two reasons of a mark apart (section 5). Before a role is extended, the
  API says for which new scopes the base is due or marked on this device (section 8).
- **#947:** shows the role, and "any device" for an empty list. It also says to bring
  back the **first snapshot of the club** together with the segments, that the new device
  needs the current version, what to look at afterwards, and that a device that stays
  marked can be revoked and invited again. It names the recovery kit as a way only while
  that first snapshot **and every segment after it** are there. The text for the reason
  "another base" must not speak of a handover: nobody consented to anything there. It
  shows the warning of #946 when a role is extended.
- **#944:** brings the third reason of section 1. #945 does not have to wait for it: the
  table and the proof of section 5 do not depend on it. The one that is merged second adds
  the reason to the approval and a test for it. Both belong in the same release. #944 also
  has to look at a base without frontiers, which passes unread today (finding 14).

## Alternatives considered

| Alternative | Why not |
|---|---|
| Recovery kit only | Safe only while the folder holds the first snapshot and every segment after it, and anybody with access to the folder can delete one of them. It stays the better way where it works. |
| Prove it with the clocks of the fields | A manipulated former admin device can name any author. A wrong proof would turn into a verified state. |
| Clear `base_due` on request | One click would make the state verified for good: for snapshots, for all later approvals, and for compaction, which would then delete the evidence. Nothing would be corrected when the files come back. |
| Start a new club | Gives up history, devices, keys and the recovery kit, and the app has no guided way for it. The state taken along would be just as unverified, but nobody could see it any more. It remains for the cases of section 8. |
| Let the new device find out by itself (`unproven` as today) | Fails without the files of the lost version, and does not stop snapshots and approvals (findings 1 and 2). |
| Let the mark go with any base the ordinary rules accept | What they accept depends on known lost versions. T would pass on a device that knows none (findings 11 and 12). |
| Carry the approving device's knowledge of the fork along, signed, and decide with it | It can be incomplete: that device may have joined late, know only one of several lost versions (§8.3 keeps one per number), or have got its own state by a handover. Nobody could tell. A proof must not rest on it, and the proof from the anchor does not need it. As a mere hint it would add a format and nothing else. |
| Take any snapshot without frontiers for the anchor | It may come from a lost branch and hold made-up values (finding 14). |
| Mark a scope only in listed cases, or only at its start | Earlier versions of this ADR did. Each list had a gap: a pinned file that was read but never loaded, then a rebuild before the floors were reached. |
| Mark every base that is not the anchor, also without a checkpoint or after the floors were reached | Would mark every scope gained later, every recovery, and every device at the first rebuild after its pinned file was compacted, for good once the anchor is gone (section 8). |
| No start at all if the pinned snapshot cannot be loaded | Safe too, but it would take the replacement of ADR 0005, section 7, from every ordinary join. The mark keeps that and is just as safe. |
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
- **Security first.** Every doubt the device can see stops the approval until a person
  decides, every other device ignores the result, and no decision ends the mark. What is
  known to be wrong is never handed over.
- **No cost.** No service, account or dependency. No new network traffic.
