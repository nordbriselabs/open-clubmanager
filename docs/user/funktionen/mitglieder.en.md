---
routes:
  - /members
  - /members/mail
---

# Members

Member management is the heart of Open ClubManager.

![Member list](../assets/screenshots/members.png){ .screenshot }

## Member list

The table shows all members. The search field finds members by name, email or membership number. Use the column headers to sort and filter; hide columns you don't need (e.g. IBAN) via the column menu.

Above the table are the actions for the selected members:

| Icon | Action |
|---|---|
| :material-pencil: | Edit the selected member |
| :material-delete: | Delete the selected members |
| :material-shield-outline: | Create a [data export](#data-export-gdpr) for the selected member (Administrator only) |
| :material-download: | Export the member list as an Excel file |
| :material-upload: | Import members from an Excel file |

## Adding or editing a member

Click **Add Member**, or select a member and click the pencil icon.

![The "Add member" dialog](../assets/screenshots/member-dialog.png){ .screenshot }

The details are grouped into collapsible sections:

| Section | Content |
|---|---|
| **Personal Information** | membership number, email (required), first and last name, birthday, gender (female, male, diverse or "Not stated"), phone, mobile, comment |
| **Address** | street, postal code, city, state |
| **Bank Details** | account holder, IBAN, BIC, bank, date of the SEPA mandate, mandate reference (for [direct debit](finanzen.md#direct-debit-sepa), up to 35 characters without spaces, unique). Only for **Administrator** and **Treasurer** |
| **Membership** | entry and exit date; for existing members the [fee model](finanzen.md#which-member-pays-which-model) (automatic by age, a specific model or exempt; only administrators and treasurers may change it) |
| **Club Entities** | assignment to [sections, groups and roles](vereinsstruktur.md) |
| **Family & guardians** | [household](haushalte.md) and guardians (for minors) |

!!! info "Input checks"
    When saving, Open ClubManager checks the details and marks invalid fields right in the dialog: first and last name are required, the membership number must be 1 or higher, the IBAN must have the length of its country and correct check digits (spaces and lower case don't matter), a BIC must have 8 or 11 characters, the exit date cannot be before the entry date and the birthday cannot be in the future. Texts are limited in length (names 100, comment 2000 characters).

!!! info "“This member was changed in the meantime”"
    Open ClubManager does not save when a member has changed since you opened the dialog, for example because its household got a new address or bank account, or because the synchronization brought new data. This way you don't overwrite newer details with old ones. Your entries stay in the dialog. Note down what you want to keep, click **Load current state** (this discards your entries), enter the change again and save.

!!! info "Membership numbers"
    Membership numbers and email addresses must be unique. With [collaboration](../zusammenarbeit/index.md), two people may assign the same number at the same time; this then shows up under [Needs attention](../zusammenarbeit/konflikte.md).

!!! info "Who sees and changes bank details?"
    Only accounts with the [role](../erste-schritte/rollen.md) **Administrator** or **Treasurer** see and change bank details. Everyone else does not get the "Bank Details" section, the bank columns in the table and the Excel export, or the bank fields in the import. When they save a member, the stored bank details stay unchanged.

    If your role changed while a member was open, close the dialog and open it again. Only then do the bank details appear.

!!! info "Email, phone and address are missing?"
    With [collaboration](../zusammenarbeit/index.md), you see contact details only on a device whose [device role](../erste-schritte/rollen.md#device-roles-in-collaboration) may see them. Otherwise they are missing in the table, the search, the dialog and the Excel export. They are **only hidden, not deleted**: when you save a member, they stay unchanged.

    When the app says that collaboration is locked, contact details are hidden on every device. Log in again with the account that set up collaboration on this computer. If the device may see them, they appear again afterwards. If a member was open meanwhile, close the dialog and open it again.

!!! info "Permissions with collaboration"
    With [collaboration](../zusammenarbeit/index.md), the role of your device decides what you may change about members. Only someone who may change the core data (name, number, membership dates) can add new members. If your role may not change contact details (email, phone, address) or bank details, leave those fields empty when adding a member; otherwise Open ClubManager refuses to save and adds nothing.

### New IBAN: check the mandate

A SEPA mandate applies to one particular account. If you change the IBAN of a member and leave the mandate date as it is, the dialog shows a hint. You can still save, because the date may be right, for example when you only correct a typo in the IBAN. The [direct debit run](finanzen.md#direct-debit-sepa) only checks that there is a date, not whether it belongs to the account.

| Situation | What to do |
|---|---|
| The mandate also applies to the new IBAN | Leave the date and save |
| There is a new mandate | Under **SEPA Mandate Date**, enter when it was signed. If it has its own mandate reference, enter that too. |
| The new mandate is still missing | Clear the date. The direct debit run then lists the member's fees under **Cannot be collected** until you enter the new date. |

If the member belongs to a household, also read [what applies to the other members](haushalte.md#shared-bank-details).

## Leaving and deleting members

- **Leaving the club:** enter an exit date. The member is kept and counts as an exit in the statistics. Open ClubManager never deletes former members by itself: once the retention periods of your club have passed, you have to delete them yourself.
- **Deleting:** removes the member completely. Use this when the data no longer has to be kept (data protection: don't store data longer than necessary). Backups and copies of the database made automatically still contain the member: your own backups until you delete them, the automatic copies until Open ClubManager deletes them (copies before updates after a few more updates, see [Automatic backup on updates](einstellungen.md#automatic-backup-on-updates); the others usually after 30 days, see [Copies made automatically](einstellungen.md#copies-made-automatically)).

## Excel import

The import brings in existing member lists. Described in detail under [Switching from Excel](../migration/von-excel.md).

1. **Select the Excel file** (`.xlsx`).
2. **Assign columns:** map each column of your file to a field in Open ClubManager or choose "Ignore". Choose whether existing members are recognised and updated by **email** or **membership number**. The gender may be written as `f`/`m`/`d` (or German `w`/`m`/`d`) in the file; the import reports unknown values as an error of the row. If contact details are hidden on the device, you cannot map them, and the import recognises existing members only by **membership number**.
3. **Check the preview:** duplicate values are highlighted. Then import.

If the import gives an existing member a new IBAN and the old mandate date stays, the row is saved. A notification then names the affected rows of the file. Check [the mandate](#new-iban-check-the-mandate) of these members.

## Excel export

Exports the member list as `memberlist.xlsx`, e.g. for mail merges or as a list for the annual general meeting.

!!! warning "Exported files are not protected"
    An exported Excel file contains personal data and is no longer protected by Open ClubManager. Only pass it on when necessary, and delete it when you no longer need it.

## Writing to members

For invitations, news or fee reminders, you put the recipients together here and hand them to your own mail program. Open ClubManager sends no e-mails itself and needs no setup for this.

Click **Write to members** in the member list and select the recipients:

| Filter | Effect |
|---|---|
| **Groups, sections, roles** | Members in at least one of the selected groups (sections, roles). Empty means: no filter. |
| **Status** | Active members (without an exit date or with one in the future), former members or all |
| **Only with an open fee** | Members with at least one unpaid [fee](finanzen.md). Only for roles that may see the finances. |

Several filters apply together, e.g. "group Youth" and "section Football" gives the young members of the football section.

For the members **with an e-mail address** you have three ways:

- **Copy BCC list:** copies all addresses to the clipboard. Paste them into the **BCC** field of your mail program. Outlook expects a semicolon as separator; set it under **Separator** first.
- **Open in mail program:** opens a new e-mail with all addresses in BCC. With very many addresses this is not possible because mail programs cut long links; then copy the list.
- **E-mail list (CSV):** saves number, name and e-mail address as a file.

!!! warning "Always use BCC"
    Never put the addresses in **To** or **CC**. Otherwise every recipient sees the addresses of all other members.

Below are the selected members **without an e-mail address**, with their postal address. **Letter list (CSV)** saves them as a file, e.g. for a mail merge.

Anyone who may not see the members' contact data (see [People & devices](../zusammenarbeit/personen-geraete.md)) gets no recipient list. Open ClubManager does not log sent e-mails; your mail program does that.

!!! warning "Exported lists are not protected"
    Copied addresses and CSV files are no longer protected by Open ClubManager. Delete the files when you no longer need them.

## Data export (GDPR)

Every member has the right to know what data the club stores about them (Art. 15 GDPR) and to receive it in a machine-readable format (Art. 20 GDPR).

The data export has to be complete, so it also contains bank details and fees. Only an **Administrator** can create it, and only on a device that may see all of this data.

Select the member and click the shield icon → **Create data export**:

- **Readable report (PDF)**: to print or send to the member
- **Machine-readable data (JSON)**: for data portability

More under [Data protection](../datenschutz.md).
