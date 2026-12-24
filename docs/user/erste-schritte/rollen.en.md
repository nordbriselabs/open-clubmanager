# Users & roles

Open ClubManager has two kinds of permissions that work together:

1. **User role**: which account you log in with and what this account may do. Always applies.
2. **Device role**: only with [collaboration](../zusammenarbeit/index.md) turned on: which data areas this device receives at all.

The stricter of the two always wins.

## User roles

| Role | May |
|---|---|
| **Administrator** | do everything, including user management |
| **Treasurer** | edit club data, see and edit finances |
| **Secretary** | edit club data, see and maintain qualifications, maintain [general meetings](../funktionen/mitgliederversammlung.md) with their agenda; no finances |
| **Trainer** | view everything like "Read Only"; additionally record attendance for their own groups and sections |
| **Read Only** | view data, change nothing; no finances |

"Club data" means members, club structure, inventory, events, households and tasks. Only **Administrator** and **Secretary** change general meetings and their agenda.

"No finances" means: no cash book, no fees or fee models, no direct debits, no payment reconciliation, no donation receipts, no [cash report](../funktionen/berichte.md) – and no entries about them in the [history](../funktionen/verlauf.md).

Only **Administrator** and **Treasurer** see and change the **bank details of members** (account holder, IBAN, BIC, bank, mandate date and mandate reference), and only if the device may do so too. This applies to the [member management](../funktionen/mitglieder.md), the Excel export and import and the [reports](../funktionen/berichte.md). When another account saves a member or a household, the bank details stay unchanged. Only **Administrator** and **Treasurer** can also switch on the [shared bank details](../funktionen/haushalte.md#shared-bank-details) of a household; the secretary can switch them off as well.

The [data export](../funktionen/mitglieder.md#data-export-gdpr) contains all data of a member, including bank details and fees. That is why only an **Administrator** can create it.

!!! info "How does Open ClubManager know a trainer's groups?"
    An account with the role **Trainer** is linked to a member by **email address**. The groups and sections of that member decide for which events the trainer may record attendance.

Only an **Administrator** can set up or join [collaboration](../zusammenarbeit/index.md) and manage devices. All other accounts see its state and can synchronise.

Create users in [user management](../funktionen/benutzer.md).

## Device roles in collaboration

| Area | Board | Treasurer | Secretary | Coach | Equipment manager |
|---|---|---|---|---|---|
| Members | edit | view | edit | view | view |
| Contact details | edit | view | edit | – | – |
| Bank details | edit | edit | – | – | – |
| Finances | edit | edit | – | – | – |
| Inventory | edit | view | view | view | edit |
| Administration | edit | – | – | – | – |

"–" means: the device **does not receive this data at all**. It is transferred encrypted, and the device doesn't have the key. More under [People & devices](../zusammenarbeit/personen-geraete.md).
