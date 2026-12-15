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
hash of one file with the id of another. A `blob_id` belongs to exactly one
row; writers never reuse one, not even for a copy of a document. This is not
enforced by rejecting ops (that would depend on arrival order, see 4) but
cryptographically: the blob header carries `row_ref`, a keyed reference to
the table and row id, inside the associated data (3). A row that points at
another row's blob can never open it, and no device deletes a blob for a row
its header does not name (9).

**Changing the visibility (move).** A move needs `rw` on both scopes and
runs in this order:

1. Create a new row in the target scope with the content re-encrypted under
   the target scope's key as a new blob (new `blob_id`, fresh nonce prefix).
2. When the new blob is uploaded, write `purge: ["*"]` on the old row
   (see 9 for what a document purge keeps).
3. Delete the old blob file from the sync folder at once, after the deletion
   check of 9 (the header's `row_ref` names the old row). The moving device
   applied the purge itself, so the other conditions of 9 hold for this one
   blob. In server mode a blob under `blobs/finance/` can only be deleted by
   an admin device (6); if the moving device is none, the old receipt blob
   stays until garbage collection.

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

- Header: `type: "blob"`, `club_id`, `scope`, `epoch`, `blob_id`, `row_ref`,
  `schema`, `size` (plaintext bytes), `chunk_size` and a random 16-byte
  `nonce_prefix` (`b64`, §3). `schema` is the version of the blob header and
  is exactly `1` for `OCB1`; a later layout gets a new magic and a new value.
- **Row binding.** `row_ref` binds the blob to the one row it was written
  for:
  `K_ref = HKDF-SHA-256(ikm = K(scope, epoch), salt = empty, info = "ocm blob ref v1", 32 bytes)`,
  `row_ref = b64(HMAC-SHA-256(K_ref, table || 0x00 || row_id || 0x00 || blob_id))`,
  with `table` the document table name, `row_id` the row's UUID in its
  canonical lowercase text form and `blob_id` the hex id, all ASCII. The
  field is mandatory. Because the header is part of every chunk's associated
  data, nobody without the scope key can change it without breaking the
  blob. The row id is not written in clear: it would link all versions of a
  document for the storage provider and reveal the row's creation time
  (UUIDv7). With `blob_id` in the message, two blobs of the same row have
  unrelated `row_ref` values. Checking it needs `K(scope, epoch)`, which every
  device that reads or deletes the blob holds.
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
  to open; the header in the associated data binds club, scope, epoch, id
  and row (`row_ref`).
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
   and `blob_epoch`; `row_ref` equals the value computed for this row's
   table and id (constant-time comparison); `schema` is exactly `1`; `size`
   equals the row's `size_bytes`; `chunk_size` is exactly 1,048,576 (1 MiB);
   `nonce_prefix` decodes to 16 bytes.
5. The file length equals `8 + hdr_len + size + 16 * n`.

A row that points at a blob written for another row fails check 4 (or
already check 2), on every device and in any order of arrival. The UI shows
that document as "corrupt or replaced" (6).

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
    that sets only some of them is invalid.
  - When set, `blob_id` matches `^[0-9a-f]{32}$`, `blob_epoch` is a positive
    integer no higher than the scope's epoch in the segment's `acl_version`,
    `blob_hash` and `sha256` match `^sha256:[A-Za-z0-9_-]{43}$` (32 bytes,
    `b64` as §3), and `size_bytes` is between 0 and the protocol maximum.
  - Text fields have length limits set in the migration.

  A segment with an op that fails any of this is **rejected** like a failure
  of rule 9. Every check depends only on the op itself and on the segment's
  `acl_version` in the accepted ACL chain, never on which other segments or
  rows this device already has. So the set of accepted segments stays the
  same in any order of arrival, as §13.2 requires. For the same reason the
  rule does not require a "creating" op to set the blob reference: whether a
  row is new depends on arrival order. A row whose blob reference has not
  arrived yet is shown as "noch nicht verfügbar", like a missing blob (6).
- **A reused `blob_id` is marked, not rejected.** Writers never reuse a
  `blob_id`, so two row ids with the same `blob_id` mean a bug or a
  compromised device. A device that applies an op setting a `blob_id` it
  already knows for a different row id (from ops it applied or rows of
  snapshots it loaded, in any `documents_*` table and any state; a purge
  keeps `blob_id`, see 9) records that op in local state (§20) as a shared
  reference. The segment is accepted and applied normally, and the stream is
  not quarantined. The device never deletes that `blob_id` automatically,
  and admin devices show a security warning naming the author device. The
  mark is local and can differ between devices (a device that joined from a
  snapshot does not know references that were replaced before it); it only
  ever makes a device more careful, never changes the synced state.

  What protects the other row is the row binding (3), not the mark: a row
  pointing at another row's blob cannot open it (check 4), and a purge or
  garbage collection deletes a blob only if its header names the row whose
  reference ends (9). Both decisions depend only on the immutable blob file
  and the row, so all devices decide the same in any order. This keeps honest
  devices from being tricked into deleting another row's blob. It does not
  stop a compromised device with write access to the folder from deleting
  files itself: in folder mode anyone with write access to the folder can do
  that, and in server mode any device with `rw` on the scope (under
  `blobs/finance/` only admin devices, see 6). That limit is the same as for
  segments.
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
  entry is a row in a local table (§20) and commits in the same SQLite
  transaction as the op that references the blob, so a queue entry exists
  exactly when its reference is committed. The ciphertext file is deleted
  only after the upload is confirmed (the entry is then marked uploaded) or
  after the entry was discarded in a committed transaction.
- The queue uploads a blob after the segment that carries its row. Applying
  segments never waits for a blob, and a pending upload never delays a
  segment.
- A retry uploads the identical bytes. On `ErrExists` the device compares
  the remote file's hash with its own: equal means an earlier attempt
  succeeded; different means it draws a new `blob_id` and nonce prefix,
  re-encrypts and writes an update op with the new reference (in the order
  below).
- If the scope's epoch changes before the upload succeeds (revocation), the
  device re-encrypts under the new epoch the same way (new `blob_id`, fresh
  prefix, update op).
- A nonce prefix is never reused. Re-encryption always means a new prefix and
  a new `blob_id`.
- **Re-encryption order.** The old ciphertext is the only copy outside the
  device until the new one exists, so it is discarded last:
  1. Encrypt the local plaintext into `outbox/blobs/<new blob_id>.blob`
     (temporary file, `fsync`, rename).
  2. Rename `documents/<old blob_id>` to `documents/<new blob_id>`.
  3. In one SQLite transaction: write the update op with the new reference,
     add the new queue entry and discard the old one.
  4. Only after that commit, delete `outbox/blobs/<old blob_id>.blob`.

  A crash before step 3 leaves the old entry queued with its ciphertext; the
  new ciphertext has no queue entry and is removed at startup (7), and the
  renamed plaintext is matched back by `sha256`. A crash after step 3 leaves
  an old ciphertext without a queue entry, which startup removes. Nothing
  that is still needed is ever deleted.
- **Startup re-enqueue.** At startup, after the cleanup of 7, the device looks
  at every row whose current blob reference it wrote itself (the field clock
  of `blob_id` names its own `device_id`). If that blob is neither marked
  uploaded nor queued with its ciphertext file present (local state damaged,
  or an older backup restored), and the local plaintext exists and matches
  the row's `sha256` and `size_bytes`, the device re-encrypts it as above
  (new `blob_id`, fresh prefix, update op, new queue entry). It never
  re-uploads under the old `blob_id`. Without a matching plaintext the
  document stays "noch nicht verfügbar" for everyone (see the risks).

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
- `Delete` under `blobs/finance/` additionally requires, always, an
  **admin device** (`rw` on `admin`) with `rw` on `finance` in the current
  ACL. Receipts are never deleted on purge (9), so garbage collection by an
  admin device is the only legitimate reason to delete one. There is no
  "garbage collection" marking in the request: the client could set it
  freely, so it would protect nothing.
- The server only transports ciphertext and cannot decrypt rows. It cannot
  check whether a row references the blob, whether a purge happened or
  whether the retention period has passed. **Reference, purge, row binding
  and retention checks are client-side** (4 and 9). The server checks limit
  deletion to devices with `rw` on that scope, and receipts to admin devices
  among them, a smaller set than a plain shared folder, where anyone with
  write access to the folder can delete files.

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
  2. Files in `outbox/blobs/` are never treated as plaintext orphans. A file
     without a queue entry (its op was never committed, or its entry was
     discarded in a committed re-encryption, see 6) is deleted; every file
     with an entry stays queued. A queue entry whose file is missing is
     dropped, and the startup re-enqueue of 6 covers its row.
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
  for a **capability URL**: a random 256-bit token bound to the document,
  valid for 60 seconds and for one request. Only an API request with a
  valid JWT can mint one; the preview request itself carries no JWT, so the
  token is not tied to a session. The backend keeps tokens in memory only
  and never logs them.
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
- **Embedding.** PDFs are shown only in an `iframe`, never with `embed` or
  `object`: the app's CSP sets `object-src 'none'`, and it stays that way.
  Images use `img`.
- **Founder task.** The Tauri CSP in `src-tauri/tauri.conf.json` (a rule
  file agents do not change) must allow the preview. Today both `csp` and
  `devCsp` have no `frame-src`, so frames fall back to `default-src 'self'`
  and the preview would be blocked. The change, in both blocks: add
  `"frame-src": "'self' http://localhost:3001"` and extend `img-src` to
  `"'self' data: http://localhost:3001"`. Nothing else changes; no `blob:`,
  and `object-src` stays `'none'`.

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
3. The blob is **known**: the device has applied an op, or loaded a snapshot
   row, that referenced it. Each device records, per blob id, the table, row
   id and `blob_epoch`, when it first saw the reference and the HLC of the
   op that ended it (replacement, tombstone or purge).
4. No live row references it, and the reference ended longer ago than the
   retention period of its table, counted from the physical time of that
   HLC.
5. The `blob_id` is not marked as a shared reference on this device (4).
6. The **deletion check** below passes for the row whose reference ended.

**Deletion check.** Before any deletion of a blob file (purge, move,
garbage collection), the device reads only the first `8 + hdr_len` bytes of
the file (with `hdr_len` at most 65,536; nothing else is downloaded or
decrypted) and deletes the file only if `magic`, header format, `club_id`,
`scope` and `blob_id` (against the path) and `epoch` (against the
`blob_epoch` of the reference) are valid, and `row_ref` equals the value
computed for the table and row whose reference ends (see 3). On any
mismatch it deletes nothing, keeps the file as "corrupt or replaced" and
admin devices show a security warning.

The decision depends only on the immutable file and the row, so every device
decides the same in any order of arrival. The header is not authenticated by
this check (that needs a chunk to open), and it does not have to be: a valid
blob of another row always carries that row's `row_ref`, which only a holder
of the scope key could change, and only by rewriting the file, which already
destroys that blob. Whoever can write the file could delete it directly. A
forged header can therefore only make devices keep a file, never make them
delete another row's valid blob.

`blob_hash` is not part of the check, and a purge erases it (see below).
Hashing the whole file would force every deleting device to download up to
100 MiB, and it would add no protection for other rows: a file whose header
names the purged row is never another row's valid blob, because that row's
readers reject it in check 4 of 3.

A blob file with **no known referencing row** (for example uploaded before
its segment arrived, referenced from a stream that waits, or replaced before
a snapshot this device loaded; snapshots hold only the current reference of
each row) is never deleted automatically. Admin devices list such files
under "unreferenced files" with size and age; the admin can delete one
manually only after the retention period, counted from when this device
first saw the file, has passed (10 years under `blobs/finance/`).

**Erasure.** A `purge` op on a document row (§15.3) erases its metadata and
makes every device delete its local copy at once.

- A document purge keeps `blob_id` and `blob_epoch` (random, not personal
  data) next to the row id, tombstone and field clocks, so the blob can still
  be found and its `row_ref` computed. Step 1 adds this exception to §15.3.
  `blob_hash`, `sha256` (a plaintext hash could confirm a known document),
  `size_bytes` and all other columns are erased.
- **Which blobs a purge ends.** A purge ends every reference of the row that
  is older than the purge op by `(clock_epoch, hlc, device_id)`: the current
  one and the ended ones the device knows. A reference set by a newer op is
  not ended (it survives, as in §14.1). So a device that applied a concurrent
  newer replacement before the purge and one that applied it after delete the
  same files.
- The purging device deletes the ended blob files immediately, independent
  of the 90-day retention. Every device with `rw` on the scope that applies
  the purge also deletes them if they are still there; deleting a missing
  file is not an error. Each deletion first passes the deletion check above,
  and a `blob_id` marked as a shared reference (4) is never deleted
  automatically. A device that joined from a snapshot may not know ended
  references; it deletes less, and another device or the manual list covers
  the rest.
- **Receipts.** For `documents_finance` the retention of § 147 AO takes
  precedence, as in §15.3: a purge there erases the metadata and the local
  plaintext copies, but **no device deletes the blob file on purge**. It
  stays encrypted in the folder and is removed only by garbage collection
  once its retention has passed (condition 4). In server mode the server
  backs this up: only admin devices may delete under `blobs/finance/` (6).
  The UI warns before a receipt is purged.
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
(including `os.Root` and `crypto/hmac`), `golang.org/x/crypto/chacha20poly1305` and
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
- Blob encryption is a new use of the primitives (chunked AEAD with HKDF
  subkeys and an HMAC row binding). It needs tests for truncation,
  reordering, swapped and appended chunks, empty files, swapped headers,
  header/row mismatches and blobs referenced by a foreign row, and is part
  of the cryptographic review (issue #130).
- A compromised device can still point its rows at other rows' blobs. Those
  rows show "corrupt or replaced" and admins get a warning; the honest row
  and its blob stay intact on every device.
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

- `src-tauri/tauri.conf.json`, in both `csp` and `devCsp`: add
  `"frame-src": "'self' http://localhost:3001"` (the directive does not exist
  yet) and change `img-src` to `"'self' data: http://localhost:3001"`.
  Nothing else; no `blob:`, `object-src` stays `'none'`. Needed before
  implementation step 6 ships the preview.

## Implementation order

Each step is its own PR. Steps 1 to 5 touch sync or crypto and get the
`security-reviewer`.

1. Spell out in `docs/sync-protocol.md`: the blob file, path pattern, HKDF
   subkeys (`K_blob`, `K_ref`), the row binding `row_ref`, reader checks and
   chunk rules (new section); `blobs/` in §6 and blob deletion in its list of
   allowed deletions; `documents_*` tables in §4.1 (`documents_admin` as the
   first SQL table of `admin`); the op validation rule of 4 in §13.2
   (all-or-none blob reference and formats only, nothing that depends on
   other rows, so order independence holds); the shared-reference mark as
   local state in §20; the document purge exception (keeps `blob_id` and
   `blob_epoch`), which references a purge ends, the header-only deletion
   check and the receipt retention in §15.3;
   **the garbage-collection conditions of 9** (admin device with `rw` on the
   scope, no waiting or quarantined stream, only known blobs after
   retention, no shared reference, deletion check passed, unknown blobs never
   automatically); the server `Delete` rule for `blobs/finance/` in §19; the
   access-pattern leak in §21.
2. Blob format in Go: HKDF subkeys, `row_ref`, encrypt and decrypt in
   chunks, header validation against row and path, the header-only deletion
   check, chunk count and final flag, hash checks, limits, tests for
   tampering, truncation, empty files and a row pointing at another row's
   blob.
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
   atomic ciphertext and identical retries, the re-encryption order and the
   startup re-enqueue of 6, lazy download, offline prefetch setting,
   server-mode checks for `List`, `Get`, `Create` and `Delete` (`rw` on the
   scope; under `blobs/finance/` always an admin device).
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
| Rejecting a segment whose op reuses a known `blob_id` | Depends on which rows a device already knows, so devices would accept different segment sets depending on arrival order (breaks §13.2); a compromised device could get honest streams quarantined |
| Row id and table in clear in the blob header | Links all versions of a document for the storage provider and reveals the row's creation time (UUIDv7); the keyed `row_ref` binds just as well |
| Whole-file `blob_hash` check before deleting | Forces a download of up to 100 MiB per deletion and adds no protection for other rows beyond the header's `row_ref` |
| A "garbage collection" flag on server `Delete` requests | The client sets it freely; it protects nothing |
| Garbage-collecting every blob without a live row | Deletes blobs whose rows the device has not seen yet (waiting streams, missing scope key, blob before segment) |
| Photos from a phone camera | The app is desktop only (`LEITLINIE.md`); a phone companion or upload URL would be a new network path |
