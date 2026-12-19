# ADR 0002: Documents – blob format, encryption and row binding

- **Status:** Accepted
- **Date:** 2026-12-19
- **Issue:** #251 (milestone "Dokumentenablage", replaces the core of #151)
- **Builds on:** [ADR 0001](0001-collaboration-and-sync-architecture.md),
  [ADR 0003](0003-no-server-mode-or-browser-access.md),
  [ADR 0004](0004-erasure-snapshots-and-compaction.md),
  [sync protocol](../sync-protocol.md) (protocol version 1)

## Context

Clubs keep statutes, minutes, contracts, SEPA mandates and receipts on
private computers and lose them when the board changes. The milestone
"Dokumentenablage" adds a document store whose files sync encrypted. Segments
hold small gzip'd ops, at most 16 MiB, read into memory as a whole
([§11.2](../sync-protocol.md#112-encryption)); file contents in ops would
delay every later change of the scope, stay in `sync_history` and snapshots,
and force every device to download every file.

This ADR settles only the core: what a document is, the encrypted file format,
how a device checks a file before using it, and how untrusted metadata is
validated. Transfer, local storage, preview and deletion follow in their own
ADRs (see "Out of scope"). MUST, MUST NOT and MAY are used as in the sync
protocol; § numbers refer to it.

## Decision

### 1. A document is a row plus a blob, one table per scope

A **document row** in a synced SQL table carries the metadata and a reference
to the content and syncs through ordinary ops. A **blob** is the encrypted
file content, an immutable file next to the segments, transferred separately.

A table belongs to exactly one scope (ADR 0001, §4), so visibility is the
scope of the row, with one table per scope:

| Visibility in the UI | Scope | Table | Examples |
|---|---|---|---|
| All officials | `members.core` | `documents_core` | Statutes, minutes |
| Contact data | `members.contact` | `documents_contact` | Membership application |
| Bank data | `members.bank` | `documents_bank` | SEPA mandate |
| Finance | `finance` | `documents_finance` | Receipts, invoices |
| Inventory | `inventory` | `documents_inventory` | Manuals, purchase invoices |
| Board only | `admin` | `documents_admin` | Contracts, insurance policies |

Columns, roughly (the migration settles the schema): `id` (UUIDv7), `title`,
`file_name`, `folder` (display path), `tags` (JSON array), optional links,
the blob reference `blob_id`, `blob_epoch`, `blob_hash` (SHA-256 of the
complete blob file), `size_bytes`, `sha256` (of the plaintext), and
`media_type`, `updated_at`, `deleted_at`. `blob_hash` and `sha256` are
written as `sha256:<b64>` like every hash (§3). `blob_id` is 32 lowercase hex
characters (128 bits from the OS CSPRNG): it is part of file names, and
base64url's mixed case collides on case-insensitive file systems.

**Links.** The tables of `members.core`, `members.contact`, `members.bank`,
`finance` and `inventory`, which require read on `members.core` (§4.1), MAY
have `member_id`; `documents_finance` also `transaction_id`. Links point only
to the same scope or `members.core`. `admin` requires read on nothing, so
**`documents_admin` has no `member_id` and no other link**; a board document
about a person names them in its title.

**Board only.** `documents_admin` is the first SQL table of `admin`. Writing
it needs `rw` on `admin`, which makes a device an admin device that signs ACL
versions (§4.2). **So "Board only" documents can be filed only by admin
devices**; a role that should only read them gets `r` on `admin`, and the UI
says so when roles are edited.

**The blob reference columns `blob_id`, `blob_epoch`, `blob_hash`,
`size_bytes` and `sha256` are always written together in one op.** They then
share one `(clock_epoch, hlc, device_id)` tuple, so per-field last-writer-wins
never mixes the hash of one file with the id of another. Writers never reuse
a `blob_id`, not even for a copy; a new file means a new blob.

### 2. Blob file format

Path, added to §6: `blobs/<scope>/<xx>/<blob_id>.blob`, with `<scope>` a
scope id of §4.1 and `<xx>` the first two characters of `<blob_id>`, so no
folder grows too large for cloud clients. A blob is created once (failing on
an existing file) and never modified. A writer uploads the blob before the
segment that holds its reference. If the create fails because the file
exists, the writer encrypts the content again under a fresh `blob_id` (new
prefix, new `row_ref`) and updates the op; it never drops the op and never
references the file that was already there (details: #252).

```
magic       4 bytes   "OCB1"
hdr_len     4 bytes   big-endian uint32, at most 65,536
header      hdr_len bytes, UTF-8 JSON
chunks      ciphertext chunks
```

**Header** fields, all mandatory and no others: `type` (`"blob"`), `club_id`,
`scope`, `epoch`, `blob_id`, `row_ref`, `schema` (exactly `1` for `OCB1`; a
later layout gets a new magic), `size` (plaintext bytes), `chunk_size`
(exactly 1,048,576) and `nonce_prefix` (16 random bytes, `b64`).

**Strict base64url.** Every `b64` value of this ADR (`nonce_prefix`,
`row_ref`, the digests in `blob_hash` and `sha256`) is base64url without
padding (§3) and is decoded strictly (Go: `base64.RawURLEncoding.Strict()`),
so padding, other alphabets, whitespace and non-zero trailing bits are
rejected and every value has exactly one encoding. `nonce_prefix` decodes to
exactly 16 bytes, the digests and `row_ref` to exactly 32. Hashes and
`row_ref` are compared as decoded bytes, never as strings.

**Subkeys.** Blobs never use `K(scope, epoch)` directly. HKDF-SHA-256 with
`ikm = K(scope, epoch)`, empty salt and 32 bytes of output gives
`K_blob` (`info = "ocm blob v1"`, encrypts chunks) and `K_ref`
(`info = "ocm blob ref v1"`, keys the row binding). This separates blob
ciphertext from segment ciphertext under the same scope key.

**Row binding.**
`row_ref = b64(HMAC-SHA-256(K_ref, table || 0x00 || row_id || 0x00 || blob_id))`,
with the document table name, the row's UUID in canonical lowercase text and
the hex `blob_id`, all ASCII. The row id is not in clear, which would link all
versions of a document for the provider and reveal its creation time
(UUIDv7); with `blob_id` in the message, two blobs of one row have unrelated
`row_ref` values. A row that points at another row's blob fails the reader
checks (3) on every device in any order of arrival.

**Chunks (STREAM construction).** The plaintext is split into
`n = max(1, ceil(size / chunk_size))` chunks; all but the last have exactly
`chunk_size` bytes, and an empty file is one empty final chunk. Chunk `i` is
`XChaCha20-Poly1305.Seal(key = K_blob, nonce = nonce_prefix || u64be(i),
aad = header bytes || u64be(i) || final)`, where `final` is one byte, `1` for
chunk `n - 1` and `0` otherwise. Index and final flag in the associated data
make reordered, dropped, appended or truncated chunks fail; the header in it
binds club, scope, epoch, id, row and size. The prefix is fresh from the
CSPRNG for every blob and never reused; re-encryption always means a new
prefix and a new `blob_id`.

- **Exact length:** `8 + hdr_len + size + 16 * n` bytes, nothing else.
- **No compression:** PDFs and images are compressed already, and there are no
  decompression bombs.
- **No signature on the blob:** the signed row commits to `blob_hash`. A blob
  is used only through a row accepted under §13.2; a file nobody references,
  or one swapped in the folder, is never trusted.

**Epochs.** A blob stays under the epoch it was written in, and readers
receive all earlier epochs of a scope (§9), so a reference to an older-epoch
blob in an older segment stays valid. A **new** reference, however, must use
the epoch of the segment that carries it (section 4): after a revocation the
revoked device still has folder access and the old keys, so new content
under an old epoch would stay readable for it. Hence the **writer rule**: if
the scope's epoch changes between the blob upload and the flush of the
segment, the writer encrypts the content again as a new blob (new `blob_id`,
new prefix) under the current epoch and references that one. Restoring an
older version of a document likewise creates a new blob under the current
epoch; it never points a new op at the old blob.

### 3. Reader checks

**Strict header decoder.** Invalid UTF-8, duplicate keys, unknown keys,
missing mandatory fields, wrong JSON types and trailing data each reject the
blob, as for signed JSON (§3).

A reader MUST reject the blob, before decrypting anything, unless all of these
hold, checked in this order:

1. **Size before reading.** The row's `size_bytes` is at most the protocol
   maximum (5), and the file size the transport reports is at most
   `8 + 65,536 + size_bytes + 16 * n`. Checked before downloading and before
   any allocation; reading stops at that bound.
2. **File hash.** SHA-256 of the complete local copy equals `blob_hash`. All
   later steps read only this hashed copy, never the folder again.
3. **Header.** `magic` is `"OCB1"`, `hdr_len` at most 65,536, and the strict
   decoder accepts the header.
4. **Header against row and path.** `type` is `"blob"`; `club_id` is the
   pinned club; `scope` equals the path and the scope of the row's table;
   `blob_id` equals the path and the row; `epoch` equals `blob_epoch`;
   `row_ref` equals the value computed for this row's table and id,
   **compared as decoded bytes in constant time**; `schema` is `1`; `size`
   equals `size_bytes`; `chunk_size` is 1,048,576; `nonce_prefix` decodes
   strictly to 16 bytes.
5. **Length.** The file length is exactly `8 + hdr_len + size + 16 * n`.

It then decrypts chunk by chunk and rejects the blob if a chunk fails to open
or SHA-256 or length of the plaintext differ from `sha256` and `size_bytes`.
No plaintext is used before all chunks passed. Until then the plaintext lives
in memory or in a file in the data directory opened through `os.Root`, never
in the OS temp directory; that file is deleted when a check fails and at
startup (details: #253). Without `K(scope, blob_epoch)`
the blob is "not available"; a failed check shows "corrupt or replaced".
Neither deletes anything.

### 4. Untrusted metadata

A signature proves who wrote an op, not that it is harmless.

**Validation rule (added to §13.2 rule 9).** For every op on a `documents_*`
table: the op contains **none or all five** blob reference columns, and if
it contains them, **all five are null or all five are valid**; any other mix
is rejected. Valid means: `blob_id` matches `^[0-9a-f]{32}$`, `blob_epoch`
**equals the segment's `epoch`** (the header field, which §13.2 rule 5 ties
to the scope's epoch in the segment's `acl_version`), `blob_hash` and
`sha256` are `sha256:` followed by a strict `b64` value of 32 bytes (2), and
`size_bytes` is an integer from 0 to the protocol maximum; text fields stay
within the limits of the migration. A failing op rejects the segment like
any rule 9 failure. **The rule depends only on the op and the segment
header**, never on other segments or rows, so the accepted set does not
depend on arrival order. For the same reason no op must set the reference
("is the row new?" depends on order); a row without one shows "not yet
available".

**Rows that do not come from a segment.** The same rule applies to every row
of a snapshot (§15.1, including the initial snapshot of §15.4, and rows in
`pending`) and to every row restored from a backup: none or all five, all
null or all valid, same formats and limits. Only the epoch check differs,
because these rows keep references written in earlier epochs: `blob_epoch`
is an integer from 1 to the snapshot's `epoch`, or for a backup to the
scope's current epoch on the device. A snapshot comes from a verified op
history and an admin trusted under §15.1; a new reference still needs a
segment and the equality check.

**A reused `blob_id` is marked, not rejected.** If an op sets a `blob_id` the
device already knows for another row id, the device records a shared
reference in local state (§20), applies the segment normally and does not
quarantine the stream; admin devices warn and name the author device. The
mark is local, may differ between devices and only makes a device more
careful; it never changes synced state. The row binding (2) protects the
other row.

**Paths only from validated ids.** Transport paths are built only from a scope
id of §4.1 and a validated `blob_id`; local paths only from a validated
`blob_id`, opened through `os.Root` on the data directory, so no symlink or
`..` leaves it. The function that builds a path checks the scope against the
fixed list of §4.1 and the `blob_id` against `^[0-9a-f]{32}$` itself, every
time, whatever validated the value before.

**Display-only fields.** `file_name` and `folder` never build a path. Before
display or use as a "save as" name they are sanitized, `folder` part by part:
normalized to Unicode NFC; path separators (`/`, `\`), the Windows-forbidden
characters `: * ? " < > |`, control characters and bidirectional override or
isolate characters removed; trailing dots and spaces removed; the parts `.`,
`..` and empty parts dropped; Windows reserved names (`CON`, `PRN`, `AUX`,
`NUL`, `COM1`–`COM9`, `LPT1`–`LPT9`, `CONIN$`, `CONOUT$`) neutralized in any
case and also with an extension (`CON.txt`); length capped; an empty result
replaced by a neutral default name. **`media_type` is a hint only**; the
file type is recognized from the content.

### 5. Size limit

- A **configurable limit**, default **20 MiB** per file, checked when a file
  is added (a device setting; a club-wide setting in `admin` may follow).
- A **protocol maximum of 100 MiB** (104,857,600 bytes), enforced by readers
  before every download and allocation (section 3, checks 1 and 4; rule of
  section 4).
  The configurable limit cannot exceed it.

### 6. Old devices and versioning

- **No new protocol version.** Version 1 readers MUST ignore files whose names
  match no known pattern (§6), so `blobs/` is invisible to them.
- **Sync schema version plus one** (the next free number when the tables
  ship, §16) with an identity upcaster: adding tables changes no existing op.
  As for every new table in §16, an op of an older version that targets a
  `documents_*` table is rejected. Old devices let streams of the newer
  version wait and ask for an update (§13.2 rule 10); they lose nothing.
- **No new scope** and no change to roles or the ACL format, which old devices
  validate strictly (§8.2). §4.1 gains the `documents_*` tables.

### 7. No new dependency

Go's standard library (`crypto/hkdf`, available since Go 1.24; the server
uses Go 1.25), `crypto/hmac`, `crypto/sha256`, `crypto/subtle`,
`crypto/rand`, `encoding/base64`, `os.Root`) and
`golang.org/x/crypto/chacha20poly1305`, which the sync core uses already.
NFC normalization of display fields uses the platform's
`String.prototype.normalize` where the name is shown or saved; Go needs no
Unicode tables for it.
**The HKDF subkeys, `row_ref` and the chunked AEAD are part of the
cryptographic review (issue #130).**

## Out of scope / follow-up ADRs

- **Transfer** (#252): upload queue, lazy download, streaming transport, the
  writer rule of section 2 (new blob when the epoch changed before the flush)
  and the retry under a new `blob_id` when the create finds an existing file.
- **Local storage, backup and preview** (#253): plaintext in the data
  directory, startup cleanup, backup and restore, preview.
- **Deletion** (#254): retention, purge of document rows (ADR 0004), garbage
  collection, moving between scopes, a deletion check based on `row_ref`.

**Until those ADRs are accepted, no device deletes a blob or changes an
existing one**; the only re-encryption is the creation of a new blob under
the writer rule of section 2.

**Erasure until #254.** Until the deletion ADR is accepted, the `documents_*`
tables are not on the purge allowlist of ADR 0004 (section 2.1). The erasure
dialog lists a member's documents (rows with that `member_id`) as **not
erased**, and #354 states this in its pull request, as ADR 0004 section 3
requires for a new table with personal data.
This ADR unblocks #352 (spec in `docs/sync-protocol.md`), #353 (blob format
in Go) and #354 (document tables).

## Consequences

**Positive**
- Record sync stays fast; a large scan never delays a member change.
- Documents get the cryptographic visibility of their scope: a coach cannot
  read a SEPA mandate, even with full access to the folder.
- Old app versions ignore blob files and wait on newer segments.

**Negative / risks**
- The provider sees number, approximate sizes and timing of blobs per scope
  (no padding, as in the non-goals of §1).
- The blob construction is a new use of the primitives. It needs tests for
  truncated, reordered, swapped and appended chunks, empty files, swapped
  headers, strict decoding, header/row mismatches and foreign rows.
- A compromised device can point its rows at other rows' blobs; those rows
  show "corrupt or replaced", the honest row stays intact.
- Old app versions wait at segments of the new version until they are
  updated.
- A document saved shortly before an epoch change is encrypted twice (writer
  rule, section 2); a restored version costs a new upload.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| File content inside ops | Large segments block record sync; versions stay in history and snapshots; every device downloads everything |
| One `documents` table with a per-row scope | Breaks "a table belongs to one scope"; §13.2 rule 9 could no longer check by table |
| A new `documents` scope | Changes the ACL format; old devices reject unknown scopes |
| Content addressing by plaintext hash | Lets the provider confirm that a known document is stored |
| Blobs under `K(scope, epoch)` directly | No domain separation from segment ciphertext |
| One AEAD call over the whole file | Needs the whole file in memory |
| Signing each blob | Needs the whole message or a pre-hash; the hash in the signed row authenticates already |
| age encryption for blobs | Built for recipients; more machinery than chunked AEAD with symmetric scope keys |
| `member_id` in `documents_admin` | `admin` does not require read on `members.core`; the link could not always be resolved |
| Rejecting ops that reuse a known `blob_id` | Depends on arrival order (breaks §13.2); a compromised device could get honest streams quarantined |
| Table and row id in clear in the header | Links document versions and reveals creation time; the keyed `row_ref` binds just as well |
| Lenient header decoding | Two parsers could read different values from one header |
| New references to blobs of any earlier epoch | After a revocation, new content under an old epoch stays readable for the revoked device |

## Hard limits

- **User data belongs to the user.** Blobs leave the device only end to end
  encrypted with a scope key, through the transport the club already uses,
  readable only by devices whose role holds that key. No server, no new
  network traffic.
- **Security first.** Every blob is checked against its signed row before use;
  metadata never builds a path; nothing is deleted before the deletion ADR.
- **No cost.** No service, account or new dependency.
