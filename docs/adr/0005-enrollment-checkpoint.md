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
derived from the encrypted content. The new member types this code into the
new device, over the same channel and in the same conversation in which they
read out the safety code of §17.2. The new device accepts the checkpoint only
if the code matches.

The two codes run in opposite directions:

| Code | Shown on | Typed on | Authenticates |
|---|---|---|---|
| Safety code (§17.2, 6 digits) | new device | admin device | the new device's public keys to the admin |
| Confirmation code (this ADR, 8 digits) | admin device | new device | the checkpoint to the new device |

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
- **`kind: "streams"`**: `snapshot` is `null`. Used only when the admin knows
  no valid snapshot of the scope that its own app accepts as a base (for
  example right after the only snapshot author was revoked and before a
  replacement exists, ADR 0004 section 7).
- **`frontiers`** is in both cases the admin's own verified position of every
  stream of the scope at approval time: the last applied `seq` and the
  complete-file hash at that `seq` from its `sync_streams` (§20), or for its
  own stream the last segment it uploaded. Sequence `0` has a `null` hash.
  For a revoked device the frontier never exceeds its cutoff. In the
  snapshot case every stream of the snapshot header appears in `frontiers`
  with a `seq` at or beyond the snapshot's frontier.

Frontiers are a **floor**, not a starting point (section 6): §8.4 asks for
the snapshot's frontiers or, without a snapshot, for stream frontiers. This
ADR always sends the admin's current positions, which are at or beyond the
snapshot's, so the new device knows how far it must get before it reports the
scope as complete. That protects the new device against a folder that
withholds what the admin already had, in both cases.

**Which snapshot is pinned.** The newest valid snapshot of the scope in the
folder that the admin's own app accepts as a base: all checks of §15.1
including the author rule of ADR 0004 section 6, and, while the application
of purges is still gated (§15.3, implementation status), no purge marks.
Newest, as §8.4 says, and not the oldest that the engine uses today, because
compaction never deletes it: it is either the compaction base C or newer than
C, and both are kept (ADR 0004 section 8). An older snapshot could be deleted
by a compaction during the days between approval and the first sync.

**Admin preconditions.** The admin device writes a checkpoint only if it has
the starting state of every scope it names (`sync_scopes`), the keys the new
device needs (approval already fails without them, `ErrMissingKey`), an
unambiguous ACL chain and no restore block (§8.4). Otherwise approval fails
before the ACL version is written and names the scope or the reason. A stream
that is `waiting` or `quarantined` on the admin does not block: its frontier
is its last verified position.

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

**Admin side, crash safety.** Before the approving admin writes the ACL
version, it stores the planned checkpoint id locally; once the ACL version
is written it builds the plaintext, encrypts it, stores the encrypted file
and the code locally and creates the file. A retry after a crash creates the
same file with identical bytes, never a second checkpoint for the device. The
admin keeps the code locally for 7 days (the invite lifetime, §17.2), so it
can show it again if the conversation was interrupted, and then forgets it.

**Removal** (added to the deletions of §6): the new device deletes its
checkpoint file after pinning it. The admin device that wrote it deletes it
14 days after writing, if it is still there.

### 4. Confirmation code

```
code = u32be(SHA-256("ocm.checkpoint-code.v1\0" || plaintext)[0:4]) mod 100,000,000
```

`plaintext` is the complete framed plaintext of section 3, including the
signature. The code is shown as eight digits in two groups,
e.g. `0731-4402`. The new device compares in constant time.

- **Order on the admin device:** after the new member reads out the safety
  code and the admin types it (§17.2 step 4), the admin approves (step 5);
  the approval dialog then shows the confirmation code with the request to
  read it out to the new member in the same conversation. The channel
  requirements of §17.2 apply unchanged: in person or by calling a number the
  admin already knows; the shared folder is not an authenticated channel.
- **New device:** while it waits for approval it shows an input field for
  the code. A code typed before the checkpoint file arrives is kept locally
  and checked when the file arrives.
- **Strength:** the plaintext, and with it the code, contains 32 secret random
  bytes that only the admin device and the new device know. A forged file,
  encrypted to the new device by someone else, yields a code that matches the
  one on the admin screen with probability 10⁻⁸. Each comparison counts as one
  attempt; after **3 wrong attempts** the join fails (section 7), so a forger
  succeeds with probability at most 3 × 10⁻⁸ per join. Eight digits instead of
  the six of the safety code because a forger here does not need to defeat a
  second check.
- **Mistyping** costs one attempt; the device says how many remain.

### 5. Checks on the new device

The new device lists `checkpoints/<own device_id>/`. Zero files: it keeps
waiting. More than one: section 7. Exactly one: it checks, stopping at the
first failure:

1. The size before download (section 3), then age decryption with its own
   identity, the framing and exact length, the strict JSON decoder,
   `type: "ocm.checkpoint"` and `v: 1`.
2. `device_id` is its own, and `request_hash` equals the SHA-256 of the exact
   request bytes it wrote (the device stores them, or their hash, when it
   writes the request).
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
ones), leaves the status "joining" and deletes the checkpoint file. Only
after pinning does it unwrap keys or read segments and snapshots.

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
  snapshot). This corrects the wording of §8.4 and §13.1 ("replay each stream
  from sequence 1"), which would skip the initial snapshot's data.
- **In both cases** it applies segments after the base's frontiers as usual
  (§13), and treats `frontiers` as a floor: the scope is reported complete,
  and counts as converged, only when every stream named there has reached at
  least the pinned `seq`, and the segment at that `seq` that the device
  verified has the pinned hash. For a device revoked in the latest
  unambiguous ACL, the floor of its stream is the lower of the pinned `seq`
  and its cutoff (another admin may have revoked it at a lower position).
  Until then the scope shows "unvollständig: der Ordner enthält noch nicht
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
| No checkpoint file yet | Wait; the device shows "waiting for the admin's confirmation". No time limit beyond the invite's. |
| More than one file in `checkpoints/<device_id>/` | Never compare a code (that would give a forger more attempts). Security warning: the folder holds files that no honest admin writes. The join fails. |
| Size, decryption, framing, JSON, `type`, `v`, `device_id` or `request_hash` fails (checks 1–2) | Security warning, no attempt consumed, the join fails. An honest admin never writes such a file for this request. |
| Code does not match (check 3) | "Code passt nicht" with the remaining attempts. After 3: security warning, the join fails. |
| `club_id` or `root_sign_pub` differ from the pinned genesis (check 4) | Security warning: the folder showed another club. The join fails. |
| `acl.version` not in the folder yet | Wait, as for any missing file. |
| A different file at `acl.version`, a chain that does not verify, or the device, author or scopes do not match (checks 5–6) | Security warning, the join fails. |
| The checkpoint is valid but the folder later offers a lower or different ACL chain | §8.4: refused; only a root-signed fork resolution (§8.3) may select another branch. If the selected branch does not admit the device, it is not a member and is told so. |
| Pinned snapshot missing | Wait. Fallback only as ADR 0004 section 7 says: to a valid, usable snapshot whose ACL version extends `acl` and whose stream frontiers are at or beyond the checkpoint's `frontiers`; the sync status names the replacement. Never an older snapshot. |
| A file at the pinned snapshot path with another hash, or a pinned snapshot that fails §15.1 | Not used; security warning; the scope stays incomplete and falls back only as in the previous row. |
| Segments up to a floor are missing (withheld or still syncing) | The stream waits (§13.1); the scope stays incomplete and is not reported converged. |
| A segment at a floor `seq` has another hash | The stream is quarantined from that `seq` (§13.2 handling of rejected segments) with a security warning. |
| Newer files withheld beyond the checkpoint | Not detectable from a folder (§8.4, §21); the checkpoint guarantees only "not older than the admin at approval". |

**"The join fails"** means: the new device shows the reason, deletes its
local club state as after a rejection (§17.2) and asks the person to tell
the admin. Because the approval already put this device into the ACL, the
admin MUST revoke that device id, and a new join uses a new invitation and
**new device keys** (a revoked device is never reactivated, §8.2 rule 5). The
messages are written for club officials: they say what to do, not which
check failed in which byte.

### 8. Local state and restore

- `sync_club` (§20) holds the pinned checkpoint (the decrypted body and the
  author), which floors are reached, the hash of the own join request while
  joining, the code a person typed before the file arrived, and the attempt
  counter.
- The admin device keeps per written checkpoint: device id, checkpoint id,
  encrypted file, code and time written, for the retry, the "show again" and
  the removal of section 3.
- **Restore** (§8.4): a floor not yet reached is high-water state; it is
  carried over from the replaced database like the other marks (the higher
  value wins), so a backup from before the join does not lift it.

### 9. Old devices and versioning

- **No new protocol version.** Readers ignore paths that match no pattern of
  §6, so old apps do not see `checkpoints/`.
- **No new sync schema version.** No op, segment, snapshot or ACL changes.
- **Mixed versions:** an admin with an old app approves without a checkpoint.
  A new device with this ADR waits for a checkpoint that never comes and
  says that the admin's app needs an update. A new device does not silently
  fall back to trust on first use. An old app on the new device ignores the
  checkpoint and joins as today; the admin dialog says that the checkpoint
  needs an updated app on the new device.

## Changes to other documents

`docs/sync-protocol.md` is changed with the first implementation issue
(#379), before or with the code: §6 (path and deletions), §8.4 (content,
floor semantics, newest snapshot), §13.1 and §15.1 (start in the `streams`
case, floor before "complete"), §17.2 steps 5 and 6 (confirmation code,
order, attempts), §20 (local state of section 8), §21 (threat "new device
shown an old or foreign folder state") and §23.1 item 5.

## Consequences

**Positive**
- A joining device no longer trusts the folder for which club it joins, nor
  for how far the club's data reaches; it is anchored to what the approving
  admin saw.
- Joining keeps working after compaction, because the newest snapshot is
  pinned and kept.
- One extra step in the conversation that already happens: the admin reads
  out an eight-digit code.

**Negative / risks**
- The joining person types a second code; a mistyped or lost code costs a
  new invitation after three attempts. The admin can show the code again for
  7 days.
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
  exists today and is not changed by this ADR; a follow-up issue hardens the
  safety code (for example a commitment, or an admin-chosen random value that
  enters the code only after the request is pinned). The new code of this ADR
  is built so that it cannot be found that way (section 4).
- A replay comparison on join (section 6) costs time and memory when long
  segment histories are retained; it runs in memory and only when an older
  usable snapshot exists.
- New code paths that read untrusted files and handle keys: tests for every
  row of the table in section 7, and the `security-reviewer`.

## Implementation order

1. **Admin device (#379):** checkpoint content from verified local state,
   preconditions, encoding, signature, encryption, crash-safe write, code,
   local record, removal after 14 days, spec changes. Go tests including
   scopes without a usable snapshot (`kind: "streams"`), a revoked stream with
   its cutoff, a checkpoint for a role that reads only some scopes, and a
   retry that writes identical bytes.
2. **New device (#380):** listing, checks of section 5 in order, code with
   attempts and constant-time compare, pinning, start of section 6 including
   floors, fallback and the replay comparison (shared with compaction, #341,
   whichever lands first provides it), the deviations of section 7, restore
   carry-over. Go tests for withheld, older and manipulated files: a forged
   checkpoint with a wrong code, two files, a foreign `club.json`, an ACL file
   swapped at the pinned version, a swapped pinned snapshot, a withheld
   segment below a floor, a segment with another hash at a floor, and three
   wrong codes.
3. **UI and user guide (#381):** code on the admin's approval dialog and its
   "show again", input on the new device, messages of section 7, texts in
   DE/EN/FR, user guide "Zusammenarbeit" (DE/EN) with a screenshot entry.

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
| Pin the oldest usable snapshot (as the engine does today) | Compaction may delete it between approval and the first sync; then every such join would need a new invitation. |
| Pin only the snapshot's frontiers (§8.4 literally) | A folder could withhold everything after the snapshot and the device would call the scope complete; the admin's current positions cost nothing more. |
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
