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
- **Due**: the due date
- **Assigned to**: nobody, a **member** or a **role** (e.g. "Treasurer"). With a role, everybody who has that role is responsible.
- **Recurrence**: once, weekly, monthly or yearly. Recurring tasks need a due date. When a recurring task is done, the next one is created automatically.
- **Linked member** (optional), e.g. "Get the badge of honor for Anna"
- **Linked event** (optional): the [event](termine.md) the task prepares, e.g. "Order the tent for the summer party". You can choose from the events of the last month up to one year ahead; for a recurring event the whole series is linked.

## Tasks for an event

The **Event** column shows which event a task belongs to. When you click an event in the [calendar](termine.md), **Tasks to prepare** lists all linked tasks with due date and status, so the preparation is visible in one place.

If the event is deleted, the task is kept. Its link is then shown only as **Event removed**, without the title and date of the deleted event. To remove the link, open the task with **Edit task**, clear the **Linked event** field and save.

## Status and filters

A task is **Open**, **In progress** or **Done**. Overdue tasks are highlighted.

The filters at the top show **All**, only **Mine**, only **Overdue** or only **Done**. Your open tasks are also shown on the [overview](dashboard.md).

!!! example "Examples of recurring tasks"
    - Yearly: prepare the fee collection, invite to the annual general meeting, apply for the sports grant
    - Monthly: import the bank statement
    - Weekly: return the hall key
