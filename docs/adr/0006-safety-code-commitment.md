# ADR 0006: Safety code with commitment and admin challenge

- **Status:** Accepted
- **Date:** 2026-12-19
- **Issue:** #401 (cut from #393, milestone "Zusammenarbeit abschließen und
  Prüfung vorbereiten", #334); implementation: #394
- **Refines:** §6, §17.2, §20 and §21 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0001](0001-collaboration-and-sync-architecture.md),
  [ADR 0005](0005-enrollment-checkpoint.md)
- **Addendum:** 2026-12-20, #402: no "all admin devices updated" signal and
  no e-mail path for the invite code
  ([addendum](#addendum-402-no-update-signal-and-no-e-mail-path))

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
does not match the specified v1 formulas: `identity.SafetyCode` hashes
`sign_pub || age_recipient` without the domain string `"ocm.join-sas.v1\0"`
and reads 8 instead of 4 digest bytes, and `club.Proof` leaves out the
domain string `"ocm.join.v1\0"`. The specification also named the invite
parts as 8 and 16 bytes in the proof formula, while step 1 and the code
(`inviteIDSize = 5`, `inviteSecretSize = 10`) use 5 and 10 bytes; 5 and 10
are correct. Version 1 is replaced by this ADR, so these differences do not
need their own fix; #394 implements the formulas below exactly and tests
them against fixed vectors.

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

The **invite code** carries a version too (section 2), so that a new device
joins only with an invitation that an updated admin app created. Otherwise
an old admin app could be used to bypass the challenge (section 5,
"Downgrade through an old admin app").

### 2. Files

**Invite code v2** (§17.2 step 1). The admin device shows
`invite_version || invite_id || invite_secret` with `invite_version` = one
byte `0x02`, `invite_id` 5 random bytes and `invite_secret` 10 random bytes
(80 bits): 16 bytes, 26 characters of uppercase base32 (RFC 4648 alphabet,
no padding) in groups of four, the last group of two, for example
`AK2P-QX3M-4TFA-W3RB-NC5H-Y6LD-QE`. The decoder MUST reject non-canonical
encodings (the two padding bits of the last character are zero).

- A code of 24 characters (15 bytes, the v1 format without version byte) is
  from an admin app that has not been updated. The new device MUST refuse it
  before it writes anything, with "Die Einladung stammt von einer älteren
  App-Version. Die Admin-App muss aktualisiert werden, dann bitte eine neue
  Einladung erstellen." (translated with the UI).
- A code of 26 characters with another version byte is refused as "neuere
  App-Version nötig"; any other length is an invalid code.
- The version byte is bound into the proof (below) and into the invite
  marker: `<marker>` = lowercase hex `SHA-256("ocm.invite-marker.v2\0" ||
  0x02 || invite_id_raw_5 || invite_secret_raw_10)`. The marker is no
  protection against a forged code: markers are unsigned (§17.2), and anyone
  who can write to the folder can write a v2 marker for a code they made up.
  It only catches typos, and codes that someone changed but nobody wrote a
  marker for.

The version lives in the code the admin hands over, not in a folder file: a
flag in the unsigned marker could be forged by any folder writer, the code
can only be changed by someone who can alter it on its way to the new member
(section 5, residual risk).

All three folder files below are JSON, created once and never modified
(§6), and decoded strictly (§3). `request_hash` is always `sha256:<b64>` of
the exact bytes of the join request file.

**Nonces and commitment.** `commit` in the request and `nonce` in challenge
and reveal MUST be canonical `b64` (§3: base64url without padding, the
re-encoding of the decoded bytes equals the field) of exactly 32 bytes. A
request that breaks this is invalid and is not pinned; a challenge or
reveal that breaks it is treated as a foreign file (section 4).

**Join request** `requests/<device_id>.json` with `.sig` (§17.2 step 3),
new type:

```json
{ "type": "ocm.join.v2", "club_id": "...", "invite_id": "<b64>", "device_id": "...",
  "sign_pub": "<b64>", "age_recipient": "age1...", "person": "Erika Mustermann",
  "device_name": "Laptop", "commit": "<b64, 32 bytes>", "proof": "<b64>" }
```

- `commit = SHA-256("ocm.join-commit.v2\0" || n_N)`.
- `proof = HMAC-SHA-256(invite_secret_raw_10, "ocm.join.v2\0" || 0x02 ||
  invite_id_raw_5 || sign_pub_raw_32 || commit_raw_32 ||
  age_recipient_canonical_ascii)`, where `0x02` is the invite version byte.
  The proof covers the commitment and the invite version, and the new
  domain string keeps v1 and v2 proofs apart. `invite_id` in the request is
  the b64 of the 5 raw bytes. All other rules of step 3 apply unchanged
  (signature over the exact bytes, `device_id` derived from `sign_pub`, all
  fields validated before the proof, constant-time compare).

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
ADR 0005, Context), and the reveal is authenticated by the commitment in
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

1. At join it accepts only an invite code v2 (section 2); a v1 code is
   refused and nothing is written. It draws `n_N` from the OS CSPRNG, stores
   it locally together with the hash of the request bytes it writes, and
   writes the v2 request. `n_N` MUST NOT leave the device before step 2
   below.
2. On refresh it reads `requests/<own device_id>.challenge.json`. If the file
   is complete and `type`, `club_id`, `device_id` and `request_hash` match its
   own request and `nonce` is well-formed (section 2), it **fixes** the
   challenge: it stores `n_A` locally in one transaction, then creates the
   reveal file and records that the reveal was written. From then on it
   never accepts another challenge for this request (a later file with
   other bytes is ignored and shown as a security warning).
3. Only after the challenge is fixed does it show the safety code. Before
   that it shows "Warte auf das Admin-Gerät" (translated with the UI).
4. **Republishing.** While the join runs, it recreates its reveal with the
   identical bytes on every refresh if the file is missing, so that a sync
   program that lost or delayed the file does not stall the join. It never
   overwrites a reveal file with other bytes at its path; the admin will
   refuse that file. The join stops running when the device finds itself
   `active` in an accepted ACL version (§17.2 step 6), accepts a valid
   rejection notice, or the person cancels.
5. **Cleaning up.** When the device finds itself `active` in an accepted ACL
   version or accepts a valid rejection notice, it stops republishing and
   deletes its own files from the folder: the reveal, and the request if it
   is still there. So no reveal stays in the folder after the join, even if
   the admin device deleted the files before the sync program delivered the
   last republished reveal.

A challenge that is complete but does not match its own request, or whose
`nonce` is malformed, is never a file an honest admin writes: security
warning, the join fails as after a rejection (§17.2), and the person starts
again with a new invitation. Once the admin device has issued a challenge
for the invite, a new join needs a new invitation: the admin issues only one
challenge per invite, and any other request makes the invite contested.
The new device cannot know this before it sees the challenge; if the person
cancels after the device fixed a challenge, the device says that a new
invitation is needed.

**Admin device (§17.2 step 4):**

1. On refresh, for every v2 request that passes the checks of step 4 (proof,
   known, unexpired and unused v2 invite), it **pins** the exact request
   bytes and their hash locally. Pinning happens on refresh, without a user
   action, so that challenge and reveal usually have travelled through the
   folder before the phone call starts. If two or more valid requests use
   the same invite when it would pin, it pins none of them, writes no
   challenge and marks the invite **contested**. A conflict once seen stays:
   the invite remains contested even if all but one request disappear.
2. **One challenge per invite.** It draws `n_A` once for the pinned request
   and stores it locally *before* it creates the challenge file. The flag
   "challenge issued" is part of the invite's local record and is written
   in the same transaction as the pinned request and `n_A`, so no crash can
   leave a challenge in the folder without the flag. A retry after a crash
   writes the same bytes. Once a challenge was issued for an invite, every
   other request that uses this invite makes the invite **contested**
   (`ErrContested`), even if the first request has since disappeared from the
   folder; no request of a contested invite can be approved, and the admin is
   told to create a new invite because the code has leaked. A new request of
   the same device id with other bytes (for example after the person
   cancelled and joined again) also counts as another request.
3. **Republishing.** While the pinned request is in the folder, it recreates
   its challenge with the identical bytes on every refresh if the file is
   missing.
4. If a challenge file with other bytes, or a malformed one, exists at the
   path, the admin does not overwrite it. The request cannot be approved;
   security warning ("eine fremde Datei liegt im Ordner"), new invitation
   needed. A challenge whose bytes equal one this device wrote itself is
   never foreign: if its request is gone from the folder, the admin deletes
   it as stale.
5. It reads the reveal and accepts it only if `type`, `club_id`, `device_id`
   and `request_hash` match the pinned request, `nonce` is well-formed and
   `SHA-256("ocm.join-commit.v2\0" || nonce)` equals the pinned `commit`.
   It accepts the first such reveal and fixes it. A complete reveal that is
   malformed or does not match the commitment is a security warning; the
   request cannot be approved.
6. Only then does the approval dialog accept the code. Before that it shows
   "Warte auf das neue Gerät". The rest of step 4 is unchanged: the admin
   types the code that the new member reads out over the authenticated
   channel, and three wrong codes reject the request (`MaxApproveAttempts`).
   The code of a pinned request never changes, so further attempts do not
   give anyone a new chance.

Approval (§17.2 step 5) builds the ACL entry from the pinned request bytes,
as today. ADR 0005's `request_hash` is the hash of the same bytes.

**Removal** (added to the deletions of §6): the admin device deletes the
challenge and the reveal together with the request on approval and
rejection (on rejection after writing the rejection notice), and its own
stale challenge (admin step 4). The new device deletes its reveal, and its
request if still there, once it has accepted its admission or a valid
rejection notice (new device step 5); it deletes its request, challenge and
reveal when it cancels, after a restore (section 7), and before a new join
of the same device. A file that is gone does not change any fixed value:
both devices work from their local copies.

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
- **Downgrade through an old admin app.** Suppose the invitation came from
  an admin app without this ADR. It drops the v2 request as malformed and
  does not count it for `ErrContested`. M writes a forged challenge to N's
  path; N fixes it, reveals `n_N` and shows a code M can compute. M then
  grinds v1 key pairs offline until the old v1 code matches those six
  digits and writes a valid v1 request with the intercepted invite code;
  the member honestly reads out N's code, and the old admin app approves M.
  The versioned invite code (section 2) closes this against an attacker who
  only reads the invite code: an old admin app shows only v1 codes, and N
  refuses a v1 code before it writes anything, so N never shows a code for
  such an invitation. It does not close it against an attacker who can
  change the code on its way to the member (see the residual risk below).

**Why the folder is enough for the nonces.** The issue asked whether `n_A`
must travel over the independent channel. It need not: the security above
comes from the order of commitments and from the human comparison of the
result, not from secrecy or authenticity of the nonces. Sending `n_A` over
the channel instead (the admin reads out a number, the member types it)
would be safe as well, but adds a code to read out and type in each
direction on top of ADR 0005's receipt and confirmation code. The folder costs only
waiting time, and that usually passes before the call.

**What stays out of scope.** M can always make a join fail (delete or
replace files), as §21 already accepts for folder writers. The comparison
itself must happen over an authenticated channel as §17.2 says; if the
person on the phone is the attacker, no code helps.

**Residual risk while admin devices are not updated.** An admin device that
still runs an old app keeps creating v1 invitations and approving v1
requests under the weak v1 code. An updated new device refuses those codes,
but a person who joins with an old app is exposed to the attack of the
Context.

While any admin device of the club is not updated, even an updated new
device is exposed to an attacker who can **change** the invite code on its
way to the member (mail, messenger) and write to the folder. M takes a real
v1 code of the old admin app, puts the byte `0x02` in front, hands this code
to the member and writes a matching v2 marker (markers are unsigned). N
accepts the code and writes a v2 request, which the old admin app drops;
the downgrade above then continues with a forged challenge, N's reveal, v1
key grinding and a v1 request with the real code. The new device cannot
tell such a code from a real v2 code. Therefore:

- The invite code is passed **only in person or read out on the phone** to
  the member (§17.2 step 1, UX F3). The app offers no e-mail, messenger or
  other sending path for it, under no condition. #394 says this on the
  invite screen and in the user guide.
- Clubs SHOULD update all admin devices first. This is a recommendation for
  clubs only: no device can tell from authenticated data whether every
  admin device of the club is updated, so no behaviour of the app depends
  on such a state. A signal for it, and an e-mail path for the invite code
  that would build on it, were examined in #402 and rejected (see the
  [addendum](#addendum-402-no-update-signal-and-no-e-mail-path)).

The attack is closed for a club only once #394 is merged and every admin
device of the club runs it, and no invitation created by an old app is
still open (they expire after at most 7 days).

**Known limit, not changed here.** The join request still carries `person`
and `device_name` in clear text, so every folder reader sees who joins with
which device name until the request is removed. §21 ("Person with folder
read access") already names this; this ADR does not change it. Encrypting
these fields needs its own issue and protocol change.

### 6. Versioning and old app versions

- **No new protocol version.** The changes are a new invite code format
  (version byte), a new request type (`ocm.join.v2`), two new files that
  older apps ignore, and new domain strings for marker, commitment, proof
  and code. No op, segment, snapshot or ACL format changes; no new sync
  schema version.
- **Old requests are refused.** An updated admin device does not approve a
  request of type `ocm.join` (v1). There is no safe path for it: an old app
  neither commits to a nonce nor reads a challenge, and any variant without
  that is the attack of the Context. The request list shows it with "Diese
  Anfrage stammt von einer älteren App-Version. Bitte auf dem neuen Gerät die
  App aktualisieren und den Beitritt neu starten." (translated with the UI)
  and offers only rejection.
- **Old admin app, new device.** An old admin app creates only v1 invite
  codes, and the new device refuses them before it writes anything, with
  the message of section 2. It never falls back to a v1 request: a
  downgrade would reopen the attack (section 5).
- **New admin app, old device.** An old app cannot read the 26-character
  code and reports it as invalid. The invite screen of the updated admin app
  says that the new device needs the current app version.
- **Open v1 invites at the admin's update.** An updated admin device treats
  the invites it created before the update as withdrawn: it removes their
  markers, shows them as "veraltet" and asks the admin to create a new
  invitation. A v1 code could not be used by an updated new device anyway.
- **Pending v1 joins at update time.** A device that updates while its v1
  request waits keeps no `n_N` and cannot convert the request, because the
  invite secret is not stored. It shows the same message, and the person
  cancels and joins again with a new invitation from an updated admin app
  (the old code is a v1 code and is refused). #394 adds this to the update
  notes (`docs/user/migration/versionshinweise.md`).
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
  invite its version and whether a challenge was issued, stored in the
  invite's own record and written atomically with the pinned request and
  `n_A` (section 4). The pinned state is deleted when the request is
  approved or rejected. The pinned state of a request whose file has
  vanished from the folder is kept until the invite has expired, so the
  invite stays contested against any later request; it is then deleted. The
  per-invite flag lives as long as the invite record.
- **Restore and reinstall.** A database restored from a backup could hold an
  older invite record without the "challenge issued" flag and so allow a
  second challenge. After a restore (§8.4, "Restoring a database backup")
  the admin device therefore treats every invite that is open in the
  restored database as withdrawn, removes its marker and discards the pinned
  join state; the admin creates new invitations. A joining device discards
  its joining state as well, deletes its request, challenge and reveal in
  the folder as when cancelling (§17.2; once it may write to the transport,
  §8.4), and the person starts again with a new invitation. A reinstalled
  device has no invites at all, so requests for its old invites fail the
  proof check.

## Changes to other documents

`docs/sync-protocol.md` is changed in the same pull request as this ADR:
§6 (new paths and deletions), §8.4 "Restoring a database backup" (open
invites withdrawn, joining files removed), §17.2 steps 1 and 3 to 5, invite
markers, "Rejection" and "Cancelling" (invite code v2, request v2,
challenge, reveal, code formula, order, removal), §20 (local state of
section 7) and §21 (threat "intercepted invite code or replaced join
request", with the residual risk of section 5). The details stay in this
ADR; the specification states the rules and points here.
`docs/ux/collaboration-flows.md` (F3 to F5) follows the new flow in the
same pull request; F3 passes the invite code only in person or by phone and
has no e-mail action.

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
  has to update first. An updated new device cannot use invitations of an
  old admin app; the admin has to update first. Until every admin device of
  a club is updated, joins with old apps on both sides keep the weak v1 code,
  and someone who can change the invite code in transit and write to the
  folder can attack even an updated new device (section 5, residual risk).
- The invite code grows from 24 to 26 characters, and it is passed only in
  person or by phone; the app no longer offers to send it by e-mail.
- Cancelling and joining again, or a second request with the same invite,
  needs a new invite once a challenge was issued for it.
- New code paths that read untrusted files and handle secret nonces: tests
  and the `security-reviewer`.

## Implementation (#394)

Release coupling ([ADR 0005](0005-enrollment-checkpoint.md), section 9):
#394 is merged only after #380, so no app version sends v2 requests without
handling the enrollment checkpoint, and #379 (checkpoint writing) only after
#394, so no app version writes checkpoints while it still approves v1
requests. An app version is released only with all three.

Go: invite code v2 with version byte and v2 marker, request v2 with
commitment and proof, challenge and reveal with their checks and the fixed
order of section 4, one challenge per invite and the extended
`ErrContested`, the code of section 3 with fixed test vectors (also for
proof and marker), refusal of v1 codes and v1 requests, local state,
republishing, restore handling and removal. Tests at least for: a v1 invite
code on the new device (refused with the update message, nothing written),
a non-canonical 26-character code (refused), a replaced request with a
ground key pair (the codes differ), a forged challenge (codes differ), a
second challenge after the first was fixed (ignored), a reveal that fails
the commitment, a challenge, reveal or commitment whose nonce is not
canonical b64 of 32 bytes (foreign file, or request not pinned), two valid
requests for one invite at the first refresh (no challenge, contested, and
still contested after one disappears), a second request for an invite after
a challenge was issued (contested even after the first disappeared), a v1
request (refused with the update message), a crash between storing `n_A`
and creating the file (retry writes identical bytes), a deleted challenge or
reveal (recreated with identical bytes), an own stale challenge without its
request (deleted, no warning), the new device after admission and after a
valid rejection (reveal and leftover request deleted, no further
republishing), a restored database with an open invite (invite withdrawn,
no second challenge), a restored joining device (join state discarded, own
request, challenge and reveal deleted), and no code shown before the
challenge is fixed or accepted before the reveal is verified. UI texts in
DE/EN/FR, the waiting and update messages of sections 2, 4 and 6, the advice
of section 5 (pass the invite code only in person or by phone, no e-mail
or messenger action; clubs should update all admin devices first), the user
guide "Zusammenarbeit" (DE/EN), the glossary `docs/user/hilfe/glossar.md`
and `glossar.en.md` (the invite code is no longer 24 characters long), plus
the update note of section 6.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Keep the code, make it longer (for example 12 digits) | A code that depends only on public keys can always be ground offline; 40 bits are within reach of rented hardware, and a length out of reach (80 bits or more) is too long to read out reliably. |
| Code from the keys plus an admin random value, sent through the folder, without commitment | The attacker sees the admin's value and N's keys and grinds the value he shows N until N's code matches the admin's: 10⁶ tries, seconds. |
| Admin random value read out over the channel, typed into the new device | Safe, because both keys are fixed before the value exists, but it adds a code in the other direction; with ADR 0005 the member already reads two codes (safety code and receipt) and types one, and would then type two. The folder gives the same strength without it (section 5). |
| Commitment by the admin instead of the new device | The order then has to start at the admin before a request exists, or the new device has to wait for a commitment before it can send its request; the chosen order fits the existing flow. |
| Sign challenge and reveal | The new device cannot check an admin signature before the join (TOFU on `club.json`), and the commitment already authenticates the reveal; signatures would add files without adding safety. |
| Let the admin issue a new challenge for every new request of an invite | An attacker who already knows N's code could resubmit requests until the admin's code matches; one challenge per invite bounds it to one try. |
| Mark v2 invitations by a flag in the invite marker instead of the code | The marker is unsigned; a folder writer could add the flag to the marker of an old admin app's invitation and so reopen the downgrade of section 5. The code comes from the admin over a channel the folder cannot touch, unless someone alters it on its way (section 5, residual risk). |
| Offer e-mail for the invite code once all admin devices are updated | No device can learn that state from authenticated data, and an unknown state would have to count as "not updated"; e-mail can be altered on its way (section 5). Examined in #402 and rejected ([addendum](#addendum-402-no-update-signal-and-no-e-mail-path)). |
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

## Addendum (#402): no update signal and no e-mail path

- **Date:** 2026-12-20
- **Issue:** #402 (from the security review of #400, #393)

### Question

Section 5 leaves a residual risk: while any admin device of the club runs an
app without this ADR, someone who can change the invite code on its way to
the member and write to the folder can attack even an updated new device.
#402 asked whether a device can learn from authenticated data that every
admin device of the club runs this ADR, and whether the invite screen (UX
F3) may then offer "Per E-Mail senden" as a secondary action.

### The signal that would be needed

The strongest signal the protocol could carry is a statement that each admin
device signs itself, for example `status/<device_id>.json` with `.sig`:

```json
{ "type": "ocm.device-status", "club_id": "...", "device_id": "...",
  "join_version": 2, "acl_version": 12, "created_hlc": "<hlc>" }
```

signed with the device's own `sign_pub` from the ACL, in a path older apps
ignore (§6: readers ignore names that match no pattern). The device that
creates an invite would count the club as updated only if every device that
is `active` with `rw` on `admin` in its highest accepted ACL version has a
valid statement with `join_version` at least 2, younger than a limit `T`.
A missing, invalid, older or expired statement, or a new admin device
without one, would count as "not updated" (fail closed), and the e-mail
action would disappear again.

Such a signal uses only signed data and fails closed. It still does not
make the e-mail path safe, for four reasons:

1. **It describes the past; the risk lies in the future.** An e-mailed code
   stays usable for up to 7 days. The attack of section 5 does not use the
   sender's invite at all: it replaces the e-mailed code with a v1 code of
   an old admin app given the byte `0x02`, and the old admin app approves.
   It works if at any time while the e-mailed code is open an admin device
   with an old app hands out a v1 code: a device promoted to admin (§17.3)
   that still runs an old app, or an admin device that goes back to an old
   version. Withdrawing the sender's invite does not help, because the
   attack never needs it.
2. **A signed statement does not prove the version that runs now.** The
   device key survives going back to an old app version (an old installer
   plus a database backup from before the update; the newer-schema check
   only refuses the newer database). The old app does not delete or renew
   the statement, and a folder writer can put the last one back. Only the
   limit `T` ends it. A short `T` forces every admin device to renew the
   statement often, so the action is missing whenever an admin device is
   opened rarely (a treasurer who syncs once a month); a long `T` keeps the
   gap open for that long.
3. **The sending device cannot know that its ACL is current.** A folder-only
   transport cannot prove that later files are not being withheld (§8.4,
   [ADR 0005](0005-enrollment-checkpoint.md)). The attacker of section 5
   writes to the folder and can hold back the ACL version that makes a
   device with an old app an admin, so the sender still sees "all updated".
4. **Closing 1 to 3 costs more than the path is worth.** It would need a new
   signed file type with test vectors, regular renewal with an expiry, a
   rule that no device becomes admin while e-mailed invites are open or
   before it has signed a statement, and a rule against going back to an old
   app version that the app cannot enforce on itself; plus local state and a
   security review. The gain is convenience only: the member already talks
   to the admin in person or on the phone for the safety code (§17.2 step
   4) and the receipt and confirmation code of ADR 0005, and the invite
   marker catches typos in the code. Once every admin device is really
   updated, the residual risk is gone without any signal.

### Decision

- **No signal.** The protocol has no statement of the app version of a
  device and no state "all admin devices updated". §6 gets no new path, and
  the app shows no such state anywhere, also not as a hint: it would claim
  something no device can know.
- **No e-mail path, permanently.** The invite code is passed only in person
  or read out on the phone (section 5, §17.2 step 1, UX F3), also after all
  admin devices are updated. The invite screen offers no e-mail, messenger
  or other sending action under any condition; "Kopieren" only copies the
  code. This holds until a new ADR closes the four points above.
- The recommendation of section 5 stays: clubs update all admin devices
  first.

### Compatibility

No file, format or protocol version changes. Old apps are not affected,
because nothing new is written.

### Changes to other documents

`docs/sync-protocol.md` §17.2 step 1, §21 and §23.2, and
`docs/ux/collaboration-flows.md` F3 state the decision and point here. The
user guide is not changed: it already says to pass the code in person or by
phone (#394).

### Alternatives considered

| Alternative | Why rejected |
|---|---|
| Signed status statement per admin device (above) | Fail closed and compatible, but shows only the past state as one device sees it; going back to an old version, withheld ACL versions and promotions during the 7 days stay open (points 1 to 3). |
| Field in the ACL entry of each device | The ACL is decoded strictly (§3), so old apps would reject the new ACL version; and the admin who writes the ACL cannot sign which version another device runs. |
| Raise `min_schema` in the ACL to shut out old apps | `min_schema` only stops old apps from writing segments (§16); an old admin app still creates invite codes locally and can still approve. |
| E-mail path with a short validity (for example one day) | Shortens point 1 only; points 2 and 3 do not depend on the validity. |
| Let the new device check the signal | The new device has no trusted ACL before it joins (TOFU on `club.json`, ADR 0005), so it cannot check signatures of admin devices. |
| Offer e-mail with a warning text | A warning does not stop the attack, and the person cannot judge whether every admin device is updated either; security wins over convenience. |
