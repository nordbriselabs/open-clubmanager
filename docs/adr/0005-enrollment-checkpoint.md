# ADR 0005: Enrollment checkpoint

- **Status:** Accepted
- **Date:** 2026-12-19
- **Issue:** #378 (milestone "Zusammenarbeit abschließen und Prüfung
  vorbereiten", #334)
- **Refines:** §8.4, §13.1, §15.1 and §17.2 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0001](0001-collaboration-and-sync-architecture.md),
  [ADR 0002](0002-documents-and-attachments.md),
  [ADR 0004](0004-erasure-snapshots-and-compaction.md)
- **Exception to sections 2 and 6:** a snapshot that lacks changes of the segments it
  covers is used and compared together with them, and a contradiction names both snapshots
  ([ADR 0015](0015-incomplete-snapshots.md), sections 2 and 3)
- **Exception to sections 2, 6 and 7, addition to section 8:** a state that cannot
  be checked, handed over knowingly
  ([ADR 0014](0014-knowingly-handing-over-an-unverified-state.md)). The table in its
  section 5 says which scopes of any checkpoint are marked as not verified, also
  after a start from a replacement or with `kind: "streams"`, and after a rebuild

## Context

A device that joins a club has no earlier state to compare the folder with.
§8.4 therefore requires that the approving admin hands it an
**authenticated out-of-band checkpoint**: `club_id`, `root_sign_pub`, the
latest ACL version and its full hash, and per readable scope either the hash
of the newest valid snapshot with its frontiers or per-stream frontiers. The
new device pins it and MUST NOT infer the current state from the files the
transport returns. §17.2 steps 5 and 6 send the checkpoint "over the same
authenticated out-of-band channel used for the safety-code comparison".

None of this exists yet:

- The joining device pins `club.json` from the folder on first use
  (`club.Join`, "trust on first use": the invite code does not name the
  club). Anyone who can write to the folder before the join can show the new
  device a fabricated club.
- It then starts every scope from the **oldest** valid snapshot and replays
  every retained segment (`findSnapshot` in
  `server/internal/sync/engine/snapshot.go`). That is the closest safe choice
  while no checkpoint exists, but it stops working once compaction
  ([ADR 0004](0004-erasure-snapshots-and-compaction.md), section 8) deletes
  old snapshots and segments, and it gives no protection against a folder
  that withholds newer ACL versions, snapshots or segments.
- The only out-of-band step today runs from the new device to the admin: the
  new member reads out the six-digit safety code, the admin types it in. A
  checkpoint holds dozens of hashes; nobody can read that out over the phone.

This ADR settles what the checkpoint contains, how it is encoded and signed,
how it reaches the new device authenticated, what the new device does when
the folder does not match it, and how it interacts with the snapshots and
purges of ADR 0004 and the blobs of ADR 0002. MUST, MUST NOT and MAY are used
as in the sync protocol; § numbers refer to it.

## Decision

### 1. Overview

The admin device writes the checkpoint as a file into the folder, **encrypted
to the new device's age key and signed by the admin device**. The admin
screen shows a short **confirmation code** (German UI: "Bestätigungscode")
derived from the encrypted content. The new device first fixes the one
checkpoint file it received and shows "Datei empfangen" with a four-digit
**receipt** (German UI: "Empfangsnummer") of the file it fixed. The new
member reads the receipt out and the admin types it; the admin device shows
the code only when the receipt matches the file it wrote. Then the admin
reads the code out, over the same channel and in the same conversation in
which the safety code of §17.2 was compared, and the new member types it
into the new device. The new device accepts the checkpoint only if the code
matches the file it fixed before the code was spoken (section 4).

The codes alternate in direction:

| Code | Shown on | Typed on | Purpose |
|---|---|---|---|
| Safety code (§17.2, 6 digits) | new device | admin device | authenticates the new device's public keys to the admin |
| Receipt (this ADR, 4 digits) | new device | admin device | proves to the admin device that a file was fixed, and which one, before it releases the code; authenticates nothing |
| Confirmation code (this ADR, 8 digits) | admin device | new device | authenticates the checkpoint to the new device |

### 2. Content

The checkpoint is a JSON object, decoded strictly like all signed JSON (§3:
invalid UTF-8, duplicate keys, unknown keys, missing fields, wrong types and
trailing data reject it):

```json
{
  "type": "ocm.checkpoint",
  "v": 1,
  "club_id": "0190f5c2-...",
  "root_sign_pub": "<b64>",
  "device_id": "<device_id of the new device>",
  "request_hash": "sha256:<b64 of the exact join request bytes the admin pinned>",
  "author": "<device_id of the approving admin device>",
  "created_hlc": "<hlc>",
  "nonce": "<b64, 32 random bytes>",
  "acl": { "version": 9, "hash": "sha256:<b64 of the exact ACL file bytes>" },
  "scopes": {
    "members.core": {
      "kind": "snapshot",
      "snapshot": {
        "path": "snapshots/members.core/2/<hlc>-<device_id>.snap",
        "hash": "sha256:<b64 of the complete snapshot file>"
      },
      "frontiers": {
        "<device_id>": { "seq": 42, "hash": "sha256:<b64 of the complete .seg file>" },
        "<device_id>": { "seq": 0, "hash": null }
      }
    },
    "finance": { "kind": "streams", "snapshot": null, "frontiers": { "...": {} } }
  }
}
```

- **`acl`** is the ACL version that admits the new device (written by this
  approval), with the full SHA-256 of its exact bytes. Hashes are full length
  and written as `sha256:<b64>` (§3, §11.1).
- **`request_hash`** binds the checkpoint to the request whose keys the admin
  compared with the safety code (§17.2 step 4 pins these bytes).
- **`nonce`** comes from the OS CSPRNG for every checkpoint. It makes the
  confirmation code unpredictable (section 4).
- **`scopes`** has exactly one entry for every scope the new device can read
  under its role in `acl.version`, and no other. A scope the device cannot
  read is not named: its hashes would tell the device nothing it can check.
- **`kind: "snapshot"`**: `snapshot` names the snapshot the new device starts
  the scope from (path, which MUST parse as a snapshot of that scope under §6,
  and complete-file hash). The snapshot's own stream frontiers are in its
  header, which the file hash covers.
- **`kind: "streams"`**: `snapshot` is `null`. Used only when the folder holds
  no valid snapshot of the scope (for example right after the only snapshot
  author was revoked and before a replacement exists, ADR 0004 section 7).
- **`frontiers`** names one **floor** `{seq, hash}` per stream of the scope.
  Sequence `0` has a `null` hash. The admin builds it per stream as follows:
  - **Own position:** the admin's own verified position at approval time,
    the last applied `seq` and the complete-file hash at that `seq` from its
    `sync_streams` (§20), or for its own stream the last segment it
    uploaded.
  - **`kind: "streams"`:** the floor is the own position.
  - **`kind: "snapshot"`:** the floor is the **higher** of the own position
    and the pinned snapshot's header frontier for that stream, with the hash
    of whichever is higher (the header's hash when the header is higher).
    The pinned snapshot may come from any admin device, and this admin may
    be behind it: delayed cloud sync, a stream that is `waiting` or
    `quarantined`, or a stream waiting for a base after compaction (ADR 0004
    section 9). The admin has verified the snapshot by every check of §15.1
    before pinning it (see "Which snapshot is pinned"), so its header is
    verified state too. Every stream of the header therefore appears in
    `frontiers`, and the header frontier never exceeds the floor.
  - **Same `seq`, different hash:** the admin's verified state contradicts
    the snapshot if its own position names the header's `seq` with another
    hash, or if its own position is beyond the header's `seq` and the
    segment at `seq + 1`, verified by its signature (a local copy or read
    again from the folder), names in `prev` another hash than the header.
    Then **approval fails** before the ACL version is written, with a
    security warning that names the scope and the snapshot author. If that
    segment is not available (withheld or still syncing; compaction has
    normally not removed it: it deletes a stream's segments only up to
    `L[d]`, the minimum of that stream's frontier over all kept snapshots,
    ADR 0004 section 8, and the pinned snapshot is normally kept, so `L[d]`
    is at most its header `seq`; for the edge case in which compaction
    deletes the pinned snapshot see "Which snapshot is pinned" below and
    ADR 0004 section 7, and the row "Pinned snapshot missing" of section 7),
    the header is
    trusted as §15.1 says and approval goes on. The floor is then the
    admin's higher own position, and the new device detects the fork
    itself: the segment at `seq + 1` it applies after the snapshot names in
    `prev` another hash than the header, so the stream is quarantined with a
    security warning (section 7). An unverified file in the folder never
    triggers this warning: a folder writer must not be able to blame a
    snapshot author.
  - **Revoked device:** the floor never exceeds its cutoff; a valid snapshot
    never does either (§15.1).

Frontiers are a **floor**, not a starting point (section 6): §8.4 asks for
the snapshot's frontiers or, without a snapshot, for stream frontiers. This
ADR sends, per stream, whichever of the admin's position and the snapshot's
frontier is further, so the new device knows how far it must get before it
reports the scope as complete. That protects the new device against a folder
that withholds what the admin already had, in both cases, and never makes it
reject the pinned snapshot because the admin was behind it. Waiting with the
approval until the admin has caught up with the snapshot was rejected: the
admin may be behind for days (a quarantined stream), and the snapshot header
is already verified state.

**Which snapshot is pinned.** The newest valid snapshot of the scope in the
folder: all checks of §15.1 including the author rule of ADR 0004 section 6.
Newest, as §8.4 says, and not the oldest that the engine uses today, because
compaction keeps it during the join: it is either the compaction base C or
newer than C, and both are kept (ADR 0004 section 8). Compaction deletes it
only once a newer snapshot has become the base C and covers it, and C must be
at least 90 days old, far longer than the join may take (section 7). That
can happen during the join only if cloud sync hid a newer snapshot from the
admin at approval and that snapshot was already nearly 90 days old; then the
device falls back to C as section 7 says, or stays incomplete and asks for a
new invitation. A snapshot older than the newest could be deleted by a
compaction during the days between approval and the first sync.

The admin never skips the newest valid snapshot for an older one. If its own
app cannot use the newest one as a base, in particular while the application
of purges is still gated (§15.3, implementation status) and that snapshot
carries purge marks or pending purges, **approval fails** before the ACL
version is written and names the scope ("the newest snapshot contains
erasures this app version cannot apply yet; update the app"). Pinning an
older snapshot instead was rejected: it is neither C nor newer than C, so a
compaction may delete it, and the only fallback (section 7) would be the
skipped snapshot, which the new device, gated the same way, cannot use
either. The joining device would wait without end. One exception applies while
newer snapshots are not checkable because of void segments or an ACL fork:
[ADR 0010](0010-own-stream-after-lost-acl-branch.md), section 4, "Approving a
device".

*Addendum (#943):* the newest valid snapshot is pinned only if the new device can
reach every floor from it. If a segment file in between is missing, also the one at
`seq + 1` named under "Same `seq`, different hash" above, the admin device writes a
newer snapshot itself and pins that, or the approval fails. It also writes one before
it names `kind: "streams"`. The floors are not lowered. The rules are in
[§8.4](../sync-protocol.md#84-rollback-protection), "Reachable start".

*Addendum (#967):* nor does a later approval by the same device lower them. It records
the floors it names, and every further approval starts from these, as far as the access
list still lets them count ([§8.4](../sync-protocol.md#84-rollback-protection), "Floors
of earlier approvals").

**Admin preconditions.** The admin device writes a checkpoint only if it has
the starting state of every scope it names (`sync_scopes`), the keys the new
device needs (approval already fails without them, `ErrMissingKey`), an
unambiguous ACL chain and no restore block (§8.4). Otherwise approval fails
before the ACL version is written and names the scope or the reason. A stream
that is `waiting` or `quarantined` on the admin does not block: its own
position is its last verified one, and its floor is built as above.

### 3. Encoding and signature

**File:** `checkpoints/<device_id>/<checkpoint_id>.ckp`, added to §6, where
`<device_id>` is the new device and `<checkpoint_id>` is 32 lowercase hex
characters (16 bytes from the OS CSPRNG). A random name means nobody can
occupy the admin's path in advance. The file is created once and never
modified, like every file of §6.

**Plaintext** (framed like a segment, §11.1):

```
magic    4 bytes   "OCK1"
body_len 4 bytes   big-endian uint32, at most 262,144
body     body_len bytes, the checkpoint JSON of section 2
sig      64 bytes  Ed25519 of the admin device over (magic || body_len || body)
```

The plaintext has exactly `8 + body_len + 64` bytes. **The file** is the
plaintext encrypted with age to exactly one X25519 recipient: the
`age_recipient` of the pinned join request (§17.2 step 4). Not to `root` and
not to other devices; nobody else needs it.

- **Why encrypted:** the confirmation code is derived from the plaintext
  (section 4). Only the new device can read it, so nobody with folder access
  can compute the code or search for a forged checkpoint with the same code.
  Once the code is spoken it is no longer secret; from then on the fixed
  order of section 4 protects the join.
- **Why signed:** the signature names the admin device that vouches for the
  checkpoint and lets the new device check, once it has the ACL chain, that
  the author is an active admin device in `acl.version` (section 5). The code
  alone proves only that someone who saw the admin screen confirmed the file.
- **Size:** a reader checks before downloading that the size the transport
  reports is at most 300,000 bytes (the largest plaintext, 262,216 bytes,
  plus age overhead), stops reading at that bound, and checks `body_len`
  before allocating.
- **No new dependency:** `filippo.io/age`, `crypto/ed25519`, `crypto/sha256`,
  `crypto/subtle` and `crypto/rand` are already used.

**Admin side, crash safety.** The order is: store the planned checkpoint id
locally, write the ACL version, build and encrypt the plaintext, store the
ciphertext and the code locally in one transaction, and only then create the
file from the stored ciphertext. A crash before the ciphertext is stored
leaves no file in the folder, so the retry builds the checkpoint anew under
the planned id; a crash after it makes the retry upload exactly the stored
bytes and never build again. Either way the folder never holds a second
checkpoint for the device. The admin keeps the code locally until the
**deadline** below, so it can show it again if the conversation was
interrupted, and then forgets it. "Show again" always shows the code of
this one file; there is no way to write a second checkpoint for the same
device.

**Completion note.** After pinning the checkpoint (section 5) the new
device writes `checkpoints/<device_id>/<checkpoint_id>.done`, where
`<checkpoint_id>` is the name of the file it fixed, created once and never
modified (added to §6):

```
magic    4 bytes   "OCD1"
body_len 4 bytes   big-endian uint32, at most 1,024
body     body_len bytes, JSON {"type": "ocm.checkpoint-done", "v": 1,
         "device_id", "checkpoint_id", "file_hash"}
sig      64 bytes  Ed25519 of the new device over (magic || body_len || body)
```

`file_hash` is the SHA-256 of the fixed ciphertext, written as
`"sha256:<b64>"` like the hashes of section 2. The note
is not encrypted; it holds nothing the path and the folder do not already
show. It is the only sign of a finished join the admin device accepts: only
the new device's own key can sign it, and `file_hash` names the file it
accepted. **The note means "checkpoint accepted"** (fixed, code matched,
checks of section 5 passed, pinned), nothing more: it does not say that the
device has unwrapped its keys, that its scopes have reached their floors or
that they converged (section 6). A scope that stays incomplete after pinning
is shown on the new device only.

**Writing the note.** The new device builds the note once, stores its exact
bytes in `sync_club` and writes them to the path. The `.done` path is
predictable (the `.ckp` name is visible in the folder), so a folder writer
may occupy it first. The device therefore checks the file at the path: if
it is missing, it creates it; if its size before download differs from the
length of its own note (at most 2,048 bytes), it treats it as foreign
without downloading it, deletes it and creates its own; otherwise it reads
it, and if it is not byte-identical to its own note, it
deletes it and creates its own (added to the deletions of §6). It records in
`sync_club` that the note was written only after it read back exactly its
own bytes from the path; until then it repeats this on every sync. The note
is written before the checkpoint file is deleted, and the device deletes the
checkpoint file only after the note is recorded. After a crash before the
record, the device writes the note again only while the fixed checkpoint
file is still in the folder; if that file is gone, it records the note as
written and writes nothing, so it never leaves a note that no admin device
removes (the admin device deletes the note together with the checkpoint
file, below).

**Removal and check** (added to the deletions of §6). The admin device that
wrote the checkpoint looks for the note whenever it syncs. It checks, in
order: the size before download (at most 2,048 bytes); the framing and
exact length, magic `OCD1` and `body_len` at most 1,024; the strict JSON
decoder; `type == "ocm.checkpoint-done"` and `v == 1`; `device_id` and
`checkpoint_id` against its record; `file_hash` is exactly `sha256:`
followed by canonical b64 of 32 bytes; and the signature against the
`sign_pub` of that device in its own verified ACL.

- **Valid note, `file_hash` equals the SHA-256 of the ciphertext it stored:**
  the join finished. The admin device deletes the note and the checkpoint
  file if it is still there and forgets the record silently. A valid note
  that arrives after the deadline still counts (clocks of two devices
  differ); the warning below is then cleared.
- **Valid note with another `file_hash`:** the new device accepted a file
  this device did not write. Security warning naming the device, with the
  offer to revoke it (§17.4). The admin device deletes its own checkpoint
  file at once and releases no code for it from then on; the record and the
  note are kept until the device is revoked.
- **A note that fails a check** is ignored and left in place: a folder
  writer can write one, so it neither completes nor fails a join. The new
  device replaces it (above).
- **Revocation.** When the device is revoked, the admin device that holds
  the record deletes its checkpoint file and the file at the note path, if
  they are still there, and then forgets the record.
- **No valid note by the deadline:** the join did not finish, yet the
  device stays `active` with wrapped scope keys. The admin device deletes
  the checkpoint file, releases no code for it from then on (also no "show
  again"), forgets the code, keeps the record until the device is revoked
  and shows the warning "Beitritt nicht abgeschlossen" naming the device,
  with the offer to revoke it (§17.4). It never cleans this up silently. A
  checkpoint file that is gone is no sign of a finished join: any folder
  writer can delete it.

**Deadline.** 14 days after the admin device first released the code (a
matching receipt, section 4), or 28 days after writing if it never released
it. The limits of the new device (section 7) count from its own events: the
14 days for a file from when it first sees itself `active`, which delayed
cloud sync can push back, and the 14 days for the code from fixing. The
deadline is therefore tied to the release, not to the writing: the new
device fixed the file before the admin device could release the code, so
its code window has ended by release plus 14 days. Without a release no
code reaches the new device, and after the deadline none is released, so a
code window that a late fix opens beyond day 28 can only end in "the join
fails". A write time in the checkpoint that the new device compares with
its own clock was rejected: it would depend on two device clocks.

### 4. Confirmation code

```
code = u32be(SHA-256("ocm.checkpoint-code.v1\0" || plaintext)[0:4]) mod 100,000,000
```

`plaintext` is the complete framed plaintext of section 3, including the
signature. The code is shown as eight digits in two groups,
e.g. `0731-4402`. The new device compares in constant time.

**File first, code second.** §17.2 asks for an authenticated channel, not a
confidential one: a phone call or a conversation in a club room may be
overheard. Someone who hears the code and can write to the folder must not
be able to use it. Without a fixed order they could, during the join, replace
`club.json` with their own genesis, delete the honest checkpoint and search
about 10⁸ plaintexts under their own root key until one yields the overheard
code, then encrypt it to the new device's public `age_recipient` (the request
is readable in the folder). The order below rules this out:

1. **New device:** it accepts no code while it has not received a
   checkpoint. When exactly one checkpoint file is in
   `checkpoints/<own device_id>/` and it passes checks 1 and 2 of section 5,
   the device **fixes** it: it stores the SHA-256 of the file's exact
   ciphertext and the decrypted plaintext locally, in one transaction. From
   then on it accepts no other checkpoint for this join (section 7). Only
   then does it show "Datei empfangen" with the receipt of the fixed file and
   the input field for the code (translated with the UI).
2. **Admin device:** after the new member reads out the safety code and the
   admin types it (§17.2 step 4), the admin approves (step 5). The approval
   dialog then asks for the receipt the new device shows. The new member
   reads it out, the admin types it, and the admin device compares it with
   the receipt of the ciphertext it stored (section 3). Only on a match does
   it show the code. A mismatch may be retyped; after **3 mismatches** the
   admin device shows a security warning ("the new device received a file
   this device did not write"), never shows the code for this file and
   offers to revoke the device. The channel requirements of §17.2 apply
   unchanged: in person or by calling a number the admin already knows; the
   shared folder is not an authenticated channel.
3. **New member:** types the code; the new device compares it in constant
   time with the code of the fixed file.

```
receipt = u16be(SHA-256("ocm.checkpoint-receipt.v1\0" || ciphertext)[0:2]) mod 10,000
```

`ciphertext` is the exact bytes of the fixed file, the same bytes whose
SHA-256 the new device stores. The receipt is shown as four digits. It makes
"file first, code second" a technical step instead of a button the admin
might press too early: the admin device cannot release the code before a
new device has fixed a file and its receipt has been read out. The receipt
is not secret, anyone with folder access can compute it from the honest
file, and it authenticates nothing. A forger who crafts a file with the
honest file's receipt (about 10⁴ tries) and gets it fixed only makes the
admin device release the honest code; the forged file still has to yield
that code, with probability 10⁻⁸ as below. Brute-forcing the receipt gains
nothing.

- **Strength.** *Assumption:* the file is fixed on the new device before
  anyone but the admin device knows the code. The plaintext, and with it the
  code, contains 32 random bytes that only the admin device and the new
  device know. A file forged by someone else and fixed in place of the honest
  one yields the code on the admin screen with probability 10⁻⁸, and because
  exactly one file is fixed per join, a forger gets one chance per join,
  however many attempts the person makes. Hearing the code later does not
  help: the fixed file can no longer be swapped. Eight digits instead of the
  six of the safety code because a forger here does not need to defeat a
  second check. *Limit:* this holds only if the keys the admin approved are
  the real new device's. A forger whose own keys were approved can read the
  checkpoint and its code (see Consequences: the safety code is hardened by
  #393 and #394).
- **Attempts.** After **3 wrong attempts** the join fails (section 7). The
  limit bounds mistyping and guessing at the new device; it is not what
  bounds a forger, the fixing is.
- **Mistyping** costs one attempt; the device says how many remain. The
  admin may show the code again; it is always the code of the same file.
- **Time limit.** After fixing a file the new device accepts the code for at
  most **14 days**; then the join fails (section 7). The admin device keeps
  the code until 14 days after it first released it, which covers this
  limit because the file is fixed before the release; it never releases a
  code after the deadline (section 3).

### 5. Checks on the new device

The new device lists `checkpoints/<own device_id>/`. Only names that are
exactly 32 lowercase hex characters followed by `.ckp` count as checkpoint
files; every other name is ignored as §6 requires, for example conflict
copies (`… (1).ckp`), temporary upload files of the cloud client or
`.DS_Store`. Zero checkpoint files: it keeps waiting. More than one:
section 7. Exactly one: it checks, stopping at the first failure:

1. The size before download (section 3), then age decryption with its own
   identity, the framing and exact length, the strict JSON decoder,
   `type: "ocm.checkpoint"` and `v: 1`.
2. `device_id` is its own, and `request_hash` equals the SHA-256 of the exact
   request bytes it wrote (the device stores them, or their hash, when it
   writes the request).

   After checks 1 and 2 pass, the device **fixes** the file (section 4) and
   asks for the code. Every later check uses the fixed plaintext, not the
   folder.
3. The confirmation code (section 4). Only this check consumes an attempt.
4. `club_id` and `root_sign_pub` equal the genesis it pinned at
   `club.Join`. The pin from the folder is thereby confirmed; a mismatch
   means the folder showed it another club.
5. From `club.json` the device fetches and verifies the ACL chain (§8.2) up
   to `acl.version`, whose exact bytes hash to `acl.hash`. If that version is
   not there yet, the device waits (cloud folders sync with delay); it never
   accepts a different file at that version.
6. In `acl.version`: the device is listed `active` with the `sign_pub` and
   `age_recipient` of its own keys; `author` is `active` with `rw` on
   `admin`; the signature verifies with the author's `sign_pub`; `scopes`
   names exactly the scopes its role can read.

Then it **pins** the checkpoint in `sync_club` (§20: "enrollment
checkpoint", together with the ACL version and hash as the highest accepted
ones), leaves the status "joining", makes the first attempt to write the
completion note (section 3) and then unwraps keys and reads segments and
snapshots; never before pinning. Unwrapping waits only for pinning and that
first write attempt, not for the note to be recorded. Only deleting the
checkpoint file waits until the note is recorded (read back, section 3).
After the join it no longer reads `checkpoints/<own device_id>/`, except
its own completion note and the fixed checkpoint file until the note is
recorded; any other file that appears there is ignored.

### 6. Starting the scopes

For each scope of the checkpoint:

- **`kind: "snapshot"`:** the device loads the snapshot at the pinned path
  and accepts it only if the complete-file hash equals the pinned hash and it
  passes every check of §15.1. If the segments it covers are retained back to
  an older usable snapshot S0 that it covers, the device MUST replay them and
  compare (§15.1); it uses the normalized comparison in an in-memory scratch
  database of ADR 0004, section 8, condition 2, with the same rules (only
  `:memory:`, `temp_store = MEMORY`, closed after the comparison, no values
  logged). A difference leaves the scope incomplete and shows a security
  warning naming the snapshot author; the device does not fall back to S0 or
  to the replayed state. If the covered segments were compacted, the device
  accepts the snapshot under the trust assumption of §15.1 and ADR 0004
  section 10.
- **`kind: "streams"`:** a scope always needs a base, because the initial
  snapshot (§15.4) holds data that no segment has. The device therefore takes
  the base §15.1 chooses without a pinned snapshot (the oldest valid usable
  snapshot), which appears once an admin writes the replacement snapshot of
  ADR 0004 section 7. It applies the same acceptance rules as to a pinned
  snapshot: every check of §15.1 including the author rule of ADR 0004
  section 6, the purge gate (§15.3, implementation status), the replay
  comparison above where the covered segments are retained, and the base's
  ACL version MUST lie on the pinned chain: at or before `acl.version`, or a
  later version that extends it. Without such a base the device waits as
  ADR 0004 section 7, "No usable valid snapshot", says. This corrects the
  wording of §8.4 and §13.1 ("replay each stream from sequence 1"), which
  would skip the initial snapshot's data.
- **In both cases** it applies segments after the base's frontiers as usual
  (§13), and treats `frontiers` as a floor: the scope is reported complete,
  and counts as converged, only when the floor of every stream named there
  is **reached**. The floor `{seq, hash}` of a stream counts as reached when
  one of these holds:
  1. the base's frontier for the stream is exactly `seq` and the base
     header's hash for it equals the pinned `hash` (both `0` and `null` at
     sequence 0);
  2. the base's frontier for the stream is beyond `seq`. This happens only
     with a base that is not the pinned snapshot (a fallback snapshot, or the
     base of `kind: "streams"`); such a base is trusted as §15.1 and ADR 0004
     section 10 say. If the segment at `seq` is still in the folder, the
     device verifies that its complete-file hash equals the pinned `hash`;
  3. the device verified and applied the segment at `seq`, and its
     complete-file hash equals the pinned `hash`.

  A hash that differs at the floor's `seq` (in the base header or in a
  segment) is a security warning (section 7). Rule 1 is what makes joining
  work after compaction: ADR 0004 section 8 may delete every segment up to
  `L[d]`, which is often exactly the pinned snapshot's frontier. The pinned
  snapshot's header frontier never exceeds the floor (section 2); if it
  does, the checkpoint contradicts itself and the snapshot is treated as one
  that fails §15.1 (section 7). For a device revoked in the latest
  unambiguous ACL, in a version after `acl.version`, the floor of its stream
  is the lower of the pinned `seq` and its cutoff, with the cutoff's hash
  when the cutoff is lower (another admin may have revoked it at a lower
  position). A floor beyond a cutoff `acl.version` already knew is never
  lowered (section 7). Until every floor is
  reached the scope shows "unvollständig: der Ordner enthält noch nicht
  alles, was das freigebende Admin-Gerät hatte" (translated with the UI); the
  device shows the data it has and may write, as any device that is behind.
- **Purge marks.** If the pinned snapshot carries purge marks (ADR 0004,
  section 6), the device lists every mark in the sync status, and a joining
  admin device warns about marks whose member has not left, exactly as §15.1
  and ADR 0004 section 2.1 say for a device that adopts a snapshot without
  replay. The checkpoint changes nothing here: it pins which snapshot, not
  whether its marks are true.
- **Blobs** (ADR 0002) are **not** named in the checkpoint. A blob is used
  only through a row that names its `blob_hash` (ADR 0002, section 3), and
  that row reaches the device only through the pinned snapshot or a verified
  segment, so the checkpoint already commits to every blob the device may
  use. A missing blob shows "not yet available", a wrong one "corrupt or
  replaced" (ADR 0002, section 3); neither touches the checkpoint or the
  scope's completeness. The rows of a snapshot are checked by the rules of
  ADR 0002 section 4 for rows that do not come from a segment. **Requirement
  on the deletion ADR (#254):** blob garbage collection MUST keep every blob
  referenced by a row of a snapshot that compaction keeps, because a joining
  device starts from the newest of them.
- **Scopes gained later.** A scope the device can read only after a later role
  change has no checkpoint entry; it starts as every existing device does
  (§15.1, oldest valid usable snapshot). This is no weaker than today.

### 7. Deviations

| Situation | Behaviour |
|---|---|
| No checkpoint file yet | Wait; the device shows "waiting for the admin's confirmation" and accepts no code. Before an ACL version lists the device as `active`, the wait is the ordinary wait for approval (§17.2). Once the device first sees such a version, it waits at most **14 days** for a checkpoint it can fix; then the join fails. |
| A file is fixed, but no matching code is typed within **14 days** of fixing | The join fails. |
| A name in `checkpoints/<device_id>/` that is not exactly 32 lowercase hex characters plus `.ckp` (conflict copy, temporary file, `.DS_Store`) | Ignored (§6); it is neither a candidate nor counted. |
| More than one checkpoint file (names as in section 5) in `checkpoints/<device_id>/` before a file is fixed | Fix none and accept no code. Security warning: the folder holds files that no honest admin writes. The join fails. |
| Size, decryption or framing fails (check 1), no file fixed yet | The file may still be syncing: read the same path again after 1, 2, 4, 8 and 16 minutes, no attempt consumed, "Datei wird noch übertragen". If it still fails: security warning, the join fails. |
| JSON, `type`, `v`, `device_id` or `request_hash` fails (checks 1–2) | A complete, decryptable file that an honest admin never writes for this request: security warning, no attempt consumed, the join fails. |
| A file is fixed, and the folder later shows another checkpoint file name, a second checkpoint file, or other bytes at the fixed path | The fixed file stays the only candidate; no other file is ever checked or compared. Security warning, the join fails. A fixed file that only disappears from the folder changes nothing: the device works from its local copy. |
| Code does not match (check 3) | "Code passt nicht" with the remaining attempts. The admin may show the code again; it is the code of the same file, never of a new one. After 3 wrong attempts: security warning, the join fails. |
| `club_id` or `root_sign_pub` differ from the pinned genesis (check 4) | Security warning: the folder showed another club. The join fails. |
| `acl.version` not in the folder yet | Wait, as for any missing file. |
| A different file at `acl.version`, a chain that does not verify, or the device, author or scopes do not match (checks 5–6) | Security warning, the join fails. |
| The checkpoint is valid but the folder later offers a lower or different ACL chain | §8.4: refused; only a root-signed fork resolution (§8.3) may select another branch. If the selected branch does not admit the device, it is not a member and is told so. |
| Pinned snapshot missing | The scope stays incomplete (the file may still be syncing). Fallback only as ADR 0004 section 7 says: to a valid, usable snapshot that passes the acceptance rules of section 6 (`kind: "streams"`), whose ACL version extends `acl` and whose stream frontiers are at or beyond the checkpoint's `frontiers`; the sync status names the replacement. Never an older snapshot. Without such a snapshot the scope stays incomplete and the device asks for a new invitation, as §15.1 and ADR 0004 section 7 say. Here "the checkpoint's frontiers" means the floors (section 2). This is stricter than §15.1 and ADR 0004 section 7, which compare with the frontiers a checkpoint names (by §8.4 literally, the snapshot's): the device never saw the missing snapshot, so it does not know its header frontiers, and the floors are the only frontiers it can compare with. The floors of the fallback count as reached by rule 2 of section 6 (or rule 1 where a frontier equals the floor). |
| A file at the pinned snapshot path with another hash, a pinned snapshot that fails §15.1, or one whose header frontier exceeds a floor | Not used; security warning; the scope stays incomplete and falls back only as in the previous row. Exception (#414): a pinned snapshot whose only failure of §15.1 is a frontier beyond the cutoff of a device revoked in an ACL version after `acl.version` (another admin had seen less of its stream) is not used **without** a security warning, and falls back as in the previous row against the floors lowered to the cutoffs (section 6). A revoked device without a cutoff for the scope counts as a cutoff at 0. The exception does not hold when the segment files from the cutoff to the pinned frontier are all in the folder, chain from that frontier, are signed by the revoked device and name another hash at the cutoff's `seq` than the cutoff (the device signed two branches below the cutoff): then a security warning naming that device, as for an invalid pinned snapshot. The same check runs from the signed floor down to the cutoff for every floor lowered to a cutoff when no pinned snapshot header is checked (kind `streams`, or a pinned snapshot that is missing or refused): a fork gives an invalid pinned start with a security warning naming that device, and only a replacement may follow; a missing file gives no warning. The check also runs for a swapped pinned snapshot and beside any other deviation that already warns (such as a floor hash naming the snapshot author); that deviation keeps its own reason, warning and author, and the fork is reported beside it, naming the device (#453). The check also runs when the pinned snapshot passes every check and its header frontier of that device lies at or below the cutoff (#453): on a fork the pinned snapshot **stays the base**, and the start reports a security warning naming the device. Reasons: the base holds nothing of the device's stream beyond the cutoff's `seq`. When the two branches split at or above the header frontier `h`, it holds nothing of the fork at all; when they split below `h`, it may hold the pinning admin's branch from the split up to `h`, but §13.2 rule 6 never extends that branch (no segment of the device chains from `h` to the cutoff's hash, so the stream waits and nothing more of it is applied); every replacement would have to reach the floors lowered to the cutoff and so follow the same cutoff branch, which the signed ACL sets; discarding the base would only replace the state the admin pinned by a less verified one and leave the scope incomplete without making it safer; §13.2 rule 6 still refuses every segment of the device beyond the cutoff. Choosing between the branches is up to the admins (the revocation and its cutoff), not to the joining device. A floor beyond a cutoff that `acl.version` or an earlier version already set, or at it with another hash, is never lowered: the checkpoint contradicts itself, security warning, the scope stays incomplete. |
| After pinning, a scope key cannot be unwrapped: the wrapped key is missing, does not decrypt with the device's own key, or was replaced | The scope stays incomplete; security warning. The message explicitly asks the person to inform the admin device. Exception (#625): the key of a skipped epoch, one that no version of the accepted ACL chain has as its current epoch of the scope, is not needed ([ADR 0009](0009-acl-fork-decision-and-skipped-epochs.md), section 2); the scope starts without it and without a warning. This is checked anew on every attempt. |
| Segments up to a floor are missing (withheld or still syncing) and no base reaches the floor | The stream waits (§13.1); the scope stays incomplete and is not reported converged. |
| A segment at a floor `seq` has another hash | The stream is quarantined from that `seq` (§13.2 handling of rejected segments) with a security warning. |
| The segment right after the pinned snapshot's frontier names in `prev` another hash than the header (the admin was beyond the header, section 2) | The snapshot and the admin's position belong to different forks: the stream is quarantined from that `seq` (§13.2) with a security warning naming the snapshot author; the scope stays incomplete. |
| The base header's hash at a floor `seq` differs from the pinned hash | The base contradicts the admin's verified state: not used, security warning, the scope stays incomplete; fallback only as in the row "Pinned snapshot missing". |
| Newer files withheld beyond the checkpoint | Not detectable from a folder (§8.4, §21); the checkpoint guarantees only "not older than the admin at approval". |

**"The join fails"** means: the new device shows the reason, deletes its
local club state as after a rejection (§17.2) and asks the person to tell
the admin. Because the approval already put this device into the ACL, the
admin MUST revoke that device id, and a new join uses a new invitation and
**new device keys** (a revoked device is never reactivated, §8.2 rule 5).
A join fails only before pinning, so no completion note exists then. If
nobody tells the admin about such a failure, the admin device's check at
the deadline of section 3 finds no completion note, shows "Beitritt nicht
abgeschlossen" and offers the revocation; so does a receipt that does not
match (section 4). Problems found after pinning (rows of this table about
scope keys, snapshots, segments, floors and the ACL chain) leave a scope
incomplete on the new device; the note was already written, so the admin
device does not see them and learns of them only from the person. The messages are
written for club officials: they say what to do, not which check failed in
which byte.

### 8. Local state and restore

- `sync_club` (§20) holds the pinned checkpoint (the decrypted body and the
  author), which floors are reached (in the table `sync_checkpoint_floors`
  beside it, one row per scope and stream), and while joining: the hash of the own
  join request, the fixed file (path, SHA-256 of its ciphertext and its
  decrypted plaintext, section 4), the time the device first saw itself
  `active` in an ACL version and the time it fixed the file (for the two
  14-day limits) and the attempt counter; after pinning, whether the
  completion note was written, with its exact bytes (section 3).
- The admin device keeps per written checkpoint: device id, checkpoint id,
  encrypted file, code, time written, the receipt mismatches and the time
  the code was first released, for the retry, the "show again" and the
  check and removal of section 3. The record is forgotten on a valid
  completion note; the code is forgotten at the deadline at the latest. In
  the warning cases of section 3 the record is kept beyond the deadline of
  section 3, until the device is revoked.
- **Restore** (§8.4): a floor not yet reached is high-water state; it is
  carried over from the replaced database like the other marks (the higher
  value wins), so a backup from before the join does not lift it. So is a
  fork seen at a floor (a segment at its `seq` signed by the stream's device
  with another hash, stored as `fork_seen_at`): such a floor is never reached
  again, by any rule of section 6, and the security warning is repeated on
  every sync from the stored finding, also once the file is gone from the
  folder. Loading a new base keeps it; only a floor lowered to a revocation's
  cutoff below it drops it. The same holds for a fork after the pinned
  snapshot (the row of section 7 on `prev`, stored as `base_fork_seq` with
  the snapshot author): the floor is never reached, every sync warns again
  naming the snapshot author, and only a floor lowered below that `seq`
  drops it.

### 9. Old devices and versioning

- **No new protocol version.** Readers ignore paths that match no pattern of
  §6, so old apps do not see `checkpoints/`.
- **No new sync schema version.** No op, segment, snapshot or ACL changes.
- **Mixed versions:** an admin with an old app approves without a checkpoint.
  A new device with this ADR waits for a checkpoint that never comes and
  says that the admin's app needs an update. A new device does not silently
  fall back to trust on first use. After the update the admin app writes
  **no** late checkpoint for a device that an old app approved: it cannot
  tell whether that device already joined by trust on first use, and the
  checkpoint would pin positions from after the approval. Instead the waiting
  device's message says to revoke this device and invite it again; after its
  14 days the join fails as in section 7. A device that an old app approved
  and that already joined with an old app stays as it is (as every device
  that joined before this ADR). Under "Release coupling" below this case
  practically no longer occurs: a new device sends only v2 requests, which
  an old admin app does not approve.
- **Release coupling.** A new device whose app does not handle checkpoints
  would ignore the checkpoint, show no receipt and write no completion
  note; it would join by trust on first use, and after the deadline the
  admin device would warn "Beitritt nicht abgeschlossen" about a working
  device. Two rules rule this out:
  1. An app version writes checkpoints (#379) only if it also contains #394,
     so it refuses every v1 request (ADR 0006, section 6). An old app sends
     only v1 requests, so such an admin device never approves it or writes
     a checkpoint for it.
  2. An app version sends v2 requests (#394) only if it also contains the
     new device side (#380). Every device whose request an updated admin
     device can approve therefore handles the checkpoint.

  Merge order on `main`: #380 first, #394 only after #380, #379 only after
  #394. An app version is released only with all three or none of them
  (releases are the founder's step). With both rules,
  [ADR 0006](0006-safety-code-commitment.md) makes the case "old app on the
  new device" impossible: an admin device that writes checkpoints refuses
  its request.

## Changes to other documents

`docs/sync-protocol.md` is changed in the same pull request as this ADR:
§6 (path and deletions), §8.4 (content, floor semantics, newest snapshot),
§13.1 and §15.1 (start in the `streams` case, floor before "complete"),
§17.2 steps 5 and 6 (confirmation code, order, attempts), §20 (local state
of section 8), §21 (threats "new device shown an old or foreign folder
state" and "confirmation code overheard") and §23.1 item 5. The details stay
in this ADR; the specification states the rules and points here.

## Consequences

**Positive**
- A joining device no longer trusts the folder for which club it joins, nor
  for how far the club's data reaches; it is anchored to what the approving
  admin saw.
- Joining keeps working after compaction, because the newest snapshot is
  pinned and compaction keeps it far longer than a join may take
  (section 2); if it is deleted anyway, the snapshot that replaced it as
  the base C covers it (section 7).
- Two extra steps in the conversation that already happens: the new member
  reads out a four-digit receipt, the admin reads out an eight-digit code.

**Negative / risks**
- The joining person types a second code, and only after the new device
  shows "Datei empfangen", so the admin may have to wait a moment in the
  conversation while the cloud folder syncs. A mistyped or lost code costs a
  new invitation after three attempts. The admin can show the code again
  until 14 days after first showing it. A join that is not finished within
  the limits of section 7 also needs a new invitation; the admin device
  then warns and offers the revocation (section 3).
- Approval fails while the newest valid snapshot of a readable scope holds
  purges the admin's app cannot apply yet (section 2); the admin has to
  update the app first.
- Folder writers can make a join fail (extra or broken checkpoint files).
  They can already delete requests and files (§21); availability against
  folder writers is not a goal.
- **The checkpoint's authenticity rests on the safety code.** The file is
  encrypted to the keys the admin approved. If an attacker got their own keys
  approved, they can read the checkpoint and its code. The six-digit safety
  code is derived from the public keys only (§17.2 step 4), so someone who
  knows the invite secret (an intercepted invite code, which §17.2 names as a
  threat) and can replace a request in the folder can search for key pairs
  with the same six digits in seconds before the admin looks. This weakness
  exists today and is not changed by this ADR. #393 (ADR) and #394
  (implementation) harden the safety code, for example with a commitment or
  an admin-chosen random value that enters the code only after the request
  is pinned. They are a **prerequisite**: #380 is merged before #394, and
  #379 only after it (section 9), but the threat "new device shown an old or foreign folder
  state" of §21 counts as closed only once #394 is merged. The confirmation
  code of this ADR cannot be found that way (section 4), but it guards
  nothing if the approved keys are an attacker's.
- A replay comparison on join (section 6) costs time and memory when long
  segment histories are retained; it runs in memory and only when an older
  usable snapshot exists.
- New code paths that read untrusted files and handle keys: tests for every
  row of the table in section 7, and the `security-reviewer`.

## Implementation order

Release coupling of section 9: #380 is merged first, #394 only after #380,
#379 only after #394, and an app version is released only with all three.

1. **Admin device (#379, merged only after #394):** checkpoint content from verified local state,
   preconditions, encoding, signature, encryption, crash-safe write, code,
   local record, receipt check before the code is released, code kept until
   the deadline, then the check of the completion note and the warning
   "Beitritt nicht abgeschlossen" of section 3. Go tests including scopes
   without a valid snapshot (`kind: "streams"`), approval refused when the
   newest valid snapshot holds purges the app cannot apply, a revoked stream with its cutoff, a
   checkpoint for a role that reads only some scopes, **an admin position
   below the pinned snapshot's frontier** (the floor is the header's
   `{seq, hash}`), an admin position beyond it, the same `seq` with another
   hash (approval fails with a security warning; also via the `prev` of the
   verified segment at `seq + 1`, and no warning from an unverified file in
   the folder; and approval going on, with the own position as floor, when
   the segment at `seq + 1` is not available), a crash before and after the
   ciphertext is stored (the retry builds anew, or uploads the identical
   stored bytes), a matching and a mismatching receipt (no code after three
   mismatches), and the check of section 3: a valid completion note (silent
   removal, also after the deadline), a valid note with another
   `file_hash` (security warning, own checkpoint file deleted, no code
   released), an unsigned or wrongly signed note, a note with a wrong
   `type`, a wrong `v` or a malformed `file_hash` (each ignored), removal
   of the checkpoint file and the note on revocation, no note at the deadline with the checkpoint file gone or
   still present (warning, record kept), the deadline 14 days after the
   release and 28 days after writing without a release, and no code
   released after the deadline.
2. **New device (#380, merged before #394):** listing, checks of section 5 in order, fixing the
   file before any code is accepted, re-reads of an incomplete file, code
   with attempts and constant-time compare, pinning, start of section 6
   including the base rules of `kind: "streams"`, floors with their three
   rules, fallback and the replay comparison (shared with compaction, #341,
   whichever lands first provides it), the deviations of section 7, the
   14-day limits for the file and for the code, the receipt, the completion
   note (written before the checkpoint file is deleted, recorded only after
   reading back its own bytes, written again after a crash only while the
   checkpoint file is still there), restore carry-over. Go tests for an
   **occupied `.done` path** (a foreign file there is replaced, a file whose
   size differs from the own note is replaced without being downloaded, the
   note is recorded only after its own bytes read back), a scope key that
   cannot be unwrapped after pinning (missing, not decryptable with the own
   key, or replaced: scope incomplete, security warning asking the person
   to inform the admin device), a crash before the record
   with and without the checkpoint file in the folder, and for withheld, older and
   manipulated files: a forged checkpoint with a wrong code, two files,
   ignored names (conflict copy, temporary file, `.DS_Store`) next to the one checkpoint file, a second
   or swapped file after a file was fixed (also with the correct code of
   the forged file), no code accepted before a file is fixed, an
   incomplete file that completes on a re-read, a foreign `club.json`, an
   ACL file swapped at the pinned version, a swapped pinned snapshot, a
   floor equal to the pinned snapshot's frontier after compaction deleted
   the segment at that `seq` (reached by rule 1), a base header hash that
   differs at a floor, a fallback snapshot beyond the floors, a withheld
   segment below a floor, a segment with another hash at a floor, a
   segment at `seq + 1` after the pinned snapshot whose `prev` differs from
   the header hash while the floor is beyond it (quarantine, security
   warning), three
   wrong codes, and no code within 14 days after fixing. #380 does not
   declare the §21 threat closed before #394 is merged (Consequences).
3. **UI and user guide (#381):** receipt input and code on the admin's
   approval dialog and its "show again", receipt and code input on the new
   device only after a file is fixed, messages of section 7 and the warning
   "Beitritt nicht abgeschlossen", texts in DE/EN/FR, user guide
   "Zusammenarbeit" (DE/EN) with a screenshot entry. The user guide calls the
   protection against a fabricated or old folder state complete only once
   #394 is merged (Consequences).

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Read the whole checkpoint out or type it | Dozens of hashes; nobody types that correctly. |
| QR code from the admin screen | Desktop computers often have no camera; the call is often by phone. |
| Plain signed checkpoint in the folder, no code | The new device does not yet know which admin key or club to trust; a folder writer can sign a fabricated club with their own keys. |
| Short hash of a **public** checkpoint as the code | Anyone with folder access sees the honest file and can search offline for a forged checkpoint with the same 8 digits. Encrypting to the new device hides the input. |
| Long code (for example 80 bits) as a MAC key over a public file | Secure, but about 16 characters to read out and type in addition to the invite code; the encrypted file gives the same strength with 8 digits. |
| Use the invite secret to authenticate the checkpoint | §17.2 treats an intercepted invite code as a threat; it authenticates nothing on its own. |
| Fixed path `checkpoints/<device_id>.ckp` | A folder writer could create it first and block the honest admin's write. |
| Compare the code against every file in the folder | Each extra file would give a forger another attempt. |
| Accept a code typed before the checkpoint file arrives | Someone who overhears the code and can write to the folder could then search for a forged file with that code and place it before the honest one is seen; the file must be fixed before the code is spoken. |
| Pin an older snapshot when the newest one holds purges the app cannot apply yet | Compaction may delete the older one, and the only fallback is the skipped snapshot, which the new device cannot use either; refusing approval until the app is updated is clearer. |
| Pin the oldest usable snapshot (as the engine does today) | Compaction may delete it between approval and the first sync; then every such join would need a new invitation. |
| Pin only the snapshot's frontiers (§8.4 literally) | A folder could withhold everything after the snapshot and the device would call the scope complete; the admin's current positions cost nothing more. |
| Floors from the admin's own positions only | The pinned snapshot may come from another admin device that is ahead; the new device would then reject an honest snapshot with a false security warning. |
| Delay approval until the admin has caught up with the pinned snapshot | A `waiting` or `quarantined` stream can keep the admin behind for days; the snapshot header is already verified, so taking the higher position is enough. |
| A button "Datei empfangen" on the admin device instead of a receipt | The order would rest on the admin not pressing too early; the receipt makes the admin device itself wait until a file was fixed. |
| A late checkpoint for devices that an old app approved | The admin cannot tell whether that device already joined by trust on first use, and the positions would be from after its approval; revocation and a new invitation are clear. |
| Name blobs in the checkpoint | Rows already commit to them through `blob_hash`; listing them would make the checkpoint large and add no check. |
| Fall back to trust on first use when no checkpoint arrives | That is the hole this ADR closes; an old admin app gets an update notice instead. |

## Hard limits

- **User data belongs to the user.** The checkpoint holds hashes, positions,
  the club id and public keys, no member data; it leaves the admin device
  only encrypted to the new device, through the folder the club already uses.
  No server, no new network traffic.
- **Security first.** The new device trusts nothing from the folder before
  the code and the signature match; every deviation fails closed, and a
  failure never makes it accept an older or foreign state.
- **No cost.** No service, account or new dependency.
