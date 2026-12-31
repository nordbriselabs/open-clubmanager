---
routes:
  - /assemblies
---

# General meeting

Prepare and run the general meeting and record its results: date, period of notice, agenda, invitation, voting roll, quorum, resolutions and minutes in one place.

![General meeting with period of notice and agenda](../assets/screenshots/assemblies.png){ .screenshot }

## The process at a glance

1. **Prepare:** [create the meeting](#creating-a-meeting), enter the [period of notice](#period-of-notice), the [voting rights](#voting-rights-and-voting-roll) and the [quorum](#attendance-and-quorum) from your statutes, and draw up the [agenda](#agenda).
2. **Invite:** create the [invitation as PDF](#invitation-as-pdf) and send it before the period of notice runs out.
3. **Hold the meeting:** print the [voting roll](#voting-rights-and-voting-roll) for signing, [record the attendance](#attendance-and-quorum) and read off the quorum, and record the [resolutions and votes](#resolutions-and-voting-results) for each agenda item, and [take over elections as club office](#take-over-elections-as-club-office).
4. **Take the minutes:** create the [minutes as PDF](#minutes-as-pdf), print them and have the chair and the keeper of the minutes sign them.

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
- The pencil edits an item, the bin deletes it. Editing an item changes only the fields you edited.

If someone has just changed the agenda on another device, the page reloads it instead of saving an outdated order. Check the order and move the item again.

## Resolutions and voting results

For each agenda item you record, during or after the meeting, what was resolved:

1. Click **Record resolution** on the agenda item.
2. Enter the wording of the resolution (e.g. "The board is discharged.") and the counted votes: **Yes**, **No** and **Abstentions**.
3. Check the **Result** and save.

The app suggests the result by **simple majority**: adopted when there are more yes than no votes. Abstentions do not count; a tie means the motion is rejected. If your statutes require a different majority (e.g. two thirds for a change of the statutes), change the result by hand. What is saved is always the result you confirmed.

You can record several resolutions for one agenda item. The pencil changes a resolution, the bin deletes it. Editing a resolution changes only the fields you edited; votes and result are always saved together. Deleting an agenda item also removes its resolutions.

Vote counts are whole numbers from 0. Once the attendance of the meeting is recorded (see [Attendance and quorum](#attendance-and-quorum)), the app warns you when more votes are recorded than **members entitled to vote were present**. It counts as for the quorum: people present without a vote and people present without birthday do not count. The resolution is saved anyway; check the count then. Without recorded attendance there is no such check.

Only counted results are recorded, no single votes. Open ClubManager offers no secret or electronic voting.

## Take over elections as club office

When the meeting elects someone to an office (e.g. treasurer), you can have the result assigned to the member:

1. Record the resolution as above and tick **This resolution is an election**.
2. Choose the **Office** (a role of the [club structure](vereinsstruktur.md)) and the **Elected member** and save. This only records the election; nothing changes at the member yet.
3. If the election was **adopted**, the resolution shows **Take over as office**. A click opens a confirmation that shows who currently holds the office. Tick **Remove the previous holders from the office** only if they hand it over; otherwise they keep it.
4. **Take over** assigns the office to the member. The resolution then shows **Office assigned**.

Nothing is assigned without your confirmation. Rejected elections cannot be taken over. If the office or the member was deleted in the meantime, the resolution says so and the election cannot be taken over.

!!! note "Only the club office"
    Only the office in the member records is taken over. User accounts, app roles (e.g. Treasurer) and the permissions in [collaboration](../zusammenarbeit/index.md) do not change. If the new treasurer is also to work in the app, an administrator sets that up as usual.

## Invitation as PDF

**Invitation as PDF** creates the invitation right on your computer: with club name, title, date, time (not for all-day meetings), venue and the numbered agenda with its explanations. The club name heads every page. If there is no agenda yet, the invitation says "The agenda will follow." It is written in the language of the app (German, English or French).

The invitation needs the **club name** of the [print template](druckvorlage.md). If it is missing, the app tells you; an administrator enters it under **Settings › Printouts › Print template**. The print template applies only to the database on that device.

Open ClubManager does not send the invitation. Print it or attach the PDF in your own mail program.

Every role that may see the meeting may create the invitation.

## Voting rights and voting roll

The **minimum voting age** says how old a member must be on the day of the meeting to vote. New meetings have 16 years. Enter the value from your statutes (0 to 100 years); it is saved as soon as you leave the field.

A member may vote who, on the day of the meeting,

- is a member: entry date empty or on or before the day of the meeting, exit date empty or on or after it (the exit date is the last day of membership), and
- has the minimum age: whoever turns 16 on the day of the meeting may already vote with a minimum age of 16. Members born on 29 February turn a year older on 1 March in years without 29 February.

The day of the meeting is the date of the event in its time zone. Under **Voting roll** you see how many members may vote and how many are below the minimum age.

**Members without birthday** (or with a birthday after the day of the meeting) are not silently left out: they are shown separately and appear on the voting roll in a section of their own, "Without birthday – check the right to vote". Add the birthday to the member or check the age at the meeting.

**PDF**, **CSV** and **As Excel** download the voting roll. It holds member number, name and a column to sign, but no birthdays, contact or bank data. In the CSV file, cells that a spreadsheet would run as a formula are defused with an apostrophe. In the Excel file (`.xlsx`), member numbers are numbers and names are text; no apostrophe is needed there.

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

**Record attendance:** **Record attendance** opens the attendance list of the day of the meeting right on the page. Tap "present", "excused" or "unexcused" for each member; "All present" marks every member not yet recorded at once. It is the same attendance as under [Attendance](anwesenheit.md), so you can also record it there. If the quorum cannot be loaded, the page shows a notice with **Reload**; you can still record the attendance.

Only **present members entitled to vote** count. Not counted are:

- people present below the minimum age and people who are no members on the day of the meeting,
- present members **without birthday**: Open ClubManager points them out separately. Check their right to vote on site and add the birthday; then they count.

Members recorded as "excused" or "unexcused" do not count as present.

!!! note "Only a calculator"
    Open ClubManager only computes with the values entered and does not check them against your statutes. Whether the meeting really has a quorum is for the chair to determine.

## Minutes as PDF

**Minutes as PDF** creates the minutes of the meeting right on your computer. They hold:

- club name (heading every page), title, date, time (not for all-day meetings) and venue,
- the number of members entitled to vote, of people present and of present members entitled to vote, counted as under [Attendance and quorum](#attendance-and-quorum); present members without birthday are named separately,
- the quorum: how many present members entitled to vote are needed and whether the meeting has a quorum,
- for each agenda item, in the order of the agenda, the wording of each resolution with yes votes, no votes and abstentions and the result; an item without resolution says "No resolution.",
- lines to sign for the **chair of the meeting** and the **keeper of the minutes**.

The minutes hold no names of members, only numbers. If no attendance is recorded, they say "No attendance recorded." They are written in the language of the app (German, English or French).

Like the invitation, the minutes need the **club name** of the [print template](druckvorlage.md); if it is missing, the app tells you.

The minutes are not stored; every click creates them anew from the current data. If you change a resolution or the attendance afterwards, create them again. Keep the signed minutes as your statutes require.

Every role that may see the meeting may create the minutes.

## Who may do what?

| Role | Meeting, agenda, resolutions, minimum age and quorum | Invitation, voting roll and minutes | Attendance at the meeting |
|---|---|---|---|
| **Administrator**, **Secretary** | create, change, delete | view, download | record |
| **Treasurer** | view | view, download | record |
| **Read Only** | view | view, download | view |
| **Trainer** | view | view, download | see the quorum only |

Like resolutions, elections can be taken over as club office only by **Administrator** and **Secretary**.

With [collaboration](../zusammenarbeit/index.md) the device also needs write permission on member data; otherwise the page is read-only. Meetings, agenda, resolutions, minimum age, quorum and attendance are synchronised between devices encrypted, like events. A device with an older version of Open ClubManager only sees them after its update (see [Release notes](../migration/versionshinweise.md)).

Deleting the event also removes period of notice, agenda and resolutions. If you change the category to another one, the agenda is kept and shows again when you set the category back.
