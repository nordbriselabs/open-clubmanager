---
routes:
  - /reports
---

# Reports

Under **Reports** you create formatted reports for the general meeting, the audit or the insurance, as **PDF** for printing or as **CSV** for a spreadsheet. The reports are created on your computer; no data is sent to any service.

At the top you choose the **period** (From/To). It applies to all reports on the page except the inventory list; the current calendar year is preset. A period may be at most 3660 days (about ten years) long.

If you have entered a **club name for printouts** in the [settings](einstellungen.md#printouts), it appears at the top of every page of all report PDFs. Without it, the PDFs have no header. The CSV files do not contain the name.

## Member list

1. Choose the **selection**:
    - **Members in the period**: everyone who was a member at any time in the period
    - **Joined in the period** / **Left in the period**: only those who joined or left in that time
    - **All members (including former)**: the period does not matter
2. If needed, limit the list to a **group or section**.
3. Tick the **columns** you want in the list, e.g. No., Name, Joined, Groups, Email or Address.
4. Click **PDF** or **CSV**.

The PDF states the period, selection, filter and the number of members. With many columns it is created in landscape format; on several pages, the table header is repeated on every page.

!!! info "Apostrophe before some entries in the CSV file"
    If an entry starts with `+`, `-`, `=` or `@`, Open ClubManager puts a `'` in front of it in the CSV file. This mainly affects **phone numbers in international format** such as `'+49 170 1234567`. This keeps the spreadsheet from running the entry as a formula. The PDF shows the number without the apostrophe.

## Cash report

The cash report sums up the [cash book](finanzen.md) for the period:

- **Opening balance** on the first day (sum of all bookings before it)
- **Income** and **expenses** by category with totals; bookings without a category are listed as "uncategorised"
- **Result of the period** and **closing balance** on the last day

What counts is the type of the booking (income or expense), as in the cash book. An income with a negative amount, such as a refund, lowers the income of its category.

The CSV file contains the same figures with a decimal point (columns `type`, `category`, `amount`) so that you can calculate with them. Negative amounts, e.g. a negative opening balance, appear there as numbers with a minus sign (`-50.00`).

## Outstanding fees

The **Outstanding fees** report shows which members still owe fees, e.g. for the board meeting or the audit. It takes all [member fees](finanzen.md#member-fees) that are **due** in the period (due date from the first up to and including the last day) and are not yet paid in full. For each member it lists:

- **No.** and **Name**
- **Amount due**: the amount of these open fees
- **Paid**: what has already come in on them, e.g. a partial payment
- **Outstanding**: what is still missing

Below that, a **total row** sums up amount due, paid and outstanding. Fees paid in full do not count; a member who has paid everything is not in the list. Fees in a direct debit whose receipt you have not confirmed yet count as open. Former members with open fees stay in the list.

The report contains **no bank data** (IBAN, BIC, account holder). The CSV file has the same columns with headings in your language and amounts with a decimal point (`85.50`) so that you can calculate with them; the last row is the total.

You can also see which fees are open right now in the [Open items](finanzen.md#open-items) tab under Finance.

## Inventory list

The **inventory list** lists all items of the [inventory](inventar.md), e.g. for the insurance or the audit. It shows **today's state**; the period at the top does not apply to it. That is why its card sits below the other reports. For each item it shows:

- **Item**, **Category** and **Location**
- **Condition**: Ready, Damaged, In repair or Retired. Retired items stay in the list.
- **Qty**, **Purchased** (date) and **Purchase price**
- **On loan**: to whom and since when, as long as the item has not been returned. If an item is lent to several members, the PDF shows each loan on a line of its own.

At the end comes the **total value**: the sum of the purchase prices entered. The purchase price is **not multiplied by the quantity**; for ten balls, enter the price of all ten if the total value is to be right. Items without a purchase price do not count; the PDF says how many there are.

The CSV file has the same columns with headings in your language, purchase prices with a decimal point (`199.99`) and separate columns **On loan to** and **On loan since**; several loans of one item are separated by `; ` there. The last row is the total value.

## Who sees which reports

Every report follows the rights of your [role](../erste-schritte/rollen.md):

- The **member list** is open to everyone who may see members. Contact columns (email, phone, address) are only offered if your device may see contact details.
- The **IBAN** column is only offered to **Administrator** and **Treasurer**, and only if the device may see bank details. Trainers and secretaries get no bank data.
- Only **Administrator** and **Treasurer** see the **cash report** and the **outstanding fees**, and only if the device may see the finances.
- Everyone whose device may see the inventory sees the **inventory list**. Without collaboration that is everyone; in collaboration all default roles have inventory rights, and a role without them does not see the card.

In [collaboration](../zusammenarbeit/index.md), the areas the device's role may see apply on top.

!!! note "Not included yet"
    The membership census for the regional sports federation, Excel output (XLSX) and the club logo in the PDF will follow in a later version.
