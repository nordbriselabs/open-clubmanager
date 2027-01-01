# ADR 0015: Snapshots that lack changes they claim to hold

- **Status:** Accepted; not implemented yet (#686, #995 to #999)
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
| 2 | The new device compares the pinned snapshot with a replay from the oldest usable snapshot. If *first* and all segments after it are there, X is refused and the scope stays incomplete with a security warning. So the issue is right only in part: the start is **silent** only if *first* or a segment is missing. | `replayAccepts`, `replayBase` |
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
| **open** | The state did not change, but a covered segment is missing, half synced or cannot be judged yet (its key or ACL version has not arrived). |

- **Shorter way to "complete":** a replay from an older *complete* snapshot that yields
  exactly this state. That is the comparison every join makes today. So where *first* and
  the segments are there, a join does not get slower, and a device that knows one
  complete snapshot only replays what came after it. *First* covers no segment and is
  always complete.
- **Lacking with a gap.** If a covered segment is missing as well, the state is completed
  only in part. Then the snapshot is used like an **open** one, but never named in an
  approval. What lies below a missing file is not used: no hash leads to it. If a snapshot
  is known to lack something that cannot be added any more, because the segment is gone
  since, it is used nowhere, and the scope waits for the file or another snapshot.
- **Void segments** are passed over, as everywhere. **Invalid** ones add nothing, and the
  rules for a snapshot over an invalid segment (§15.1) stay as they are.
- "The state changed" uses the comparison of ADR 0004, section 8, with its exception for
  times filled in locally.
- **Remembered.** The device stores the verdicts "complete" and "lacking" by the file hash
  of the snapshot, so they outlast a deleted segment, a restart and a restore (from both
  databases). They rest on what counts under the ACL, so they are dropped when the device
  leaves a branch. "Open" is tried again when files, keys or the ACL have changed. A file
  that cannot be read now, or an error of the database, is no verdict.
- **Own snapshots** are checked like any other. The record of own snapshots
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
- The file is loaded and the changes are added in **one transaction**. If a file cannot be
  read or the app stops, nothing of the scope is loaded, and the next sync starts over.
- A candidate that is refused does not end the search of `searchBase` any more, unless it
  contradicts another one (section 3). This mends finding 7.

**Notice, not warning.** A lacking snapshot comes from an honest device with an old app.
The sync status names the file, its author and the scope and says that the missing changes
were added. It is no security warning. For an open one it names the missing files and says
that the app cannot rule out that changes are missing. That notice stays until the verdict
is found, so **no device starts silently from a snapshot that may be incomplete.**
When the files arrive later, section 6 adds what was missing.

### 3. When two snapshots contradict each other

The comparison of ADR 0005, section 6, stays. It compares the completed states of both
sides. If G is pinned and X is the oldest, X completed equals G: no warning, and the scope
starts (finding 4). If the states still differ, one side holds something no segment
explains. Then, as today, the scope does not start, nothing is discarded, and there is a
**security warning**. It names **both** files and authors, as the comparison cannot tell
which one is wrong. Only if S0 covers no segment does it name the pinned one alone.

If S0 is **open**, its completed state may itself lack something:

- The replay equals the snapshot: accepted, with the notice for open ones.
- It differs, and the author of S0 has a newer valid snapshot that covers S0: this S0 is
  passed over, and the next candidate is taken. The author has replaced it itself.
- It differs otherwise: as for a contradiction. The notice also names the missing files.

The same rule serves a start without an entry if **all** candidates are open. Those their
own author has replaced are left out. The oldest of the rest is compared with every valid
snapshot that covers it. If one differs, the scope stays incomplete and the files are
named. Otherwise it starts from the oldest, with the notice.

A **pinned** snapshot that is open is compared with the later ones in the same way, as it may
have been named by an old app version. If one differs, the scope stays incomplete. No other
snapshot takes its place: that would be up to the word of its author. A new invitation by an
updated admin device helps, as it names a better one (section 5).

**What the exception for a replaced S0 costs.** A manipulated admin device could replace
its own honest older snapshot and delete a segment that one covers. Then the two are not
compared. That is no new gap: deleting a segment *between* the two has the same effect
today (`ReplaySegmentMissing`). While all segments are there, the exception never applies.

### 4. Rebuild

A device that already has data must not lose any. So for a rebuild from an **open** base
two more rules hold, on top of reaching every verified position:

- The base the scope rests on already comes first, if it may still be used. A rebuild from
  it loses nothing.
- Any other open base is used only if no snapshot contradicts it (section 3), and if, in
  the transaction of the rebuild, **no field clock falls back** that comes from a stream
  the rebuild takes nothing away from. Waiting changes count as well. Otherwise
  the transaction is rolled back: data, history and outbox stay, the rebuild stays pending
  and the scope incomplete, as today without a base.

A complete or completed base needs neither: it holds every change up to its frontiers that
counts.

### 5. Approval

The check runs on the admin device after a sync for the newest snapshot, so that an
approval normally finds the verdict.

1. First the device brings its own state in order (section 6).
2. A **complete** snapshot is named as today.
3. A **lacking** one is passed over, whoever wrote it, like an own one from before the
   corrected snapshot (§8.4). If no other can be named, the device writes and uploads its
   own first. If it cannot, the approval fails before anything is written. It never names
   `kind: "streams"` instead. This is an exception to "never skip the newest" (ADR 0005,
   section 2): the new device needs the segments behind it anyway, and compaction keeps
   them (section 7).
4. For an **open** one the device writes its own, later one and names that, if its own state
   is complete. If it cannot, and no snapshot contradicts the open one (section 3), it names
   the open one as today; the new device shows the notice itself. If one contradicts
   it, the approval fails before anything is written.

Nobody can block approvals with this, and nobody can push out a good snapshot. A snapshot is
judged only by its own content and by segments it names itself. Somebody who can only write to
the folder can delete a segment, which makes snapshots open, not lacking. A device that was
removed has no valid snapshot any more. The second case of the issue (finding 3) needs no rule
of its own, as the author has no part in the check.

### 6. Devices that already lack changes

A device that started from X before the update lacks the changes too, and so do its
snapshots. Each device therefore checks its own state per scope: once after the update, and
after each start or rebuild from a base that is open.

- It follows every stream of another device from its own verified position down, reads the
  segments it did not apply itself and applies those that count, by the rules of reading own
  segments back (§8.4): one transaction, original clocks, purges included, positions
  unchanged. The file of its base is not needed.
- If that changed anything, it owes a snapshot, as after reading back. The new one raises
  `snapshot_floor`, so that its own earlier ones do not count for it any more.
- Until the check has run once, the device writes no snapshot of the scope and names none.
  An approval runs the check first.
- If a file is missing, what lies above it is applied, the scope shows the notice, and the
  device looks again on each sync in which files, keys or the ACL have changed. It may go on
  writing snapshots and approving: a missing file alone is no suspicion
  (ADR 0010, section 4; ADR 0014, "Honest clubs"). Every other device finds the same gap.

Own streams are left to the existing read-back.

### 7. Compaction (#341)

- A base C, and the S0 its check starts from, have to be **complete**. A lacking or open
  snapshot is never C and never S0 there.
- A lacking snapshot does not count as a device's newest one. If C covers it, it may be
  deleted, before any segment.
- **While a lacking or open snapshot is there that C does not cover, the scope is not
  compacted.** A device that uses it needs the segments below. This ends by itself once a
  complete snapshot that covers it is old enough to be C.
- After a compaction every later snapshot covers segments that are gone. One that is open
  **only** for that reason is treated as complete everywhere in this ADR, without a notice:
  that is the trust of ADR 0004, section 10. The existing rule of §15.2 tells it from a lost
  file: a valid, usable snapshot of at least 90 days covers the segment. Until #341 is
  built, no missing file is explained that way. Afterwards a lost old file looks the same;
  that is a limit.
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
- If a device left a branch, its verdicts are gone and the check of section 6 is due again.

### 9. States that were never verified (ADR 0014)

- **The mark does not depend on this check.** Completing a base neither sets nor ends it. In
  the table of ADR 0014, section 5, a completed base counts as the file it came from.
- A marked device still **vouches for nothing**: it completes its state but writes no ordinary
  snapshot and approves nobody without a consent. A debt from section 6 is no obstacle to a
  handover, since the snapshot written for it comes from the completed state.
- An unverified snapshot is completed in the same way on the one device it counts for.
- **Proof from the anchor:** "exactly the state of that base" means its completed state, as the
  scope holds that one. Otherwise a base that only lacks a change would count as shown to be
  wrong, although the device has the change.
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
| Replace a segment file | It does not have the hash the chain names, so it counts as missing. |
| Delete files to stop approvals | A missing file **below** a snapshot alone stops no approval. Files after it are needed as before (§8.4, "Reachable start"). |
| A removed device wants to push out a good snapshot | It can sign nothing that counts. |
| A manipulated admin leaves changes out of its snapshot | They are added where the segments are there. Without them only the notice remains. |
| It puts made-up values in | As today: found only by a replay from another snapshot, with a security warning. |
| It hides an omission behind a made-up later clock | The snapshot then counts as complete. It could write the same value and clock in an ordinary change. |
| It writes many snapshots to cost time | Each is checked once, and it could do so before. Removing the device ends it. |

The refusal of a pinned snapshot that **only** lacks changes turns from a security warning
into a notice. A deliberate omission is thus reported less loudly. We accept that, as it
has no effect any more, and the same warning today hits honest devices.

## Cost

- **Join:** nothing extra where the comparison is made today and succeeds. Otherwise all covered
  segments are read once.
- **Approval and admin devices:** new. The newest snapshot of another device is replayed once,
  usually from the last one known to be complete.
- **After the update:** each device reads the segments below its base once per scope.
- Reading is linear in the covered segments; each is one file, one decryption and its changes.
  Memory is that of the comparison used today: two states of the scope. **Not measured.** The
  issues below have to measure a large scope and keep the check off the path of an ordinary sync.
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
| **Without a format change:** an older snapshot is no basis if the same author wrote a newer valid one that covers it | no | partly | Solves finding 4 if the author wrote G. It does not help if the author never did, or if a device that started from X wrote the next oldest snapshot. **What is lost:** in a club with one admin device nearly every older snapshot would drop out, *first* included, and with it the only check of a pinned snapshot. A manipulated device could switch the check of its own older state off by writing one more file. **For the choice of a start** it is worse: "newer" does not mean "complete", and the device would move away from the oldest state, which it can check best. We use the rule only where the check has no result (section 3). |
| Skip S0 whenever it differs, or trust the approving device | – | yes | A real contradiction would no longer warn. |
| Do not start at all from an open snapshot | yes | yes | One lost old file would keep every new device out for good, and after a compaction all of them. |
| Delete X from the folder | – | yes | Only compaction deletes snapshots. An old app or a device that is offline may need it. |
| Use the own history for missing files in a rebuild | – | partly | It holds only what the device read itself, and not under the same checks after a fork. The rule on field clocks protects the data without it. Possible later. |

## Consequences

- A new or rebuilt device ends with every change whose segment is in the folder, whichever
  snapshot it starts from and whatever its author does.
- A complete state can be told from an incomplete one without trusting anybody. The
  comparison between snapshots keeps its force and stops blaming the wrong device.
- Devices that lack changes today are mended by the update, without a new invitation.
- New code in sensitive places: start, rebuild, approval and the local record of verdicts with
  its migration. Each part gets the `security-reviewer`.
- **Limit:** if a covered segment is gone, a lack can only be suspected. If no snapshot
  contradicts, the device works on with a notice.
- **Limit:** an open base may bring a rebuild to a stop that would go through today. The data
  stays, but the scope receives nothing until a file or a better snapshot arrives.
- **Assumed, to be shown by tests:** that the check finds nothing in honest snapshots, among
  them those with changes that wait for a row of another scope, equal member numbers, purges, values
  from older schema versions and segments of a device that left a branch; that adding old
  changes leaves no false conflict notice; and findings 1 to 7.

### Changes to other documents

None yet, as nothing of it is built. §8.4, §15.1, §15.2, §17.4 and §20 of the specification and
`docs/data-model.md` follow with the issues below.

### The issues that follow

In this order, all before the next release and before #341:

1. **#995:** the check of section 1 and its record, used by nothing yet. Tests: a complete, a
   lacking and an open snapshot; one by a device that started from X; the honest cases
   under "Assumed"; void, invalid and not yet readable segments; a replaced file; the record after
   a deleted file, a restart, a restore and a change of branch; a read and a database error.
2. **#996:** section 6. Tests: a device that started from X is completed and writes one
   new snapshot; a missing file that comes later; an interruption; a marked scope; an
   own newer change is kept.
3. **#997:** sections 2 and 3 for scopes with a checkpoint entry. Tests: finding 4 is red first and
   then starts without a warning; X pinned by an old app; a real contradiction still warns and names
   both; an open S0, replaced by its author and not; an open pinned one that a later one
   contradicts; a candidate behind a refused one.
4. **#998:** start without an entry and rebuild (section 4). Tests: findings 5 to 7 are red first;
   a rebuild after a removal loses nothing, with and without an entry; an open base that would
   lose a change stays pending; contradicting open ones start nothing.
5. **#686:** the approval (section 5). Tests: finding 1 and 3 are red first; X by another device, by a
   removed one and by the approving one itself; a deleted segment does not block; a failed upload;
   a lacking snapshot makes the scope due once. It needs 1 and 2.
6. **#999:** the notices in the status, the texts (German, English, French) and the user guide.

#505 changes `findSnapshot` and #972 to #975 the choice of a base; they must not be worked on at the
same time as 3 and 4. #973 has to compare the completed state (section 9).

## Hard limits

- **User data belongs to the user.** Nothing new is written to the folder, and nothing in clear
  text. The comparison stays in memory. Notices name files, devices and scopes, never values.
  Nothing is discarded while the app is in doubt.
- **Security first.** The check can only add changes that are signed and count already.
  A contradiction still stops the start and warns.
- **No cost.** No service, account or dependency. No new network traffic: the files are read from
  the folder the club already uses.
