---
routes:
  - /collaboration/conflicts
---

# Needs attention

Because every device also works offline, two people can assign the same unique value at the same time, for example both giving membership number 1042 to two different new members. Open ClubManager detects this and shows it under **Collaboration → To resolve** (also via the sync status "Please have a look").

## What can be duplicated?

- **Membership numbers**
- **Email addresses** of members
- **Names** of groups, roles, sections and qualifications
- **Names of fee models** and **mandate references**

Only **Administrator** and **Treasurer** see cases about fee models and mandate references, and only on a device that may see the finances. For mandate references the device must be allowed to see the bank details as well. Cases about email addresses only appear on a device that may see the contact details.

Otherwise these cases are missing from the list and from the number shown by the sync status and the bell. This is also true while the app says that collaboration is locked. See [Users & roles](../erste-schritte/rollen.md).

## How to resolve it

For each case, Open ClubManager shows which entry **keeps the value** and which one **must be changed**. The rule: whoever assigned the value **first** keeps it.

| Case | Resolution |
|---|---|
| Duplicate membership number | **Use the next free number** or **Choose a number** |
| Duplicate email address | enter a new email address |
| Duplicate name | enter a new name |

Click **Apply**. The change is distributed to everyone and the entry disappears from the list.

Change duplicate names of fee models and qualifications and duplicate mandate references where you usually maintain them: in the [fee models](../funktionen/finanzen.md#fee-models), the [qualifications](../funktionen/qualifikationen.md) or the [member](../funktionen/mitglieder.md). The entry disappears then as well.

Anyone with write permission for the affected area can resolve it. Those who may only read an area see the notice but can't change anything.
