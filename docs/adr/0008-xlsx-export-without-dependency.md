# ADR 0008: XLSX export without a new dependency

- **Status:** Accepted
- **Date:** 2026-12-21
- **Issue:** #468 (milestone "Druckvorlage und Berichte abrunden", proposal
  #460, founder issue #149); implementation: the issues "XLSX-Schreiber" and
  "XLSX für alle Berichte" of that milestone
- **Builds on:** `server/internal/pdfdoc` and `server/internal/report` (PDF
  and CSV output with the standard library only)

## Context

Founder issue #149 asks for every report "als PDF und CSV/XLSX". PDF and CSV
exist; XLSX is missing. Clubs that today "work with a few Excel sheets"
(`LEITLINIE.md`) open the CSV in Excel or LibreOffice, which brings three
problems:

- Excel guesses the separator and the encoding from the locale, so a
  comma-separated UTF-8 file often opens as one column or with broken
  umlauts.
- Amounts and dates arrive as text and have to be converted by hand; the CSV
  uses a decimal point, German Excel expects a comma.
- To stop a cell such as `=HYPERLINK(...)` from running as a formula, the CSV
  puts an apostrophe in front of formula-like values (see "Existing CSV
  output" below). That apostrophe is visible data, e.g. `'+49 431` for a
  phone number.

XLSX (Office Open XML SpreadsheetML) solves all three: the cell type is part
of the file, so numbers and dates are typed, text is text, and the display
follows the reader's locale. The open question is how to write it. The only
Go library in wide use is excelize; the server today has eight direct
dependencies and writes PDF (`pdfdoc`) and CSV without any library.

## Decision

### 1. Own writer on `archive/zip` and `encoding/xml`

The server writes XLSX with a small package `server/internal/xlsx` that uses
only the Go standard library (`archive/zip`, `encoding/xml`, `strconv`,
`time`, `unicode`, `unicode/utf8`, `unicode/utf16`). No new module enters `go.mod`. The package only
writes; the app never reads or imports XLSX files (see section 7).

### 2. Scope of the format

One file holds exactly what the CSV of the same report holds, nothing more:

- **One worksheet per report**, with the report's rows in the same order as
  the CSV. Reports whose CSV has several blocks (census: whole club, then per
  section) keep them in one sheet, as the CSV does. Total rows stay plain
  values, never `SUM()`.
- **Header row in bold**, in the request language (same labels as the CSV).
- **Typed cells**, chosen per column in code, never guessed from the text:
  - *text*: inline string;
  - *integer* (member number, counts, quantity): number, format `0`
    (built-in `numFmtId` 1);
  - *amount* (from `int64` cents): number, format `#,##0.00` (built-in
    `numFmtId` 4). The decimal text is built from the cents with integer
    arithmetic, not via `float64` formatting;
  - *date* (calendar date without time and time zone): serial number of the
    1900 date system (days since 1899-12-30), format `numFmtId` 14, which
    Excel and LibreOffice show as the reader's short date. A date before
    1900-03-01 (Excel's fictitious 1900-02-29 makes earlier serials wrong)
    is written as ISO text `YYYY-MM-DD`.
  A value that is empty or not known (e.g. no purchase date) is an empty
  cell. A cell that holds several values (e.g. several open loans joined
  with "; ") is text. When a column's type is unclear, it is text.
- **Types are enforced by the package API.** Number and date cells accept
  only typed values, never strings: an integer cell is built from an
  `int64`, an amount cell from the package's amount type (`int64` cents), a
  date cell from the package's date type (year, month, day, no time and no
  time zone). There is no constructor that turns a string into a number or a
  date cell; a string can only become a text cell. So a report cannot write
  text into a numeric cell by mistake, and user text can never become a
  number, a date or anything other than an inline string.
- **No formulas, no charts, no images, no hyperlinks, no comments, no
  macros** (`.xlsx`, never `.xlsm`), **no external links or data
  connections, no defined names, no further sheets.** Print-template
  settings (logo, colours, footer) apply to PDF only.
- **No document properties.** The package has no `docProps/core.xml` or
  `docProps/app.xml`, so the file carries no author, user name, computer
  name, app version or timestamp.

### 3. Package layout

The ZIP holds exactly these parts, in this order, Transitional namespaces
(`http://schemas.openxmlformats.org/spreadsheetml/2006/main`), which every
spreadsheet program reads:

| Part | Content |
|---|---|
| `[Content_Types].xml` | defaults for `rels` and `xml`, overrides for workbook, sheet and styles |
| `_rels/.rels` | office document relationship to `xl/workbook.xml` |
| `xl/workbook.xml` | one `<sheet>` with the sheet name, `r:id` to the sheet |
| `xl/_rels/workbook.xml.rels` | relationships to the sheet and the styles |
| `xl/worksheets/sheet1.xml` | `<sheetData>` with the rows |
| `xl/styles.xml` | two fonts (normal, bold) and the cell formats of section 2 and 4 |

Rules for the writer:

- Strings are **inline strings** (`t="inlineStr"`, `<is><t>`), no shared
  strings table. Every `<t>` carries `xml:space="preserve"`, so leading and
  trailing spaces survive.
- Every cell carries its reference (`r="B7"`).
- Every text value goes through these steps **in this fixed order**:
  1. **Replace invalid characters.** Invalid UTF-8 and characters XML 1.0
     does not allow (control characters other than tab, line feed and
     carriage return) become U+FFFD.
  2. **Truncate.** Excel's cell limit is **32,767 UTF-16 code units**, not
     bytes and not runes. A longer text is cut to at most that many code
     units, only at whole-character boundaries: a character outside the
     Basic Multilingual Plane (e.g. an emoji, two code units) is either kept
     whole or dropped whole, never split into half a surrogate pair. A cut
     text ends with "…" (U+2026, one code unit, counted within the limit),
     so the cut is visible in the cell. The cut is measured on the
     unescaped text, because the limit applies to what the reader shows.
  3. **`_x` escaping.** SpreadsheetML reads `_xHHHH_` in a string as an
     escaped character, with the hex digits in upper or lower case. A
     literal `_x` followed by four hex digits (`0-9`, `A-F`, `a-f`, matched
     case-insensitively) and `_` in user text is therefore written with its
     underscore escaped as `_x005F_`, so the reader sees the original text
     (`_x0041_` stays `_x0041_`, not `A`; `_x00e4_` stays `_x00e4_`, not
     `ä`).
  4. **XML escaping** with `encoding/xml` (`xml.EscapeText`).
  Escaping after truncation can make the stored XML longer than 32,767
  units; that is correct, because the reader unescapes before it counts.
  The truncation touches only the exported copy; the data in the app is
  unchanged.
- More than 1,048,576 rows or 16,384 columns is an error, not a truncated
  file.
- The sheet name is the translated report name, cut to 31 characters (at a
  character boundary, as above), with `: \ / ? * [ ]` replaced by `-` and no
  leading or trailing apostrophe. If nothing is left after that, or the
  result is `History` in any letter case (Excel reserves that name), the
  sheet is named `Report`.
- ZIP entries use Deflate and a fixed modification time, so the same input
  gives the same bytes (stable tests, no local time in the file).
- The file is built in memory and sent like the CSV: `Content-Type:
  application/vnd.openxmlformats-officedocument.spreadsheetml.sheet`,
  `Content-Disposition: attachment; filename="<report>.xlsx"`,
  `Cache-Control: no-store`.

### 4. Formula injection

A spreadsheet cell runs as a formula only if the file says so. In SpreadsheetML
that is an `<f>` element; the writer has no code path that emits `<f>`, and
the tests check that no `<f>` occurs in any sheet. Every text value is an
inline string, whatever it starts with, so `=HYPERLINK(...)`, `+49 431`,
`-1` or `@SUM(A1)` open as the text they are.

On top of that, a text value is **formula-like** when it starts with a tab,
carriage return or line feed, or when its first character after skipping
leading whitespace (Unicode `IsSpace`), format characters (Unicode category
`Cf`, e.g. zero-width space U+200B, left-to-right mark U+200E) and the byte
order mark U+FEFF is one of `=`, `+`, `-`, `@` or their full-width forms
`＝` (U+FF1D), `＋` (U+FF0B), `－` (U+FF0D), `＠` (U+FF20). The rule is
deliberately generous: a `quotePrefix` on a harmless text costs nothing, a
missed one can turn an edited cell into a formula. It is broader than
`csvsafe.Cell` (#476), which changes the visible CSV value and is therefore
kept narrower. A formula-like text cell gets a
cell format with `quotePrefix="1"`. That is what Excel itself sets when a
user types a leading apostrophe: the cell shows the text unchanged, without
an apostrophe, and stays text when someone later edits it and presses Enter.
Without it, editing such a cell in Excel would turn it into a formula.

Unlike the CSV, the XLSX value itself is never changed: no apostrophe is
added, so `+49 431` stays `+49 431`.

What the app cannot prevent: a user who saves the XLSX as CSV in a
spreadsheet program gets the raw text back, without protection. That is the
same as for any spreadsheet and outside the app.

### 5. Endpoints

Every report endpoint that offers `format=csv` accepts `format=xlsx` with the
same access checks, the same columns and the same data scopes; the format
changes the encoding, never what a role may see. That covers the reports in
`server/internal/report`: member list, cash report, outstanding fees, census,
inventory and voting roll. The other CSV downloads (attendance, jubilees,
mail recipient lists) may use the same writer later; they are not part of
this milestone. `openapi.yaml` describes `xlsx` with each endpoint.

### 6. Tests the writer needs

Go tests in `server/internal/xlsx` open the produced bytes with
`archive/zip`, parse every part with `encoding/xml` and check:

- the part list and content types of section 3, nothing else in the ZIP;
- cell types and styles: integers, amounts (including negative and large
  values, exact cents), dates (including 1900-03-01 and an earlier date as
  text), empty cells, bold header;
- escaping: `& < > " '`, umlauts, emoji, leading and trailing spaces, line
  breaks, control characters, invalid UTF-8, `_x0041_` and `_x00e4_` (both
  kept literally);
- formula injection: values starting with `=`, `+`, `-`, `@`, their
  full-width forms, tab, CR, LF, and with whitespace, a zero-width space or a
  BOM before them are inline strings with the `quotePrefix` format and
  unchanged text; no `<f>` anywhere;
- truncation: a text over the limit is cut to at most 32,767 UTF-16 code
  units ending in "…"; an emoji whose two code units straddle the limit is
  dropped whole, never split; invalid characters are replaced before the
  cut;
- sheet name rules (including an empty name after sanitising and
  `History`), the row and column limits;
- identical output for identical input.

Opening the files in Excel and LibreOffice is a manual check in the
implementation PR; CI cannot do it.

### 7. Not part of this decision

- Reading or importing XLSX. Parsing foreign ZIP and XML files (zip bombs,
  path traversal in entry names, XML entity expansion) is a different attack
  surface and would need its own ADR.
- Formulas, charts, several sheets per file, column widths beyond a fixed
  default, auto filter, frozen panes. They can come later within this format
  if clubs ask; formulas would need a new decision because they reopen
  section 4.

## Existing CSV output

The issue asks whether the CSV downloads are protected against formula
injection. Result of the code check (state of `main` on 2026-12-21):

- **Protected in principle.** `server/internal/report` (`csvSafe` in
  `members.go`) and `server/internal/handlers` (`csvSafe` in `honors.go`)
  put an apostrophe in front of any cell that starts with tab or a line
  break, or whose first character after leading whitespace is `=`, `+`, `-`
  or `@`. Member list, cash report, outstanding fees, census, inventory,
  voting roll, attendance (event title, names), jubilees (names) and the
  mail recipient lists (names, e-mail, address) pass every user-text cell
  through it. Both functions have table tests. Cells written without it are
  generated values: numbers, amounts, dates, fixed or translated labels and
  enum values validated by the API.
- **Gap: attendance status.** The attendance CSV
  (`handlers/attendance.go`) writes `event_attendance.status` as it is in
  the database. The API accepts only the three known values
  (`store.ValidAttendanceStatus`), but the column has no `CHECK` constraint
  and rows that arrive through sync are not validated, so a signed change
  from a device with the `members.core` scope can put any text there,
  including a formula. The risk is low (it needs an enrolled, authorised
  device), but the cell should be neutralised (or mapped to the known
  values) like every other text cell. This is issue #476, fixed by PR #477.
- **Inconsistency: two `csvSafe` functions.** The handler version trims only
  ASCII whitespace before it looks for a formula character, the report
  version trims all Unicode whitespace. One shared function with the
  stricter rule removes the difference; this is part of the same issue #476
  (PR #477, `csvsafe.Cell`).

The XLSX writer does not depend on these fixes: section 4 protects XLSX by
cell type, independent of `csvSafe`.

## Consequences

**Positive**
- Clubs get typed, locale-aware spreadsheets without a new dependency, a new
  licence or a new supply-chain risk.
- The file contains only the report data: no metadata, no formulas, no
  external references.
- Formula-like text is safe on open and on later editing, and stays
  unchanged (no visible apostrophe as in the CSV).

**Negative / risks**
- The team maintains a few hundred lines of format code. SpreadsheetML is
  large; the subset of section 3 is small and stable since 2006, but a
  reader that rejects it would show only in manual tests.
- Each report needs typed rows next to its CSV strings (issue "XLSX für alle
  Berichte: Server"); a column with the wrong type would show as text or a
  wrong number, not as a security problem.
- Texts over 32,767 UTF-16 code units are cut in the export (marked with
  "…").

## Alternatives considered

| Alternative | Why rejected |
|---|---|
| excelize | Large library with reading, encryption, formula engine, charts and pictures, which the app would not use but would have to review on every update; pulls several further modules into `go.mod` (among them OLE compound-file and formula parsers and parts of `golang.org/x`); a new runtime dependency needs its own security review; the needed subset is small |
| Other Go XLSX libraries (e.g. tealeg/xlsx) | Same dependency and review cost, weaker maintenance |
| CSV only, with BOM and semicolon | Fixes encoding and separator for German Excel, but not typing, other locales or the visible apostrophe |
| OpenDocument spreadsheet (`.ods`) | Same effort to write, but users and #149 ask for Excel; Excel's ODS support is weaker |
| SpreadsheetML 2003 (`.xml`) or an HTML table saved as `.xls` | Excel warns that format and extension do not match; outdated |
| Generating the file in the frontend with a JS library | New frontend dependency; reports would be built twice, and the access checks belong on the server |
| Shared strings table | More code and an index to keep consistent; inline strings are valid and read by Excel, LibreOffice and Numbers |
| Apostrophe in the XLSX value, as in the CSV | Changes the data visibly; the cell type and `quotePrefix` protect without it |

## Hard limits

- **No cost.** Only the Go standard library; no service, account or new
  dependency.
- **User data belongs to the user.** The XLSX is built in memory on the
  device and handed to the user as a download, like CSV and PDF. No network
  traffic, no temporary files, no metadata about the user or the device in
  the file.
- **Security first.** No formulas, macros or external links in the file;
  formula-like text is typed as text and protected against re-evaluation;
  the app never parses XLSX.
