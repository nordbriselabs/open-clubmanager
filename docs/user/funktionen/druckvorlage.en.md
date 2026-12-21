---
routes:
  - /settings/print-template
---

# Print template

With the print template, the PDFs of Open ClubManager look like your club's letters: with logo, club name, accent colour, font, footer and page numbers. It applies to the [reports](berichte.md) and the other PDFs, such as the [invitation to the general meeting](mitgliederversammlung.md#invitation-as-pdf).

You open it under **Settings › Printouts › Open print template**.

![Print template](../assets/screenshots/settings-print-template.png){ .screenshot }

## Who may do what?

- Only **administrators** may change the template, because it applies to everyone who prints with this database.
- All other roles can only look at it.

## Logo

Click **Upload logo** and choose an image file. Allowed are:

- **PNG** or **JPEG** – other formats such as SVG, GIF, WebP or HEIC are refused. What counts is the content of the file, not its extension.
- at most **1 MB** in size
- at most **2000 × 2000 pixels**

Open ClubManager scales the image down to at most 800 pixels on its longer side and stores only a **newly created copy**. The original file is not stored. Details often hidden in photos – such as location, camera or author – therefore end up neither in the database nor in a PDF.

In the PDF the logo sits at the top left, at most about 1.3 cm high; the club name is to its right.

If the file does not fit, a message appears and the previous logo stays unchanged:

| Message | What to do |
|---|---|
| The file is too large | Make the image smaller or compress it more, e.g. save it as JPEG |
| This file format is not supported | Save the image as PNG or JPEG |
| The image is too large (pixels) | Scale the image down to at most 2000 pixels wide and high |
| The file is damaged | Open the image in an image editor and save it again |
| Another logo is being processed | Wait a moment and try again |

**Replace logo** uploads another image, **Remove logo** deletes it; the other values stay as they are.

If the page shows **Logo invalid**, the saved logo is damaged, for example after restoring an altered backup. It is then not printed. Replace or remove it.

## Header, footer and look

- **Club name** – appears at the top of every page, e.g. `TV Musterstadt 1880 e.V.`. At most 120 characters, no line break. If you leave it empty, the PDFs show no club name; the [invitation to the general meeting](mitgliederversammlung.md#invitation-as-pdf) cannot be created then.
- **Footer** – one line at the bottom of every page, e.g. address or bank details. At most 200 characters, no line break. Leave it empty for no footer.
- **Use an accent colour** – colours the rule below the header and the lines of table headers. Without an accent colour no lines are drawn, as before.
- **Font** – **Helvetica** (sans serif) or **Times** (serif). Both are available in every PDF viewer; you cannot upload fonts of your own.
- **Page numbers** – every page then shows "Page 1 of 3" at the bottom, in the language of the PDF.

Spaces at the start and end of the texts are removed. Finally click **Save**. A logo is saved as soon as it is uploaded, the other values only with **Save**.

## Sample page

With **Sample page as PDF** you see how the reports look with your template. Open ClubManager creates a page with logo, club name, accent colour, font, footer and page numbers, exactly as for the [reports](berichte.md). The PDF is downloaded like a report (`print-template-sample.pdf`).

- The page contains only **placeholder text**, no member or bank data. Every role can create it.
- It shows the **saved** template. If you changed something and have not saved it yet, the page points this out: click **Save** first.
- If **Another logo is being processed** appears, wait a moment and try again.

## Applies to this database

- The template is stored **in the database**, so it is part of every [backup](einstellungen.md#backup).
- If you work with several databases, each has its own template.
- In the [collaboration](../zusammenarbeit/index.md) the template is **not** passed on to other devices. Each board member sets it up on their own device.
- As long as no template has been saved for a database, the PDFs look as before, and the field shows the previous **club name for printouts**. The first save or the first uploaded logo takes it over into the template.
- If you restore a backup from a version **without** print template, the restored database has no template. Set it up again; the previous club name for printouts is still printed.
- If a saved value is invalid (for example after restoring an altered backup), the page names it in a notice. It is left out of the PDF, and the PDF is still created. Correct it and save.
