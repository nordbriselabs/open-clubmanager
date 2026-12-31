---
routes:
  - /qualifications
---

# Qualifications & licences

Coaching licences, first-aid courses, trainer certificates and police clearance certificates, with a warning before anything expires. Only visible to **administrators** and **secretaries**.

![Qualifications](../assets/screenshots/qualifications.png){ .screenshot }

## Adding types

In the **Types** tab, first define which qualifications your club tracks, for example:

| Type | Validity |
|---|---|
| Coaching licence level C | 48 months |
| First-aid course | 24 months |
| Enhanced police clearance certificate | 60 months, *inspection date only* |
| Boat licence | empty (unlimited) |

If the validity is left empty, the qualification does not expire. Editing a type changes only the fields you edited.

If a type shows **invalid**, another device stored a validity the app cannot calculate with: enter a new number from 1 to 1200 for the type; until then you have to enter the expiry date yourself when recording a qualification.

## Recording a qualification

Click **Record qualification**, choose the member and type and enter the issue date. The expiry date is calculated from the validity; you can override it.

The **status** shows **Valid**, **Expires soon** or **Expired**. Qualifications that expire soon also appear on the [overview](dashboard.md).

## Minimum qualification per group

In the **Group rules** tab you require at least one person with a valid qualification in a group, for example "the group *Youth* needs at least one person with a valid *first-aid course*". Click **Add rule** and choose the group and the qualification. Groups are created under [Club structure](vereinsstruktur.md).

Only current members of the group (who have not left the club) count. The status of a rule shows:

| Status | Meaning |
|---|---|
| **Met** | At least one person in the group holds the qualification, and it has not expired. A qualification that expires soon still counts. |
| **Expired only** | People in the group hold the qualification, but it has expired for all of them. |
| **Missing** | Nobody in the group holds the qualification. |

If a rule is not met, the app warns at the top of this page and on the [overview](dashboard.md). Deleting a group or a qualification type also deletes its rules.

## Police clearance certificates (§ 72a SGB VIII)

In Germany, clubs working with children and young people must inspect enhanced police clearance certificates but may not store their content. So enable **Store inspection date only** for that type. Then only the fact **that** and **when** the certificate was inspected is recorded. Notes are disabled for this type.
