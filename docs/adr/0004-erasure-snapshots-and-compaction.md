# ADR 0004: Erasure, periodic snapshots and compaction

- **Status:** Accepted
- **Date:** 2026-12-19
- **Refines:** [ADR 0001](0001-collaboration-and-sync-architecture.md) (deletes
  as tombstones, `snapshots/` for periodic compaction) and §15 of the
  [sync protocol specification](../sync-protocol.md)

## Context

Deleting a member today writes tombstones: the member row and its dependants
get `deleted_at`, every value stays on every device and in every segment in
the shared folder (`docs/data-model.md`, "Deletion"). That is right for undo
and for sync, but a club must also be able to erase a former member's
personal data for good (GDPR Art. 17), for example once the retention periods
after the exit have passed.

The specification sketches this in §15: an op field `purge` (§15.3), periodic
snapshots by admin devices (§15.1) and compaction of covered segments after 90
days (§15.2). The sketch leaves open questions that block the implementation:

- which tables and columns are erased, and which must stay (finance records
  under § 147 AO);
- what keeps an erased value from coming back: older ops that arrive later,
  devices that were offline, a restored database backup, snapshots, local
  sync bookkeeping (`sync_history`, `sync_outbox`, `sync_pending`);
- how old devices behave when they meet a purge;
- when snapshots are written, what happens when two admins write one at the
  same time, and how compaction deletes files without ever losing data that
  is not covered by a snapshot;
- how a device that was offline for longer than the retention period
  continues, and what happens to its unsent changes;
- what a device must trust once the segments behind a snapshot are gone.

Today `replica` rejects every op with `purge` (`ErrUnsupported`), the sync
schema version (`segment.SchemaVersion`) is 8, the only snapshot ever written
is the initial one (§15.4), and joining devices start from the oldest valid
snapshot and replay all retained segments (`engine/snapshot.go`).

## Decision

### 1. What "erase a member" means

Erasing a member M ("endgültig löschen") is a separate action from deleting
(tombstoning) it:

1. **Precondition "left the club":** M has an exit date on or before today
   (local date), or M is already deleted. A live member without exit date
   cannot be erased; the user sets the exit date first.
2. **Explicit confirmation:** only the app role ADMIN on a device with `rw`
   on `admin` can start it (section 2.1). A dialog
   names the member (name and number), lists what is erased and what stays
   (below), warns about finance records (§15.3) and about copies outside the
   app, and the user confirms by typing the member's last name. There is no
   undo.
3. **The app never erases by itself.** No retention timer, no automatic
   completion of an erasure on other devices; every purge op is the result of
   one confirmed user action on one device.
4. The action runs in one write transaction: it tombstones M and its
   dependants as `DeleteMember` does today (if not done yet) and writes one
   purge op per row listed below, in every scope this device can write.
5. Rows in scopes the device cannot write stay as they are. A device with
   `rw` on such a scope and on `admin` lists them under "erasure incomplete"
   (member erased, rows of this scope still hold values) and completes them on
   a confirmation by an ADMIN user (§14.3 applies in the same way as for
   orphaned rows). Name and number are already erased at that point, so this
   dialog shows the device and the date of the original erasure and the rows
   of this scope that will be cleared (for example the masked IBAN); the user
   confirms by typing a fixed word shown in the dialog (German "LÖSCHEN",
   translated with the UI).

Accounts of the desktop app (`users`), app roles, devices and the ACL are not
changed by erasing a member. If the person also has an app login, it is
removed separately.

### 2. Purge op semantics

A purge op is an op with the field `purge` (§10):

```json
{ "t": "members", "pk": { "id": "0190f5d0-..." }, "hlc": "...",
  "set": { "deleted_at": "2027-03-01T10:00:00.000Z" }, "purge": ["*"] }
```

- `purge` is either a list of column names or `["*"]`. It MUST NOT name a
  primary key column, a foreign key column, `created_at`, `updated_at` or
  `deleted_at`; such an op is invalid. With a list of columns, `set` MUST NOT
  name any of the listed columns; such an op is invalid too.
- **Only `["*"]` in this version.** The erasure flow (sections 1 and 3)
  writes only `["*"]`. The allowlist of the schema version that introduces
  purges (section 2.1) therefore admits only `["*"]`: a purge op with a list
  of columns is invalid there. The list form and its rules stay in the
  format so that a later schema version can allow it, but only together with
  an amendment of this ADR that names the tables and columns it applies to.
- `["*"]` means every column of the row except primary key columns, foreign
  key columns, `created_at`, `updated_at` and `deleted_at`, evaluated against
  the local schema of the applying device, and it also covers columns that a
  later schema version adds. A `["*"]` op MUST carry `set.deleted_at`
  (a tombstone) and nothing else in `set`.
- Foreign keys are kept so that references stay valid (the rows keep pointing
  at the erased member's id). The ids are random UUIDs and carry no personal
  data once the referenced values are gone.
- **Erased value** of a column: `NULL` if the column is nullable; otherwise
  its constant SQL default if it has one; otherwise `''` for text and `0` for
  numbers. It is the same on every device of the same schema version.
- **A purge is absorbing.** Applying it writes the erased value to each purged
  column and marks the column as purged in the field clocks; a `["*"]` purge
  also marks the row. From then on every op that sets a purged column (on a
  row marked by `["*"]`: any column that `["*"]` covers, see above) is ignored
  for that column, whatever its clock, and the marked row's `deleted_at` stays
  at the value of the newest `["*"]` purge op of the row, so the row can never
  be restored. The field clock of a purged column is the
  clock of the newest purge op that covers it. Ignored values are not stored
  anywhere.
- **Columns a `["*"]` purge never erases.** On a marked row the primary key,
  the foreign keys and `created_at` keep the normal field rule (last writer
  wins, §14.1). If they were frozen too, the result would depend on arrival
  order: an edit of a foreign key that arrives before the purge would stay,
  the same edit arriving after it would be ignored. `updated_at` is, as for
  every row, derived from the newest HLC of the row's field clocks and never
  set by an op.
- This brings no erased data back: these columns hold only random UUIDs,
  timestamps and, in the key of `event_attendance`, the date of the event
  occurrence, and the store refuses local writes that would reference an
  erased member (section 2.2).
- The result is independent of arrival order: an older or concurrent edit
  of a purged column that arrives before the purge is overwritten by it; one
  that arrives after it is ignored. Every device ends with the same values
  and clocks, which keeps convergence and the snapshot comparison of §15.1
  intact.
- Within one segment a purge op is applied like any other op, after the
  validity rules of section 2.1.

**Storage of the purge marks.** A new goose migration adds a column
`purged INTEGER NOT NULL DEFAULT 0` to `sync_field_clock`. A purged column is
its field clock row with `purged = 1`; a row purged with `["*"]` gets an
additional field clock row with `col = '*'` and `purged = 1`, carrying the
clock of its newest `["*"]` purge op. The marks therefore live, are rebuilt
and are carried over wherever field clocks are. When a restore cannot carry
the marks over and keeps them for later (§8.4), the purge marks are kept in
`sync_restore_marks` in the same JSON as the other marks, as a list of
`{t, pk, cols}` with `cols` either `["*"]` or the purged columns.

### 2.1 Validity of purge ops on the receiving side

A purge cannot be undone, not even by restoring a backup (section 5), so the
receiving device does not rely on the author's app to restrict it. Besides
the checks every op gets (§13.2, `rw` on the scope of its table), a purge op
is valid only if all of these hold:

1. **Allowlist.** Its table is one of the tables of section 3, in the scope
   named there, and its `purge` is `["*"]` (section 2, "Only `["*"]` in this
   version"). Purge ops on any other table are invalid, in particular on
   the finance and SEPA tables, `finance_transaction_bank` and `donors`. The
   allowlist belongs to the sync schema version: an op is checked against the
   list of the schema version of its segment, and the list is only extended
   together with a new schema version (§16) and an amendment of this ADR.
   The allowlist is a **fixed constant per schema version**: a set of
   `(table, scope)` pairs (and, for a later version that allows column
   purges, the admitted columns) written out in the code. It is not derived
   from `db.SyncedTables` or from the scope a table belongs to, so a table
   added to a scope later is not covered until a new schema version lists
   it explicitly.
2. **Admin.** The author device has `rw` on `admin` in the ACL version named
   in the segment (`acl_version`), in addition to `rw` on the op's scope.
3. **Shape.** The rules of section 2 above (no key or timestamp columns, `set`
   of a `["*"]` op holds `deleted_at` only). The rule for `set` of a column
   purge (it does not name a purged column) applies once a later schema
   version admits column purges.

An invalid purge op makes its segment invalid: the segment is rejected and
the stream quarantined from that `seq` on, with a security warning on admin
devices (§13.2, "Handling failures"). The same rules apply to the purge
marks of every row in a snapshot (section 6): a snapshot with a purge mark on
a table outside the allowlist of its schema version, or with a list of
columns where that version admits only `["*"]`, is invalid. The author
rule of snapshots already requires `rw` on `admin`.

**Why the precondition "left the club" is not checked on receipt.** Whether
M has an exit date or a tombstone depends on ops of other streams and on the
order in which a device applied them (an exit date can be set and cleared
again on another device). A validity rule that reads that state would let
two devices accept different sets of segments and break convergence (§13.2:
the accepted set does not depend on arrival order). It would also not stop a
malicious writer, who can set the exit date first in its own stream. The
precondition is therefore enforced by the author's app (section 1), and the
receiver makes every purge visible instead:

- Each updated device lists **every** applied purge op, on any table of the
  allowlist, in the sync status: table, author device, time and the member
  the row belongs to.
- The member is resolved from the row as the device holds it just before
  applying the purge: `members.id` for `members`, `member_id` for the other
  tables, and for `member_guardians` both `member_id` and
  `guardian_member_id`.
- Admin devices show a security warning naming the author device unless at
  least one of these members had an exit date on or before the purge's date
  or a tombstone in the device's state just before the purge was applied.
  If the row or its member is not known locally, the warning is shown too.
  So a purge of the bank details, contacts or loans of an active member
  warns just like a purge of the member row.
- The warning reads the same arrival-dependent state that the validity
  rules avoid, so two admin devices may warn differently about the same
  purge (for example when one of them received a later exit date first).
  This is acceptable because the warning never changes what is applied; it
  only points an admin at a purge to check.

**Purge marks taken over from a snapshot.** A device that adopts a snapshot
without replaying the history it covers (joining, rebuilding after a
revocation or after compaction, or returning after a long time, section 9)
never sees the purge ops behind the snapshot's purge marks. A compromised
admin device could otherwise mark an active member as purged in a snapshot
without any warning. So purge marks from a snapshot are surfaced like purge
ops:

- The device lists **every** purge mark of the adopted snapshot in the sync
  status: table, snapshot author device, the clock of the mark (HLC and
  device id of the purge it asserts) and the member the row belongs to,
  taken from the marked row by the same columns as above. A mark on
  `members` names the row itself. For a mark on any other table (for example
  `member_bank_details` in `members.bank`), the member is resolved from the
  device's local `members.core` state after adopting the snapshot; if that
  member is not known there, the list says so and admin devices show the
  security warning, as for purge ops above.
- **Rebuild and return.** Admin devices that already held data of the scope
  before adopting the snapshot first record, before the rebuild resets
  anything (in the same transaction that starts the rebuild, or earlier),
  their own set of purge marks of the scope and their **last verified
  state** of the scope: the newest HLC of the segments of the scope the
  device had verified and applied. After adopting the snapshot they compare
  its marks with this recorded copy, never with the state the rebuild has
  produced. They show the security warning, naming the snapshot author and
  the device id of the mark, for **every** mark of the snapshot that is not
  in the recorded set, whatever its clock. The warning text is neutral: it
  says that this device did not receive this purge and whether the mark's
  clock is newer or older than the last verified state. An older clock does
  not prove a forgery (a purge written on a device while it was offline can
  carry an older clock and be uploaded later), and a newer one does not
  prove honesty, so the text judges neither. If the device cannot determine
  the recorded set or the last verified state (the copy is missing,
  unreadable or was not written), it treats every mark of the snapshot as
  new and warns about each one (fail closed).
- Admin devices without earlier data of the scope (joining) also warn about
  a mark whose member, resolved as in the first point, has neither an exit
  date on or before the mark's date nor a tombstone in the device's state
  after adoption, as for purge ops above. A `["*"]` mark on the `members` row
  itself always comes with a tombstone, so for a joining device the list is
  the only signal for it.
- As for purge ops, the warning never changes what is applied; the marks are
  adopted with the snapshot (section 10 gives the trust assumption).

### 2.2 Local traces

In the same transaction in which a purge is applied
(locally or from a segment), the device removes the purged values from every
local table that copies synced values:

- `sync_history`, `sync_outbox` and `sync_pending`: the values of the purged
  columns of that row are replaced with the erased value, and every later op
  recorded there for a purged column is recorded with the erased value.
  *(Refined during implementation, #514:)* an op in `sync_outbox` loses
  the purged columns instead (ADR 0010, section 2).
- `audit_log`: `data` is set to `NULL` for every entry whose `entity` and
  `entity_id` name the purged row. Today only the import of a legacy database
  writes `data` (`db/legacy.go`), with the old app's plaintext; this is the
  only update ever made to the otherwise append-only table. Legacy entries
  whose id could not be mapped (`entity_id` `legacy:<n>`) cannot be
  attributed to M; the erasure dialog says how many exist and offers, as a
  separate opt-in choice, to clear their `data` as well.
- `sync_conflicts`: every entry of a purged column whose `pk` or `kept_pk`
  is the purged row is deleted, and the uniqueness check (§14.2) is run again
  for the old value among the remaining live rows, so the flags of the other
  rows stay correct and the old value is no longer stored for M.
- `sync_uploads` holds encrypted segments this device wrote but has not
  uploaded. §11.3 requires a retry with identical bytes (the next segment
  already chains to it), so they are not rewritten: their values stay until
  the upload, after which the row is removed and the values are in the folder
  like every other segment, until compaction (section 8).

Every new local table that copies values of synced tables MUST be added to
this list, with its scrub rule, in the same pull request. The database
connection runs with `PRAGMA secure_delete = ON`, and after the transaction
the device runs `PRAGMA wal_checkpoint(TRUNCATE)`, so the old values are not
left in free pages or in the WAL file.

The store refuses local writes that would reference an erased member (the
member is tombstoned and not offered in the UI anyway). A row created
concurrently on another device that references M (for example an attendance
entry recorded offline) is a new row with a new key; it appears under
"erasure incomplete" (point 1.5) and is erased the same way.

### 3. What is erased per table

Erasing M writes `purge: ["*"]` for every row below that belongs to M. The
column "cleared" shows what `["*"]` clears for that table today; the columns
not listed (primary key, foreign keys, `created_at`, `updated_at`,
`deleted_at`) stay. Source: `db.SyncedTables` and migrations 1 to 27.

| Scope | Table (rows of M) | Cleared | Stays |
|---|---|---|---|
| `members.core` | `members` (`id` = M) | `number`, `first_name`, `last_name`, `birthday`, `gender`, `entry_date`, `exit_date`, `comment` | `id`, timestamps |
| `members.core` | `member_roles`, `member_groups`, `member_sections` (`member_id` = M) | – (key only; the purge freezes the tombstone) | keys, timestamps |
| `members.core` | `member_honors` (`member_id` = M) | `kind`, `milestone`, `title`, `honor_date`, `note` | `id`, `member_id`, timestamps |
| `members.core` | `member_membership` (`member_id` = M) | `years_adjust` | `member_id`, timestamps |
| `members.core` | `member_qualifications` (`member_id` = M) | `issued_date`, `expiry_date`, `note` | `id`, `member_id`, `type_id`, timestamps |
| `members.core` | `household_members` (`member_id` = M) | – (key and foreign key only) | `member_id`, `household_id`, timestamps |
| `members.core` | `event_attendance` (`member_id` = M) | `status` | keys, timestamps |
| `members.contact` | `member_contacts` (`member_id` = M) | `email`, `phone`, `phone_mobile`, `street`, `postal_code`, `city`, `state` | `member_id`, timestamps |
| `members.contact` | `member_guardians` (`member_id` = M, and `guardian_member_id` = M) | `name`, `relation`, `email`, `phone` | `id`, `member_id`, `guardian_member_id`, timestamps |
| `members.bank` | `member_bank_details` (`member_id` = M) | `account_holder`, `iban`, `bic`, `bank_name`, `sepa_mandate_date` | `member_id`, timestamps |
| `members.bank` | `member_sepa_mandates` (`member_id` = M) | `mandate_reference` | `member_id`, timestamps |
| `inventory` | `inventory_loans` (`member_id` = M) | `loaned_at`, `due_date`, `returned_at`, `notes` | `id`, `item_id`, `member_id`, timestamps |

"Timestamps" are `created_at`, `updated_at` and `deleted_at`. These tables
form the allowlist of section 2.1 for the schema version that introduces
purges.

Not erased, on purpose:

- **Finance records (§ 147 AO, 10 years; § 50 EStDV for copies of donation
  receipts):** `finance_transactions`, `member_fees`, `fee_charges`,
  `member_fee_payments`, `member_fee_models`, `fee_runs`,
  `finance_transaction_donations`, `donation_receipts`,
  `donation_receipt_items` (scope `finance`) and `sepa_runs`,
  `sepa_run_items`, `finance_transaction_bank` (scope `members.bank`). They
  keep the copied name, IBAN and mandate reference of a direct debit, the
  payer data of a bank statement and the recipient of a donation receipt,
  because these are the records the club must keep. The dialog lists them and
  says that they stay. Erasing finance records is not part of this ADR.
  `member_fee_models` holds only the ids of M and of a fee model; it stays
  because the kept fee charges were computed from it and an auditor must be
  able to follow which tariff applied. A tariff name can say something about
  the person (for example a reduced fee); it is club data in the `finance`
  scope like the kept charges themselves, readable only by finance roles.
- **SEPA mandate:** if M's last direct debit is less than 14 months old, the
  dialog warns that the SEPA rules require keeping the mandate that long; it
  does not block.
- **Club data that mentions M:** `households.name` (the payer reference is
  already cleared when M is deleted), the id-only references
  `tasks.assignee_member_id`, `tasks.linked_member_id`,
  `event_audiences.target_id` and `assembly_resolutions.election_member_id`
  (the last one added with migration 42, #323: the elected member in the
  club's minutes), and free text anywhere (task and event descriptions,
  finance descriptions, comments of other members,
  `inventory_maintenance.performed_by`). The app cannot find a name in free
  text; the dialog says so.
- `donors` are not members and are out of scope.

A later migration that adds a column with personal data to one of the erased
tables is covered by `["*"]` automatically; a new table that holds personal
data of a member MUST be added to this list in the same pull request (a
follow-up ADR or an amendment of this section, with a new sync schema version
because the list is the allowlist of section 2.1), or the pull request
explains why it is not erased (`docs/sync-protocol.md` §15.3).

### 4. Sync schema version and older devices

- Purge ops and purge markers in snapshots (section 6) raise the sync schema
  version to the next free number (9 at the time of writing) with the first
  pull request that writes or applies them. The table in §16 gets the row;
  the upcaster from the previous version leaves ops unchanged and rejects an
  op of an older version that carries `purge`. Snapshots of older versions
  are loaded as they are (they contain no purges).
- An app of an older version waits at the first segment of the new version
  in that stream (§13.2 step 10) and shows "Please update the app". It never
  sees a purge op it cannot apply, so it never misreads one; it keeps the
  erased values until it is updated, then applies the purge.
- An older device may still write changes to M's rows in the meantime; they
  are ignored on every updated device because the purge is absorbing.
- The erasure dialog says that devices with an older app keep the data until
  they are updated. Admins MAY raise `min_schema` in the ACL to make old apps
  stop writing; the app does not do it on its own.

### 5. Restoring an older backup after a purge

- **Locally.** The purge markers are part of the state a restore carries over
  from the database it replaces (§8.4): before the restored database is used,
  every column and row marked as purged in the replaced database is purged in
  the restored one (values, markers, `sync_history`, `sync_outbox`,
  `sync_pending` and the other local traces of section 2.2), in the same step
  as the other carried-over marks. This holds in local mode without a club as
  well, because the store records field clocks there too.
- If the marks of the replaced database are readable but applying them to
  the restored one fails, the restore is refused and nothing changes. If the
  replaced database's state is unknown or unreadable, the existing path of
  §8.4 applies instead: the restore goes ahead, in a club the device neither
  reads from nor writes to the folder for that club (so it spreads nothing),
  and the app warns that erased values may be back in the restored data.
  Joining the club again rebuilds the data from the folder and so applies
  the purges again.
- **In collaboration.** Purge ops are in the segments; a restored device whose
  stream positions are older re-applies them. If those segments were
  compacted meanwhile, the device continues from a snapshot (section 8),
  which carries the markers. Changes the backup still holds in its outbox are
  scrubbed by the carried-over markers and, once sent, ignored by every
  other device.
- The backup file the user picked, the `.pre-restore-` copy and the other
  copies next to the database (`docs/data-model.md`, "Copies next to the
  database") are outside the protocol. The app's own copies expire after
  30 days or are rotated; the dialog says that older backups still contain
  the data.

### 6. Snapshot format

- A snapshot (§15.1) is derived from the local state after all purges, so it
  contains erased values only. Each row carries the purges applied to it
  (`purge: ["*"]`, or a list of columns once a later schema version admits
  it) so that a device starting from the snapshot keeps the absorbing rule
  for older ops that arrive later. The `pending` part holds the scrubbed
  values. Purge marks in a snapshot are checked by the rules of section 2.1
  (allowlist and admitted forms of the snapshot's schema version); a
  snapshot that violates them is invalid.
- **Author:** a snapshot MUST be signed by a device that is active, has `rw`
  on `admin` and **`rw` on the snapshot's scope** in both the ACL version named
  in the header and the latest unambiguous ACL. `rw` on the scope replaces the
  read access §15.1 required so far. Read-only access is not enough, because
  after compaction a snapshot is the only source of the state it asserts, and
  an admin who may only read a scope must not be able to rewrite it that way.
  The only snapshots written so far are the initial ones of the device that
  created the club, which has `rw` on every scope.

### 7. Periodic snapshots

- **Who:** every device that may author a snapshot (section 6), only while it
  is not blocked after a restore, its ACL chain is unambiguous, the scope's
  starting state is present and no stream of that scope is `waiting` or
  `quarantined` on it (a snapshot would otherwise freeze an incomplete
  state).
- **When:** after a sync run, per scope, if since the newest valid snapshot of
  that scope in the folder (from any admin) either more than 1,000 segments
  were accepted (sum over streams of position minus snapshot frontier), or at
  least 30 days passed (by the snapshot's HLC) and at least one segment was
  accepted since. A purge applied on the device (written there or received)
  also triggers a snapshot of the scope in the next sync run, so the
  retention period of section 8 starts as early as possible and every active
  admin has a snapshot without the erased values (section 8 keeps the newest
  snapshot of each active author).
- **Replacement after an ACL change.** A snapshot becomes invalid when its
  author loses `rw` on `admin` or on the scope; by §17.3 that only happens by
  revoking the author. The admin action that revokes a device which authored
  a valid snapshot in the folder therefore writes, right after the new ACL
  version, a new snapshot of every scope the revoking device may author
  (section 6), from its verified local state and naming the new ACL version.
  A revocation is never delayed for this: if the revoking device cannot
  author a snapshot of a scope, the revocation goes ahead and the dialog names
  the scopes that need a snapshot from another admin. In addition, every
  device that may author a snapshot of a scope writes one in its next sync
  run when an ACL change made the newest usable valid snapshot of that scope
  invalid.
- **Concurrent admins:** two admins may write a snapshot of the same scope at
  the same time. Snapshot files are immutable and their names contain HLC and
  device id, so they never collide; both are valid. Counting from the newest
  snapshot of any admin keeps duplicates rare, and compaction (section 8)
  never relies on snapshots being in a total order.
- **Which snapshot to start from:** a joining or rebuilding device starts from
  the snapshot pinned by its checkpoint, otherwise from the oldest valid
  snapshot that is **usable**: for every stream of the scope, the segments
  after the snapshot's frontier are present without gap up to the newest one
  (or the frontier is at or beyond it). This keeps today's choice (oldest,
  most verifiable) and skips snapshots whose continuation was compacted.
- **Pinned snapshot compacted.** If the snapshot pinned by the enrollment
  checkpoint (or the segments a checkpoint without snapshot pins) no longer
  exist, the device falls back only to a valid, usable snapshot whose ACL
  version extends the checkpoint's ACL version and hash, and whose frontiers
  are at or beyond the checkpoint's frontiers for every stream; that is never
  an older state than the checkpoint (§13.1). The sync status says that the
  device started from a different snapshot than the pinned one. Without such
  a snapshot the device stays incomplete and says that a new invitation is
  needed. Keeping the snapshots of open invitations instead was rejected: a
  compacting admin cannot see which snapshot another admin's out-of-band
  checkpoint pins.
- **No usable valid snapshot.** A device that needs a base (joining, or
  rebuilding after a revocation or after compaction) and finds no usable
  valid snapshot waits: it keeps its data, outbox and history, marks the
  scope incomplete and shows "Snapshot eines Admins nötig" (translated with
  the UI) until an admin writes one. It discards nothing while waiting.

**Addendum (#522): streams held by a lost ACL branch.** The rule under "Who"
that no stream may be `waiting` or `quarantined` has one exception. After an
ACL fork was decided (§8.3), two kinds of segments written on the losing branch
stop a stream although the folder is complete, and they are not void
([ADR 0010](0010-own-stream-after-lost-acl-branch.md), section 1), so nothing
passes them over:

- segments of a device that only the losing branch admitted: the selected chain
  does not list it, so the segment is rejected and the stream quarantined, and
  there is no revocation with a cutoff that could end that;
- segments that name a version above the head, which only the losing branch
  has: the stream waits until the selected chain reaches that number
  (ADR 0010, section 3).

If every admin device sees such a stream, none writes a snapshot, and a device
that needs a base (last item above) waits for ever. Therefore such a stream
does not stop the periodic snapshot of its scope, nor the snapshot an approving
device writes to pin it (ADR 0010, section 4). All other conditions stay.

*When a stream counts as held by a lost branch.* The device reads the file
right after the last segment of the stream it verified once more; neither the
status nor its text decides. All of this must hold:

1. The file is a segment of this club with the device, scope and `seq` of its
   name, and its `prev` names the verified segment before it.
2. The device knows a version outside its chain with exactly the number the
   segment names, in which the stream's device is listed, has `rw` on the scope
   and the scope has the epoch of the header.
3. The segment is signed with the key that version lists for the device.
4. The selected chain does not judge the segment: the device is not in the
   head, or it is active there and the named version is above the head.

Anything else stops the snapshot as before: a gap or a file that cannot be read
now, a missing key, a newer schema, invalid content, a fork within the stream, a
revoked device, a floor not reached, a rebuild that is pending, a file by
somebody without the device's key, and a version above the head that no known
lost version explains (it may be one of the selected chain that has not arrived).

*Why this is safe.*

- **Nothing of the segment gets into the snapshot.** A stream's position is its
  last segment that counts, and the snapshot's frontier is that position. The
  state holds exactly what the frontiers name. A device starting from the
  snapshot reads every stream on from there and meets the same segment with the
  same verdict.
- **No valid segment is left out.** If the selected chain later reaches the
  named version and the segment counts there, it lies after the frontier and is
  applied by everybody, as after any snapshot. The exception never moves a
  position.
- **No right is derived from the lost branch.** Its versions only tell that a
  file which does not count is no sign of an incomplete folder. Without the
  signature of a device a lost version lists, there is no exception: somebody
  who can only write to the folder cannot produce one.
- **Compaction (section 8) does not use the exception.** It runs only while no
  stream is `waiting` or `quarantined`, whatever holds it.

**Limit:** a device knows versions above its head only from a branch it had
followed itself; of a fork that was already decided when it first saw it, it
keeps one version per number of its own chain (§8.3). An admin device that never
followed the losing branch therefore still writes no snapshot while a stream
waits for a version above the head. Another admin device that did follow it
writes one, and the recovery kit ends the wait for all by extending the
selected chain (ADR 0010, section 3).

### 8. Compaction

Compaction deletes files from the folder; it is the only way erased values
leave it. An admin device compacts a scope only if all of these hold; at the
first check that fails it stops and deletes nothing:

1. The device may author snapshots of the scope (section 6) and meets the
   conditions of section 7 (no stream `waiting` or `quarantined`, without the
   exception of the addendum there, no restore block, unambiguous ACL).
2. **Compaction base C:** the newest valid snapshot of the scope that is at
   least 90 days old, read back from the folder (not taken from local state)
   and **fully verified**: all checks of §15.1, and a replay check. The age
   of a snapshot is the smaller of the time since its HLC and the time since
   the compacting device first saw the file in the folder (recorded locally
   when it is first listed), so a snapshot with a back-dated HLC is not old
   enough. For the replay check the device takes as replay base S0 the oldest
   retained usable snapshot other than C that C covers
   (`S0.frontier[d] ≤ C.frontier[d]` for every stream `d`); if there is none,
   it stops. It loads S0 into a scratch database held in memory, replays the
   retained segments after S0's frontiers up to C's frontiers and compares
   rows, values, purges and field clocks with C. Any difference, missing
   segment or verification error stops compaction and shows a security
   warning on admin devices.
   **Normalized comparison.** Ops whose referenced row is missing go to
   `pending` (§13.3), and a referenced row often lives in another scope
   (`members` in `members.core` for `members.contact`, `members.bank`,
   finance and inventory). Whether a change of C appears as a table row or in
   `pending` therefore depends on the `members.core` state of C's author,
   not on the scope's history, and a literal comparison would report false
   differences. The comparison is therefore made on a normalized state: C
   and the replay are each built in an in-memory scratch database with
   foreign key enforcement off (`PRAGMA foreign_keys = OFF`), so no op waits
   for a referenced row. Building C loads its rows and then applies the ops
   of its `pending` part by the normal field rules (§14.1, absorbing purges);
   the replay does the same with S0 and then applies the segments. Because
   the field rules do not depend on the order of application, the two
   databases are equal for an honestly derived C, whatever was pending
   where. Rows, values, purge marks and field clocks are compared on these
   two databases; `pending` is not compared on its own. Changes that still
   wait in either database after that (a purge or a partial update of a row
   that never arrived) are compared as a set, so C cannot carry an invented
   waiting change that a joining device would apply later.
   **Scratch databases stay in memory.** They hold decrypted member and bank
   data, so each is opened only as `:memory:`, never with a file path or a
   URI that names a file, and with `PRAGMA temp_store = MEMORY` set before
   the first statement, so SQLite writes no temporary files for sorts,
   indexes or large transactions. Their empty schema is copied in memory from
   a template the migrations fill once per process; the template never holds
   data of a comparison. They are closed right after the
   comparison, also when it fails. Neither their contents nor the values of
   a difference are logged; the security warning names table, primary key
   and column only.
3. Every valid snapshot of the scope newer than C can be verified (none is
   waiting for a key, an ACL version or an app update). Snapshots rejected as
   invalid (§15.1) are ignored.
4. C's frontiers do not exceed any revoked device's cutoff, and C names an
   ACL version that includes every revocation known to the device.

Then the device computes what it may delete:

- **Kept snapshots:** C, every valid snapshot newer than C, and for every
  active admin device other than C's author its newest valid snapshot of the
  scope. The last rule keeps a valid base when C's author is revoked later
  and C becomes invalid (section 7, "Replacement after an ACL change", is the
  first line of defence; this is the second).
- **Stale kept snapshots are named.** A snapshot kept only by the last rule
  (it is neither C nor newer than C) whose HLC is older than the newest purge
  that C covers (the newest purge mark in C) pins `L[d]` below segments that
  still hold the erased values. Purges after C are not counted: their
  segments are above C's frontiers and stay in the folder anyway until a
  later compaction. Whenever compaction keeps such a snapshot, the sync status on admin
  devices names its author device and the snapshot's date, says that erased
  values stay in the folder until that device writes a newer snapshot, and
  recommends syncing that device or revoking it. The notice stays until a
  later compaction no longer keeps such a snapshot.
- **Segments:** for each stream `d`, let `L[d]` be the smallest frontier of
  `d` in the kept snapshots (a missing frontier counts as 0). Segments of `d`
  with `seq ≤ L[d]` may be deleted. Every kept snapshot can therefore still
  be continued, even when snapshots of two admins do not cover each other.
- **Snapshots:** a snapshot S of the scope that is not kept may be deleted if
  C covers it: `C.frontier[d] ≥ S.frontier[d]` for every stream. Snapshots
  that C does not cover stay until a later compaction.
- Nothing else is ever deleted by compaction: not `club.json`, `acl/`,
  `keys/`, `requests/`, `invites/`, not C, not segments above `L[d]`, and not
  files whose names do not match §6.

Keeping the newest snapshot of every other active author was chosen over
blocking compaction until two admins have snapshots at or beyond `L`: it
works in clubs with a single admin device, where the alternative would never
compact and erased values would never leave the folder. Its cost is that
compaction of a stream stops at the oldest kept snapshot; since every admin
device writes a snapshot after applying a purge (section 7), erased values
still leave the folder once each active admin device has synced, and an
admin device that never syncs again should be revoked anyway. Because such a
device would otherwise keep erased values in the folder indefinitely and
unnoticed, admin devices name it in the sync status with the date of its
snapshot and recommend syncing or revoking it (rule "Stale kept snapshots
are named" above).

Order of the steps:

1. Check the conditions above.
2. List the folder again and recompute `L` and the snapshots to delete; if a
   new snapshot or a changed file appeared since step 1, start over once,
   then give up until the next sync run.
3. Delete the snapshots that may be deleted (covered by C and not kept).
4. Delete the segments, per stream from the lowest `seq` upwards.
5. Record locally which files were deleted (for the sync status view).

An interruption after any step leaves a consistent folder: the kept snapshots
and all segments after `L[d]` are still there, and the remaining older
segments or snapshots are deleted by the next run. A failed `Delete` stops
the run; nothing is re-created.

The retention period is 90 days and not configurable in this version: a
shorter period strands devices that are offline for a holiday or a season.
Erased values therefore leave the folder about 90 days after the erasure,
provided an admin device syncs (snapshot right after the purge, compaction
90 days later). Versions and the trash of the cloud storage are outside the
app (§15.3).

**Addendum (#915, 2026-12-31): values filled in locally.** Condition 2 asks
for equal values, but some ops create a row without `created_at`. Each device
then fills in its own time by the SQL default, without a field clock. The
literal comparison reported nearly every honest snapshot with such a row, also
on joining and on a rebuild ([ADR 0005](0005-enrollment-checkpoint.md),
section 6), which use the same comparison.

- **Decision.** The value of a column whose SQL default is not constant (only
  `created_at` today) does not count if neither C nor the replay has a field
  clock for it. All else is compared as before: a clock on one side only,
  values with a clock, values of columns with a constant default, rows and
  purge marks (§15.1).
- **Why this is safe.** Only the author of a snapshot can assert such a time,
  and it needs `rw` on the scope (section 6), so it could write the same value,
  with a clock, by an ordinary op. No rule of sync, erasure or permissions
  depends on the value of `created_at`.
- **Rejected: sending `created_at` with every insert.** Existing segments and
  older apps would still fail the comparison.
- No format and no schema version changes. A device whose app lacks this
  addendum still refuses such snapshots.

### 9. Devices offline for longer than the retention period

- A device treats a missing segment as compacted only if a valid, usable
  snapshot of the scope exists that is at least 90 days old by its HLC and
  whose frontier for that stream is at or beyond the missing `seq`. (The
  first-seen time of section 8 does not help here, because a returning device
  sees every file for the first time.) Later segments of the same stream
  alone are not enough: they also appear when a file is still being synced or
  was deleted by someone with write access to the folder. Every other gap is
  an ordinary gap (§13.1): the stream waits. A compaction leaves such a
  snapshot (its base C). If C later became invalid and only a younger
  replacement exists (section 7), the stream waits until that snapshot is 90
  days old. Meanwhile the sync status shows the stream as "waiting for a base
  snapshot" (German "wartet auf Basis-Snapshot") with the date the snapshot
  becomes usable, not as an ordinary gap, so the user does not look for a
  missing file. The device keeps working on its other streams and keeps its
  unsent changes.
- It then rebuilds the scope from the usable snapshot (as `rebuild` does after
  a revocation today): it resets the scope's derived state, loads and verifies
  the snapshot, re-applies its own changes from `sync_history` and
  `sync_outbox`, and replays the other streams after the snapshot's
  frontiers. `members.core` is referenced by every scope, so rebuilding it
  rebuilds all readable scopes.
- **Unsent changes are kept.** Changes in its outbox and segments it wrote but
  has not uploaded yet are uploaded as usual with their original HLC. They
  win or lose by the normal field rule against what happened meanwhile; edits
  to erased rows are ignored everywhere (absorbing purge).
- The snapshot's content cannot be verified against the compacted segments.
  The device accepts it under the trust assumption of §15.1 (next section);
  the sync status shows that the scope was rebuilt from a snapshot by the
  named admin device, lists the snapshot's purge marks and, on admin
  devices, warns about every mark the device did not hold before the
  rebuild, whatever its clock, compared with the copy recorded before the
  rebuild and failing closed if that copy is unknown (section 2.1, "Purge
  marks taken over from a snapshot").

### 10. Trust assumption after compaction

§15.1 already says that a snapshot whose segments were compacted cannot be
verified independently, and that a device trusts its signing admin or stays
incomplete. This ADR keeps that rule and narrows the trust:

- Only an admin with `rw` on the scope can author a snapshot (section 6). Such
  a device can already write any value into that scope with ordinary ops,
  and it can already erase rows of the allowlist with purge ops (section
  2.1). A snapshot does not widen that: its purge marks are bound to the same
  allowlist, so it cannot erase what a purge op could not. What it can assert
  beyond ordinary ops are field clocks and authors (`device_id`) of compacted
  history, and which purges took place. These are accepted residual risks,
  named in §21; the asserted purges are listed and warned about like purge
  ops (section 2.1, "Purge marks taken over from a snapshot").
- The power to erase is itself a risk: an authorized or compromised admin
  device with `rw` on a member scope can erase members, also active ones,
  and the loss survives a backup restore (section 5). It is limited by the
  allowlist (finance records can never be purged), the requirement of `rw`
  on `admin`, the app role ADMIN on honest devices, the signed segments that
  name the author of every purge, and the warning of section 2.1; the user
  guide tells clubs to give admin rights to few, trusted devices. §21 names
  it.
- An honest admin compacts only on a snapshot it verified by replay (section
  8, condition 2), so a forged snapshot of another admin cannot become the
  base of a compaction by honest devices.
- A device that does not accept the trust assumption has no alternative once
  the segments are gone; joining or returning devices therefore always accept
  it for snapshots by authorized admins. The user guide for collaboration
  states this.

### Changes to other documents

`docs/sync-protocol.md` is changed in the same pull request: §15.1 to §15.3
take the rules above, §8.4 lists the purge markers among the carried-over
state, §10 and §16 point to the purge rules and the planned schema version,
§13.2 gets the purge validity check, §20 notes the purge markers in the field
clocks and the first-seen times of snapshots, and §21 names the residual
risks of compacted history and of purges by authorized or compromised
writers.

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| Purge as an ordinary last-writer-wins write of `NULL` | A later or concurrent edit from an offline device would bring the value back; erasure would depend on arrival order. |
| Delete the rows physically instead of keeping id, tombstone and clocks | Older ops would re-insert the row as new; foreign keys of finance records would break. |
| Purge every row that references M on every device automatically (derived purge across scopes) | A device with `rw` on `members.core` only could then erase IBANs in `members.bank`, which its role may not write. Cross-scope effects stay explicit, signed ops. |
| Erase finance records too, or blank the names in them | Contradicts the retention duties (§ 147 AO, § 50 EStDV); the club needs these records for its accounts and tax audits. |
| Automatic erasure after a period following the exit | The club decides on retention and erasure; the app never deletes data by itself (project rule). |
| Re-encrypt the folder with new keys instead of compaction | Old segments would still exist under the old keys, which every former reader still has; only deleting the files removes the values. |
| Compaction by one designated admin only, or with a lock file | A folder has no reliable locking, and a single designated device stalls when it is offline. The `L[d]` rule makes concurrent compactions safe instead. |
| Snapshots by any device that can read the scope (as before) | After compaction a reader could rewrite a scope it may not write. |
| Shorter or configurable retention period | Strands devices offline for a season; can be revisited with real usage data. |
| Receiver rejects a member purge unless M had an exit date or tombstone in its applied state | Validity would depend on the order in which a device applied other streams and break convergence; a malicious writer sets the exit date first anyway. Replaced by a warning that never changes what is applied (section 2.1). |
| Compact only when two admins have snapshots at or beyond `L` | Clubs with one admin device could never compact. Keeping each active author's newest snapshot gives the fallback without blocking (section 8). |
| Regenerate not yet uploaded segments in `sync_uploads` after a purge | §11.3 requires retries with identical bytes; a rewritten file would fork the device's own hash chain. |

## Consequences

**Positive**

- A former member's personal data can be erased on every device and, after
  the retention period, from the shared folder, while finance records stay
  as the law requires.
- Erasure converges regardless of arrival order, offline devices, restores
  and snapshots, because the purge is absorbing and recorded in field clocks
  and snapshots.
- The folder stops growing without bound; new devices join from a recent
  snapshot.

**Negative / risks**

- Erasure is not immediate in the folder: segments with the values stay up to
  about 90 days after the next snapshot, readable for every device that holds
  the scope keys (including revoked devices of that period). Cloud trash,
  versions, backups and devices with an old app keep data longer; the dialog
  and the user guide say so.
- Erasure is irreversible. A mistaken confirmation cannot be undone; the
  safeguards are the precondition, the ADMIN role and the typed name. A
  compromised or malicious admin device with `rw` on a member scope can erase
  members on every updated device, and restoring a backup does not bring them
  back; only the backup file itself still holds the values. The allowlist
  keeps finance records out of reach, and the signed segments name the
  author.
- Compaction keeps the newest snapshot of every active admin author, so an
  admin device that rarely syncs slows down compaction of the scope; admin
  devices name it in the sync status when it keeps erased values in the
  folder.
- After compaction, the history before the base snapshot can no longer be
  verified or shown in detail; devices must trust authorized admins for it.
- New code paths that delete data: purge apply, history scrubbing, restore
  carry-over and compaction. Each needs tests of its error paths, and the
  implementation needs the `security-reviewer`.
- A schema version step: devices must be updated to receive changes from
  updated devices.

## Implementation order

1. **Purge ops apply:** op validation including the receiver rules of section
   2.1, absorbing application with field clock markers (migration),
   erased values, scrubbing of all local traces, snapshot format with purges,
   schema version, restore carry-over, purge list and warning in the sync
   status. Requirements for this issue:
   - The allowlist is a fixed constant per schema version: the `(table,
     scope)` pairs of section 3, written out in the code, with only `["*"]`
     admitted. It is not built from `db.SyncedTables` or from the tables of a
     scope, so a table added to a scope later is not included implicitly.
   - Tests show that a purge op on any synced table outside the list, in
     particular every finance and SEPA table, `finance_transaction_bank`
     and `donors`, and a purge op with a list of columns, make the segment
     rejected and the stream quarantined; the same for a snapshot whose
     purge marks break these rules.
   - A test assigns every table of `db.SyncedTables` either to the list or
     to an explicit "not erased" list, so a new synced table fails it until
     someone decides (on the list with a new schema version, or not erased
     with a reason, §15.3).
   - Tests show the warning for a purge of a non-member table (for example
     `member_bank_details`) of a member who has not left.
   - Tests show that a device adopting a snapshot without full replay (a
     join, and a rebuild after a revocation) lists every purge mark of the
     snapshot in the sync status with table, snapshot author, mark clock and
     member; that an admin device rebuilding from a snapshot warns about a
     mark it did not hold whose clock is newer than its last verified state
     of the scope, and about one with an older clock; and that it does not
     warn about marks it already held (section 2.1, "Purge marks taken over
     from a snapshot").
   - The rebuild path is covered: the set of purge marks and the last
     verified state are recorded before the rebuild resets the scope, and the
     comparison uses that copy, so a test whose rebuild drops or replaces
     the local marks still warns about every new mark. A test without a
     recorded copy (missing or unreadable) shows that every mark of the
     snapshot is warned about (fail closed).
   - Tests show that for a mark on a table other than `members` (for example
     `member_bank_details`) the member is resolved from the local
     `members.core` state after adoption, and that a mark whose member is
     not known there is listed as such and warned about on admin devices.
2. **Erase a member, server and UI:** precondition, dialog, purge ops per the
   table in section 3, "erasure incomplete" list, user guide (including the
   note on who should hold admin rights).
3. **Periodic snapshots:** triggers, author rule, replacement snapshot on
   revocation, choice of the usable snapshot, fallback for a compacted
   checkpoint snapshot, waiting without a usable snapshot.
4. **Compaction (issue #341):** age with first-seen time, verification by
   replay, kept snapshots and `L[d]` rule, deletion order; detection of
   compaction by returning devices and rebuild. Its acceptance criteria follow
   this ADR where the issue differs (it deletes covered snapshots too) and add
   one: after compaction, the author of the base C is revoked; a new device
   still joins from the replacement snapshot or a kept snapshot of another
   admin, and without any usable valid snapshot it waits and discards
   nothing. Further acceptance criteria:
   - The replay comparison runs on the normalized state of section 8,
     condition 2. A test for a scope other than `members.core` (for example
     `members.bank`) builds a C whose author held some changes in `pending`
     because the referenced member row was missing, while the replay applies
     them as table rows (and the reverse); the comparison reports no
     difference. A changed value, clock or purge mark in such a C is still
     reported and stops compaction.
   - When compaction keeps a snapshot only as the newest of its author and
     that snapshot is older than the newest purge that C covers (the newest
     purge mark in C), the sync status on admin devices names the author
     device with the snapshot's date and recommends syncing or revoking it
     (section 8, "Stale kept snapshots are named"); a test covers it, covers
     that a purge newer than C alone does not trigger the notice, and covers
     that the notice disappears once that device has written a newer
     snapshot.
   - The scratch databases of the replay comparison are opened only as
     `:memory:` with `PRAGMA temp_store = MEMORY`, never with a file path,
     are closed after the comparison (also when it fails), and their
     contents and the values of a difference are never logged (section 8,
     condition 2). A test checks that no file is created in the database
     directory or the temp directory during a comparison and that the
     warning of a difference carries no value; the parts a test cannot
     observe (the open string, `temp_store`, no logging) are a review
     criterion of the pull request for the security-reviewer.

## Hard limits

- **User data belongs to the user.** Erasure happens only on a confirmed
  action of the club; nothing is deleted automatically, and nothing leaves
  the devices except the encrypted, signed segments and snapshots as before.
  Scratch databases for verification are held in memory (`:memory:`,
  `temp_store = MEMORY`), never written next to the database, into the temp
  directory or into the folder, and never logged.
- **Security first.** Purges and snapshots are verified like every other
  file; compaction stops at the first failed check and never deletes what it
  has not verified to be covered.
- **No new network traffic, no cost.** Everything runs through the existing
  transports; no service, dependency or account is added.
