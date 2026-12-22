# ADR 0010: A device's own stream after a lost ACL branch

- **Status:** Accepted; not implemented yet (#514)
- **Date:** 2026-12-22
- **Issue:** #514
- **Refines:** §8.3, §11.3, §13.2, §15.1 and §17.4 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0009](0009-acl-fork-decision-and-skipped-epochs.md)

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
   fails. That is handled like 1.
4. A purge by a device that is no admin in the selected version quarantines the
   stream at once.
5. `flush` runs before the check of #513. `writableVersion` looks for the exact
   clock epoch of an outbox entry; if the selected chain has none, the entry
   stays in the outbox.
6. Order within a segment is checked, order between segments is not. An op
   with an older HLC may therefore follow in a later segment.
7. A snapshot from a fork on is invalid if it covers a segment that does not
   count (`branchSnapshot`). If one of the device's own segments is missing,
   `own_checked` stays 0 and the device writes no snapshot.
8. Headers are decoded strictly: an unknown field makes the file malformed.

No function of the app raises a clock epoch; that takes another or a manipulated
app. None of the cases above was reproduced with a test for this ADR.

## Decision

The stream goes on in the same place, with the next sequence number. Three
rules make that work: readers treat a segment without authority as **void**,
the author **sends its changes again**, and the recovery kit raises the chain
where numbers are missing. **No file format changes.**

### 1. Readers: void segments

A segment is **void** if it passes rules 1–4 and 6 of §13.2, names a version not
above the head, and fails for one of these reasons only:

- the author has no `rw` on the scope in the named version of the selected chain;
- its epoch is not the epoch of that version;
- the key the ACL commits to for that epoch does not open it (AEAD tag);
- it holds an otherwise valid purge, and the author has no `rw` on `admin` in
  that version.

A void segment takes its place in the stream and nothing else. Position and hash
move past it. None of its ops, clocks or purges is applied, listed or observed,
and it is never applied in part. The next segment must name its hash in `prev`
and is checked on its own by all rules.

- **All other failures stay as they are.** A bad signature, a wrong `prev`, a
  malformed op or a cutoff violation still quarantines the stream. A missing
  file, key, ACL version or app update still waits.
- **The verdict does not depend on what a device knows about the fork**, nor on
  the order of arrival. It follows from the bytes, the selected chain and the
  committed key, so all updated devices agree.
- **It is recorded, never silent.** Each device stores the void segments (device,
  scope, `seq`, hash, reason). The sync status lists them. If the device knows
  no lost branch, admin devices show a security warning, because the author then
  wrote without a right.
- **It is checked again when the branch changes.** If a device leaves a branch,
  a void segment may count now, or an applied one may be void. Both rebuild the
  scope (§8.3).
- **Existing quarantines** are checked once more after the update and after each
  change of branch.
- **Floors and cutoffs** may name a void segment: it is verified, it only has no
  effect.

### 2. Author: settling the own stream

An author settles each scope it may read after it left a branch. Until that is
done it writes **no** new segment and no snapshot of the scope. The step comes
before `flush`, and after or together with the rebuild of #513.

**Detection.** Every own stream is checked once after the update (`own_checked`
is 0 then), again after each change of branch, and after a restore. This does
not rely on the stream being blocked, nor on a recorded branch, so it also finds
changes of branch from before the update. The source is the device's own
segments, from the upload queue or the folder.

| Own segment under the selected chain | What happens |
|---|---|
| counts | Stays sent. Its history entries get the clock epoch of the selected version, as on all other devices. |
| void | Its ops go back to the outbox with their original HLC, unless an op with the same HLC is in an own segment that counts or already in the outbox. Their old history entries are removed. |
| names a version above the head | The scope waits (section 3). |
| missing or unreadable | Section 5. |

**Clock epoch of ops to send.** For every op going back, and every entry already
in the outbox, let `c` be its stored clock epoch. It gets the clock epoch of the
newest version of the selected chain in which the device has `rw`, whose clock
epoch is not above `c` and whose key epoch is the current one; without such a
version, that of the head. So no entry can get stuck, an old change gains no
rank it did not have where that can be avoided, and nothing is encrypted with
an old key that a device revoked since may hold.

If any clock epoch changes, the scope is rebuilt in the same transaction. The
device then holds exactly the tuples `(clock_epoch, hlc, device_id)` everyone
else computes.

**Why the original HLC.** Later changes by others still win, and sending an op
twice has no effect (§13.3). A new HLC would let old changes beat newer ones.

**Purges.** Values erased by a purge that counts under the selected chain are
scrubbed before anything is sent again. Values erased only by a purge of the
lost branch are read back from the device's own segments (#513). An own purge is
sent again only if the device is still an admin. Otherwise it is not applied in
the rebuild and never sent later by itself, since erasing needs a confirmed
action (ADR 0004). The status says that it has to be repeated.

**Files waiting for upload** are uploaded unchanged. The device cannot rule out
that an earlier attempt already arrived, so their numbers count as used.

### 3. Versions above the head

If the lost branch was longer, a segment may name version 9 while the selected
chain ends at 8. It must not be void now: once version 9 exists it might count,
and devices would disagree depending on when they looked.

- After choosing a branch, the recovery kit therefore signs further versions
  without changes until the head is at least as high as the highest valid
  version known from a losing branch, or named by an own segment. ADR 0009
  already does this against competing root-signed versions. One use adds at most
  64; if that is not enough, the status asks for the kit again.
- For forks decided earlier, every ordinary ACL change moves the head on, and
  the kit can be used once more. The status names the scope and the missing
  version until then.
- Devices never publish such versions by themselves. Two admin devices doing so
  at once would cause the next fork.

A segment that counts then is not unauthorised: its author is active and has `rw`
in that version of the chain the root key selected.

### 4. Snapshots

Without a further rule every later snapshot would be invalid, because it covers
the void segments. A snapshot from the lost branch, which *contains* their
effects, looks the same in its header.

- A snapshot that covers a void segment is used only if the replay of the
  retained segments (`compareReplay`, void segments skipped) yields exactly its
  state. If the replay differs, it is invalid. If no replay is possible, it
  counts as not checkable, with the existing rules of §8.3.
- A device also accepts a snapshot it wrote itself after settling all its
  streams. It records path and hash of these files and forgets them when it
  leaves a branch and on a restore. All other checks of §15.1 still apply.

### 5. Own segment missing in the folder

The device cannot tell whether a missing segment counted, and it cannot write it
again: the exact bytes are gone. It does not need to know:

- It takes the ops of that segment from `sync_history` and sends them again with
  their original HLC and the clock epoch of the **head**, the highest the
  missing segment can have. If the segment counted, the copies have no effect or
  outrank the same values everywhere; if it was void, they are what counts.
- The scope is then settled. The device may write a snapshot, use it (section
  4) and approve devices. **This is the way out for a single admin device**, and
  it needs no action by the person.
- Earlier own segments cannot be reached along the hash chain. They are read by
  number and checked by the device's own signature and header.
- Nothing from the lost branch becomes valid: the new snapshot rests on the
  device's settled state, not on the file or snapshot that cannot be checked.
  The device remembers the missing number. If the file comes back, it gets its
  usual verdict and the scope is settled again.

This happens only on a device that recorded leaving a branch. Elsewhere a
missing own file changes nothing.

The way is closed if the history lacks the ops too (for example after a restore,
#523), if a purge of the lost branch erased values in them, or without write
permission. The scope then stays unsettled and nothing is discarded. The error
code `SEGMENT_FILE_MISSING`, separate from `SNAPSHOT_SEGMENT_MISMATCH`, names
scope, device and file path, never contents. The person can fetch the file from
the bin or version history of the folder, use another admin device, or take the
fallback of section 6.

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
  identity (§17.4). Joining needs an empty database, so before clearing it the
  app must name the number of unsent changes and offer a backup. They are
  entered again by hand; nothing is transferred automatically, since the club
  has not given the old identity a right to write.

### 7. Crash safety

- Settling a scope is **one transaction**: history, outbox, the rebuild if one is
  needed, and the marks `own_checked` and `recheck`. It reads the outbox inside
  the transaction, so a change made meanwhile is not missed.
- Writing segments stays one transaction as today: outbox, `seq`, position,
  history and upload queue. Uploads repeat the same bytes.
- After an interruption before a commit the step starts again from the same
  files. After it, the comparison by HLC finds nothing left to move back.
- If something cannot be read, nothing changes and the scope waits.

## Why no unauthorised segment becomes valid

| Attempt | Result |
|---|---|
| A revoked device writes on, or names an old version | Rule 6 is checked before a segment can be void. Everything beyond the cutoff stays rejected; the hash at the cutoff must match. |
| A device without `rw` writes segments and gets `rw` later | The old segments stay void for good, because they name a version without the right. Only new ones count. |
| A device pretends that its segments stem from a lost branch | There is no such claim. A segment counts only by its own signature, version, epoch and key. |
| A device sends rejected content again | It needs `rw` in the selected chain, and can write any value with any HLC there anyway. It gains nothing. |
| A device without admin rights purges | Void, nothing is erased. Sending it again needs admin rights. |
| Someone with folder access writes, swaps or deletes files | Without the device's key no segment is void, only invalid. A deleted file makes devices wait. |
| An admin signs a snapshot with effects of void segments | The replay differs, or the snapshot is not checkable. |
| Someone signs many void segments | Costs one check each, like valid ones by any writer. The status names the device, so it can be revoked. |

What changes for the worse: one unauthorised segment no longer stops a device's
stream. The warning stays, the block does not.

## Older app versions

No header, path or op changes, so nothing an older app reads becomes malformed,
and the protocol version and the schema version stay. Raising the schema version
would stop older apps at *every* new segment.

- **Older app as reader:** it stops at the first void segment, exactly as today.
  It applies nothing wrong but lacks everything after it, including the changes
  sent again. After the update it continues by itself.
- **Older app as admin device:** it writes no snapshots of the scope while it is
  stopped, as today. If it revokes the author, it sets the cutoff at its own
  position, and everything after it is dropped, also on updated devices. Clubs
  that had a fork should therefore update admin devices first; the version notes
  must say so.
- **Older app as author:** updated devices read its new segments again. Its
  changes from void segments follow once it is updated.
- **Extra ACL versions** (section 3) are ordinary root-signed versions.

The rule changes which segments a reader passes. The specification therefore
states it as a dated change of protocol version 1 when it is implemented.

## Consequences

- An affected device sends again without a new admission, and keeps its changes.
- Clubs without void segments see no difference except one check of the own
  streams after the update.
- **Accepted:** queued files of the lost branch are still uploaded. They may be
  encrypted with a key that a device revoked in the selected branch holds, as
  with segments of any device that was offline (§9).
- **Accepted:** if clock epochs were raised together with a key change, an old
  change may get the head's clock epoch and beat a newer value. Confidentiality
  goes first; both values stay in the history.
- #522 shrinks: void segments no longer block snapshots. Waiting for versions
  above the head and other blocked streams remain.
- #523 has to use the verdicts of section 1 when it reads own segments back.
- Compaction (#341) removes files a replay needs. It must keep section 4 usable
  after a fork, for example by not compacting a range with void segments before
  that is solved.

**Assumed, to be shown by tests:** that the replay of an honest snapshot after a
settled stream always matches (`compareReplay` exists, but was not run with void
segments), and that reading the own streams once is fast enough in real folders.

## Alternatives considered

| Alternative | Why not |
|---|---|
| Fallback only: message, revoke, admit the device again | Safe, and kept for section 6. As the only way it needs an admin and re-entry by hand for every affected device, and does not help a club with one admin device. |
| Overwrite or delete the rejected segments | Breaks "written once"; devices that accepted them would see a fork of the stream. |
| Start a second stream under a new path or branch name | A new format. Older apps would ignore it silently, and cutoffs, floors and snapshots know one stream per device and scope. |
| A continuation segment that declares earlier ones withdrawn | A new header field, malformed for older apps. It also lets an author take back segments others already applied, and the result depends on when it arrives. |
| Name the ACL hash in segment and snapshot headers | Cleaner for new files, but it does not help with existing ones and older apps reject the field. |
| List withdrawn segments in the ACL | Older apps reject the whole ACL version, and every case needs an admin. |
| Void only if the device knows a lost branch | Devices that never saw the losing files would decide differently. |
| Treat segments naming a version above the head as void at once | The verdict would change once that version exists. |
| Send everything again with a new HLC | Old changes would beat newer ones by others. |
| Always use the head's clock epoch | Changes from before a raise, for example from a wrong clock, would win again. Used only where the original is unknown. |

## Hard limits

- **User data belongs to the user.** Only encrypted segments go to the folder
  the club already uses. Local changes are never discarded automatically.
- **Security first.** Every doubt stops the scope. No right is derived from the
  lost branch.
- **No cost.** No service, account or dependency.
