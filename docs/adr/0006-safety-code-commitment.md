# ADR 0006: Safety code with commitment and admin challenge

- **Status:** Accepted
- **Date:** 2026-12-19
- **Issue:** #393 (milestone "Zusammenarbeit abschließen und Prüfung
  vorbereiten", #334); implementation: #394
- **Refines:** §6, §17.2, §20 and §21 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0001](0001-collaboration-and-sync-architecture.md),
  [ADR 0005](0005-enrollment-checkpoint.md)

## Context

When a device joins a club (§17.2), the admin and the new member compare a
six-digit **safety code** over an independently authenticated channel (in
person, or by calling a number the admin already knows). A matching code is
the only thing that binds the approval to the new device's public keys: the
HMAC proof of step 3 shows only that the request was made with the invite
code, and §17.2 itself names an intercepted invite code as a threat.

Today the safety code depends on nothing but the public keys of the request
(§17.2 step 4, `identity.SafetyCode`). Six digits are about 20 bits. An
attacker who knows the invite code and can write to the shared folder:

1. reads the honest request `requests/<device_id>.json` and its safety code
   (the keys are public),
2. generates key pairs until one gives the same six digits (about 10⁶ tries
   on average, seconds on a laptop),
3. deletes the honest request and writes a request with the new keys and a
   valid proof.

The admin sees one request with the expected name, the new member reads out
the code shown on the real device, it matches, and the admin approves the
attacker's device. The comparison fails exactly against the attack it is
meant to stop. [ADR 0005](0005-enrollment-checkpoint.md) depends on it as
well: the checkpoint is encrypted to the approved keys, so an attacker whose
keys were approved reads the checkpoint and its confirmation code
(ADR 0005, Consequences).

The root cause is that one side can see the code's inputs and still choose
its keys. A short code is safe only if neither party can steer or predict
the code once it has seen what the other party committed to.

While reading the code for this ADR we also found that the implementation
does not match the specified v1 formula: `identity.SafetyCode` hashes
`sign_pub || age_recipient` without the domain string `"ocm.join-sas.v1\0"`
and reads 8 instead of 4 digest bytes. Version 1 is replaced by this ADR, so
the difference does not need its own fix; #394 implements the formula below
exactly and tests it against fixed vectors.

MUST, MUST NOT and MAY are used as in the sync protocol; § numbers refer to
it.

## Decision

### 1. Overview

The code becomes a **short authenticated string with commitment** (the
SAS-MCA pattern of Vaudenay, also used by Bluetooth numeric comparison and
ZRTP). Three random values enter it, in a fixed order:

1. The **new device** draws a secret nonce `n_N` (32 bytes) and puts only
   its hash, the **commitment** `commit`, into the signed join request.
2. The **admin device** pins that request and only then draws its own nonce
   `n_A` (32 bytes) and writes it into the folder as the **challenge**.
3. The new device fixes the first matching challenge it sees and only then
   writes `n_N` into the folder as the **reveal**.

Both devices compute the code from the pinned request bytes, `n_A` and `n_N`.
The human comparison over the authenticated channel stays as it is: the new
member reads out the code shown on the new device and the admin types it
(§17.2 step 4, UX F5). The code stays six digits.

### 2. Files

All three files are JSON, created once and never modified (§6), and decoded
strictly (§3). `request_hash` is always `sha256:<b64>` of the exact bytes of
the join request file.

**Join request** `requests/<device_id>.json` with `.sig` (§17.2 step 3),
new type:

```json
{ "type": "ocm.join.v2", "club_id": "...", "invite_id": "<b64>", "device_id": "...",
  "sign_pub": "<b64>", "age_recipient": "age1...", "person": "Erika Mustermann",
  "device_name": "Laptop", "commit": "<b64, 32 bytes>", "proof": "<b64>" }
```

- `commit = SHA-256("ocm.join-commit.v2\0" || n_N)`.
- `proof = HMAC-SHA-256(invite_secret_raw, "ocm.join.v2\0" || invite_id_raw
  || sign_pub_raw_32 || commit_raw_32 || age_recipient_canonical_ascii)`.
  The proof covers the commitment, and the new domain string keeps v1 and
  v2 proofs apart. All other rules of step 3 apply unchanged (signature over
  the exact bytes, `device_id` derived from `sign_pub`, all fields validated
  before the proof, constant-time compare).

**Challenge** `requests/<device_id>.challenge.json`, written by the admin
device, unsigned:

```json
{ "type": "ocm.join.challenge", "club_id": "...", "device_id": "...",
  "request_hash": "sha256:<b64>", "nonce": "<b64 of n_A, 32 bytes>" }
```

**Reveal** `requests/<device_id>.reveal.json`, written by the new device,
unsigned:

```json
{ "type": "ocm.join.reveal", "club_id": "...", "device_id": "...",
  "request_hash": "sha256:<b64>", "nonce": "<b64 of n_N, 32 bytes>" }
```

Challenge and reveal are unsigned on purpose. The new device cannot verify
an admin signature at this point (it trusts `club.json` only on first use,
ADR 0005 section 1), and the reveal is authenticated by the commitment in
the signed request. Section 5 shows that the code stays safe when an
attacker writes either file.

`<device_id>` contains no dot, so the request pattern of §6
(`requests/<device_id>.json`) does not match the new names and older apps
ignore them.

### 3. Code

```
sas  = SHA-256("ocm.join-sas.v2\0" || request_hash_raw_32 || n_A || n_N)
code = u32be(sas[0:4]) mod 1,000,000, as six digits with leading zeros
```

`request_hash_raw_32` binds the code to everything in the pinned request:
both public keys, the commitment, the invite, the name and the device name.
The modulo bias is below 2.4 × 10⁻⁴ relative and does not matter here. The
admin device compares the typed code in constant time.

### 4. Order of steps

**New device (§17.2 step 3 and 6):**

1. At join it draws `n_N` from the OS CSPRNG, stores it locally together
   with the hash of the request bytes it writes, and writes the v2 request.
   `n_N` MUST NOT leave the device before step 2 below.
2. On refresh it reads `requests/<own device_id>.challenge.json`. If the file
   is complete and `type`, `club_id`, `device_id` and `request_hash` match its
   own request, it **fixes** the challenge: it stores `n_A` locally in one
   transaction, then creates the reveal file. From then on it never accepts
   another challenge for this request (a later file with other bytes is
   ignored and shown as a security warning).
3. Only after the challenge is fixed does it show the safety code. Before
   that it shows "Warte auf das Admin-Gerät" (translated with the UI).

A challenge that is complete but does not match its own request is never a
file an honest admin writes: security warning, the join fails as after a
rejection (§17.2), and the person starts again with a new invitation.

**Admin device (§17.2 step 4):**

1. On refresh, for every v2 request that passes the checks of step 4 (proof,
   known, unexpired and unused invite), it **pins** the exact request bytes
   and their hash locally. Pinning happens on refresh, without a user action,
   so that challenge and reveal usually have travelled through the folder
   before the phone call starts.
2. **One challenge per invite.** It draws `n_A` once for the pinned request
   and stores it locally *before* it creates the challenge file. A retry after
   a crash writes the same bytes. Once a challenge was issued for an invite,
   every other request that uses this invite makes the invite **contested**
   (`ErrContested`), even if the first request has since disappeared from the
   folder; no request of a contested invite can be approved, and the admin is
   told to create a new invite because the code has leaked. A new request of
   the same device id with other bytes (for example after the person
   cancelled and joined again) also counts as another request.
3. If a challenge file with other bytes already exists at the path, the admin
   does not overwrite it. The request cannot be approved; security warning
   ("eine fremde Datei liegt im Ordner"), new invitation needed.
4. It reads the reveal and accepts it only if `type`, `club_id`, `device_id`
   and `request_hash` match the pinned request and
   `SHA-256("ocm.join-commit.v2\0" || nonce)` equals the pinned `commit`.
   It accepts the first such reveal and fixes it. A complete reveal that does
   not match the commitment is a security warning; the request cannot be
   approved.
5. Only then does the approval dialog accept the code. Before that it shows
   "Warte auf das neue Gerät". The rest of step 4 is unchanged: the admin
   types the code that the new member reads out over the authenticated
   channel, and three wrong codes reject the request (`MaxApproveAttempts`).
   The code of a pinned request never changes, so further attempts do not
   give anyone a new chance.

Approval (§17.2 step 5) builds the ACL entry from the pinned request bytes,
as today. ADR 0005's `request_hash` is the hash of the same bytes.

**Removal** (added to the deletions of §6): the admin device deletes the
challenge and the reveal together with the request on approval and
rejection; the new device deletes its request, challenge and reveal when it
cancels, and before a new join of the same device. A file that is gone does
not change any fixed value: both devices work from their local copies.

### 5. Why the attacker cannot match the codes

Attacker M knows the invite code and can read, write and delete every file
in the folder before and during the join. The new device N and the admin A
follow section 4.

- **M replaces N's request.** A pins M's request `R_M` with M's commitment.
  M chose `n_M` before A drew `n_A`, because A draws `n_A` only after
  pinning and `R_M` fixes `n_M` through `commit`. The admin's code is
  therefore a fresh random value when `R_M` is written. On N's side, M may
  write any challenge `n_A'`, but N reveals `n_N` only after it fixed that
  challenge, so when M picks `n_A'`, N's code depends on 32 bytes M does
  not know. The two codes are independent random six-digit values:
  M succeeds with probability 10⁻⁶ per join.
- **M retries.** A issues one challenge per invite (section 4, admin step
  2), and N fixes one challenge per request (new device step 2). A new
  attempt needs a new invite, which only the admin creates, and a person
  who starts again. A failed comparison is visible to both people.
- **M leaves the request alone and swaps the challenge or the reveal.** The
  admin's code uses `n_A`, N's code uses the forged value, or the reveal
  fails the commitment. The codes do not match or approval is blocked: the
  join fails, nothing is approved.
- **M only reads.** Seeing `n_A`, `commit` or `n_N` does not help: by the
  time a value is in the folder, every input it could be combined with is
  already fixed.

**Why the folder is enough for the nonces.** The issue asked whether `n_A`
must travel over the independent channel. It need not: the security above
comes from the order of commitments and from the human comparison of the
result, not from secrecy or authenticity of the nonces. Sending `n_A` over
the channel instead (the admin reads out a number, the member types it)
would be safe as well, but adds a code to read out and type in each
direction on top of ADR 0005's confirmation code. The folder costs only
waiting time, and that usually passes before the call.

**What stays out of scope.** M can always make a join fail (delete or
replace files), as §21 already accepts for folder writers. The comparison
itself must happen over an authenticated channel as §17.2 says; if the
person on the phone is the attacker, no code helps.

### 6. Versioning and old app versions

- **No new protocol version.** The changes are a new request type
  (`ocm.join.v2`), two new files that older apps ignore, and new domain
  strings for commitment, proof and code. No op, segment, snapshot or ACL
  format changes; no new sync schema version.
- **Old requests are refused.** An updated admin device does not approve a
  request of type `ocm.join` (v1). There is no safe path for it: an old app
  neither commits to a nonce nor reads a challenge, and any variant without
  that is the attack of the Context. The request list shows it with "Diese
  Anfrage stammt von einer älteren App-Version. Bitte auf dem neuen Gerät die
  App aktualisieren und den Beitritt neu starten." (translated with the UI)
  and offers only rejection.
- **Old admin app, new device.** An old admin app rejects the v2 request as
  malformed (strict decoding, unknown type and field). The new device never
  falls back to a v1 request; while it waits it says that the admin's app
  may need an update. A downgrade would reopen the attack.
- **Pending v1 joins at update time.** A device that updates while its v1
  request waits keeps no `n_N` and cannot convert the request, because the
  invite secret is not stored. It shows the same message, and the person
  cancels and joins again with the invite code (still valid if unexpired and
  unused, since a v1 request never received a challenge). #394 adds this to
  the update notes (`docs/user/migration/versionshinweise.md`).
- **Devices that already joined are not affected.** The safety code is used
  only while a device joins. The ACL entries of approved devices, their keys,
  their scope keys and their sync state stay as they are; nothing is checked
  again and no device has to join again. Devices approved before the update
  were approved under the weaker v1 code; an admin who doubts a device can
  check the device list and revoke it (§17.4).

### 7. Local state

- **New device** (`sync_club`, §20, while joining): `n_N`, the hash of its
  own request bytes, the fixed `n_A`, and whether the reveal was written.
  `n_N` is secret until the reveal and is deleted with the other joining
  state when the join ends.
- **Admin device:** per pinned request the device id, invite id, request
  bytes and hash, `n_A`, the fixed `n_N` and the wrong-code count; per
  invite whether a challenge was issued. Kept until the request is approved
  or rejected and the invite has expired, then deleted.

## Changes to other documents

`docs/sync-protocol.md` is changed in the same pull request as this ADR:
§6 (new paths and deletions), §17.2 steps 3 to 5 and "Cancelling" (request
v2, challenge, reveal, code formula, order, removal), §20 (local state of section 7) and §21 (threat
"intercepted invite code or replaced join request"). The details stay in this
ADR; the specification states the rules and points here.

[ADR 0005](0005-enrollment-checkpoint.md) names this weakness as a
prerequisite in its Consequences. Its text is updated separately (#399);
its mechanism does not change: `request_hash` there is the hash of the
pinned v2 request bytes.

## Consequences

**Positive**
- Trying key pairs no longer helps; an attacker with the invite code and
  folder write access matches the code with probability 10⁻⁶ per join and
  per invite, and a failed attempt is visible to both people.
- The same six digits, read out in the same direction as today; no extra
  code to type.
- ADR 0005's checkpoint is encrypted to keys that the comparison actually
  authenticates, which closes the limit named there once #394 is merged.

**Negative / risks**
- Two more trips through the folder before the code appears. With a slow
  cloud folder the people may have to wait in the call; usually the trips
  are over before it starts, because both devices act on refresh.
- An updated admin cannot approve requests from old apps; the new member
  has to update first.
- Cancelling and joining again, or a second request with the same invite,
  needs a new invite once a challenge was issued for it.
- New code paths that read untrusted files and handle secret nonces: tests
  and the `security-reviewer`.

## Implementation (#394)

Go: request v2 with commitment and proof, challenge and reveal with their
checks and the fixed order of section 4, one challenge per invite and the
extended `ErrContested`, the code of section 3 with fixed test vectors,
refusal of v1 requests, local state and removal. Tests at least for: a
replaced request with a ground key pair (the codes differ), a forged
challenge (codes differ), a second challenge after the first was fixed
(ignored), a reveal that fails the commitment, a second request for an
invite after a challenge was issued (contested even after the first
disappeared), a v1 request (refused with the update message), a crash
between storing `n_A` and creating the file (retry writes identical bytes),
and no code shown before the challenge is fixed or accepted before the
reveal is verified. UI texts in DE/EN/FR, the waiting messages of section 4
and the user guide "Zusammenarbeit" (DE/EN), plus the update note of
section 6.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Keep the code, make it longer (for example 12 digits) | A code that depends only on public keys can always be ground offline; 40 bits are within reach of rented hardware, and a length out of reach (80 bits or more) is too long to read out reliably. |
| Code from the keys plus an admin random value, sent through the folder, without commitment | The attacker sees the admin's value and N's keys and grinds the value he shows N until N's code matches the admin's: 10⁶ tries, seconds. |
| Admin random value read out over the channel, typed into the new device | Safe, because both keys are fixed before the value exists, but it adds a code in the other direction; with ADR 0005 the member would type two codes and read one. The folder gives the same strength without it (section 5). |
| Commitment by the admin instead of the new device | The order then has to start at the admin before a request exists, or the new device has to wait for a commitment before it can send its request; the chosen order fits the existing flow. |
| Sign challenge and reveal | The new device cannot check an admin signature before the join (TOFU on `club.json`), and the commitment already authenticates the reveal; signatures would add files without adding safety. |
| Let the admin issue a new challenge for every new request of an invite | An attacker who already knows N's code could resubmit requests until the admin's code matches; one challenge per invite bounds it to one try. |
| Accept v1 requests with a warning | That is the attack this ADR closes; security wins over convenience. |
| Compare public-key fingerprints in full | 50 or more characters to read out; nobody does that reliably on the phone. |

## Hard limits

- **User data belongs to the user.** Challenge and reveal hold random values,
  ids and a hash, no member data, and travel only through the folder the club
  already uses. No server, no new network traffic.
- **Security first.** Every deviation fails closed: nothing is approved and
  the new device does not join; old requests are refused rather than
  approved under the weak code.
- **No cost.** No service, account or new dependency (`crypto/sha256`,
  `crypto/rand`, `crypto/subtle`, `crypto/hmac` are already used).
