# ADR 0010: A device's own stream after a lost ACL branch

- **Status:** Accepted; partly implemented (#514): readers (sections 1 and 4,
  and of section 7 what
  [§8.4](../sync-protocol.md#84-rollback-protection) of the specification
  describes), and sending the changes of void own segments again, with undone
  purges named (section 2). "Implementation
  status" in [§8.3](../sync-protocol.md#83-concurrent-acl-edits) of the
  specification lists what is open. Until then a stream that cannot be settled
  for one of the open reasons does not stop the device from writing.
- **Date:** 2026-12-22
- **Issue:** #514
- **Refines:** §8.3, §11.3, §13.2, §15.1 and §17.4 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0009](0009-acl-fork-decision-and-skipped-epochs.md);
  section 4 adds an exception to
  [ADR 0005](0005-enrollment-checkpoint.md), section 2
- **Exception to section 4:** a state that cannot be checked, handed over
  knowingly ([ADR 0014](0014-knowingly-handing-over-an-unverified-state.md))

## Context

The root key decides a fork of the access list (ACL). A device that had
followed the losing branch may already have written segments there. Their
headers name an ACL version by number only. Files are written once and a
sequence number is never used twice, so these segments stay in the stream.

**Read in the code** (`main` at `7bb9036`):

1. `verify` refuses a segment if its author has no `rw` in the selected version
   of that number, or if the epoch differs. After three attempts the stream is
   quarantined, and `pullStream` does not look at it again unless the device is
   revoked. A segment naming a version above the head waits.
2. It accepts the segment if number, epoch and right happen to fit. The clock
   epoch then comes from the selected version. The author keeps the one of the
   lost branch in `sync_history` and in its field clocks.
3. If both branches used the same epoch number with different keys, decryption
   fails. `f.Open` tells this apart from damaged content (`ErrDecrypt`,
   `ErrMalformed`), but `verify` treats both alike.
4. A purge by a device that is no admin in the selected version quarantines the
   stream at once, before the HLC range is checked.
5. `flush` runs before the check of #513. `writableVersion` looks for the exact
   clock epoch of an outbox entry; if the selected chain has none, the entry
   stays in the outbox.
6. Order within a segment is checked, order between segments is not. An op
   with an older HLC may therefore follow in a later segment.
7. A snapshot from a fork on is invalid if it covers a segment that does not
   count (`branchSnapshot`). If a covered file is missing, the device's own
   verified position is enough. A device that knows no lost branch checks none
   of this.
8. A revoked device has a cutoff only for scopes it could write right before
   (§8.2 rule 9). Any other position above 0 forces a rebuild and makes
   snapshots naming the stream unusable.
9. `ScopeKey` returns only keys the selected chain commits to. Keys of the lost
   branch may still lie in `sync_keys` or `sync_key_drafts`.
10. Headers are decoded strictly: an unknown field makes the file malformed.

No function of the app raises a clock epoch; that takes another or a manipulated
app. None of the cases above was reproduced with a test for this ADR.

## Decision

The stream goes on in the same place, with the next sequence number. Readers
treat a segment without authority as **void**, the author **sends its changes
again**, and the recovery kit raises the chain where numbers are missing.
**No file format changes.**

### 1. Readers: void segments

**The order of checks is binding.** The first line that applies decides.

| # | Check | Result |
|---|---|---|
| 1 | Malformed, or rules 1 and 2 of §13.2 fail (name, club) | as today: rejected |
| 2 | The named version is above the head | waits |
| 3 | Rules 3, 4 and 6 fail (device and signature, `prev`, cutoff) | as today: rejected, or waits for the cutoff prefix |
| 4 | No `rw` on the scope in that version, or not its epoch | **void**, without decrypting or looking at key, schema or content |
| 5 | Schema newer than the app, or key missing | waits |
| 6 | The key the ACL commits to does not open it (AEAD tag, `ErrDecrypt`) | **void** |
| 7 | Content invalid: gzip, JSON, ops, HLC range and order, form of a purge | rejected, quarantine as today |
| 8 | It holds a purge, and the author has no `rw` on `admin` in that version | **void** |

Line 2 comes before line 3, as today: the first segment of a new device may arrive
before the ACL version that admits it. Test to add: it waits over more syncs than
the quarantine takes, and is applied once the version is there.

If the selected chain **already lists** the device, its signature is checked in
line 2 too, and a wrong one is rejected as usual. So a forged file does not look
like normal waiting. This cannot hit a legitimate change of key: `sign_pub` of a
listed device never changes (§8.2 rules 5 and 7, `checkDevices`), and
`device_id` is derived from it. A new key is a new device with its own stream.
Only a device the ACL does not list waits unchecked.

The verdict follows from the bytes, the selected chain and the committed key. It
depends neither on the order of arrival nor on what a device knows about the
fork or on keys only some devices have. So all updated devices agree.

**Effect.** Nothing of a void segment is applied, listed or observed, and never
a part of it. The next segment must name its hash in `prev` and is checked on
its own.

**Position.** A stream's position is always its last segment that **counts**. It
moves over void segments only together with a later one that counts. Void
segments at the end are remembered, so that they are not read again, but they
appear in no position, frontier, floor or cutoff an updated device writes.

- For its **own** stream, `sync_streams.seq` and `hash` stay the last segment the
  device **wrote**; the next one always follows it, so no number is used twice.
  The position that counts is kept separately and is the one that goes into
  frontiers and floors.
- A stream of only void segments stays at 0. A device that never had `rw` in the
  selected chain can thus write what it likes: after its revocation nothing is
  rebuilt and no snapshot becomes unusable, although it has no cutoff.
- Test to add: a read-only device writes void segments, an admin writes a
  snapshot, the device is revoked; no rebuild, and the snapshot stays valid.
- A foreign floor or cutoff may name a void segment. It is reached when the
  chain up to that hash is verified. The stream then ends at the last segment
  that counts; the need of a rebuild is lowered to it.
- A revoked device without a cutoff whose stream has no counted segment ends
  regularly at 0. It is not quarantined, as `pullStream` does today, since that
  would stop periodic snapshots.
- For a stream with counted segments but no cutoff, §17.4 stays as it is.

**Record.** Each run of void segments is one entry: stream, first and last
`seq`, count, last hash and reasons. This bounds the list by the number of
counted segments, whatever a device writes. For the stream the record is only a
cache: a check up to a cutoff starts at the position and reads the void files
again. If that chain meets the cutoff hash, it replaces the record. Without a
cutoff, a segment that does not fit the record is an error as for any wrong
`prev`, with a security warning.

**Warning.** The sync status lists all runs. Admin devices show a security
warning unless a **known** version of the losing branch with exactly the named
number explains the segment: the device had `rw` and that epoch there, and for
line 6 another committed key, for line 8 `rw` on `admin`. An unknown version
always warns, also after an earlier fork.

**Checked again.** Leaving a branch checks void and counted segments anew; any
difference rebuilds the scope (§8.3). If the file of a recorded void segment is
gone then, its verdict under the new branch is unknown: the scope waits and is
incomplete, as for any file that cannot be checked. Only for snapshots (section
4) it keeps counting as void. Existing quarantines are checked once more after
the update, after each change of branch and after a restore.

### 2. Author: settling the own stream

An author settles each scope it may read after it left a branch. Until that is
done it writes **no** new segment and no snapshot of the scope. The step comes
before `flush`, and after or together with the rebuild of #513.
*(Refined during implementation:)* the wait applies per scope, and as long as the
data applied on the lost branch was not checked and rebuilt there. A scope
without an own segment waits too; one that is fine does not wait for another.

**Detection.** Every own stream is checked once after the update, after each
change of branch and after a restore. A migration resets `own_checked`, because
the check of #521 did not compare clock epochs. This does not rely on the stream
being blocked, nor on a recorded branch.

**Reading.** The files come from the upload queue or the folder. For its **own**
segments only, the device may use a key of the lost branch: one it still holds,
or its own key file under `keys/<scope>/<epoch>/`. In both cases `key_checks` of
a version in `sync_acl_branches` must commit to it. Such a key is
never used for foreign segments or for writing. If there is none, the header is
still readable: the verdict is known, and the ops come from `sync_history`.
*(Refined during implementation:)* the key of the selected chain is tried first.
Ops the history lacks are applied to the local data too. Their stored clock epoch
`c` (below) is that of the version of the lost branch the segment names, if it
gives the device `rw` and commits to the key; of several the lowest, so that an
old change beats no newer one for that; without one (an unrecorded change of
branch) that of the selected version with this number. A missing key matters only
where the history lacks ops or values: otherwise the ops go back from the
history. If the selected chain uses the epoch, the key may still arrive, so the
entry names the segment as one that holds the whole change (`taken_from`).
`MISSING_KEY` appears as `missingOwnKeys` in the sync status, with scope, epoch and
folder. A key file that cannot be read now is not reported as missing, and nothing
is decided for good because of it.

| Own segment under the selected chain | What happens |
|---|---|
| counts | Stays sent. Its history entries get the clock epoch of the selected version, as on all other devices. |
| void | Its ops go back to the outbox with their original HLC, unless an op with the same HLC is in an own segment that counts or already in the outbox. Their old history entries are removed. |
| void, cannot be decrypted, and the history lacks an op or its values | The scope waits with the existing code `MISSING_KEY`. The message names the way out: bring the key file back from the folder's bin or version history, or the fallback of section 6. |
| names a version above the head | The scope waits (section 3). |
| file missing | Section 5. |

*(Refined during implementation, #750:)* "with the same HLC" means with all columns
of the op. The copy that counts may hold only the rest a purge had left, sent before
that purge stopped counting. Then the whole op goes back. One case is
different: the missing columns are ones the user had erased with a purge that was never
sent. They are not sent, and a rebuild takes them from the device too ("Purges" below,
#829). `docs/sync-protocol.md` §8.3 names the limits.

**Clock epoch of ops to send.** For every op going back, and every entry already
in the outbox, let `c` be its stored clock epoch. It gets the clock epoch of the
newest version of the selected chain in which the device has `rw`, whose clock
epoch is not above `c` and whose key epoch is the current one; without such a
version, that of the head. So no entry gets stuck, and nothing is encrypted with
an old key that a device revoked since may hold.
*(Refined during implementation:)* "already in the outbox" means made before the
device last left a branch, or with a clock epoch no version of the chain has in
which the device may write. Any other waiting change is one made offline, as on a
device that never left a branch (§12). Without `rw` in the head, a waiting change
is changed only if its clock epoch is above the head's. For a purge the version
must also give the device `rw` on `admin`, or it could not be sent under it.
**Limit:** whether a change was made before the device left the branch follows
from two times of the device's own system clock (`sync_outbox.created_at` and
`sync_acl_branches.left_at`). If that clock was changed in between, the answer
may be wrong. A change from before then counts as one made offline: if the
selected chain has its clock epoch, it keeps that and may be encrypted with an
older key, which a device revoked since may hold, as with any offline change
(§9). The other way round, a change made offline gets the clock epoch of the rule
above. No change is lost and none waits for this reason.

**Rebuild.** The scope is rebuilt in the same transaction if a clock epoch
changes or an own purge no longer applies. The device then holds exactly the
tuples `(clock_epoch, hlc, device_id)` everyone else computes. As in §17.4, a
rebuild of `members.core` covers all readable scopes in one transaction, so they
are settled together. Without `members.core` each scope has its own transaction,
so one that cannot be rebuilt holds no other back.

**Why the original HLC.** Later changes by others still win, and sending an op
twice has no effect (§13.3). A new HLC would let old changes beat newer ones.

**Purges.** Values erased by a purge that counts are scrubbed before anything is
sent again. Values erased only by a purge of the lost branch are read back from
the device's own segments (#513). An own purge is sent again only if the device
was an admin ever since it was confirmed (refined by #799 below). Otherwise it is not applied in the rebuild and never sent
later by itself, since erasing needs a confirmed action (ADR 0004). An admin
device that had applied a purge of the lost branch, its own or not, lists table
and row id with the note to repeat the deletion, never values.
*(Refined during implementation, #738:)* also an admin device sends an own purge
again only if its history holds it. One it knows only from the file of the void
segment (after a restore, or if the sync stopped before a segment was read back)
is not sent and not applied, only listed. It may be one the device had listed
before, and whoever can write to the folder can bring that about by holding a
file back. The price: after a restore, a purge that was confirmed and never
listed has to be repeated too.
*(Refined during implementation, #788:)* a backup can bring a listed purge back, in
its history or in its outbox. So the list holds the HLC of each own purge, and a
purge on it is never sent, also not by an admin device. Table and key alone would
hold back a later, newly confirmed purge of the row too. For an entry from before
the HLC was stored it is not known which purge it was: every own purge of the row
that comes back from a void segment, or with the outbox of a backup, is only listed
then. At worst it is confirmed once more.
*(Refined during implementation, #746:)* the same goes for an own purge that was
never sent. Once the device was no admin at any time since it was confirmed, that
confirmation is spent: the purge is taken out of the outbox, undone by a rebuild
and listed. Whether that is so follows from the ACL version of the confirmation,
kept with the outbox entry, and the versions accepted since, not from a mark set at
the time. So it also holds for a backup from before the loss. Which versions the
device had left before the confirmation is kept with the entry too, not derived
from the device's clock: had that run ahead at the confirmation and been corrected
later, a loss on a branch left since would be missed and the purge sent. **Limit:**
a version left before the confirmation, accepted again and left once more at the
very same millisecond of a clock set back counts as left only before. A purge that
waited before an update to this version has no such record and is confirmed once
more if the device was no admin in any version it had left. Issue #746 first
wanted the purge to stay applied on the device. That is not safe: the device's
snapshots would carry it to everybody once it is an admin again, every rebuild
would drop it, and the deletion could not be repeated there. The values of changes
that were not sent before the purge are lost either way. A change of the row that
was sent only on a lost branch does not get its purged values back either, unlike
after a purge in a void segment: nobody else has them under the selected chain, and
its user wanted them erased.
*(Refined during implementation, #799:)* a purge of a void segment follows the same rule.
At first it was enough that the device was an admin in the head, and the head counted as
the version of the confirmation. A loss of the right before the device settled its stream
was then forgotten, and the purge went out to everybody. Now the version the segment
names counts. The header holds only its number: if the device does not know exactly one
version it can have written the segment under, the purge has to be confirmed once more.
A loss on the lost branch itself, after the segment, counts too. The device takes the
purge back only after it left that branch, so what it had left at the confirmation is
kept with the purge when it is sent (`sync_history.purge_left`). Taking all versions
left into account instead would have needed no new column, but each admin that had once
been none on a branch left would have had to confirm every such purge again. No file
format changes.
*(Refined during implementation, #829:)* that has to outlive another change of branch
and a restore, where the whole change comes back from a void segment, the history or
the outbox of a backup. So the device notes whether a listed purge was ever in one of
its segments, and for one that never was the HLCs of the changes it took values from.
Such a change is only sent with what the purge had left. The purge is `["*"]`, so that
follows from the change itself, and no column names have to be stored. If the purge was
in a void segment, the values come back and everything is sent, as before. Holding back
every change of a listed row would lose changes that have to come back.
*(Refined during implementation, #789:)* after a restore the history can lack an own
purge that counts, while a change it covers comes back from a void segment. If only
that change came back at first, somebody could hold the file of the purge back before
the device reads it, and the values would be sent. So an own segment that counts and
holds a purge is read back in the very transaction that settles the stream or rebuilds
the scope, before the changes. That needs no further state: the history then has the
purge for every later sync and rebuild. Holding the scope back until the file is there
is no way out, since whoever can write to the folder could prolong that for any time.
*(Refined during implementation, #837:)* the outbox of a backup can hold such changes
too, and while the file of an older own segment is missing, neither the stream is
settled nor anything above that gap read back. So right before it writes segments of a
scope, the device also reads back each own segment that counts, holds a purge and can
be reached along the hash chain from its own position. The order does not matter for
that: the purge is final, and the older segments are applied without the values it
took. The stream stays unsettled, so no snapshot is written after a branch was left.
*(Refined during implementation, #749:)* reading the values back and listing the row
also happen when a purge stops counting only because its author was revoked with an
earlier cutoff, without any lost branch (§17.4). There the rebuild waits for an own
segment only if no purge that counts covers the row afterwards.
*(Refined during implementation:)* a device that is no admin any more lists its
own purges it left out in the same way, since its user confirmed them. A row is
listed until it is erased again, but only where the row exists and the device may
read its scope. A change that still waited in the outbox when its row was purged
loses the purged columns there and then (§15.3 rule 5). If it carried erased
values instead, they would overwrite what the others have once the purge does not
count. That could not be corrected later: the change may be in another segment
than the purge, even in one that counts. The same holds for every change that
goes back into the outbox while a purge of its row counts on the device, also an
own purge that was never sent and still waits.
A change taken back from a void segment is marked as such (`sync_outbox`,
`taken_back`), because that segment still holds all of it. If a purge takes
columns of it, the entry stays, even with none left. Every rebuild completes it
from the segment, apart from what a purge that still counts erases. The entry
names that segment (`taken_from`), since a later one may hold the same change
with only what the purge had left. If the file, or the key of an epoch the
selected chain uses, is missing then and no purge of the row counts any more, the
rebuild waits, as the change would be lost otherwise. If what was left had been
sent meanwhile, the whole change is sent once more with the same HLC; only its
missing columns have an effect. If that later segment becomes void too, what was
left goes back in place of the empty entry. All cases are in `docs/data-model.md`.
**Limits:** the purged columns of a change that was not sent before the purge are
lost for good, also a field cleared on purpose. A void segment that no key of the
selected chain and no key of a lost branch the device has opens cannot give a
change back, so its changes are treated like
ones never sent: no rebuild waits for them, what is left of one is sent, and an
entry with nothing left is removed. A new row keeps the
columns it cannot exist without, with the erased value (`''` or `0`), as long as
the purge counts. If it is sent then, these values stay, also if the purge stops
counting. If somebody
else made a row with the same key on the selected branch (attendance, SEPA
mandate, membership years), an older value there is overwritten.
*(Refined during implementation, #747:)* after a purge by **another** device a new
row in these tables waits without these columns. It goes out without them only if a
change of another device that counts is known to make the row. Nothing is
overwritten then, and a change taken back from a void segment arrives in full once
the purge stops counting. Otherwise it goes out with the erased values. That the
author of the purge had the row is no proof: it may know it only from this device,
or from one whose changes do not count any more, and the purge would then wait for
the row everywhere else for good. It is decided when the row is sent, since which
changes count can change until then; if the other change stops counting later, the
row is sent once more with the erased values and the same HLC. What remains: if the
other change is not known yet or cannot be told from the clocks of a snapshot row
(also because its author is revoked: a clock does not name the segment, so it does
not tell whether the change counts), an older value is still overwritten if the purge
does not count, on the sending device too, which applies what it sends; and a row nobody
else has a value of exists with the empty one. While the device may not send it, a
purge that counts waits on the others, and erases a row made anew at once. After an
own purge the erased values stay as described above.

**Files waiting for upload** are uploaded unchanged. The device cannot rule out
that an earlier attempt already arrived, so their numbers count as used.

### 3. Versions above the head

If the lost branch was longer, a segment may name version 9 while the selected
chain ends at 8. It must not be void now: once version 9 exists it might count,
and devices would disagree depending on when they looked.

- After choosing a branch, the recovery kit signs further versions without
  changes up to the highest version that exists on the losing branch **and** is
  named by a validly signed segment of a device active in the selected chain. On
  the affected device it also covers the case of a missing own file (section
  5). A long losing branch alone forces nothing.
- One use adds at most 64 versions. If that is not enough, only the streams and
  own scopes concerned go on waiting; everything else continues. The status
  names scope and version.
- For forks decided earlier, every ordinary ACL change moves the head on, and
  the kit can be used once more.
- Devices never publish such versions by themselves. Two admin devices doing so
  at once would cause the next fork.

A segment that counts then is not unauthorised: its author is active and has `rw`
in that version of the chain the root key selected.

### 4. Snapshots

A snapshot from the lost branch may contain the effects of void segments, and
its header does not show it. These rules apply on **every** device, also if it
knows no lost branch; what is void it knows from its record and from the files
it reads.

| Snapshot | Result |
|---|---|
| A frontier names a void segment | invalid; updated devices never write such a one |
| It covers a void segment, and this device wrote it after settling all its streams | used |
| It covers a void segment, and the replay from S0 yields exactly its state | used |
| It covers a void segment, and the replay differs | invalid (exception below) |
| It covers a void segment, and no replay is possible | **not checkable** |
| It covers no void segment | as today (§8.3), with the refinement below |

*(Refined during implementation:)* the reverse happens too. A segment may count on
the selected chain and have been void on the lost branch, so a snapshot derived
there lacks its changes. A snapshot naming a version at or after the fork is
therefore treated like one that covers a void segment if a segment it covers
counts, but would not have, or with another clock epoch, under a known lost
version with the number it names. This does not apply where the epochs and
committed keys show that the snapshot cannot stem from that branch. So forks in
which only keys differ cost no replay. An own snapshot vouches here too only beyond
the positions its state rests on. **Limits:** a device that knows no lost version
with that number cannot see the case. And if a device admitted only on the selected
chain wrote a segment naming that number, later snapshots over it by others need
the replay although they lack nothing.

*(Refined during implementation, #944:)* a snapshot may also hold values no segment
shows. A device that was an admin only on the lost branch can make them up in a
snapshot of its own. That one does not count, but another admin device may have
started from it there, and its later snapshot passed: reproduced in tests, for a
rebuild with every file in the folder, and for a new device once the first snapshot of
the club was gone (with that one there, the new device refused the pinned snapshot and
did not start). So a snapshot from a fork on is treated like one that covers a void
segment if a known lost version it may stem from let a device write snapshots of the
scope that the selected version with the same number does not. Only a snapshot that was
replayed, or a state the device derived itself from a snapshot naming a version before
that fork, is evidence. For the second the device stores that version (`rests_acl`):
without it, an honest device whose old snapshots are gone could not vouch for its own
state any more, and an honest club with such a fork could admit nobody. We did not
trust snapshots of a later epoch that only the selected chain has: an app version
without this rule may have carried the values over into one.
This only works if the device knows the version that gave the right. So it now stores
every valid version outside its chain, not just the first one per number: an attacker
could otherwise put a harmless version before the one that admits the device, or beside
it. A limit would have to treat every snapshot as unproven once it is exceeded, which
hands the same attacker a way to block the club. **The price:** it also hits honest
clubs, for example if the selected branch removed an admin while a concurrent change
lost. Once no snapshot from before the fork is left and no admin device can vouch for
its state, approvals stay blocked until a state can be handed over deliberately
([ADR 0014](0014-knowingly-handing-over-an-unverified-state.md), #945 to #947, not built
yet). A new invitation needs a device that can vouch. Details and limits: §8.3 of the
specification.

- **The device's own verified position is no proof** once a void segment is
  covered, also if its file is gone and only the record shows it.
  *(Refined during implementation, #938:)* nor is it while the base of the scope is
  due to be checked (§8.3) and the snapshot covers a segment that cannot be read and
  may be void. The position came from the header of that base, so a second snapshot
  of the lost branch would confirm the first. A missing file alone is no suspicion,
  since anybody with access to the folder can cause it: a known lost version must
  have given the device a right the selected chain does not, or *(#953)* the
  selected chain must never have given it the right to write. **Limit:** the device
  cannot tell from its state alone whether such a segment left something in it. The
  clocks of the fields name their authors, but a snapshot written by a device that
  was an admin only on the lost branch could claim any. So a state is never
  released by itself. If the files never come back and no harmless snapshot is
  left, approvals stay blocked; nothing is lost, and the devices go on syncing
  (§8.3 of the specification). That was preferred to the gap, which cannot be
  undone: a new device would take the change over for good. How an admin may take
  over such a state deliberately is decided separately (issue #942).
- **S0** is a valid snapshot that provably covers no void segment and needs no proof
  for another reason above, normally one from before the fork. Such a one always
  comes first. Without it, the base this
  device itself started from (path and hash in `sync_scopes`) serves, even if its
  author was removed since: its state is part of the device's own state already.
  It must either provably cover no void segment, whenever it was accepted, or
  have been accepted under these rules after the device last left a branch.
  - Once the device learns that this base covers a void segment without proof by
    replay, it no longer serves as S0. This stricter rule wins, also for a new
    device whose pinned snapshot was accepted without being checkable.
    *(Refined during implementation, #751:)* what it learned must outlast the
    file, which anybody with access to the folder can delete, a restart and new
    ACL versions. So a void segment found only by reading a file below the own
    base is recorded like any other void run, and a restore keeps it. The price:
    an admin device that cannot prove such a base writes and pins no snapshot of
    the scope any more, as for any known void segment in the part its state rests
    on; another admin device can. An exception to the table above keeps the
    record from blocking the device itself: it may still **rebuild** from the
    base it already started from without a replay, since its state holds the
    effects already, but **only if no other base is usable**. An effect may be
    unauthorised, and a rebuild from any other base removes it, while one from
    the own base keeps it. Where a checkpoint pins the own base, there is no
    other: ADR 0005, section 7, allows no replacement for one that is only not
    checkable, and a replacement would cover the same segments. A base stays
    refused if a replay yields another state, for a scope of the checkpoint even
    from a snapshot that is no proof itself; if only the approving device
    vouched for it; and if it names a version at or after a fork, unless the
    device accepted it since it last left a branch or never left one (a restore
    forgets when it accepted it). Nor does the exception help if the author of
    the own base was revoked or lost the right to write it: no rebuild uses such
    a snapshot. The base stays no S0.
    *(Refined during implementation, #925:)* the same must outlast the file for an
    **invalid** segment. Only the snapshot of a manipulated admin device covers
    one, or that of an app version without the value check of §13.2 rule 9, which
    may have accepted a segment with an invalid value. It gets a record of its
    own, by the hash of the base, and not one as a void run: a stream passes over
    those, but ends before an invalid segment. The record decides about S0
    only. We did not mark the base as one that only the approving device vouched
    for: that would need no new table, but the next rebuild forgets it, and until
    then it takes away the exception for the rebuild above and stops the device's
    own snapshots.
  - If the replay differs only from a base whose author was removed, the snapshot
    is not checkable instead of invalid.
  - Two unproven snapshots never confirm each other.
- **Own snapshots** are recorded with path and hash. The record is dropped when
  the device leaves a branch and on a restore. All checks of §15.1 still apply.
  *(Refined during implementation:)* the record also says how far the state
  rested on a base the device neither derived nor proved. Once a void segment
  in that part is known, the snapshot needs a replay like any other.
- **Joining:** a device uses the snapshot its checkpoint pins also if it is not
  checkable, as today. The approving device wrote it or proved it by replay.

**No S0 left.** If the author of the old snapshots was removed and the own base
is gone too, a device that needs a rebuild keeps all its data, stays incomplete
and says so. The way out is the existing one: a new invitation, whose checkpoint
pins a snapshot. Before the database is emptied, the app offers a backup and
names the number of unsent changes, as in section 6. We add no further mechanism
for this rare case.

**No alternating snapshots.** A snapshot that is not checkable makes a scope due
only while the device has no usable own snapshot naming the current ACL version
in the folder; after that the normal thresholds apply.

**Approving a device.** If snapshots newer than the approving device's newest
usable own one are not checkable, it pins its own, whatever their HLC, if that is
less than 30 days old. Otherwise it writes a new one first. If it cannot (for
example without `rw` on the scope, while a stream waits, or while the base of the
scope is due to be checked, §8.3), the approval fails
before the ACL version is written and names the scope and the reason; another
admin device can approve. A snapshot that contradicts verified positions still
stops the approval.

This is an exception to ADR 0005, section 2, which never skips the newest
snapshot because compaction might delete an older one. The age limit makes that
unlikely: compaction deletes only what a base at least 90 days old covers, and a
join takes at most 42 days (28 until the code is released, 14 after). It is only
safe together with a **condition for #341:** a snapshot that is not checkable
counts like a valid one for the rule which snapshots are kept (ADR 0004, section
8), and its frontiers go into `L[d]`. §8.4 of the specification describes the
current behaviour; the PR that implements this exception updates it.

### 5. Own segment missing in the folder

The device cannot tell whether a missing file counted, and it cannot write it
again: the exact bytes are gone. It does not need to know:

- It takes the ops from `sync_history` and sends them again with their original
  HLC and the clock epoch of the **head**. That is the highest the missing
  segment can have, provided the head is at least as high as the highest version
  the device had accepted on the lost branch. Until then the scope waits
  (section 3).
- If the segment counted, the copies have no effect or outrank the same values
  everywhere; if it was void, they are what counts.
- The scope is then settled. The device may write a snapshot, use it (section
  4) and approve devices. **This is the way out for a single admin device**, and
  it needs no action by the person.
- Own segments before the gap cannot be reached along the hash chain. They are
  read by number and checked by the device's own signature and header.
- The device remembers the missing numbers. If a file comes back, it gets its
  usual verdict and the scope is settled again.

**Only segments from the fork on** can be missing in this sense. Not meant are
those before an own segment, or covered by a valid snapshot, that names a version
before the fork, and those removed by compaction.

The way is closed if the history lacks the ops too (for example after a restore,
#523), if a purge of the lost branch erased values in them, or without write
permission. The scope then stays unsettled and nothing is discarded. The error
code `SEGMENT_FILE_MISSING`, separate from `SNAPSHOT_SEGMENT_MISMATCH`, names
scope, device and file path, never contents. The person can fetch the file from
the bin or version history of the folder, use another admin device, or take the
fallback of section 6.

**No recorded change of branch:** a missing own file locks nothing and nothing is
sent again. `own_checked` stays 0, which matters only after a recorded change.
**Limit:** if a device changed branch with a very old app that did not record it
*and* the file is missing, the case is not detected until the file is back.

**Limit:** another device that has not read the missing file yet still waits for
it, as for any deleted segment today.

### 6. No write permission

- **No `rw` on the scope in the head:** nothing is sent and nothing is deleted.
  The changes stay in the outbox and visible on this device. The status names
  the scope and the number of changes. If the device gets `rw` later, they are
  sent.
- **No read permission either:** as in #513, the scope stays pending; history
  and outbox are kept.
- **Not in the selected ACL, or revoked there:** the device exchanges nothing.
  Here the fallback applies: a clear message and re-admission with a new
  identity (§17.4). Joining needs an empty database. Before clearing it the app
  always offers a backup and names the number of unsent changes. That number
  includes own changes beyond the cutoff and in void segments. They are entered
  again by hand; nothing is transferred automatically, since the club has not
  given the old identity a right to write.

### 7. Crash safety and restore

- Settling is **one transaction**: history, outbox, the rebuild if one is needed,
  and the marks `own_checked` and `recheck`. It reads the outbox inside the
  transaction, so a change made meanwhile is not missed.
- A void run is recorded in one transaction with the position it belongs to.
- Writing segments stays one transaction as today: outbox, `seq`, position,
  history and upload queue. Uploads repeat the same bytes.
- After an interruption before a commit the step starts again from the same
  files. After it, the comparison by HLC finds nothing left to move back.
- If something cannot be read, nothing changes and the scope waits.

| State | After a restore |
|---|---|
| Last segment written in each own stream | the higher number and its hash win, as today (§8.4), whatever the position that counts |
| Position that counts in an own stream | derived again when the stream is settled |
| Void runs | kept from both databases; they say something about files, not about positions |
| Remembered missing own files | kept from both |
| `own_checked`, check of quarantines, check after a change of branch | due again |
| Record of own snapshots | dropped |

Test to add: a restore while the own stream ends with void segments; the next
segment follows the last one written.

## Why no unauthorised segment becomes valid

| Attempt | Result |
|---|---|
| A revoked device writes on, or names an old version | The cutoff is checked before a segment can be void or count. Everything beyond it stays rejected. |
| A device without `rw` writes segments and gets `rw` later | The old segments stay void for good, because they name a version without the right. Only new ones count. This does not hold for segments prepared for a version that does not exist yet, see [ADR 0011](0011-new-epoch-when-a-device-gains-write-rights.md). |
| A device pretends that its segments stem from a lost branch | There is no such claim. A segment counts only by its own signature, version, epoch and key. |
| A device sends rejected content again | It needs `rw` in the selected chain, and can write any value with any HLC there anyway. |
| A device without admin rights purges | Void, nothing is erased. Sending it again needs admin rights. |
| Someone with folder access writes, swaps or deletes files | Without the device's key no segment is void, only invalid. A deleted file makes devices wait, or a snapshot not checkable, never usable. |
| An admin signs a snapshot with effects of void segments | A frontier at a void segment is invalid; otherwise the replay differs or is not possible. |
| Two snapshots of the lost branch with the same effects | Neither can be S0 for the other. |
| Someone signs many void segments | One check each and one entry. The status names the device, so it can be revoked. |

What changes for the worse: one unauthorised segment no longer stops a device's
stream. The warning stays, the block does not.

## Older app versions

No header, path or op changes, so the protocol version and the schema version
stay. Raising the schema version would stop older apps at *every* new segment.

- **As reader:** it stops at the first void segment, exactly as today. It applies
  nothing wrong but lacks everything after it, including the changes sent
  again. After the update it continues by itself.
- **Snapshots:** an app with #521 that knows the lost branch refuses every
  snapshot covering a void segment. If its checkpoint pins one, joining fails
  with a security warning. **New devices therefore need the new version too.**
- **As admin device:** it writes no snapshots of the scope while it is stopped.
  If it revokes the author, it sets the cutoff at its own position, and
  everything after it is dropped, also on updated devices.
- **As author:** updated devices read its new segments again. Its changes from
  void segments follow once it is updated.
- **Extra ACL versions** (section 3) are ordinary root-signed versions.

The version notes must say: after a fork, update admin devices first, and install
the new version on new devices before inviting them. The specification states the
rule as a dated change of protocol version 1 when it is implemented.

## Consequences

- An affected device sends again without a new admission, and keeps its changes.
- Clubs without void segments see no difference except one check of the own
  streams after the update.
- **Accepted:** queued files of the lost branch are still uploaded. They may be
  encrypted with a key that a device revoked in the selected branch holds, as
  with segments of any device that was offline (§9).
- **Accepted:** an old change may get the head's clock epoch and beat a newer
  value, if clock epochs were raised together with a key change, or, for a
  missing own file (section 5), if they were raised at all. Both values stay in
  the history.
- #522 shrinks: void segments no longer block snapshots. Waiting for versions
  above the head and other blocked streams remain. *(Settled since:)* a stream
  held only by a segment of a known lost branch no longer stops periodic
  snapshots, see [ADR 0004](0004-erasure-snapshots-and-compaction.md), section
  7, addendum #522.
- #523 has to use the verdicts of section 1 when it reads own segments back.
- **Compaction (#341)** must not be held up by void segments for good, because
  erased values have to leave the folder. The compacting device may delete them
  like others once its base C passed the replay of ADR 0004, section 8. A device
  that can then no longer check C stays incomplete and is invited again. **Open
  for #341:** no frontier reaches void segments at the end of a stream, or a
  stream without any counted segment. The rule "up to the frontier" would leave
  them, and with them erased values in encrypted form, in the folder. #341
  settles this and the details in ADR 0004.

**Assumed, to be shown by tests:** that the replay of an honest snapshot after a
settled stream always matches (`compareReplay` exists, but was not run with void
segments), and that reading the own streams once is fast enough in real folders.

## Alternatives considered

| Alternative | Why not |
|---|---|
| Fallback only: message, revoke, admit the device again | Safe, and kept for sections 4 and 6. As the only way it needs an admin and re-entry by hand for every affected device, and does not help a club with one admin device. |
| Overwrite or delete the rejected segments | Breaks "written once"; devices that accepted them would see a fork of the stream. |
| Start a second stream under a new path or branch name | A new format. Older apps would ignore it silently, and cutoffs, floors and snapshots know one stream per device and scope. |
| A continuation segment that declares earlier ones withdrawn | A new header field, malformed for older apps. It also lets an author take back segments others already applied, and the result depends on when it arrives. |
| Name the ACL hash in segment and snapshot headers | Cleaner for new files, but it does not help with existing ones and older apps reject the field. |
| List withdrawn segments in the ACL | Older apps reject the whole ACL version, and every case needs an admin. |
| Void only if the device knows a lost branch | Devices that never saw the losing files would decide differently. |
| Treat segments naming a version above the head as void at once | The verdict would change once that version exists. |
| Let the position move over void segments at the end | They would appear in frontiers without a possible cutoff, and one revocation could make all snapshots unusable. |
| Not follow a stream while its device never had `rw` | Solves only part of the above; a device with an earlier right and only void segments has the same problem. |
| Prove S0 by a chain of older snapshots | The replay from a void-free one or from the own base does the same with fewer rules. |
| Send everything again with a new HLC | Old changes would beat newer ones by others. |
| Always use the head's clock epoch | Changes from before a raise, for example from a wrong clock, would win again. Used only where the original is unknown. |

## Hard limits

- **User data belongs to the user.** Only encrypted segments go to the folder
  the club already uses. Local changes are never discarded automatically.
- **Security first.** Every doubt stops the scope. No right is derived from the
  lost branch.
- **No cost.** No service, account or dependency.
