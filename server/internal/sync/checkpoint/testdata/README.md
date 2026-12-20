# Test vectors of the enrollment checkpoint

These files freeze the formats of the enrollment checkpoint
([ADR 0005](../../../../../docs/adr/0005-enrollment-checkpoint.md), sections 2
to 4; `docs/sync-protocol.md` §6, issue #408). The tests read every file with
the production readers and write it again with the production writers from
fixed inputs; any change to a format fails them.

All data is synthetic. All keys are test-only keys derived from public labels;
they must never protect real data.

## Contents

- `checkpoint-body.json`: the checkpoint body (`ocm.checkpoint` v1) that the
  admin device `device-a` writes for the joining device `device-c`.
- `checkpoint-plaintext.bin`: the framed plaintext `OCK1 || body_len || body
  || sig`, signed by `device-a`.
- `checkpoints/<device-c>/<checkpoint_id>.ckp`: the checkpoint file, the
  plaintext encrypted with age to the X25519 recipient of `device-c`.
- `checkpoints/<device-c>/<checkpoint_id>.done`: the completion note
  (`OCD1`, `ocm.checkpoint-done` v1) of `device-c` naming that file.
- `code.txt`: the confirmation code of the plaintext, `receipt.txt`: the
  receipt of the checkpoint file.

The `checkpoints/` folder has the layout of the sync folder, so the two
files can be copied into a folder vector as they are.

## How the vectors were made

The inputs are literals in `../vectors_test.go`. Every key and value comes
from `SHA-256("open-clubmanager test vector v1: " + label)`, the same
derivation as the sync folder vectors of issue #382:

| Value | Label |
|---|---|
| Ed25519 key of `root`, `device-a`, `device-b`, `device-c` | `<name> sign` (the 32 bytes are the Ed25519 seed) |
| age X25519 identity of the same names | `<name> age` (the 32 bytes are the scalar, Bech32-encoded as `AGE-SECRET-KEY-1…`) |
| `nonce` | `checkpoint nonce` |
| `<checkpoint_id>` | `checkpoint id` (first 16 bytes, lowercase hex) |
| `request_hash` | `join request device-c` |
| `acl.hash` | `acl version 4` |
| snapshot hash of `members.core` | `snapshot members.core 2` |
| floor hashes | `segment <device> <scope> <seq>` |

The hashes are stand-ins with the right form; they do not name files of a
folder vector. Real writers draw the nonce and the checkpoint id from the OS
CSPRNG; only the vectors use fixed ones.

## How to check them again

    cd server
    go test ./internal/sync/checkpoint/ -run Vector

By hand, with the primitives of §3 and ADR 0005:

- Decrypt the `.ckp` file with age and the identity of `device-c`; the
  result is `checkpoint-plaintext.bin`.
- Check the plaintext: magic `OCK1`, `body_len` big-endian, exactly
  `8 + body_len + 64` bytes, the body is `checkpoint-body.json`, and the last
  64 bytes are the Ed25519 signature of `device-a` over the bytes before.
- Code: `u32be(SHA-256("ocm.checkpoint-code.v1\0" || plaintext)[0:4]) mod
  100,000,000`, shown as `dddd-dddd`.
- Receipt: `u16be(SHA-256("ocm.checkpoint-receipt.v1\0" || file)[0:2]) mod
  10,000` over the exact bytes of the `.ckp` file.
- Note: magic `OCD1`, signed by `device-c`; its `file_hash` is
  `sha256:<b64>` of the `.ckp` file.

The `.ckp` file cannot be written again bit for bit: age encrypts with a
fresh ephemeral key that the API does not let callers fix. The test checks
that the stored file decrypts with the fixed identity to the fixed plaintext;
the round trip of the writer is tested in `../file_test.go`.

## When a format changes

A failing vector test means the change alters a format that other devices
read. Do not regenerate the vector to make the test pass. Only a PR that
changes a format on purpose, versioned in the protocol (CLAUDE.md,
`docs/sync-protocol.md`), touches vectors, and it says so in its text.

Missing vector files are created by running the tests with the flag
`-write-vectors`: `go test ./internal/sync/checkpoint/ -run Vector -args
-write-vectors`. It only creates missing files and never overwrites existing
ones.
