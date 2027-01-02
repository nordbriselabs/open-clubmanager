# ADR 0015: Snapshots that lack changes they claim to hold

- **Status:** Accepted; the check of section 1 is built (#995), each device completes its
  own state and remembers what its base lacks (section 6, #996), and a start by the
  checkpoint (#997) or without an entry (first part of #998) uses and compares completed
  states (sections 2 and 3). A rebuild from an open base loses nothing the device has
  (section 4, second part of #998). The rest follows with #686, #998 and #999
- **Date:** 2027-01-01
- **Issue:** #685
- **Refines:** §8.4, §15.1, §15.2 and §17.4 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0004](0004-erasure-snapshots-and-compaction.md), sections 7 and 8,
  [ADR 0005](0005-enrollment-checkpoint.md), sections 2, 6 and 7,
  [ADR 0010](0010-own-stream-after-lost-acl-branch.md), section 4, and
  [ADR 0014](0014-knowingly-handing-over-an-unverified-state.md), section 5. It adds an
  exception to ADR 0005, sections 2 and 6
- **Condition for:** #341 (compaction), see section 7

## Context

A snapshot names, per stream, the last segment whose changes it holds (its
*frontier*). After a restore, an app version from before #684 could write a
snapshot with the positions of the replaced database and the older data of the
backup. It claims changes of its own author that it does not hold. We call such a
snapshot **incomplete** and one that holds all it claims **complete**.

The device that wrote it reads the changes back, writes a *corrected* snapshot and
never uses its older ones again (§8.4, "Snapshot owed" and "Corrected snapshot").
All of that is local. The incomplete file stays in the folder, and nothing tells any
other device. A device that starts from it lacks the changes, and so does every
snapshot that device writes.

### What was checked

Code of `main` at `25b868b`. Everything here was **read in the code**. Nothing was
run for this ADR: the throwaway tests written for it could not be started in the
environment it was written in. So no finding counts as reproduced, and each issue
below begins with the test that shows its case. *X* is the incomplete snapshot,
*G* the corrected one, *first* is the first snapshot of the club (§15.4).

| # | Finding | Where |
|---|---|---|
| 1 | An approving device pins the newest snapshot that passes §15.1. It compares positions and hashes with its own, never the content. So another admin device can name X until its author has synced, and also an incomplete snapshot of a device that started from X. | `pinNewest`, `contradicts` |
| 2 | The new device compares the pinned snapshot with a replay from the oldest usable one it covers. If that is *first* or another good one, and all segments after it are there, X is refused and the scope stays incomplete with a security warning. So the issue is right only in part: the start is **silent** only if there is no such snapshot or a segment is missing. | `replayAccepts`, `replayBase` |
| 3 | A debt (`snapshot_owed`) is recorded only when a segment is read back. An author that restored a complete database after writing X reads nothing back, owes nothing, and may pin X itself. | `readBackIn`, `owedSnapshot` |
| 4 | *First* is gone, X is the oldest, G is pinned: the replay starts from X, no segment lies between X and G, the states differ. G is refused with `replay_different`, no replacement is allowed, and the warning names the author of G. A later pinned snapshot meets the same X. So a new invitation does not help. | `replayBase`, `replayAccepts`, `fallbackAllowed` |
| 5 | Without a checkpoint entry a scope starts from the oldest valid snapshot, here X, with no comparison at all. | `findSnapshot` |
| 6 | A rebuild without an entry takes the oldest valid snapshot that reaches the positions the device verified. X does, as it names them. The changes the device had are gone, without a notice. | `rebuildSnapshot`, `bridge` |
| 7 | A rebuild or start that needs a replacement for the pinned file stops at the first candidate that fails the comparison. If that is X, a good G behind it is never tried. If there is nothing to compare X with, X is taken. | `searchBase` |
| 8 | Applying a change twice has no effect, and the order of changes does not matter: a field changes only if the clock is newer, and a purge absorbs. Two tests cover the order (`TestLWWOrderIndependent`, `TestPurgeAbsorbingOrderIndependent`). | `replica.Applier.Apply` |
| 9 | The comparison of a replay (`CompareReplay`) takes any two states and a list of changes. It works in memory and leaves out times a device filled in itself. | `replica/replay.go` |

Finding 4 agrees with what the implementer of PR #958 reported to have reproduced.
`TestCorrectedSnapshotVanishes` records only the approval of that case.

### Threat

The way has to protect against an **honest** admin device with an old app version, and
against everything that follows from its file. It is no protection against a
manipulated admin device: such a one can sign any state (§15.1). What changes for that
case is in "Threats".

## Decision

Nobody declares a snapshot invalid. **Each device checks a snapshot against the
segments the snapshot itself names, and takes the changes it lacks from them.** The
folder gets no new file, field or version.

Finding 8 makes this possible. Applying the covered segments once more to the state of
a complete snapshot changes nothing. If it changes something, the snapshot lacked that,
and the result holds it.

### 1. The check

The device follows each stream of the snapshot from its frontier down to segment 1, by
the hash each segment names for the one before. So every byte it uses is one the
snapshot's author signed for. It judges each segment by §13.2 under the accepted access
list (ACL), as in every replay, and applies those that count to the state of the
snapshot, in memory.

| Verdict | When |
|---|---|
| **complete** | Every covered segment was read and judged, and the state did not change. |
| **lacking** | The state changed. The changed state is the *completed* state, as far as the segments could be read. |
| **open** | The state did not change, but a covered segment is missing, half synced, cannot be read now or cannot be judged yet (its key or ACL version has not arrived). Also if the hashes lead to a file the device of the stream did not sign, or a removed device's position does not lead to its cutoff (below). |

- **Shorter way to "complete":** a replay from an older *complete* snapshot that yields
  exactly this state. That is the comparison every join makes today. So where *first* and
  the segments are there, a join does not get slower, and a device that knows one
  complete snapshot only replays what came after it. A snapshot without positions, like
  *first*, claims nothing and is always complete.
- **Lacking with a gap.** If a covered segment is missing as well, the state is completed
  only in part. Then the snapshot is used like an **open** one, but never named in an
  approval. What lies below a missing file is not used: no hash leads to it. If one of the
  segments that **changed** the state is gone since, the snapshot is used nowhere, and the
  scope waits for the file or another snapshot.
- **Void segments** are passed over, as everywhere. **Invalid** ones add nothing, and the
  rules for a snapshot over an invalid segment (§15.1) stay as they are. A stream ends
  before an invalid segment (§13.2), so nothing above one is added either. That takes a
  segment the device of the stream validly signed itself. If the hashes lead to any other
  file, only the author of the snapshot vouches for it, and the verdict is "open". Otherwise
  a manipulated admin device could build such a chain for another device's stream and have a
  snapshot without its changes stored as complete *(made precise with #995)*.
- **Streams of a removed device** count only if they lead on to the exact segment at its
  cutoff (§13.2, rule 6). The snapshot may name a position below it, so the device also
  follows the stream from the cutoff down to there. If a file in between is missing, the
  stream cannot be judged, and the verdict is "open". Otherwise the former key holder could
  bring another branch of its stream in *(made precise with #995; the replays of today do
  not check this)*. If the position does not lead to the cutoff, nothing of the stream is
  added, and the snapshot is never "complete": the position may be made up to hide that it
  lacks what the real stream holds. The verdict is "open", or "lacking" with a gap if another
  stream changed the state. **Cost:** an honest snapshot whose author had taken over another
  branch of that stream before the removal stays "open" for good. Newer snapshots of the scope
  can be complete.
- "The state changed" uses the comparison of ADR 0004, section 8, with its exception for
  times filled in locally.
- **Remembered.** The device stores "complete" and "lacking" by the file hash of the
  snapshot, for "lacking" with the segments that changed the state. So they outlast a deleted
  segment, a restart and a restore (from both databases). What counts depends on the ACL. So
  the hash of the ACL head is stored with each, and a verdict is valid only while that
  version is on the accepted chain: a backup may stem from a branch that lost.
- **Open** is not stored as a verdict. The check is repeated once the missing file, key or
  ACL version is there, not on every sync. A file that is there but cannot be read counts as
  missing. An error of the database is no verdict and ends the check. What an open check waits
  for is kept in memory, so it is repeated once after a restart *(#995)*.
- **Written from a complete state.** A snapshot the device writes itself from a state that is
  complete (section 6) is remembered as complete at once, also if an old segment file is gone.
  Otherwise each approval would write another one.
- **Other own snapshots** are checked like any other. The record of own snapshots
  (`sync_own_snapshots`) says that a state holds no effect of a void segment, not that it
  is complete. Nor does the device's own verified position say that.

**"Complete" is no proof of the content.** It says only that nothing is missing. A
snapshot can still hold made-up values or effects of void segments. All checks for those
stay and are made **after** this one, with the completed state.

### 2. Which state is used

| Use | complete | lacking | open |
|---|---|---|---|
| Pinned snapshot (`pinnedSnapshot`) | as today | its completed state, with a notice | as today, with a notice, unless a later one contradicts it (section 3) |
| Basis S0 of a comparison (`replayBase`) | as today | its completed state | section 3 |
| Start without an entry, or with `kind: "streams"` (`findSnapshot`, `searchBase`) | the oldest usable one that is complete or can be completed | the same, with a notice | only if there is none of the others: section 3 |
| Rebuild, with and without an entry (`rebuildSnapshot`, `searchBase`) | the same, if it also reaches what the device verified | the same, with a notice | only if there is none of the others: section 4 |
| Named in an approval (`pinNewest`) | as today | **never** | section 5 |
| Deciding whether a snapshot is due (`snapshotDue`), or says the same as a new one (`wroteSame`) | as today | does not count, also an own one | as today |
| Base of a compaction | section 7 | never | never |

- **A completed state is no other base.** The file is the pinned one, with the pinned hash,
  and the changes come from segments its header names by hash. So this is the exception to
  ADR 0005, section 6, "the device does not fall back to the replayed state": here the
  device trusts nothing the checkpoint did not already commit to. Floors, cutoffs and all
  other rules of ADR 0005 stay.
- The file is loaded and the changes are added in **one transaction**. If the app stops,
  nothing of the scope is loaded, and the next sync starts over.
- **Purges** among the added changes are listed and warned about like any received purge op,
  with the author of their segment (ADR 0004, section 2.1). The purge marks of the snapshot
  itself are listed under its author, as today.
- A candidate that is refused does not end the search of `searchBase` any more, unless it
  contradicts another one (section 3). This mends finding 7.

**Notice, not warning.** A lacking snapshot comes from an honest device with an old app.
The sync status names the file, its author and the scope and says that the missing changes
were added. It is no security warning. For an open one it names the missing files and says
that the app cannot rule out that changes are missing. That notice stays until the verdict
is found, so **no device starts silently from a snapshot that may be incomplete** (after a
compaction with the limit of section 7). When the files arrive later, section 6 adds what was
missing.

### 3. When two snapshots contradict each other

The comparison of ADR 0005, section 6, stays. It compares the completed states of both
sides. If G is pinned and X is the oldest, X completed equals G: no warning, and the scope
starts (finding 4). If the states still differ, one side holds something no segment
explains. Then, as today, the scope does not start, nothing is discarded, and there is a
**security warning**. It always names **both** files and authors, as the comparison cannot
tell which one is wrong. That also holds if S0 has no positions: a manipulated admin device
can back-date such a file and make its values up.

If S0 is **open**, its completed state may itself lack something:

- The replay equals the snapshot: accepted, with the notice for open ones.
- It differs, but S0 is **replaced** (below): it is passed over, and the next candidate is
  taken.
- It differs otherwise: as for a contradiction. The notice also names the missing files.

**Replaced** means that the same author wrote a newer valid snapshot that covers S0.

**Nothing an older snapshot holds may be missing.** Being replaced only takes S0 out of the
replay. An **open** snapshot has to hold everything that **each** older snapshot it covers
holds, replaced or not, and whether or not segments between them are missing. The device adds
the rows and waiting changes of the older one, with their clocks, to the completed state of the
open one. If that changes anything, or a field has the same clock and another value, it is a
contradiction. Times filled in locally are left out, as in section 1. Older snapshots that are
not checkable (section 8) do not count. This is needed as "newer" proves nothing: X may be newer
than an honest snapshot by the same author from before the restore, which holds a change X
lacks and whose segment is gone.

The same rule serves a start without an entry if **all** candidates are open. Replaced ones
are left out as a start. The oldest of the rest is checked against the older ones it covers, as
above, and compared with every valid snapshot that covers it. If one differs, the scope stays
incomplete and the files are named. Otherwise it starts from the oldest, with the notice. Two
snapshots of which neither covers the other cannot be compared; then only the notice remains.

A **pinned** snapshot that is open is compared with the later ones in the same way, as it may
have been named by an old app version. If one differs, the scope stays incomplete. No other
snapshot takes its place: that would be up to the word of its author. A new invitation by an
updated admin device helps, as it names a better one (section 5).

*(Built with the first part of #997:)* the comparison of the completed states, the start from a
completed pinned snapshot or replacement, the notice, and the warning that names both. A rebuild
with an entry loads its base in the same way, as it makes the same comparison. An S0 or a base
that lacks the changes of a segment that is gone is not used (section 1); an S0 is passed over
then, as if its own file were gone. If the file of that segment is there and only cannot be read
now, the scope waits. In the proof after a fork (section 8), which still compares the files as they
are, no snapshot that is known to lack changes is an S0, also if the device started from it.

*(Built with the second part of #997:)* the notices that stay, and what is open in a warning.

- A notice follows from what the device stored about its base and its state (sections 1 and 6),
  not from the sync that started the scope. So every sync repeats it, also after a restart and a
  rebuild, and for a scope without an entry. That changes may be missing ends once everything
  below the positions could be checked, or if the base is known to be complete. That changes
  **were** added stays true as long as the scope rests on that base; the app decides how long to
  show it (#999).
- No file need be missing for an open snapshot: its author may have named a file that the device
  of the stream did not sign, or a position that does not lead to the cutoff of a removed device.
  So each open segment is named with its stream, its position and the reason. Of the missing
  ones that is only the **topmost missing one per stream**, as no hash leads further down. Once
  that is back, the next one may be named. At most 100 are listed, with the number of the
  rest: missing files first, then wrong signatures and positions, which may point to a
  manipulation. A device that may write can add any number of the others.
- If a device was removed since the base was found complete, that has to be confirmed once from its
  file and the way to the cutoff. While a file is missing for that, the notice is there. Without a
  removal the file of the base is not needed.
- The warning about a contradiction names the open segments below either snapshot in the same way.
  It stays a security warning: whoever can delete files could hide a real contradiction otherwise.

*(Built with the third part of #997:)* the rules for a replaced S0, for an open snapshot against the
others, and going on after a refused candidate, for a scope with an entry.

- **"Older" is not told by the clock.** An open snapshot has to hold what every valid snapshot holds
  that it **covers**, whatever its HLC: an admin device that is behind may write one later that
  covers less and holds a missing change. In the same way "later" means: covers the open one.
- **A base for which a replaced S0 was passed over** is compared with the older ones also if it is
  complete itself. So the word of the author of S0 alone never takes anything away.
- **A later one** has to be what follows from the open one by the segments between them. If one of
  these is missing, it has to hold all the open one holds, and nothing more can be told. If it does
  not, it is completed first. If it is open and replaced, or known to lack the changes of a segment
  that is gone, what it lacks itself is no evidence, but the open one still has to explain what it
  holds. If a segment between them is missing, nobody can tell that, but two values with the same
  clock stay a contradiction.
- **Snapshots that do not count:** those that fail a check of §15.1, those that are not checkable,
  and the base of a marked scope. One that names the `seq` of a floor with another hash is not
  compared either, as it is never S0, but it causes its own security warning
  ([ADR 0005](0005-enrollment-checkpoint.md), section 6). In a club without a fork a missing file
  makes no snapshot "not checkable", so nobody can push one out by deleting. After a fork, or if
  void segments are known, that is so, and only the notice is left. Accepted, as in section 8.
- **Searching on.** A candidate that could not be used is passed over, and so is an open and replaced
  one that contradicts another. Once one was passed over, the one that is used has to hold what all
  valid snapshots it covers hold, also if it is complete itself. A replaced one that contradicts
  another is not forgotten: only a base that **covers** it may start the scope, as only such a base
  is compared with it. One that does not is passed over as well. If the search ends without a base,
  the first of these contradictions is reported with its security warning, beside what else was
  found. Otherwise a folder writer could hide it by spoiling a segment between the replaced one and
  the newer one. So it is with a replaced S0 that differs from a base that cannot be used after that.
  Any other contradiction ends the search, also one with a snapshot whose effects of void segments
  nobody can prove. **Limit:** a snapshot that refutes a candidate that was passed over, by covering
  it, need not be covered by the base used later. If neither of these two covers the other, nothing
  compares them, and only the notice is left.
- **In a rebuild** an open base the scope rests on is not compared with
  the snapshots that cover it, and with those it covers only after another candidate was passed
  over. *(Until the second part of #998 only a base that lacks nothing could follow one that could
  not be used or a replaced S0 that differs. The rule on field clocks replaced that.)*
- **Migrations.** All up to 72 were read for this. None changes a value of a synced table: they add
  tables, columns with a constant default or `NULL`, and local tables. So honest snapshots from
  before and after one hold the same values for the same clocks. A later one that changes values
  without a new clock would make them contradict each other. It has to solve that first.

*(Built with the first part of #998:)* a start without an entry, and the preference for a candidate
that is complete or can be completed, without an entry and in the search for one with an entry.

- **What only the open one holds.** The preferred one is not used if it does not get to the
  positions of all snapshots passed over before it, by its own and by the segments in the folder,
  whether these are open, known to lack a change whose segment is gone, or complete. Otherwise a
  change would be lost whose segment is gone, and without any notice if it was the last one of its
  stream. Positions do not count that the device of the stream did not sign, or that do not lead to
  the cutoff of a removed device. With a missing segment this is rare: the preferred one then has to
  be remembered as complete, or as one that can be completed. **Limit:** a manipulated admin device
  can back-date an open snapshot that names a position without a file. No complete candidate gets
  there, so none is preferred. If that snapshot also leaves out a stream, the others do not cover it
  nor it them, so nothing compares them. The scope then starts with its values, and only the notice
  is left, as before for the oldest snapshot. If the only other open one was replaced, such a
  made-up position can also keep a scope without an entry waiting without a warning, until that
  snapshot leaves the folder. Naming the file comes with #999.
- It also has to hold what each older one it covers holds, as any base after one that was passed
  over. If it does not, a start without an entry ends with the contradiction. In a search with an
  entry the open one is used that was accepted before.
- **Without an entry, if all are open:** the one that is used has to cover each replaced open one left
  out before it, as in a search, and to get to the positions of all before it. For a complete one that
  did not get to those of an open one, the latter is enough, also if it was replaced. If no snapshot
  can be used, the scope waits, and the status says so without a warning. Floors do not exist here,
  and the void segments are judged as before. **Limit:** if two honest admin devices write snapshots
  over the same missing segment, each before it has read the last segment of the other, the newest of
  each covers no replaced one of the other. The scope then waits until one snapshot covers both.
- **Not changed:** the oldest snapshot that lacks nothing is used without a comparison, also if a
  segment after it is missing (#505). The scope is incomplete then.

**Not built yet:**

- the comparison before an approval (#686);
- the completed state in the proof after a fork (section 8, #998): a snapshot of the lost branch
  that lacks a change stays refused.

**What the exception for a replaced S0 costs.** It hides no loss of anything S0 holds, as the
snapshot that is used is itself checked against S0, and not only the one that replaced it. It can
hide an **addition**: a manipulated admin device writes G with made-up values over
its own honest S0 and deletes a segment S0 covers. Then only the notice is left. Where a segment
lies *between* the two, deleting that one has the same effect today (`ReplaySegmentMissing`).
While all segments are there, the exception never applies.

### 4. Rebuild

A device that already has data must not lose any. A rebuild deletes the rows, clocks and
history of other devices first. So for a rebuild from an **open** base, **also the one the
scope rests on already**, one more rule holds on top of reaching every verified position:

- In the transaction of the rebuild, **no field clock may fall back** that comes from a stream
  the rebuild takes nothing away from. Waiting changes count as well. Otherwise it is rolled
  back, and the next base is tried. Without one, data, history and outbox stay, the rebuild
  stays pending and the scope incomplete, as today without a base.

The own base needs this too: section 6 may have added a change to the state that is not in the
file of the base, and whose segment is gone since. An open base other than the own one is also
not used if a snapshot contradicts it (section 3).

Among the open ones the order of candidates stays as it is. In particular the own base stays the
last resort where it covers a void segment (§15.1; ADR 0010, section 4). A base that is complete,
or completed without a gap, needs no check of the clocks: it holds every change up to its
frontiers that counts.

*(Built with the second part of #998:)*

- **Which base.** The choice is in §15.1 and §17.4 of the specification. A complete one comes
  first, with and without an entry. It only has to reach the verified positions, not those of the
  ones passed over, as it then holds what the device has. With an entry a contradiction met before
  it still ends the search (section 3), and the data stays.
- **More than the rule above:** the changes in the history count as well. The clock of a field shows
  only the newest change. If that one is taken away, an older one has to come back, and an open base
  may lack it. And of a removed device whose stream goes on behind its cutoff, or a stream with
  void segments, not everything is left out of the check, but only what has to go: the history says
  which segment a change came with. Otherwise the commonest rebuild, after the removal of a device
  that had written on, would check nothing of its stream. A change is told by table, primary key,
  column and HLC. By the HLC alone a removed device could give a change behind its cutoff the one of
  a harmless change before it, and so keep it on devices that find only open bases.
- **Not checked** is what the client cannot tell apart from that: a change that came with the base if
  that base goes beyond the cutoff, or if its HLC lies within a void segment, and all of the stream
  of a removed device if the files show that the client followed another branch of it, also the part
  before the fork. If the files for that are
  missing, the changes count, and the data stays. So a removed device that signed two branches and
  deletes one can hold the scope up where only open bases are left.
- **Settling the own stream** rebuilds too (ADR 0010, section 2), and makes the same check, but only for
  what came from other devices: it takes own changes back on purpose, and these would count as
  lost. Refusing every open base there instead would be simpler. But then one old file that never
  comes back would hold own changes back for good, although the snapshot holds all there is.
- **Another clock epoch** for the same change is not a loss: after a change of branch a segment may
  count under another one.
- **A refused base** is remembered in memory for an hour, unless something it waits for arrives.
  Measured on a development machine with a snapshot of 5000 members, a refused attempt took 2.4 s of a
  sync, and 0.2 s with the memory. Without it every sync of a pending scope would pay that for each
  open base.
- **Erasures.** The mark of a final erasure is a clock like any other. So an open base without one
  whose segment is gone is not used, as far as the client knows of it. **Limit:** an erasure that came
  with the base can be hidden by a later one of the same row. If that one lies behind the cutoff of a
  removed device, nothing shows the first any more once it goes, and the value can come back.
- **Tests** (`rebuildloss_test.go`): with the rule switched on for complete bases too, no rebuild in the
  other tests of the engine was refused but those that lose changes on purpose. That was a one-time
  check.
- **Still open:** an own change that is only in the state, as the own segment is gone after a restore,
  is lost if a complete base without it is used, or any without it when the own stream is settled. The scope is reported incomplete then. To refuse
  that, the device would first have to know that the segment cannot be read back: while a rebuild
  waits, it is not read back.

### 5. Approval

The check runs on the admin device after a sync for the newest snapshot, so that an
approval normally finds the verdict.

1. First the device brings its own state in order (section 6).
2. A **complete** snapshot is named as today.
3. A **lacking** one is not named, whoever wrote it. If no other can be named, the device writes
   and uploads its own first. If it cannot, the approval fails before anything is written. It
   never names `kind: "streams"` instead. This is an exception to "never skip the newest"
   (ADR 0005, section 2).
4. For an **open** one the device writes its own, later one and names that, if its own state
   is complete. If it cannot, and no snapshot contradicts the open one (section 3), it names
   the open one as today; the new device shows the notice itself. If one contradicts
   it, the approval fails before anything is written.

**A snapshot that is not named still counts for the floors.** Its author vouches for the
positions, and only the content is in doubt. So the device first makes the other checks: a
contradiction to a position it verified stops the approval. Then the positions in the header
go into the floors and are recorded, as for a snapshot it replaces (§8.4, "Reachable start"
and "Floors of earlier approvals"). If they cannot be reached from the start to be named, the
approval fails. Otherwise the new device would count as complete without changes the folder
held back.

A snapshot is judged only by its own content and by segments it names itself. So nobody can
make a complete one count as lacking, and a device that was removed has no valid snapshot any
more. The second case of the issue (finding 3) needs no rule of its own, as the author has no
part in the check.

**The same comparison as on the new device.** Before the device names a snapshot, also a complete
or an own one, it makes the comparison of section 3 with the oldest snapshots in the folder, as
the new device will: without remembered verdicts, as that one has none. If that would stop it,
the approval fails before anything is written. **Limit:** if somebody deletes a segment that X
lacks and a good snapshot holds, X becomes open and contradicts the good one. Unless X is replaced,
nobody can be admitted until the file is back or the author of X is removed.

### 6. Devices that already lack changes

A device that started from X before the update lacks the changes too, and so do its
snapshots. Each device therefore checks its own state per scope: once after the update, after
each start or rebuild from a base that is open, and **after every restore and every switch of
the database**. That the check ran says something about the data, not about a file. So this is
never carried over, and a backup that says so is not believed.

The state of a scope is **complete** if the check found every segment the device did not apply
itself, or if its base is remembered as complete, and no own segment is missing (§8.4).

- It follows every stream of another device from its own verified position down, reads the
  segments it did not apply itself and applies those that count, by the rules of reading own
  segments back (§8.4): one transaction, original clocks, purges included, positions
  unchanged. The file of its base is not needed. If it is there, the base itself is checked as
  well (section 1) and the verdict remembered: a later change may hide in the state what the
  base lacks, and a rebuild may take that later change away.
- If that changed anything, it owes a snapshot, as after reading back. The new one raises
  `snapshot_floor`, so that its own earlier ones do not count for it any more. In the same
  transaction the base is remembered as lacking, with the segments that changed something, if
  they lie below it.
- Until the check has run, the device writes no snapshot of the scope and names none.
  An approval runs the check first.
- If a file is missing or cannot be read, what lies above it is applied, the scope shows the
  notice, and the check has run. It is repeated when that file, key or ACL version is there.
  The device may go on writing snapshots and approving: a missing file alone is no suspicion
  (ADR 0010, section 4; ADR 0014, "Honest clubs"). Every other device finds the same gap.

Own streams are left to the existing read-back.

*(Made precise with the first part of #996:)*

- **Every start and rebuild counts as one from an open base**, as not every base was checked
  before it was loaded until #998. So each new device reads the segments below its base once.
- **History.** Only segments that changed something get entries, all their changes. So a
  segment without an entry below the position is one the device did not apply itself, and a
  purge the base held is not listed once more.
- **One transaction** as long as the changes fit into the memory bound of the check (32 MiB
  uncompressed). Otherwise several with whole segments. Each of them leaves a state every
  device may have, as the order of changes does not matter (finding 8). The snapshot is owed
  from the first one on, and the check has run only with the last.
- **That the check ran holds under every later version of the chain** it ran under. Unlike a
  verdict about a snapshot, it is used for no other state, and a later version adds nothing to
  what the device could judge: a removal only makes segments stop counting, which the rebuild
  handles. What could not be judged is a gap and is looked at again. A remembered
  "complete" of a snapshot is different *(settled with #997)*: after the removal of a device
  it holds only if the position the snapshot names leads on to the cutoff. Otherwise the
  snapshot is checked anew, and is open at best. The segments below the position are not
  needed for that, so "complete" still outlasts them. If a file between the position and the
  cutoff is missing, nobody can tell, and the snapshot is open until that one is back *(test
  added with #996)*.
- **Above a gap.** What was applied above a missing file stays, also if that file turns out to
  be invalid, which would have ended the stream (section 1). An honest snapshot never covers an
  invalid segment (§13.2), and the base names the later ones itself. If the device remembers
  an invalid segment in the part it cannot read, it applies nothing above it.
- **Void segments** the device finds below its base are recorded, as by every other check that
  reads them ([ADR 0010](0010-own-stream-after-lost-acl-branch.md), section 4). From then on the
  base and the snapshots that cover them need their proof. Without a good snapshot to replay
  from, such a device can write and name none, as it could not vouch for the effect.

*(Made precise with the second part of #996:)*

- **When the base is checked.** Each time the device looks for missing changes, before it
  applies any, unless a final verdict about the base is remembered. So that is not repeated on
  every sync. If only the file of the base cannot be read, the device does not look again for
  that alone. Whoever uses the base later checks it then.
- **Without the file of the base** the changes found still say something about it. The state
  holds all its base holds. So a segment that changes the state, and that the base covers, is
  one the base lacks. This is stored in the transaction that adds the changes, always with a
  gap: without the file nobody can tell what a later change hides. If the positions of the base
  are not known either, all segments the device did not apply itself count as covered, since its
  position above them came with the base.
  What was remembered about the base before stays in the list, also after the removal of a
  device. Whether its stream still counts is decided when the base is checked.
- **Complete state.** As defined above: no own segment is missing, and either the search left no
  gap or the base is remembered as complete, and that still holds after a removal. In both cases
  the device's own position in the stream of each removed device also has to lead on to the
  cutoff. It may have applied another branch of that stream without a gap. Each snapshot
  the device writes from such a state is remembered as complete in the transaction that writes
  it. A state with a gap over an open base never counts as complete.
- **A completed state is used only in the run that checked it** and under the same chain. The
  transaction that loads it first checks that this version is still accepted, and so does the
  one that adds missing changes. If a device was removed in between, nothing of it is stored.
- **Invalid segments** found by the search are remembered in the same transaction, like void
  ones (`sync_base_invalid`). Otherwise, with the file gone and an older backup restored, the
  device would apply what lies above.
- **An invalid segment found on a branch that was left.** Whether a segment is invalid can
  depend on the access list, for example by its epoch. So the record names the version it was
  found under (migration 72). It holds back what lies above a missing file only while that
  version is on the accepted chain. Otherwise changes would be left out for good if the file
  never comes back. A segment that is invalid on both branches is then missing like any other
  (see "Above a gap"). This risk is accepted: anybody who can delete files reaches the same by
  deleting it before it is read. For the base itself and proofs every record counts as before
  ([ADR 0010](0010-own-stream-after-lost-acl-branch.md), section 4). Records from before the
  migration count as found under the version accepted then. **Limit:** if the device had left
  the branch before the update, such a record still holds changes back until the file is there.

### 7. Compaction (#341)

- A base C, and the S0 its check starts from, have to be **complete**, as shown by the check or
  a remembered verdict. A lacking or open snapshot is never C and never S0 there, whatever the
  reason of the gap.
- A lacking snapshot does not count as a device's newest one. If C covers it, it may be
  deleted, before any segment.
- **While a lacking or open snapshot is there that C does not cover, the scope is not
  compacted.** A device that uses it needs the segments below. This normally ends once a
  complete snapshot that covers it is old enough to be C.
- After a compaction every later snapshot covers segments that are gone. A gap is
  **explained** by that if **another** valid, usable snapshot of at least 90 days covers it
  (§15.2), and no segment of the stream is left below it, since compaction deletes from the
  lowest `seq` up. A snapshot never explains its own gap. An explained gap causes **no
  notice**. In everything else the snapshot stays open: the comparisons and the check of the
  clocks in a rebuild are made, and it is neither C nor S0 of a compaction. Until #341 is built,
  no gap is explained.
- **Limit:** whoever deletes segments from the lowest one up, below an old snapshot, looks like a
  compaction. Then the notice is missing.
- **Left to #341:** how an admin device without a remembered verdict gets one once segments
  are gone, for example a new one. Without an answer only devices that know a complete snapshot
  could compact, and a single deleted segment could stop compaction for good.
- The issues below come in a release **before** compaction does. A device that was not updated
  by then may lose the chance to complete its state. #341 has to name that, together with
  #571 and #576.

### 8. After a fork of the access list

- Only segments that count on the selected chain are added. So the check can bring no
  unauthorised change in.
- A snapshot that is **not checkable** (ADR 0010, section 4) stays so if it may hold void
  effects or made-up values. Being complete helps nothing against those.
- A snapshot of the lost branch that may **lack** a change (§8.3, "Changes a base may lack")
  still needs the replay from a good S0. Its completed state is compared. So one that only
  lacks something passes where it was refused before.
- Own snapshots after a fork (ADR 0010, "Approving a device") are checked here as well before one
  is named.
- If a device left a branch, verdicts found under it do not count any more (section 1), and the
  check of section 6 is due again.

### 9. States that were never verified (ADR 0014)

- **The mark does not depend on this check.** Completing a base neither sets nor ends it. In
  the table of ADR 0014, section 5, a completed base counts as the file it came from.
- A marked device still **vouches for nothing**: it completes its state but writes no ordinary
  snapshot and approves nobody without a consent. A debt from section 6 is no obstacle to a
  handover, since the snapshot written for it comes from the completed state.
- An unverified snapshot is completed in the same way on the one device it counts for.
- **Proof from the anchor:** "exactly the state of that base" means its completed state.
  Otherwise a base that only lacks a change would count as shown to be wrong. The proof may end
  the mark only if the state **stored on the device** is complete. So section 6 comes first, and
  the proof after it; if section 6 left a gap, there is no proof.
- "Open" is no reason for a handover (ADR 0014, section 1): a missing file alone never was one.
- For finding 11 of ADR 0014 (T lacks a change, and the new device does not know the lost branch)
  the change is now added. Finding 12 (a made-up value) stays as it is: the mark is still needed.

## Ways out for clubs that are in this situation

| Situation | Way out |
|---|---|
| All segments are in the folder | Update the app. The next sync completes a device that lacks changes. A device that refused to start (finding 4) starts. No invitation, and the author of X is not needed. |
| The author of X was removed | X is not valid any more. Snapshots of devices that had started from X are completed like X. |
| A segment is missing, and the author of X is active | Its corrected snapshot replaces X as S0 (section 3). Without one, and if the snapshots differ, the app names the files: bring the missing one back, for example from the version history of the cloud folder. |
| The same, and the author of X does not sync any more | Bring the file back, or remove that device, as with any device that is gone. Then X does not count. |
| A segment is missing, and the snapshot that differs is by a device that itself started from X | It cannot replace its snapshot by a complete one, as it never had the change. Bring the file back, or remove that device and invite it again. |
| A segment is missing that no device applied and no snapshot holds | The change is lost to the club, as before. The app says that it cannot rule this out. |

## Old app versions in the same club

No versioning is needed, so nothing waits for #571.

| Old app is | What happens |
|---|---|
| a member | Syncs as before. If it started from X, it lacks the changes until it is updated. |
| the approving device | It may still name an incomplete snapshot. An updated new device completes it. |
| the new device | It gets a complete snapshot from an updated admin device. If X is the oldest in the folder, it still refuses that one (finding 4) until it is updated. It then starts. |
| an admin device writing snapshots | They may lack changes. Updated devices pass over them in approvals and complete them elsewhere. |

## Threats

| Attempt | Result |
|---|---|
| Delete a covered segment to hide that X is incomplete | "Open" instead of "lacking", with a notice. An admin device with a complete state names its own snapshot. A verdict found before stays. |
| The same after compaction exists, from the lowest segment up | No notice, if another snapshot of 90 days covers the gap (section 7). Comparisons and the check of the clocks still apply. A new device that has nothing to compare with starts without the change. Accepted limit. |
| Replace a segment file | It does not have the hash the chain names, so it counts as missing. |
| Delete files to stop approvals | A missing file **below** a snapshot alone stops none, unless snapshots contradict each other (section 5, "Limit"). Files after it are needed as before (§8.4, "Reachable start"). |
| A removed device wants to push out a good snapshot | It can sign nothing that counts. |
| A manipulated admin leaves changes out of its snapshot | They are added where the segments are there. Without them only the notice remains. |
| It puts made-up values in | As today: found only by a replay from another snapshot, with a security warning. |
| It hides an omission behind a made-up later clock, or another value under the same clock | The snapshot counts as complete, as a change applies only with a newer clock. It can use the name of another device for that, which no ordinary change allows. This is the known limit of snapshots (§15.1). A replay from another snapshot finds it. |
| It back-dates a snapshot without positions, with made-up values | It becomes S0, and honest snapshots differ from it. As today nobody starts, but the warning now names both (section 3). Removing that device ends it. |
| It writes many snapshots to cost time | Each is checked once, and it could do so before. Removing the device ends it. |

The refusal of a pinned snapshot that **only** lacks changes turns from a security warning
into a notice. A deliberate omission is thus reported less loudly. We accept that, as it
has no effect any more, and the same warning today hits honest devices.

## Cost

- **Join:** nothing extra where the comparison is made today and succeeds. Otherwise all covered
  segments are read once.
- **Start from an open snapshot:** every other valid snapshot of the scope that covers it or is
  covered by it is read, decrypted and built in memory once, one after another. Measured with #997
  on a development machine, with the folder in memory and 5000 members: 2.6 s without an old
  snapshot, 19 s with 20 and 34 s with 40, so about 0.8 s for each, and 39, 70 and 74 MiB more
  heap. So the time grows with the number of old snapshots and the memory does not. This is paid
  once, for the start. While a contradiction keeps the scope from starting, every sync pays it up to
  the first snapshot that differs, as it did for the comparison before. Compaction (#341) bounds the
  number.
- **Approval and admin devices:** new. The newest snapshot of another device is replayed once,
  usually from the last one known to be complete.
- **After the update:** each device reads the segments below its base once per scope for its
  state, and once more for the base itself. Measured with #996 in the same way, with the memory
  bound: for 3000 segments with 60,000 changes of 5000 members (about 11 MiB uncompressed) both
  took 6.3 s and up to 132 MiB more heap, half the time with a remembered verdict about the base.
  With about 68 MiB, so that segments are read a second time, 9.0 s and 150 MiB. The check of the
  base alone took 3.0 s and 121 MiB, and 4.3 s and 127 MiB. An ordinary sync that applies the same
  segments took 17 s. With nothing to look for it is less than 1 ms. If a file stays missing,
  each start of the app costs the full time once.
- Reading is linear in the covered segments; each is one file, one decryption and its changes.
  Memory is that of the comparison used today: two states of the scope. Measured with #995 on a
  development machine, with the folder in memory: 3000 segments with 60,000 changes of 5000 members
  took 2.9 s and up to 113 MiB more heap, against 7.9 s for the comparison of today. 50 segments
  after a complete snapshot took 1.6 s and 41 MiB, a remembered verdict less than 1 ms. Since then
  one check keeps at most 32 MiB of uncompressed changes in memory. What lies beyond is read
  a second time when it is applied, so a large scope costs time and is never "open" for that. The issues
  below have to keep the check off the path of an ordinary sync.
- A scope too large to be written as one snapshot (#533) gets no new one, so its old one
  stays the newest and keeps being checked. Snapshots in parts (#534) have to be checked as a
  whole. If the check cannot be made for the size, the verdict is "open", not an error.

## Alternatives considered

*Start* says whether the way also solves the case that X is the oldest in the folder.

| Alternative | Approval | Start | Why not |
|---|---|---|---|
| The author withdraws its snapshots with a signed file | partly | partly | An author that owes nothing does not know it has to (finding 3). One that is gone never does. It does not reach snapshots of devices that started from X. Old apps ignore the file. It is a new format, and a file that can be deleted. |
| A new field in the snapshot says "complete" | partly | no | Old snapshots lack it, and most of those are complete. All of them would be in doubt. |
| An approving device names only snapshots it wrote itself | yes, if its own state is complete | **no** | X stays in the folder and remains S0 (finding 4). The warning would then name the approving device. It writes a full snapshot for every approval, and fails where a device cannot write one. |
| Compare another device's snapshot with the own state | partly | no | A position says where the device is, not when a field was written. If it is ahead, it cannot tell a lack from a later change. And its own state may come from X. |
| Only the replay from S0, as today | partly | **no** | If S0 is X, good and bad change places. Without S0 there is no result. |
| **Without a format change:** an older snapshot is no basis if the same author wrote a newer valid one that covers it | no | partly | Solves finding 4 if the author wrote G. It does not help if the author never did, or if a device that started from X wrote the next oldest snapshot. **What is lost:** in a club with one admin device nearly every older snapshot would drop out, *first* included, and with it the only check of a pinned snapshot. A manipulated device could switch the check of its own older state off by writing one more file. "Newer" does not mean "better" either: X itself may be the newer one, over an honest snapshot from before the restore. **For the choice of a start** it is worse still, as the device would move away from the oldest state, which it can check best. We use the rule only where the check has no result, and the snapshot that is used still has to hold all the older one does (section 3). |
| Skip S0 whenever it differs, or trust the approving device | – | yes | A real contradiction would no longer warn. |
| Do not start at all from an open snapshot | yes | yes | One lost old file would keep every new device out for good, and after a compaction all of them. |
| Delete X from the folder | – | yes | Only compaction deletes snapshots. An old app or a device that is offline may need it. |
| Use the own history for missing files in a rebuild | – | partly | It holds only what the device read itself, and not under the same checks after a fork. The rule on field clocks protects the data without it. Possible later. |

## Consequences

- From any **honest** snapshot, complete or not, a new or rebuilt device ends with every change
  whose segment can be reached in the folder (section 1), whatever the author does since.
- Whether an honest snapshot is complete can be told without its author. The comparison between
  snapshots keeps its force and stops blaming the wrong device.
- Devices that lack changes today are mended by the update, without a new invitation.
- New code in sensitive places: start, rebuild, approval and the local record of verdicts with
  its migration. Each part gets the `security-reviewer`.
- **Limit:** if a covered segment is gone, a lack can only be suspected. If no snapshot
  contradicts, the device works on with a notice.
- **Limit:** an open base may bring a rebuild to a stop that would go through today. The data
  stays, but the scope receives nothing until a file or a better snapshot arrives.
- **Shown by tests with #995** (`completeness_honest_test.go`): the check finds nothing in honest
  snapshots, among them those with changes that wait for a row of another scope or their own row,
  equal member numbers, purges, segments of older schema versions, and segments of a device that
  was removed or left a branch. No case failed. Every upcaster so far only adds columns, tables or
  values. One that **derives** a value from an old change would break this, since the state of a
  device that applied that change before does not hold the value with its clock. Such a schema
  version has to solve that first.
- **Shown by tests with #996** (`fillbelow_test.go`, `basecomplete_test.go`): adding old changes
  leaves no false conflict notice, and an own newer change stays. A base counts as lacking also if
  a later change hides the one it lacks, and after the removal that takes the later one away the
  earlier one is there, as long as its file is. Without the file nothing is rebuilt (#998).
- **Shown by tests with #997** (`opencompare_test.go`, `completeness_honest_test.go`): honest
  snapshots do not contradict each other, with and without the segments between them. Among them are
  those with waiting changes, purges, edits of a row another device erased, older schema versions,
  and those around a restore, a removal and a fork of the access list.
- **Shown by tests with #998** (`unnamedstart_test.go` and `rebuildloss_test.go`, before the
  changes): findings 5 and 6. A device without an entry started from X without a
  comparison. If a segment was gone as well, a rebuild after a removal took a change away for good
  that the device had had before: without an entry also if a complete snapshot was there, and with an
  entry (`kind: "streams"`, or the named snapshot gone) if there was nothing to compare X with.
- **Still assumed, to be shown by tests:** findings 1 to 3.

### Changes to other documents

With #995: §8.4 (restore), §15.1 ("Snapshots that lack changes") and §20 of the specification and
`docs/data-model.md`, as far as the check and its record go. The rest of §8.4, §15.1, §15.2 and
§17.4 follows with the issues below.

### The issues that follow

In this order, all before the next release and before #341:

1. **#995:** the check of section 1 and its record, used by nothing yet. Tests: a complete, a
   lacking and an open snapshot; one by a device that started from X; the honest cases
   under "Assumed"; void, invalid and not yet readable segments; a replaced file; the record after
   a deleted file, a restart, a change of branch and a restore, also of a backup from a branch
   that lost; a segment that changed the state and is gone since; a read and a database error.
2. **#996:** section 6. Tests: a device that started from X is completed and writes one
   new snapshot; a missing file that comes later, and one that stays unreadable; an
   interruption; a marked scope; an own newer change is kept; an old backup that says it was
   checked is checked again, also after a switch of the database; a purge that is added is
   listed.
3. **#997:** sections 2 and 3 for scopes with a checkpoint entry. Tests: finding 4 is red first and
   then starts without a warning; X pinned by an old app; a real contradiction still warns and names
   both, also with an S0 without positions; an open S0, replaced by its author and not; an honest
   G0 from before the restore and a newer X by the **same author**, pinned, with a segment gone
   that G0 holds and X lacks: no start, also if a segment after G0 is missing as well; S0 with a
   change whose segment is gone, P by a device that started from X, and a newer G by the author of
   S0 that P does not cover: P does not start; honest snapshots pass the check against older
   ones; an open pinned one that a later one contradicts; a
   candidate behind a refused one.
4. **#998:** start without an entry and rebuild (section 4). Tests: findings 5 to 7 are red first;
   a rebuild after a removal loses nothing, with and without an entry; an open base that would
   lose a change stays pending, also the **own** one: the state was completed (section 6), the
   segment is deleted, then a removal; contradicting open ones start nothing, also G0 and X by
   the same author, and S0, P and G as in 3; the exception for void segments stays the last resort.
5. **#686:** the approval (section 5). Tests: finding 1 and 3 are red first; X by another device, by a
   removed one and by the approving one itself; a deleted segment does not block; a failed upload;
   a lacking snapshot makes the scope due once; the positions of a snapshot that is not named
   stay in the floors, and a missing file up to there stops the approval; several approvals with
   an old file gone write one snapshot; a snapshot the new device would refuse is not named, such as P with S0 and G as in 3, also if the
   approving device remembers a verdict. It also brings the check of the newest snapshot after a
   sync. It needs 1, 2 and the comparison of 3.
6. **#999:** the notices in the status, the texts (German, English, French) and the user guide.

#505 changes `findSnapshot` and #972 to #975 the choice of a base; they must not be worked on at the
same time as 3 and 4. #973 has to compare the completed state and to wait for section 6
(section 9). #341 has to meet section 7.

## Hard limits

- **User data belongs to the user.** Nothing new is written to the folder, and nothing in clear
  text. The comparison stays in memory. Notices name files, devices and scopes, never values.
  Nothing is discarded while the app is in doubt.
- **Security first.** The check can only add changes that are signed and count already.
  A contradiction still stops the start and warns.
- **No cost.** No service, account or dependency. No new network traffic: the files are read from
  the folder the club already uses.
