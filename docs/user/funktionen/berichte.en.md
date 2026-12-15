---
routes:
  - /reports
---

# Reports

Under **Reports** you create formatted reports for the general meeting, the audit or the insurance, as **PDF** for printing or as **CSV** for a spreadsheet. The reports are created on your computer; no data is sent to any service.

At the top you choose the **period** (From/To). It applies to all reports on the page; the current calendar year is preset.

## Member list

1. Choose the **selection**:
    - **Members in the period**: everyone who was a member at any time in the period
    - **Joined in the period** / **Left in the period**: only those who joined or left in that time
    - **All members (including former)**: the period does not matter
2. If needed, limit the list to a **group or section**.
3. Tick the **columns** you want in the list, e.g. No., Name, Joined, Groups, Email or Address.
4. Click **PDF** or **CSV**.

The PDF states the period, selection, filter and the number of members. With many columns it is created in landscape format.

## Cash report

The cash report sums up the [cash book](finanzen.md) for the period:

- **Opening balance** on the first day (sum of all bookings before it)
- **Income** and **expenses** by category with totals; bookings without a category are listed as "uncategorised"
- **Result of the period** and **closing balance** on the last day

The CSV file contains the same figures with a decimal point (columns `type`, `category`, `amount`) so that you can calculate with them.

## Who sees which reports

Every report follows the rights of your [role](../erste-schritte/rollen.md):

- The **member list** is open to everyone who may see members. Contact columns (email, phone, address) are only offered if your device may see contact details.
- The **IBAN** column is only offered to **Administrator** and **Treasurer**, and only if the device may see bank details. Trainers and secretaries get no bank data.
- Only **Administrator** and **Treasurer** see the **cash report**.

In [collaboration](../zusammenarbeit/index.md), the areas the device's role may see apply on top.

!!! note "Not included yet"
    The membership census for the regional sports federation, open fees, the inventory list, Excel output (XLSX) and the club name and logo in the PDF will follow in a later version.
