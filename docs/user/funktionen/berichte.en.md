---
routes:
  - /reports
---

# Reports

Under **Reports** you create formatted reports for the general meeting, the audit or the insurance, as **PDF** for printing or as **CSV** or **Excel file** for a spreadsheet. The reports are created on your computer; no data is sent to any service.

![The reports page with the period at the top and one card per report](../assets/screenshots/reports.png){ .screenshot }

At the top you choose the **period** (From/To). It applies to all reports on the page except the membership census and the inventory list; the current calendar year is preset. A period may be at most 3660 days (about ten years) long.

If you have entered a **club name for printouts** in the [settings](einstellungen.md#printouts), it appears at the top of every page of all report PDFs. Without it, the PDFs have no header. The CSV and Excel files do not contain the name.

### CSV or Excel?

Every report has three buttons: **PDF**, **CSV** and **As Excel**. The CSV and the Excel file hold the same rows and columns. The difference:

- You open the **Excel file** (`.xlsx`) directly in Excel or LibreOffice Calc, without questions about separators or character sets. The cells already have the right type: member numbers, counts and quantities are whole numbers, amounts are numbers with two decimal places, dates are real date values. So you can sort, filter and calculate right away. The worksheet is named after the report.
- The **CSV file** is plain text and suits you when you want to take the data into another program. Amounts appear there with a decimal point (`85.50`).

## Member list

1. Choose the **selection**:
    - **Members in the period**: everyone who was a member at any time in the period
    - **Joined in the period** / **Left in the period**: only those who joined or left in that time
    - **All members (including former)**: the period does not matter
2. If needed, limit the list to a **group or section**.
3. Tick the **columns** you want in the list, e.g. No., Name, Joined, Groups, Email or Address.
4. Click **PDF**, **CSV** or **As Excel**.

The PDF states the period, selection, filter and the number of members. With many columns it is created in landscape format; on several pages, the table header is repeated on every page.

!!! info "Apostrophe before some entries in the CSV file"
    If an entry starts with `+`, `-`, `=` or `@`, Open ClubManager puts a `'` in front of it in the CSV file. This mainly affects **phone numbers in international format** such as `'+49 170 1234567`. This keeps the spreadsheet from running the entry as a formula. The PDF and the Excel file show the number without the apostrophe; in the Excel file it is stored as text and so is not run as a formula either.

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

## Membership census

![The membership census card on the reports page](../assets/screenshots/reports-census.png){ .screenshot }

The **membership census** counts the members for the yearly return to the regional sports federation (Landessportbund) and the governing bodies. It has its own **Year** field; the period at the top does not apply to it. The current year is preset. Members are counted on the **reference date 1 January** of the chosen year:

- A member counts who **joined on or before** the reference date and **did not leave before** it. Someone who joins exactly on 1 January counts; someone who left on 31 December before does not. The exit date is the last day of membership. Members without an entry date count.
- The **age** is the age in full years on the reference date. Someone whose birthday is on 1 January is already a year older on that day.
- The **age groups** are those of the DOSB (German Olympic Sports Confederation): up to 6, 7–14, 15–18, 19–26, 27–40, 41–60 and 61 and over.
- For each age group the numbers are split by **gender**: female, male, diverse and **not stated**, plus the total. You enter the gender with the [members](mitglieder.md).

Members **without a birthday** are not left out; they are counted in a row of their own, "without birthday". Members whose birthday lies after the reference date are counted there too, since that can only be a typo. Members without a gender count in the column "not stated". This shows you which details are still missing before you send the return.

The report first shows the **whole club** and then one table per **section**, sorted by name. A member in several sections counts in each of them, but only once for the whole club. If any member has a section, a table **without section** for all others follows at the end. Without sections in the club there is only the table for the whole club.

The report contains **no names**, only numbers. The CSV file has the columns **Area** (whole club or the name of the section), **Age group**, female, male, diverse, not stated and total, with headings in your language. You copy the numbers from there into the reporting portal of your federation; there is no direct submission.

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

- The **member list** and the **membership census** are open to everyone who may see members. Contact columns (email, phone, address) are only offered if your device may see contact details.
- The **IBAN** column is only offered to **Administrator** and **Treasurer**, and only if the device may see bank details. Trainers and secretaries get no bank data.
- Only **Administrator** and **Treasurer** see the **cash report** and the **outstanding fees**, and only if the device may see the finances.
- Everyone whose device may see the inventory sees the **inventory list**. Without collaboration that is everyone; in collaboration all default roles have inventory rights, and a role without them does not see the card.

In [collaboration](../zusammenarbeit/index.md), the areas the device's role may see apply on top.

!!! note "Not included yet"
    The club logo in the PDF will follow in a later version.
