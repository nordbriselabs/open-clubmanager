---
routes:
  - /assemblies
---

# General meeting

Prepare the general meeting: date, period of notice and agenda in one place.

![General meeting with period of notice and agenda](../assets/screenshots/assemblies.png){ .screenshot }

## Creating a meeting

A general meeting is an [event](termine.md) of the category **General meeting**:

1. Open **Events** and click **Add event**.
2. Choose the category **General meeting** and enter title (e.g. "Annual general meeting"), start, end and location.
3. Save.

A general meeting never repeats; recurrence is locked for it. Create a separate event for each meeting.

The meeting shows in the calendar like any other event. In the event, **Agenda** leads straight to the **General meeting** page. At the top you can switch between several meetings; the next upcoming one is shown first.

## Period of notice

The **period of notice** says how many days before the meeting the invitation must reach the members. New meetings have 14 days. Enter the value from your statutes (0 to 365 days); it is saved as soon as you leave the field.

!!! note "Mind your statutes"
    Open ClubManager checks the period against the value you entered, not against your statutes.

## Agenda

- **Add item** adds an agenda item with title and optional explanation at the end.
- The arrows **Move up** and **Move down** change the order. Items are numbered automatically (Item 1, Item 2, …).
- The pencil edits an item, the bin deletes it.

If someone has just changed the agenda on another device, the page reloads it instead of saving an outdated order. Check the order and move the item again.

## Who may do what?

| Role | Meeting and agenda |
|---|---|
| **Administrator**, **Secretary** | create, change, delete |
| **Treasurer**, **Trainer**, **Read Only** | view |

With [collaboration](../zusammenarbeit/index.md) the device also needs write permission on member data; otherwise the page is read-only. Meetings and agenda are synchronised between devices encrypted, like events. A device with an older version of Open ClubManager only sees them after its update (see [Release notes](../migration/versionshinweise.md)).

Deleting the event also removes period of notice and agenda. If you change the category to another one, the agenda is kept and shows again when you set the category back.
