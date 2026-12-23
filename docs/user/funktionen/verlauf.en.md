---
routes:
  - /history
---

# History

The history shows who created, changed or deleted what and when on **this computer**.

!!! warning "With collaboration: this computer only"
    If you use [collaboration](../zusammenarbeit/index.md), the history only shows what was changed on **this** computer. What other devices changed or deleted is not listed here.

![History](../assets/screenshots/history.png){ .screenshot }

Each entry contains:

| Column | Content |
|---|---|
| **Timestamp** | when the change was made |
| **Action** | CREATE, UPDATE or DELETE |
| **Entity** | what was changed, e.g. Member, Event, InventoryLoan |
| **ID** | the internal identifier of the entry |
| **User** | who made the change |
| **Details** | empty for new entries; only entries from very old program versions can have information here |

The history helps with questions such as "Who last changed members on this computer?". It shows **that** a member was changed, but not **what** was changed, for example whether it was the address.

The history is not complete evidence for auditors: changes made on other devices are missing, and not every action is recorded. For example, **Delete full ledger** and changes to user accounts are not listed. The history cannot be edited in the app.

Entries about finances – transactions, fees and fee models, direct debits, payment reconciliation and donation receipts – are only shown to roles that may see the finances (Administrator and Treasurer). See [Users & roles](../erste-schritte/rollen.md).
