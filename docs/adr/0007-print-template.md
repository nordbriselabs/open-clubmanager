# ADR 0007: Print template for report PDFs

- **Status:** Accepted
- **Date:** 2026-12-21
- **Issue:** #463 (milestone "Druckvorlage und Berichte abrunden", #460;
  idea #350); implementation: "pdfdoc: Bilder einbetten" and
  "Druckvorlage: Speicherung und API"
- **Builds on:** [ADR 0001](0001-collaboration-and-sync-architecture.md)
  (one SQLite per device, local tables)

## Context

Report PDFs (`server/internal/pdfdoc`) are plain today: Helvetica text on A4,
and an optional header line with the club name. The club name is the app
preference `printClubName` (`server/internal/handlers/preferences.go`). App
preferences live in the server config file, not in the database, so the name
is not in a backup, and every database opened on the device (database switch)
prints the same name.

Clubs want their printouts to look like the club's own letters: a logo, the
club name, an accent colour, a font, a footer line and page numbers. This
ADR fixes, before any code is written, where such a **print template** is
stored, how it is checked, and how it reaches the PDF.

Two things make this more than a settings page:

- **The logo is an untrusted file.** It comes from wherever the user found
  it. Image decoders are a classic attack surface (decompression bombs, huge
  dimensions, malformed chunks), and image files carry metadata that does not
  belong in a printout sent to members or authorities: GPS position, camera
  serial number, author name, editing history, embedded thumbnails.
- **A restored backup is untrusted too.** `RestoreDatabase` accepts a ZIP
  that anyone could have crafted. Whatever the template table holds must be
  checked again when it is used, not only when the API writes it.

## Decision

### 1. Storage: one local table in the club database

The template is stored in a new **local table** `print_template` (listed in
`db.LocalTables`, never in `db.SyncedTables`), created by a new goose
migration. It holds at most one row:

| Column | Type | Content |
| --- | --- | --- |
| `id` | `INTEGER PRIMARY KEY CHECK (id = 1)` | Always 1: one template per database |
| `club_name` | `TEXT NOT NULL` | Club name, may be empty |
| `accent_color` | `TEXT` | `#rrggbb` or `NULL` (no accent, black lines as today) |
| `font` | `TEXT NOT NULL` | `helvetica` or `times` |
| `footer` | `TEXT NOT NULL` | Footer line, may be empty |
| `page_numbers` | `INTEGER NOT NULL` | 0 or 1 |
| `logo_png` | `BLOB` | The re-encoded logo (section 3) or `NULL` |
| `logo_width`, `logo_height` | `INTEGER` | Pixel size of `logo_png`, `NULL` without logo |
| `updated_at` | `TEXT NOT NULL` | `db.TimeLayout` |

Why this place:

- **Backups need no format change.** `BackupDatabase` copies the whole
  database with `VACUUM INTO`; the template, logo included, is in every
  backup and every pre-migration and pre-restore copy without any change to
  the backup format or the restore path.
- **The template belongs to the club, not to the device.** With the database
  switch, two clubs on one device get two templates. The config file stays
  for device settings.
- **It is not synced.** The template is a local table, so it is never part of
  a segment, a snapshot or a scope, and the sync schema version does not
  change. Joining a club (`ClearSyncedData`) clears only synced tables, so the
  template survives a join. Sharing one template between board members is out
  of scope (see Alternatives); each device sets its own.
- **Fixed key instead of UUIDv7.** The UUIDv7 rule of `docs/data-model.md`
  exists so that rows created on different devices never collide in sync. A
  local single-row table has no such need, and `CHECK (id = 1)` makes a second
  row impossible.

`docs/data-model.md` lists the table under *local only* in the same pull
request as the migration.

### 2. Fields and their checks

Every field is checked when the API writes it and **again when a PDF is
rendered** (section 6), with the same functions. Text fields are single
lines: control characters are refused, the value is stored trimmed.

- **Club name:** at most 120 characters (as `printClubName` today).
- **Footer:** at most 200 characters.
- **Accent colour:** exactly `#` followed by six hex digits, stored lower
  case. Used for the header rule and table header lines. It is parsed into
  three numbers, and only these numbers are written into the content stream
  (`r g b RG`); the stored string itself never reaches the PDF.
- **Font:** only the built-in PDF standard fonts, which need no font file in
  the PDF and no font file in the app: `helvetica` (Helvetica,
  Helvetica-Bold) or `times` (Times-Roman, Times-Bold), both with
  `WinAnsiEncoding` as today. Any other value is refused. No font files are
  uploaded or embedded.
- **Page numbers:** on or off. When on, every page gets "Seite *n* von *m*"
  in the footer area, in the language the report text uses; `pdfdoc` knows
  the page count when it renders (`Doc.Bytes`).
- **Logo:** section 3.

Text reaches the PDF only through `pdfdoc.WinAnsi`, which escapes `(`, `)`
and `\` and replaces characters outside WinAnsi, as for all report text
today. Layout widths for Times use their own average character width, not
Helvetica's.

Without a row, reports look exactly as today (section 5).

### 3. Logo: accepted files and re-encoding

The server accepts the logo as an upload of raw bytes and handles it in this
order. Each step fails closed: the upload is refused with a message the UI
translates, and the stored template stays unchanged.

1. **Size.** The request body is read through `http.MaxBytesReader` with a
   limit of **1 MiB**; a larger file is refused before it is fully read.
2. **Format by content.** Only **PNG** and **JPEG** are accepted, recognised
   by their magic bytes (`\x89PNG\r\n\x1a\n`, `\xff\xd8\xff`), not by file
   name or `Content-Type`. SVG, GIF, WebP, TIFF, HEIC, PDF and everything else
   are refused. The decoder is chosen directly by the recognised format
   (`png.DecodeConfig`/`png.Decode`, `jpeg.DecodeConfig`/`jpeg.Decode`), so a
   decoder registered elsewhere in the binary for `image.Decode` can never be
   reached by an upload.
3. **Dimensions before decoding.** `DecodeConfig` reads only the header. Width
   and height must each be between 1 and **2000** pixels; otherwise the file
   is refused before any pixel buffer is allocated. This bounds memory to
   2000 × 2000 pixels however well the data compresses.
4. **Decode.** The full image is decoded once. Its bounds must equal the
   dimensions from step 3; a decoder error refuses the file.
5. **Normalise.** The pixels are converted to 8-bit RGB, plus an 8-bit alpha
   channel only if at least one pixel is not fully opaque (palette,
   grayscale, 16-bit and CMYK/YCbCr input all end up here). Alpha is stored
   un-premultiplied. Colour profiles are not kept; pixels are taken as sRGB.
6. **Scale down.** If the longer side exceeds **800 pixels**, the image is
   scaled down to 800 pixels on that side by area averaging (a few lines of
   own code; no new dependency). 800 pixels give more than 400 dpi at a print
   width of 5 cm, which is more than a letterhead logo needs, and keep the
   stored image and every PDF small.
7. **Re-encode.** The result is encoded as a new PNG with Go's encoder and
   stored in `logo_png` with its width and height. If the PNG exceeds 3 MiB
   (not reachable for 800 × 800 RGBA, kept as a guard), it is refused.

**The original file is never stored and never reaches a PDF.** Only the new
PNG built from decoded pixels is kept. It contains no EXIF, XMP, IPTC, ICC,
text chunks, thumbnails or trailing data of the original, because none of
them is copied: the encoder writes only the chunks it creates. The handler
does not write the upload to disk; it is held in memory for the request and
dropped.

Removing the logo sets `logo_png`, `logo_width` and `logo_height` to `NULL`.
Thanks to `secure_delete=ON` the old bytes are overwritten in the database
file; copies in earlier backups stay, as for all data.

### 4. Embedding in the PDF

`pdfdoc` gets an image object, used for the logo (implementation issue
"pdfdoc: Bilder einbetten"):

- The stored PNG is decoded (with the checks of section 6) and written as
  **one image XObject** per document, referenced from the resources of every
  page that shows it, not copied per page:
  `<< /Type /XObject /Subtype /Image /Width w /Height h /ColorSpace /DeviceRGB
  /BitsPerComponent 8 /Filter /FlateDecode /Length n >>`, the stream being the
  raw RGB rows compressed with `compress/zlib` (FlateDecode is zlib).
- **Alpha** goes into a second image XObject with `/ColorSpace /DeviceGray`,
  `/BitsPerComponent 8`, `/Filter /FlateDecode`, referenced as `/SMask` from
  the colour image. An opaque logo has no SMask. Soft masks are part of PDF
  1.4, the version `pdfdoc` already writes, so the header does not change.
- The logo is drawn with `q w 0 0 h x y cm /Im1 Do Q` in the top margin, scaled
  to a fixed maximum height in points and keeping its aspect ratio; the club
  name moves to its right. Only numbers computed by `pdfdoc` go into the
  operators.
- No JPEG is passed through as `DCTDecode`: that would carry the original's
  bytes, and with them any data hidden in them, into the PDF.

### 5. Taking over `printClubName`

The config value is not moved or deleted; the table takes over without any
step that could lose it:

- **Reading.** The club name for a report is `print_template.club_name` if
  the row exists, otherwise the config value `printClubName` as today. An
  empty name in an existing row means "no name"; it does not fall back to the
  config.
- **Writing.** The first save of the template creates the row. The settings
  page shows the config value as the initial club name while no row exists,
  so saving keeps it. From then on this database uses its own row.
- **The config value stays.** It is not deleted or changed, so a database
  without a row (a new database, a switched-to database, an older backup) still
  prints the name as before, and nothing depends on a one-time migration that
  could be interrupted. The new version no longer writes the key; `GET` of the
  app preferences still returns it. Removing it from the config later would
  need its own decision.

This is the same behaviour as today for every database that has no
template, so the update needs no manual step and no update note.

### 6. Values read from the database are checked again

A database can come from a restored backup made by someone else, or be
edited by hand. Before a PDF is rendered, every template value is checked
with the functions of section 2; the logo additionally runs through steps 3
to 5 of section 3 on the stored bytes (PNG magic bytes, `png.DecodeConfig`
with at most 800 × 800 pixels, size at most 3 MiB, decode, bounds match the
stored width and height). A value that fails is **left out** of the PDF (no
logo, black instead of the colour, Helvetica, no footer) and logged without
its content; the report itself is still produced, because a broken template
must not stop the treasurer from printing. The settings page shows the
template as stored and offers to replace or remove the broken part.

### 7. Backups, restores and database switch

- **Backup:** the template is part of the database file; nothing to do.
- **Restoring an older backup without the table:** the restore opens the
  database with `db.Open`, which applies the migrations, so the table is
  created empty. The restored database then has no template and prints as
  section 5 describes (config club name, no logo, Helvetica, no footer, no
  page numbers). The template of the replaced database is not carried over:
  the backup may be of another club, and a wrong logo on official letters is
  worse than none. The template stays in the pre-restore copy
  (`club.pre-restore-….db`) for 30 days. The user guide says that a template
  has to be set again after restoring a backup from before this version.
- **Restoring a backup with a template:** the restored template is used,
  checked as in section 6.
- **Restoring a newer backup into an older app** is refused by the existing
  newer-schema check; nothing new here.
- **Database switch:** each database has its own template.
- **Pre-migration backups and their rotation** carry the table like any other.

### 8. API, roles and limits

Only `ADMIN` may change the template, as for `printClubName` today, because
it applies to everyone who prints on this device; every logged-in role may
read it for the preview. The logo has its own endpoints (upload, remove), so
the template's JSON never carries image bytes. The API listens on
`127.0.0.1` as always. Endpoints, OpenAPI and UI are part of the
implementation issue "Druckvorlage: Speicherung und API", including tests at
least for: each refused format (GIF, SVG, WebP, a PNG renamed to `.jpg` is
accepted by content, a text file renamed to `.png` is refused), a file of
1 MiB + 1 byte, a PNG and a JPEG of 2001 pixels in one dimension (refused
without decoding the pixels), a decompression bomb (small file, large
dimensions), a JPEG with EXIF GPS data (the stored PNG and the PDF contain
neither the EXIF block nor the original bytes), a PNG with alpha (SMask
present) and without (no SMask), scaling of a 2000-pixel image to 800, a
broken logo and an invalid colour written directly into the table (report
produced without them), an older backup restored (table empty, config name
printed), and the fallback order of section 5.

## Alternatives considered

| Alternative | Why rejected |
| --- | --- |
| Keep the template in the config file, like `printClubName` | Not in backups, and the same template for every database on the device; a logo in a JSON config file would also need base64 and a size rule of its own. |
| Logo as a file next to the database | A second file that backup, restore, the database switch and the cleanup of copies would all have to know; the backup format would change. |
| Synced table in the `admin` scope | Needs a sync schema change, an upcaster and the security review of a new synced blob for a cosmetic setting; out of scope for this milestone (#463 "Nicht dabei"). Can be added later as its own decision. |
| Store the original file and strip metadata | Stripping means parsing every metadata variant of two formats correctly; re-encoding from pixels keeps only what the encoder writes, so nothing can be missed. |
| Pass JPEG through as `DCTDecode` | Smaller PDFs for photos, but it carries the original bytes into every PDF, metadata included, and needs a JPEG parser that understands everything a JPEG can hide. |
| Allow SVG | SVG is a document format with scripts, external references and entities; a safe renderer is a large dependency. |
| Allow GIF, WebP, HEIC | No real need for a logo; each extra decoder is extra attack surface, and WebP or HEIC would need a dependency. |
| Embed TrueType or OpenType fonts | Font files are another untrusted format, subsetting is complex, and the size of every PDF grows; the standard fonts cover German and French with WinAnsi. |
| `golang.org/x/image/draw` for scaling | A new dependency for one area-average loop. |
| Copy `printClubName` into the table at the first start and delete it from the config | Needs a migration step that can be interrupted, and with the database switch the name could land in the wrong club's database; the read fallback of section 5 loses nothing. |
| Carry the template over when restoring an older backup | The backup may belong to another club; a wrong letterhead is worse than none. |

## Consequences

**Positive**
- Printouts can carry the club's logo, colour, font, footer and page numbers.
- The template is in every backup without a format change, and each club
  database has its own.
- Metadata of the logo file (GPS, camera, author) never reaches the database,
  a backup or a PDF.
- Decoding is bounded by size and dimensions before any pixel is allocated.
- Without a template, reports are unchanged; no update note is needed.

**Negative / risks**
- New code that parses untrusted image files and a new local table: tests of
  section 8 and the `security-reviewer`.
- Each board member sets the template on their own device; it is not shared.
- After restoring a backup from before this version, the logo and the other
  fields have to be set again (the club name still comes from the config).
- Re-encoding loses colour profiles and turns photos into larger PNGs; with
  the 800-pixel limit this stays below 3 MiB per logo.
- Only two font families; clubs with a house font cannot use it.

## Hard limits

- **User data belongs to the user.** The template stays in the local
  database and its backups. It is not synced and not sent anywhere; no
  network traffic is added. The metadata of the logo file is dropped before
  storage.
- **Security first.** Only two formats, checked by content; dimensions and
  size are checked before decoding; the original bytes are never kept or
  embedded; stored values are checked again before use, and a bad value is
  left out rather than written into the PDF.
- **No cost.** No service, account or new dependency: `image/png`,
  `image/jpeg`, `compress/zlib` and `net/http` are in the Go standard library.
