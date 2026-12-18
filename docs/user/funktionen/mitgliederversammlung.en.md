---
routes:
  - /assemblies
---

# General meeting

Prepare the general meeting: date, period of notice, agenda and voting roll in one place.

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

## Voting rights and voting roll

The **minimum voting age** says how old a member must be on the day of the meeting to vote. New meetings have 16 years. Enter the value from your statutes (0 to 100 years); it is saved as soon as you leave the field.

A member may vote who, on the day of the meeting,

- is a member: entry date empty or on or before the day of the meeting, exit date empty or on or after it (the exit date is the last day of membership), and
- has the minimum age: whoever turns 16 on the day of the meeting may already vote with a minimum age of 16. Members born on 29 February turn a year older on 1 March in years without 29 February.

The day of the meeting is the date of the event in its time zone. Under **Voting roll** you see how many members may vote and how many are below the minimum age.

**Members without birthday** (or with a birthday after the day of the meeting) are not silently left out: they are shown separately and appear on the voting roll in a section of their own, "Without birthday – check the right to vote". Add the birthday to the member or check the age at the meeting.

**PDF** and **CSV** download the voting roll. It holds member number, name and a column to sign, but no birthdays, contact or bank data. In the CSV file, cells that a spreadsheet would run as a formula are defused with an apostrophe.

!!! note "Mind your statutes"
    Open ClubManager only checks membership and age. Further rules of your statutes (e.g. no vote for supporting members or members in arrears) you have to apply to the list yourself.

## Who may do what?

| Role | Meeting, agenda and minimum age | Voting roll |
|---|---|---|
| **Administrator**, **Secretary** | create, change, delete | view, download |
| **Treasurer**, **Trainer**, **Read Only** | view | view, download |

With [collaboration](../zusammenarbeit/index.md) the device also needs write permission on member data; otherwise the page is read-only. Meetings, agenda and minimum age are synchronised between devices encrypted, like events. A device with an older version of Open ClubManager only sees them after its update (see [Release notes](../migration/versionshinweise.md)).

Deleting the event also removes period of notice and agenda. If you change the category to another one, the agenda is kept and shows again when you set the category back.
