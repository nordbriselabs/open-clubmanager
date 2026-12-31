---
routes:
  - /households
---

# Families & households

Group members who live together or pay together into a household, typically for family memberships.

![Families & households](../assets/screenshots/households.png){ .screenshot }

## Adding a household

1. Click **Add household**.
2. Enter a name, e.g. "Miller family".
3. Select the members. A member can only belong to **one** household.
4. Choose the **main payer**. They pay the fees for the whole household (e.g. by direct debit).
5. Optional: **Shared address**. The main payer's address is then used for all members of the household. If one member's address changes, it changes for all.
6. Optional: **Shared bank details**, see below.

Deleting a household keeps its members.

!!! info "“This household was changed in the meantime”"
    Open ClubManager does not save when the household has changed since you opened the dialog, for example because the synchronization brought new data or a member was deleted. This way you don't undo newer changes, and no bank details are overwritten by accident. Your entries stay in the dialog. Note down what you want to keep, click **Load current state** (this discards your entries), enter the change again and save.

## Shared bank details

Only an account with the [role](../erste-schritte/rollen.md) **Administrator** or **Treasurer** can switch them on. With [collaboration](../zusammenarbeit/index.md), the device must also be allowed to change members and bank details (device role "Board").

Open ClubManager takes over the main payer's bank details (account holder, IBAN, BIC, bank, mandate date) only in these cases:

| Change | Who gets the main payer's bank details? |
|---|---|
| Switching on shared bank details | all other members of the household |
| Choosing or changing the main payer | all other members of the household |
| Adding a member | only the new member |

!!! warning "Previous bank details are replaced"
    If a member who gets the bank details already has their own, these are overwritten. If their IBAN differs from the main payer's, Open ClubManager asks first (see below). Each member keeps their mandate reference.

If there is no main payer or they have no IBAN, all bank details stay as they are. Saving a household never deletes bank details. They also stay unchanged when you rename the household or switch off the sharing.

If an administrator or treasurer changes or deletes the bank details of **one member** while they are shared, the IBAN decides what happens:

| Change to the member | What applies to the other members of the household? |
|---|---|
| IBAN entered, changed or deleted | All of them get the bank details of this member. A different IBAN is replaced only once you confirm it (see below). They get the mandate date only if you changed it in the same save. |
| Same IBAN, but account holder, BIC, bank or mandate date changed | Only members with **the same IBAN** get the changed details. For all others, including those without an IBAN, the bank details stay as they are. |

Another spelling of the same IBAN, e.g. with spaces, does not count as a change. Other changes to the member, e.g. to the comment, do not transfer any bank details.

!!! info "The question “Replace different IBANs?”"
    Open ClubManager names the affected members and asks before it replaces a different IBAN:

    - **When you save a household**, if a member who gets the bank details has another IBAN than the main payer.
    - **When you save a member**, if another member of the household has an IBAN that is neither the old nor the new one.

    With **Replace and save**, they get the shared bank details; the app does not keep their previous ones. If you deleted the IBAN of a member, they have none afterwards either. **Abort** takes you back to the dialog, and your entries stay. If you also changed the mandate reference or the fee model of a member, these may already have been saved. The dialog then tells you.

    If the members should keep different accounts, leave the shared bank details of the household off, or switch them off before you change the IBAN.

    The [Excel import](mitglieder.md#excel-import) does not ask: it skips such a row and reports it with the reason at the end. The other rows are imported. Then change the IBAN in the member dialog.

If a member already has the new IBAN, they keep their details about it where the changed member has none. Their mandate date stays unless you entered a new one for the changed member.

!!! warning "After a new IBAN, the others have no mandate date"
    A mandate applies to one particular account. If you did not change the mandate date together with the IBAN, it is empty afterwards for the members who get a different IBAN this way. The [direct debit run](finanzen.md#direct-debit-sepa) then lists their fees under **Cannot be collected** with "No mandate".

    To add it: Open a member without the date and enter under **Bank Details**, in **SEPA Mandate Date**, when the mandate for the new account was signed. When you save, all members of the household with the same IBAN get it.

For the changed member, the mandate date stays as shown in the dialog. So after a new IBAN, check the mandate and the date there as well before you start the next direct debit run. The dialog and the import [remind you of this](mitglieder.md#new-iban-check-the-mandate).

This matters most for the **main payer**, because their mandate date goes to other members together with their bank details: when you add a member to the household, switch the shared bank details off and on again, or change the main payer (then the date of the new main payer applies). If the old date is still there, members whose date was emptied after the new IBAN get it too, and the direct debit run accepts them again with it.

**Without the right to change bank details** (e.g. as secretary), you can rename a household with shared bank details, share the address and remove members other than the main payer. You can add members and change the main payer only once you have switched off the shared bank details. All bank details are kept when you do. After that, only an administrator or treasurer can switch them on again.

## When the main payer leaves

If the main payer leaves the club, Open ClubManager warns you that the remaining members would have no main payer. Choose a new main payer in the household. Households without an active main payer also appear as a notice on the [overview](dashboard.md).

## Guardians

In the member dialog under **Family & guardians** you record the guardians of minors:

- **Club member**: a guardian who is a member themselves
- **Other person**: with name and relationship (e.g. "mother")

If a member is a minor and has no guardians, Open ClubManager points this out.
