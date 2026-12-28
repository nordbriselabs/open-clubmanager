# ADR 0009: Decision of an ACL fork and skipped key epochs

- **Status:** Accepted
- **Date:** 2026-12-22
- **Issue:** #497
- **Refines:** §8.3 and §9 of the
  [sync protocol specification](../sync-protocol.md) (protocol version 1)
- **Builds on:** [ADR 0005](0005-enrollment-checkpoint.md)
- **Extended by:** [ADR 0012](0012-new-epoch-when-a-key-is-with-a-non-reader.md)
  (another reason for a new epoch)

## Context

Since #497 devices stop at two competing versions of the access list (ACL)
until the root key, which is in the recovery kit, extends one of them. Two
questions were open:

1. **The kit was used on several branches**, for example on two devices that
   did not see each other's files yet. The specification had no rule.
2. **Key files of a branch that lost.** A revocation starts a new epoch of
   every scope the device could read and writes `keys/<scope>/<epoch>/…`
   before the ACL version. If the root key then chooses the other branch, those
   files stay, because key files are never deleted or replaced. Repeating the
   revocation needed the same paths. The app skipped the existing files and
   still published a version committing to its own new key, which nobody else
   had. `key_checks` never changes afterwards, so the scope key was lost for
   good and no device could admit a reader any more.

## Decision

### 1. The highest root-signed version decides

At a fork the chain continues with the branch whose descendants hold the
root-signed version with the highest version number. With equal numbers the
fork stays open until the root key signs a higher version. A root-signed
version that is itself one of the competing versions decides nothing.

Only the root key can change such a decision, the result does not depend on
the order in which files arrive, and no new field or format is needed. A use of
the kit that did not know about another one can still outweigh it if its branch
is longer; devices that change the branch record this and report it in the
status.

### 2. A new epoch is the first one without any file

- The new **current epoch** of a scope is the first epoch after the current one
  for which the folder holds no file at all, always with a new key. The key of
  a lost branch is never used as the current one: devices of that branch may
  have it.
- Exception: files that are byte for byte this device's own, of an attempt that
  never became an ACL version, are used again if all their recipients still get
  the key. [ADR 0011](0011-new-epoch-when-a-device-gains-write-rights.md),
  section 2, narrows this exception, and so does section 5: the attempt must not
  have left out a device that gets the key now (#765).
- Every **skipped epoch** gets an entry in `key_checks`: for the key of the lost
  branch if the device has it and a known version of that branch commits to it,
  else for one it has from an aborted attempt or creates. Free paths under the epoch are
  written, occupied ones left alone; one that cannot be written is left out (addendum
  below). Section 5 limits who gets the key of a lost branch. No version of the
  chosen chain has a skipped epoch as its current one, so nothing that counts
  there is ever encrypted with its key, and a device without that key can still
  admit readers.
- The exact text of every file of the current epoch is stored locally before it
  is written, and read back directly before the ACL version is published. If
  one differs or is missing, nothing is published, and the device remembers
  that the epoch is used; the next attempt takes the next free one. That also
  holds if the folder shows no file there, for example because a directory has
  the name of a key file.
- A drafted key is removed only once the accepted ACL commits to it. If the
  role of the device may read the scope, the key is stored as an accepted one
  first. Otherwise it is deleted: a device keeps only the keys its role allows.
  Section 5 names an exception for the key of a lost branch.
  Nothing is lost, because the files of all readers and of the root key were
  read back before the version was published.
- At most 64 epochs are skipped at once. Beyond that the change fails and
  nothing is published.

§8.2 rule 4 already allows epochs to grow by more than one, so older app
versions accept these ACL versions.

**Addendum (#626): something else in place of the epoch's directory.** A file or
a link named `keys/<S>/<e>` stopped every removal, because either the files of
the skipped epoch or those of the new one could not be written.

- Such an epoch counts as occupied, also with a link that leads to a directory:
  whoever placed it can change where it leads. Nothing is removed or replaced.
- Files of a **skipped** epoch that cannot be written are left out, whatever the
  error, in the version that skips it and for every later reader
  ([ADR 0012](0012-new-epoch-when-a-key-is-with-a-non-reader.md), section 3).
  Nobody needs that key. Reading a blocked path is like a missing file, so
  leaving a file out stops no other device.
- The **new current** epoch stays strict: all its files are written and read
  back, and its name is checked once more before publishing. A removal never
  goes on without the new epoch.
- Errors of the folder other than such an entry use up no epoch, or repeating
  would reach the limit of 64. Section 2 of
  [ADR 0011](0011-new-epoch-when-a-device-gains-write-rights.md) comes first: if
  a device gains rights, an attempt that left files is not used again.
- The file format and the rules for accepting an ACL version stay the same.

### 3. Data applied on a branch that lost (addendum, #513)

A device that changes the branch checks every applied segment and its base
snapshot again under the selected chain, and rebuilds the scopes concerned with
the procedure after a revocation (§8.3, "Data after a change of branch").

- The check reads the files again instead of recording the ACL version of each
  applied segment. It then also works for devices that changed the branch
  before this rule existed, and it covers the key and the purge rights.
- What cannot be checked counts as invalid for the state of the scope (it
  waits) but never lowers the position a rebuild has to reach. So a missing
  file can delay the rebuild, but cannot make the device drop data.
- Snapshots name the ACL version by number, which both branches have. They are
  judged by the segments they cover, not by a new header field, which older app
  versions would refuse.

### 4. A revocation with the kit is extended at once (addendum, #515)

A root-signed revocation is itself only one of the competing versions if the
revoked admin signs a competitor. By section 1 it then decides nothing, and
the club stops. So the kit signs a second version without changes directly
after it (§17.4). It uses the existing format, so older app versions accept it.

- If the second version fails, the revocation stays valid and repeating the
  call adds the missing version only.
- If the device sees another use of the kit on a competing branch, it writes
  nothing more and reports the fork: that use may be a revocation too, and
  dropping it must be a decision of the person. Only repeating a root-signed
  revocation when the device knew the other kit decision before, or naming the
  branch, is such a decision.
- It protects only where the second version is in the folder or already known.
  The removed person's access to the folder has to be withdrawn too.
- A concurrent change of an honest admin loses at once, is reported on that
  admin's device and has to be repeated.

### 5. The same epoch on both branches (addendum, #515)

Section 2 avoids epochs whose files the device **sees**. If the folder is
synced late, two admin devices can still start the same epoch. A test showed
the effect: of two key files with one name the cloud client keeps one, so after
the decision whole groups of devices, and the root key, have the key of the
wrong branch for good. They wait closed, and only joining again helped.

- A device that has the accepted key and knows a version naming another one for
  that epoch writes the key again as
  `keys/<scope>/<epoch>/<recipient>.<check>.age`. The name contains the key
  check, so copies of two branches never collide and no existing file is
  touched. Recipients check the key against the signed ACL.
- **`root` always gets a copy**, also while the fork is open. The kit can then
  decide also on a device whose key files are the wrong ones.
- **A device gets one only if the root key vouches for it:** the newest
  root-signed version of the accepted chain has the epoch, and both it and the
  newest accepted version let the device read the scope. A version signed by an
  admin device is not enough. Its author need not have the key, as `key_checks`
  is public, and can set off copies with a competing version of its own. Tests
  showed two attacks without this rule. A revoked admin hides its revocation
  from a device, signs a version with the same `key_checks` that keeps it
  active, and gets the new key. An admin gives itself a scope its role may not
  read and gets that key. A closed fork does not help: a competitor below an
  older root-signed version is decided at once.
- In the case this section is for, the kit decides the fork and its version
  vouches for all readers of the chosen branch. If the epoch started after the
  newest root-signed version, the devices wait until the kit is used once more
  on a device of the club.
- **What remains:** the rule trusts the root key's decision. A revoked admin
  that can delete files may hide its revocation from a device, let that device
  follow a version of its own, and then open a fork, so that somebody has to use
  the kit. If the person uses it on that device, it continues the branch of the
  revoked admin, who counts as a reader. In the same step the device writes a
  copy of the new key for it. **The revoked admin can then read at once what the
  club wrote since the revocation;** without the copy it would not get that key.
  The same holds for a reader an attacker added before the kit was used. A test
  shows this, and that the kit gives nothing away on the device that made the
  revocation. So the kit belongs on a device that made or knows the latest
  revocations, after a look at the list of devices (§17.5).
- The code cannot prevent this: the device does not know the withheld version.
  Leaving out the author of the version that started the epoch, or readers new
  since the version before it, does not help. An attacker first adds a second
  device of its own in another version, which looks like any honest admission.
- **It also happens on a device that knows the revocation**, if the person
  chooses the branch of the revoked admin there. That admin signs a version that
  names the new key, which is public in `key_checks`, and keeps itself active, and
  one more version with another key. A test shows that the device then writes it a
  copy; on the branch with the revocation it gets none.
  - Refusing a copy to every device that a lost version with the same key removed
    is no way out. The branches may have parted after the device rightfully got the
    key, and then it would be locked out; a test covers that case.
  - Looking only at lost versions that **start** the epoch is none either (read,
    not run). The revoked admin could sign one that removes everybody, and if a key
    file was replaced too, its rightful reader would never get a copy. The
    signed data does not tell which of two such versions is the honest one.
  - So the person has to choose a branch whose list of devices does not show the
    revoked one as active. After a wrong choice, revoking the device again starts
    a new epoch, which protects what is written from then on.
- Every member with the key writes the copies, not only admin devices: the
  author may be the lost or revoked one. The folder is listed again on every
  refresh while a competing version is known, so deleted copies come back. One
  copy that fails keeps no other from being written.
- **If no device and no root file has the key any more**, the data of that
  epoch cannot be read. Nobody can then admit a reader of the scope or recover
  on a new device either, since that needs the keys of all epochs used
  (`ErrMissingKey`). Only a device or a backup with the key helps.
- The file content is that of any key file, no signed format changes, and older
  app versions ignore the name. They stay where they were without this rule
  until they are updated.
- **Third key.** The device has room for two keys of an epoch. It used to
  overwrite a third one. Now it writes the one it gives up as its own copy
  first. If that fails, for example because somebody took the name, it changes
  nothing and reports a wrong key for this epoch only; everything else goes on.
- **Other keys in a backup (addendum, #771).** A restore let the keys and drafts
  of the replaced database overwrite those of the backup. A test showed the loss:
  the database file is replaced by an older copy from outside the app and follows
  one branch, then a backup from the other branch is restored. The key of the
  backup was gone, and with it the device's own changes written there, if the
  folder kept the file of the other branch.
  - Now the key that has to make room goes to a local table, `sync_spare_keys`.
    A copy in the folder as for a third key is not possible there: its name needs
    the key check, so the device's private key, and a restore must work without
    the folder.
  - The next refresh takes the key the accepted version commits to from there.
    The others stay, since moving them to the folder later would only add a step
    that can fail. Former drafts follow the rule for drafts without read access.
  - No file, signed format or other device is affected.
- **A drafted key of a lost version is never replaced.** If a known version
  outside the chain commits to the key a device drafted for an epoch, that epoch
  counts as used, even if somebody deleted its files from the folder. The next
  rotation skips it. Before, it drafted a new key for the same epoch and lost
  the old one if the device already held the key of yet another branch.
- **Drafts without read access.** Section 2 kept a draft of a branch that lost.
  If the device crashed after publishing, others may already have written with
  this key. So it is deleted as well once a known version of a lost branch
  commits to it, unless such a version let the device read the scope: then its
  own changes there may need it
  ([ADR 0010](0010-own-stream-after-lost-acl-branch.md)). A restore can bring
  such a draft back; the next refresh deletes it again. The exception also holds
  once the chosen branch skips the epoch and its `key_checks` name the key.
  Section 2 deleted the draft then, and with it maybe the only copy the device
  had. The key of an epoch the chosen branch uses is deleted as before.
- **Who gets the key of a lost branch.** Section 2 names this key for a skipped
  epoch and wrote its files for every reader of the new version. If the lost
  branch had removed a device that stays on the chosen one, the device could then
  read what others wrote on the lost branch after the removal; a test showed it.
  So a device gets the key only if **every known version outside the chain that
  names it** lets the device read the scope. `root` always gets it. This holds
  for the version that skips the epoch and for every later new reader.
  - Every version, not any one: a removed admin can sign a competitor with the
    same public `key_checks` that keeps itself active.
  - Nobody else needs it. What was written with it does not count on the chosen
    branch, and the authors send it again. For that they need the key only for
    their own segments, and they had it when they wrote them. Files already in
    the folder stay. If the root key chooses the other branch after all, its
    readers use those files. Copies as above are written only if a known version
    names **another** key for the epoch. If all branches name the same one, a
    reader whose key file was deleted and who has no own copy gets none: writing
    one then as well would hand the key to an admin that signed such a version
    itself.
  - **A key of a version nobody here knows.** The author may crash right after
    publishing, and the ACL file may vanish from the folder before its device
    reads it. The device then takes the drafted key for that of an aborted
    attempt; a test showed that it gave the key to the device the lost version
    had removed. So if no known version names a key the device had before, only
    `root` and the devices it already wrote that key for (`sync_key_recipients`,
    [ADR 0012](0012-new-epoch-when-a-key-is-with-a-non-reader.md)) get it when
    the epoch is skipped. If that left out a reader, the device gives the key to
    no later reader either. A key created for skipping the epoch still goes to
    everybody. Without a record, for example of an attempt by an older app
    version, only `root` and the device itself get the key. The device then
    stores itself as a recipient, also where it may not read the scope and
    writes no file for itself, before the version is published: a test showed
    that it otherwise gave the key to a reader it admitted later.
  - **What remains of this:** another device with the key does not know that it
    was kept back and gives it to a reader it admits later; so does the recovery
    kit.
  - **Which device kept a key back (addendum, #770).** A device takes itself for
    it if it is a recipient of the key in `sync_key_recipients` and a reader of the
    version that skipped the epoch is none. A test showed that a device admitted
    with the recovery kit, or allowed to read the scope with it, was taken for one
    as well: it stored itself for every key it got that way, and gave no later
    reader the key of a skipped epoch.
    - So a device that gets the key of a skipped epoch no longer stores itself, if
      it has no record of that key, did not sign the version that skipped the epoch,
      and no known version outside the chain names the key. It gives the key to later
      readers like every other device. With a record, or as the one that skipped the
      epoch, it may be the author, so it stores itself and goes on keeping the key
      back.
    - **The key also stays kept back in three cases where the device cannot tell:**
      - It used the kit before this rule: its rows look like those of an author.
      - It only passed the key on to a reader, then lost the right to read the scope
        and got it back with the kit: its record of that reader looks the same.
      - It skips the epoch with a key it only received from a version it does not
        know any more. That can only be a version it left before it stored such
        versions (`sync_acl_branches`): of a stored key alone it cannot tell whether
        it drafted it. While it knows the version, that one decides, and a device
        admitted later is no reader there either.
    - **Exception: the record is missing.** If a device drafted the key but has no
      record of it any more, only its signature shows that it kept the key back. If
      `root` signed the version that skipped the epoch, or another device did, there
      is none. If the device then gets the right to read the scope with the kit, it
      counts as one that only received the key and gives it to later readers.
    - **The reader left out lacks nothing that counts,** tests show: it does not
      wait, reads everything written on the chain and can admit readers. If an old
      app version needs the key, update the app on that device. A device that
      did not keep the key back can also hand it out, if it is the one that admits
      the reader.
  - **The attempt is not used again either (addendum, #765).** If all its
    recipients were still readers and its files unchanged, the epoch was not
    skipped but used with that key (section 2), and the device the lost version had
    removed got it as well; a test showed it. The author could not tell that device
    from one admitted since the attempt, for which
    [ADR 0011](0011-new-epoch-when-a-device-gains-write-rights.md) allows this.
    - So the device stores with the texts of an attempt the number and hash of the
      ACL version it follows (`sync_key_files.base_acl_version`, `base_acl_hash`).
      If a reader could already read the scope in that version and has no text,
      the attempt left it out, and the epoch is skipped as above. A reader that
      could not is new and gets the key.
    - An attempt used again counts from then on as one of the version it follows
      now. A device admitted in between may be the one it leaves out. To forget
      nobody left out before, it is used again only if each such device can still
      read the scope in the version followed now. That fails only after a change
      of branch.
    - Without a stored version, as in rows from before migration 59, or with one
      that is not known any more, the attempt is never used again. That costs at
      most one skipped epoch per attempt. A restore drops the texts of all attempts anyway.
  - **What remains:** a device admitted or removed later on the lost branch also
    counts as no reader there. If its key file is deleted from the folder *and* it
    lost its own copy, nobody writes the file again when an epoch is skipped. The
    file then has to come from the folder's bin or version history (ADR 0010,
    section 2). A lost version the author does not know cannot be considered.
  - App versions that need the keys of all epochs (see Consequences) have to be
    updated on a device left out here.
  - An admin device with an app version from before this rule goes on giving the
    key to every reader. The protection holds only once all admin devices are
    updated.

## Consequences

- A revocation can be repeated after any fork, and no existing key file is
  overwritten or deleted.
- A recipient of a foreign file under a skipped epoch has no key for it.
  Nothing that counts is encrypted with that key, so the device does not warn. App versions
  from before this decision show a lasting warning about a wrong key.
- Until an attempt is completed or repeated, an admin device whose role may not
  read a scope holds the drafted key of its unfinished rotation. No data is
  encrypted with it before the ACL version is published.
- An app version from before this decision needs the keys of all epochs to
  admit a reader. If it lacks the key of a skipped one, it has to be updated.
- Someone with write access to the folder can force skipped epochs, and with
  entries under more than 64 epochs, or one in place of `keys/<S>`, stop
  revocations until these are removed. Such a person can also delete the club's
  files. The device that should be removed goes on reading until then.
- A file that a cloud client replaces only **after** the ACL version was
  published is not detected by its author. Its recipient reports a wrong key.
- The check covers what the folder shows on this device. Files of another
  device that have not arrived yet can still collide, as with every file.
  Section 5 repairs that where a competing ACL version shows it. An attempt
  that never became a version leaves no such trace.

## Alternatives considered

| Alternative | Why not |
|---|---|
| Overwrite or delete the files of the lost branch | Files are written once (§6); cloud clients would bring back either version, and a device still on that branch would lose its key. |
| Use the lost branch's key again | Its readers may include the device now being revoked. |
| Put the ACL version or a random part into the key path | A new format that older devices cannot read. Section 5 adds such a name only next to the normal file. |
| Read the conflict copies of the cloud client (section 5) | Their names differ by client, and some never upload them. |
| Start another epoch when the kit decides (section 5) | Changes already written under the chosen branch's epoch would stay unreadable. |
| Copies for every reader of the accepted version, or for them once the fork is closed (section 5) | A revoked or limited admin can sign such a version and get keys it must not have. |
| Store a third key in a new local table (section 5) | More state for a rare case; the copy file has a place for it already. Only a restore, which can write no copy, uses one (#771). |
| Always leave a fork open when the kit was used twice, whatever the numbers | Then no further use of the kit could ever decide it. |
| Let the first or the smallest hash decide a tie | An arbitrary winner may drop a revocation unnoticed (§8.3). |

## Hard limits

- **User data belongs to the user.** Only public files that lie in the folder
  anyway and age-encrypted keys are stored, on the device itself.
- **Security first.** Every doubt about a key file stops the change before it
  is published.
- **No cost.** No service, account or dependency.
