---
routes:
  - /inventory
---

# Inventory

Keep track of the club's equipment: what you have, where it is, who borrowed it and when it needs an inspection.

![Inventory](../assets/screenshots/inventory.png){ .screenshot }

## Items

**Add item** records name, description, serial number, category, quantity, location, purchase date and purchase price.

The search field and the **category filter** help you find items quickly. **Only due** shows only items whose inspection is due soon or overdue.

## Loans

1. Click **Create loan**.
2. Choose the item and the member, the loan date and optionally a due date.
3. On return: **Mark as returned**.

At the top you see all **currently loaned items**. Only items in condition **Ready** can be lent out.

## Inspection & maintenance

For equipment that must be inspected regularly (life jackets, climbing ropes, first-aid kits, sports equipment), open **Inspection & maintenance** on the item:

- **Condition:** Ready, Damaged, In repair or Retired
- **Interval (months):** how often it must be inspected
- **Next inspection:** moves forward by the interval automatically after each recorded inspection

Saving changes only the fields you edited. If a date or number is incomplete or invalid, the field is marked and nothing is saved. To delete a value, clear the field completely.

**Record inspection / maintenance** documents the date, who did it, cost, a note and the condition afterwards. Tick the box to book the cost directly as an **expense in the cash book**.

In the list, a badge shows the inspection status: **On schedule**, **Due soon** or **Overdue**. Due inspections also appear on the [overview](dashboard.md).

The **maintenance history** lists all past inspections, useful as evidence for insurers, for example. Everyone who may see the inventory sees the cost. Only **Administrator** and **Treasurer** see the note **booked in the cash book**, and only on a device that may see the finances. See [Users & roles](../erste-schritte/rollen.md).

You create an **inventory list** with condition, loans and total value as PDF, CSV or Excel file, e.g. for the insurance, under [Reports](berichte.md#inventory-list).

## Tasks for an item

Work still to be done on an item, such as a repair, a safety inspection or a replacement, is kept as a [task](aufgaben.md#tasks-for-an-inventory-item). Under **Inspection & maintenance**, **Tasks for this item** lists all linked tasks with status and due date, finished ones included.

![Tasks for an item](../assets/screenshots/inventory-tasks.png){ .screenshot }

**Add task** opens the task dialog with the item already selected. The pencil icon edits a linked task.

Tasks are part of the member data: only users who may edit member data can add and edit them. With the default roles, the **equipment manager** sees the tasks, but the **Add task** button is greyed out for them, with a note below it.
