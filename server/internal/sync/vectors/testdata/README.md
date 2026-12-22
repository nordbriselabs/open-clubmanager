# Format test vectors of the sync folder

These files freeze the file formats of the sync folder
(`docs/sync-protocol.md` §6, issue #382). The tests read every file with the
production readers and write it again with the production writers from fixed
inputs; any change to a format fails them.

All data is synthetic. All keys are test-only keys derived from public labels;
they must never protect real data.

## Contents

- `folder/` is a sync folder of protocol version 1 with one file of every kind
  the app writes: `club.json` and its signature, ACL versions 1 to 3 with
  signatures, wrapped scope keys, three change segments, one snapshot, an
  invite marker, a join request (`ocm.join.v2` with commitment, ADR 0006)
  and a rejection notice, each with its signature, and the unsigned
  challenge and reveal of the safety code exchange (ADR 0006, sections 3
  and 4). It is not a complete club: only a representative set of key files
  is included. Key copies (§9) have the content of a key file under another
  name and no vector of their own; `../../layout/` tests the name.
- `invite/code.txt` is the invite code (version 2, 26 characters),
  `invite/safety-code.txt` the safety code of the join request, its
  challenge and its reveal, and `invite/marker-used.json` the marker of the
  same invite once it was used (it would replace the open marker in the
  folder).
- `join-v1/` holds the invite code (24 characters) and the join request
  (`ocm.join`) with its signature as app versions before ADR 0006 wrote
  them for the same invite and device. Readers refuse both as outdated
  (`ErrOutdatedInviteCode`, `ErrOutdatedRequest`); the tests check that.
- `checkpoint/` holds the enrollment checkpoint formats (ADR 0005, sections
  2 to 4; issue #408): `body.json` (`ocm.checkpoint` v1), `plaintext.bin`
  (`OCK1 || body_len || body || sig`, signed by `device-a`), the checkpoint
  file `checkpoints/<device-c>/<checkpoint_id>.ckp` (the plaintext encrypted
  with age to `device-c`), the completion note `….done` (`OCD1`,
  `ocm.checkpoint-done` v1, signed by `device-c`, naming that file),
  `code.txt` (confirmation code of the plaintext) and `receipt.txt` (receipt
  of the `.ckp` file). The `checkpoints/` folder below it has the layout of
  the sync folder.

Blobs (ADR 0002) are not written by the app yet; their vectors come with
their implementation.

## How the vectors were made

The scenario is in `../scenario_test.go`, `../../club/vectors_test.go` and
`../../checkpoint/vectors_test.go`; all inputs there are literals or files of
`folder/`. Every key and nonce comes from
`SHA-256("open-clubmanager test vector v1: " + label)` (`../vectors.go`):

| Value | Label |
|---|---|
| Ed25519 key of `root`, `device-a`, `device-b`, `device-c` | `<name> sign` (the 32 bytes are the Ed25519 seed) |
| age X25519 identity of the same names | `<name> age` (the 32 bytes are the scalar, Bech32-encoded as `AGE-SECRET-KEY-1…`) |
| Scope key `K(S, e)` | `scope key <S> <e>`, e.g. `scope key members.core 1` |
| Segment and snapshot nonces | `nonce <label>`, first 24 bytes; labels in `../scenario_test.go` |
| Invite id and secret | `invite id` (first 5 bytes), `invite secret` (first 10 bytes) |
| Nonce `n_N` of the joining device (commitment, reveal) | `join nonce` (32 bytes) |
| Nonce `n_A` of the admin device (challenge) | `challenge nonce` (32 bytes) |
| Checkpoint `nonce` and `<checkpoint_id>` | `checkpoint nonce` (32 bytes), `checkpoint id` (first 16 bytes, lowercase hex) |
| Checkpoint `acl.hash` (a stand-in: `folder/` has no version 4) | `acl version 4` (the 32 bytes are the hash) |

Real writers draw nonces, invite ids and secrets from the OS CSPRNG; only the
vectors use fixed ones.

The story: the root key signs `club.json` and ACL version 1 with the admin
device `device-a` (board). In version 2 the admin adds `device-b`
(treasurer); in version 3 it revokes `device-b` with a cutoff and raises the
epochs of the scopes `device-b` could read. `device-a` writes two segments in
`members.core`, `device-b` one in `finance`, and `device-a` a snapshot of
`members.core` in epoch 2. `device-c` sends a join request with the invite
code, committing to `n_N`; `device-a` pins it and writes its challenge with
`n_A`, `device-c` reveals `n_N`, and `device-a` rejects the request.

The checkpoint is the one `device-a` would write had it approved `device-c`
in an ACL version 4: its `request_hash` is the SHA-256 of
`folder/requests/<device-c>.json`, it pins the snapshot of `members.core`
in `folder/` with its file hash and names floors with the file hashes of
`device-a`'s segment 2 in `members.core` and `device-b`'s segment 1 in
`finance` (`kind: "streams"`), plus `device-a` at sequence 0 in `finance`.

## How to check them again

    cd server
    go test ./internal/sync/vectors/ ./internal/sync/club/ ./internal/sync/checkpoint/ -run 'Vector|FolderLayout'

Everything can also be recomputed by hand with the primitives of §3: derive
the keys from the labels above, check the Ed25519 signatures (`.sig` files
are base64url of the signature over the exact file bytes; segments and
snapshots end with the 64-byte signature), and decrypt the segment and
snapshot ciphertexts with XChaCha20-Poly1305 under `K(S, e)`, the header
nonce and the header bytes as associated data, then gunzip.

For the safety code (ADR 0006): the request's `commit` is
`SHA-256("ocm.join-commit.v2\0" || n_N)`, its `proof` is
`HMAC-SHA-256(invite_secret, "ocm.join.v2\0" || 0x02 || invite_id ||
sign_pub || commit || age_recipient)`, and the code is
`u32be(SHA-256("ocm.join-sas.v2\0" || request_hash || n_A || n_N)[0:4]) mod
1,000,000` with `request_hash` the raw SHA-256 of the request file.

For the checkpoint (ADR 0005): decrypt the `.ckp` file with age and the
identity of `device-c` to get `plaintext.bin`; check magic `OCK1`, the
big-endian `body_len`, the exact length `8 + body_len + 64` and the Ed25519
signature of `device-a` over the bytes before the last 64. The code is
`u32be(SHA-256("ocm.checkpoint-code.v1\0" || plaintext)[0:4]) mod
100,000,000`, shown as `dddd-dddd`; the receipt is
`u16be(SHA-256("ocm.checkpoint-receipt.v1\0" || file)[0:2]) mod 10,000` over
the exact `.ckp` bytes. The note's `file_hash` is `sha256:<b64>` of the
`.ckp` file.

Wrapped key files (`keys/…/*.age`) and the checkpoint file (`.ckp`) cannot
be written again bit for bit: age
encrypts with a fresh ephemeral key that the API does not let callers fix.
The tests check that the stored files unwrap with the fixed identities to the
fixed keys, and that the writer's output has the same form and unwraps too;
the stored checkpoint file must decrypt with the identity of `device-c` to
`plaintext.bin` (the writer's round trip is tested in `../../checkpoint/`).
The gzip stream inside segments and snapshots comes from Go's
`compress/gzip`; a Go release that changed its output would show up here.

## Fuzz tests

The fuzz targets of the folder readers (issue #383: `Fuzz*` in the packages
`wire`, `layout`, `segment`, `acl`, `keys`, `hlc`, `replica`, `club` and
`checkpoint`) use these files as their seed corpus. `go test ./...` runs
every target once on its seeds; it does not fuzz. To fuzz one target for a
while:

    cd server
    go test ./internal/sync/segment/ -run NONE -fuzz FuzzParse -fuzztime 5m

The fuzzer stores inputs that fail in `testdata/fuzz/<target>/` of the
package. Such an input belongs in the PR that fixes the failure, so that
`go test` keeps checking it.

## When a format changes

A failing vector test means the change alters a format that other devices
read. Do not regenerate the vector to make the test pass. Only a PR that
changes a format on purpose, versioned in the protocol (CLAUDE.md,
`docs/sync-protocol.md`), touches vectors, and it says so in its text:

- If readers must still accept the old format, keep the old vectors and add
  new ones next to them, e.g. `join-v2/` for a new join request format, with
  tests in the same style.
- If the old format is replaced, delete its vector files in the same PR,
  create the new ones and adjust the inputs in the scenario; a reader that
  must now reject the old format gets a test for that.

New vector files are created by running the tests with the flag
`-write-vectors`, e.g. `go test ./internal/sync/vectors/ -args -write-vectors`
(the club package's vectors with `./internal/sync/club/`, the checkpoint
vectors with `./internal/sync/checkpoint/`). It only creates
missing files and never overwrites existing ones, so a vector only changes
after someone deleted it on purpose.
