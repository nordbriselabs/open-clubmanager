# ADR 0002: Documents and attachments

- **Status:** Accepted
- **Date:** 2026-12-15
- **Issue:** #151
- **Builds on:** [ADR 0001](0001-collaboration-and-sync-architecture.md),
  [sync protocol](../sync-protocol.md) (protocol version 1)

## Context

Clubs keep their statutes, minutes, contracts, insurance policies, signed
membership applications, SEPA mandates and receipts on private computers.
When the board changes, they get lost. Issue #151 asks for a document store
with folders and tags, documents attached to members and to finance
transactions (receipts), a preview for PDF and images, visibility through the
existing roles, and a configurable size limit. In collaboration mode the files
must sync encrypted, and large files must not block the sync of records.

The sync protocol so far only moves small records: a segment holds gzip'd JSON
ops, at most 16 MiB of ciphertext, and is read into memory as a whole
([§11.2](../sync-protocol.md#112-encryption)). Putting file contents into ops
would:

- make segments large, so one scan would delay every later change of the
  same scope for every device,
- keep every file version in `sync_history` and in every snapshot,
- force each device to download every file of its scopes, even ones nobody
  opens there.

Constraints from [ADR 0001](0001-collaboration-and-sync-architecture.md),
`LEITLINIE.md` and the project rules:

- Desktop only. Taking photos with a phone camera (part of the issue) is out of
  scope; receipts come from a file picker or drag and drop.
- Data leaves the device only end-to-end encrypted and only through the
  transport the club already uses. No new network traffic, no new service.
- Permissions are enforced by scope keys, not by the UI.
- Old devices must keep working, or the change must be versioned.
- No new runtime dependency without its own ADR.

The key words MUST, MUST NOT and MAY are used as in the sync protocol.

## Decision

### 1. Records and file contents are separate

A document is two things:

- a **document row** in a synced SQL table. It carries the metadata and a
  reference to the content, and syncs through ordinary ops and segments like
  every other row;
- a **blob**: the file content, encrypted, stored as its own immutable file
  next to the segments.

The row is small and arrives with the normal record sync. The blob is
transferred separately and only when needed (see 6).

### 2. Visibility is the scope of the row

A table belongs to exactly one scope (ADR 0001, §4), so there is one document
table per scope. The user picks the visibility when filing a document; the
app offers only scopes the device can write.

| Visibility in the UI | Scope | Table | Examples |
|---|---|---|---|
| All officials | `members.core` | `documents_core` | Statutes, minutes, rules of procedure |
| Contact data | `members.contact` | `documents_contact` | Signed membership application |
| Bank data | `members.bank` | `documents_bank` | Scanned SEPA mandate |
| Finance | `finance` | `documents_finance` | Receipts for transactions, invoices |
| Inventory | `inventory` | `documents_inventory` | Purchase invoices, manuals |
| Board only | `admin` | `documents_admin` | Contracts, insurance policies |

Each table has the same columns, roughly: `id` (UUIDv7), `title`,
`file_name`, `folder` (display path text), `tags` (JSON array), optional
links, and the blob reference `blob_id`, `blob_epoch`, `blob_hash` (SHA-256 of
the complete blob file), `size_bytes`, `sha256` (of the plaintext) and
`media_type`, plus `updated_at` and `deleted_at`. The exact schema is settled
in the migration.

Encodings: `blob_hash` and `sha256` are written as `sha256:<b64>`, like every
other hash in the protocol ([§3](../sync-protocol.md#3-cryptographic-primitives)),
so one encoder and one validator serve all hashes. `blob_id` is the one
exception: it is lowercase hex because it is part of file names, and
base64url mixes upper and lower case, which collides on case-insensitive file
systems (Windows, macOS by default) and cloud clients.

Links:

- `members.core`, `members.contact`, `members.bank`, `finance` and
  `inventory` require read on `members.core` (sync protocol §4.1). Their
  document tables MAY have `member_id`; `documents_finance` also has
  `transaction_id`. Links point only to rows in the same scope or in
  `members.core`.
- `admin` requires read on nothing (§4.1, "Requires read on: –"), so a role
  can read `admin` without `members.core`. **`documents_admin` has no
  `member_id` and no other link.** A board document about a person names
  them in its title. This keeps §4.1 unchanged and avoids a reference the
  reader may not be able to resolve.

`documents_admin` is the first SQL table in the `admin` scope; step 1 adds it
to the table of §4.1. Writing it needs `rw` on `admin`, and `rw` on `admin`
makes a device an **admin device** that can sign ACL versions (§4.2). So
"Board only" documents can be filed only by admin devices. A role that
should read them but not administer the club gets `r` on `admin`. The UI
explains this when an admin edits roles.

The blob reference columns are always written together in one op. Since all
columns of an op share one `(clock_epoch, hlc, device_id)` tuple, per-field
last-writer-wins keeps them consistent: concurrent replacements never mix the
hash of one file with the id of another. A `blob_id` is referenced by exactly
one row; writers never reuse one, not even for a copy of a document. Readers
enforce this (rule 9 in 4), because a compromised device could otherwise
point its own row at another document's blob and then purge it.

**Changing the visibility (move).** A move needs `rw` on both scopes and
runs in this order:

1. Create a new row in the target scope with the content re-encrypted under
   the target scope's key as a new blob (new `blob_id`, fresh nonce prefix).
2. When the new blob is uploaded, write `purge: ["*"]` on the old row
   (see 9 for what a document purge keeps).
3. Delete the old blob file from the sync folder at once. The moving device
   applied the purge itself and knows the blob belongs to that row, so the
   safety conditions of 9 hold for this one blob. The deletion guard of 9
   (no other known row references the `blob_id`) applies here too.

A tombstone alone is not enough: the old blob would stay readable for the
retention period, and anyone who later gets the old scope receives its old
epochs (§9) and could open it, even though most devices never downloaded it.
Devices that already hold a plaintext copy delete it when they apply the
purge, but copies saved elsewhere, cloud versions and the cloud trash cannot
be recalled. The move dialog says so. Receipts in `documents_finance` can be
copied to another scope but not moved out while their retention runs (see 9).

### 3. Blob files in the sync folder

Path, added to the storage layout of sync protocol §6:

```
blobs/<scope>/<xx>/<blob_id>.blob
```

- `<blob_id>` is 32 lowercase hex characters (128 random bits from the OS
  CSPRNG); `<xx>` are its first two characters, so no folder grows too large
  for cloud clients. `<scope>` is one of the scope ids of §4.1.
- A blob is created once (`Create`, failing with `ErrExists`) and never
  modified. Replacing a file creates a new blob and updates the row.

File format:

```
magic       4 bytes   "OCB1"
hdr_len     4 bytes   big-endian uint32
header      hdr_len bytes, UTF-8 JSON
chunks      ciphertext chunks
```

- Header: `type: "blob"`, `club_id`, `scope`, `epoch`, `blob_id`, `schema`,
  `size` (plaintext bytes), `chunk_size` and a random 16-byte `nonce_prefix`
  (`b64`, §3). `schema` is the version of the blob header and is exactly `1`
  for `OCB1`; a later layout gets a new magic and a new value.
- **Blob key.** Blobs are not encrypted with `K(scope, epoch)` directly but
  with a subkey
  `K_blob = HKDF-SHA-256(ikm = K(scope, epoch), salt = empty, info = "ocm blob v1", 32 bytes)`.
  This separates blob ciphertext from segment ciphertext under the same scope
  key. `golang.org/x/crypto/hkdf` is already a dependency. The derivation is
  part of the cryptographic review (issue #130).
- **Chunks.** The plaintext is split into `n = max(1, ceil(size / chunk_size))`
  chunks. All chunks but the last have exactly `chunk_size` bytes; the last
  has the rest. An empty file is exactly one empty final chunk. Chunk `i` is
  `XChaCha20-Poly1305.Seal(key = K_blob, nonce = nonce_prefix || u64be(i),
  aad = header bytes || u64be(i) || final flag byte)`; the final flag is `1`
  for chunk `n - 1` and `0` otherwise. The index and the final flag in the
  associated data make reordered, dropped, appended or truncated chunks fail
  to open; the header in the associated data binds club, scope, epoch and id.
  This is the STREAM construction built from the primitive the protocol
  already uses ([§3](../sync-protocol.md#3-cryptographic-primitives)).
- The file length is fully determined:
  `8 + hdr_len + size + 16 * n`. A reader rejects any other length.
- No compression: PDFs and images are already compressed, and it removes the
  risk of decompression bombs.
- **No signature on the blob.** Authenticity comes from the signed segment:
  the document row commits to `blob_hash`, the SHA-256 of the complete blob
  file. A blob is used only through a row accepted under sync protocol §13.2,
  so a blob file nobody references, or one swapped in the folder, is never
  trusted.

**Reader checks, in this order.** A reader MUST reject the blob, before
decrypting anything, unless all of these hold:

1. The file length is at most the protocol maximum (see 5) plus overhead,
   checked before reading (see 6).
2. SHA-256 of the complete local copy equals the row's `blob_hash`.
3. `magic` is `"OCB1"`, `hdr_len` is at most 65,536 bytes (as §11.2), and the
   header is valid JSON with exactly the fields above.
4. `type` is `"blob"`; `club_id` equals the pinned club; `scope` and
   `blob_id` equal the path; `blob_id` and `epoch` equal the row's `blob_id`
   and `blob_epoch`; `schema` is exactly `1`; `size` equals the row's
   `size_bytes`; `chunk_size` is exactly 1,048,576 (1 MiB); `nonce_prefix`
   decodes to 16 bytes.
5. The file length equals `8 + hdr_len + size + 16 * n`.

Then it decrypts chunk by chunk and rejects the blob if any chunk fails to
open, the final flag sits anywhere but on chunk `n - 1`, or SHA-256 and
length of the plaintext differ from the row's `sha256` and `size_bytes`.

Key epochs work as for segments. A blob stays encrypted with the epoch it was
written in; devices receive all earlier epochs of a scope (§9), so a new
device can open old blobs. After a revocation, new blobs use the new epoch.
There is no re-encryption of old blobs.

### 4. Metadata from other devices is untrusted input

`blob_id`, `file_name`, `folder`, `tags`, `title` and `media_type` arrive in
ops from other devices. A signature proves who wrote them, not that they are
harmless.

- **Validation rule (added to sync protocol §13.2, rule 9).** For every op on
  a `documents_*` table:
  - The blob reference columns `blob_id`, `blob_epoch`, `blob_hash`,
    `size_bytes` and `sha256` are set **all together or not at all**. An op
    that sets only some of them is invalid. An op that creates a row (the row
    id is not yet known on this device) MUST set all of them.
  - When set, `blob_id` matches `^[0-9a-f]{32}$`, `blob_epoch` is a positive
    integer no higher than the scope's epoch in the segment's `acl_version`,
    `blob_hash` and `sha256` match `^sha256:[A-Za-z0-9_-]{43}$` (32 bytes,
    `b64` as §3), and `size_bytes` is between 0 and the protocol maximum.
  - **A `blob_id` belongs to one row.** The op is invalid if its `blob_id` is,
    or ever was, referenced on this device by a different row id, in any
    `documents_*` table and in any state (live, tombstoned or purged; a purge
    keeps `blob_id`, see 9). Each device keeps the map `blob_id → row id` for
    this, also for references that have ended. An op that sets the same
    `blob_id` again on the same row is allowed (retries, replays).
  - Text fields have length limits set in the migration.

  A segment with an op that fails any of this is **rejected** like a failure
  of rule 9. Admin devices show a rejection for a reused `blob_id` as a
  security warning naming the author device. Honest writers draw `blob_id`
  from 128 random bits and never collide; a compromised device that claims a
  `blob_id` first can block the honest row on some devices (the honest
  author's stream is quarantined there and visible, §20), but it can never
  make devices delete a blob that belongs to another row.
- **Paths come only from validated ids.** Local paths are built only from a
  validated `blob_id` (`documents/<blob_id>`) and opened through `os.Root` on
  the data directory, so no symlink or `..` can leave it. Transport paths are
  built only from a scope id of §4.1 and a validated `blob_id`.
- **`file_name` and `folder` are display-only.** They are never used to build
  a path, local or remote. Before display, and before being offered as the
  default name in "save as", they are sanitized: path separators (`/`, `\`),
  control characters and bidirectional override characters removed, Windows
  reserved names (`CON`, `PRN`, `AUX`, `NUL`, `COM1`–`COM9`, `LPT1`–`LPT9`)
  and trailing dots or spaces neutralised, length capped. `folder` is a
  `/`-separated label; each part is sanitized the same way.
- **`media_type` is a hint only.** It never sets a `Content-Type`; see 8.
- **HTTP downloads.** `Content-Disposition` carries the sanitized name only,
  as `filename="<ASCII fallback>"` plus `filename*=UTF-8''<percent-encoded>`,
  with quotes, CR and LF removed.
- **Restore** accepts only ZIP entries named exactly `documents/<blob_id>`
  with a valid `blob_id`, plus the database entry. Any other name, a
  directory or a symlink entry rejects the restore (no zip slip).

### 5. Size limit

- A **configurable limit** per device setting, default **20 MiB** per file,
  checked when a file is added. A club-wide setting in the `admin` scope can
  follow once club settings sync.
- A **protocol maximum of 100 MiB** per file, enforced by readers: a row or
  blob header with a larger `size`, or a blob file larger than its header
  implies, is rejected before download or before any allocation. The
  configurable limit cannot exceed it.

### 6. Lazy transfer, separate from record sync

**Upload queue.** It works like the segment outbox of §11.2 and §11.3:

- When a file is added, the device draws a `blob_id` and a fresh nonce prefix
  from the CSPRNG, encrypts the file and stores the complete ciphertext
  atomically as `outbox/blobs/<blob_id>.blob` in the data directory (see 7;
  temporary file, `fsync`, rename) **before** the row commits. The queue
  entry is local state and survives a crash. The ciphertext file is deleted
  only after the upload is confirmed (or the entry is discarded on
  re-encryption).
- The queue uploads a blob after the segment that carries its row. Applying
  segments never waits for a blob, and a pending upload never delays a
  segment.
- A retry uploads the identical bytes. On `ErrExists` the device compares
  the remote file's hash with its own: equal means an earlier attempt
  succeeded; different means it draws a new `blob_id` and nonce prefix,
  re-encrypts and writes an update op with the new reference.
- If the scope's epoch changes before the upload succeeds (revocation), the
  device re-encrypts under the new epoch the same way (new `blob_id`, fresh
  prefix, update op) and discards the old ciphertext.
- A nonce prefix is never reused. Re-encryption always means a new prefix and
  a new `blob_id`.
- On re-encryption the local plaintext moves with the reference: the device
  stores the new ciphertext, renames `documents/<old blob_id>` to
  `documents/<new blob_id>` and then commits the update op. A crash between
  rename and commit is repaired by the startup cleanup of 7, which matches
  files by `sha256` before quarantining them.

**Download.**

- Readers treat a missing blob as "not yet available" and retry; the UI shows
  the document with that state ("noch nicht verfügbar", with the author
  device).
- Default: a blob is downloaded when someone opens the document. A device
  setting "keep all documents available offline" prefetches all blobs of its
  readable scopes in the background.
- A blob whose hash does not match the row is **"corrupt or replaced"**, not
  "missing". The reader retries a few times (a cloud client may still be
  writing the file), then shows that state; admin devices show a security
  warning. It deletes nothing.

**Transport changes (implementation step 4).** Today `LocalFolder.Get` reads
a whole file without a limit and `Create` takes a `[]byte`. Blobs need a
streaming extension of the transport interface (§18.1):

- The size from `List` is checked against the row before reading. Reading
  stops at `8 + 65,536 + size_bytes + 16 * n` bytes.
- The download goes to a temporary file in `documents/.tmp/` (see 7), never
  into the sync folder or the system temp folder, and is hashed while it is
  written.
- Decryption reads exactly that hashed local copy, never the file in the sync
  folder again, so the checked bytes are the decrypted bytes (no TOCTOU).
- Plaintext goes to a temporary file in `documents/.tmp/` and becomes
  visible (renamed to `documents/<blob_id>`) only after the `sha256` and size
  checks pass; otherwise it is deleted. The ciphertext copy is deleted after
  decryption either way.
- Upload streams from the queued ciphertext file in `outbox/blobs/`.

**Transport.** Blobs travel only through the club's existing transport
([§18](../sync-protocol.md#18-transports)). There is no other network
traffic. In server mode (§19):

- `List` and `Get` under `blobs/<scope>/` return only scopes the device may
  read under the current ACL, like segments.
- `Create` under `blobs/<scope>/` requires `rw` on `<scope>` in the current
  ACL, a valid path, a header whose `club_id`, `scope` and `blob_id` match,
  and a size within the protocol maximum plus overhead.
- `Delete` under `blobs/<scope>/` requires `rw` on `<scope>` in the current
  ACL and a valid path (`blobs/<scope>/<xx>/<blob_id>.blob` with a scope id
  of §4.1, a valid `blob_id` and `<xx>` equal to its first two characters).
  A request marked as garbage collection additionally requires an admin
  device in the current ACL.
- The server only transports ciphertext and cannot decrypt rows. It cannot
  check whether a row references the blob, whether a purge happened or
  whether the retention period has passed, and it cannot tell a purge
  deletion from garbage collection except by the request's own marking.
  **Reference, purge and retention checks are client-side** (4 and 9). The
  server checks limit the damage to devices with `rw` on that scope, the
  same set that could delete the file from a plain shared folder.

### 7. Local storage

- Plaintext content lives in a `documents/` folder in the app data directory,
  next to the SQLite file, one file per blob id. It is not stored in SQLite
  (keeps the database and its WAL small).
- Files are named `documents/<blob_id>` **without extension**, so no file
  manager, thumbnailer or preview handler opens them. The folder has mode
  `0700` and the files `0600` (on Windows the data directory in the user
  profile already restricts access to the user). Where the platform allows,
  the folder is excluded from search indexing (macOS
  `.metadata_never_index`, Windows "not content indexed" attribute).
- There is no "open in external app" through temporary copies. A user who
  wants the file outside the app uses "save as" and picks the place.
- Like the database, the files are plaintext on disk, as decided in ADR 0001
  (§5, "At rest"); the setup's recommendation of OS disk encryption covers
  them. **No separate local encryption with a key from the OS keystore in
  v1:** the database next to it holds member, bank and finance data of the
  same sensitivity in plaintext, so encrypting only documents would not
  protect against an attacker with access to the data directory. It is
  revisited together with database encryption. The app MUST refuse a data
  directory inside the sync folder.
- **Fixed locations in the data directory.** All folders have mode `0700`,
  all files `0600`, all are opened through the same `os.Root`:

  | Path | Content |
  |---|---|
  | `documents/<blob_id>` | Plaintext of a document |
  | `documents/.tmp/` | Plaintext temp files, downloaded ciphertext copies, backup and restore staging |
  | `documents/.orphaned/` | Quarantined plaintext without a row |
  | `outbox/blobs/<blob_id>.blob` | Ciphertext queued for upload (see 6) |

  Nothing goes to the system temp folder or the sync folder.
- Write order: write to a temporary file in `documents/.tmp/`, `fsync`,
  rename into place, then commit the row.
- **Startup cleanup**, before sync starts:
  1. `documents/.tmp/` is emptied. Everything in it is either a partial
     download, which is fetched again, or an unfinished write whose row was
     never committed.
  2. Files in `outbox/blobs/` are never treated as orphans. An entry whose
     row was never committed (crash before the commit) is deleted; every
     other entry stays queued.
  3. A file directly in `documents/` without a row is first matched by its
     `sha256` against rows whose local copy is missing; on a match it is
     renamed to that row's `blob_id` (this repairs a crash during
     re-encryption, see 6). Only files that still match no row are moved to
     `documents/.orphaned/`, not deleted. They are deleted after 90 days or
     when the user confirms in the settings. Restoring an older database
     therefore never deletes documents; a later restore that knows the rows
     gets them back.
- **Backup.** The backup ZIP can include the `documents/` folder next to the
  database; restore checks each file against its row's `sha256` and the
  rules of 4. The user can protect a backup with a password (age with a
  scrypt recipient; `filippo.io/age` is already a dependency); the dialog
  recommends it when documents are included. Backup and restore stage files
  only in `documents/.tmp/`, never in the system temp folder or the sync
  folder. Both stream; restore enforces a limit per entry (protocol maximum),
  on the total size and on the number of entries (implementation step 3).
- Documents work in local mode too. When a club is created, the blobs of all
  existing documents are queued for upload along with the initial snapshots
  (sync protocol §15.4).

### 8. Preview

- Preview only for an allowlist of types (PDF, PNG, JPEG, WebP), recognised
  from the file content, not from the name or the `media_type` column. Other
  types can only be saved.
- **Access.** The API authenticates with a bearer JWT, which `img` and
  `iframe` cannot send. For a preview the frontend asks the API (with JWT)
  for a **capability URL**: a random 256-bit token bound to the session and
  the document, valid for 60 seconds and for one request. The backend keeps
  tokens in memory only and never logs them.
- **Response.** A fixed `Content-Type` from the sniffed allowlist,
  `X-Content-Type-Options: nosniff`, `Cache-Control: no-store`, and
  `Content-Security-Policy: sandbox; default-src 'none'` for images. For PDFs
  the policy is as tight as the platform's PDF viewer allows, never with
  scripts from the document; if a platform needs more, PDFs there are
  "save as" only. The content never runs as part of the app's origin.
- No `blob:` URLs for PDFs: a `blob:` URL created by the app would run in the
  app's origin.
- If a PDF preview needs a library (e.g. pdf.js) because a platform's webview
  cannot show PDFs, that library gets its own ADR.
- **Founder task.** The Tauri CSP in `src-tauri/tauri.conf.json` (a rule
  file agents do not change) must allow the preview: `frame-src` and `img-src`
  gain `http://localhost:3001`, nothing else, and no `blob:`. The PR of
  implementation step 6 states the exact change.

### 9. Deletion, erasure and garbage collection

- Deleting a document tombstones the row (`deleted_at`). The blob stays, so a
  restore works.
- **Retention.** 90 days by default. For `documents_finance`
  **10 years** (conservative; § 147 AO: books 10, booking vouchers 8 years);
  the UI warns before a receipt is deleted. A restored row whose blob is gone
  shows the document as "Datei nicht mehr vorhanden".

**Garbage collection** deletes files from the shared folder and MUST be at
least as careful as compaction ([§15.2](../sync-protocol.md#152-compaction)).
A device collects garbage under `blobs/<scope>/` only if all of these hold:

1. It is an active admin device (`rw` on `admin`) in the newest unambiguous
   ACL, **and** it has `rw` on `<scope>` there (it holds the scope's current
   key; `rw` is also what the server requires for a delete, see 6). An admin
   without access to e.g. `members.bank` (allowed by §8.2), or with only
   `r` on it, never collects `blobs/members.bank/`.
2. No stream of `<scope>` is `waiting` or `quarantined` on this device
   (§20), and it has applied every segment of `<scope>` it can see. A waiting
   stream may hold rows that reference blobs the device does not know yet.
3. The blob is **known**: the device has applied an op that referenced it.
   Each device records, per blob id, when it first saw a reference and when
   the reference ended (replacement, tombstone or purge).
4. No live row references it, and the reference ended longer ago than the
   retention period of its table.
5. Exactly one known row ever referenced the `blob_id` (rule 9 in 4 makes a
   second one invalid, so this holds unless local state is damaged; if it
   does not hold, the blob is never deleted automatically).

A blob file with **no known referencing row** (for example uploaded before
its segment arrived, referenced from a stream that waits, or replaced before
a snapshot this device loaded) is never deleted automatically. Admin
devices list such files under "unreferenced files" with size and age; the
admin can delete one manually only after the retention period, counted from
when this device first saw the file, has passed (10 years under
`blobs/finance/`).

**Erasure.** A `purge` op on a document row (§15.3) erases its metadata and
makes every device delete its local copy at once.

- A document purge keeps `blob_id` and `blob_epoch` (random, not personal
  data) next to the row id and tombstone, so the blob can still be found.
  Step 1 adds this exception to §15.3. `blob_hash`, `sha256`, `size_bytes`
  and all other columns are erased.
- The purging device deletes the blob file immediately, independent of the
  90-day retention. Every device with `rw` on the scope that applies the
  purge also deletes it if it is still there; deleting a missing file is not
  an error.
- **Deletion guard.** A device deletes a blob file because of a purge (or a
  move, see 2) only if the purged row is the only row it has ever seen
  reference that `blob_id` (rule 9 in 4). If any other known row, live,
  tombstoned or purged, references it, the device deletes nothing and admin
  devices show a security warning.
- **Receipts.** For `documents_finance` the retention of § 147 AO takes
  precedence, as in §15.3: a purge there erases the metadata and the local
  plaintext copies, but **no device deletes the blob file on purge**. It
  stays encrypted in the folder and is removed only by garbage collection
  once its retention has passed (condition 4). The UI warns before a receipt
  is purged.
- The same limits as §15.3 apply (cloud trash, versions, backups, offline
  devices); the user documentation says so.
- Local copies of tombstoned documents are kept for the same retention as
  the blob, then removed.
- Deleting blob files is added to the list of allowed deletions in sync
  protocol §6 (compaction, join requests, invite markers), limited to the
  cases above and the move of 2.

### 10. Versioning and old devices

- No new protocol version. Blob files are a new, additive file type: protocol
  version 1 readers already MUST ignore files whose names do not match a known
  pattern (§6), so `blobs/…` is invisible to them.
- The new tables raise the sync schema version (`segment.SchemaVersion`, §16)
  by one. The step registers an identity upcaster: adding tables changes no
  existing op, so ops of the old version are applied unchanged, and the
  chain of upcasters stays complete. An old device that meets a segment with the
  newer schema lets that stream wait and asks the user to update (§13.2 rule
  10). It keeps working with its local data and loses nothing; it applies the
  waiting segments after the update.
- Because a device writes all its segments with its own schema version, an
  old device stops applying every stream of an updated device, not only its
  documents. The release notes ask clubs to update all devices together;
  admins can set `min_schema` in the ACL (§16).
- Scopes and roles do not change. Adding a new scope for documents would
  change the ACL format, and old devices validate ACLs strictly (§8.2); that
  is why visibility reuses the existing scopes.

### 11. No new dependency

Everything above uses what the server already has: Go's standard library
(including `os.Root`), `golang.org/x/crypto/chacha20poly1305` and
`golang.org/x/crypto/hkdf`, `filippo.io/age` for password-protected backups,
and the existing transport. The frontend shows images and, where the webview
can, PDFs without a library.

## Consequences

**Positive**
- Record sync stays fast. A large scan never delays a member change or a
  transaction.
- Documents get the same cryptographic visibility as the data they belong to.
  A coach cannot read a SEPA mandate, even with full access to the folder.
- Old app versions ignore blob files and wait on newer segments instead of
  misreading them; nothing is lost.
- Devices download only what they open, which matters for cloud folders with
  "files on demand".

**Negative / risks**
- The storage provider sees the number, approximate sizes and timing of blobs
  per scope. Sizes are not padded in v1, in line with the non-goals of sync
  protocol §1.
- **Access patterns leak with lazy download.** A provider or anyone who can
  watch the folder's download activity (e.g. "files on demand" logs) sees
  which blob a device fetched and when, for example that the treasurer opened
  one receipt right after a certain transaction. The setting "keep all
  documents available offline" fetches every blob of the readable scopes and
  hides this. Step 1 adds the leak and the mitigation to §21.
- Blob encryption is a new use of the primitives (chunked AEAD with an HKDF
  subkey). It needs tests for truncation, reordering, swapped and appended
  chunks, empty files, swapped headers and header/row mismatches, and is part
  of the cryptographic review (issue #130).
- A blob whose author device dies before uploading it stays missing for
  everyone. The UI must show this, not hide it.
- Garbage collection deletes files from the shared folder. The conditions of
  9 make it conservative: unknown blobs stay until an admin deletes them by
  hand, so the folder can keep some dead files.
- "Board only" documents can be written only by admin devices, because `rw`
  on `admin` is the right to sign ACL versions.
- The backup grows with the documents. The current backup builds the ZIP in
  memory; it must stream before documents ship.
- Mixed versions stop syncing between old and new devices until everyone
  updates.
- The preview needs a change to the Tauri CSP, which only the founder makes
  (see 8).

## Founder tasks

- `src-tauri/tauri.conf.json`: add `http://localhost:3001` to `frame-src` and
  `img-src` of the CSP (both the production and the development block), and
  nothing else; no `blob:`. Needed before implementation step 6 ships the
  preview.

## Implementation order

Each step is its own PR. Steps 1 to 5 touch sync or crypto and get the
`security-reviewer`.

1. Spell out in `docs/sync-protocol.md`: the blob file, path pattern, HKDF
   subkey, reader checks and chunk rules (new section); `blobs/` in §6 and
   blob deletion in its list of allowed deletions; `documents_*` tables in
   §4.1 (`documents_admin` as the first SQL table of `admin`); the op
   validation rule of 4 in §13.2 (all-or-none blob reference, one row per
   `blob_id`); the document purge exception, the deletion guard and the
   receipt retention in §15.3;
   **the garbage-collection conditions of 9** (admin device that can read the
   scope, no waiting or quarantined stream, only known blobs after
   retention, unknown blobs never automatically); the access-pattern leak in
   §21.
2. Blob format in Go: HKDF subkey, encrypt and decrypt in chunks, header
   validation against row and path, chunk count and final flag, hash checks,
   limits, tests for tampering, truncation and empty files.
3. Local document store: `documents_finance` migration, files in the data
   directory through `os.Root`, name sanitizing, permissions and index
   exclusion, the fixed folders of 7 and the startup cleanup (empty
   `documents/.tmp/`, keep the upload queue, match by `sha256`, then
   quarantine), store and API, backup and restore with
   documents (streaming, limits, entry-name checks, optional age password),
   raised sync schema version.
4. Blob transfer in the sync engine: streaming transport extension (size
   check before read, read limit, download to the data directory, decrypt the
   hashed copy, plaintext visible only after checks), upload queue with
   atomic ciphertext and identical retries, lazy download, offline prefetch
   setting, server-mode checks for `List`, `Get`, `Create` and `Delete`.
5. Garbage collection, erasure and moving between scopes.
6. UI: receipts in the transaction form (file picker, drag and drop),
   preview with capability URLs and response headers, size limit setting;
   user guide. Needs the founder's CSP change.
7. Document store for the other scopes: folders, tags, links to members,
   visibility choice, moving between scopes.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| File content inside ops and segments | Large segments block record sync; every version stays in history and snapshots; every device downloads everything |
| One `documents` table with a per-row scope | Breaks the rule that a table belongs to one scope; the segment check "op targets a table of `scope`" (§13.2) could no longer be enforced by table |
| A new `documents` scope | Changes the ACL format and roles; old devices reject ACLs with unknown scopes. Visibility per document would still need several keys |
| Plaintext files in a subfolder of the sync folder | The provider and anyone with folder access could read them |
| Content addressing by plaintext hash | The provider could confirm that a known document (e.g. a public form) is stored; random ids reveal nothing |
| Signing each blob | Ed25519 needs the whole message in memory or a pre-hash variant; the hash commitment in the signed row authenticates the blob without a second mechanism |
| Files as BLOBs in SQLite | Bloats the database and WAL, slows `VACUUM INTO` backups and every query that touches the page cache |
| age file encryption for blobs | age wraps a per-file key for recipients; with symmetric scope keys it would need a scrypt passphrase recipient or a custom recipient, more machinery than the chunked AEAD |
| Moving a document by tombstone only | The old blob stays readable for the retention period to anyone who later gets the old scope |
| `member_id` in `documents_admin` | `admin` does not require read on `members.core`, so the link could not always be resolved |
| Separate local encryption of `documents/` | The database beside it holds data of the same sensitivity in plaintext; revisited together with database encryption |
| Garbage-collecting every blob without a live row | Deletes blobs whose rows the device has not seen yet (waiting streams, missing scope key, blob before segment) |
| Photos from a phone camera | The app is desktop only (`LEITLINIE.md`); a phone companion or upload URL would be a new network path |
