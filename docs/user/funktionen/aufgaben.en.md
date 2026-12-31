---
routes:
  - /tasks
---

# Tasks

Who takes care of what? Tasks for the board and for roles in the club.

![Tasks](../assets/screenshots/tasks.png){ .screenshot }

## Adding a task

Click **Add task** and enter:

- **Title** and **description**
- **Due**: the due date. An incomplete or invalid date is marked, and the task is not saved.
- **Assigned to**: nobody, a **member** or a **role** (e.g. "Treasurer"). With a role, everybody who has that role is responsible.
- **Recurrence**: once, weekly, monthly or yearly. Recurring tasks need a due date. When a recurring task is done, the next one is created automatically.
- **Linked member** (optional), e.g. "Get the badge of honor for Anna"
- **Linked event** (optional): the [event](termine.md) the task prepares, e.g. "Order the tent for the summer party". You can choose from the events of the last month up to one year ahead; for a recurring event the whole series is linked.
- **Linked inventory item** (optional): the item from the [inventory](inventar.md) the task is about, e.g. "Take the boat trailer to its safety inspection" or "Order new life jackets".

## Tasks for an event

The **Event** column shows which event a task belongs to. When you click an event in the [calendar](termine.md), **Tasks to prepare** lists all linked tasks with due date and status, so the preparation is visible in one place.

If the event is deleted, the task is kept. Its link is then shown only as **Event removed**, without the title and date of the deleted event. To remove the link, open the task with **Edit task**, clear the **Linked event** field and save.

## Tasks for an inventory item

The **Item** column shows which inventory item a task is about. In the [inventory](inventar.md#tasks-for-an-item), **Inspection & maintenance** lists all tasks linked to the item, and you can add a new one right there.

To remove the link, open the task with **Edit task**, clear the **Linked inventory item** field and save.

If the item is deleted, the task is kept. Its link is then shown only as **Item removed**, without the name. You see the same on a device whose role may not see the inventory: it only shows that an item is linked, not which one.

!!! note "Who may link?"
    Tasks are part of the member data. Only users who may edit member data can add, edit and link tasks; with the default roles these are the **board** and the **secretary**. The **equipment manager** sees the tasks of an item but cannot add any.

## Status and filters

A task is **Open**, **In progress** or **Done**. Overdue tasks are highlighted. Editing a task changes only the fields you edited, and switching the status in the list changes only the status.

The filters at the top show **All**, only **Mine**, only **Overdue** or only **Done**. Your open tasks are also shown on the [overview](dashboard.md).

!!! example "Examples of recurring tasks"
    - Yearly: prepare the fee collection, invite to the annual general meeting, apply for the sports grant
    - Monthly: import the bank statement
    - Weekly: return the hall key
