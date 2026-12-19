---
routes:
  - /assemblies
---

# General meeting

Prepare and run the general meeting: date, period of notice, agenda, invitation, voting roll and quorum in one place.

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

Below title and date the page shows by when the invitation must go out at the latest: the meeting day minus the period of notice. It counts calendar days in the time zone of the event; a switch to or from summer time changes nothing.

If fewer days than the period of notice are left until the meeting day, the app warns you: at the top of the **General meeting** page and on the **Overview**. Clicking the warning on the Overview opens the meeting. Once the meeting is over, the warning disappears.

!!! note "Mind your statutes"
    Open ClubManager checks the period against the value you entered, not against your statutes. Whether, for example, the day of sending or the day of receipt counts is up to your statutes; if in doubt, allow a few days of buffer.

## Agenda

- **Add item** adds an agenda item with title and optional explanation at the end.
- The arrows **Move up** and **Move down** change the order. Items are numbered automatically (Item 1, Item 2, …).
- The pencil edits an item, the bin deletes it.

If someone has just changed the agenda on another device, the page reloads it instead of saving an outdated order. Check the order and move the item again.

## Invitation as PDF

**Invitation as PDF** creates the invitation right on your computer: with club name, title, date, time (not for all-day meetings), venue and the numbered agenda with its explanations. The club name heads every page. If there is no agenda yet, the invitation says "The agenda will follow." It is written in the language of the app (German, English or French).

The invitation needs the **club name for printouts**. If it is missing, the app tells you; an administrator enters it under **Settings › Printouts**. The name applies to that device only.

Open ClubManager does not send the invitation. Print it or attach the PDF in your own mail program.

Every role that may see the meeting may create the invitation.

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

## Attendance and quorum

Under **Attendance and quorum** you see at a glance during the meeting:

- **Voters present**: how many members entitled to vote are recorded as present,
- **Voters in total**: how many members may vote according to the voting roll,
- **Quorum reached**: yes or no.

The figures update with every entry.

**When the meeting has a quorum** is set under **Quorum**. Enter the value from your statutes:

| Setting | Quorum reached when … |
|---|---|
| **No quorum** (default) | always, however many are present |
| **Percent of voters** (1 to 100) | at least that percentage of the voters is present. Open ClubManager rounds **up** to whole people: 50 % of 9 voters is 4.5, so 5 are needed. |
| **Number of voters** (1 to 100,000) | at least that many voters are present |

The setting is saved as soon as you leave the field.

**Record attendance:** **Record attendance** opens the attendance list of the day of the meeting right on the page. Tap "present", "excused" or "unexcused" for each member; "All present" marks every member not yet recorded at once. It is the same attendance as under [Attendance](anwesenheit.md), so you can also record it there.

Only **present members entitled to vote** count. Not counted are:

- people present below the minimum age, people who are no members on the day of the meeting, and guests,
- present members **without birthday**: Open ClubManager points them out separately. Check their right to vote on site and add the birthday; then they count.

Members recorded as "excused" or "unexcused" do not count as present.

!!! note "Only a calculator"
    Open ClubManager only computes with the values entered and does not check them against your statutes. Whether the meeting really has a quorum is for the chair to determine.

## Who may do what?

| Role | Meeting, agenda, minimum age and quorum | Invitation and voting roll | Attendance at the meeting |
|---|---|---|---|
| **Administrator**, **Secretary** | create, change, delete | view, download | record |
| **Treasurer** | view | view, download | record |
| **Read Only** | view | view, download | view |
| **Trainer** | view | view, download | see the quorum only |

With [collaboration](../zusammenarbeit/index.md) the device also needs write permission on member data; otherwise the page is read-only. Meetings, agenda, minimum age, quorum and attendance are synchronised between devices encrypted, like events. A device with an older version of Open ClubManager only sees them after its update (see [Release notes](../migration/versionshinweise.md)).

Deleting the event also removes period of notice and agenda. If you change the category to another one, the agenda is kept and shows again when you set the category back.
