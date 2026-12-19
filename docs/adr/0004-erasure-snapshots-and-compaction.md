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
2. **Explicit confirmation:** only the app role ADMIN can start it. A dialog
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
   `rw` on such a scope lists them under "erasure incomplete" (member erased,
   rows of this scope still hold values) and completes them on a confirmation
   by its user (§14.3 applies in the same way as for orphaned rows).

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
  `deleted_at`; such an op is invalid.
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
  also marks the row. From then on every op that sets a purged column (or any
  column of a row marked by `["*"]`) is ignored for that column, whatever its
  clock, and the row's `deleted_at` stays at the value of the newest `["*"]`
  purge op of the row, so the row can never be restored. The field clock of a
  purged column is the clock of the newest purge op that covers it. Ignored
  values are not stored anywhere.
- The result is independent of arrival order: an older or concurrent edit
  that arrives before the purge is overwritten by it; one that arrives after
  it is ignored. Every device ends with the same values and clocks, which
  keeps convergence and the snapshot comparison of §15.1 intact.
- A purge op needs `rw` on the scope of its table, checked like any op
  (§13.2). Within one segment it is applied like any other op.

**Local traces.** In the same transaction in which a purge is applied
(locally or from a segment), the device replaces the values of the purged
columns of that row with the erased value in `sync_history`, `sync_outbox`
and `sync_pending`, and every later op it records there for a purged column
is recorded with the erased value. `audit_log` holds only ids and needs no
change. The database connection runs with `PRAGMA secure_delete = ON`, and
after the transaction the device runs `PRAGMA wal_checkpoint(TRUNCATE)`, so
the old values are not left in free pages or in the WAL file.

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
| `members.core` | `members` (`id` = M) | `number`, `first_name`, `last_name`, `birthday`, `gender`, `entry_date`, `exit_date`, `comment` | `id` |
| `members.core` | `member_roles`, `member_groups`, `member_sections` (`member_id` = M) | – (key only; the purge freezes the tombstone) | keys |
| `members.core` | `member_honors` (`member_id` = M) | `kind`, `milestone`, `title`, `honor_date`, `note` | `id`, `member_id` |
| `members.core` | `member_membership` (`member_id` = M) | `years_adjust` | `member_id` |
| `members.core` | `member_qualifications` (`member_id` = M) | `issued_date`, `expiry_date`, `note` | `id`, `member_id`, `type_id` |
| `members.core` | `household_members` (`member_id` = M) | – (key and foreign key only) | `member_id`, `household_id` |
| `members.core` | `event_attendance` (`member_id` = M) | `status` | keys |
| `members.contact` | `member_contacts` (`member_id` = M) | `email`, `phone`, `phone_mobile`, `street`, `postal_code`, `city`, `state` | `member_id` |
| `members.contact` | `member_guardians` (`member_id` = M, and `guardian_member_id` = M) | `name`, `relation`, `email`, `phone` | `id`, `member_id`, `guardian_member_id` |
| `members.bank` | `member_bank_details` (`member_id` = M) | `account_holder`, `iban`, `bic`, `bank_name`, `sepa_mandate_date` | `member_id` |
| `members.bank` | `member_sepa_mandates` (`member_id` = M) | `mandate_reference` | `member_id` |
| `inventory` | `inventory_loans` (`member_id` = M) | `loaned_at`, `due_date`, `returned_at`, `notes` | `id`, `item_id`, `member_id` |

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
- **SEPA mandate:** if M's last direct debit is less than 14 months old, the
  dialog warns that the SEPA rules require keeping the mandate that long; it
  does not block.
- **Club data that mentions M:** `households.name` (the payer reference is
  already cleared when M is deleted), `tasks.assignee_member_id` and
  `tasks.linked_member_id`, `event_audiences.target_id` (ids only), and free
  text anywhere (task and event descriptions, finance descriptions, comments
  of other members, `inventory_maintenance.performed_by`). The app cannot
  find a name in free text; the dialog says so.
- `donors` are not members and are out of scope.

A later migration that adds a column with personal data to one of the erased
tables is covered by `["*"]` automatically; a new table that holds personal
data of a member MUST be added to this list in the same pull request (a
follow-up ADR or an amendment of this section), or the pull request explains
why it is not erased (`docs/sync-protocol.md` §15.3).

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
  `sync_pending`), in the same step as the other carried-over marks. If that
  fails, the restore is refused and nothing changes. This holds in local mode
  without a club as well, because the store records field clocks there too.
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
  (`purge: ["*"]` or the list of columns) so that a device starting from the
  snapshot keeps the absorbing rule for older ops that arrive later. The
  `pending` part holds the scrubbed values.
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
  accepted since. A purge applied on the device also triggers a snapshot of
  the scope in the next sync run, so the retention period of section 8 starts
  as early as possible.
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

### 8. Compaction

Compaction deletes files from the folder; it is the only way erased values
leave it. An admin device compacts a scope only if all of these hold; at the
first check that fails it stops and deletes nothing:

1. The device may author snapshots of the scope (section 6) and meets the
   conditions of section 7 (no stream `waiting` or `quarantined`, no restore
   block, unambiguous ACL).
2. **Compaction base C:** the newest valid snapshot of the scope that is at
   least 90 days old by its HLC, read back from the folder (not taken from
   local state) and **fully verified**: all checks of §15.1, and a replay
   check. The device loads the oldest retained usable snapshot into a scratch
   database held in memory, replays the retained segments up to C's
   frontiers and compares rows, values, purges and field clocks with C. Any
   difference, missing segment or verification error stops compaction and
   shows a security warning on admin devices.
3. Every valid snapshot of the scope newer than C can be verified (none is
   waiting for a key, an ACL version or an app update). Snapshots rejected as
   invalid (§15.1) are ignored.
4. C's frontiers do not exceed any revoked device's cutoff, and C names an
   ACL version that includes every revocation known to the device.

Then the device computes what it may delete:

- **Segments:** for each stream `d`, let `L[d]` be the smallest frontier of
  `d` in C and in every valid snapshot newer than C (a missing frontier
  counts as 0). Segments of `d` with `seq ≤ L[d]` may be deleted. Every
  retained snapshot can therefore still be continued, even when snapshots of
  two admins do not cover each other.
- **Snapshots:** a snapshot S of the scope older than C may be deleted if C
  covers it: `C.frontier[d] ≥ S.frontier[d]` for every stream. Snapshots
  that C does not cover stay until a later compaction.
- Nothing else is ever deleted by compaction: not `club.json`, `acl/`,
  `keys/`, `requests/`, `invites/`, not C, not segments above `L[d]`, and not
  files whose names do not match §6.

Order of the steps:

1. Check the conditions above.
2. List the folder again and recompute `L` and the snapshots to delete; if a
   new snapshot or a changed file appeared since step 1, start over once,
   then give up until the next sync run.
3. Delete the covered older snapshots.
4. Delete the segments, per stream from the lowest `seq` upwards.
5. Record locally which files were deleted (for the sync status view).

An interruption after any step leaves a consistent folder: C and all segments
after `L[d]` are still there, and the remaining older segments or snapshots
are deleted by the next run. A failed `Delete` stops the run; nothing is
re-created.

The retention period is 90 days and not configurable in this version: a
shorter period strands devices that are offline for a holiday or a season.
Erased values therefore leave the folder about 90 days after the erasure,
provided an admin device syncs (snapshot right after the purge, compaction
90 days later). Versions and the trash of the cloud storage are outside the
app (§15.3).

### 9. Devices offline for longer than the retention period

- A device notices compaction when the next segment it needs in a stream is
  missing while later segments of that stream or a usable snapshot whose
  frontier is at or beyond the missing `seq` exist. A gap without such a
  snapshot is an ordinary gap (§13.1): the stream waits.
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
  named admin device.

### 10. Trust assumption after compaction

§15.1 already says that a snapshot whose segments were compacted cannot be
verified independently, and that a device trusts its signing admin or stays
incomplete. This ADR keeps that rule and narrows the trust:

- Only an admin with `rw` on the scope can author a snapshot (section 6). Such
  a device can already write any value into that scope with ordinary ops, so
  a snapshot gives it no new power over the values. What it can assert beyond
  that are field clocks and authors (`device_id`) of compacted history, and
  which purges took place. These are accepted residual risks, named in §21.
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
§20 notes the purge markers in the field clocks, and §21 names the residual
risk of compacted history.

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
  safeguards are the precondition, the ADMIN role and the typed name.
- After compaction, the history before the base snapshot can no longer be
  verified or shown in detail; devices must trust authorized admins for it.
- New code paths that delete data: purge apply, history scrubbing, restore
  carry-over and compaction. Each needs tests of its error paths, and the
  implementation needs the `security-reviewer`.
- A schema version step: devices must be updated to receive changes from
  updated devices.

## Implementation order

1. **Purge ops apply:** op validation, absorbing application with field clock
   markers, erased values, scrubbing of local traces, snapshot format with
   purges, schema version, restore carry-over.
2. **Erase a member, server and UI:** precondition, dialog, purge ops per the
   table in section 3, "erasure incomplete" list, user guide.
3. **Periodic snapshots:** triggers, author rule, choice of the usable
   snapshot.
4. **Compaction:** verification by replay, `L[d]` rule, deletion order;
   detection of compaction by returning devices and rebuild.

## Hard limits

- **User data belongs to the user.** Erasure happens only on a confirmed
  action of the club; nothing is deleted automatically, and nothing leaves
  the devices except the encrypted, signed segments and snapshots as before.
  Scratch databases for verification are held in memory, never written next
  to the database or into the folder.
- **Security first.** Purges and snapshots are verified like every other
  file; compaction stops at the first failed check and never deletes what it
  has not verified to be covered.
- **No new network traffic, no cost.** Everything runs through the existing
  transports; no service, dependency or account is added.
