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

## Decision

### 1. Records and file contents are separate

A document is two things:

- a **document row** in a synced SQL table. It carries the metadata and a
  reference to the content, and syncs through ordinary ops and segments like
  every other row;
- a **blob**: the file content, encrypted, stored as its own immutable file
  next to the segments.

The row is small and arrives with the normal record sync. The blob is
transferred separately and only when needed (see 5).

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
`file_name`, `folder` (path text), `tags` (JSON array), optional links
(`member_id`; `transaction_id` in `documents_finance` only), and the blob
reference `blob_id`, `blob_epoch`, `blob_hash` (SHA-256 of the complete blob
file), `size_bytes`, `sha256` (of the plaintext) and `media_type`, plus
`updated_at` and `deleted_at`. Links point only to rows in the same scope or
in `members.core`, which every scope already requires (sync protocol §4.1).
The exact schema is settled in the migration.

The blob reference columns are always written together in one op. Since all
columns of an op share one `(clock_epoch, hlc, device_id)` tuple, per-field
last-writer-wins keeps them consistent: concurrent replacements never mix the
hash of one file with the id of another.

Changing the visibility of a document means copying it into the other scope:
a new row there, the content re-encrypted with that scope's key as a new
blob, then a tombstone on the old row. Devices that could read the old scope
have seen the file; as with revocation, that cannot be undone.

### 3. Blob files in the sync folder

Path, added to the storage layout of sync protocol §6:

```
blobs/<scope>/<xx>/<blob_id>.blob
```

- `<blob_id>` is 32 lowercase hex characters (128 random bits from the OS
  CSPRNG); `<xx>` are its first two characters, so no folder grows too large
  for cloud clients.
- A blob is created once (`Create`, failing with `ErrExists`) and never
  modified. Replacing a file creates a new blob and updates the row.
- If the path already exists with a different hash, the writer picks a new
  `blob_id` and writes an update op with the new reference.

File format:

```
magic       4 bytes   "OCB1"
hdr_len     4 bytes   big-endian uint32
header      hdr_len bytes, UTF-8 JSON
chunks      ciphertext chunks
```

- Header: `type: "blob"`, `club_id`, `scope`, `epoch`, `blob_id`, `schema`,
  `size` (plaintext bytes), `chunk_size` (1 MiB) and a random 16-byte
  `nonce_prefix`.
- The plaintext is split into chunks of `chunk_size` bytes. Chunk `i` is
  `XChaCha20-Poly1305.Seal(key = K(scope, epoch), nonce = nonce_prefix || u64be(i),
  aad = header bytes || u64be(i) || final flag byte)`. The index and the final
  flag in the associated data make reordered, dropped or truncated chunks fail
  to open; the header in the associated data binds club, scope, epoch and id.
  This is the STREAM construction built from the primitive the protocol
  already uses ([§3](../sync-protocol.md#3-cryptographic-primitives)).
- No compression: PDFs and images are already compressed, and it removes the
  risk of decompression bombs.
- **No signature on the blob.** Authenticity comes from the signed segment:
  the document row commits to `blob_hash`, the SHA-256 of the complete blob
  file. A reader MUST verify that hash before decrypting anything, and MUST
  verify `sha256` and `size_bytes` of the plaintext after decrypting. A blob
  is used only through a row accepted under sync protocol §13.2, so a blob
  file nobody references, or one swapped in the folder, is never trusted.

Chunking keeps memory bounded: the reader downloads to a temporary file,
hashes it in a stream, then decrypts chunk by chunk.

Key epochs work as for segments. A blob stays encrypted with the epoch it was
written in; devices receive all earlier epochs of a scope (§9), so a new
device can open old blobs. After a revocation, new blobs use the new epoch.
There is no re-encryption of old blobs.

### 4. Size limit

- A **configurable limit** per device setting, default **20 MiB** per file,
  checked when a file is added. A club-wide setting in the `admin` scope can
  follow once club settings sync.
- A **protocol maximum of 100 MiB** per file, enforced by readers: a row or
  blob header with a larger `size`, or a blob file larger than its header
  implies, is rejected before download or before any allocation. The
  configurable limit cannot exceed it.

### 5. Lazy transfer, separate from record sync

- Blob uploads and downloads run in their own queue, separate from flushing
  and pulling segments. Applying segments never waits for a blob, and a
  pending upload never delays a segment.
- A writer MAY upload the segment with a row before the blob it references.
  Readers treat a missing blob as "not yet available" and retry; the UI shows
  the document with that state ("noch nicht verfügbar", with the author
  device).
- Default: a blob is downloaded when someone opens the document. A device
  setting "keep all documents available offline" prefetches all blobs of its
  readable scopes in the background.
- Blobs travel only through the club's existing transport
  ([§18](../sync-protocol.md#18-transports)). There is no other network
  traffic. In server mode the server serves blobs only for scopes the device
  may read, like segments.

### 6. Local storage

- Plaintext content lives in a `documents/` folder in the app data directory,
  next to the SQLite file, one file per blob id. It is not stored in SQLite
  (keeps the database and its WAL small).
- Like the database, it is plaintext on disk, as decided in ADR 0001 (§5,
  "At rest"); the setup's recommendation of OS disk encryption covers it. The
  app MUST refuse a data directory inside the sync folder.
- Write order: write to a temporary file, `fsync`, rename into place, then
  commit the row. Files without a row are removed on start.
- The backup ZIP contains the `documents/` folder next to the database, and
  restore checks each file against its row's `sha256`.
- Documents work in local mode too. When a club is created, the blobs of all
  existing documents are queued for upload along with the initial snapshots
  (sync protocol §15.4).

### 7. Preview

- Preview only for an allowlist of types (PDF, PNG, JPEG, WebP), recognised
  from the file content, not from the name or the `media_type` column.
- Content is served by the local backend with a fixed `Content-Type`,
  `X-Content-Type-Options: nosniff` and a sandboxing CSP; it never runs as part
  of the app's origin. Other types can only be saved.
- If a PDF preview needs a library (e.g. pdf.js) because a platform's webview
  cannot show PDFs, that library gets its own ADR.

### 8. Deletion, erasure and garbage collection

- Deleting a document tombstones the row (`deleted_at`). The blob stays, so a
  restore works.
- An active admin device collects garbage like compaction
  ([§15.2](../sync-protocol.md#152-compaction)): it deletes a blob file when
  no live row references it and the newest tombstone or replacement
  referencing it is older than the retention period (default 90 days). For
  `documents_finance` the retention is **10 years** (§ 147 AO); the UI warns
  before a receipt is deleted. A restored row whose blob is gone shows the
  document as "Datei nicht mehr vorhanden".
- **Erasure:** a `purge` op on a document row (§15.3) erases its metadata and
  makes every device delete its local copy at once. The purging device, or the
  next admin device that applies the purge, deletes the blob file
  immediately, independent of retention. The same limits as §15.3 apply
  (cloud trash, versions, backups, offline devices); the user documentation
  says so.
- Local copies of tombstoned documents are kept for the same retention as
  the blob, then removed.
- Deleting blob files is added to the list of allowed deletions in sync
  protocol §6 (compaction, join requests, invite markers).

### 9. Versioning and old devices

- No new protocol version. Blob files are a new, additive file type: protocol
  version 1 readers already MUST ignore files whose names do not match a known
  pattern (§6), so `blobs/…` is invisible to them.
- The new tables raise the sync schema version (`segment.SchemaVersion`, §16)
  and come with an upcaster (none is needed for adding tables, but the
  version step is recorded). An old device that meets a segment with the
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

### 10. No new dependency

Everything above uses what the server already has: Go's standard library,
`golang.org/x/crypto/chacha20poly1305` and the existing transport. The
frontend shows images and, where the webview can, PDFs without a library.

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
- Blob encryption is a new use of the primitives (chunked AEAD). It needs
  tests for truncation, reordering, swapped chunks and swapped headers, and is
  part of the cryptographic review (issue #130).
- A blob whose author device dies before uploading it stays missing for
  everyone. The UI must show this, not hide it.
- Garbage collection deletes files from the shared folder. It must be as
  careful as compaction: only admin devices, only unreferenced blobs, only
  after retention.
- The backup grows with the documents. The current backup builds the ZIP in
  memory; it must stream before documents ship.
- Mixed versions stop syncing between old and new devices until everyone
  updates.

## Implementation order

Each step is its own PR. Steps 2 to 5 touch sync or crypto and get the
`security-reviewer`.

1. Spell out the blob file, path pattern, verification and garbage collection
   in `docs/sync-protocol.md` (new section, §6 and §21 updated).
2. Blob format in Go: encrypt and decrypt in chunks, hash checks, limits,
   tests for tampering and truncation.
3. Local document store: `documents_finance` migration, files in the data
   directory, store and API, backup and restore with documents, raised sync
   schema version.
4. Blob transfer queue in the sync engine: upload, lazy download, offline
   prefetch setting, server-mode filtering.
5. Garbage collection and erasure of blobs.
6. UI: receipts in the transaction form (file picker, drag and drop),
   preview, size limit setting; user guide.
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
| Photos from a phone camera | The app is desktop only (`LEITLINIE.md`); a phone companion or upload URL would be a new network path |
