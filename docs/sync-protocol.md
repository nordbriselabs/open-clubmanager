# Sync protocol specification

- **Status:** Draft. Needs review by someone with cryptography experience
  before implementation is used with real data.
- **Protocol version:** 1
- **Based on:** [ADR 0001](adr/0001-collaboration-and-sync-architecture.md),
  partly superseded by [ADR 0003](adr/0003-no-server-mode-or-browser-access.md)
- **Data model:** [data-model.md](data-model.md)

The key words MUST, MUST NOT, SHOULD and MAY are used as in RFC 2119.

## Contents

1. [Goals and non-goals](#1-goals-and-non-goals)
2. [Terms](#2-terms)
3. [Cryptographic primitives](#3-cryptographic-primitives)
4. [Scopes and roles](#4-scopes-and-roles)
5. [Identities and keys](#5-identities-and-keys)
6. [Storage layout](#6-storage-layout)
7. [Club genesis](#7-club-genesis)
8. [Access control list (ACL)](#8-access-control-list-acl)
9. [Scope keys and epochs](#9-scope-keys-and-epochs)
10. [Change operations](#10-change-operations)
11. [Segments](#11-segments)
12. [Hybrid logical clock](#12-hybrid-logical-clock)
13. [Applying changes](#13-applying-changes)
14. [Conflict rules](#14-conflict-rules)
15. [Snapshots, compaction and erasure](#15-snapshots-compaction-and-erasure)
16. [Schema evolution](#16-schema-evolution)
17. [Device lifecycle](#17-device-lifecycle)
18. [Transports](#18-transports)
19. [Server mode (removed)](#19-server-mode-removed)
20. [Local state](#20-local-state)
21. [Security considerations](#21-security-considerations)
22. [Required changes to the current data layer](#22-required-changes-to-the-current-data-layer)
23. [Decisions and remaining limitations](#23-decisions-and-remaining-limitations)

---

## 1. Goals and non-goals

**Goals**
- Several devices that are not on the same network work on the same club data.
- No server is required. A folder synced by Nextcloud, OneDrive, Dropbox or
  Google Drive, or a WebDAV share, is enough.
- The storage provider and anyone with access to the shared folder but no
  keys learn nothing about the content.
- Read and write permissions are enforced per scope, by cryptography (read)
  and signature verification (write). They do not depend on honest clients.
- Every device converges to the same state once it has seen the same changes.
- Offline work is normal.
- Every change can be attributed to a device.

**Non-goals (version 1)**
- Real-time collaboration (seconds of latency are fine, minutes are acceptable).
- Hiding metadata: the number of devices, scope names, timing and size of
  changes are visible to the storage provider (see [§21](#21-security-considerations)).
- Per-group visibility (e.g. a coach sees only their group). It would need
  per-group keys and re-keying; there is no server that could provide it
  ([ADR 0003](adr/0003-no-server-mode-or-browser-access.md)).
- Merging text edits within a field. Field values are replaced as a whole.

## 2. Terms

| Term | Meaning |
|---|---|
| **Club** | One data set, identified by `club_id`. |
| **Device** | An installation of the app with its own key pairs. A person can have several devices. |
| **Scope** | A named partition of data with its own key and its own permissions. |
| **Epoch** | A generation of a scope key. A new epoch starts for a scope when a device loses read on it, for example on revocation, and when a device gains write rights that affect it ([§9](#9-scope-keys-and-epochs)). |
| **Operation (op)** | One change to one row, see [§10](#10-change-operations). |
| **Segment** | An immutable, encrypted and signed file with a batch of ops of one scope from one device. |
| **Stream** | The sequence of segments of one device in one scope. |
| **ACL** | The signed list of devices, roles and permissions. |
| **Root key** | The club's top-level key pair, held offline in the recovery kit. |
| **HLC** | Hybrid logical clock timestamp, see [§12](#12-hybrid-logical-clock). |

## 3. Cryptographic primitives

Implementations MUST use these primitives and MUST NOT implement them themselves.

| Purpose | Primitive | Go package |
|---|---|---|
| Signatures | Ed25519 | `crypto/ed25519` |
| Scope data encryption | XChaCha20-Poly1305, 32-byte key, 24-byte random nonce | `golang.org/x/crypto/chacha20poly1305` |
| Key wrapping for devices | age, X25519 recipients | `filippo.io/age` |
| Invite proof | HMAC-SHA-256 | `crypto/hmac`, `crypto/sha256` |
| Hashes | SHA-256 | `crypto/sha256` |
| Local key protection (passphrase) | age scrypt recipient | `filippo.io/age` |
| Randomness | OS CSPRNG | `crypto/rand` |

Encodings:
- Binary values in JSON are base64url without padding (`b64`).
- Hashes are written as `sha256:<b64>`.
- `b64` values contain no white space, so every value has exactly one
  spelling. Readers MUST reject padding, the standard alphabet and any white
  space (including CR and LF) anywhere in a `b64` value, also inside the `b64`
  part of a hash. The only exception: white space around the content of a
  `.sig` file is ignored, since editors and sync clients may add a trailing
  newline; white space inside the signature is rejected.
- **Signed JSON:** an object is signed over its exact UTF-8 bytes as stored.
  The signature is stored next to it, never inside it, so no canonical JSON
  form is needed. Readers MUST reject invalid UTF-8, duplicate object keys,
  trailing data and values outside the specified schema.
  Object keys are compared exactly, byte for byte: a key that differs from a
  field name of the schema only in upper or lower case (`Name`, `nAme` for
  `name`) is outside the schema, and an object with `epochs` and `Epochs` is
  rejected. Keys of maps (such as scope names) are data; keys that differ only
  in case are different keys.

## 4. Scopes and roles

### 4.1 Scopes

| Scope | Tables | Requires read on |
|---|---|---|
| `members.core` | `members`, `roles`, `groups`, `sections`, `member_roles`, `member_groups`, `member_sections` | – |
| `members.contact` | `member_contacts` | `members.core` |
| `members.bank` | `member_bank_details` | `members.core` |
| `finance` | `finance_transactions`, `member_fees` | `members.core` |
| `inventory` | `inventory_items`, `inventory_loans` | `members.core` |
| `admin` | ACL, club settings (not a SQL table in v1) | – |

"Requires read on" exists because rows in a scope reference members. A role
that grants a scope MUST also grant read on the scopes it requires. The ACL
validator rejects ACLs that violate this.

Tables not listed are local to a device and MUST NOT be synced (see
[§22](#22-required-changes-to-the-current-data-layer) for `users` and `audit_log`).

### 4.2 Default roles

Roles are defined in the ACL ([§8](#8-access-control-list-acl)) and can be changed by an admin.
New clubs start with these:

| Role id | Label (de) | `members.core` | `members.contact` | `members.bank` | `finance` | `inventory` | `admin` |
|---|---|---|---|---|---|---|---|
| `board` | Vorstand | rw | rw | rw | rw | rw | rw |
| `treasurer` | Kassierer | r | r | rw | rw | r | – |
| `secretary` | Schriftführer | rw | rw | – | – | r | – |
| `coach` | Übungsleiter | r | – | – | – | r | – |
| `equipment_manager` | Gerätewart | r | – | – | – | rw | – |

`rw` on `admin` makes a device an **admin device**: it can sign ACL versions.

The app never changes the permissions of a role, but every device accepts a
version that does, so a manipulated admin device can change them, also those of
`board`. The recovery kit can reset all roles to the ones above
([§17.5](#175-recovery), "Resetting the roles").

## 5. Identities and keys

### 5.1 Device keys

Each device generates, whenever it creates, joins or recovers a club:
- an **Ed25519 signing key pair** (`sign_pub`, `sign_priv`)
- an **age X25519 identity** (`age_recipient`, `age_identity`)

`device_id` = first 16 bytes of `SHA-256(sign_pub)`, as lowercase base32
without padding (26 characters). Path segments use `device_id`, so it MUST
match `^[a-z2-7]{26}$`.

**A device without a club never uses its identity again** (issue #628). It MUST
create, join or recover a club with new keys, also if it has some from an earlier
attempt. Its database may be a copy from before that identity was used in the
club. It then lacks the state of the streams written since, and would use their
sequence numbers again or skip its own earlier changes. The device cannot tell,
as the folder may be out of date, so this does not depend on what the folder says.
- The only exception is an interrupted recovery: it goes on with its identity
  ([§17.5](#175-recovery)). A device that belongs to a club, or waits to be
  admitted, keeps its identity.
- The keys are generated only after everything that can be checked before (the
  folder, the invite or the recovery kit) and after the backup of local data. If
  one of these fails, the identity stays as it was.
- The new keys are stored and read back first. Then the device id, the key
  references and the device id of the device's own field clocks change in one
  transaction. The local clock ([§12](#12-hybrid-logical-clock)) and the data stay.
- Key files of earlier identities are neither deleted nor overwritten: another
  database in the same place may need them. Only a password change encrypts some
  of them anew (see below). Without a club they need not exist, as in a copy on
  another computer.
- The entry of an earlier identity stays in the ACL until an admin revokes it.

The private keys MUST be stored encrypted:
- in the OS keychain if available, or
- in a file encrypted with an age scrypt recipient using the user's local
  passphrase.

The app uses the login password of the user who set up collaboration as that
passphrase. When this user changes the password (current password given), the
key file is decrypted with the old password and written again, atomically,
encrypted with the new one; the keys themselves and the device id stay the
same. If the new password cannot be stored afterwards, the file is encrypted
with the old password again. If that restore fails as well, the app answers
with the error code `KEYS_PASSWORD_MISMATCH` and logs that the keys are now
protected with the new password (never the password itself): the login keeps
the old password, the key file the new one. Repeating the same change on the
profile page brings both together again, since keys that do not open with the
old password are left as they are and only the login password is stored.
The same code is returned when the re-encrypted file cannot be read back and
the old encryption cannot be restored either; the file may then need the new
password, or may be unreadable.
Password changes run one at a time, and creating, joining or recovering a club
checks the password and stores the new keys under the same lock, so no
concurrent change can leave the login and the key file on different passwords.
This is local storage only; nothing on the wire changes.

While the keys are open, an administrator can **take them over**: the app writes
the key file again, atomically, encrypted with the login password of this
administrator, who repeats it, and reads it back. The former password is not
needed and no longer opens the file; the keys and the device id stay the same. If
the new file cannot be read back, the bytes of the former one are restored. If
that fails too, the answer is `KEYS_PASSWORD_MISMATCH`, and as the keys are still
open, taking them over can be repeated. The same holds if there was no former file
and a step fails: the keys are then in memory only. Locked keys cannot be taken over. Key files
of earlier identities stay as they are: the open keys are only the current ones, and
without the former password the others cannot be read. Taking over runs under the
lock of the password changes.

A **password reset** by e-mail link does without the old password. The new login
password is stored first, whatever the state of the keys; if that fails, the keys
are not touched. Then, if the keys are open and the file below names exactly this
account, they are taken over with the new password under the same lock. Otherwise
the key file stays as it is. The answer to the redeemed link, never one before it,
says in `deviceKeys` if the old password still opens the keys (`locked`,
`take_over_failed`), if they may be lost once the app is closed (`unsaved`), or if
it is not known which account opens them (`unknown`).

**Key files of earlier identities** (issue #632). A password change with the old
password given also moves the key files of the *earlier entries* of this computer:
those in the key folder whose device id is in the newest accepted ACL of this club,
revoked devices included, other than the current id.
- A file whose id is not in this ACL stays as it is: it may belong to another club
  on the same computer. So does a file the old password does not open, for example
  one still protected with the password of a deleted account. No file is deleted, as
  another copy of the database may need it.
- The new contents are encrypted and checked in memory first. The files are replaced
  only after the new password is stored, each atomically, and read back. If that
  fails, the bytes of the former file are restored. If the change is undone or cut
  off before the password is stored, all of them still fit the old password.
- A failure does not undo the password change. The answer then has
  `earlierKeysFailed`, and the app advises removing the old entry. If the app ends
  between storing the password and replacing the last file, which takes moments, the
  old password keeps opening the rest without a notice. No key is lost then.

**Limits.** Changing, taking over or resetting replaces the file on this computer
only. Earlier copies of a key file, for example in a backup of the computer, stay
readable with the password of that time, as do files of earlier identities after
taking over or a reset. If someone may have such a file and knows the password, only
revoking that entry helps for sure ([§17.4](#174-revoking-a-device)); if it is the
current one, the device then joins again as a new one, after its own changes were
sent. Even then the keys of earlier epochs, and the data encrypted with them, stay
readable.

The file `device-<device_id>.account` next to the key file holds only the id of
the local account whose password opens the keys, so that the app can name it to
administrators. On a device with a club, also a pending one, an account is deleted
only after the keys were taken over, or if the person accepts that they stay
locked, unless this file names another account that exists. If it is missing or
names no existing account, any account may be the one. The file gives no rights
and is never written to the shared folder. It is removed before another account
takes over the keys and written afterwards, so it never names an account that lost
them. If the same account takes them over, it stays, so that this can be repeated.

### 5.2 Root key and recovery kit

On club creation the first device generates the **root key**:
- an Ed25519 key pair (`root_sign_pub`, `root_sign_priv`)
- an age X25519 identity (`root_age_recipient`, `root_age_identity`)

The private parts are shown once as the **recovery kit** (text plus QR code,
designed to be printed) and then MUST be deleted from the device. The public
parts are stored in the genesis file ([§7](#7-club-genesis)).

The root key:
- signs the genesis file and ACL version 1,
- can sign any later ACL version (to recover from lost admin devices),
- receives every scope key of every epoch ([§9](#9-scope-keys-and-epochs)), so the data can always be recovered.

## 6. Storage layout

All paths are relative to the sync root of the transport.

```
club.json                                     genesis (immutable)
club.json.sig                                 root signature over club.json
acl/<version>-<hash>.json                     ACL versions (immutable)
acl/<version>-<hash>.json.sig
keys/<scope>/<epoch>/<recipient-id>.age       wrapped scope keys
keys/<scope>/<epoch>/<recipient-id>.<check>.age  copy of a wrapped key (§9)
requests/<device_id>.json                     join requests
requests/<device_id>.json.sig                 join-request signature
requests/<device_id>.challenge.json           admin challenge (§17.2)
requests/<device_id>.reveal.json              new device's reveal (§17.2)
requests/<device_id>.rejected.json            rejection notice (§17.2)
requests/<device_id>.rejected.json.sig        admin signature over the notice
invites/<marker>.json                         invite marker (§17.2)
checkpoints/<device_id>/<checkpoint_id>.ckp   enrollment checkpoint (§8.4)
checkpoints/<device_id>/<checkpoint_id>.done  new device's completion note
segments/<device_id>/<scope>/<seq>.seg        change segments
snapshots/<scope>/<epoch>/<hlc>-<device_id>.snap
```

- `<seq>` is a zero-padded 12-digit decimal number starting at `000000000001`.
- `<version>` is a zero-padded 8-digit decimal number.
- `<hash>` is the full lowercase hex SHA-256 of the ACL file.
- `<recipient-id>` is a `device_id` or the literal `root`.
- `<check>` is the first 16 lowercase hex characters of the SHA-256 value in the
  `key_checks` entry of the key inside.
- `<marker>` is 64 lowercase hex characters (§17.2).
- `<checkpoint_id>` is 32 lowercase hex characters (16 random bytes); the
  `<device_id>` of a checkpoint path is the joining device.

**Every file is created once and never modified.** The only deletions are
compaction ([§15](#15-snapshots-compaction-and-erasure)), removal of
handled or cancelled join requests with their challenge and reveal files,
stale challenges of the admin device that wrote them, the joining device's
own reveal and leftover request after it accepted its admission or a valid
rejection, and its request, challenge and reveal after a restore
([ADR 0006](adr/0006-safety-code-commitment.md), sections 4 and 7), and their
rejection notices, invite
markers, which the admin device that owns the invite replaces (open → used)
and removes (withdrawn or expired), and enrollment checkpoints, which the
joining device deletes after accepting its own and recording its signed
completion note, and the writing admin device deletes together with that
note once it verified the note, at once when a valid note names another
file, at its deadline (14 days after releasing the code, 28 days after
writing without a release) when no valid note came, and together with any
file at the note path when the device is revoked. The joining device
deletes a file at its own note path that is not byte-identical to its note
and creates its own; after a crash it writes the note again only while the
fixed checkpoint file is still in the folder
([ADR 0005](adr/0005-enrollment-checkpoint.md), section 3). Only names of exactly
32 lowercase hex characters plus `.ckp` are checkpoint files and only such
names plus `.done` are completion notes; conflict copies, temporary files
and the like are ignored as below.

Readers MUST ignore any file whose name does not match the patterns above
exactly. This covers temporary files, `.tmp-*` files and conflict copies made
by sync clients (e.g. `0001 (conflicted copy).seg`, `0001-Konflikt.seg`).

**Test vectors.** `server/internal/sync/vectors/testdata/` holds a synthetic
sync folder with a file of every kind the app writes, made with fixed
test-only keys, and the tests that read and write each file bit for bit
(issue #382). Its `README.md` says how the vectors were made and how to check
them again. A change that breaks a vector changes a format and must be
versioned in the protocol.

## 7. Club genesis

`club.json`:

```json
{
  "type": "ocm.club",
  "protocol": 1,
  "club_id": "0190f5c2-7b1e-7c3a-9d2e-4b8a1f6e3c21",
  "name": "TSV Beispielstadt e.V.",
  "created_at": "2026-10-11T08:00:00Z",
  "root_sign_pub": "<b64>",
  "root_age_recipient": "age1..."
}
```

`club.json.sig` contains the Ed25519 signature of the root key over the bytes
of `club.json`, as b64.

**Size.** `club.json` has at most 1 MiB and `club.json.sig` at most 4 KiB *(since #704)*.
Readers stop reading there. A larger file counts as an invalid `club.json`, not as a
missing one, and the folder is not offered as a club. Only regular files are read; anything
else with one of the names counts as missing. A device MUST NOT create a club with a larger
`club.json`. All fields but `name` have a fixed size and take less than 500 bytes. The name is
part of the name of the club's folder, which has at most 255 characters on the usual systems,
so it takes at most a few KiB. The rest is room for later fields, and in the signature file
for white space.

A device joining a club MUST pin `club_id` and `root_sign_pub` locally and MUST
refuse any later `club.json` with different values.

## 8. Access control list (ACL)

### 8.1 Format

```json
{
  "type": "ocm.acl",
  "club_id": "0190f5c2-...",
  "version": 7,
  "prev": "sha256:<b64 of the bytes of version 6>",
  "author": "<device_id or 'root'>",
  "created_hlc": "<hlc>",
  "roles": {
    "board":     { "members.core": "rw", "members.contact": "rw", "members.bank": "rw", "finance": "rw", "inventory": "rw", "admin": "rw" },
    "treasurer": { "members.core": "r",  "members.contact": "r",  "members.bank": "rw", "finance": "rw", "inventory": "r" }
  },
  "devices": [
    {
      "device_id": "abcd...",
      "sign_pub": "<b64>",
      "age_recipient": "age1...",
      "person": "Erika Mustermann",
      "device_name": "Laptop",
      "role": "treasurer",
      "status": "active",
      "added_in": 3
    },
    {
      "device_id": "efgh...",
      "sign_pub": "<b64>",
      "age_recipient": "age1...",
      "person": "Max Muster",
      "role": "treasurer",
      "status": "revoked",
      "added_in": 2,
      "revoked_in": 7,
      "cutoff": {
        "members.bank": { "seq": 41, "hash": "sha256:<full segment hash>" },
        "finance": { "seq": 3, "hash": "sha256:<full segment hash>" }
      }
    }
  ],
  "epochs": { "members.core": 2, "members.contact": 1, "members.bank": 2, "finance": 1, "inventory": 1, "admin": 1 },
  "clock_epochs": { "members.core": 1, "members.contact": 1, "members.bank": 1, "finance": 1, "inventory": 1, "admin": 1 },
  "key_checks": { "members.core": ["sha256:<b64 for epoch 1>", "sha256:<b64 for epoch 2>"], "...": [] },
  "min_schema": 1
}
```

`key_checks[S][e-1]` commits to `K(S,e)`: `sha256:<b64>` of the UTF-8 bytes
`"ocm.key-check.v1\n" + S + "\n" + e + "\n"` (with `e` in decimal)
followed by the 32 key bytes. A device MUST compare every key it unwraps
with this value and MUST NOT use a key that does not match. *(Added during
implementation of the identity layer, pending the review in issue #130: key
files are not signed, and a sync client replaces a file another client wrote
under the same name, so without this commitment anyone with write access to
the folder could substitute a scope key they know.)*

`.sig` file: signature by `author` (its `sign_pub`, or `root_sign_pub` for `root`).

**Size.** An ACL file has at most 16 MiB and its `.sig` file at most 4 KiB *(since
#1002)*. Readers stop reading there. A larger file counts as a damaged one: it is no
version, the sync goes on with the others, and the preview of the recovery kit names it as
an invalid file ([§17.5](#175-recovery)). A device MUST NOT sign a larger list: the change
fails, and no version is written. No club gets near the limit. Every version
repeats the one before it, so lists only grow. A device takes up to 1.5 KiB, and its names
up to 13 KiB more. A change of rights takes up to 400 bytes for new epochs. If somebody who
can write to the folder occupies the next epochs each time, it skips up to 64 in every
scope ([§9](#9-scope-keys-and-epochs)) and takes up to 24 KiB. So thousands of changes fit,
or hundreds under such an attack, and before that the older versions would take gigabytes,
which every device holds in memory. A signature has 86 characters, and the rest is room for
white space around it.

**Names.** `person` and `device_name` of a new device have at most 1,024 bytes each in
UTF-8 *(since #1002)*. A device MUST NOT add one with a longer name, whether it creates the
club, recovers it or approves a request: a request with a longer name is malformed, also if
it was pinned before ([§17.2](#172-inviting-a-device)). Otherwise a new device could take
the room that its own removal needs. Everything else a request adds to the list has a fixed
size. This is no rule of [§8.2](#82-validity): a list with a longer name stays valid.

**Shortened names.** An admin device can fill a list up to the limit with names on purpose,
and one with an app version from before the limit for names can let in a very long one. So
that a device can still be removed then, also with the recovery kit, a device that would
sign a list larger than 16 MiB first shortens the names in it *(since #1007)*: `person` and
`device_name` of every device, and `role` of removed devices, where it has no effect any
more. It cuts them to 1,024 bytes, and if that is not enough, to half of that and so on
down to 64 bytes, always between two characters. A list that fits is not changed. Older
apps accept the shorter names, as rule 5 of [§8.2](#82-validity) covers the keys, the
version a device was added in and its removal, but not its names.

**Limits:** an admin device can still sign a version near the limit that holds something
else than names, such as definitions of roles or very many devices. It could stop
everybody's sync before too ([§21](#21-security-considerations)). After it, a change that
needs more room is refused, also a removal. Roles can be reset with the recovery kit
([§17.5](#175-recovery)). The number of ACL files in the folder is not limited. Readers
check them one at a time in ascending order of the version in the name and keep of an
invalid one only its name and a short reason *(since #1007)*. So invalid files cost time,
but the memory they take does not depend on their size.

Valid versions stay in memory and in the local database, also those of a lost branch, as
forks are recognised by them ([§8.3](#83-concurrent-acl-edits)). The root key and every
active admin device can sign them. So can a device that was an admin once: if it was
removed or got another role since, it can still sign versions that follow an old one in
which it was an admin. Once a root-signed version has decided against them they change
nothing any more ([§8.3](#83-concurrent-acl-edits)), but each can have 16 MiB, every device
keeps them, and their number is not limited. This is a residual risk, so such a device must
lose access to the folder too.

`device_name` is optional. It is the name the person gave the device
(e.g. "Laptop"), so people can tell their devices apart when one is lost.

### 8.2 Validity

ACL version `n` is valid if all of the following hold:
1. Version 1 has `prev: null` and is signed by the root key.
2. For `n > 1`, `prev` is the hash of a valid version `n-1`.
3. The author is `root`, or a device that is `active` with `rw` on `admin` in version `n-1`.
4. `epochs` never decrease from `n-1` to `n`. `key_checks[S]` has exactly
   `epochs[S]` entries, and the entries of version `n-1` are unchanged.
5. Revoked devices stay listed and are never reactivated. To re-add a person,
   add a new device.
6. Role definitions satisfy the scope dependencies of [§4.1](#41-scopes).
7. Every `device_id` equals the first 16 bytes of SHA-256 of its `sign_pub`,
   encoded as specified in [§5.1](#51-device-keys).
8. `clock_epochs` has exactly one positive integer per scope and never
   decreases. Each increase starts a new conflict-ordering generation for that
   scope ([§12](#12-hybrid-logical-clock)).
9. A revoked device's `cutoff` has exactly one `{seq, hash}` entry for every
   scope in which it had `rw` immediately before revocation. Each entry commits
   to the revoking admin's highest contiguous, verified stream position and
   complete-file hash at that time; use `{seq: 0, hash: null}` if none was
   accepted. The values are immutable after revocation.

### 8.3 Concurrent ACL edits

ACL versions are not mergeable. Admin devices MUST coordinate so only one
successor to an ACL version is published. If two valid children with the same
`prev` are discovered, clients MUST mark an ACL fork, stop advancing the ACL,
and stop accepting segments whose authorization depends on either branch.
Choosing whichever file arrived first is forbidden.

A fork can be resolved only by a new ACL version signed by the root key that
extends the branch the root explicitly selects. That root-signed extension is
final: clients MUST follow it even if they had pinned another branch, retain
the old pin for audit, reject later-arriving descendants of losing branches,
and re-evaluate/rebuild sync state under the selected chain. Until then,
syncing is fail-closed. Admin devices show a blocking warning; the root key is
in the recovery kit.

In detail (issue #497):

- **What counts.** Only versions valid under [§8.2](#82-validity) take part. A
  device without `rw` on `admin` in version `n-1` cannot cause a fork at `n`,
  and neither can anyone with mere access to the folder. An admin device can,
  also after its revocation: it signs a competitor of the version that revokes
  it, based on the version before. No rule can tell which of the two is
  honest, so clients stop. Every competitor of a version at or below the
  parent of a root-signed version is decided, so after a revocation that the
  root key extended the revoked device cannot cause another fork. A
  revocation with the recovery kit therefore writes that extension itself
  ([§17.4](#174-revoking-a-device), issue #515).
- **Decision.** At each fork the chain continues with the child that has a
  root-signed version among its descendants. A root-signed version that is
  itself one of the competing children decides nothing: it may have been
  signed without knowledge of the others. If several children have root-signed
  descendants (the kit was used on two devices), the one with the highest
  root-signed version number wins; with equal numbers the fork stays open
  until the root key signs a higher version. Versions signed by admin devices
  never count for this, so nobody without the root key can overturn a
  decision. The result depends only on the set of files, not on their order
  ([ADR 0009](adr/0009-acl-fork-decision-and-skipped-epochs.md)).
- **While a fork is open**, a device that had accepted versions beyond the
  fork point keeps exactly those; any other device ends its chain before the
  fork. Nobody writes an ACL version without the root key, approves a device,
  writes or uploads segments or snapshots, or accepts segments of others:
  every segment names an ACL version, and either branch may revoke its author.
  Local changes go on and wait in the outbox. A joining device whose
  checkpoint names a version of an undecided branch waits.
- **Memory.** A fork is visible in the folder only while the competing files
  are there. A device therefore stores every valid competing version it saw
  (`sync_acl_branches`, [§20](#20-local-state); since #944 without a limit per fork,
  see "Known forks" below) and stays stopped when the files disappear, after a restart and after a
  restore. **Limit:** a device that never saw a deleted version cannot know
  about the fork. A folder transport cannot prevent that, as it cannot prove
  that nothing is withheld ([§8.4](#84-rollback-protection)). The same holds
  for snapshots: if the losing versions are deleted before an absent admin
  device sees them, that device cannot tell that a snapshot may stem from a
  lost branch, and uses it as any other.
- **Resolving.** The recovery kit ([§17.5](#175-recovery)) on a member device
  continues the version that device has accepted, unless the person names
  another branch. The person has to name it on a device that follows none, and
  where the device's branch holds later versions than it accepted. The kit and
  the choice are checked before a new device clears local data. The device
  writes the versions of the chosen branch again if they are missing in the
  folder, then the root-signed version, and further root-signed versions
  without changes while a competing branch has an equal or higher one.
- **What a branch changed** (issue #547). The rules of [§8.2](#82-validity)
  let an admin device rename any device, redefine roles and add devices, and
  the root key confirms all of it with the branch. The app therefore compares
  the newest version of each branch with the *last common state*, the version
  directly before the competing ones, and reports:
  - **Names.** Devices of the common state keep their names from there; other
    names in the branch are reported separately. Any other device is marked as
    new, with the id of the device that added it. Its names are the branch's own
    claim.
  - **Authors.** Every device that signed a version of the branch, once, at most
    20; `authorsTruncated` says that there are more.
  - **Roles.** Every role whose permissions differ from the common state, new and
    missing ones included, and separately every role that differs from the
    default roles ([§4.2](#42-default-roles)).
  - **Keys.** Whether a device has another `sign_pub` or `age_recipient` in any
    other branch, also in one that is not listed. That does not tell which of
    them is right; the keys themselves are not shown.

  These are hints: they block nothing and change neither the validity of a
  version nor the decision. If version 1 is contested there is no common state,
  which is reported as such and not as "no changes".
  **Limit:** the common state is no proof of honesty. An admin device may have
  manipulated names, roles or devices before the fork already. Of these only
  changed role permissions are visible, in the comparison with the default
  roles. What a branch changed and undid again before its newest version is not
  reported.
- **Clubs from before this rule.** Earlier app versions followed the version
  with the smallest file hash. If such a fork has no root-signed descendant,
  updated devices stop as for any other fork: the branch chosen by hash may be
  the one of a revoked device, so it is not adopted silently. Nothing is
  removed: every device keeps its access list, keys, data and unsent changes,
  and one use of the kit on a device of the club continues where the club
  stood. Without the kit an open fork cannot be resolved. An app version from
  before this rule keeps choosing by hash and may stay on a branch the root key
  decided against until it is updated.
- **Same epoch on both branches** (issue #515). If the folder is synced late,
  two admin devices can start the same epoch with different keys. The folder
  then holds only one of two key files with the same name, and whole groups of
  devices lack the key of the chosen branch. After the kit decided, a device
  that has the key writes copies for the others
  ([§9](#9-scope-keys-and-epochs)); nobody has to join again. If the epoch
  started after the newest root-signed version, the kit has to be used once more
  first. Until a device with the key was online, affected devices report wrong
  key files (`badKeys` in the sync status), do not write or read segments of
  that epoch, and approve nobody who may read the scope.
- **Data after a change of branch.** A device that leaves versions it had
  accepted marks them in the same transaction as due for a check
  (`sync_acl_branches`, [§20](#20-local-state)). Its next sync, before it
  applies anything, verifies again per scope what the scope was built from: the
  base snapshot, if it names a version at or after the fork, and every applied
  segment of other devices, back along the hash chain from its stream
  position. A segment counts if it passes [§13.2](#132-verification) under the
  selected chain (author, rights, epoch, key, purge rules) and that chain gives
  it the clock epoch it was applied with; cutoffs are checked as always.
  Segments recorded as void are checked as well. If all applied ones count and
  exactly the recorded ones are void, nothing is rebuilt. Otherwise the scope
  is rebuilt as after a revocation ([§17.4](#174-revoking-a-device)), with each
  stream required only up to the last segment that counts before the first
  rejected one; the rebuild passes over void ones. If the file of a recorded
  void segment is gone, its verdict under the new branch is unknown, and the
  scope waits as below. After a restore, recorded void segments may lie ahead
  of the position, out of reach of this check. Those naming a version at or
  after the fork are forgotten, so that they are read again and not passed over
  when the stream gets there.
  - **Base.** A header names its ACL version by number only. A snapshot naming
    a version at or after a fork the device knows is therefore invalid if a
    segment it covers is rejected, or if it holds a clock epoch its version
    does not have; this holds for every use of a snapshot. If it covers a void
    segment, the rules of [§15.1](#151-snapshots) decide. If a covered
    segment cannot be checked, the snapshot is used only if the device
    verified that stream itself up to the header's position (at or beyond it,
    on the same hash chain). Positions still due for the check do not count
    for this. The position of its own stream counts if the device never left a
    branch, or once its own stream was settled after it left one
    (`sync_streams`, `own_checked`, see below). A snapshot the device wrote itself needs
    no such proof ([§15.1](#151-snapshots)). Without the proof the snapshot is
    *not checkable*, and an approval pins one of the approving device's own
    instead ([§8.4](#84-rollback-protection)). Only a joining
    device takes the snapshot its checkpoint pins without this proof: the
    approving device had it.
  - **Changes a base may lack.** A segment may count on the selected chain
    although it was void on the lost branch. A snapshot derived there lacks its
    changes, and the header does not show it if a later segment of the stream
    counts on both. So a snapshot naming a version at or after a known fork needs
    a proof by replay, exactly like one that covers a void segment
    ([§15.1](#151-snapshots)), if a segment it covers counts, but a known lost
    version with the number the segment names would have made it void or given it
    another clock epoch. If a covered file cannot be read, any version its device
    could write under is taken as named. The proof is not needed if the lost
    version has a higher epoch of the scope than the snapshot, or commits to
    another key for one of its epochs: that branch cannot have produced it. Such a
    snapshot is no S0 either, except as the device's own base if a replay had
    proven it or the device wrote it itself. Having written a snapshot itself, here
    and for its use without a replay, is enough only if every segment concerned
    lies beyond the positions the device's state rests on
    ([§15.1](#151-snapshots)): up to there it did not apply the segments itself.
    The same limit holds for a base proven by a replay that rested on such
    positions. **Limits:** where the device knows no lost version with the number a
    segment names, it cannot see this case. The other way round, a device admitted
    only on the selected chain has no right in the lost version. If one of its
    segments names the same number, every later snapshot by others that covers it
    needs the proof, although none may lack anything; without a replay such a
    snapshot is not checkable.
  - **Values made up on a lost branch** *(added with #944, without a new format,
    schema or protocol version)*. A manipulated device that was an admin only on a
    lost branch may have written a snapshot there with values of its own, under the
    names of any devices. That one does not count under the selected chain. But
    another admin device, honest and an admin on both branches, may have started
    from it and written a snapshot that holds the values. No segment shows them, and
    no file has to be missing. So a snapshot needs the same proof by replay if
    - it may stem from a known lost branch (same epochs and keys as above) and names
      a version at or after the one with which that branch left the chain, and
    - a version of that branch lets a device write snapshots of the scope (`rw` on
      `admin` and on the scope), while the version of the selected chain with the same
      number does not; its head counts while there is no such version.

    Without the proof it is not checkable, not invalid. It is no S0 either. Where no
    device had that right only on the lost branch, nothing is replayed.

    The device needs no proof for a snapshot it wrote itself from a state that rests
    on a snapshot naming a version **before** that fork, and as the device's own base
    such a state serves as S0. For this it stores which version that is
    (`rests_acl` in `sync_scopes` and `sync_own_snapshots`): the one the base names, or
    for a base that was proven or is an own snapshot, the one of the snapshot its proof
    or its state began with; also after the check of an old base by a replay ("Bases from
    before the rule" below). Everything later the device derived from segments itself.
    Where that is not known, the proof is needed. After the update it is read from the
    file of the base. If that is gone, only a first snapshot of the club
    ([§15.4](#154-initial-snapshot)) is still known by its path: epoch 1, the HLC of ACL
    version 1, and an author that was an admin in that version. A file that is there but
    cannot be read, or is another one, leaves it unknown; the sync goes on.

    An ordinary promotion to admin starts a new epoch ([§9](#9-scope-keys-and-epochs)),
    so snapshots from after it are invalid on the selected chain anyway. What is left is
    a device **admitted** as an admin on the lost branch, which starts no epoch, and a
    promotion by an app version from before ADR 0011 of a device that could write the
    scope already.
    **Limits:** a lost version the device does not know cannot be seen here (#753). A
    device that was still an admin in the version before the fork may date a snapshot
    from a lost branch back to that version; it could have written the same one then.
    **What an honest club notices.** Nobody has to be manipulated for this rule to hold.
    It is enough that
    - a device was admitted or made an admin only on the lost branch, or
    - the **selected** branch revoked or demoted an admin while another change, made at
      the same time, lost: on the lost branch the device still was one.

    Then every snapshot of others from the fork on needs the replay, also those written
    on the selected chain. A former admin can also bring this about at any later time
    with a version that follows an old one. While the files are there that costs time
    only. If no snapshot from before the fork is left:
    - A device whose own state rests on one goes on writing snapshots and approving
      devices.
    - A device that left the branch and has to rebuild waits (*Fail closed* below). A
      new snapshot of an honest device does not help it, as it cannot prove that one
      either. It can be invited again by a device that can vouch.
    - A device that joins then works, but vouches for no snapshot itself.
    - If no admin device can vouch any more, **approvals stay blocked for good**, unless
      a snapshot from before the fork comes back with the segments after it. The way out
      is to hand the state over deliberately
      ([ADR 0014](adr/0014-knowingly-handing-over-an-unverified-state.md), #945 to #947,
      not built yet).
  - **Writing snapshots.** While the newest snapshot cannot be checked, a new
    one is due until the folder holds a usable one of this device that names
    the current ACL version ([§15.1](#151-snapshots)). A device writes none that
    it would not use itself by the rule above, and, except for an approval,
    none if the folder already holds one signed by it with the same ACL version
    and frontiers.
  - **Recorded void segments that a base covers.** The check and the rebuild
    also judge them anew under the selected chain, if they name a version at or
    after the fork and their files are there. One that counts now is no longer
    recorded, so that no admin device goes on warning about its author.
  - **Known forks.** For these rules a device remembers **every** valid version
    outside its chain that it sees, also of a fork that was already decided by then.
    *(Changed with #944; before, one per version number, and only if it followed a
    version of the chain.)* One left out could be the one that gave a device its right:
    a later version of a branch, or one of a sibling branch with the same number. There
    is no limit to their number, as a version above it would be hidden. An admin can
    sign any number; each of them was already read from the folder and verified on every
    sync, and the stored ones stay. When a device sees one for the first time, the
    snapshots its scopes started from are due to be checked once more (`base_due`, "Bases
    from before the rule" below), in the same transaction, except for scopes whose state
    rests on a snapshot from before the fork of that branch (`rests_acl`).
  - **Other scopes.** A rebuild can remove rows that rows of scopes it does not
    rebuild refer to, also of scopes the device may no longer read. These rows
    move to `sync_pending` with their field clocks in the same transaction, as
    if they had arrived first ([§13.3](#133-apply)); this holds after a
    revocation too.
  - **Fail closed.** If a segment or the base cannot be checked (file or key
    missing) or no base meets the rules, nothing is reset and the scope is kept
    in `sync_rebuild_pending`: incomplete, without new segments, tried again on
    every sync. Meanwhile an admin device approves nobody who may read it.
    The check ends in the transaction that finds nothing to rebuild or that
    rebuilds everything found, so an interruption repeats it. A restore makes
    it due again, since the backup may stem from the lost branch.
  - **Own changes** are applied again from history and outbox. Values that a
    purge accepted only on the lost branch had erased from the history are
    read back from the device's own segments, and the rebuild waits while
    these are unreadable; in changes not yet sent they cannot be recovered. The
    same holds for a purge behind the cutoff of a revoked device, also if no lost
    branch is known ([§17.4](#174-revoking-a-device)).
  - **Scopes no longer readable** under the selected chain cannot be checked.
    They stay pending and are rebuilt if the device may read them again.
  - A device that left a branch with an app version without this check makes up
    for it after the update, if the branch is recorded in `sync_acl_branches`.
    A change of branch by file hash in still older versions is not recorded.
  - **Bases from before the rule.** *(Added with #752, without a new format,
    schema or protocol version; the mark is local.)* An app version without the
    rule under "Changes a base may lack" may have started a scope from a snapshot
    that lacks changes, on joining or in a rebuild, and no later sync shows it.
    So after the update a device that knows a lost version, whether it had
    accepted it or not, checks once per readable scope the snapshot the scope
    started from (`sync_scopes`, `base_due`), before it applies anything. If the
    snapshot names a version before the fork, it passes, also if
    its author lost the right to write it since. So does one that may neither lack a
    change by that rule nor hold an effect that does not count, and with that one that
    covers nothing. Otherwise a replay
    decides ([§15.1](#151-snapshots)). What the device had proven or written itself
    until then vouches for nothing.
    - *Made-up values* *(added with #944)*: a base that may hold values made up on a lost
      branch (above) does not pass without a replay either, also if it covers nothing. If
      it is known that the device's state rests on a snapshot from before that fork, it
      cannot hold any. Since the bases of before had passed without this rule, migration
      67 makes them due once more, under the same condition.
    - *Effects that do not count* *(added with #939, local only)*: the snapshot may
      hold some if it covers
      - a segment known to be void, from its file or the record,
      - a segment recorded as invalid whose stream cannot be read in full now, or
      - a segment that cannot be read and may be void, by the two reasons under
        "What such a base proves" below. One of the device's own stream is no
        reason once that stream was settled, as its void segments are recorded then,
        or if the device is not known to have left a branch. A change of branch that
        an older app version did not record goes unnoticed here.

      A missing file alone is no reason here either. For a known void segment the
      record alone would not do: it stops snapshots and approvals as well, but the
      scope would not be rebuilt once a replay is possible again.
    - *Shown to be wrong* (the replay yields another state, or the snapshot
      covers an invalid segment): the scope is rebuilt as above. Without a usable
      base nothing is reset: it is kept in `sync_rebuild_pending`, without new
      segments, and tried again on every sync.
    - *Not decidable* (no replay is possible, or the file of the snapshot is
      missing, or that file or another one the check needs cannot be read now, for
      example because access to a network drive is denied): that is no sign of a fault,
      and anybody with access to the folder can cause it. What the device stored about
      the positions the snapshot covers counts only while its file is missing or
      another one, otherwise the header decides *(both since #936)*. While the file is
      there and cannot be read now, the snapshot stays due whatever is stored *(since
      #988)*. An approval also uses what is stored to tell who vouches for a position,
      and that in both cases ([§8.4](#84-rollback-protection), "Floors of earlier
      approvals"). The scope goes on
      receiving. It is rebuilt if another usable base is there; until then it is
      reported incomplete, stays due, and is tried again on every sync. If the search
      for that base meets a file that cannot be read now, it waits for the next sync.
      That takes nothing back: in this check of old bases, a fork it met before that file,
      or in a rebuild that then failed for another reason, is reported, and a scope
      kept in `sync_rebuild_pending` keeps its reason and its security warning until a
      search finds a fork or reads everything it needs in all scopes of the rebuild, also
      in those behind one without a base *(since #988)*. In any other
      search for a base, such a file makes the sync end with an error
      ([§13.1](#131-discovery), [§17.4](#174-revoking-a-device)).
      Meanwhile the device vouches for no snapshot, its own included, that may lack
      changes its base covers, and writes none of the scope; one it owes is written once
      the base passed. A snapshot that already waited for upload when the scope became
      due still goes up, and is judged like any other in the folder. An approval that
      would need a new one fails ([§8.4](#84-rollback-protection)): the base may also
      hold effects of void or invalid segments that no file shows any more.
    - *What such a base proves* *(added with #938, local only)*: nothing about
      another snapshot. The positions it covers came from its header, and later
      ones in these streams build on them; if it is not known what it covers, that
      goes for all but the device's own stream. So a snapshot that covers a segment
      that cannot be read is not checkable if only such a position speaks for it and
      the segment may be void. There are two reasons for that:
      - The snapshot names a version at or after the first known fork, and no version
        of the selected chain up to that one gave the segment's device the right to
        write the scope, so nothing of it there can count *(added with #953)*. This
        needs no lost version: the device may know only the first one of a branch it
        never followed, and the right may come from a later one.
      - A known lost version gave that device the right to write, and a segment that
        counts there would not count alike under the version of the selected chain
        with the same number: that one does not give the right to write, has another
        epoch of the scope, another key for it or another clock epoch, or the device
        is an admin only in the lost one, so that a final erasure would not count.
        The snapshot must be one that may stem from that branch ("Changes a base may
        lack") and name a version at or after the fork of **that** branch. That is
        the first lost version whose `prev` is in the selected chain, found by
        following the hashes; if one in between is not known or cannot be read, the
        first known fork of all is taken. So a snapshot from between two forks is not
        suspected because of the second one. The number of the lost version may lie
        above the one the snapshot names: its author may have left the branch for a
        shorter one and kept the data. A lost version above the head counts as
        possible for every snapshot from its fork on. Once the chain reaches its
        number, the comparison above decides; the growth of the chain alone clears
        nothing *(since #953)*.

      Nor is a snapshot checkable, whatever the device could write, if it covers a
      segment that was recorded as invalid below the base and whose stream cannot be
      read in full now *(added with #939)*. This does not apply to a snapshot that names
      a version before the first known fork: by its header it does not stem from a lost
      branch (one dated back is a limit named above), so the device judges it as if it
      knew none, by the segments at its frontiers and without reading those below. An
      invalid one below it then goes unnoticed, as on any other device.

      A missing file alone is no suspicion: if the device could write on both
      branches alike, the snapshot is used. The rule also holds for the device's own
      snapshots, and the base serves neither as S0 nor to replace itself. A rebuild
      for another reason ([§17.4](#174-revoking-a-device)) may still use it if no
      other base is left; it stays due then, unless it passes the check by now.
    - *A scope marked as not verified* ([§15.1](#151-snapshots), "State that was never
      verified") *(added with #971)*: the check runs as for any other scope, and the base
      may pass, for example because the device knows no lost version. That ends `base_due`,
      but **never the mark**, and neither does a change of branch, with or without a
      rebuild. While the base cannot be checked, the device does not look for another one:
      that would verify the state as little, and the scope would be rebuilt on every sync.
      It is not incomplete for that reason, but reported as not verified. It is still
      rebuilt together with `members.core`, for a revocation, after a change of branch, or
      if its base is shown to be wrong; the mark stays then too.

    In both cases changes of the device itself are still sent. A scope stops being
    due only when its snapshot passed or in the transaction that rebuilds it from
    another one, so an interruption repeats the check. If the device stores another lost
    version while the check or the rebuild runs, the scope stays or becomes due: it was
    judged without that version *(since #936)*. A scope the device may not
    read is checked once it may again. Every restore makes the check due again if
    either database knows a lost version. Without one nothing is checked.
    A device that learns of a lost version later checks its bases again then ("Known
    forks" above, *since #944*). **Limits:** if the selected chain let a
    device write at any time up to the version a snapshot names, a segment of it
    that cannot be read and does not count only because of a lost version this
    device does not know goes unnoticed. The same goes for a final erasure by a
    device that had the right to write, but was no admin, and for a segment with
    another epoch or clock epoch. Also unnoticed: a device that several opposing
    fork decisions moved from a lost branch to a third one, which left the chain
    earlier, and back may write a snapshot that names a version before the fork of
    that lost branch and still holds data from it. The other way round, a snapshot
    can be suspected although it lacks nothing and holds nothing void: if the
    selected chain takes the right to write from a device only after the version the
    snapshot names, a known lost version with the number of that change left it the
    right, and the file of a segment the device wrote before is missing. From the
    files that is the same as a segment of the lost branch. The scope waits until the
    file is back, as below. Nor does a base that covers segments pass without its file,
    also on an honest device that joined after the fork and then learns of a harmless
    lost version: which segments and which version the snapshot names is known for
    certain only from its header, and letting it pass on the stored positions alone
    would end the check for good on what may be wrong. Until the file or another usable
    base is there, the scope is incomplete, and the device cannot approve others if it
    would have to vouch for the scope itself. A scope that is not decidable may stay
    incomplete although it lacks nothing. If the file of a segment that may be void
    never comes back, a device that started from such a base stays affected, also when
    another admin device writes a good snapshot: that one does not reach the segment,
    and taking it could discard changes. It goes on receiving and sending. An admin
    device that is not affected can admit devices. If all are affected, the recovery kit on a fresh device gives one that
    never saw the state, but only as long as the folder holds a snapshot that covers
    no such segment, normally the first one of the club, and every other segment
    after it. Without that, approvals stay blocked until an admin can take over such
    a state deliberately (issue #945). The same holds if only the file of the base
    never comes back while the newest snapshot cannot be checked and no other one is
    usable, or if the snapshot covers a known void segment and no replay is possible
    for good, although the device may have proven it before. Nothing is lost
    meanwhile: every device goes on receiving and sending, nothing is discarded, and
    the scope stays due. Only if something else, like a revocation with a lower
    cutoff, asks for a rebuild and no usable base is left, or if the void segment
    comes back exactly at the position the base names, which shows the base to be
    wrong, while the first snapshot is missing, the scope receives nothing until there
    is a usable base; nothing is lost then either.
- **Own stream after a lost branch**
  ([ADR 0010](adr/0010-own-stream-after-lost-acl-branch.md)). Own segments
  written under a losing branch may be void for the others
  ([§13.2](#132-verification)). They pass over them, so that later segments of
  the device count again. A device **settles** each own stream of a scope it may
  read once after it left a branch, after a restore and after the update to an
  app with this rule, whether a change of branch was recorded or not
  (`sync_streams`, `own_checked`):
  - It checks all its segments, from the files waiting for upload or from the
    folder, and records which ones are void. `sync_streams` still holds the last
    segment it **wrote**, which the next one follows; the last one that
    **counts**, which goes into frontiers and floors, is the one before the
    recorded run.
  - The changes of void segments go from the history back into the outbox, with
    their original HLC, unless all columns of the change are in own segments
    that count or in the outbox already, with the same HLC. The same HLC alone is
    not enough, as such a copy may hold only the rest a purge had left: then the
    whole change goes back, in place of an entry that waits with less of it. Of a
    change in several void segments the copy with the most columns goes back. The
    next segments carry the changes; a device ignores the columns it has already.
    One exception: values the person had erased before the change was sent, with a
    purge that was never sent, are not sent again ("Final erasures never sent").
    For a note of such a purge from before the device stored whether it was sent, the
    exception is narrower: after a restore, if the restored history lacks the change,
    or the own segment that counts and holds its rest, the same HLC is enough. That
    stays so if this segment is read back before the stream is settled ("Own purges
    the history lacks"): its history entries are marked until then
    (`sync_history.read_early`).
    **Limit:** the whole change goes out once more after a restore while a purge that
    counts is not applied again: because it was made by another device, because
    its file or a later one of the own stream could not be read by then, so that the
    hash chain does not lead to it, or because the scope has no starting state yet.
    An older file that is missing does not matter ("Own purges the history lacks").
    The change is encrypted as every one, and the purge erases it again on every
    device that has it.
  - **Own purges the history lacks** (issue #789). After a restore a later own
    segment that counts may hold a purge that takes values from these changes. The
    device MUST apply it before such a change goes back into the outbox or into the
    local data: it reads each own segment that counts, holds a purge and is missing
    in its history back ([§8.4](#84-rollback-protection)), in the transaction that
    settles the stream or rebuilds the scope. Otherwise somebody who holds that
    file back right after could make the device send the erased values. From then
    on it does not need the file for this any more. The changes stay marked as
    under "Changes taken back while a purge counts", so nothing of them is lost if
    the purge stops counting. The device does not hold the scope back while such a
    segment is missing: whoever can write to the folder could prolong that for any
    time. A purge in a void segment has no such effect.

    The outbox of the backup may hold such changes too, and a missing file of an
    older own segment keeps the stream from being settled. So before each time it
    writes segments of a scope, the device also reads back every such segment it can
    reach along the hash chain from its own position, with or without a branch left
    and also while a rebuild is pending (issue #837). It passes over a segment it
    cannot check now, for example without its key, if the file is there. A purge
    behind a segment that every other device refuses does not count, as far as the
    device can check that segment: not if it lies in or below the gap, or its key is
    missing. The stream does not become settled by this, and `settled_seq` stays. The
    scope remains incomplete as long as the history lacks own segments. If it lacked
    only the purge, the scope is not incomplete any more, although the file of an
    older segment is still missing. After a branch was left the stream then stays
    unsettled until that file is back, and until then the device writes no snapshot
    of the scope ([§15.1](#151-snapshots)). In a scope whose data has to be checked
    first after a change of branch nothing is written, and the purge waits for that
    check.
    **Limit:** once a purge has taken values from the history, a rebuild after another
    change of branch needs the own segment with these values, as without a restore.
    While its file is missing, the scope is held back then ("Fail closed").
  - **Erased values.** Values erased by a purge that counts stay erased, also while
    that purge waits for its row after a rebuild. Values erased only by a purge of
    the lost branch come from the segment itself. No file is changed and no `seq`
    skipped or used again.
  - **Reading own segments.** The device opens an own segment with the key of the
    selected chain. If that does not open it, or the device lacks it, it uses a
    key that `key_checks` of a version in `sync_acl_branches` commits to: from
    `sync_keys`, `sync_key_drafts` or `sync_spare_keys`, or from its own files under
    `keys/<scope>/<epoch>/`. Such a key MUST NOT be used for segments of other
    devices or for writing, and it changes no verdict: whether a segment counts
    follows from the selected chain alone.
  - **Changes the history lacks** (after a restore). They are taken from the void
    segment, applied to the local data and put into the outbox. Their clock epoch
    before the next rule is that of the version of the lost branch the segment
    names, if it gives the device `rw` and commits to the key; of several the
    lowest, and without one that of the selected version with this number. If the
    segment does not open because a key is missing, the stream is not settled,
    the scope is incomplete, and the sync status names scope, epoch and folder of
    the key (`missingOwnKeys`, for `MISSING_KEY`). The way out is to bring the
    device's key file back from the bin or version history of the folder, or else
    a new admission with a backup made before. If a key file is there but cannot
    be read, the device waits without naming it.
  - **Changes the history holds** do not wait for a key. If the segment does not
    open because the key of an epoch the selected chain uses is missing, maybe
    for good, they go back into the outbox from the history, and the entry names
    the segment as below, since the key may still arrive.
  - **Clock epochs** ([§12](#12-hybrid-logical-clock)). Changes in own segments
    that count get the clock epoch of the version the segment names in the
    selected chain. A change that goes back into the outbox, and one that already
    waits there from before the device left a branch, gets the clock epoch of the
    newest version in which the device has `rw`, whose clock epoch is not above
    that of the change and whose key epoch is the current one; without such a
    version, that of the head. The same holds for any waiting change whose clock
    epoch no version of the chain has in which the device may write. For a purge
    the version must also give the device `rw` on `admin`, as it is sent under
    that version. Without `rw` in the head only waiting changes with a clock
    epoch above the head's are changed. If a clock epoch changes, the scope is
    rebuilt in the same transaction, with all readable ones if it is
    `members.core`, because an old change may have beaten a later one of another
    device. Other scopes are handled one by one. Without a usable base, or after
    an error, nothing changes: the scope is incomplete, the changes concerned
    wait, new ones are sent, all scopes go on receiving, and the next sync tries
    again. While the own stream cannot be settled, changes that need another clock
    epoch wait in the outbox too.
  - **Final erasures that do not count** ([§15.3](#153-erasure-gdpr)). An own
    `purge` in a void segment is sent again only if the device was an admin ever
    since it was confirmed, its history holds the purge and it has not noted it
    before ("Deletions to repeat"). As the version of the confirmation counts the
    ACL version the segment names, not the head, and the rule is that of "Final
    erasures never sent" (issue #799): a loss of the right on the selected chain
    after the fork, or on a branch the device left, spends the confirmation. For the
    latter the device keeps with its sent purge which versions it had left when the
    purge was confirmed (`sync_history`, `purge_left`), since it takes the purge back
    only after it left the lost branch. If that is not known, as for a purge read
    back from its file, all versions left count. A header names the version by number
    only. Which one it is, is clear if exactly one version outside the selected chain
    with this number has the epoch of the segment and gives the device `rw` on the
    scope and on `admin`, if the device had accepted it, and if every known version with
    this number can be read. Otherwise the confirmation counts as spent: at worst the
    deletion is confirmed once more. A purge that is sent again waits in the outbox
    with this version and these versions left, so a later loss spends it too.
    In all other cases the device leaves the purge out of the rebuild of the scope,
    which happens in the same transaction and brings the erased values back, and
    never sends it: also not once it is an admin again, since erasing needs a
    confirmed action. A purge the history lacks is known
    only from the file. It may be one the device had only noted before, read once
    more because a segment is still missing
    ([§8.4](#84-rollback-protection)), and whoever can write to the folder can
    hold that file back for any time. An admin device therefore does not send it
    either and only notes it. It is not applied; if the local data still has it
    applied, the scope is rebuilt without it as above. The other changes of the
    segment are sent, an ordinary deletion of the row among them. If a value the
    purge erased from the history cannot be read back from an own segment, nothing
    changes and the scope waits. A change of the row sent before the purge is sent
    again in full. One that still waited then has lost its purged columns ([§15.3](#153-erasure-gdpr) rule 5), so it
    overwrites nothing with erased values, but what it set there is lost, also a
    field cleared on purpose. Only a new row carries erased values (`''` or `0`),
    in the columns it cannot exist without; they win over an older value of a
    row somebody else made with the same key.
  - **Purges of other devices that do not count.** A change that still waited when
    the device applied another device's purge is sent without the purged columns,
    before and after the purge stops counting, so it does not overwrite a value of
    the others with an erased one. In a table whose key names other rows
    (attendance, SEPA mandate, membership years) somebody else may have made the
    row with another value. There a new row loses the columns it cannot exist
    without too, and the device decides when it sends the row. It leaves them out
    only if it knows that a change of another device that counts makes the row: one
    in its history that sets all of them, up to the cutoff if that device is
    revoked, or a clock of a device that is not revoked on each of them. Otherwise
    it MUST send them with the erased value. That the author of the purge had the
    row proves nothing: it may have had it from this very device, or from one
    whose changes do not count any more. Without the row a purge that counts would
    wait for it on every other device for good, and the devices would differ.
    If the change of the other device stops counting after the row was sent without
    these columns, the row is missing after the rebuild; the device then sends it
    once more with the same HLC and the erased values. A new row of any other table
    always keeps the columns, with the erased value: its id is new, so nobody has
    an older value.
    Limits: what the change set in these columns is lost, unless a void segment
    still holds it (next but one point). If nobody has another value, the row
    exists with the erased one, also if the purge does not count, until somebody
    enters it anew. The erased value overwrites an older one if the device cannot
    tell when it sends that the older one counts: the change was not read in yet, or
    the row came with a snapshot and its author is revoked, or the author's clocks
    were replaced by this change or by the purge. That only shows if the purge does
    not count. If the sending device has the row itself, it MUST apply the change to
    it with the erased values when it sends them, by the normal field rules, so that
    it ends up with the same value as the others. As long as the device may
    not write, or is never used again, the row stays missing on the others and a
    purge that counts waits there; a row somebody makes anew with that key is then
    erased at once.
  - **Final erasures never sent.** The confirmation of an own purge that waits in
    the outbox is spent once the device is no admin any more. From then on the
    device MUST NOT send it, also not once it is an admin again. The outbox entry
    holds the ACL version of the confirmation (`sync_outbox`, `purge_acl`) and
    the versions the device had accepted and left by then (`purge_left`). The
    confirmation is spent if the device is no admin in a version of the selected
    chain from that one on, or in a version it had accepted and left since, which
    is one not in that list, or there with another `left_at`. If the version of
    the confirmation is on a branch left, the versions after the fork count; if it
    is not known, all that list the device. No times are compared for order, since
    the clock of the device may have been changed in between. Limit: a version
    left before the confirmation, accepted again and left once more at the very
    same millisecond of a clock set back counts as left only before. So the rule also holds if the device
    lost the right and got it back between two syncs, only on a branch that lost,
    or before it restored a backup in which the purge still waits. Such a purge is
    undone as above: it is removed from the outbox, its row is noted, and the scope
    is rebuilt without it, in one transaction. Leaving it applied would be no way
    out: snapshots of an admin device carry its mark to the others, the row would
    ignore every later change of others on this device alone, and nobody could
    repeat the deletion there. Other changes of the row made before the purge and
    still waiting are sent without the values it took, including those taken back from
    a void segment: nobody has these under the selected chain, and the user wanted
    them erased. The values themselves are lost. That stays so for good
    (issue #829): the device notes the HLC of each of these changes
    (`sync_erased_changes`), already when the purge takes values out of the outbox,
    and that the purge was never sent (`sync_undone_purges`, `sent = 0`). It MUST NOT
    send more of a change noted like that than the purge had left, whether the change
    comes from the history, a void segment or the outbox of a backup; if nothing is
    left, nothing is sent. If the local data, the history or the outbox holds more,
    as after a restore, the device removes it with a rebuild in the same transaction,
    so that all devices end up with the same data. Until that is possible the change
    waits and the scope is incomplete. An own segment with the whole change that
    counts again after another change of branch is read as usual. Changes of other
    rows, and later ones of the same row, are not affected. If the purge itself was in
    an own segment (`sent = 1`), a void one as a rule, none of this holds: the values
    come back, and the changes go out in full. That is the case too if a backup brings
    such a purge back in its outbox. While an own segment that the history lacks cannot
    be read, it is not known which of the two holds, and the purge waits as below.
    Limit: a purge that waits is dropped by restoring a backup from before it. If it
    was not undone and noted by then, the values the backup has are sent. While the
    scope cannot be rebuilt, or a value the purge took from the history cannot be read
    back, the purge stays applied on the device, the scope is incomplete and no snapshot of it is written, but the purge
    is not sent and holds neither the own stream nor other changes up.
  - **Changes taken back while a purge counts.** A change goes back into the
    outbox without the columns of a purge applied on the device, also of an own
    one that was never sent, and loses them there if the purge comes later. The
    entry stays, even with no column left, and is marked (`sync_outbox`,
    `taken_back`), since the void segment still holds the whole change. An empty
    one is not sent, not counted and holds no snapshot back. A rebuild after
    which the purge does not count any more (its author revoked with an earlier
    cutoff, or another branch selected) completes it from that very segment
    (`taken_from`), never from a later one, which may hold only the rest. While
    its file, or the key of an epoch the selected chain uses, is missing, the
    rebuild waits. If the rest of the change was sent
    meanwhile, it is sent once more in full with the same HLC: a device that has
    a column of it already ignores that one. If the segment with the rest becomes
    void too, the rest replaces the empty entry, which goes on naming the first
    segment. Two things do not come back: the
    columns a new row cannot exist without, if they were sent with the erased
    value (after another device's purge in a table whose key names other rows only
    if nobody else was known to make the row, see above), and purged columns of a
    change whose void segment no key of the
    selected chain opens (the chain does not use its epoch, or has another key
    for it), if the device has no key of a lost branch for it either. Nothing
    waits for that: the change counts as never sent, with what is left of it, and
    an empty entry is removed.
  - **Deletions to repeat.** The device stores table and key of the row of each
    own purge it left out, with the HLC of the purge, never a value
    (`sync_undone_purges`). A purge with a noted HLC MUST NOT be sent, also not by
    an admin device: a backup from before may hold it in its history or its outbox.
    It is undone as above then. A later purge of the same row has another HLC and
    is sent; several can be noted for one row. An own entry from before the HLC was
    stored stands for each own purge of the row that comes back from a void segment
    or waits in the outbox of a backup when that is restored: these are noted with
    their HLC, and at worst the deletion is confirmed once more. An admin device
    also stores each row that was erased before a rebuild, after it left the
    branch or after a revocation ([§17.4](#174-revoking-a-device)), and is not
    after it, whoever made the purge. Such an entry has no HLC and holds nothing
    back. The sync status
    names these rows (`undonePurges`) until they are erased again, and the row of
    a purge that is never sent also while it is still applied here. It leaves out
    a row that does not exist on the device or whose scope it may not read, but
    the entry stays, as the row may still arrive. A restore keeps the entries of
    both databases.
  - All of this is one transaction. If something of it is not possible, nothing
    of the stream is taken back, its history stays, and the next sync tries
    again.
  - **Order.** After a change of branch the device writes no segment in a scope
    while its data still has to be checked or rebuilt for that reason, also if it
    has no own segment there: a new change may build on data that does not count.
    Its changes wait in the outbox, and the scope is incomplete. This is decided
    per scope; only `members.core` holds all others back, as they are rebuilt with
    it. Once the check is done the device settles the stream and then writes. If
    the rebuild of one scope then fails with an error, the others are still
    settled and sent. A rebuild that waits because of a revocation alone holds
    nothing back, but the stream is settled after it. A scope that waits for both
    is held back until it is rebuilt, whichever came first and also if the device
    could not read it in between: that its data is unchecked is stored apart from
    the revocation. Files that wait for upload are uploaded in any case.
  - While an own stream is not settled and holds a void segment, the device
    writes no snapshot of the scope, because its state contains changes that do
    not count.
  - **No `rw` in the head.** Nothing is sent and nothing dropped. The changes
    stay in the local data and in the outbox until the device gets the right.
    The sync status names the scope and their number (`unsentAreas`).
  - A device MUST NOT write an op with `purge` unless it has `rw` on `admin` in
    the version the segment names, as the whole segment would be void, and in the
    head. It is never sent then ("Final erasures never sent").
- **Implementation status.** A stream is not settled if the history lacks the
  changes of a void segment and there is no key for it, if the key the selected
  chain has for a segment written with `rw` and the right epoch is missing (then
  it is not known whether it counts), or if one of its files is missing or names
  a version above the head. The user interface does not show `undonePurges` yet. Also not
  implemented: raising the chain with the kit (ADR 0010, section 3), the way out
  for a missing own segment (section 5), and the backup and the number of unsent
  changes before a new admission (section 6). In these
  cases the changes stay on the device that made them, and nothing is deleted. A
  purge the device may not send keeps its clock epoch. Unlike ADR 0010 says, new
  changes are still sent then, as before, once the data of the scope was checked:
  they do not depend on the void ones, and until the missing parts exist nothing
  would end the wait.

### 8.4 Rollback protection

Devices MUST remember the highest accepted ACL version and its hash. They MUST
NOT accept a lower or different chain unless it is explicitly selected by a
root-signed fork resolution under [§8.3](#83-concurrent-acl-edits). Such a
resolution may lead to a lower version number than the one accepted before.

A new device has no prior high-water mark. During enrollment, the approving
admin MUST provide an authenticated checkpoint containing `club_id`,
`root_sign_pub`, the ACL version that admits the device and its full hash,
plus for each scope the device can read either the path and complete-file
SHA-256 hash of the newest valid snapshot of the scope (`kind: "snapshot"`)
or, if the folder holds no valid snapshot of the scope and the admin's device
cannot write one, no snapshot (`kind: "streams"`). In both cases it names per
stream a position (`seq` and complete-file hash; sequence `0` has a `null`
hash): the admin's own verified position at approval, or, with a pinned snapshot, the higher of
that position and the snapshot's header frontier, because the snapshot may
come from another admin device the approving admin is behind. If the
admin's verified chain names the header's `seq` with a different hash,
approval fails with a security warning. These positions are a **floor**:
the new device reports
a scope complete only when every floor is reached, and it MUST NOT infer the
current state solely from the files returned by the transport. If the admin's
app cannot use the newest valid snapshot as a base (for example while the
application of purges is gated, [§15.3](#153-erasure-gdpr)), approval fails;
the admin never pins an older snapshot instead, with one exception
([ADR 0010](adr/0010-own-stream-after-lost-acl-branch.md), section 4): if
newer snapshots are *not checkable* ([§15.1](#151-snapshots)), it pins the
newest usable one it wrote itself, whatever other ones are newer, if that is
less than 30 days old by its HLC. One whose HLC lies more than the maximum
drift of [§12](#12-hybrid-logical-clock) ahead of the wall clock is passed
over. If there is none, or the newest is too old, it writes and uploads a new
one first and pins that. If it cannot (no `rw` on the scope, a stream or a file
that waits, unsent changes, a state it cannot vouch for (§15.1), or an own HLC
that runs further ahead than the maximum drift), approval
fails before the ACL version is written and names the scope. A snapshot that
contradicts a position the admin verified still stops the approval, also behind
one that is not checkable.

**Reachable start.** *(Added with #943, without a new format or protocol version:
it changes only when an admin device approves and which snapshot it pins.)* The new
device reads each stream file by file from what is pinned. One missing file would
hold it for ever, in the access list already and never complete. So the admin device
names a start only if the new device can reach every floor from it:

- For each stream whose floor lies beyond the header frontier of the snapshot, every
  segment file after that frontier up to the floor is in the folder. The stream of a
  revoked device needs every file up to its cutoff, also if the floor lies before
  that ([§13.2](#132-verification) rule 6). Files no floor needs do not count: void
  segments behind the last one that counts, and files beyond a cutoff. A void segment
  before the floor does count, since the hash chain runs through it. The device lists
  the folder for this and reads no file, so it does not notice a file that is there but
  damaged.
- If one is missing, the device writes and uploads a snapshot of its own first and
  pins that, by the conditions above. The HLC of the new one lies behind the one it
  replaces. **The floors are never lowered for this:** they stay at least at the header
  frontiers of the replaced snapshot, also in later approvals ("Floors of earlier
  approvals" below). If the files up to those are missing as well, the new one would not
  help, and the approval fails.
- With no valid snapshot in the folder the device writes one too. It names
  `kind: "streams"` only if it cannot, if all files from segment 1 up to the floors are
  there, and if the base of the scope is not due to be checked
  ([§8.3](#83-concurrent-acl-edits)).
- A device that has not reached every floor of its own checkpoint in a scope approves
  nobody who may read it, whoever wrote the newest snapshot.

If no such start is found, the approval fails before the ACL version is written and
names the scope:

| Error | Reason |
|---|---|
| `SNAPSHOT_GAP` | A segment file the new device needs is missing, and the device cannot write a snapshot that closes the gap. Names the first missing file, and the device that vouches for the position if that is a single other one |
| `SNAPSHOT_SEGMENT_MISMATCH` | The newest snapshot is not checkable ([§15.1](#151-snapshots)), and the device has no usable one of its own and cannot write one now, or that one would not reach the floors. The same code stands for a segment file that does not match the newest snapshot |
| `SCOPE_NOT_STARTED` | The device has no starting state of the scope, its state there was never verified ([§15.1](#151-snapshots)), its base has to be checked, an own floor is open, own segments are missing, or it owes a snapshot ("Snapshot owed" below) it cannot write or upload now |

The device checks all scopes before it writes a snapshot for any of them. It also checks
whether it could write one, and whether that one, also an owed one, would be a start. So
an approval refused for one of these reasons writes none. Two cases are not covered: the
folder changes in between, or the upload of a new snapshot fails. A valid snapshot is
then left in the folder or waits for upload, and no device is admitted.

If an approval was interrupted after its ACL version was written, the same rule holds
when it goes on: as long as it finds no start, every sync reports the reason, no
checkpoint is written, and the new device waits. It goes on once the file is back or the
device can write a snapshot; the admin may also revoke the new device. A checkpoint that
is stored already is uploaded unchanged.

**Floors of earlier approvals.** *(Added with #967, local only.)* A later approval by a
device never names a lower floor than an earlier one by the same device, as long as a
device that vouched for it still counts (below). Otherwise a
device that replaced the snapshot of another admin device with its own could start the
next new device from that one. If the files in between vanished meanwhile, the new device
would count as complete although it lacks a change. So the device records per stream
who vouched for a position, each device with its highest one
(`sync_start_floors`): itself, if it read the stream up to there, and the author of the
snapshot the approval looks at for each stream in its header, also where another device
vouches for a higher one. It does so before it writes a snapshot that closes a gap
behind another one, and before the ACL version. Each approval starts from the highest of the recorded positions
that count, its own ones and the header frontiers of the snapshot. What of a record
counts follows from the accepted ACL:

- For a revoked device at most the cutoff counts, and nothing without one for the scope.
- What the author of a snapshot vouched for counts while that device may write snapshots
  of the scope. After that its snapshots are not valid either, and it may have made the
  position up. What another device vouched for still counts.
- A position the device only took over from the snapshot its state started from is
  recorded under the author of that snapshot, not under the device itself. Which
  positions that are is read from the header of that snapshot, and from what the device
  stored about it only while the file is missing or unreadable *(since #989)*. If the
  device proved the snapshot itself ([§15.1](#151-snapshots)), only the positions that
  proof rests on count as taken over, as stored with it; while these are not known, or
  the snapshot is due to be checked, again all its header covers. If neither the file nor a
  stored value is there, the device itself counts as having read the position: it never
  names a lower floor than it read itself because of that. A file that cannot be read
  now does not stop the approval for this reason.
- Of its own stream the device records only what others vouched for. It knows its own
  position, which no restore lowers, and void segments at the end may lower it.

If the device read a stream itself up to a recorded position, went back to a backup since
and has not itself read that far again, a snapshot of another device that names a
different segment there is a contradiction as above: the approval fails with the security
warning (`SNAPSHOT_CONFLICT`). That also holds if the device meanwhile started again from
another device's snapshot that reaches that far or further: otherwise a made-up hash in
such a snapshot would pass. The warning names the author of the snapshot. That one may be
honest, if the device of the stream signed two different segments there; this device
cannot tell. The warning ends

- once the author of the snapshot is revoked,
- once the device of the stream is revoked with a cutoff below that position, or at it
  with the hash the snapshot names,
- once this device itself has read the stream that far again, or a segment behind the
  snapshot it started from if that reaches as far, or
- once the newest snapshot does not contradict any more, for example as it names a higher
  position in the stream or is one of this device.

If nothing else speaks against the author of the snapshot, or the warning names several
authors one after the other, do not start with revoking an author: first check the device
of the stream, or let another admin device approve.

**Limits:**

- A snapshot this device owes ("Snapshot owed" below) is written before the newest one is
  looked at. If that is one of another device, an approval neither names nor records
  positions only that one knows.
- An older snapshot of a second admin device behind the one the approval looks at is not
  recorded, even if it names the same position. So once the author of the newer one is
  revoked, that position may not count any more, unless the older file is still there.
- If this device read a stream itself and then rebuilt the scope from another device's
  snapshot without proving it ([§15.1](#151-snapshots)), only the author of that one
  vouches for the positions the snapshot covers, unless an approval recorded this
  device's own word before.
- The other way round, this device can vouch for a position it did not read: if the file
  of the snapshot it started from is missing or unreadable during an approval and the
  stored positions are not known or too low, or if it started from a snapshot of its own
  that had taken the position over. A made-up position then counts also after its author
  is revoked. This stays so once the file can be read again, as the record is kept. What
  ends that is revoking the device of the stream ("Ways out" below).
- This device's own snapshots are not compared with the recorded positions it read itself.
  So if it went back to a backup, rebuilt the scope from a manipulated snapshot and then
  wrote one of its own, another hash can pass at such a position without a warning.

A restore keeps the higher position of both databases, so the record also holds after a
backup without the change. The record is local: another admin device does not know it, nor
does this one know a position that it saw only in a snapshot and never named. Whoever may
write to the folder can therefore still hide the end of a stream from an admin device that
never saw it, by deleting files and snapshots.

**Ways out of a refused approval.** If the reason is a missing file, bringing it back ends
the refusal, for an own floor after the next sync. If it never comes back:

- **Another admin device approves**, if it holds the changes. It can write the snapshot
  this device cannot. Once its snapshot is the newest, this device can approve as well.
- **If only one admin device vouches for the position and that one is suspect, revoke that
  one first.** The path in the error names the device of the stream, which may be honest:
  any admin device can make up a position in its stream. If exactly one other device
  vouches for the position, the message names it as well. Once it is revoked, its word
  does not count any more, and the stream's device and its changes stay. An admin device
  that took the position over into a snapshot of its own vouches for it too; the message
  then names no device. If the position
  was real, nothing shows the missing change after that, so this is not the way out if
  the file is merely late.
- **Revoke the device in whose stream the file is missing** and invite it again, if the
  position is not in doubt. The
  cutoff lies at the position this device verified, so nothing behind it is needed any
  more. Changes of that stream this device never received are lost to the club, unless
  another device still has them. If the device was revoked before, its cutoff cannot be
  lowered. Then only the other ways remain.
- **Recovery kit on a fresh device** ([§17.5](#175-recovery)), if no other admin device
  is left. That one has recorded no floors. It starts from the newest valid snapshot and
  lacks what that one lacks.

Two cases differ:

- **Open own floor with a fork.** If the device saw that the author of a stream signed
  two different segments at one of its own floors, or behind its pinned snapshot, the
  floor is never reached ([ADR 0005](adr/0005-enrollment-checkpoint.md), sections 6 and
  7), and no file helps. The ways out: revoke the device with the forked stream with a
  cutoff below the fork, which lowers the floor and drops the finding at the next sync;
  let another admin device approve; or revoke this admin device and invite it again.
- **Newest snapshot more than an hour ahead.** If the HLC of the newest valid snapshot
  lies further ahead of the wall clock than the maximum drift of
  [§12](#12-hybrid-logical-clock) and a file behind it is missing, no device can write one
  behind it, and the error is `SNAPSHOT_GAP`. Another admin device finds the same snapshot
  and does not help. The approval works again once the file is back, once the snapshot is
  less than an hour ahead, or once its author is revoked, as the snapshot is not valid
  then.

The checkpoint is a signed JSON body, framed like a segment, encrypted with
age to the joining device only and written to
`checkpoints/<device_id>/<checkpoint_id>.ckp`. The approving admin device
shows an eight-digit confirmation code derived from the plaintext. The new
device first **fixes** the single checkpoint file it finds (after decryption,
framing and the binding to its own request pass) and accepts no other file
for this join. It then shows a four-digit receipt of the fixed ciphertext;
the admin device releases the code only after the receipt typed in matches
the file it wrote. Only then is the code read out over the authenticated
channel of [§17.2](#172-inviting-a-device) and typed in. The new device
then checks
the code, the pinned genesis, the ACL chain up to the named version and the
admin's signature and authorization, and pins the checkpoint. Floors,
fallbacks, deviations and the exact formats:
[ADR 0005](adr/0005-enrollment-checkpoint.md). This protects against rollback
relative to the admin's checkpoint; folder-only transports cannot prove that
no later files are being withheld.

**Restoring a database backup.** The local state of [§20](#20-local-state)
lives in the same database as the data, so restoring a backup would also
restore older high-water marks. The rules above, the `seq` rule of
[§11.3](#113-writing) and the HLC of [§12](#12-hybrid-logical-clock) still
apply across a restore. Before the restored database is used, the device
carries over from the database it replaces: the accepted ACL chain with its
version and hash (a newer chain in the backup MUST extend it, unless the
device had left that chain for a branch the root key selected), the competing
versions of undecided forks and the versions left ([§8.3](#83-concurrent-acl-edits)), the position and
hash of each own stream and the files still to upload, the used and withdrawn
state of invites, the scope keys and key drafts, the records of who may have a
key ([§9](#9-scope-keys-and-epochs)), the clock epochs, the HLC
and the enrollment checkpoint with its floors not yet reached, on admin
devices the records of the checkpoints they wrote or planned, and the
scopes whose rebuild is pending ([§17.4](#174-revoking-a-device));
the higher value always wins. If either database had left a branch of the ACL,
or the backup's chain is replaced by another one, the restored data is due to
be checked again ([§8.3](#83-concurrent-acl-edits)). The recorded void segments
([§13.2](#132-verification)) of both databases are kept: they say something
about files, not about positions, and the device passes over a run only where
it follows the stream's position. So are the invalid segments found below a base
([§15.1](#151-snapshots)), each for the base it names, and the known types of pinned
snapshots, each for the file it names. The same goes for whether a snapshot holds the
changes it claims to hold, each with the ACL version it was checked under, so that what a
backup brings from a lost branch does not count. That a scope reached all its floors once stays
recorded only if both databases say so ([§20](#20-local-state)). Quarantined streams are
checked once more, as
[§13.2](#132-verification) says. The record of the device's own snapshots and
of how it accepted its bases ([§15.1](#151-snapshots)) is dropped, since it
describes another state of the database. The positions of the **other** devices'
streams are not carried over: they belong to the restored data, and the next sync
reads on from them. With higher ones it would skip changes the restored data
lacks. Until a sync has gone through a scope, its positions count as not known
when a device is removed ([§17.4](#174-revoking-a-device)); every restore sets
this for all scopes (`sync_scopes.unread`), also one that leaves the club
blocked. Purges of the replaced database
([§15.3](#153-erasure-gdpr)) are applied to the restored data as well, so that
a backup never brings erased values back. The other way round, a purge either
database has noted as not counting stays noted with its HLC, also in marks kept
from an earlier restore, and is not sent if the backup still holds it
([§8.3](#83-concurrent-acl-edits), "Deletions to repeat"). With the note go whether
the purge was ever sent and the HLCs of the changes it took values from before they
were sent. So values the person erased do not reach anybody through the backup either
("Final erasures never sent"). Marks of an app version without these details stay
readable. A switch to a blocked database that stays blocked adds the notes to it and
to the marks it keeps. If the replaced database's purges
are readable but applying them fails, the restore is refused. If its state
is unknown or unreadable, the blocking path below applies and the app warns
that erased values may be back in the restored data. Own files the backup
still wanted to upload at a `seq` the replaced database had already used are
dropped. The state of the
replaced database is read only after nothing can write to it any more (no
sync run or admin action is in progress); if a running one does not end
within 30 seconds (for example while the folder is unreachable), the restore
is refused and nothing changes. The carry-over, including `unread` and a
block, MUST be complete and on disk before the restored database takes the
place of the replaced one; if that cannot be ensured, the replaced database
stays in use. So after a crash or power loss at any point the device uses
either the replaced database unchanged or the restored one with everything
carried over, never a restored one without it. If the marks cannot be carried over
safely — the backup belongs to another club or device identity, its newer ACL
chain does not extend the replaced one, it holds a different own segment at an
already used `seq`, its own stream is further along without its next pending
segment chaining to the replaced database's last one, or the replaced
database's state is unknown or unreadable — the device MUST NOT read from or
write to the transport for that club, and admin actions fail before anything
is written locally. The marks of the replaced database are kept (invites only
with their id and used state), so restoring that database again lifts the
block; a joining device can also cancel its join. Marks that come with a
backup are never trusted. Starting, joining, recovering or leaving a club
forgets kept marks. After a restore, an admin device treats every invite
that is open in the restored database as withdrawn (marker removed) and
discards pinned join requests, and a joining device discards its joining
state and, once it may write to the transport, deletes its request,
challenge and reveal as when cancelling
([§17.2](#172-inviting-a-device)), because a backup may predate an issued
or fixed challenge
([ADR 0006](adr/0006-safety-code-commitment.md), section 7). This is local
behaviour only; files and formats do not change.

**Keys of the same epoch after a restore** (issue #771). After a fork both
databases can hold different keys of one epoch
([§9](#9-scope-keys-and-epochs)). A restore MUST NOT overwrite either: the key
the backup has may be the only copy, and the device's own segments may need it.

- The key of the replaced database takes the place in `sync_keys`, and its draft
  the one in `sync_key_drafts`. A different one of the backup moves from there to
  `sync_spare_keys`, still encrypted for this device. Spare keys of both
  databases are kept, however many there are. This is part of the carry-over: if
  it fails, nothing changes.
- On the next refresh the device checks the spare keys against the accepted ACL.
  The one it commits to changes places with the one in `sync_keys`, so that the
  key of whichever branch the root key selects is there without a file in the
  folder. A key stored twice is deleted once.
- A spare key that was a draft is deleted by the same rule as any draft if the
  device may not read the scope ([§9](#9-scope-keys-and-epochs)).
- All others stay until the device leaves the club. They serve only to read own
  segments of a lost branch ([§8.3](#83-concurrent-acl-edits)).
- When a new epoch starts, one for which a known version outside the accepted
  chain commits to a spare key counts as used, as for a drafted key.

**Reading own segments back** (issue #523). After a restore the positions of the
device's own streams are those of the replaced database, but the restored data
lacks the changes of the segments since the backup. Other devices have them. At
the start of every sync run, before it writes segments, the device therefore
reads them back:

- An own segment is *missing* if its `seq` is not above the own position and
  `sync_history` holds no change of it. Nothing more is stored, so this also
  holds after a crash, after another restore and for databases restored by an
  older app version.
- The device takes each file from its uploads, otherwise from the folder, and
  follows the hash chain from its own position down to the lowest missing
  segment. It then checks each missing segment by [§13.2](#132-verification),
  like any other reader, and applies it in ascending order, one transaction per
  segment: with the original HLC and the clock epoch of the segment's ACL
  version, by the usual conflict and purge rules, and with its history entries.
  A change the restored outbox still holds is removed from it there, so that it
  is not sent twice. That holds only once the segment is read back: while its
  file or key is missing, the next run sends the change from the outbox again
  under a new `seq`, with its original HLC. The data stays the same on every
  device; the history then shows the change twice. Values that an own purge has
  erased since are not sent again, if that purge can be reached (below).
- Positions are never changed by this.
- **Snapshot owed.** Reading back changes the state behind positions that stay
  the same. An app version before this rule may have written a snapshot after
  the restore that names the own position without these changes, and the newest
  valid snapshot is where a new device starts
  ([ADR 0005](adr/0005-enrollment-checkpoint.md), section 2). With every segment
  read back the device therefore records, in the same transaction, that it owes
  a snapshot of the scope (`sync_streams.snapshot_owed`). A device that may
  author snapshots of the scope then writes one at the end of the next sync run
  that allows it ([§15.1](#151-snapshots), "Periodic snapshots"), also when the
  thresholds are not reached and a snapshot of its own with the same frontiers
  and ACL version is in the folder. The mark is cleared in the transaction that
  queues the snapshot for upload, so exactly one is written. The debt ends only
  when that file is in the folder: while a snapshot of the scope that this
  device wrote still waits for upload (`sync_uploads`), after a failed upload or
  when the app stopped in between, the scope counts as owed as well. Before the
  device names a snapshot of the scope in an enrollment checkpoint, it MUST
  upload such a waiting file, and write and upload an owed snapshot. If it
  cannot, the approval fails before anything is written (`SCOPE_NOT_STARTED`),
  for as long as that lasts: a device that cannot write a snapshot of the scope
  (a stream of the scope waits or is quarantined, a rebuild is pending, or
  another condition of [§15.1](#151-snapshots)) admits no device that may read
  it meanwhile. A restore keeps the mark and the waiting files of both
  databases.
- **Corrected snapshot** *(added with #687, local only)*. The incomplete snapshot
  stays in the folder. It would be the newest usable one again if the corrected one
  vanished (a cloud client, a folder set back), became invalid (after a change of
  branch, [§8.3](#83-concurrent-acl-edits)) or could not be checked any more (while
  the base of the scope is due to be checked). So the device stores the HLC of the
  corrected snapshot per scope (`sync_streams.snapshot_floor`), in the transaction
  that queues the snapshot and clears the mark. From then on its **own** snapshots
  of the scope with an earlier HLC do not count for it:
  - An approval does not name one. If no other snapshot is usable, the device
    writes and uploads a new one first. If it cannot, the approval fails before
    anything is written. It never names kind `streams` instead: the initial
    snapshot ([§15.4](#154-initial-snapshot)) may be one of those passed over, and
    its data is in no segment.
  - A scope without a valid snapshot from that HLC on, by any device, is due
    ([§15.1](#151-snapshots), "Periodic snapshots"), so the next sync run that
    allows it writes a new one. An older one of another device is not enough, as
    that device may have started from the incomplete one. The new one lies after
    the HLC, so the scope is not due again next time.
  - None vouches for itself as a recorded own snapshot ([§15.1](#151-snapshots),
    "Own snapshots").

  The value never falls. Reading segments back again raises it to the HLC of the
  snapshot corrected then, and a restore keeps the higher one of both databases. It
  drops a value that is no HLC; if none is left, the device owes a snapshot again. A
  change of branch, a rebuild and a check of the base leave it alone. The device
  clock continues after it, so that every new snapshot counts, also if the clock ran
  ahead when it was stored. Without a stored value all own snapshots count.
  Whether a snapshot of another device is valid is judged as before, an approval may
  name it, and nothing in the folder changes.
- If a file or key is missing, a hash does not fit or a segment does not count,
  nothing local is dropped. The scope stays incomplete, also in the sync status,
  and the next run tries again. Meanwhile the device MUST NOT write a snapshot
  of the scope or admit a device that may read it, because its position would
  claim changes it lacks. New changes are still sent.
- A scope without a starting state or with a pending rebuild waits for these.
- **Purges first** (issues #789 and #837). One kind is read back earlier, by the
  same checks: a missing segment that counts and holds a purge. That happens in the
  transaction that settles the stream or rebuilds the scope, and otherwise right
  before the device writes segments of the scope: also with a gap further down, out
  of order, before the stream is settled and while a rebuild is pending. The hash
  chain from the own position has to lead to it. So the purge acts before changes of
  void segments come back and before the outbox of the backup is sent
  ([§8.3](#83-concurrent-acl-edits), "Own purges the history lacks"). The other
  missing segments follow as usual, and until then the restrictions above hold.
- After the device left a branch of the ACL, its own segments may be void. They
  are read back once the own stream is settled
  ([§8.3](#83-concurrent-acl-edits)); until then the scope stays incomplete with
  the restrictions above. A void segment whose changes were taken back
  into the outbox is not missing. Up to which `seq` that happened belongs to the restored
  data (`sync_streams.settled_seq`) and is not carried over from the replaced
  database. Settling sets it to the last segment before the first one that
  counts and that the history lacks, also if it was higher: such a segment may be
  void after the next change of branch, and its changes would then be passed
  over. Once no own segment is missing any more, it is raised to the own
  position, so that a void segment sent again long ago is not read once more: its
  key may be gone by then. This protection holds only once everything is read
  back. While a file or key of a segment that counts is missing, or if the sync
  ended before, a void segment is read again after the next change of branch. Its
  changes are then compared by HLC and not sent twice, and a purge in it that was
  only noted is not sent for other reasons: the history lacks it, and it is noted
  ([§8.3](#83-concurrent-acl-edits), "Final erasures that do not count"). Both are
  local state; other devices see nothing of it.

**Changes missing below a position** *(added with #996, local only;
[ADR 0015](adr/0015-incomplete-snapshots.md), section 6)*. A device that started from an
incomplete snapshot of another one lacks the same changes, although its positions name
them, and so do its own snapshots. So each device looks for them, per scope, at the end
of the pull:

- It follows the stream of each other device from its own position down by the hashes,
  and reads the segments it did not apply itself: those without an entry in
  `sync_history`. A recorded run of void segments is passed by its hashes. It checks each
  by [§13.2](#132-verification), and takes nothing of a removed device's stream that does
  not lead on to its cutoff.
- Of these segments it applies those that change something, in the order of their HLC,
  with their own HLC and clock epoch, by the usual conflict and purge rules. So a newer
  change of the device itself stays, also one that waits in the outbox. They get history
  entries like received ones, the device clock follows them, and a purge is listed with
  the author of its segment ([§15.3](#153-erasure-gdpr)). The others get no entry: the
  state held them already. The base and its file are not needed for this.
- That happens in one transaction, in which the device also records that it owes a
  snapshot ("Snapshot owed" above). The new one raises `snapshot_floor`, so its earlier
  ones do not count for it any more. If the changes are larger than 32 MiB uncompressed,
  it takes several transactions, each with whole segments, and the scope counts as looked
  at only with the last one.
- **Positions are never changed.**
- It looks once after the update, after each start or rebuild, after a restore or a switch
  of the database, whatever the database says itself, and after leaving the branch of the
  access list it did it under (`sync_scopes.filled_acl`, [§20](#20-local-state)). Until
  then it MUST NOT write a snapshot of the scope or name one in an enrollment checkpoint.
  An approval looks first.
- A void segment it reads on the way is recorded like one below the own base
  ([§15.1](#151-snapshots)), in the same transaction and before an approval chooses a
  snapshot. The file of the base is not needed: the hashes lead there from the device's own
  position.
- An invalid segment ends the stream before it, so nothing above it is applied. That also
  holds for one that is remembered as invalid (`sync_base_invalid`), below whatever base it
  was found, while it cannot be read or judged. The device waits for the file then. An
  invalid segment it finds itself on the way is remembered like a void one, with the version
  of the access list it was found under. Here it counts only while that version is on the
  accepted chain: on another branch the segment may be valid.
- If the file of the base is there, the device checks it first
  ([§15.1](#151-snapshots), "Snapshots that lack changes") and remembers the result: a
  later change may hide in the state what the base lacks. Without the file it remembers the
  segments that changed the state as ones the base lacks, in the transaction that applies
  them.
- The state is *complete* if no own segment is missing and every segment could be read and
  judged, or the base is remembered as complete. The device's position in the stream of
  each removed device also has to lead on to the cutoff by the hashes. A snapshot the
  device writes from such a state is remembered as complete in the same transaction. It
  stays so when old segments are gone.
- Otherwise a segment that is missing, cannot be read, or cannot be judged yet stops
  nothing else. What lies above it is applied, and the scope counts as looked at. The
  device goes on writing snapshots and approving, as every other device finds the same
  gap. It looks again once that file, key or ACL version is there, and once after a restart.
- A scope without a starting state or with a pending rebuild waits for these. A scope
  marked as not verified is completed too; its mark stays, and no ordinary snapshot is
  written.

Limits. The incomplete snapshot of an older app version stays in the folder as a
valid file; nothing in the format marks it. It is no longer the newest one once
its author has read back and synced, and a device without a pinned checkpoint
starts from the oldest valid snapshot and replays every segment. Another admin
device cannot tell it from a complete one, so until its author has synced with
this version, an approval by another admin device may still name it. A device
that restored a database holding all changes after an older app version wrote
such a snapshot reads nothing back and owes nothing. If the corrected snapshot is
removed from the folder later, the incomplete one is the newest again for other
admin devices until its author has synced. A valid snapshot of another device, also
one newer than the corrected one, does not prove that it is complete: a device that
started from the incomplete one lacks the same changes until it takes them ("Changes
missing below a position" above), and so do its snapshots from before (issue #685).
If the initial snapshot is gone, the incomplete one may be the oldest, or an approval by
an old app version may name it. A joining device adds the missing changes from the
segments in both cases ([§15.1](#151-snapshots), "Snapshots that lack changes"), so it
starts with all data *(since #997)*. An app version from before that stays incomplete
with a security warning. If a segment is gone as well, the two snapshots may still
differ, and the device does not start. So it is for a scope without an entry *(since
#998)*. If no other snapshot shows what is missing, the device starts and reports that it
cannot rule out that changes are missing ([§15.1](#151-snapshots)). A **rebuild** may also
take the incomplete one as its base, together with the missing changes. If a segment is gone,
it does so only if the device then still has every change it had before *(since the second part
of #998)*; otherwise nothing is reset ([§17.4](#174-revoking-a-device)). Compaction
([§15.2](#152-compaction)) is not implemented; its replay check has to refuse such a
snapshot as a base.

Not implemented yet: starting such a scope from a snapshot if the own segments
were compacted ([§15.2](#152-compaction)).

**Switching to another database file** (issues #582 and #589). The person
can also choose another file as the database in the settings, for example an
older copy.

- **Same club and same device identity** in both databases, or in the chosen one
  and in the marks the database in use so far keeps from an earlier block: the
  rules of a restore above apply, with the database in use so far as the
  replaced one. That covers the block, what lifts it, open invites and a pending
  join. Two cases differ, because a restore writes to a copy and a switch to the
  person's own file:
  - **Refused switch.** If the chosen database cannot be checked and the marks it
    would be checked against are not those of an unblocked club in the database
    in use so far (that one is blocked, or has no club and only keeps marks), the
    switch MUST be refused. Those marks may belong to another club, and the
    chosen file may be healthy. Neither database changes, and the one in use so
    far stays in use. To go on, its block is lifted first; a refusal lifts none.
  - **Kept block.** If the chosen database is blocked and the marks it keeps are
    ahead of those it is checked against in anything that never goes back (ACL
    chain, own positions, scope keys, clock epochs, used invites, the enrollment
    checkpoint), it stays blocked with its marks; the switch goes ahead, so that
    the data stays within reach. If both are ahead in something, contradict each
    other or belong to different clubs or devices, or the kept marks are
    unreadable, the switch is refused as above, since either state would be lost.
    The two are not merged: the same own `seq` may have been used in both. The
    HLC only ever goes up. Kept marks of the chosen database may come from a
    foreign backup, so they only keep a block and never lift one.
- **Anything else** (another club, another device identity, no club in one of
  them, or no database in use before): the switch goes ahead without a new
  block, a block of the chosen database stays, and nothing of one database gets
  into the other, with one exception. The chosen database, also one without a
  club, may keep marks from an earlier restore or switch. If they are of the
  club and device identity whose marks the database in use so far holds or
  keeps, and these go on from them, they are replaced by the newer ones, and the
  HLC is raised. Otherwise they would go stale while the club goes on elsewhere:
  on the way back they would block the current database, and an older copy
  raised to them would use a `seq` again. They are not deleted, as they are also
  what lifts a block and what an older copy is checked against. Marks are never
  lowered: if the newer ones are behind in anything that never goes back, or
  contradict them (another segment at the same `seq`, an ACL chain without
  their version), the kept ones stay.
- In both cases every scope of a club in the chosen database counts as unread
  (`sync_scopes.unread`, [§17.4](#174-revoking-a-device)).
- **The file already in use**, also through a link or another spelling of its
  path: its sync state does not change.

The state of the database in use so far is read only after nothing can write to
it any more, and the switch does not change that database, so the same rules
apply when it is chosen again. The carry-over, including `unread` and a block,
MUST be on disk before the path of the chosen database is saved, and the path
MUST be saved before that database is used. If a step fails, the database in use
so far stays in use and its path stays saved. So after a crash the device never
starts with a chosen database that lacks the carry-over.

Limits. The device does not notice a file replaced outside the app, a path
changed in the configuration file, or a second computer working on a copy of the
same database. The marks are lost if the switch goes by way of a third database,
or if the database in use so far could not be opened; in these two cases
`unread` still makes the app ask before a removal, but an own `seq` can be used
again. Likewise, kept marks are not raised if the switch to their database goes
by way of a third one that knows nothing of the club; switching from there to
the current database is then refused, and an older copy raised to them can use a
`seq` again.

## 9. Scope keys and epochs

- Each scope `S` and epoch `e` has a random 32-byte key `K(S,e)`.
- `K(S,e)` is wrapped with age for each **active device that may read `S`**,
  and for `root`, and stored as `keys/<S>/<e>/<recipient-id>.age`.
- When a device is granted read on `S`, it receives `K(S,e)` for **all epochs
  `e` up to the current one**, so it can read history (exception: "Key of a lost
  branch" below).
- When a device loses read on `S` (revocation or role change), an admin device
  MUST:
  1. create a new epoch for `S`,
  2. wrap the new key for all remaining readers and `root`,
  3. publish the new epoch in the next ACL version.
- The same MUST happen when a device that is listed and active in the version
  the change follows **gains rights** on `S`
  ([ADR 0011](adr/0011-new-epoch-when-a-device-gains-write-rights.md)): it has
  `rw` on `S` in the new version and did not have it before, or it has `rw` on
  `S` and on `admin` there and did not have `rw` on `admin` before. Otherwise
  segments, purges and snapshots it prepared before would count
  ([§13.2](#132-verification)). Rights are compared, not roles, so this also
  holds for changed permissions of a role and for the recovery kit. Several
  reasons in one version start one epoch per scope. A new device gains no rights
  in this sense.
- **The current key is with a non-reader**
  ([ADR 0012](adr/0012-new-epoch-when-a-key-is-with-a-non-reader.md)). Key files
  are written before the ACL version. If that version is never published or
  loses, a device keeps keys its role does not allow. So in **every** new
  version, whatever it changes and whoever signs it, `S` gets a new epoch if a
  device that may not read `S` in that version, also a revoked or unlisted one,
  may have the key of the epoch current in the version it follows. A device
  counts if one of these names it:
  1. a key file of that epoch in the folder, or a key copy with the `<check>` of
     that key. Only the name counts. Other names are ignored.
  2. the author's own record: before it writes the first key file, a device stores
     scope, `key_checks` entry and recipient of each file. If that fails, nothing is
     written.
  3. a known version, in the chain or beside it, with the same `key_checks` entry
     for that epoch that lets the device read `S`.

  Keys of earlier epochs are no reason. Several reasons start one epoch per scope
  and version, so a file somebody else put there costs at most one.
- **Fallback.** If an epoch is needed only by the previous point and the folder
  does not allow it, the author tries once more with the first epoch that is
  free then, and otherwise publishes the version **without** it. Anyone who can
  write to the folder could otherwise stop admissions and the recovery kit. Before
  that it adds the devices to its record (at most 16 ids per key that no version
  lists), and an app MUST name the scopes and devices to its admin until a new
  epoch has begun, or say that the folder could not be checked. There is **no**
  fallback for an epoch with another reason, nor for a device this version
  revokes: if it may have the current key of any scope, or nobody can check it, the
  scope gets a new epoch or the change fails. Anything but a directory in place of
  the current epoch counts as not checked. Errors of the local database, a missing
  file of a used epoch for a new reader and a cancelled change also publish nothing. A version is
  signed anew after each try, after checking a confirmed state again.
- **Limits.** What was written before the new epoch stays readable for the device.
  If no version follows the aborted attempt, so does what is written after it.
  Another admin device does not know the attempt if the device's key file is gone
  and the version never reached the folder: then the next change belongs on the
  device that made the attempt, or a device that may read the scope is removed
  and admitted anew, which always starts an epoch. App versions from before this
  rule store nothing and start no such epoch.
- The new epoch is the first one after the current epoch for which the folder
  holds **no file at all**, with a new key; it can be more than one higher
  ([§8.2](#82-validity) rule 4). Files under an earlier epoch come from a branch
  that lost a fork ([§8.3](#83-concurrent-acl-edits)), an aborted attempt or
  somebody else, and MUST NOT be replaced. Only when they are byte for byte the
  device's own of an unpublished attempt, for recipients that all remain, may
  that epoch be used, and only under the conditions of "No attempt that left a
  reader out" and "No key from before a raise" below.
  `key_checks` commits for every skipped epoch to the key of
  the lost branch if the device has it, else to one it has or creates. At most 64
  epochs are skipped; beyond that the change fails. Nothing that counts on the
  chain is ever encrypted with the key of a skipped epoch (one that no version of
  the chain has as its current epoch), so a device that lacks it can still grant
  read on `S`.
- **Key of a lost branch.** What was written on a lost branch may be encrypted
  with its key. If known versions outside the chain commit to the key of a
  skipped epoch, a device MUST NOT be given that key, now or as a new reader
  later, unless **each** of them lets it read `S`. One alone is not enough, since
  a device that another one revoked may have signed it. `root` always gets the
  key, and files already in the folder stay. If **no** known version commits to a
  key the author of the new version already had, its own version may have been
  published right before a crash and be gone from the folder. When it skips the
  epoch, the author MUST NOT give that key to a device other than those it wrote
  it for before, and if that leaves out a reader, to no later reader either. If
  it has no record of them, it counts only itself as one and stores that. A device
  that only receives the key of a skipped epoch, such as one admitted with the
  recovery kit, did not keep it back and gives it to later readers. A device that
  cannot tell whether it drafted the key keeps it back: one that used the kit with
  an app version from before this rule, one that passed the key on, lost the right
  to read `S` and got it back with the kit, and one that skips an epoch with a
  received key of a version it does not know any more. The reader left out lacks
  nothing that counts on the chain and does not wait. A device without a record of
  the key that did not sign the version that skipped the epoch counts as one that
  only received the key, even if it drafted it.
  **Limits:** an app version that still needs the keys of skipped epochs has to be
  updated on a device left out. An admin device with an app version from before
  this rule goes on giving the key to every reader, so the rule protects only once
  all admin devices are updated. Other devices do not know that an author kept a
  key back ([ADR 0009](adr/0009-acl-fork-decision-and-skipped-epochs.md), section 5).
- **No attempt that left a reader out.** For the same reason the author MUST NOT
  use the files of an unpublished attempt again, but MUST skip its epoch, if they
  may leave out a device its version removed. With the files the device stores the
  number and hash of the ACL version the attempt follows. It uses them again only
  if it knows that version and each device that could read `S` there and has no
  file of the attempt can read `S` in the version followed now, but not in the new
  one. From then on they count as an attempt of the version followed now. A device
  that could not read `S` in the stored version, for example one admitted since, gets
  the missing file. An attempt without a stored version, from an app version before
  this rule, is never used again.
- **Blocked epochs.** Anything but a directory in place of `keys/<S>/<e>`, for
  example a file or a link, makes epoch `e` occupied like a file in it. It is
  skipped, and nothing there is deleted or replaced. Key files of a **skipped**
  epoch that cannot be written are left out, also for new readers. Every file of
  the **new current** epoch, and of every epoch that was in use, is still
  required: without it nothing is published. An entry that gets in the way after
  the epoch was chosen fails the change, and the next attempt takes another
  epoch. Any other error, such as a full disk, a missing permission or a folder
  that cannot be reached, stops the change without using up an epoch, except
  where the next point asks for a new key. A reader treats a blocked path as a
  missing key file: it does not stop the sync, and only a scope whose used epoch
  is affected waits.
  **Limits:** whoever may write to the folder can still hold up a new epoch, and
  so a removal, e.g. with entries under more than 64 epochs or in place of
  `keys/<S>` or `keys` itself. On a network drive with permissions per person, a
  directory `keys/<S>/<e>` that others may not read or write does the same, also
  if it is empty. The change then fails, the device is **not** removed, and it
  goes on reading. The way out is to withdraw that person's access to the folder
  first and then to clear the entries. An app MUST ask to delete an entry only if
  it has verified that the entry holds no keys (`KEY_ENTRY_BLOCKED`): it is no
  directory, or the directory could be listed, no known version uses its epoch,
  and no file in it can be a key file, a copy of one or one being written. It
  shows the name only if the name is plain ASCII and short. What it may not read
  or write needs its permissions back instead (`KEY_ENTRY_DENIED`), also if no
  known version uses the epoch; once it can be read, it is an occupied epoch like
  any other, or free if it is empty. If nothing is left that can be deleted
  safely, the change fails without such advice (`KEY_CONFLICT`). An unknown epoch
  with key files, or one that cannot be read, may belong to a version that has
  not arrived yet, since key files are written before it.
  App versions from before this rule cannot start an epoch past a blocked one,
  and as readers stop the whole sync at a file in its place.
- **Missing keys at the start.** Before a device starts or rebuilds a scope of
  its enrollment checkpoint, it needs the key of every epoch up to the current
  one, except of skipped ones. The key of any other epoch that is missing or
  does not match `key_checks` keeps the scope waiting with a security warning,
  even if no file in the folder needs it. Only the accepted chain says whether
  an epoch is skipped, never the folder. The device MUST check it anew on every
  attempt, as the epoch may be in use on another branch. **Limit:** app versions
  from before this rule also wait for the keys of skipped epochs.
- **No key from before a raise.** Nobody can tell who knows the key of an
  unpublished attempt. So it MUST NOT become the key of a current epoch if a
  device gains rights on `S` in the new version, nor if one may have gained them
  since: with the files of an attempt the device stores its **base**, the
  `key_checks` entry of the epoch of `S` that was current in the version the
  attempt follows, and it uses the attempt again only if this is the entry of
  the current epoch in the version it now follows. An attempt without a base,
  from an app version before this rule, is never used again. In all these cases
  the key is new, and the epoch is skipped if the folder holds files for it.
- An ACL version MUST NOT be published unless the key files of its new epochs
  hold exactly the bytes its author wrote, read back directly before. The
  author keeps each new key until the accepted ACL commits to it. Then it
  stores the key like any other if its role may read `S`, and otherwise MUST
  delete it: the readers and `root` have it (exception in the next point). A wrong
  or missing key file of a skipped epoch is not reported, since nothing needs
  that key; **limit:** app versions from before this rule warn about it. Reasons
  and alternatives:
  [ADR 0009](adr/0009-acl-fork-decision-and-skipped-epochs.md).
- An author without that right also deletes the key if a version on a branch the
  root key decided against commits to it, unless such a version let it read
  `S`. In that case the key also stays if the accepted ACL commits to it for a
  skipped epoch: the author's own segments on that branch may need it. Any other
  key it drafted stays.
- **Key copies.** If a device knows a version outside its accepted chain whose
  `key_checks` entry for `(S, e)` differs from the accepted one, and `e` was the
  current epoch of a version of its chain, the key file names of `e` may hold
  the other key. A member device that has the accepted key then writes it as
  `keys/<S>/<e>/<recipient-id>.<check>.age` for `root`, unless that file exists.
  It MUST NOT write one for a device unless the newest root-signed version of
  its accepted chain has epoch `e` or a later one of `S` and both that version
  and the newest accepted one let the device read `S`. Otherwise a revoked
  admin could sign a version that keeps itself active and get the new key
  ([ADR 0009](adr/0009-acl-fork-decision-and-skipped-epochs.md), section 5).
  Missing copies are written again on every refresh. A device, and the
  recovery kit, reads this copy if its key file is missing or does not match
  `key_checks`, and checks the copy against `key_checks` as well. The key file
  itself is never replaced. App versions from before this rule ignore the copy:
  they go on as before and need the update to read that epoch.
- A device keeps the keys of other branches it holds. If it would need room
  for a third key of the same epoch, it first writes the one it gives up as a
  copy for itself. If that fails, it keeps the keys it has, reports the error
  and a wrong key for this epoch, and goes on with everything else. An epoch
  counts as used if a known version outside the accepted chain commits to the
  key the device drafted for it, even if the folder has no file there any more:
  the device skips it and MUST NOT replace that draft with a new key. A restore,
  which has no folder at hand, keeps further keys on the device instead
  ([§8.4](#84-rollback-protection)).
- Writers MUST encrypt new segments with the current epoch from the newest
  ACL they know.
- A segment encrypted with an older epoch is still accepted if its author was
  authorized (see [§13.2](#132-verification)). This is intentional: devices
  that were offline during the epoch change must not lose their work.
- Epochs control confidentiality; `clock_epochs` in the ACL control conflict
  ordering. They are independent.
- **Size.** A key file or key copy has at most 4 KiB *(since #1007)*. Readers stop
  reading there, and a larger file counts as one with a wrong key. An age file with
  a 32-byte key for one recipient has 232 bytes, and the rest is room. A device MUST
  NOT write a larger one: if it holds a key from a larger file that an older app read,
  it wraps the key again before it writes the copy for itself. A larger key copy that an
  older app put into the folder is not read any more. That is very unlikely, as the app
  itself only writes files of 232 bytes.

The `admin` scope has a key for future use (club settings). ACL files
themselves are not encrypted, because every device must be able to verify
permissions. They contain names of people with access, not member data.

## 10. Change operations

An op changes one row. Plaintext JSON:

```json
{
  "t": "members",
  "pk": { "id": "0190f5d0-..." },
  "hlc": "0000019a1b2c-0003",
  "set": { "first_name": "Erika", "last_name": "Mustermann", "number": 1042 }
}
```

| Field | Meaning |
|---|---|
| `t` | Table name. MUST be a table of the segment's scope. |
| `pk` | Primary key columns and values. Composite keys for junction tables. |
| `hlc` | Timestamp of the change ([§12](#12-hybrid-logical-clock)). |
| `set` | Columns with their new values. |
| `purge` | Optional. List of columns to erase, or `["*"]`, see [§15.3](#153-erasure-gdpr). Needs the schema version of [§16](#16-schema-evolution) that introduces it. |

Rules:
- **Insert** is an op whose `set` contains all non-null columns. Exception: a
  column with an SQL default MAY be missing if nobody chose its value. The
  field then has no clock on any device, every device fills in the default
  ([§13.3](#133-apply) step 3), and a value chosen on another device wins even
  if it is older. The app omits `condition` of `inventory_item_status` this
  way. If somebody later chooses the value that equals the default, the op MUST
  contain it although the stored value does not change.
- **Update** contains only the changed columns.
- **Delete** sets `deleted_at` to an ISO-8601 UTC timestamp.
- **Restore** sets `deleted_at` to `null`.
- Ops MUST NOT contain `updated_at`. Each device derives it locally.
- Values are JSON strings, numbers, booleans or `null`. Money is integer cents.
  Dates are ISO-8601 strings.
- A number in `pk` or `set` MUST be representable as a signed 64-bit integer
  or as a finite IEEE-754 double. A number outside both ranges (for example
  `1e700`, which would read as infinity) makes the op malformed; readers
  reject the segment ([§13.2](#132-verification) rule 9) or snapshot that
  contains it like any other malformed file. NaN and infinity have no JSON
  form, so writers cannot produce them.
- Rows of append-only tables are inserted once and never changed.

## 11. Segments

### 11.1 File format

```
magic       4 bytes   "OCM1"
hdr_len     4 bytes   big-endian uint32
header      hdr_len bytes, UTF-8 JSON
ciphertext  remaining bytes minus 64
signature   64 bytes  Ed25519 over (magic || hdr_len || header || ciphertext)
```

Header:

```json
{
  "club_id": "0190f5c2-...",
  "device_id": "abcd...",
  "scope": "members.core",
  "seq": 42,
  "prev": "sha256:<b64 of the complete previous segment file of this stream>",
  "epoch": 2,
  "acl_version": 7,
  "schema": 1,
  "nonce": "<b64, 24 bytes>",
  "hlc_min": "<hlc>",
  "hlc_max": "<hlc>"
}
```

- `prev` is `null` for `seq` 1.
- The hash chain makes deleted or swapped segments detectable.
- A segment's `prev` is SHA-256 of the complete preceding `.seg` file,
  including its signature. An ACL's `prev` and file-name hash are SHA-256 of
  the exact preceding ACL `.json` bytes; its `.sig` is verified separately.
  ACL hashes are full-length; a truncated digest MUST NOT be used to select or
  validate an ACL.

### 11.2 Encryption

- `plaintext` = gzip of a JSON array of ops.
- `ciphertext` = `XChaCha20-Poly1305.Seal(key = K(scope, epoch), nonce, plaintext, aad = header bytes)`.
- Using the header as associated data binds it to the content.
- A fresh 24-byte nonce MUST be obtained from the OS CSPRNG for every segment.
  It MUST NOT be derived only from `seq` or `device_id`: scope/epoch keys are
  shared across devices. A retry MUST upload the identical serialized segment,
  not encrypt the same sequence again with a new nonce.
- The exact header bytes are both AEAD associated data and part of the signed
  bytes. Readers MUST reject malformed framing. `hdr_len` MUST be at most
  65,536 bytes, ciphertext at most 16 MiB, and decompressed plaintext at most
  64 MiB; enforce each limit before allocating or decompressing untrusted input.
  So a segment or snapshot file has at most 16,842,824 bytes, and no device reads
  further. A larger file counts as a damaged one in the same place: it holds up
  its own stream and is retried and then quarantined ([§13.2](#132-verification)),
  or it is no valid snapshot ([§15.1](#151-snapshots)). It is no read error, which
  could end the sync *(everywhere since #1002)*.

### 11.3 Writing

- A device collects local ops in its outbox ([§20](#20-local-state)).
- It flushes the outbox into one segment per scope:
  - after a few seconds without new changes, or
  - when the outbox exceeds 1 MiB, or
  - when the app closes.
- What goes into a segment MUST be read from the outbox in the transaction that
  writes the segment. A purge applied before that has already taken its values
  out of the outbox ([§15.3](#153-erasure-gdpr) rule 5), so no new segment
  holds them.
- The same transaction MUST first check that the newest version of the ACL chain
  the sync works with is still the accepted one, and that the key is the one the
  version named in the segment commits to in `key_checks`. If another version was
  accepted meanwhile, for example because this device just removed another one, it
  writes nothing: no segment, no `seq`, no history. The changes stay in the
  outbox, and this is no error. The next sync reads the chain again and sends
  them. Each skipped sync takes another validly signed version, so nobody who can
  only write to the folder can hold changes back this way.
- A segment MUST contain at least one op.
- `seq` MUST be strictly increasing by 1 per stream, without gaps. A device
  MUST persist the next `seq` before uploading. After a crash it MUST NOT reuse
  a `seq` with different content. If an upload fails, it retries with the
  identical file.

## 12. Hybrid logical clock

- An HLC is a 48-bit physical time in milliseconds plus a 16-bit counter.
- Encoding: `<12 hex digits ms>-<4 hex digits counter>`, written so that
  string order equals time order. Example: `0000019a1b2c-0003`.
- **Total order** for conflict resolution: compare
  `(clock_epoch, hlc, device_id)`, where `clock_epoch` is the value for the
  operation's scope in the ACL version named by its segment.

**On a local change:**
```
pt = now_ms()
if pt > hlc.ms: hlc = (pt, 0) else: hlc = (hlc.ms, hlc.counter + 1)
```

**On receiving an op with `r`:**
```
if r.ms <= now_ms() + MAX_DRIFT: hlc = max(hlc, r)   # then tick as above for the next local change
```

- `MAX_DRIFT` = 1 hour. Ops with `r.ms > now + MAX_DRIFT` are still applied
  (devices must converge), but the local clock does not follow them. The UI
  SHOULD show a clock warning naming the author device. This local-time check
  is informational only and MUST NOT affect acceptance or conflict resolution;
  different device clocks therefore cannot make devices accept different ops.
- There is no reliable way to prevent a malicious authorized writer from
  choosing a far-future HLC without a trusted time source. V1 accepts this
  residual risk. To recover from a future-clock attack, an admin MUST revoke
  the writer and increment `clock_epochs` for each affected scope. Newer
  generations outrank every HLC in older generations; affected values may need
  to be reviewed and re-entered. This is recovery, not prevention.
- If the counter is full (`ffff`), the next tick is `(hlc.ms + 1, 0)`, also
  ahead of the wall clock *(changed with #968; the device waited for the next
  millisecond before)*. A received `r` can lie up to `MAX_DRIFT` ahead with a
  full counter, and waiting for the wall clock would block every local write
  for that long. The tick can lie 1 ms beyond `MAX_DRIFT`. Other devices apply
  such an op like any other and at most show the clock warning. It does not add
  up: a received `r` is always measured against the wall clock, and raising the
  time by one more millisecond takes 65536 own ticks.
- **Every op gets its own tick**, also when several ops are written in the
  same database transaction. Two ops of one device therefore never share an
  HLC, and two writes to the same field within one transaction cannot tie.
- Ops in a segment MUST be ordered by ascending `hlc`. `hlc_min` and
  `hlc_max` in the header are the first and last of them.

## 13. Applying changes

### 13.1 Discovery

For each scope the device can read, the device:
1. lists `segments/*/<scope>/`,
2. for each stream, fetches segments with `seq` greater than the last applied one,
3. processes them strictly in `seq` order.

A gap (missing `seq`) stops that stream until the missing file appears.
On first sync, the device MUST load and verify the snapshot whose full file
hash is pinned for that scope in its enrollment checkpoint
([§8.4](#84-rollback-protection)), then apply segments after the snapshot's
recorded positions. If the checkpoint names no snapshot, the device starts
from the base [§15.1](#151-snapshots) chooses without a pinned snapshot,
under the same acceptance rules; a scope always needs a base, because the
initial snapshot ([§15.4](#154-initial-snapshot)) holds data no segment has.
It MUST NOT skip directly to a checkpoint frontier without a verified base.
If the search for a base meets a file that is there but cannot be read now, the
sync ends with an error, and the next one tries again. On first load, that scope
and those after it in registry order receive nothing until then; in a rebuild
after a revocation ([§17.4](#174-revoking-a-device)) or after a branch of the ACL
was left ([§8.3](#83-concurrent-acl-edits)), no scope does. This holds for both
kinds of checkpoint entry and without one *(for `streams` since #988; the device
took such a search for one without a result before)*. Only the check of old bases
goes on ([§8.3](#83-concurrent-acl-edits)). The rebuild that gives own changes the
clock epochs of the selected branch ([ADR 0010](adr/0010-own-stream-after-lost-acl-branch.md),
section 2) is an exception too: nothing has changed for its scopes then, all scopes go
on receiving, and the sync ends with the error only afterwards.
A floor `{seq, hash}` of the checkpoint is reached when the base's frontier
for that stream is exactly `seq` with the same hash in its header, when the
base's frontier is beyond `seq` (only for a base other than the pinned
snapshot; a still present segment at `seq` must then have the pinned hash),
or when the device verified the segment at `seq` with the pinned hash. A
different hash at a floor's `seq` is a security warning: a verified segment
there with another hash quarantines its stream from that `seq`
([§13.2](#132-verification)); a file there with another hash beyond the
base's frontier leaves the floor unreached and warns only when the stream's
device signed it. A file there that is larger than any segment or cannot be
read leaves the floor unreached without a warning and stops nothing else.
The device stores which floors are reached ([§20](#20-local-state)) and
checks the others again on every sync. It also stores a segment at a floor's
`seq` signed by the stream's device with another hash (the device signed two
segments at one `seq`): that floor is then never reached and the warning is
repeated on every sync, also once the file is gone from the folder; only a
floor lowered to a revocation's cutoff below it drops the finding. When the
base is the pinned snapshot and a stream's floor lies beyond its frontier,
the segment right after that frontier, signed by the stream's device, that
names in `prev` another hash than the header shows that the snapshot and the
pinning admin's position belong to different forks: the stream is
quarantined from that `seq` at once, with a security warning naming the
snapshot author, and the finding is stored like a fork at a floor (the floor
is never reached, the warning is repeated on every sync, and only a floor
lowered below the finding's `seq` drops it). A file there that is not signed
by the stream's device, or a revoked device's segment beyond its cutoff,
takes the usual way of [§13.2](#132-verification) without that warning. A snapshot that
names a floor's `seq` with a different hash is never used as base, and also
never as replay base S0 for the replay comparison of a base of that scope
(on joining and when rebuilding from the pinned checkpoint): S0 is then the
oldest remaining snapshot older than the base that passes [§15.1](#151-snapshots), is covered by
the base and is usable, as if that file were missing. Such a skipped
snapshot is still reported as a security warning naming its author, without
refusing the base. Without a pinned checkpoint, S0 is chosen as
[§15.1](#151-snapshots) says. For a device revoked in the latest ACL
version, in a version after the checkpoint's, the floor of its stream is
the lower of the pinned `seq` and its
cutoff, with the cutoff's hash when the cutoff is lower (another admin may
have revoked it at a lower position than the pinning admin had verified);
every check above uses that floor, also when rebuilding after a revocation.
A pinned snapshot whose only failure of [§15.1](#151-snapshots) is a
frontier beyond the cutoff of a device revoked in an ACL version after the
checkpoint's is not used, without a security warning, and the device falls
back as for a missing pinned snapshot against these lowered floors. A
revoked device without a cutoff for the scope counts as a cutoff at 0.
Before that, the device follows the pinned stream back from the snapshot's
frontier to the cutoff: when the segment files in between are all in the
folder, chain from that frontier and are signed by the revoked device, but
name another hash at the cutoff's `seq` than the cutoff, the device signed
two branches below the cutoff; the pinned snapshot is then invalid with a
security warning naming that device, and a replacement on the cutoff's
branch is never taken silently. Where no pinned snapshot header is checked
(kind `streams`, or a pinned snapshot that is missing or refused),
the device does the same from the signed floor of every floor it lowered:
on such a fork the scope gets `pinned_snapshot_invalid` with a security
warning naming the revoked device, and only a replacement on the cutoff's
branch may follow. The check also runs for a swapped pinned snapshot and
beside any other deviation that already warns (such as
`base_floor_hash`): that deviation keeps its reason, warning and author
(a swapped one keeps `pinned_snapshot_swapped`), and the fork is reported
beside it, naming the device. The device does the same when the pinned snapshot passes every
check and its frontier of the revoked device lies at or below the cutoff:
on a fork the pinned snapshot stays the base, and the start reports a
security warning naming the revoked device
([ADR 0005](adr/0005-enrollment-checkpoint.md), section 7). The base holds
nothing of that stream beyond the cutoff's `seq`; when the branches split
below its header frontier, it may hold the pinning admin's branch up to that
frontier, which rule 6 of [§13.2](#132-verification) then never extends, and
any replacement would follow the same cutoff branch. A missing file leaves the hash unknown and
gives no warning (a folder writer can remove one); any other read error
fails the check. A
pinned snapshot beyond a cutoff the checkpoint's ACL version already set,
or at a cutoff with another hash, stays invalid with a warning, and a
floor (of either kind) beyond such a cutoff, or at it with another hash,
is never lowered: the checkpoint contradicts itself, the scope stays
incomplete with a security warning. A snapshot
that names a lowered floor's `seq` with another hash than the cutoff's is
reported with a security warning naming its author, as at any floor.
Until every floor is reached the scope stays
incomplete; missing or mismatched checkpoint data
never makes the device silently select an older state
([ADR 0005](adr/0005-enrollment-checkpoint.md), section 6).

### 13.2 Verification

A segment is **accepted** only if all of these hold:
1. The file name matches the header (`device_id`, `scope`, `seq`).
2. `club_id` matches the pinned club.
3. The signature verifies with the `sign_pub` of `device_id` in the selected
   ACL chain, and `device_id` is derived from that public key. Revoked devices
   remain in the ACL, so their keys are known.
4. `prev` equals the hash of the accepted segment `seq - 1`.
5. The ACL version `acl_version` exists in the accepted chain, and in it the
   device has `rw` on `scope`, and `epoch` equals that ACL version's epoch for
   `scope`.
6. If the device is revoked in the latest unambiguous ACL, `seq` MUST NOT
   exceed `cutoff[scope].seq`. A cutoff of `0` means no segment from that
   stream is accepted. Otherwise, the complete-file hash at
   `cutoff[scope].seq` MUST equal `cutoff[scope].hash`, and the contiguous
   stream prefix MUST chain to that exact endpoint. A missing cutoff is
   invalid. Until the endpoint and its prefix can be verified, the stream
   waits and MUST NOT be reported as accepted or converged.
7. The device has `K(scope, epoch)`. If not, the stream waits.
8. Decryption succeeds, and every op's HLC is within the segment's
   `hlc_min`/`hlc_max` range; those header values equal the actual minimum and
   maximum HLCs in the batch.
9. The batch is non-empty, every op is well-formed
   ([§10](#10-change-operations)), and every op targets a table of `scope`.
   No op sets a value that the fixed rules of its table refuse in the
   segment's schema version: `null` in a `NOT NULL` column, a value outside a
   `CHECK`, or a text in a numeric column that has a digit and an `e` or `E`,
   has a NUL character, or is longer than 255 bytes. SQLite converts text in
   such a column, and a text like `1e999` becomes infinite, which
   [§10](#10-change-operations) does not allow. The rule is stricter than SQLite
   on purpose, so that it does not depend on how a parser reads a corner case.
   Other text stays valid: it cannot be ruled out that an early app version
   wrote digits as text.
10. `schema` <= the local app's schema version. If not, the stream waits and
    the user is asked to update ([§16](#16-schema-evolution)).
11. Every op with `purge` meets the validity rules of
    [§15.3](#153-erasure-gdpr) (allowlist of the segment's schema version,
    `rw` on `admin` in `acl_version`, shape of the op).

**Order of checks.** The order is binding; the first line that applies decides
([ADR 0010](adr/0010-own-stream-after-lost-acl-branch.md), section 1):

| # | Check | Result |
|---|---|---|
| 1 | The file is malformed, or rule 1 or 2 fails | **rejected** |
| 2 | `acl_version` is above the head | **waits**; if the chain lists the device and the signature is wrong, **rejected** |
| 3 | Rule 3, 4 or 6 fails | **rejected**, or **waits** for the prefix up to the cutoff |
| 4 | No `rw` on `scope` in `acl_version`, or not its epoch (rule 5) | **void**, without decrypting or looking at key, schema or content |
| 5 | `schema` newer than the app (rule 10), or the key is missing (rule 7) | **waits** |
| 6 | The key the ACL commits to does not open the ciphertext (AEAD tag) | **void** |
| 7 | The content is invalid: gzip, JSON, rules 8 and 9, or the allowlist and form of a purge (rule 11) | **rejected** |
| 8 | It holds a purge, and the device has no `rw` on `admin` in `acl_version` (rule 11) | **void** |

The verdict follows from the bytes, the selected chain and the committed key.
It depends neither on the order of arrival nor on what a device knows about a
fork, so all devices agree.

**Prepared segments.** Line 2 lets a device write segments for a version that
does not exist yet. The first segments of a new device need that. For a device
that gains rights later, lines 4 and 6 make such segments void: the scope gets a
new epoch with a new key in the version that gives the right
([§9](#9-scope-keys-and-epochs)). This holds only if an updated app wrote that
version ([§17.3](#173-changing-a-role), "Limits").

Handling failures:
- **Rejected:** the stream is quarantined from that `seq` on. A file that is
  still being synced fails the signature check, so the device retries a few
  times before quarantining. Admin devices show a security warning.
- **Waits:** the stream waits; this is not an error.
- **Void:** the segment is validly signed and chained, but has no authority.
  Nothing of it is applied, listed or observed, and never a part of it. The
  stream goes on: the next segment must name its hash in `prev` and is checked
  on its own.
- **An error of the local database** (disk full, file locked or damaged) says
  nothing about the segment. It aborts the run, which is repeated later, and
  never counts against the stream.

**Void segments.**
- **Position.** A stream's position is always its last segment that counts. It
  moves over void segments only together with a later one that counts. A stream
  of only void segments stays at 0. Void segments at the end appear in no
  position, frontier or cutoff this device writes, nor in a floor once it has
  checked its own stream ([§8.3](#83-concurrent-acl-edits)).
- **Record.** Each run of consecutive void segments is one entry of
  `sync_void_runs` ([§20](#20-local-state)), written in one transaction with
  the state of the stream. The device reads on behind the run without needing
  its files again. A signed segment after it that names another predecessor is
  rejected like any wrong `prev`, and the run then carries a security warning.
- **Cutoff or floor of another device at a void segment.** It is reached when
  the chain up to that hash is verified. The stream then ends at the last
  segment that counts, and a rebuild has to reach only that one. For a cutoff
  the void files after the position are read again; the result replaces the
  record.
- **Revoked device without a cutoff.** Nothing of its stream is ever applied.
  If this device has applied none of it, the stream ends regularly at 0, before
  the first segment that is not void. A file that fails at line 1, 2 or 3 does
  not stop it: it proves no right to write, and no later version gives a
  revoked device rights again. Only a segment that gets past line 4 as
  authorized, whatever its content, quarantines the stream
  ([§17.4](#174-revoking-a-device)).
- **Status and warning.** The sync status lists all runs with device, scope,
  positions and reasons. Admin devices show a security warning unless a known
  version of a branch the root key decided against, with exactly the named
  number, explains every segment: the device had `rw` and that epoch there,
  and for line 6 another committed key, for line 8 `rw` on `admin`. An unknown
  version always warns. For a revoked device nothing more can follow, so its
  runs stay listed without a warning.
- **Checked again.** Existing quarantines are checked once more after the
  update to an app with this rule, after each change of branch and after a
  restore. One that is still justified returns at the first attempt. A
  quarantine for a fork that the stream's own device proved at a floor or behind
  the pinned snapshot ([§13.1](#131-discovery)) stays.

*(Changed with #514 on 2026-12-22, without a new format, schema or protocol
version.)* An app version from before this rule stops at the first void
segment, as at any rejected one: it applies nothing wrong, but lacks everything
after it, and continues by itself after its update.

**Values (rule 9).** The verdict depends only on the segment and its schema
version. It is reached before anything is applied and before upcasting, and
MUST NOT be derived from a failed write: a value that loses against a newer
one, or waits for a missing row, would not fail, and devices would disagree.
A segment is refused as a whole. Everywhere else values enter a device, the
same rules hold:

| Path | Rule |
|---|---|
| Segment: on a pull, for a rebuild ([§17.4](#174-revoking-a-device)), for a replay comparison, and when checked again after a change of branch ([§8.3](#83-concurrent-acl-edits)) | Refused by rule 9. If a rebuild has to reach a segment that an app version without this rule had applied, it reaches only the one before it, unless a valid base already covers the segment. |
| Values after upcasting | They must meet the rules of the reader's own version. If only these fail, the upcaster of the reading app is at fault: the stream waits for an update and is not quarantined. |
| Snapshot, rows and `pending` ([§15.1](#151-snapshots)) | One invalid value makes the snapshot invalid, by the rules of its schema version or of the reader's. A device writes no periodic snapshot of a state that would be. |
| Changes in `sync_pending`, left by an app version without this rule or taken over by a restore | A change with an invalid value is never applied, in no part, and does not stop the others. It stays, is counted among the waiting changes, and its reason names table and column. It is not blamed on its author: it no longer carries the schema version it was written with. |
| Own changes in the outbox | Not sent, because every other device would stop the stream for good. They stay in the outbox and are counted as unsent; the others are sent. |
| Own history and outbox in a rebuild | An invalid change is put into `sync_pending` instead of being applied, and stays where it is as well. |

The store cannot write such values itself: every op is recorded in the
transaction of the local write, which the same table rules guard.

*(Added with #524, without a new format or schema version; see the addendum of
[ADR 0001](adr/0001-collaboration-and-sync-architecture.md).)* An app version
from before this rule does not quarantine such a segment: it aborts every sync
at it, or goes past it if the value was not written. It continues after its
update. A stream position it already reached is not taken back by the update
alone.

The latest unambiguous ACL determines revocation cutoffs, while the segment's
`acl_version` determines historical write permission and clock epoch. Clients
MUST defer final acceptance until they have the applicable ACL chain and
contiguous stream prefix. Combined with retroactive re-evaluation under
[§17.4](#174-revoking-a-device), this defines the same accepted set regardless
of file arrival order.

### 13.3 Apply

For each accepted segment, in one SQLite transaction:
1. Upcast ops to the local schema ([§16](#16-schema-evolution)).
2. For each op and each column in `set`, compare
   `(clock_epoch, hlc, device_id)` with the stored field clock
   ([§20](#20-local-state)). If the op is newer, write the value and the new
   field clock. Otherwise skip the column.
3. For a row that does not exist yet, insert it with the columns from `set`.
   Columns that are not set stay `NULL` or take their SQL default.
4. Set `updated_at` from the newest applied HLC of the row.
5. Foreign keys: the transaction runs with `PRAGMA defer_foreign_keys = ON`.
   If a referenced row is missing at commit (it arrives in another stream
   later), the ops that reference it go to `sync_pending`. They are retried
   after each apply round.
6. Run the uniqueness checks of [§14.2](#142-unique-values) for the touched rows.
7. Record the stream position (`seq`, file hash).

Applying the same segment twice MUST have no effect.

## 14. Conflict rules

### 14.1 Fields

- Last writer wins per field, by `(clock_epoch, hlc, device_id)`. The scope's
  clock epoch comes from the op's segment `acl_version`; a higher epoch always
  wins over a lower one, regardless of HLC.
- Deleting a row and concurrently editing another field of it do not
  conflict: the row stays deleted with the edited value. A restore with a
  newer conflict-ordering tuple brings it back.
- Append-only rows never conflict.

### 14.2 Unique values

Local SQLite MUST NOT enforce these with `UNIQUE` indexes on synced tables,
because two valid ops from different devices may collide. Instead, after
applying, the device detects duplicates among rows that are not deleted:

| Table | Column(s) |
|---|---|
| `members` | `number` |
| `member_contacts` | `email` |
| `roles`, `groups`, `sections` | `name` |

**Rule:** the row whose value was set with the smaller
`(clock_epoch, hlc, device_id)` keeps it. Every other row with the same value
is flagged in `sync_conflicts`.

The UI shows flagged rows as "Duplicate member number" (etc.):
- For member numbers it suggests the next free number.
- For names it offers to merge the two entries.

The fix is a normal change and needs `rw` on the scope.

Local edits MUST still be checked for uniqueness before saving, so the UI
prevents duplicates whenever it can see them.

### 14.3 Rows across scopes

- A `member_contacts` or `member_bank_details` row may exist while its
  member is deleted. It is hidden in the UI.
- Deleting a member in the UI MUST also write delete ops for dependent rows
  in the scopes the device can write. Rows in scopes it cannot write remain;
  a device with the right permission cleans them up (the UI lists them as
  "orphaned data").

## 15. Snapshots, compaction and erasure

### 15.1 Snapshots

- A snapshot contains the full state of one scope, including tombstones and
  field clocks (including `clock_epoch`), plus the position and complete-file
  hash of every stream it includes (`device_id → {seq, hash}`); a frontier at
  sequence `0` has a `null` hash, otherwise the hash covers the complete `.seg`
  file including its signature. A snapshot that names a sequence above 2^63 − 1 is
  invalid: no stream gets that long, and no device could store the position.
- File format: as a segment ([§11.1](#111-file-format)), with header fields
  `type: "snapshot"`, `streams` instead of `seq`/`prev`, and encryption with
  the current epoch. `acl_version` MUST name the latest unambiguous ACL known
  to the author when deriving the snapshot.
  *(Fixed during implementation of the sync core, pending the review in issue
  #130: the header is `{type, club_id, device_id, scope, streams, epoch,
  acl_version, schema, nonce, hlc}`, where `hlc` equals the one in the file
  name and `streams` maps `device_id` to `{seq, hash}`. The plaintext is gzip
  of `{"rows": [...], "pending": [...]}`: each row is `{t, pk, cells}` with
  `cells` mapping every column except `updated_at` to `{v, e, h, d}` (value,
  `clock_epoch`, `hlc`, `device_id`); `pending` holds the received changes of
  the covered prefixes that still wait for a referenced row, since they are
  not in the tables.)* From the schema version that introduces purges
  ([§15.3](#153-erasure-gdpr)), a row also carries the purges applied to it
  (`purge`: `["*"]` or a list of columns). A snapshot contains erased values
  only, also in `pending`. A purge on a table outside the allowlist of the
  snapshot's schema version ([§15.3](#153-erasure-gdpr)) makes the snapshot
  invalid.
- **Type `snapshot-unverified`.** *(Added with #969, without a new protocol, schema
  or checkpoint version.)* A snapshot whose header has `type: "snapshot-unverified"`
  hands a state that cannot be checked over to one new device, after an admin agreed to
  that ([ADR 0014](adr/0014-knowingly-handing-over-an-unverified-state.md), section 4).
  Everything else is as above: path, fields, encryption and signature. The type is
  covered by the signature and bound to the content, so changing it breaks both, and
  the file hash as well.
  - It counts only for the device whose checkpoint names exactly this file. For every
    other device, and for every other use, it is **not a valid snapshot**: no base for
    joining or for a rebuild, no S0, no evidence for or against another snapshot, and
    nothing an approval pins or is stopped by. It does not count when a device decides
    whether a snapshot is due. Wherever this specification says "snapshot" without
    naming this type, it means the type `snapshot`.
  - A device MUST treat a snapshot with a type it does not know as invalid. App versions
    from before this type do: a member device ignores the file and syncs as before. A new
    device whose checkpoint names it joins, but loads nothing of the scope, which stays
    incomplete with a security warning. If a valid snapshot follows that may replace the
    named one ("Choice of snapshot" below), it starts from that one.
  - **Not built yet:** no device writes this type, and none starts from it. Until then
    the device whose checkpoint names such a file refuses it too, like an older app.
- Snapshots MUST be written by an active admin device. Other devices ignore
  snapshots from non-admin authors.
- The snapshot signature MUST be by a device that is `active`, has `rw` on
  `admin`, and has `rw` on the snapshot scope in both the ACL version
  named in the header and the latest unambiguous ACL
  ([ADR 0004](adr/0004-erasure-snapshots-and-compaction.md), section 6: after
  compaction a snapshot is the only source of the state it asserts, so read
  access is not enough). A new device MUST verify
  the genesis, the unambiguous ACL chain, the snapshot's signature,
  authorization, AEAD tag,
  schema, and stream frontiers before applying it. If frontier segments are
  still available, it MUST verify their hashes and chains. Frontiers for
  revoked devices MUST NOT exceed `cutoff[scope].seq`; a frontier at that
  sequence MUST match `cutoff[scope].hash`. The snapshot MUST contain
  only state derived from verified stream prefixes permitted by the latest ACL.
- An error of the local database or a cancelled check says nothing about the
  snapshot: the check ends with that error, nothing is remembered about the
  snapshot, and the next sync checks it again. Only what is wrong in the
  snapshot itself makes it invalid, and an invalid snapshot does not end the sync.
- If the complete segment prefixes are retained, a new device MUST replay them
  and compare the resulting state and field clocks with the snapshot; checking
  frontier hashes alone does not verify snapshot contents.
- **Values filled in locally.** Some ops create a row without `created_at`.
  Each device then fills in its own time by the SQL default, and the field has
  no clock (the zero clock in a snapshot). Such values differ between honest
  devices. Every replay comparison of this specification therefore ignores the
  value of a column whose SQL default is not constant (only `created_at`
  today) if **neither** side has a field clock for it. Still differences are: a
  clock on one side only, another value with a clock, another value in a
  column with a constant default, a row on one side only and another purge
  mark. The snapshot of an authorized author can thus assert any such time; it
  could also write one with an ordinary op.
- **Field clocks in `pending`.** The zero clock is allowed in rows only. Every
  value of a change in `pending`, and the change itself, MUST have a valid
  field clock, or the whole snapshot is invalid. A row that a device takes from
  a snapshot, or out of its table in a rebuild, and that has to wait for a
  referenced row therefore waits without the values that have no clock and that
  the later insert fills in again: key columns (the change names the key
  itself), columns whose SQL default is not constant (`created_at`) and columns
  that hold their constant default. Everything else is kept, purge marks with
  their clock included. A value without a clock that is no default is never
  dropped. While it waits, and while a change waits that an earlier app version
  stored with a zero clock, the device writes no periodic snapshot of the
  scope; its sync goes on, and the snapshot follows once the row has arrived.
  *(Added with #917, without a new format, schema or protocol version: it
  changes what a device writes, not how a snapshot is checked.)*
- A signature proves which authorized admin asserted the snapshot; it does not
  prove that the state was correctly derived. If covered segments have been
  compacted, independent verification is impossible. Trusting such a snapshot
  therefore means trusting its signing admin not to be compromised or
  malicious. A new device that cannot accept this trust assumption MUST refuse
  the snapshot and remain incomplete unless it can reconstruct the state from
  another trusted snapshot or the complete retained segment history. The app
  accepts it for snapshots by authors that meet the rule above; such an
  author can already write any value of the scope with ordinary ops. What it
  can assert beyond that (field clocks, authors and purges of compacted
  history) is an accepted residual risk ([§21](#21-security-considerations)).
- **Void segments** ([§13.2](#132-verification)). A snapshot may contain
  effects of void segments, and its header does not show it. These rules hold
  on every device, also if it knows no fork of the ACL. What is void a device
  knows from its record and from the files it reads: the one at each frontier,
  every covered one if the snapshot names a version at or after a known fork
  ([§8.3](#83-concurrent-acl-edits)), and those of a replay. Those met in the
  replay of the snapshot a scope starts from are recorded when it is loaded,
  and those found later among the segments the device's own base covers as soon
  as they are found ("Void segments below the own base").
  - A snapshot with a frontier at a void segment is invalid. Devices write
    none.
  - One that covers a void segment is used only if the replay from a snapshot
    S0 yields exactly its state, or if the device wrote it itself (below). S0
    is valid and provably covers no void segment: the device read every segment
    it covers. If the replay differs, the snapshot is invalid. Without such a
    replay it is *not checkable*: not used, except by a joining device whose
    checkpoint pins it. For approvals see [§8.4](#84-rollback-protection).
    The device repeats an attempt without result only once the files of the
    scope, its keys, records or base have changed.
  - The device's own verified position is no proof for such a snapshot. While the
    base of the scope is due to be checked, it is none either for one that covers a
    segment that cannot be read and may be void ([§8.3](#83-concurrent-acl-edits),
    "Bases from before the rule").
  - **Own base as S0.** Without another S0 the replay starts from the snapshot
    the device itself started from (`sync_scopes`), also if its author lost the
    right to write it since: its state is part of the device's own already.
    In a scope marked as not verified ("State that was never verified" below) the
    base is no S0. All other checks apply to it. It must provably cover no void segment, or
    have been accepted under these rules after the device last left a branch
    of the ACL. The device reads every segment it covers again, as far as the
    files are there. If it finds a void one, there or in its record, the base
    serves only if a replay had proven it; one that only the approving device
    vouched for on joining does not. So two unproven snapshots with the same
    effects do not confirm each other. If the replay differs from a base whose
    author may not write it any more, the snapshot is not checkable instead of
    invalid.
  - **Void segments below the own base.** *(Added with #751, without a new
    format, schema or protocol version.)* A device may first read a segment its
    base covers long after it took the base over, for example because the file
    was missing then. If it is void, the device records it in `sync_void_runs`
    like any other ([§13.2](#132-verification)), in the same check; if that
    fails, so does the check, and the next one records it. So the base stays no
    S0 without a proof when the file is deleted later, after a restart, under a
    new ACL version, after a rebuild and after a restore. Only a segment that
    the hash chain links to the frontiers of the base counts, and only under the
    ACL version that is still the accepted one. The position and status of the
    stream do not change, and segments of the device's own streams are left to
    [§8.3](#83-concurrent-acl-edits). After a change of branch the record is
    judged again there. From then on the device treats the segment as known
    everywhere, so it also vouches for no snapshot of its own that rests on it
    ("Own snapshots") and writes or pins one only with a proof by replay; its
    sync goes on.
    **Limit:** while the snapshot file of the base, or a segment file between
    its frontier and the void segment, is missing or half synced, the chain
    cannot be followed. The find is then kept in memory only and recorded once
    the files are back. If the app is restarted before that and the void
    segment's file is gone by then, it is forgotten. That does not concern what the
    device finds while it looks for changes missing below its positions: it follows
    the chain from its own position ([§8.4](#84-rollback-protection)).
  - **Invalid segments below the own base.** *(Added with #925, without a new
    format, sync schema or protocol version; the record is local.)* An honest
    device writes no snapshot over an invalid segment, with one exception: an app
    version without the value check of [§13.2](#132-verification) rule 9 may have
    accepted a segment with an invalid value and then covered it. A base that
    covers an invalid segment is never S0 either way, however the device accepted
    it. A find is remembered like a void one, in the same check and under the same
    conditions, but in a record of its own (`sync_base_invalid`): a stream passes
    over void segments, not over invalid ones. A segment is invalid only if its
    file has the hash the chain names and fails [§13.2](#132-verification) for
    good. One that is missing, half synced or cannot be judged yet, because its key
    or the ACL version it names has not arrived, is not; nor does an error of the
    local database make it so. A void segment above one that is invalid or cannot
    be judged is recorded as void all the same.
    The record belongs to the snapshot's hash. It outlasts a rebuild from the same
    base, a restore keeps it from both databases, and it says nothing about
    another base. Each time the device can read all segments of the stream below
    the base it judges again, so after a change of branch a segment that counts
    there, or is void, is no longer recorded as invalid. While a file is missing,
    or the segment names an ACL version above the head, the record stays. It
    decides about S0, and while the base is due to be checked and the stream cannot be
    read in full also about two more things ([§8.3](#83-concurrent-acl-edits), "Bases
    from before the rule"): the base stays due, and other snapshots that cover the
    segment are not checkable. And a device that looks for changes missing below its
    positions takes none from above the segment while that cannot be read, whatever
    its base is ([§8.4](#84-rollback-protection)). Otherwise receiving, rebuilding
    and the device's own snapshots go on as without it. The limit named for void segments holds here too.
    **Limit:** a snapshot the device writes itself after the find has another
    hash, so the record does not apply to it.
  - **Rebuild from the own base.** A rebuild ([§17.4](#174-revoking-a-device))
    may use the snapshot the device already started from also if it covers a
    recorded void segment and no replay proves it, but only if no other base is
    usable: the device first tries every snapshot of the scope under the
    ordinary rules, including the segments that close the gap to what it already
    verified, and the check of the field clocks if it is open. A rebuild from another base removes an unauthorised effect the own
    base may hold; one from the own base keeps it. Its effects are in the
    device's state already, and otherwise the record alone could keep the scope
    from ever being rebuilt. If the checkpoint pins the own base, no other one
    may replace it for being not checkable
    ([ADR 0005](adr/0005-enrollment-checkpoint.md), section 7), so it is used directly.
    "Usable" means usable now, at the positions the device verified:
    - A base whose file, or a segment file it needs, is missing or half synced
      does not count, and the device does not wait for it. An unauthorised effect
      of the own base then stays at least until the next rebuild.
    - An older app version may have accepted a segment with an invalid value. The
      positions to reach are lowered to the segment before it only if no base,
      the own one included, reaches them. So the own base also comes before one
      that would be usable only after that: lowering gives up changes the device
      already verified.
    All other checks apply, and the base stays no S0. The exception does not hold
    - if a replay yields another state, for a scope of the checkpoint also one
      from a snapshot that proves nothing itself;
    - if only the approving device ever vouched for the base;
    - if the base names a version at or after a known fork, unless the device
      accepted it since it last left a branch of the ACL, or never left one. A
      restore forgets when it accepted the base;
    - if the author of the base was revoked or may not write the scope any more.
      No rebuild uses such a snapshot, so without another base the scope stays
      incomplete.
  - **Own snapshots.** A device records the snapshots it writes from a
    *settled* state with path and hash (`sync_own_snapshots`), in the
    transaction that queues the file. It uses them without a replay; all other
    checks still apply. A state is settled if no check after a change of branch
    is due, all own streams of readable scopes were settled since
    ([§8.3](#83-concurrent-acl-edits)), the history holds every own segment of
    the scope that counts, the base is not due to be checked
    ([§8.3](#83-concurrent-acl-edits), "Bases from before the rule"), it is not
    one that only the approving device vouched for, and the scope is not marked as not
    verified ("State that was never verified" below).
    The record also holds up to which positions the state rests on a snapshot
    the device neither derived nor proved itself: those of its base, or, if
    that is an own or a proven snapshot, those that one rests on. Once a void
    segment up to there is known, the snapshot needs a replay like any other.
    The record is dropped when the device leaves a branch and on a restore. One of a
    snapshot from before the corrected one ([§8.4](#84-rollback-protection)) does not
    count.
  - A device writes a snapshot that covers void segments only with a proof by
    replay, or from a settled state if none of them lies at or below the
    positions that state rests on.
  - The same proof is needed for a snapshot that may lack the changes of a
    segment that counts ([§8.3](#83-concurrent-acl-edits), "Changes a base may
    lack"), and for one that may hold values made up on a lost branch
    ([§8.3](#83-concurrent-acl-edits), "Values made up on a lost branch"). Neither is
    an S0. For made-up values a settled state is enough if it rests on a snapshot that
    names a version before that fork; the record of an own snapshot holds that version
    too. And if no other base is usable, a rebuild may use the own base although it may
    hold such values, under the conditions of "Rebuild from the own base": they are in
    the device's state already.
- **State that was never verified.** *(Added with #971;
  [ADR 0014](adr/0014-knowingly-handing-over-an-unverified-state.md), section 5. Local
  only.)* A device can mark a scope as not verified, for one of two reasons: an admin
  handed the state over as such (`handover`), or the scope rests on another base than one
  the enrollment checkpoint vouches for (`other_base`).
  - The scope receives, sends and can be edited like any other.
  - The device vouches for nothing in it. It writes no snapshot of it, neither a periodic
    one nor one for an approval nor one it owes ([§8.4](#84-rollback-protection),
    "Snapshot owed"). Its state is never settled, and snapshots it wrote before the mark
    count like those of any other device.
  - Its base is no S0 (above), however it was accepted, and also if it is a valid snapshot
    like any other: it may be a manipulated one, which would prove another like it and
    refute an honest one. This goes for every replay comparison, and a result from before
    the mark does not count any more *(since #972)*.
  - For a removal its positions count as not known
    ([§17.4](#174-revoking-a-device)) *(since #972)*.
  - It approves no device that may read the scope, whatever start the usual rules would
    find: the snapshot of another device, an older one of its own, or `kind: "streams"`.
    The approval is refused before anything is written and has a reason of its own.
    Another admin device without the mark can approve.
  - The mark is kept apart from the record of the base (`sync_scope_marks`,
    [§20](#20-local-state)), so nothing that changes that record ends it: not a later
    sync, a restart, a new ACL version, a rebuild, the check of old bases or a change of
    branch ([§8.3](#83-concurrent-acl-edits)).
  - The report of a sync names every marked scope the device may read, with the reason and,
    for a handover, the device it came from. The scope is complete once all floors are
    reached, as ever, but that does not make it verified.
  - **Not built yet:** no device sets a mark or ends one. The app does not show it, and an
    approval refused for it has the code `SCOPE_NOT_STARTED` (#946).
- **Snapshots that lack changes.** *(Added with #995, without a new format, sync schema
  or protocol version; [ADR 0015](adr/0015-incomplete-snapshots.md), section 1.)* A
  snapshot of an app version from before the read-back of own segments
  ([§8.4](#84-rollback-protection)) may lack changes of segments it covers. A device can
  find that out without its author: it follows each stream from the snapshot's frontier
  down by the hashes, and applies the segments that count under
  [§13.2](#132-verification) to the state of the snapshot once more, in memory. If that
  changes nothing, the snapshot is *complete*. If it changes something, the snapshot
  *lacks* that. If it changes nothing, but a covered segment is missing or cannot be read
  or judged yet, the result is *open*. So it is if the hashes lead to a file the device of
  the stream did not validly sign, or if the position named for a removed device does not
  lead on to its cutoff: nothing of that stream is added then, but the real one may hold
  what the snapshot lacks. The device remembers the first two per snapshot file
  and version of the access list (`sync_snapshot_verdicts`, [§20](#20-local-state)).
  A remembered "complete" ends once a device is removed whose stream the snapshot does not
  name on the way to its cutoff. While a file on that way is missing, the result is open.
  "Complete" is no proof of the content, as made-up values are not found this way.
  Each device checks its own state in the same way
  ([§8.4](#84-rollback-protection), "Changes missing below a position").

  *(Since #997, for a scope with an entry in the enrollment checkpoint; ADR 0015, sections
  2 and 3:)* The replay comparison of a base with an older snapshot S0
  ([ADR 0005](adr/0005-enrollment-checkpoint.md), section 6) uses the state of each with
  the changes it lacks.
  - If both are the same then, the scope starts. A base that lacks changes is loaded
    together with them in one transaction. They keep their clocks, get history entries,
    and a purge among them is listed with the author of its segment. A base that follows
    from a complete S0 is not checked itself.
  - If they still differ, one of them holds something no segment explains. The scope does
    not start, and the security warning names both files and both authors, as either may be
    wrong. If covered segments of either could not be checked, it also names these and the
    reason. It MUST stay a security warning then.
  - A snapshot that is known to lack the changes of a segment that cannot be read now is
    not used, neither as a base nor as S0. As a base the scope waits for the file. An S0 is
    passed over if the file is gone. If it is there and only cannot be read now, the scope
    waits as well: without the comparison it might start from made-up values.
  - In a proof (above), S0 is compared as its file is. So one that is known to lack changes
    is none, also if it is the base of the device itself.
  - An S0 that is open and differs is *replaced* if its author wrote a newer valid snapshot
    that covers it. It is passed over then, and the next one is taken. Otherwise it is a
    contradiction as above.
  - A base that is open MUST hold everything that **each** valid snapshot it covers holds, also
    a replaced one, whatever its HLC, and also if segments between them are missing: every row,
    field and waiting change, with the same or a newer clock. Two values with the same clock
    are a contradiction. Times a device filled in itself (`created_at` without a clock) and
    what a purge in the base absorbs do not count. So it is for any base for which a
    replaced snapshot was passed over.
  - A snapshot that covers an open base has to follow from it by the segments between them, or
    if one of these is missing, to hold everything the base holds. If the covering one lacks
    something itself, it is completed first. One that is open and replaced, or known to lack the
    changes of a segment that is gone, is no evidence for what the base holds beyond it. But what
    it holds has to follow from the base, or if a segment between them is missing, at least no
    value may differ that has the same clock in both. If a segment it lacks is there and only
    cannot be read now, the scope waits as above.
  - Snapshots that fail a check, or cannot be checked as after a fork, do not count. One that
    names the `seq` of a floor with another hash causes its own warning.
  - In any other case the scope does not start, with the same security warning.
  - A candidate for a replacement, or for `kind: "streams"`, that cannot be used does not end the
    search, and an open and replaced one that contradicts another is passed over. Any later
    candidate, also a complete one, has to hold everything that each valid snapshot it covers
    holds. It MUST NOT be used unless it covers every replaced one that was passed over for a
    contradiction. Without such a base the first of these contradictions is reported with the
    same security warning, whatever else is reported. Any other contradiction ends the search.
  - If a base cannot be used after a replaced S0 that differs from it was passed over, that
    difference is reported as a contradiction.
  - On a rebuild the device has data to lose, so an open base also has to pass the check of
    [§17.4](#174-revoking-a-device), "Rebuild from an open base". An open base the scope rests on
    is not compared with the snapshots that cover it, as its state is in the database already.

  *(Since #998, for a start that searches for a snapshot: without an entry, for a replacement
  or for `kind: "streams"`:)* A candidate that is complete, or that can be completed, is
  preferred to an older open one.
  - It MUST then get to every position that the valid snapshots passed over before it name,
    also complete ones: by its own positions, or by verified segments in the folder from there
    on. Otherwise a change would be lost whose segment is gone. A position does not count if
    the device of the stream did not sign that file, or if it does not lead on to the cutoff of
    a removed device.
  - It MUST hold everything that each valid snapshot it covers holds, as above.
  - **Without an entry** the oldest valid snapshot that is complete or can be completed is used,
    with the changes it lacks loaded in the same transaction. If it contradicts an older one
    after an open one was passed over, the scope does not start, with the security warning
    above. If all are open, those replaced by their author are left out, and the oldest of the
    rest is used if it meets the rules for an open base above. It also has to cover each
    replaced open one before it, and to get to the positions of all before it. If one contradicts it,
    the scope does not start, with the same warning. If there are valid snapshots and none can
    be used for another reason, the scope waits, and the report says so without a warning.
  - **A rebuild** *(since the second part of #998)* has the same preference, with and without an
    entry, but has to get to the positions this device verified, and not to those of the ones
    passed over. Without an entry, open ones are tried from the oldest on. One that contradicts
    another is passed over if its author replaced it, and the one used then has to cover it.
    Otherwise only the base the scope rests on may still be used, which is not compared. Without
    a base the first contradiction is reported with the security warning. With an entry, a
    contradiction met before a complete one still ends the search, as on joining.

  For **every** readable scope, each sync reports the file and the author of its base if that
  lacked changes that were added, and if it cannot rule out that changes are missing, as a
  segment below the positions could not be checked ([§8.4](#84-rollback-protection), "Changes
  missing below a position"). Each such segment is named with its stream, its position and the
  reason: the file is missing or cannot be read, its key or its version of the access list is
  not there yet, this app version cannot read or apply it, the device of the stream did not
  sign it, the position does not lead on to the cutoff of a removed device, or it is unclear.
  Of the missing files that is the topmost missing one per stream: what lies below it is not
  known until it is back. At most 100 segments are listed, and the number of the rest: missing
  files first, then the wrong signatures and the positions that do not lead to a cutoff. The
  same goes for the list in a security warning, which never depends on it. A base
  known to be complete causes no notice; after the removal of a device that has to be
  confirmed from its file. The notice is no security warning. That changes may be
  missing ends by itself once everything could be checked.

  **Limits.** If a segment below S0 is missing, S0 may lack something that the base holds.
  Then the scope does not start unless the author of S0 wrote a newer one. If that author
  made something up in the newer one, and a segment below the older one is missing, only the
  notice is left. With nothing to compare an open base with, it is only reported.
  **Not built yet:** the completed state in the proof a snapshot needs after a fork
  ([ADR 0010](adr/0010-own-stream-after-lost-acl-branch.md), section 4) (#998);
  the use for approvals (#686). The app does not show the notices (#999).
- **Purge marks of an adopted snapshot.** A device that adopts a snapshot
  without replaying the history it covers (joining, rebuilding after a
  revocation or after compaction, returning after a long time) MUST list
  every purge mark of the snapshot in the sync status: table, snapshot
  author, the mark's clock (HLC and device id) and the member of the row.
  For a mark on a table other than `members` (for example
  `member_bank_details`), the member is resolved from the device's local
  `members.core` state after adoption; a member not known there is listed as
  such and warned about on admin devices.
  An admin device that held data of the scope before adopting it MUST record
  its own set of purge marks of the scope and its last verified state of the
  scope (the newest HLC of the scope's segments it had verified and applied)
  before the rebuild resets anything, in the same transaction or earlier,
  and compare the snapshot's marks with that copy. It MUST show a security
  warning naming the snapshot author for every mark not in that copy,
  whatever its clock; the text says neutrally that this device did not
  receive this purge and whether its clock is newer or older than the last
  verified state. If it cannot determine the copy, it treats every mark as
  new and warns about each (fail closed). A joining admin device warns about
  a mark whose member, resolved as above, has neither an exit date on or
  before the mark's date nor a tombstone. The warning never changes what is
  applied. Details:
  [ADR 0004](adr/0004-erasure-snapshots-and-compaction.md), section 2.1.
  Implemented for joining (a scope the device holds no data of): the
  entries are written in the transaction that loads the snapshot, after
  the load and the retry of waiting changes right after it
  (`sync_purge_list`, source `snapshot`, with the snapshot author and the
  mark's HLC and device id); if they cannot be written, the snapshot is not
  taken over. The member is taken from the marked row of the snapshot;
  `members.core` loads before the other scopes. A marked row that waits in
  `sync_pending` for a missing reference counts as unknown, so admin
  devices warn. A purge in the snapshot's pending part (a waiting change,
  which the retry may apply) is listed the same way, with the clock of the
  change and the member from the row in its table, or from the change's
  key or values when the row is not there; its row counts as known
  only if it is in its table and the purge no longer waits. Such an entry
  is always marked for a warning, because an honest snapshot carries an
  applied purge as the mark of its row (fail closed). A mark's date is
  compared no later than the device's present: the mark's clock is only
  the snapshot author's claim, and a clock in the future must not make a
  planned exit date count as left. The device id of the mark's clock is
  likewise only claimed by the snapshot author.
  Implemented for the rebuild after a revocation ([§17.4](#174-revoking-a-device)):
  in the transaction of the rebuild, before it resets anything, the device
  writes per scope the copy `sync_rebuild_marks`: its `["*"]` marks of the
  scope (table, key and clock, never a value) and the clock epoch and HLC of
  the newest op of the scope in `sync_history` it verified as its last
  verified state. Only ops of other devices' segments count: not the
  device's own ops (it wrote them, it never verified them), and not the ops
  of a device revoked in the current ACL beyond its cutoff for the scope
  (none at all without a cutoff, and not the segment at the cutoff when the
  device's stream stands there with another hash than the cutoff's). A
  revoked, possibly compromised device thus cannot move the last verified
  state with a clock in the future and make the marks it did not send look
  older. If the copy cannot be written, the rebuild stops and nothing is
  reset. A copy that is already there is kept (it was written before its
  rebuild reset anything). After all snapshots are loaded, every mark and
  every purge of the pending part is listed as on joining, and compared
  with the copy by table, key and clock (epoch, HLC and device id): an
  entry not in the copy gets `not_received` and `clock_vs_verified`
  (`newer`, `older`, or `unknown` without a last verified state) and is
  marked for a warning. A mark the device held is marked for a warning only
  if the device had no last verified state (`clock_vs_verified` `unknown`,
  fail closed), or for the reasons that hold on every takeover of a
  snapshot: its row or a member is unknown (or no member is named), or it
  comes from the pending part. Only the exit-date criterion is left to
  joining. A missing or unreadable copy makes every entry not received with
  `unknown` (fail closed). An entry already listed (the same snapshot, or a
  mark with the same HLC by another device) takes the warning of the
  rebuild, and on becoming not received also that mark's device id; a
  warning is never taken away. The copy is removed after the comparison.
  The comparison for a device returning after compaction follows with #341.
- A new device MAY start from a verified snapshot and then apply segments
  strictly after the recorded positions.
- **Choice of snapshot.** Without a snapshot pinned by its checkpoint, a
  joining or rebuilding device starts from the oldest valid snapshot that is
  *usable*: for every stream of the scope, the segments after the snapshot's
  frontier are present without gap up to the newest one, or the frontier is
  at or beyond it. One that is complete or can be completed comes before an older
  open one ("Snapshots that lack changes" above). A rebuilding device also requires the snapshot to reach
  the stream positions it already verified, with the verified segments up to
  them in the folder ([§17.4](#174-revoking-a-device)); usability up to the
  newest segment present is not enough, since a folder writer can delete the
  newest ones. If the snapshot pinned by the checkpoint is missing or
  unusable, the device falls back only to a valid, usable snapshot whose ACL
  version extends the checkpoint's and whose frontiers are at or beyond the
  checkpoint's floors for every stream (lowered to the cutoffs of revoked
  devices, [§13.1](#131-discovery)),
  and says so in the sync status; otherwise it stays incomplete and asks for
  a new invitation. The floors are used because the device does not know the
  header frontiers of a snapshot it never received
  ([ADR 0005](adr/0005-enrollment-checkpoint.md), section 7).
- **No usable snapshot.** A device that needs a base and finds no usable
  valid snapshot keeps its data, outbox and history, marks the scope
  incomplete, shows that a snapshot by an admin is needed and discards
  nothing until one appears.
- A snapshot created after a revocation MUST name an ACL version that includes
  it. An older snapshot MAY be used as a rebuild base only if its frontiers for
  revoked devices do not exceed their cutoffs and the remaining prefixes are
  replayed and checked against the cutoff hashes.
- A device that joins a club MUST load the newest valid snapshot of each scope
  it can read that is named by its authenticated enrollment checkpoint. It
  MUST verify the snapshot as specified above and then apply segments after
  the recorded positions. If the checkpoint names no snapshot for a scope,
  the device starts from the snapshot the rule "Choice of snapshot" selects,
  under the same checks (including the author rule and, while gated, no
  purges), with an ACL version on the pinned chain; without one it waits as
  under "No usable snapshot". It MUST NOT skip data that exists only in a
  snapshot, such as the initial snapshot ([§15.4](#154-initial-snapshot)).
  In both cases the scope is complete only when every floor of the
  checkpoint is reached ([§13.1](#131-discovery)).
- **Periodic snapshots.** A device that may author snapshots of a scope, is
  not blocked after a restore, has an unambiguous ACL chain, has the scope's
  starting state and has no stream of the scope `waiting` or `quarantined`
  writes a snapshot of the scope after a sync run when, since the newest
  valid snapshot of the scope in the folder (by any admin), either more than
  1,000 segments were accepted (sum over streams of position minus snapshot
  frontier), or at least 30 days passed by the snapshot's HLC and at least one
  segment was accepted. A purge applied on the device (written there or
  received) also triggers a snapshot of its scope in the next sync run, and
  so does reading own segments back after a restore
  ([§8.4](#84-rollback-protection), "Snapshot owed"). After that, the scope is due
  while the folder holds no valid snapshot from the corrected one on ("Corrected
  snapshot" there).
  Implemented at the end of every sync run, after the pull: an active
  device with `rw` on `admin` and on the scope in the head writes it only
  when the scope is complete (starting state present, floors reached, no
  rebuild pending, no own segment missing after a restore, changes missing below its
  positions looked for, [§8.4](#84-rollback-protection)), its base is not due to be checked
  ([§8.3](#83-concurrent-acl-edits), "Bases from before the rule"),
  the scope is not marked as not verified ("State that was never verified" above),
  no stream of the scope is `waiting` or `quarantined`
  (with the exception below),
  no file of this device waits for upload (so the segments its own frontier
  names are in the folder) and the outbox holds no change of the scope (the
  local state would otherwise contain changes that are in no segment). The
  frontiers are this device's stream positions with their hashes, its own
  stream included; a stream of a device the head does not list, or of a
  revoked device beyond its cutoff or at it with another hash, stops the
  snapshot. The header names the head and its epoch; the HLC is a new tick
  of the device clock. As for segments ([§11.3](#113-writing)), the transaction
  that queues the file MUST first check that this head is still the accepted
  version and that the key is the one it commits to; otherwise it writes no
  snapshot, and the next sync run decides anew. "Newest valid snapshot" is the
  newest by HLC that passes every check of this section; a scope without one is
  due as well.
  A due scope gets no further snapshot while the folder holds one this device signed
  with the same frontiers and ACL version: it would say the same. That holds
  whatever keeps that one from being used, for example while it is not checkable,
  but not for an invalid one *(added with #687)*: its content is refused, or it was
  written on a branch of the access list that lost
  ([§8.3](#83-concurrent-acl-edits)), whose version has the same number. So that
  this does not add a snapshot on every sync run, a device writes none, also not
  for an approval, that it would refuse itself: for its content, or because the
  folder holds another segment file at one of its frontiers.
  While a newer one is not checkable, a scope is also due until the folder
  holds a usable snapshot of this device that names the current ACL version.
  Then the thresholds apply again, so that two admin devices that cannot check
  each other's snapshots do not write new ones in turn.
  A purge counts as applied since when this device holds a `["*"]` mark
  the snapshot lacks. While purges are gated, a state with a purge is not
  written. The file is queued in the transaction that reads the state and
  uploaded like a segment (temporary file, then link, [§18.2](#182-localfoldertransport));
  a failed upload stays queued with the same bytes. The periodic snapshot
  does not change the base the device itself started from. The thresholds
  are constants (1,000 segments, 30 days) that tests can override. As long
  as no join checkpoint names a periodic snapshot, a joining device still
  starts from the oldest valid snapshot per "Choice of snapshot"; periodic
  snapshots do not yet shorten a join.
- **Streams held by a lost ACL branch.** *(Added with #522, without a new
  format or protocol version: it changes only when a device writes a snapshot,
  not what a snapshot may hold or how it is checked.)* A stream that is
  `waiting` or `quarantined` does not stop a periodic snapshot of its scope,
  nor the snapshot an approving device writes to pin it, if a segment written
  on a branch of the ACL that the root key decided against
  ([§8.3](#83-concurrent-acl-edits)) holds it. That is the case when the file right after the
  last segment of the stream this device verified, read again for this check,
  meets all of these:
  1. it is a segment of this club with the device, scope and `seq` of its name
     ([§13.2](#132-verification) rules 1 and 2), and its `prev` names the
     verified segment before it (rule 4);
  2. this device knows an ACL version outside its chain with exactly the number
     the segment names, in which the stream's device is listed with `rw` on the
     scope and the scope has the epoch of the header;
  3. it is signed with the key that version lists for the device;
  4. the device is not in the head, or it is active in the head and the named
     version is above the head.

  Under 4 the selected chain does not judge the segment: a device the head
  does not list is rejected and its stream quarantined for good, and a version
  above the head makes the stream wait
  ([ADR 0010](adr/0010-own-stream-after-lost-acl-branch.md), section 3). Every
  other cause stops the snapshot as before: a gap, a file that cannot be read
  now, a missing key, a newer schema, invalid content, a fork within the
  stream, a revoked device, an unreached floor, a pending rebuild, and a
  version above the head that no known lost version with that number explains.
  The status of the stream and its text are not used for this, and they do not
  change. The snapshot is the same as any other: its frontier for the stream
  is the position, the last segment that counts, and its state holds nothing
  of the segment. If the segment counts later, because the selected chain
  reaches the named version, it lies after the frontier and is applied as
  after any snapshot. Compaction ([§15.2](#152-compaction)) does not use this
  exception. A device knows a version above its head only from a branch it
  followed itself, so one that never did still writes no snapshot while a
  stream waits for such a version. Rationale:
  [ADR 0004](adr/0004-erasure-snapshots-and-compaction.md), section 7,
  addendum #522.
- **Replacement after a revocation.** A snapshot becomes invalid when its
  author is revoked ([§17.3](#173-changing-a-role): losing `rw` means
  revocation). The admin action that revokes a snapshot author writes, right
  after the new ACL version, a new snapshot of every scope it may author,
  naming that version; a revocation is never delayed for this, and the
  dialog names scopes for which another admin must write one. Every device
  that may author a snapshot of a scope also writes one in its next sync run
  when an ACL change made the newest usable valid snapshot of that scope
  invalid. Implemented for the next sync run: a scope is due when a
  snapshot newer than its newest valid one is signed by an author who was
  allowed to author it in the ACL version it names and no longer is in the
  head, and the newest valid one names an ACL version before the first one
  in which that author lost the right (a replacement names a later version,
  so further files of a revoked device that still reaches the folder never
  make the scope due again). A snapshot file whose name carries an HLC more
  than the maximum drift of [§12](#12-hybrid-logical-clock) ahead of the
  wall clock does not count as newer for this check. Usability (gaps after
  the frontier) is not checked for this. The
  snapshot written by the revoking admin action and the dialog naming the
  scopes are not implemented yet.
- **Concurrent snapshots** of several admins are valid side by side; their
  file names never collide, and compaction does not rely on an order between
  them.

### 15.2 Compaction

Compaction is the only deletion of segments and snapshots. Details and
rationale: [ADR 0004](adr/0004-erasure-snapshots-and-compaction.md),
section 8.

An admin device that may author snapshots of a scope compacts it only if,
at the time of compaction, it meets the conditions for periodic snapshots
([§15.1](#151-snapshots)) and all of these hold. At the first failed check
it stops and deletes nothing. The exception for streams held by a lost ACL
branch does not apply here: no stream of the scope may be `waiting` or
`quarantined`, whatever holds it.

1. **Base C:** the newest valid snapshot of the scope that is at least 90
   days old (the retention period, not configurable in this version), read
   back from the folder and fully verified. The age is the smaller of the
   time since its HLC and the time since this device first saw the file
   (recorded locally, [§20](#20-local-state)). Verification: all checks of
   §15.1, plus a replay in an in-memory scratch database from the oldest
   retained usable snapshot S0 other than C that C covers
   (`S0.frontier[d] ≤ C.frontier[d]` for every stream; if there is none, stop)
   through the retained segments up to C's frontiers, with rows, values,
   purges and field clocks equal to C, except for values filled in locally
   ([§15.1](#151-snapshots)). A difference shows a security warning
   on admin devices. The comparison is made on a **normalized state**,
   because whether an op is a table row or waits in `pending`
   ([§13.3](#133-apply)) depends on the author's `members.core` state for
   rows that reference another scope: C and the replay are each built in an
   in-memory scratch database with foreign key enforcement off, C by loading
   its rows and then applying its `pending` ops by the field rules, the
   replay by doing the same with S0 and then applying the segments; the two
   databases are compared, `pending` is not compared on its own. What still
   waits in either database after that (a purge or a partial update of a row
   that never arrived) is compared too: both must hold the same set of
   changes, otherwise C differs. The scratch
   databases hold decrypted data: they are opened only as `:memory:`, never
   with a file path, with `PRAGMA temp_store = MEMORY`, are closed right
   after the comparison (also when it fails), and neither their contents nor
   the values of a difference are logged.
2. Every valid snapshot of the scope newer than C can be verified (none waits
   for a key, an ACL version or an app update).
3. C's frontiers do not exceed any revoked device's cutoff, and C names an
   ACL version that includes every revocation known to the device.

**Kept snapshots** are C, every valid snapshot newer than C, and for every
active admin device other than C's author its newest valid snapshot of the
scope (a fallback base if C's author is revoked later). If a snapshot is
kept only by this last rule and its HLC is older than the newest purge that
C covers (the newest purge mark in C), it keeps segments with erased values
in the folder; the sync
status on admin devices then names its author device with the snapshot's
date and recommends syncing or revoking that device, until a compaction no
longer keeps such a snapshot. It then deletes:

- for each stream `d`, the segments with `seq ≤ L[d]`, where `L[d]` is the
  smallest frontier of `d` in the kept snapshots (missing counts as 0);
- the snapshots of the scope that are not kept and that C covers
  (`C.frontier[d] ≥ S.frontier[d]` for every stream).

Nothing else: not a kept snapshot, not files outside `segments/` and
`snapshots/`, not files whose names do not match [§6](#6-storage-layout).
Order: check, list the folder again and recompute (start over once if
anything changed), delete the snapshots that may go, then the segments per
stream from the lowest `seq` upwards. A failed delete stops the run. An
interrupted run leaves the kept snapshots and all segments after `L[d]`; the
next run continues.

**Devices that come back after a longer time.** A device treats a missing
segment as compacted only if a valid, usable snapshot of the scope exists
that is at least 90 days old by its HLC and whose frontier for that stream
is at or beyond the missing `seq`; later segments of the stream alone are not
enough. It then rebuilds the scope from that snapshot (as after a revocation,
[§17.4](#174-revoking-a-device)): it loads the snapshot, re-applies its own
changes from `sync_history` and `sync_outbox` and replays the other streams
after the frontiers. Every other gap is an ordinary gap
([§13.1](#131-discovery)): the stream waits. If a valid snapshot covers the
missing `seq` but is younger than 90 days (a replacement base, ADR 0004,
section 7), the sync status shows the stream as "waiting for a base
snapshot" with the date it becomes usable, not as an ordinary gap. Its
unsent changes are kept and uploaded with their original HLC; they win or
lose by [§14.1](#141-fields), and changes to erased values are ignored
([§15.3](#153-erasure-gdpr)). The device trusts the snapshot's author as
described in §15.1 and lists and warns about the snapshot's purge marks as
described there.

### 15.3 Erasure (GDPR)

Tombstones keep data. When personal data must be erased, e.g. a former member
after retention periods expire, a device with `rw` on the scope and on
`admin` writes a
**purge op**: an op with `purge: [columns]` or `purge: ["*"]`. Details,
rationale and the list of tables and columns erased for a member:
[ADR 0004](adr/0004-erasure-snapshots-and-compaction.md), sections 1 to 5.

1. `purge` MUST NOT name primary key columns, foreign key columns,
   `created_at`, `updated_at` or `deleted_at`. `["*"]` means all other
   columns of the row in the applying device's schema, including columns
   added later, and the op MUST carry `set.deleted_at` and nothing else in
   `set`. The schema version that introduces purges admits only `["*"]`; a
   purge with a list of columns is invalid there (check 11). A later schema
   version may admit lists with an amendment of ADR 0004; then `set` MUST
   NOT name a listed column.
2. **Receiver checks** ([§13.2](#132-verification), check 11). A purge op is
   valid only if its table is on the allowlist of the segment's schema
   version and its `purge` has a form that version admits, and its author
   has `rw` on `admin`, besides `rw` on the scope, in the segment's
   `acl_version`. The allowlist is a fixed constant of `(table, scope)`
   pairs per schema version (the tables of ADR 0004, section 3; never the
   finance and SEPA tables, `finance_transaction_bank` or `donors`). It is
   not derived from the tables of a scope, so a table added to a scope later
   is not covered; the list is extended only with a new schema version. An
   invalid purge op makes the segment invalid. Whether the member has left
   is checked by the author's app only: a receiver check against applied
   state would depend on arrival order. Instead every device lists every
   applied purge op (table, author, time, member), and admin devices warn
   unless the member of the row (`members.id`, `member_id`, or for
   `member_guardians` also `guardian_member_id`) had an exit date on or
   before the purge's date or a tombstone just before it; an unknown row or
   member warns too, and an exit date the app cannot read counts as none. The warning reads arrival-dependent state, so admin
   devices may warn differently; it never changes what is applied. The
   entry is written in the transaction that applies the segment, before the
   op is applied, and holds only ids and clocks (`sync_purge_list`,
   [§20](#20-local-state)); if it cannot be written, the segment is not
   applied. A purge op whose row is still missing is listed when its
   segment is applied (row unknown, so admin devices warn), not again when
   it leaves `sync_pending`. The purge's date is the date of its HLC on the
   receiving device's calendar.
3. Every device writes the **erased value** to each purged column: `NULL` if
   the column is nullable, otherwise its constant default, otherwise `''`
   (text) or `0` (number). Row id, tombstone and field clocks are kept.
4. **A purge is absorbing.** A purged column ignores every later op,
   whatever its clock; its field clock is the clock of the newest purge op
   that covers it. A row purged with `["*"]` keeps `deleted_at` from its
   newest `["*"]` purge op and cannot be restored. The result does not depend
   on arrival order. The marks are field clock rows with `purged = 1`, plus a
   row with column `*` for a `["*"]` purge ([§20](#20-local-state)). On a
   row marked with `["*"]`, the columns a purge never erases (primary key,
   foreign keys, `created_at`) keep the normal field rule of
   [§14.1](#141-fields), so that an edit of a foreign key ends the same
   whether it arrives before or after the purge. A purge op on a row that
   does not exist yet waits in `sync_pending` until the row arrives; it never
   creates the row. In a snapshot, the clock of a row's `["*"]` mark is the
   clock of its `deleted_at` cell.
5. In the same transaction the device removes the purged values from every
   local table that copies synced values: it replaces them with the erased
   value in `sync_history` and `sync_pending` (and records later ops for
   purged columns there with the erased value). From an op in `sync_outbox`
   it removes the purged columns, and the op itself if
   nothing is left and no void own segment holds it
   ([§8.3](#83-concurrent-acl-edits)); an insert keeps the `NOT NULL` columns without a default,
   with the erased value. If another device made the purge and the key of the
   table names other rows, it loses them too, and gets them back with the erased
   value when it is sent, unless a change of another device that counts is known
   to make the row. Erased values in it would overwrite those of the
   others if the purge turns out not to count
   ([§8.3](#83-concurrent-acl-edits)). It also sets
   `audit_log.data` to `NULL` for entries of the purged row (named by an
   `entity` of the row's table and the row's id as `entity_id`; a matching
   id under another entity is not touched), and deletes the
   `sync_conflicts` entries of purged columns that name the row (as `pk` or
   `kept_pk`) and re-runs [§14.2](#142-unique-values) for the old value.
   Segments in `sync_uploads` are not rewritten (they must be retried with
   identical bytes, [§11.3](#113-writing)); their values leave with
   compaction after upload. A new local table that copies synced values MUST
   be added to this list. The connection runs with
   `PRAGMA secure_delete = ON`; after the transaction the device runs
   `PRAGMA wal_checkpoint(TRUNCATE)`.
6. The next snapshot does not contain the values but records the purges
   ([§15.1](#151-snapshots)). Compaction ([§15.2](#152-compaction)) removes the
   segments that still contain them, after the retention period.
7. Purges are carried over to a restored database
   ([§8.4](#84-rollback-protection)).
8. A purge that still waits in the outbox when its author loses `rw` on `admin` is
   never sent. The device undoes it and names the row, so that an admin can
   confirm the deletion again ([§8.3](#83-concurrent-acl-edits), "Final erasures
   never sent").

**Implementation status: application is gated.** The current version
checks purge ops and snapshot purge marks as described above (an invalid
one quarantines the stream), stores marks it holds and refuses local writes
to erased values, but it does not apply purges yet: a segment with a valid
purge op waits like a segment of a newer schema ("please update the app",
[§13.2](#132-verification) rule 10), and a snapshot with purge marks or
pending purges is not used. Application is switched on (one switch in the
sync engine) only together with the list of applied purges and the admin
warning of rule 2 (issues #371 to #374; the list and warning for purge ops
and for the marks and pending purges of a snapshot taken over on joining
or by a rebuild are in place, #371, #372, #373). The carry-over to a
restored database (rule 7, #376) lands before or with it. The removal of
traces of rule 5 is in place (#375): applying a `["*"]` purge, received or
written by an erasure, clears the op copies, sets `audit_log.data` to `NULL`
for entries whose `entity_id` is the row's `id`, and re-runs
[§14.2](#142-unique-values) for the row in the same transaction, so that
its `sync_conflicts` entries go away and the other rows' flags are decided
anew. A failure in any of it rolls the whole purge back. After a sync that
applied segments, also own ones it read back or missed ones below its positions
([§8.4](#84-rollback-protection)), loaded a snapshot or rebuilt a scope (or
failed after it may have), and after an approval that applied missed ones first,
whether it succeeded or not, the device runs `PRAGMA wal_checkpoint(TRUNCATE)`; it also runs
it on every start, so a checkpoint a reader blocked is retried.

**Implementation status: erasing a member** (`POST /members/{id}/erasure`,
#338). The server erases a member in one transaction: it tombstones the
member and its dependants (if not done yet), writes one `["*"]` purge op per
row of the member in the tables of ADR 0004 section 3, applies it locally
like a received purge (erased values, marks, rule 5 for `sync_history`,
`sync_outbox`, `sync_pending`, `audit_log` and `sync_conflicts`), so
`audit_log.data` is `NULL` for entries that name the member or one of its
purged rows. If the device cannot
write a scope the erasure would write (one that holds rows of the member on
this device, or that the tombstones touch), nothing is written and the answer
names the scope; rows of scopes the device cannot read are not on it and stay
for "erasure incomplete" (not built yet). In a club the erasure is refused
while application of purges is gated, because other devices would stop at
the purge ops (the switch above); in local mode it is available. From then on
the store refuses local writes that would reference the erased member (a new
row, a foreign key naming it, or reviving a tombstoned row that names it).
Uniqueness conflicts (`sync_conflicts`) of the purged rows are re-checked in
the same transaction ([§14.2](#142-unique-values)); entries for the old value
of the member go away with it. The connection runs with
`PRAGMA secure_delete = ON`, and after the erasure the server runs
`PRAGMA wal_checkpoint(TRUNCATE)` (a failure, for example while a backup
reads the file, is logged by the member's id without values; it is retried
after the next erasure or sync that applies changes, and on the next start).
A member without a last name (legacy import) is confirmed with its id. While
application of purges is gated, a database with purge marks cannot be turned
into a club (409 `CLUB_CREATE_NOT_AVAILABLE`): the first snapshots
would carry the marks, and joining devices would not use them.

Not covered yet: legacy audit entries whose id could not be mapped
(`entity_id` `legacy:<n>`) keep their `data`, the opt-in choice of ADR 0004
section 2.2 is not built; backups written before the erasure still hold the
values, and the carry-over of purges to a restored database (rule 7, #376) is
open; "erasure incomplete" for rows of scopes the device cannot read is not
built; copies outside the protocol (below) are out of reach.

Erasing a member requires that the member has left (exit date on or before
today; one the app cannot read counts as none) or is already deleted, the app role ADMIN on a device with `rw` on
`admin`, and an explicit confirmation; the app never erases by itself. A
device writes purge ops only in scopes it can write; the rows of other scopes
are listed as "erasure incomplete" on devices that can write them and `admin`,
and are erased there on confirmation.

Copies outside the protocol cannot be erased by the app: versions and the
trash in the cloud storage, backups, and devices that are offline for good
or run an app without purge support. The documentation for clubs MUST
mention this.

Retention periods for finance records (§ 147 AO: 10 years) take precedence
over erasure. Finance records and the bank data copied into them
(`finance_transaction_bank`, `sepa_runs`, `sepa_run_items`) are not purged
when a member is erased. The UI MUST warn before purging finance data and
MUST say which finance records of the member stay.

A migration that adds a table with personal data of a member MUST add it to
the list in ADR 0004, section 3 (the allowlist, so with a new schema
version), or explain in its pull request why it is not erased.

### 15.4 Initial snapshot

A club is usually created on a device that already holds data from local
mode. These rows were written before sync existed: they have no field clocks
from the club's history, and changes in `sync_outbox` from before the club
was created are not part of any stream.

When a club is created ([§17.1](#171-creating-a-club)), the device therefore:
1. Assigns a field clock to every column of every row in synced tables that
   has none, all with the same HLC `G` (the club creation time) and its own
   `device_id`. Existing clocks are kept.
2. Clears `sync_outbox`. Every change in it is already in the local tables
   and therefore in the snapshot.
3. Writes one snapshot per scope with epoch 1 and an empty `streams` map.
4. Sets the next `seq` of every scope to 1. The first segment after the
   snapshot has `prev: null`.

The snapshot is the starting state for all other devices. Its rows behave
like any other data: later ops change them by normal LWW, since every
later HLC is greater than `G`.

A club created on an empty database still writes the (empty) initial
snapshots, so joining devices always find one.

If creating the club stopped halfway and was undone ([§17.1](#171-creating-a-club)),
the next creation runs the same steps again. Columns that got a clock from the
first attempt keep it, and changes made since are in the local tables, so the new
snapshots hold the full state although step 2 emptied `sync_outbox` before.

**Recognising it.** *(Added with #972;
[ADR 0014](adr/0014-knowingly-handing-over-an-unverified-state.md), section 5. Local
only.)* A first snapshot of the club is a valid one ([§15.1](#151-snapshots)) that names
ACL version **1** and has no frontier above 0. Both are needed: one without positions that
names a later version may come from a lost branch of the ACL.

- An honest club has one per scope, or several with the same content. If a device finds
  two with different content, compared like a replay ([§15.1](#151-snapshots)), it cannot
  tell which one is true. The report of every sync then carries a security warning with the
  authors, in every scope the device may read, marked as not verified or not, and also if
  the second one turns up after the scope started. The warning marks nothing and changes no
  base.
- While a file cannot be read, a warning found before stays until the app is restarted. A
  snapshot whose state cannot be built at all is left out of the comparison, as if it were
  not there. A sync that ends with an error has no report, so no warning either; the next
  one looks again.
- Looking for them must not become expensive for anybody who may write to the folder. No
  file is read beyond the size limit ([§11.2](#112-encryption)); a larger one is no
  snapshot. A file whose header does not match its name, or shows that it is no first
  snapshot, is read once while it keeps its size and time. One that is damaged or not
  signed by its author may still be arriving: of these, one per scope is read again in
  each sync, in turn.
- **Not built yet:** the app does not show the warning, and no base is chosen by this.

## 16. Schema evolution

- `schema` in segment headers is the app's sync schema version (integer).
- An app writes segments with its own schema version.
- An app MUST NOT apply segments with a higher version. It shows "Please
  update the app" and keeps working with its local data.
- Every migration that changes a synced table MUST ship an **upcaster**: a
  function that converts ops of version `n-1` to version `n` (rename columns,
  set defaults, drop removed columns).
- A migration that adds, tightens or loosens a `NOT NULL` or `CHECK` of a synced
  table changes which segments are valid ([§13.2](#132-verification) rule 9) and
  MUST raise the version as well. Segments keep being judged by the rules of the
  version they name.
  - **Loosened:** older apps wait at the new version, so they never judge the
    new values.
  - **Tightened:** the upcaster MUST turn every value the older version allowed
    into an allowed one. The migration MUST do the same for the rows, and for
    `sync_pending`, `sync_outbox` and this device's ops in `sync_history`, which
    carry no schema version. Snapshots have no upcaster; loading older ones has
    to convert them.
- Columns MUST NOT be reused with a different meaning.
- `min_schema` in the ACL lets admins force old apps to update. Devices below
  it stop writing and show an update notice.

Schema versions:

| Version | Change | Upcaster from the previous version |
|---|---|---|
| 1 | First version | – |
| 2 | Optional column `members.gender` (`female`, `male`, `diverse`; NULL: no statement) | Ops stay unchanged (a missing column keeps its value, on insert NULL). An op of version 1 that names `members.gender` is rejected. Snapshots of version 1 are loaded as they are; their members have no gender. |
| 3 | Optional column `tasks.linked_event_id` (id of an event; NULL: no link; no foreign key) | Ops stay unchanged (a missing column keeps its value, on insert NULL). An op of version 2 or older that names `tasks.linked_event_id` is rejected. Snapshots of older versions are loaded as they are; their tasks have no link. |
| 4 | New table `group_qualification_rules` in `members.core` (minimum qualification per group) | Ops of version 3 stay unchanged. An op of version 3 (or older) that targets `group_qualification_rules` is rejected. Snapshots of version 3 (or older) are loaded as they are; they have no rules. |
| 5 | New event category `assembly` and new tables `assemblies` (key `event_id`) and `assembly_agenda_items` in `members.core` (general meetings) | Ops of version 4 stay unchanged. An op of version 4 (or older) that targets `assemblies` or `assembly_agenda_items`, or sets `events.category` to `assembly`, is rejected (the store of those versions refuses the category). Snapshots of version 4 (or older) are loaded as they are; they have no assemblies. An app of version 4 or older waits at segments of version 5, so it never reads the unknown category. |
| 6 | Column `assemblies.voting_min_age` (minimum voting age in full years, `NOT NULL DEFAULT 16`) | Ops of version 5 stay unchanged (a missing column keeps its value, on insert the default 16). An op of version 5 (or older) that names `assemblies.voting_min_age` is rejected. Snapshots of version 5 (or older) are loaded as they are; their assemblies have the minimum age 16. |
| 7 | Columns `assemblies.quorum_kind` (`none`, `percent` or `count`, `NOT NULL DEFAULT 'none'`) and `assemblies.quorum_value` (`NOT NULL DEFAULT 0`), the quorum of a general meeting | Ops of version 6 stay unchanged (a missing column keeps its value, on insert the defaults `none` and 0). An op of version 6 (or older) that names one of the two columns is rejected. Snapshots of version 6 (or older) are loaded as they are; their assemblies have no quorum. A pair that does not fit (unknown kind, value out of range) reads as `none`. |
| 8 | New table `assembly_resolutions` in `members.core` (resolutions with counted votes per agenda item) | Ops of version 7 stay unchanged. An op of version 7 (or older) that targets `assembly_resolutions` is rejected. Snapshots of version 7 (or older) are loaded as they are; they have no resolutions. |
| 9 | Purge ops ([§15.3](#153-erasure-gdpr)) and purge marks in snapshot rows ([§15.1](#151-snapshots)); only `["*"]` on the allowlist of [ADR 0004](adr/0004-erasure-snapshots-and-compaction.md), section 3 | Ops of version 8 stay unchanged. An op of version 8 (or older) that carries `purge` is rejected. Snapshots of version 8 (or older) are loaded as they are; a purge mark in one makes it invalid. An app of version 8 or older waits at segments of version 9 and asks for an update; it keeps erased values until it is updated. Until the purge list and admin warning ship, an app of version 9 checks purges but does not apply them: a valid purge op waits, a snapshot with purge marks is not used ([§15.3](#153-erasure-gdpr), implementation status). |
| 10 | Optional column `tasks.linked_inventory_id` (id of an inventory item; NULL: no link; no foreign key). The task stays in `members.core`, the item in `inventory`; a device without the item shows the link as removed | Ops of version 9 stay unchanged (a missing column keeps its value, on insert NULL). An op of version 9 (or older) that names `tasks.linked_inventory_id` is rejected. Snapshots of version 9 (or older) are loaded as they are; their tasks have no item link. An app of version 9 or older waits at segments of version 10 and asks for an update. |
| 11 | Optional columns `assembly_resolutions.election_role_id` and `election_member_id` (an election to a club office; NULL: no election; no foreign keys) | Ops of version 10 stay unchanged (a missing column keeps its value, on insert NULL). An op of version 10 (or older) that names one of the two columns is rejected. Snapshots of version 10 (or older) are loaded as they are; their resolutions are no elections. An app of version 10 or older waits at segments of version 11 and asks for an update. Taking an election over writes ordinary `member_roles` ops. |

## 17. Device lifecycle

### 17.1 Creating a club

1. Generate device keys and root key.
2. Write `club.json` + signature, ACL version 1 (the device as `board`), keys
   for epoch 1 of all scopes for the device and `root`.
3. Write the initial snapshots ([§15.4](#154-initial-snapshot)).
4. Show the recovery kit and delete the root private key from the device. The user
   MUST confirm they printed or saved it.
5. Only then store the storage location. From now on the club is in use.

**Confirming** (issue #636). The server hands the recovery kit out once, with the
answer to creating the club, and keeps it nowhere, not encrypted either. The
confirmation is a call of its own (`POST /collaboration/club/confirm`). It names
the club by its `club_id`, so that an old view never confirms a newer club, and
does not contain the kit. It can be repeated if its answer is lost, and it needs
neither the folder nor the device keys. A club whose creation stopped before the kit
was handed out cannot be confirmed. Until the confirmation the device exchanges
nothing and can invite nobody. Restoring a backup from before the confirmation over
the database of the confirmed club keeps the club in use
([§8.4](#84-rollback-protection)). If a database without a club was restored in
between, the remembered marks decide: once they show that the club was in use, for
example by a change this device wrote, it stays in use, with the folder noted in the
backup. **Limit:** a confirmed club in which nothing happened since counts as not
confirmed then, and so does such a backup if it is opened after a database of another
club that remembers no marks of this one.

**Undoing an unconfirmed creation** (issues #620, #636). Creating a club can stop
after the club was stored in the local database and before step 5: the folder cannot
be written or read, the answer with the kit is lost, or the app ends while it shows
the kit. The app cannot show the kit again, so the club is not finished but given up.
- **State.** A club without a storage location is an
  **unconfirmed creation** if this device wrote every snapshot its scopes start
  from, for epoch 1, and nothing says that the club was in use: no invitation, no
  pinned request, no stream position, no access list after version 1 and no
  competing one. A member whose folder cannot be reached has a storage location; a
  join has an invitation; an interrupted recovery ([§17.5](#175-recovery)) has no
  snapshots. A club that is blocked after a restore
  ([§8.4](#84-rollback-protection)) is never taken for one. Devices that got stuck
  with an earlier version are recognized the same way.
- Until it is confirmed or undone the status is `creating`, the device may not read
  or change data, and creating, joining and recovering a club fail with
  `CREATION_PENDING`. The server cannot tell whether the kit is still shown; the UI
  reports an interruption only if it is not.
- **Undoing** is started by the person, never by the app. Somebody may have kept the
  kit and used it on another device already. So the app first looks for files that
  creating a club does not write: requests, invite markers, further access lists,
  segments, or keys and snapshots of another device. If there is one, nothing is
  changed (`UNFINISHED_CLUB_IN_USE`). What can be seen counts, also if a
  part of the folder cannot be read. If there is none, and the folder is not known,
  cannot be read completely or does not hold the club any more, for example because a drive is not connected, this
  cannot be told. Then the app goes on only if the person agrees to that
  (`UNFINISHED_FOLDER_UNCHECKED`). A confirmed club is never undone.
  **Limit:** files of another device that the sync client has not delivered yet are
  not seen. A kept kit still opens the club that was given up, but not the new one.
- The app writes a backup next to the database, which does not hold the club, and
  then removes the local state of the club in one transaction. Rows of synced
  tables, field clocks and `sync_outbox` stay. The next club starts with new device
  keys ([§5.1](#51-device-keys)), takes over the clocks and writes its initial
  snapshots from the tables ([§15.4](#154-initial-snapshot)).
- **Folder.** Nothing in it is deleted or overwritten. Before the first file of a
  club is written, the device notes the club and its folder
  (`sync_unfinished_clubs`, [§20](#20-local-state)). A later creation passes over
  a folder it left behind and uses the next name, `… (2)`. The club of someone else
  under the same name is still refused.

**Joining with existing local data:** a device that joins a club
([§17.2](#172-inviting-a-device)) MUST start with empty synced tables.
Merging two independent data sets is not supported in version 1. If the
device holds local data, the app MUST offer to export or back it up, and
then clears the synced tables and `sync_outbox` before applying the club's
snapshots. It clears them only directly before it writes the join request, once
the new device keys are stored and `club.json` and the invite marker were checked.
These checks write nothing to the folder. The backup is made before the device
keys are generated ([§5.1](#51-device-keys)), so that it does not hold the
identity the club will know. A device that belongs to a club or is
joining one is never cleared.

### 17.2 Inviting a device

Steps:
1. **Admin device creates the invite.** It generates:
   - `invite_id`, 5 random bytes,
   - `invite_secret`, 10 random bytes (80 bits).
   It stores the intended role and expiry date (default 7 days) **locally** and
   shows an **invite code**: `invite_version || invite_id || invite_secret`,
   with `invite_version` the byte `0x02`, as 26 characters of uppercase
   base32 (RFC 4648 alphabet A–Z and 2–7, no padding) in groups of four, the
   last group of two, e.g. `AK2P-QX3M-4TFA-W3RB-NC5H-Y6LD-QE`. Non-canonical
   encodings MUST be rejected.
   - A new device MUST refuse a 24-character code (the v1 format of older
     admin apps, without version byte) before it writes anything and say
     that the admin app must be updated; it refuses other version bytes and
     lengths as well ([ADR 0006](adr/0006-safety-code-commitment.md),
     section 2). The version byte is bound into the proof and the marker.
   - The invite code is passed to the new member **only in person or read
     out on the phone**. The app offers no e-mail, messenger or other
     sending path for it, under no condition; this also applies to the
     WebDAV QR code or link below, which carries the code
     ([ADR 0006](adr/0006-safety-code-commitment.md), section 5). This
     holds also after all admin devices are updated: there is no signal
     "all admin devices updated" that an e-mail path could rely on, because
     a signed statement per admin device shows only a past state, cannot
     prove which app version runs now, and cannot rule out withheld ACL
     versions ([ADR 0006](adr/0006-safety-code-commitment.md), addendum
     #402).
   - The code does not contain the club id or the storage location, so it
     stays short enough to type. The joining device learns the club from
     `club.json` in the storage location the person selects.
   - For WebDAV storage, the app additionally offers a QR code or link that
     contains the storage URL together with the code.
   - 80 bits are enough because the secret is only used for the HMAC proof,
     invites expire after 7 days, and the safety code check follows.
2. **Access to storage:** the person must get access to the shared folder or
   WebDAV share through the storage provider. This is outside the app, and
   the app explains it.
3. **New device sends the request.** It generates its keys and a secret
   32-byte nonce `n_N` (OS CSPRNG, stored locally, not written to the folder
   before step 4 allows it) and writes `requests/<device_id>.json`:
   ```json
   { "type": "ocm.join.v2", "club_id": "...", "invite_id": "<b64>", "device_id": "...",
     "sign_pub": "<b64>", "age_recipient": "age1...", "person": "Erika Mustermann", "device_name": "Laptop",
     "commit": "<b64 of the 32-byte commitment below>",
     "proof": "<b64 HMAC-SHA-256(invite_secret_raw_10, join-v2 input below)>" }
   ```
   `requests/<device_id>.json.sig` contains the b64 Ed25519 signature over the
   exact request JSON bytes.
   The commitment is `SHA-256("ocm.join-commit.v2\0" || n_N)`. `commit` and
   the `nonce` fields of challenge and reveal MUST be canonical `b64` of
   exactly 32 bytes; otherwise the request is invalid and the challenge or
   reveal is treated as a foreign file.
   The signature MUST cover the exact UTF-8 bytes of the complete request
   object, including the proof. `device_id` MUST be derived from `sign_pub`.
   The proof input is the byte concatenation
   `"ocm.join.v2\0" || 0x02 || invite_id_raw_5 || sign_pub_raw_32 ||
   commit_raw_32 || age_recipient_canonical_ascii`, where `0x02` is the
   invite version byte; the HMAC key is `invite_secret_raw_10`.
   All fields MUST be decoded and validated before proof verification, and
   the proof MUST be compared in constant time.
   The request signature uses its own `sign_priv`.
   Requests of type `ocm.join` (v1, without commitment) MUST NOT be approved;
   the admin device shows that the new device needs an app update
   ([ADR 0006](adr/0006-safety-code-commitment.md), section 6). A new device
   MUST NOT fall back to a v1 request.
4. **Admin device checks the request:**
   - The proof must verify against a known, unexpired invite.
   - The invite must be unused.
   - The admin pins the exact request bytes, their SHA-256 hash
     (`request_hash`), and public keys being reviewed. Approval MUST build the
     ACL entry from that same pinned request, without rereading a replaceable
     shared-folder path; if the request in the folder no longer has the
     pinned bytes when the code is typed, approval is aborted and nothing is
     written. Pinning happens on refresh, without a user action.
   - **Challenge and reveal.** Only after pinning, the admin draws a 32-byte
     nonce `n_A`, stores it, and writes `requests/<device_id>.challenge.json`
     (`type: "ocm.join.challenge"`, `club_id`, `device_id`, `request_hash`,
     `nonce`). It issues **one challenge per invite** and stores the flag
     "challenge issued" in the invite's local record, atomically with the
     pinned request and `n_A`. Once it has, every other request using that
     invite (also a later one, or one of the same device with other bytes)
     makes the invite contested and none of its requests can be approved.
     If two or more valid requests use the invite when it would pin, it pins
     none and writes no challenge; a conflict once seen stays. The new device
     fixes the first challenge that matches its own request, then writes
     `requests/<device_id>.reveal.json` (`type: "ocm.join.reveal"`,
     `club_id`, `device_id`, `request_hash`, `nonce` = `n_N`), and never
     accepts another challenge. The admin accepts the reveal only if
     `SHA-256("ocm.join-commit.v2\0" || nonce)` equals the pinned `commit`.
     While the join runs, each side recreates its own file with identical
     bytes on every refresh if it is missing (the admin only while the
     pinned request is in the folder); neither overwrites a file with other
     bytes. Both files are unsigned; the order makes them safe
     ([ADR 0006](adr/0006-safety-code-commitment.md), sections 4 and 5).
   - The safety code is
     `SHA-256("ocm.join-sas.v2\0" || request_hash_raw_32 || n_A || n_N)`:
     interpret the first four digest bytes as an unsigned big-endian integer,
     reduce modulo 1,000,000, and zero-pad to six digits. The new device
     shows it only after it fixed the challenge; the admin device accepts the
     typed code only after it verified the reveal, and compares it in
     constant time. The admin displays the person's name; the new member
     reads out the code shown on the new device and the admin types it.
   - Admin and new member MUST compare the code over an independently
     authenticated channel (for example, in person or by calling a number
     already known to the admin), before approval. The shared folder is not an
     authenticated channel. A matching code binds the approval to these exact
     public keys; the displayed name alone does not.
   - HMAC proof establishes possession of the invite secret, not the identity
     of the intended person. Anyone who obtains the invite secret can make a
     valid request. The out-of-band comparison is therefore mandatory, not
     optional.
5. **Approval:** a new ACL version adds the device with the role, the
   relevant scope keys of all epochs are wrapped for it (exception: "Key of a
   lost branch", [§9](#9-scope-keys-and-epochs)), and the request file is deleted
   together with its challenge and reveal. The invite is marked used. The admin
   device writes the
   enrollment checkpoint of [§8.4](#84-rollback-protection), encrypted to the
   pinned request's `age_recipient`, with the pinned `request_hash` (never a
   hash of the request file read again from the folder), and shows an eight-digit confirmation
   code only after the new device has fixed the file and the four-digit
   receipt it then shows ("Datei empfangen") has been read out and typed in
   on the admin device and matches the file it wrote. The admin reads the
   code out over the same authenticated out-of-band channel used for the
   safety-code comparison. The channel need not be confidential: the code is
   useless to a listener once the file is fixed.
6. **New device starts syncing:** it fixes the single checkpoint file it
   finds, shows the receipt, accepts the code only then, compares it in
   constant time (three attempts; the join fails after the third wrong one),
   verifies the checkpoint, finds itself in the ACL, pins the checkpoint,
   makes the first attempt to write a completion note signed with its own
   device key (it means "checkpoint accepted", not "scopes complete"), and
   only then unwraps the keys and syncs. Unwrapping waits only for pinning
   and that first write attempt; only deleting the checkpoint file waits
   until the note is recorded (read back).
   If no checkpoint it can fix arrives within 14 days after it first sees
   itself `active` in an ACL version, or no matching code is typed within
   14 days after fixing, the join fails; a failed join needs a revocation of
   that device id and a new invitation with new device keys. The admin
   device treats only a valid completion note naming the file it wrote as a
   finished join, never a checkpoint file that is gone. Without one by its
   deadline (14 days after it released the code, or 28 days after writing
   if it never did) it releases no code any more, warns ("Beitritt nicht
   abgeschlossen"), keeps the record until the device is revoked and offers
   the revocation ([ADR 0005](adr/0005-enrollment-checkpoint.md), sections
   3 to 7).

**Invite markers.** So that a mistyped code is reported at once instead of
leaving the new device waiting, the admin device writes
`invites/<marker>.json` for every invite it creates, where `<marker>` is the
lowercase hex `SHA-256("ocm.invite-marker.v2\0" || 0x02 || invite_id_raw_5 ||
invite_secret_raw_10)` (`0x02` is the invite version byte; older apps used
`"ocm.invite-marker.v1\0" || invite_id_raw || invite_secret_raw`):

```json
{ "type": "ocm.invite", "club_id": "...", "expires_at": "2026-11-08T12:00:00Z", "used": true }
```

- `used` is omitted while the invite is open. The admin replaces the marker
  when the invite is used and removes it when the invite is withdrawn or has
  expired. On every refresh it (re)publishes the markers of its invites.
- Before writing the request (step 3) the new device computes the marker of
  the entered code. No marker, or one for another club: "unknown invite
  code", and nothing is written. A marker with `used` or a past `expires_at`
  gives the matching message.
- The marker names neither `invite_id` nor `invite_secret`; recovering a code
  from it is a 120-bit preimage search. Markers are unsigned hints only: a
  forged marker at most lets a request through that step 4 refuses anyway,
  and someone who can delete markers can also delete requests. A v2 marker
  does not show that a code came from an updated admin app: anyone who can
  write to the folder can write one for a code they made up
  ([ADR 0006](adr/0006-safety-code-commitment.md), section 5, residual
  risk).

**Rejection.** Rejecting a request (also after three wrong safety codes)
writes `requests/<device_id>.rejected.json` before deleting the request with
its challenge and reveal:

```json
{ "type": "ocm.join.rejected", "club_id": "...", "device_id": "...", "invite_id": "<b64>", "by": "<admin device_id>" }
```

`.sig` holds the b64 Ed25519 signature of the rejecting admin device over the
exact bytes. A joining device accepts the notice only if `by` is an active
admin in its accepted ACL, the signature verifies with that device's key, and
`club_id`, `device_id` and `invite_id` match its own pending request. It then
deletes the notice, its own reveal and its request if still there, and its
local club state, and tells the person that it was not admitted. Likewise,
once it finds itself `active` in an accepted ACL version (step 6), it stops
republishing its reveal and deletes the reveal and its request if still
there ([ADR 0006](adr/0006-safety-code-commitment.md), section 4). The
absence of the request file alone is never read as a rejection: an approval
also deletes it, and the ACL file may arrive later.

**Size.** Readers stop reading the files of a join at these limits *(since #1007)*:

| File | At most | Larger than that, it counts as |
| --- | --- | --- |
| request | 16 KiB | malformed: not approved, can be rejected |
| challenge, reveal | 4 KiB | a foreign file |
| invite marker | 4 KiB | missing; the admin device replaces it |
| rejection | 4 KiB | missing |
| `.sig` of a request or rejection | 4 KiB | a signature that does not verify |

All fields have a fixed size except for the names in a request. These have at most 1,024
bytes each ([§8.1](#81-format)) and take up to 12 KiB in JSON, and everything else in a
request less than 1 KiB. Each of the other files takes less than 400 bytes. So every file an
app ever wrote fits, unless it is a request with longer names, which is malformed anyway. A
rejection leaves `invite_id` empty if the request names one of more than 64 bytes, and there
is none for a request that is too large. Such a device waits until the person cancels.

**Number of requests.** The number of requests in the folder is not limited, but the admin
device lists only some *(since #1007)*: at most 20 for each of its invites whose proof they
have, and at most 20 of all others together. This hides no request that could be approved:
if several requests have the proof of an unused invite, all of them are contested. Once
listed ones are rejected, others take their place. The admin device keeps the content of a
request in memory only while it is valid.

**Cancelling.** While waiting, the new device may withdraw its request: it
deletes its request, challenge and reveal (and any rejection notice) and its
local club state.
A new join of the same device has new device keys ([§5.1](#51-device-keys)). While
it still knows its former device id, it removes leftover files of an earlier
request under that id; a recovery with the kit tries to do the same. Once the
admin device has issued a challenge for the invite, a new join needs a new
invite (the admin issues one challenge per invite and sees any other request as
contesting it). The new device knows this only once it
has fixed a challenge, and then says so when the person cancels.

### 17.3 Changing a role

- A new ACL version with the new role.
- If the change removes `rw` on any scope, it MUST be done by revoking the old
  device with cutoffs and inviting a new device with a new key pair. A revoked
  device is never reactivated. The only exception is resetting the roles with
  the recovery kit ([§17.5](#175-recovery)): it cannot wait for a new device of
  everybody whose rights were enlarged, and it names the devices that lose `rw`.
- If read on a scope is removed while `rw` is not removed, start a new epoch
  for it ([§9](#9-scope-keys-and-epochs)).
- If read is added, wrap all epochs of the new scope for the device (exception:
  "Key of a lost branch", [§9](#9-scope-keys-and-epochs)).
- If `rw` on a scope is added, start a new epoch for it. If `rw` on `admin` is
  added, start one for every scope the device then has `rw` on
  ([§9](#9-scope-keys-and-epochs), "Prepared segments" below).
- If a role change fails after its key files were written, the device may have
  keys the ACL does not allow it. The next version of any kind starts new epochs
  for these scopes, unless the device may read them by then
  ([§9](#9-scope-keys-and-epochs), "The current key is with a non-reader").
  **Limits:** data of earlier epochs stays readable for the device, and without
  a next version also the current epoch.

The second point is needed because a segment counts by the ACL version it
names ([§13.2](#132-verification), rule 5), however old that is: without a
cutoff the device could go on writing under its former role. The app refuses
such a role change and writes nothing (issue #550). Earlier app versions
published it, so chains can hold such versions; they stay valid. If the device
is revoked later, there is no cutoff for the scopes it lost, and nothing of
its streams there counts any more, also not what it wrote with the right to do
so. This does not depend on trust or on the device being in sync. The app warns
before such a revocation and asks for consent ([§17.4](#174-revoking-a-device),
"Warning before a loss").

To keep these changes, the device first gets a role with `rw` on every scope
it ever wrote and on every scope it writes now, and is revoked right after:

- The role before the change is enough only if it covers all of that. With
  crossing roles (treasurer, then secretary) the app refuses to give it back,
  and after several changes it may cover only a part. Then the device gets the
  board role, which has `rw` on every scope unless the ACL changed it. It is
  only the fallback, because the device can then get the keys of all scopes and
  compete with its revocation (below).
- The role change wraps every epoch of the scopes the device can then read
  ([§9](#9-scope-keys-and-epochs)), and these key files stay in the folder. With
  access to the folder the old device can read what these epochs encrypt, also
  after its revocation. So its access is withdrawn, and the withdrawal in
  effect, before the role change.
- What matters is whether the old device can reach the folder, not only whether
  the club trusts the person. A lost or stolen device can still be signed in to
  the person's storage account: first the password of the account is changed and
  the device signed out there. The folder is shared with the person again only
  when the device cannot reach it in the wrong hands, and never if the club does
  not trust the person.
- A device with an admin role, however briefly, can compete with its
  revocation ([§8.3](#83-concurrent-acl-edits)). So the recovery kit is used
  once more afterwards ([§17.5](#175-recovery)). The club checks the devices and
  roles in the ACL before, as the kit confirms them.
- The cutoffs are the admin device's own positions ([§17.4](#174-revoking-a-device)).
  It syncs before the revocation; what has not arrived by then is lost.
- Segments the device wrote with its former rights after the change, and which
  the admin device accepted, lie below the cutoff and stay valid.
  Nothing tells them apart from rightful ones. So the club checks the content of
  every scope the device had `rw` on before the role was given back, then or
  earlier.

**Prepared segments**
([ADR 0011](adr/0011-new-epoch-when-a-device-gains-write-rights.md)). A segment
names its ACL version only by number, and one above the head waits
([§13.2](#132-verification)). So a device can put segments into the folder that
name the version of a role change to come. They do not count: the scope gets a new
epoch with a key that did not exist before ([§9](#9-scope-keys-and-epochs)). A
prepared segment names the old epoch or is not encrypted with the new key, and is
void either way, whether or not somebody syncs before a revocation. The same
holds for prepared purges and snapshots. **Limits:**

- **Older apps.** A larger role given by an admin device with an app version from
  before this rule starts no epoch, and prepared segments count on all devices.
  Updated devices MUST NOT refuse such a version or judge segments under it
  differently: existing chains hold such versions, and older apps would decide
  otherwise. So the admin devices are updated first, and roles are given only on
  updated ones. If an older app gave the role, the club checks every scope the
  device has `rw` on with it; with the board role these are all scopes.
- **Revocations belong on an updated device too.** An older app may still use the
  key of an attempt from before the larger role for the epoch of a later
  revocation.
- **Older versions.** Segments naming a version in which the device had the right
  count until it is revoked.
- **The new key itself.** It is in the folder shortly before the ACL version. A
  device that can still reach the folder can write with it from then on, and any
  reader can pass it on. So the access is withdrawn first, as above.
- **Larger roles from before the update.** What was prepared for them counts. The
  app cannot find it.
- **ACL forks.** Because more versions start an epoch, more changes from a losing
  branch no longer count after the decision ([§8.3](#83-concurrent-acl-edits)):
  those written under an epoch of a larger role there, and those that name the
  number of a larger role on the selected branch but the old epoch. They stay on
  the device of their author, and **only there**: if it is lost, so are they,
  until sending them again ([ADR 0010](adr/0010-own-stream-after-lost-acl-branch.md),
  section 2) is implemented.

### 17.4 Revoking a device

1. The admin device marks the device `revoked` in a new ACL version.
2. It sets `cutoff[scope]` for every scope in which the device had `rw` to the
   highest **contiguous, verified and accepted** sequence and the complete-file
   hash at that sequence; use `{seq: 0, hash: null}` if no segment was accepted.
   This entry has two meanings nobody can tell apart afterwards: the admin
   device read the scope completely and nothing of the device counts there, or
   it **does not know** the position. In the second case everything the device
   ever wrote in the scope is discarded, also what others have applied. The app
   asks before it does that (see below).
3. Segments the revoked device writes later are rejected by everyone, as are
   segments the admin had not yet seen.
4. A new epoch starts for every scope the device could read. The revoked device
   gets no file with its key, also no key copy: a version it signs itself does
   not make it a recipient ([§9](#9-scope-keys-and-epochs)). Exception: the
   recovery kit is used on a device that does not know the revocation, or for a
   branch that lists the device as active ([§17.5](#175-recovery)).

**What the removed device can still read** (issue #791). It keeps its old keys. A
device that has accepted the new version creates no segment and no snapshot from
the chain before it any more, also not in a sync that was running at that moment
([§11.3](#113-writing), [§15.1](#151-snapshots)). A revocation does not wait for
such a sync. With access to the folder, the removed device can still read:

- everything written before, including finished files that still wait for upload:
  their `seq` and hash are fixed, so they go out unchanged;
- what the revoking device writes between publishing the new version in the folder
  and accepting it in its own database, as if written right before the revocation;
- what a device writes that does not know the new version yet, for example while
  offline. The others accept that on purpose ([§9](#9-scope-keys-and-epochs),
  [§13.2](#132-verification));
- changes that wait in the outbox with an older **clock epoch** than the head's:
  they may go out under an older version, whose key the device can have. The app
  never raises clock epochs itself today. All other waiting changes go out under
  the new version, also those made before it;
- **known gap** (issue #795): what a sync still writes if an undecided ACL fork
  becomes known while it runs. [§8.3](#83-concurrent-acl-edits) forbids writing
  during an open fork, but the accepted version stays the same, so the check of
  [§11.3](#113-writing) does not stop this one sync. The next sync stops before
  it writes anything. The removed device, also an admin device, can read these
  segments and snapshots with its old key only if the writing device has not
  accepted the removal, which is on a branch it does not follow. If it has, it
  writes with the new key. Causing the fork takes a version validly signed by an
  admin device; write access to the folder alone is not enough.

**Warning before a loss** (issue #557). A scope in which the device had `rw` in
any earlier version of the accepted chain, but not directly before the
revocation, gets no cutoff ([§8.2](#82-validity), rule 9). Everything the device
ever wrote there then stops counting on every device, for good. So the app
refuses the revocation with these scopes, unless the person agreed to all of
them. This is a rule for the revoking app, not for the validity of a version:
apps from before it revoke without a warning.

- Every version counts, so crossing roles and changed permissions of a role are
  covered. The check uses the chain read directly before signing. If a scope was
  added since the person agreed, the app refuses again.
- No scope is left out because no change of the device is known there. That
  proves nothing: the folder may lag behind, files may be gone, or the revoking
  device cannot read the scope, while another device has applied such changes.
- A refusal writes no key file and no version. The check applies in the same way
  to a revocation with the recovery kit. Adding the second version to an
  existing revocation needs no consent, as it loses nothing more.
- The way to keep the changes is in [§17.3](#173-changing-a-role). The app
  explains it, but does not run it as one step: it cannot check whether the
  device can still reach the folder.

**Warning when the position is not known** (issue #566). In a scope in which the
device has `rw`, a cutoff that is too low discards, for everyone and for good,
changes that others have applied; they have to rebuild the scope. So the app
also refuses the revocation while it does not know the position in such a scope,
unless the person agreed to all of these scopes. Like the rule above, this holds
only for the revoking app, also with the recovery kit, and a refusal writes
nothing.

- **Not known** is the position in a scope that the revoking device
  - may not read,
  - has no starting state for yet, for example after the recovery kit, after
    joining, or after a role that reads more,
  - has loaded a starting state for, but not read through once since then
    (`sync_scopes.unread`), because the sync stopped in between; the same holds
    after it could not read the scope for a while, and in every scope after a
    database backup was restored or another database file was chosen
    ([§8.4](#84-rollback-protection)), as the positions are then those of the
    backup or of that file,
  - still has to rebuild (`sync_rebuild_pending`),
  - or has not read up to a floor of its enrollment checkpoint
    (`sync_checkpoint_floors`), whichever device that floor belongs to, since the
    folder is then evidently incomplete. A fork stored at such a floor
    (`fork_seen_at`, `base_fork_seq`, [§13.1](#131-discovery)) keeps it from ever
    being reached, so syncing does not help then,
  - or has marked as not verified ([§15.1](#151-snapshots), "State that was never
    verified"), however far it read since *(added with #972)*: the positions may come from
    a manipulated snapshot, while a cutoff counts for every device. Syncing does not help
    then either;
  - and also if the stream of the device itself is `waiting`, or `quarantined`
    after failed attempts by one of these files. Syncing does not help then, as
    the stream is not read again:
    - A file without a valid signature of the device. It may just have arrived in
      part, and another device may have read on.
    - A segment the device validly signed whose `prev` does not match
      ([§13.2](#132-verification) rule 4, issue #579). The signature proves who
      wrote it, not that this device stands where it has to connect to. The
      position may stem from a snapshot with a wrong hash at its frontier, or
      the device signed two segments at one `seq` and the others follow the other
      one.
- Where syncing does not help, the app says so and does not offer it.
- In all scopes it is not known while the check after leaving a branch of the ACL
  is due ([§8.3](#83-concurrent-acl-edits)): the position stems from the other
  branch, and segments that were void there may count now. This also holds if the
  refresh of the revocation itself takes over the selected branch. The next sync
  does the check.
- **Known** is it in every other scope. If nothing of the device counts there,
  `{seq: 0, hash: null}` is right and nothing is asked. A stream `quarantined` for
  a segment the device itself validly signed and whose `prev` matches
  (`sync_streams.signed_fault`) is known too: the fault is proven, and revoking
  the device at its last valid segment is how such a stream is resolved. This
  does not hold for a stream stopped by a fork at a floor, which sets
  `signed_fault` as well: the floor above leaves its scope unknown.
- A device can keep its stream `waiting` everywhere on purpose, with a gap or a
  very high ACL version. If the warning stays on another admin device that is in
  sync as well, the person should not wait but agree to the loss.
- The check reads the database directly before signing, not the report of the
  last sync. So it also holds before the first sync and after a restart.
- With consent, the revocation always works, also if syncing never succeeds. A
  position that is known in part is used as the cutoff as it is, not 0.
- Consent to one kind of loss never covers the other: the way to avoid it is a
  different one. Here the person syncs first or, without read access, revokes
  from an admin device that may read the scope and is in sync. A stolen device
  first loses its access to the folder, so that there is time for this.
- If the device was given a role back just before ([§17.3](#173-changing-a-role)),
  a waiting stream can hold prepared segments. Syncing does not make them count,
  so the person syncs as in every other case. Only if an app version from before
  [ADR 0011](adr/0011-new-epoch-when-a-device-gains-write-rights.md) gave the role
  back, syncing makes them count: an admin device that synced completely before
  does then not sync again, but the person agrees to the loss and revokes the
  device at once. The club checks the content afterwards in any case.
- **Not covered** is a position that is known but old:
  - because the last sync was long ago (step 3);
  - because the newest files of a stream had not reached the folder on this
    device when it synced. Nothing shows that they are missing;
  - because the device lost read access to a scope and got it back, but never
    read the ACL in between. Then it does not know that it could not read the
    scope for a while, and its old position stays known;
  - because a backup was restored before the app had this rule, and the device
    has not synced since. This cannot be told afterwards.

**With the recovery kit** (issue #515), the root key signs the revocation and
directly after it a second version without changes. The revoked device can
still sign a competitor of the first version, but the second one decides
against every competitor, whenever it arrives
([§8.3](#83-concurrent-acl-edits)). The second version writes no key files and
follows the newest version of the chain at that time.

- If it fails, the revocation stays valid and the error is reported. Until
  then a competitor stops the club as before.
- Repeating the revocation with the kit adds only the missing version, also for
  a revocation signed by an admin device. If a root-signed version follows the
  revocation already, nothing is written, also not during a later fork. The
  recorded cutoff stays (§8.2 rule 9); asking for another one is reported.
- If a competing branch holds a version signed by the root key, for example
  another revocation, the device writes nothing more and reports the
  fork. It outweighs that decision only when the person repeats a revocation
  the root key signed and the device knew the other kit decision before. In
  all other cases the person names the branch ([§8.3](#83-concurrent-acl-edits), "Resolving"). If
  the other branch has won, no second version is written on it, and the
  revocation is reported as lost.
- **Naming the branch** is also needed where the device's head is not the end
  of a branch, as repeating then only reports the fork again: a competitor and
  another admin's change on top of the revocation both arrived before the
  second version, or the app ended before it stored the revocation and a
  competitor arrived. The recovery for the branch with the revocation makes
  the revocation final too.
- **Limits:**
  - The second version protects only where it is in the folder or a device
    already knows it. A removed admin who can still delete files in the folder
    can remove it and stop devices that never saw it. This affects only
    availability, but the person's access to the folder must be withdrawn too.
  - A change another admin made at the same time as the revocation, also a
    revocation, loses at once. That admin's device reports it, and it has to
    be repeated.
  - A version the root key signed on a competing branch can arrive after the
    check, while the device writes its own, and lose to it. The device reports
    this if it sees the version right after writing. If it arrives later, or
    reading the folder fails then, it loses without a report.
  - Another admin device that is still active can compete with either version
    ([§8.3](#83-concurrent-acl-edits)).
- The app does not offer this call yet. A person who first recovers with the
  kit ([§17.5](#175-recovery)) and then revokes signs the revocation with the
  admin device, without a root-signed version after it.

The accepted set is defined by the latest unambiguous ACL, not by the ACL a
client happened to have when a segment arrived. On learning a revocation,
clients MUST re-evaluate that device's entire stream against the final cutoff.
Any previously applied segment above the cutoff becomes invalid; clients MUST
rebuild the affected scope from a snapshot whose frontiers do not exceed the
cutoffs and the remaining accepted segment prefixes. A snapshot frontier at a
revoked device's cutoff sequence MUST match the cutoff hash. The snapshot of
a scope named by the device's pinned enrollment checkpoint is chosen as on
joining ([ADR 0005](adr/0005-enrollment-checkpoint.md), sections 6 and 7:
the pinned snapshot, a replacement only as section 7 allows, never an older
one). Every other scope, and every scope of a device without a pinned
checkpoint, takes the oldest snapshot that passes the checks of the rule
"Choice of snapshot" of [§15.1](#151-snapshots) and meets the following
condition; an older one that does not is skipped. A snapshot is used for a
rebuild only if it reaches, for every stream of another device, the higher
of the stream's floor (0 for a scope without a checkpoint entry) and the
position this device already verified (for a revoked device at most its
cutoff): its
frontier is at or beyond that position, or the segments after its frontier
up to it are present and verifying (§13.2), chaining from the frontier hash
to the verified hash at that position (the floor hash or, for a revoked
device, the cutoff hash where that is the higher one). A frontier exactly at
that position MUST carry the verified hash. A frontier beyond it MUST NOT
chain back to another hash at it: when the segment files between the
position and the frontier are present and each has the hash its successor
names, the hash they name at the position MUST be the verified one; when
one is missing or another file, the hash there is unknown and the frontier
counts as reaching it. For a device revoked with a cutoff for the scope
(§13.2 rule 6), the segments from the higher of the frontier and the
position up to the cutoff MUST also be present, signed by that device and
chain to the cutoff hash, even where this device's own stream forked at the
cutoff and so does not know the hash below it; only the segments up to the
position are applied. A missing or unverifiable
segment means the snapshot does not reach it, and the next candidate is
tried; a different hash at a verified position, or a validly signed chain
that ends at the cutoff with another hash than the cutoff's, is a fork and
is reported with a security warning, also when it is found only at a
replacement candidate. The client applies exactly the segments it verified
for this check in the same transaction as the reset, after the snapshot and
its own changes, and rolls the transaction back if a stream then ends short
of its position; a file that changes or disappears afterwards cannot roll
back verified data. Without such a snapshot nothing is reset. Rebuild all
derived scope state, including row values, `sync_streams`, field clocks,
history, pending ops and conflicts. An incremental apply that leaves effects
from invalidated segments is forbidden.

**Rebuild from an open base** ([ADR 0015](adr/0015-incomplete-snapshots.md), section 4; *since
the second part of #998*). A snapshot that is complete or can be completed
([§15.1](#151-snapshots), "Snapshots that lack changes") comes first. An open one may lack a
change whose segment is gone, and nobody else may have it. So before the transaction of such a
rebuild is committed, the client MUST compare the field clocks with those from before the reset,
waiting changes and the marks of final erasures included. This also holds for the base the scope
rests on already.

- **No clock may fall back** that the rebuild is not meant to take away. The changes in the
  history count as well, as one that goes now may have replaced them. Otherwise the transaction
  is rolled back, and the next base is tried. Without one nothing is reset: data, history and
  outbox stay, and the scope stays pending with the reason `rebuild_behind`.
- **Meant to go** are the changes of a removed device behind its cutoff, or all of its stream if
  the files show that this client had followed another branch of it, and those of void segments.
  A change that came with the present base names no segment. It does not count if that base
  covers more of the stream than the rebuild keeps, or if its HLC lies within a void segment.
  The HLC alone does not name a change, as a device may give the same one to several in different
  segments. So the client tells them apart by table, primary key and column too.
- **Settling the own stream** ([§8.3](#83-concurrent-acl-edits)) also rebuilds scopes, if own
  changes need another clock epoch. The same check holds there for what came from other devices.
  Own changes are left out, as settling takes some of them back on purpose. Without a base these
  own changes wait, and the report says `rebuild_behind`, or why the named snapshot was not used.
  An open base that loses nothing is used, so a missing file below it alone does not hold them
  back.
- What a final erasure in the new state absorbs did not fall back, nor did the same change
  (HLC and device) under another clock epoch.
- A base that was refused for this is tried again when the access list, the positions to reach
  or a file, key or ACL version it waits for changed, after an hour, and after a restart. Each
  attempt writes all scopes of the rebuild before it knows the result.
- **Limits: what may still be lost without a notice.**
  - A change that came with the base and is hidden by a newer one that goes now. That holds for
    final erasures too: if one came with the base, and a later one of the same row lies behind the
    cutoff of a removed device, an open base without the first can bring the value back.
  - A change that came with the base if the base goes beyond the cutoff of its removed device, or if
    its HLC lies between the first and the last one of a void segment of the same device.
  - All of the stream of a removed device that signed two branches, also the valid part before the
    fork, if its file is gone.
  - Another value under the same clock.
  - An own change that is only in the state, because the own segment is missing after a restore, if a
    complete snapshot without it is used, or any without it while the own stream is settled. The
    scope is reported incomplete then, as the own segment is missing.
- **Limits: what may hold a scope up** until the file is back, a complete snapshot or one with the
  change arrives, or the device is admitted anew. The data stays.
  - Only this client has a change, or its state holds made-up clocks of a manipulated snapshot.
  - A removed device signed two branches and deletes the files that show it. What the client has of
    it up to the cutoff then counts, and no open base holds that.

A final erasure ([§15.3](#153-erasure-gdpr)) above the cutoff does not count any
more either. When a client applied it, it also erased the values of the client's
**own** changes of that row in `sync_history`, and the snapshot does not hold them
if it is older than these changes. The client MUST read them back from its own
segments and put them back into the history in the rebuild's transaction, whether
or not it knows a lost branch of the ACL; otherwise the row would be empty on this
device alone, and the empty values could be sent later
([§8.3](#83-concurrent-acl-edits), changes of void segments). If one of these own
changes cannot be read back now (file or key missing), nothing is reset: the
rebuild waits with the reason `rebuild_behind`, as below. It does not wait if the
row is still erased after the rebuild, or its purge waits for the row, because a
purge that counts covers it: then the values stay erased. An admin device
names the rows that are back as deletions to repeat
([§8.3](#83-concurrent-acl-edits)). The purged values of changes that were not
sent before the erasure are lost. **Limit:** if the own segment never comes back,
the scope stays pending, with the way out of a new admission of the device.

Until the required prefixes and hash commitments are available, the scope MUST be
marked incomplete and MUST NOT be reported as converged. The client keeps this state per scope
(`sync_rebuild_pending`: the revoked device, its cutoff, the reason of the
last attempt and whether it carried a security warning) until a rebuild
succeeds, which removes it in the rebuild's transaction: while it is set, the
client applies no segment of the scope, reports it incomplete on every sync
and tries the rebuild again, also when no stream shows the invalidated
segments any more. When `members.core` is rebuilt, every scope of the
rebuild is kept pending. If the attempt met a security warning in any of its scopes,
it is stored for all of them with its reason, also if a usable base was found behind
the fork and only another scope failed. This also holds if the search for a base ends
at a file that cannot be read now: a warning found before that file, in that scope or
an earlier one, is stored; otherwise a scope already pending keeps its reason and its
warning. The sync still ends with the error. If a scope has no base and the attempt met
no warning until then, but one is stored, the client also looks through the scopes
behind it, as the stored warning does not tell which scope it came from: a warning found
there is stored and reported, and if a file needed for that cannot be read now, what is
stored stays, here without an error. So taking the base of one scope away does not lift
the warning of another. If only an own segment that is needed
(above) cannot be read now, the rebuild waits without an error, and a scope pending
with a warning keeps that and its reason unless the attempt met one itself; if that
file is missing or another one, what the attempt met decides. The warning goes with
the next attempt that reads everything it needs and meets none, and with the rebuild
*(all since #988)*. A restart does not lift the state, and a restore
keeps the replaced database's state ([§8.4](#84-rollback-protection)). The
same rebuild follows when a device left a branch of the ACL and applied
segments do not count under the selected chain
([§8.3](#83-concurrent-acl-edits)).

A persistent invalid file at the next sequence permanently blocks an
immutable stream; clients MUST NOT skip its sequence or overwrite it. Recovery
requires preserving the file for investigation, agreeing out of band on the
last valid sequence and hash, revoking the blocked device at that cutoff, and
enrolling a replacement device. Uncommitted local operations must be recovered
from the old device and re-entered under the replacement identity.

Lost or stolen devices are revoked the same way.

### 17.5 Recovery

If no admin device is available:
1. A device of the club (or a new device) enters the recovery kit.
2. It signs a new ACL version with the root key that makes it an admin
   device. If needed, it wraps the keys for itself (the root has all keys).
3. It deletes the root private key again.

A device without a club generates new device keys for this
([§5.1](#51-device-keys)), except to go on with an interrupted recovery (below).

The same step resolves an ACL fork ([§8.3](#83-concurrent-acl-edits)).

**Showing and confirming the access list** (issue #541). Before the kit is used,
the app can show the access list it would confirm: every device with person,
role and status, and during a fork the branches. At most 20 branches are listed,
or more if there are more authors, so that each author has at least one;
`truncated` says that some are missing from the list.
- For each branch the preview reports what it changed ([§8.3](#83-concurrent-acl-edits),
  "What a branch changed"), as the sync status and the `ACL_FORK` error do. With
  or without a fork it also names the roles whose permissions differ from the
  default roles ([§4.2](#42-default-roles)). These hints follow from the versions
  the ID of the state covers, so they do not change it, and they block nothing.
- The preview checks the kit against the club first and reads the folder anew.
  If the folder cannot be read, or holds no `club.json` or no ACL version, it
  fails; it never shows what the device remembers instead. It writes nothing,
  neither to the folder nor to the database, and a new device gets no club and
  no device keys from it.
- The preview returns the ID of the state: a hash over the newest version the
  device follows and the ends of all branches of an undecided fork, also of those
  the list leaves out. Each of these
  hashes covers all versions before it. Versions the root key already decided
  against are not part of it, but the ID also lists the hints described below.
  The ID stays on the device; it is not part of the protocol between devices.
- With this ID, the device signs only that state. It compares the ID when it
  reads the folder, before it changes anything, and again after a last reading of
  the ACL files directly before signing. If the state differs, or the folder
  cannot be read, nothing is signed, and a new device has kept its local data:
  they are cleared only after the last comparison.
  - A member refused at the first comparison has written nothing at all.
  - A member refused at the last one has stored the confirmed state in its own
    database, as a sync does, with its keys and drafts of new ones. In the
    folder it can only have added copies of keys for itself, one for each epoch
    of which it held a third key ([§9](#9-scope-keys-and-epochs)). Key copies
    for others, invite markers and the files of its own join wait for the
    refresh after publishing or for the next sync.
  - A new device has written nothing to the folder and is left without a club.
    It may have created its new device keys already, and removed files of an
    earlier join request of its own.
- If further root-signed versions are needed to outweigh other branches
  ([§8.3](#83-concurrent-acl-edits)), each is signed only while no version is
  known that was not part of the confirmed state. Otherwise the fork stays
  open and has to be decided anew.
- A version that reaches the folder after the last reading cannot be noticed
  before signing. If it competes with the new root-signed version, that is an
  open fork, which is shown. If it lies on a branch the person decided against,
  it loses.
- **Remaining window:** if several root-signed versions are written, a competitor
  of the first one can arrive after the last reading before the second one. The
  second one then decides against it: it loses although nobody saw it, and no
  open fork shows it. The same holds for each further version.
- For now the confirmation is optional in the API; without it the current state
  is signed unseen.

**Hints that the access list may be wrong** (issue #545). The preview also
reports what the folder and the versions this device remembers say about
revocations that are missing from the list. Hints never block the recovery.
- **Lost revocations.** Devices that are active in the list shown although a
  valid version on a branch the root key decided against revoked them, for
  example one that was held back in the folder until the kit had signed another
  branch. During a fork this is reported for each branch. A device that was
  removed after all is not reported. The app does not say that anything is wrong:
  whoever used the kit may have chosen the other branch knowingly. It does not
  repeat the revocation; a person decides that. A revocation on an undecided
  branch is not lost: the fork shows it.
  - Reported are the device, who signed such a version (each author once, with
    its highest one, at most 20), and the time its clock gave the version, which
    is not verified. A clock after the year 9999 is valid
    ([§12](#12-hybrid-logical-clock)), but its time is not shown; the same holds
    for the branches of a fork and for the purge list.
  - The names of the device and of the author are those of the last version that
    the list shown and the lost one both follow, as for the branches of a fork
    ([§8.3](#83-concurrent-acl-edits)), and never those of the lost version. An
    author that was not part of it is marked as new and listed last.
- **Gaps.** The access list in the folder is recognizably incomplete. Four kinds
  are told apart: a version without its signature, a signature without its
  version, a version whose previous one is missing or not valid, and a file that
  is damaged, forged or signed without authority. A file of a version that this
  device already has as a valid one causes no hint, and neither do names that
  match no pattern ([§6](#6-storage-layout)), such as conflict copies. Nothing
  from the files is reported, as they could not be verified.
- **Confirmation.** A hint that was not there in the preview refuses the
  confirmation like another state. What counts is the kind of gap, and for lost
  revocations the device; not the number of files or versions, and not who
  signed them. A hint that is gone again refuses nothing. This applies until the
  first root-signed version is written. Further ones that outweigh other branches
  go by the versions alone, so that a broken file cannot leave the fork open
  halfway.
- **Who can delay a recovery.** Broken files that stay as they are refuse at most
  four confirmations, one for each kind of gap, however many there are and
  whatever devices they name. A lost revocation takes a version signed by an
  admin device, also by a former one, based on a version in which it was an
  admin; these refuse at most one confirmation for each device with access.
  **Limit:** somebody who watches the folder can make a hint go away before each
  preview, by deleting the file or by adding the missing one, and cause it again
  after the preview. That can go on refusing confirmations. It is no new power:
  whoever can write to the folder can also delete the access list, which prevents
  the recovery as well. The person SHOULD then take away the other's access to the
  folder, or pause the cloud client while using the kit.

**Limit:** a file that is missing altogether and that nothing refers to cannot
be noticed. The app cannot report a revocation this device does not know, for
example one still held back in the folder. The confirmation only guarantees that what
is signed is what was shown. That a device which should be gone is still listed as
active can only be noticed by the person who reads the list. Without a fork the
app has nothing to compare names and devices with, and during one the last common
state may already have been manipulated: the person has to check them too.

**Going on after an interruption** (issue #544). On a new device a recovery can
stop halfway: the folder cannot be written, or the app ends. The access list may
name the device by then. So a new device forgets the club again only if nothing
was signed yet, with its keys and the drafts of new ones. Otherwise it keeps what
it stored, and the recovery stays **interrupted** until the kit is used again.
- **State.** The app stores the storage location last. A club without one is an
  interrupted recovery, unless the device joins with an invitation, created the
  club, or has read or written changes. A member whose folder cannot be reached
  has a storage location and is never touched. Devices that got stuck with an
  earlier version are recognized the same way; nothing is migrated.
- Until then the status is `recovering`, the device may not read or change data,
  and every other action, joining and creating a club included, fails with
  `RECOVERY_PENDING`.
- **Same club.** `club_id` and the root keys in the folder have to be those of the
  stored club, and the kit has to match them. Otherwise nothing is changed.
- **Same device.** The device keys stay the same. If the device is in the access
  list already, its entry is used and no second one is added. Existing key files
  are not overwritten: a key file already written holds the right key, and
  prepared epochs follow the rules for an aborted attempt
  ([§9](#9-scope-keys-and-epochs)).
- **Preview and confirmation** work as above, and count what the device stored as
  well. A version the first attempt wrote is a new state: it has to be shown and
  confirmed again. The kit then signs a further version. Together with a reset of
  the roles the answer again names the devices that lost `rw`, also if the first
  attempt had reset the roles.
- **Local data.** The backup of the first attempt stays. Data that came since is
  cleared only if the person agrees, and after a backup of its own, which does not
  hold the interrupted recovery. If going on fails, nothing stored is forgotten.

**Resetting the roles** (issue #551). A manipulated admin device can change the
permissions of the roles. Without a reset the kit takes them over and so confirms
them. On request it also sets the roles of the ACL to exactly the default roles
([§4.2](#42-default-roles)): missing ones are back, others are gone.
- It happens in the same root-signed version that makes the device an admin
  device, so the kit never confirms the changed roles, not even briefly. The
  format and the rules of [§8.2](#82-validity) stay as they are, and older apps
  accept the version. The app never resets roles by itself.
- It needs the confirmed ID of the state. If the state differs, nothing is
  signed (above). During a fork it applies to the chosen branch.
- The device with the kit gets the role `board`. Every other active device keeps
  the id of its role. If there is no default role with this id, the person has to
  choose one for the device; otherwise nothing is written, and the answer names
  the devices. The app does not guess.
- The key changes are those of any other version ([§9](#9-scope-keys-and-epochs)):
  a new epoch for every scope a device can no longer read or gains rights on, and
  the keys of the earlier epochs for a device that can read a scope again. If such
  a key is neither on this device nor in the root's key files, nothing is written
  to the folder (`MISSING_KEY` with the scope).
- An open invitation with a role that is gone fails when the device is approved.
  It is never approved with another role.
- What a device had not sent when it lost `rw` stays on it and is counted in the
  sync status as not sent. It is sent if the device may write the scope again.

**Limits of a reset:**
- **Read data.** What a device has read cannot be taken back.
- **Applied changes.** Changes that were applied under the changed roles stay. The
  club checks the content of the scopes concerned.
- **Older versions.** This is the exception to the rule that `rw` ends only with
  a revocation ([§17.3](#173-changing-a-role)). A segment counts by the ACL
  version it names, so a manipulated device can go on writing with a version from
  before the reset until it is revoked. The answer to the recovery therefore names
  every active device that had `rw` on a scope in an earlier version of the chain
  and has not now, with the scopes. It does not matter whether this reset took the
  right or an earlier change. As the list follows from the chain, every further
  reset names the device again until it is revoked, also if the answer to the
  first one was lost. An error answer has the list as well once the version is
  written. Only if writing it reports an error, the version can be in the folder
  without the list in the answer; the next reset then has it. **An empty list is no
  all-clear:** a device that keeps its `rw` is not in it, whatever it did before.
  Whoever does not trust a device has to remove it. For the scopes it lost there
  is then no cutoff, and nothing it ever wrote there counts any more, also not
  what it wrote rightfully; the app asks before
  ([§17.4](#174-revoking-a-device), "Warning before a loss").
- **The manipulated device goes on.** A reset does not remove it. While it is an
  admin device it can sign a competitor of the version that resets the roles. That
  is a fork, which nobody follows, and the kit has to decide again. A competitor of
  an earlier version loses ([§8.3](#83-concurrent-acl-edits)). After the reset it
  can also change the roles again like any admin device.

**On which device.** The kit confirms the access list as the device knows it. If
devices were revoked lately and one that made or knows the revocations is still
there, the person SHOULD use the kit on that one, and check the list of devices
there first. A revoked admin that can delete files may have hidden its
revocation from another device and may have opened the fork itself to make
somebody use the kit. Used on such a device, the kit keeps the revoked admin as
a reader, and that device writes it a copy of the key of the epoch the
revocation started ([§9](#9-scope-keys-and-epochs)): it can read at once what was
written since then. The device cannot detect this. The same happens on a device
that knows the revocation if the person chooses the branch of the revoked admin
there. So the person SHOULD choose one that does not list a revoked device as
active ([ADR 0009](adr/0009-acl-fork-decision-and-skipped-epochs.md), section 5).

## 18. Transports

### 18.1 Interface

```go
type Transport interface {
    // List returns the files under prefix, in any order.
    List(ctx context.Context, prefix string) ([]FileInfo, error)
    // NonDirs names the direct entries of dir that are no directories, also
    // links, which List leaves out. It fails with ErrBlocked if dir itself is
    // no directory (§9, blocked epochs).
    NonDirs(ctx context.Context, dir string) ([]string, error)
    // Get fails with ErrNotExist also if the path is blocked by something
    // that is no directory, or is no regular file.
    Get(ctx context.Context, path string) ([]byte, error)
    // GetLimited reads at most limit bytes and fails with ErrTooLarge for a
    // larger file; it stops after limit+1 bytes, also when the file grew after
    // List. Used for files with a size limit: checkpoints (ADR 0005), ACL
    // versions (§8.1), key files (§9), segments and snapshots (§11.2), the
    // files of a join (§17.2), and club.json (§7).
    GetLimited(ctx context.Context, path string, limit int64) ([]byte, error)
    // Create writes a new file. It MUST fail with ErrExists if the path exists,
    // and with ErrBlocked if something else stands in place of a directory.
    Create(ctx context.Context, path string, data []byte) error
    // Delete is used only for compaction and join requests.
    Delete(ctx context.Context, path string) error
}
```

Because files are immutable, transports do not need locking.

### 18.2 LocalFolderTransport

- Used with a folder synced by a cloud client.
- **Create:**
  1. Write to `.tmp-<random>` in the target directory.
  2. `fsync`.
  3. Hard-link (or, if the platform does not support it, rename with an
     existence check) to the target name.
  4. Delete the temp file.
- Remote changes arrive whenever the sync client gets to them. The device
  polls with `List` (every 30 s when active) and MAY use file system
  notifications. A "Sync now" action triggers a flush and a `List`
  immediately ([§23.2](#232-other-decisions)).
- Files that are still being synced fail verification and are retried
  ([§13.2](#132-verification)).
- **The folder is the one at the stored path**, not the directory that was
  opened: an open directory follows a rename. Before every sync and every
  file operation the device compares the two. If they differ, or the club was
  only just opened, it opens the path anew and uses that folder only if it
  holds a signed `club.json` with the pinned values ([§7](#7-club-genesis))
  or, if one of the two genesis files is missing, the newest ACL version the
  device accepted. Otherwise it reads no other file, writes nothing, keeps
  every change queued, reports the folder as missing and tries again at the
  next sync. A new identity alone is no error, because network drives and
  cloud clients may change it at any time.
- After a `Create` the device compares again. If the folder moved meanwhile,
  the write counts only if the file is in the folder at the path. The same
  holds if the file existed already.
- Limit: files a device wrote before its folder was moved are not written
  again. If the sync client had not uploaded them and makes the folder anew,
  they exist only in the moved folder.

### 18.3 WebDAVTransport

- `PROPFIND` (depth 1, recursive by directory) for `List`.
- `PUT` with `If-None-Match: *` for `Create`. `MKCOL` creates directories.
- Authentication: Basic auth with an app password, over HTTPS only. Clients
  MUST validate the server certificate and hostname, MUST reject HTTP URLs,
  and MUST NOT forward credentials to another origin or follow redirects that
  downgrade to HTTP. The password is stored in the OS keychain.

### 18.4 ServerTransport (removed)

Removed by [ADR 0003](adr/0003-no-server-mode-or-browser-access.md). There
is no transport to an Open ClubManager server. The section number is kept so
that references stay stable.

## 19. Server mode (removed)

Removed by [ADR 0003](adr/0003-no-server-mode-or-browser-access.md). The Go
backend listens only on `127.0.0.1` for the desktop UI. It has no `--serve`
mode, serves no web frontend to the network and offers no remote login. The
section number is kept so that references stay stable.

## 20. Local state

Each device keeps these tables in its local SQLite. They are never synced.

| Table | Content |
|---|---|
| `sync_device` | Own `device_id`, key references, next `seq` per scope, local HLC |
| `sync_club` | Pinned `club_id`, `root_sign_pub`, enrollment checkpoint with the floors already reached, highest accepted ACL version and hash; while joining: hash of the own join request, the secret nonce `n_N`, the fixed challenge `n_A` and whether the reveal was written ([ADR 0006](adr/0006-safety-code-commitment.md), section 7), the fixed checkpoint file (path, ciphertext hash, plaintext), the time the device first saw itself `active`, the time it fixed the file and the code attempts, after pinning the completion note's exact bytes and whether it was written and read back ([ADR 0005](adr/0005-enrollment-checkpoint.md), section 8). On admin devices: per written checkpoint (table `sync_issued_checkpoints`) the pinned request hash, the device id, checkpoint id, encrypted file, code, time written, receipt mismatches and the time the code was first released (the code until the deadline of ADR 0005 section 3, the record until a valid completion note, or until the device is revoked in the warning cases); per pinned join request the request bytes and hash, `n_A`, the verified `n_N` and the wrong-code count (kept until the invite expires if the request vanished), and in each invite's own record its version and whether a challenge was issued, written atomically with the pinned request (ADR 0006, section 7) |
| `sync_key_files` | The exact wrapped key files of a new epoch this device wrote, per scope, epoch and recipient, until the ACL commits to the key, and the `key_checks` entry of the epoch that was current when the attempt was made, its base, with the number and hash of the ACL version the attempt follows (`base_acl_version`, `base_acl_hash`) ([§9](#9-scope-keys-and-epochs)); dropped by a restore |
| `sync_spare_keys` | Wrapped scope keys a restore found no room for, because the replaced database holds another key of the same epoch, and whether each was a draft ([§8.4](#84-rollback-protection)) |
| `sync_key_recipients` | Who may have which scope key ([§9](#9-scope-keys-and-epochs), [ADR 0012](adr/0012-new-epoch-when-a-key-is-with-a-non-reader.md)): scope, `key_checks` entry and recipient of every key file this device wrote for an ACL version, stored before the first file, the device itself where it kept the key of a skipped epoch back without such a record, but not where it only receives such a key, and the devices the folder named when a change went on without a new epoch. Kept until the device leaves the club, and from both databases by a restore ([§8.4](#84-rollback-protection)) |
| `sync_acl_branches` | ACL versions outside the accepted chain ([§8.3](#83-concurrent-acl-edits)): every valid competing or lost version this device saw, and the versions this device had accepted and left for a branch the root key selected, with the time and whether the data applied under them is still due to be checked; kept across restarts and restores ([§8.4](#84-rollback-protection)) |
| `sync_streams` | Per `(device_id, scope)`: last applied `seq`, file hash, status (`ok`, `waiting`, `quarantined`); for the device's own streams the last segment written, whether the stream is settled, and up to which segment it was in this database ([§8.3](#83-concurrent-acl-edits)); whether the device owes a snapshot of the scope, and the HLC of the last one it owed and wrote, from which on its own ones count, kept from both databases by a restore ([§8.4](#84-rollback-protection)) |
| `sync_void_runs` | Per run of consecutive void segments ([§13.2](#132-verification)): stream, first and last `seq`, hash of the segment before the run and of its last one, the distinct reasons with the ACL version and epoch named (at most 32), whether the device signed a segment that does not fit behind it, and whether admin devices warn. For an own stream that ends with a run, it gives the last segment that counts. Also holds void segments the device found only by reading a file below its own base, so that this base stays no proof once the file is gone ([§15.1](#151-snapshots)). Kept from both databases by a restore ([§8.4](#84-rollback-protection)) |
| `sync_base_invalid` | Per invalid segment found below the snapshot a scope started from ([§15.1](#151-snapshots)): scope, hash of that snapshot, device and `seq`, and the ACL version it was found under, so that the snapshot stays no proof once the file is gone. While the version is on the accepted chain, the device also takes no missing changes from above the segment ([§8.4](#84-rollback-protection), "Changes missing below a position"). While that snapshot is due to be checked, a row also keeps it due and other snapshots over the segment not checkable, as long as the stream cannot be read in full ([§8.3](#83-concurrent-acl-edits)). Kept from both databases by a restore ([§8.4](#84-rollback-protection)) |
| `sync_snapshot_verdicts` | Per snapshot file checked against its own segments ([§15.1](#151-snapshots), "Snapshots that lack changes") and the ACL version it was checked under, both by hash: whether it is complete or lacks changes, for the latter device, `seq` and hash of the segments that hold them, and whether another covered segment could not be read or judged. Counts only while that ACL version is on the accepted chain. Kept from both databases by a restore ([§8.4](#84-rollback-protection)). Every start and rebuild uses it. The device also records its own base and the snapshots it writes from a complete state here |
| `sync_scopes` | Per readable scope: path and hash of the snapshot its local state started from, up to which positions the state rests on a snapshot the device neither derived nor proved, which ACL version that snapshot names ([§8.3](#83-concurrent-acl-edits)), and how the device accepted it ([§15.1](#151-snapshots)): all checks passed, proven by a replay, written by itself, or only vouched for by the approving device; whether an app version without the rule for snapshots that lack changes chose it and it is still due to be checked ([§8.3](#83-concurrent-acl-edits)); and whether a sync has gone through all its streams since that snapshot was loaded, a backup was restored or another database file was chosen ([§17.4](#174-revoking-a-device)); the ACL version under which the device last looked for changes its state lacks below its positions, empty until then and after a restore or a switch of the database, and whether a file, key or ACL version was missing for that ([§8.4](#84-rollback-protection), "Changes missing below a position") |
| `sync_scope_marks` | Per scope: whether its state counts as not verified and for which of two reasons, an unverified handover or another base than one the checkpoint vouches for; and whether all its floors were reached once since it started, at the end of a sync with no rebuild pending. That is recorded only while the device may read the scope: otherwise its state does not follow the folder. What is recorded stays without that right. A rebuild keeps both, and a floor that is lowered later takes nothing back. A restore takes the mark from the backup, and the second only if both databases say so ([ADR 0014](adr/0014-knowingly-handing-over-an-unverified-state.md), section 5). While a scope is marked, the device vouches for nothing in it ([§15.1](#151-snapshots), "State that was never verified"). **Not built yet:** no device sets a mark, and nothing decides by the second |
| `sync_pinned_types` | Per snapshot file named by the enrollment checkpoint, by its hash: whether it is an ordinary or an unverified one ([§15.1](#151-snapshots)), recorded when the device first reads bytes with that hash, also if it does not use the file. Not known without a row. Kept from both databases by a restore ([§8.4](#84-rollback-protection)). Not used yet either |
| `sync_start_floors` | Per scope, stream and vouching device the highest floor this device named in the checkpoints of its approvals, with the hash of the segment, so that no later approval names a lower one; the higher one of both databases after a restore ([§8.4](#84-rollback-protection)) |
| `sync_own_snapshots` | Path, scope and hash of the snapshots this device wrote from a settled state, the positions that state rested on and the ACL version of the snapshot it rested on ([§15.1](#151-snapshots)); emptied when it leaves a branch of the ACL and on a restore |
| `sync_field_clock` | Per `(table, pk, column)`: `clock_epoch`, `hlc`, `device_id`, and `purged` (purge marks, [§15.3](#153-erasure-gdpr)): 1 on purged columns, and a row with column `*` for rows purged with `["*"]` |
| `sync_outbox` | Local ops not yet in a segment, and those taken back from a void own segment ([§8.3](#83-concurrent-acl-edits)) with a mark whether a purge took columns of them; for a purge also the ACL version it was confirmed under (for one taken back the version its segment names) and the versions left by then |
| `sync_pending` | Received ops waiting for referenced rows, and changes kept but not applied for an invalid value ([§13.2](#132-verification)) |
| `sync_conflicts` | Flagged duplicates ([§14.2](#142-unique-values)) |
| `sync_history` | Applied ops with author, for the change history and audit view; for a purge this device sent also the ACL versions it had left when that was confirmed ([§8.3](#83-concurrent-acl-edits)) |
| `sync_purge_list` | Every purge applied on this device ([§15.3](#153-erasure-gdpr) rule 2): source (`op` or `snapshot`), table, pk, scope, author device (of the op or the snapshot), HLC and device id of the purge's clock, whether the row was known, the members of the row (ids, known or not) and whether admin devices warn; for a snapshot taken over by a rebuild also whether this device did not receive the purge and whether its clock is newer or older than the last verified state; ids and clocks only |
| `sync_undone_purges` | Per final erasure of a row that did not count on a lost branch of the ACL, or was not sent before the device lost the right to ([§8.3](#83-concurrent-acl-edits)): table, pk, HLC of an own one (empty if not known), scope, whether this device made it, whether one of its segments held it (empty if not known), and when that was noted; not shown while the row is erased; kept from both databases by a restore; never a value |
| `sync_erased_changes` | Per own final erasure and change of the row made before it: table, pk and the HLCs of both, if the erasure took values from the change before that was sent ([§8.3](#83-concurrent-acl-edits)). While the erasure is noted as never sent, the change goes out only without these values; kept from both databases by a restore; never a value |
| `sync_rebuild_marks` | Per scope being rebuilt from a snapshot: this device's `["*"]` purge marks (table, pk, clock) and its last verified state, written before the rebuild resets anything and removed after the snapshot's marks were compared with it ([§15.1](#151-snapshots)); ids and clocks only |
| `sync_rebuild_pending` | Per scope whose rebuild after a revocation is still pending ([§17.4](#174-revoking-a-device)): the revoked device and its cutoff that invalidated it, the reason of the last attempt and whether it carried a security warning; also per scope pending only because the device left a branch of the ACL ([§8.3](#83-concurrent-acl-edits)), with the author of the stream or base concerned; and, apart from the cause, whether the data of the scope is still unchecked under the selected chain, so that nothing is written there; kept across restarts and restores ([§8.4](#84-rollback-protection)) |
| `sync_checkpoint_floors` | The floors of the pinned enrollment checkpoint that `sync_club` refers to, per scope and stream: floor `seq` and hash as every check uses them, the base's frontier for the stream, whether the floor is reached and whether a fork of the stream's device was seen at it, and whether the segment after the pinned snapshot's frontier forks from its header, with the snapshot author ([§13.1](#131-discovery)); a scope with a floor not reached is incomplete; a restore never marks a floor reached that the replaced database had not, and keeps a fork seen at it and a fork after the pinned snapshot ([§8.4](#84-rollback-protection)) |
| `sync_restore_marks` | High-water marks of a database replaced by a restore, or left for a copy of it, that could not be applied ([§8.4](#84-rollback-protection)); with purges also the purge marks as `{t, pk, cols}` |
| `sync_unfinished_clubs` | Clubs this device began to create and that are not confirmed: `club_id` and the folder, if known ([§17.1](#171-creating-a-club)). Noted before the first file is written, removed once the club is confirmed, which stores this folder as the storage location |
| *(planned)* first-seen times of snapshots | Per snapshot file: when this device first listed it, for the age of a compaction base ([§15.2](#152-compaction)) |

Local writes go through the store package. In the same transaction as the
data change, it writes the field clocks and the ops to `sync_outbox`.

## 21. Security considerations

| Threat | Effect | Mitigation |
|---|---|---|
| Storage provider or person with folder access but no keys | Sees metadata: device ids, scopes, number and size of segments, times, names in the ACL | Content is encrypted. Names in the ACL are a known leak and could be encrypted in the `admin` scope in a later version. |
| Person with folder read access | Join requests expose the invitee's name, device id, and public keys; a malicious transport can also withhold newer files | Treat requests and ACL metadata as visible to folder readers. Do not put sensitive information in the request name; remove request files after approval. Enrollment pins an authenticated checkpoint, but folder-only sync cannot prove that later files are not being withheld. |
| Same, with write access | Can delete files, block a stream by pre-creating an invalid file at its next immutable path, or corrupt/withhold data | Signatures and hash chains detect altered files. Missing sequence numbers are detected when a later sequence or checkpoint exists; deletion of a stream's last file cannot be detected from the share alone. A blocked stream requires device replacement and recovery of unsent local operations ([§17.4](#174-revoking-a-device)). Devices keep local copies only of scopes they can read; keep independent backups. |
| Network attacker on WebDAV | Could steal credentials or impersonate the WebDAV server over an unprotected connection | HTTPS with certificate and hostname validation is mandatory; reject downgrade redirects and do not forward credentials across origins ([§18.3](#183-webdavtransport)). |
| Member with a role | Can exfiltrate data in readable scopes and create valid changes in `rw` scopes | This is intended authority. Signatures provide attribution, not truthfulness; revocation cannot erase data already copied. |
| Authorized writer sends a value the tables refuse (by mistake or on purpose) | Could abort every sync of all readers of the scope, so that nothing after it arrives | Values are checked before anything is applied, by fixed rules of the schema version; only the author's stream of that scope is quarantined, with device and scope but no value in the status ([§13.2](#132-verification), "Values"). Residual risk: a device that had gone past such a segment with an older app, because its value lost, keeps its position. If it is an admin device, the difference spreads in two ways: its snapshots are valid, and their frontier includes the segment, so new devices that start from one are past it as well; and if it revokes the author, the cutoff may include the segment. Devices that refuse the segment stay behind in that stream. Other ways for an authorized writer or admin to stop everybody's sync existed before and are not closed by this rule: a segment that touches more rows than one query of the uniqueness check can name ([§14.2](#142-unique-values)), clock epochs in an admin's snapshot beyond what SQLite can store, and a scope whose state exceeds the 64 MiB of a snapshot's plaintext ([§11.2](#112-encryption)), at which writing periodic snapshots fails. |
| Member writes segments without the right to | Accepted, they would change data the club did not allow it to change; refused for good, they would stop the device's stream and with it snapshots of the scope | They are void ([§13.2](#132-verification)): never applied, also if the device gets the right later, because they name a version without it. A segment counts only by its own signature, version, epoch and key; no device can claim that its segments stem from a lost branch. The stream goes on, and admin devices warn with the device's name, so that it can be revoked. Many such segments cost one check each and one entry per run. Someone with folder access but without the device's key can make no segment void, only invalid. |
| Admin signs a snapshot with effects of void segments | Could bring changes without authority back | A frontier at a void segment is invalid; otherwise the replay differs or is not possible, and the snapshot is not used. Two unproven snapshots do not confirm each other ([§15.1](#151-snapshots)). A device takes its own snapshots without a replay only by its local record of path and hash, which no file in the folder can change. A joining device trusts the snapshot its checkpoint pins, which the approving device checked. |
| Revoked device | Keeps what it already had | Cannot be prevented. It gets no key of the epochs its revocation starts, not through key copies either ([§9](#9-scope-keys-and-epochs)), and its later writes are rejected (cutoff). Limit: an admin that can delete files may withhold its revocation from a device. That device still counts the revoked one as a reader ([§8.3](#83-concurrent-acl-edits), "Memory"). A change made there gives it the keys of the epochs that change starts. If the recovery kit is used there, which the revoked admin can provoke with a fork, it also gets the key of the epoch its revocation started and reads at once what was written since. The same happens on any device if the person chooses the revoked admin's branch there. So use the kit on a device that made or knows the revocation, check the list of devices there first, and choose a branch that does not list the revoked device as active ([§17.5](#175-recovery)). |
| Authorized writer with manipulated clock | Can submit far-future HLCs that win field conflicts | No prevention is possible without trusted time. Warn, revoke the writer, and increment affected scope `clock_epochs` to permit recovery ([§12](#12-hybrid-logical-clock)); this does not undo leaked data. |
| Replay of old segments | – | `seq` and the hash chain make replays useless. |
| ACL fork or rollback | Devices could otherwise authorize different writers or rights | Fail closed on competing ACL children; only a root-signed extension resolves a fork. Pin the highest version and hash, and remember a fork once seen ([§8](#8-access-control-list-acl)). Accepted: any admin device, also one being revoked, can stop the club this way until the recovery kit is used. A revocation with the kit is followed by a second root-signed version, after which the revoked device cannot stop devices that can see or already know that version; withdraw the person's access to the folder too, as they could delete it ([§17.4](#174-revoking-a-device)). Also accepted: a device that never saw a version deleted from the folder cannot detect the fork. |
| Two branches of the ACL start the same epoch with different keys | Devices lack the key of the chosen branch, wait, and could only join again | A device with the key writes copies under names that contain the key check; every key is checked against the signed ACL before use ([§9](#9-scope-keys-and-epochs)). Only `root` and devices a root-signed version vouches for get one, so that a revoked or limited admin cannot obtain keys with versions of its own alone. Residual risks: the root key also vouches for a revoked admin if the kit is used on a device that does not know the revocation ([§17.5](#175-recovery)). If no device with the key is left and the root's files hold the other one, the data of that epoch cannot be read, devices keep reporting it, and nobody can admit a reader of the scope or recover on a new device. Someone with write access to the folder can block a copy by creating its file first, as with any key file. The files of an attempt that never became an ACL version, arriving late, can still collide without any device seeing a competing version. |
| Intercepted invite code or replaced join request | Attacker could request access as another device | HMAC alone does not authenticate the person. Require the safety-code comparison over an independently authenticated channel before approval ([§17.2](#172-inviting-a-device)). The code depends on the pinned request, the new device's committed nonce and the admin's challenge, which is drawn only after pinning, so trying key pairs does not help; one challenge per invite leaves an attacker one try at 10⁻⁶ per invite ([ADR 0006](adr/0006-safety-code-commitment.md)). Requests of old app versions (v1 code from the public keys only) are refused, and a new device refuses invite codes of old admin apps (versioned invite code), so an old admin app cannot be used for a downgrade. Residual risk: an admin device that is not updated keeps approving v1 requests of old apps under the weak code; and while any admin device of the club is not updated, even an updated new device is exposed to someone who can change the invite code in transit and write to the folder (a real v1 code given a v2 version byte, with a forged marker). The invite code is passed only in person or read out on the phone; the app offers no e-mail or messenger path for it. Clubs should update all admin devices first; this is a recommendation only, no app behaviour depends on whether all admin devices are updated. A signal for that state and an e-mail path built on it are rejected: no device can establish the state from authenticated data for the lifetime of an invite ([ADR 0006](adr/0006-safety-code-commitment.md), addendum #402). Counts as closed for a club once #394 is merged, every admin device of the club runs it and no invitation of an old app is still open. |
| New device shown an old or foreign folder state | A folder writer could show a joining device a fabricated `club.json` or withhold ACL versions, snapshots or segments the admin already had | The admin's encrypted, signed enrollment checkpoint, confirmed by the eight-digit code, pins club, ACL version, the newest snapshot and per-stream floors ([§8.4](#84-rollback-protection), [ADR 0005](adr/0005-enrollment-checkpoint.md)). Holds only if the approved keys are the real device's; counts as closed once #394 is merged. Files newer than the admin's state can still be withheld. |
| Confirmation code overheard | A listener with folder write access could search for a forged checkpoint (own genesis, encrypted to the new device's public key) with the overheard code | The new device fixes the one checkpoint file before the code is read out and never accepts another file for that join; the admin device releases the code only after the receipt of the fixed file matches its own file. A listener learns the code only when the file can no longer be swapped. A second or swapped file fails the join ([ADR 0005](adr/0005-enrollment-checkpoint.md), section 4). |
| Compromised admin device | Can authorize devices, sign snapshots, and write all data permitted by its scopes | Revoke it from a different admin or with the recovery kit, rotate readable scope keys, rebuild state under the new ACL, and review signed snapshots and data. Previously disclosed data cannot be recovered. |
| Admin-signed snapshot | May contain incorrect state even though its signature is valid | New devices trust the authorized signer unless they can replay retained segments; a signature is not proof of correct derivation ([§15.1](#151-snapshots)). |
| Admin-signed snapshot after compaction | Field clocks, authors and purges of the compacted history rest on the signing admin's assertion | Only an admin with `rw` on the scope may sign a snapshot, and its purge marks are bound to the same allowlist as purge ops ([§15.3](#153-erasure-gdpr)), so it gains no write or erase power it does not already have. A device adopting a snapshot without full replay lists all its purge marks in the sync status, and admin devices that held data of the scope warn about every mark they did not hold before the rebuild, whatever its clock, and about every mark if they cannot tell ([§15.1](#151-snapshots)). Honest admins compact only on a snapshot they verified by replay ([§15.2](#152-compaction)). Accepted residual risk. |
| Authorized writer or compromised device writes purge ops | Irreversible loss of member data on every updated device, also across a backup restore (purges are carried over) | Receiver-side rules: only `["*"]` purges on tables of the fixed allowlist of the schema version (never finance or SEPA records, `finance_transaction_bank`, `donors`), author needs `rw` on `admin` (otherwise the segment is void), invalid purge ops quarantine the stream ([§13.2](#132-verification)). Honest apps require the app role ADMIN and a confirmed precondition. Every purge is attributed by the signed segment, listed in the sync status, and admin devices warn about every purge, on any allowlisted table, of a row whose member had not left. The user guide tells clubs to grant admin rights to few, trusted devices. The values remain only in backup files outside the app. |
| Erased values in the folder and on old devices | Segments still hold erased values until compaction; devices with an old app or offline for good keep them | Compaction after the retention period ([§15.2](#152-compaction)); an admin device whose old snapshot keeps erased values in the folder is named in the sync status with a recommendation to sync or revoke it; purge ops are absorbing on every updated device ([§15.3](#153-erasure-gdpr)). Copies outside the protocol are named in the user documentation. |
| Lost recovery kit + all admin devices lost | Club data can no longer be administered | The kit is printed. The UI reminds users to keep it safe. |
| Stolen device | Local SQLite holds decrypted data | Revoke the device. The setup recommends OS disk encryption. Keys are stored in the OS keychain or encrypted with a passphrase. |

## 22. Required changes to the current data layer

These follow from this specification and should be done before or with the
sync core:

1. **New scope `inventory`** for `inventory_items` and `inventory_loans`
   (today `members.core`) in `server/internal/db/scopes.go` and
   `docs/data-model.md`.
2. **`users` becomes local.** Identity for sync is the device ([§5](#5-identities-and-keys)).
   - Password hashes MUST NOT be synced.
   - `users` stays as the local login table of the desktop app.
3. **`audit_log` becomes local.** The signed segments already are the audit
   trail. The history view reads `sync_history` and local entries.
   - Today every write of every device would need `rw` on `admin` to sync
     its audit entries, which would contradict the roles.
4. **Replace `UNIQUE` indexes** on synced tables by non-unique indexes plus
   the checks of [§14.2](#142-unique-values):
   - `members_number_live`
   - `member_contacts_email_live`
   - `roles_name_live`, `groups_name_live`, `sections_name_live`
   The local pre-save check in the store package stays.
5. **Field clocks and outbox:** the store package writes them in the same
   transaction as each change ([§20](#20-local-state)).

## 23. Decisions and remaining limitations

### 23.1 Security-review decisions

1. **Clock manipulation:** no trusted time source means no sound way to reject
   future timestamps while preserving deterministic acceptance. V1 accepts
   them, warns, and provides generation-based recovery after revocation; this
   remains a risk from an authorized malicious writer.
2. **Snapshot trust:** signatures authenticate the admin who asserted a
   snapshot, not its correctness. A new device may use it only when it accepts
   that admin as trusted or can verify the snapshot by replaying the complete
   segment prefixes; without either basis it remains incomplete.
3. **Revocation:** the latest unambiguous ACL binds each cutoff to a terminal
   sequence and hash. Clients retroactively invalidate later sequence numbers
   and rebuild affected scopes instead of retaining already-applied effects.
4. **ACL forks:** there is no first-seen or hash-order winner. Clients stop
   until a root-signed extension explicitly selects a branch, also for forks
   that earlier app versions decided by hash. If the root key extended several
   branches, its highest version decides ([§8.3](#83-concurrent-acl-edits)).
5. **New-device freshness:** an encrypted, signed checkpoint, confirmed by a
   code read out over the authenticated channel after the new device fixed
   the file, anchors a join to the approving admin's state at approval (ACL
   version, newest snapshot, per-stream floors); a folder transport cannot
   prove that later changes are not being withheld
   ([ADR 0005](adr/0005-enrollment-checkpoint.md)).

These rules still require implementation, interoperability tests and
cryptographic review before using this draft with real member or banking data.

### 23.2 Other decisions

6. **Names in the ACL stay readable in v1.** They are the names of club
   officials, not member data, and people with folder access belong to the
   club. Moving them into the encrypted `admin` scope is possible in a later
   protocol version.
7. **No provider sharing APIs in v1.** Giving a new member access to the
   shared folder stays outside the app. The invite screen shows an
   illustrated step-by-step guide for Nextcloud and OneDrive (others link to
   the provider's help).
8. **Latency:** the flush rules of [§11.3](#113-writing) and 30 s polling
   ([§18.2](#182-localfoldertransport)) stay. In addition, the UI MUST offer a
   "Sync now" button that flushes the outbox and lists immediately.
   Real-time sync is not a goal.
9. **No server mode and no browser access**
   ([ADR 0003](adr/0003-no-server-mode-or-browser-access.md)). Devices sync
   only through storage the club already has
   ([§18.2](#182-localfoldertransport), [§18.3](#183-webdavtransport)).
   §18.4 and §19 are removed. Per-group visibility is therefore not available
   ([§1](#1-goals-and-non-goals)).
10. **No e-mail path for the invite code and no update signal.** The invite
    code is passed only in person or read out on the phone, permanently. The
    protocol has no signed statement of a device's app version and no state
    "all admin devices updated"; such a statement would show only a past
    state as one device sees it, and an e-mailed code stays open for up to
    7 days ([ADR 0006](adr/0006-safety-code-commitment.md), addendum #402).
