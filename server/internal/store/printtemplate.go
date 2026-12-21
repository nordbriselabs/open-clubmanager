package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// printTemplateQuery reads the template without loading any column
// unguarded (ADR 0007 section 6): every value is checked by type (typeof
// looks only at the record header) and, for text and blobs, by length before
// it reaches Go. A value that fails comes back as NULL.
//
// Bounds: the free text fields get four times their character limit (club
// name 120 -> 480, footer 200 -> 800); the exact limits are checked in Go
// afterwards. accent_color is bounded by "#rrggbb" (7). font has a small
// fixed bound of 16, above the longest valid value "helvetica" (9); Go then
// accepts only the exact values. logo_png is bounded by 3 MiB (3145728
// bytes, printtemplate.MaxStoredBytes); length of a blob comes from the
// record header, so an oversized blob is never loaded.
const printTemplateQuery = `SELECT
  CASE WHEN typeof(club_name)    = 'text' AND length(club_name)    <= 480 THEN club_name    END,
  CASE WHEN typeof(footer)       = 'text' AND length(footer)       <= 800 THEN footer       END,
  CASE WHEN typeof(accent_color) = 'text' AND length(accent_color) <= 7   THEN accent_color END,
  CASE WHEN typeof(font)         = 'text' AND length(font)         <= 16  THEN font         END,
  CASE WHEN typeof(page_numbers) = 'integer' THEN page_numbers END,
  typeof(logo_png),
  CASE WHEN typeof(logo_png) = 'blob' THEN length(logo_png) END,
  CASE WHEN typeof(logo_png) = 'blob' AND length(logo_png) <= 3145728 THEN logo_png END,
  CASE WHEN typeof(logo_width)  = 'integer' THEN logo_width  END,
  CASE WHEN typeof(logo_height) = 'integer' THEN logo_height END,
  CASE WHEN typeof(updated_at)  = 'text' AND length(updated_at) <= 64 THEN updated_at END
FROM print_template WHERE id = 1`

// StoredPrintTemplate is the print template row as the guarded query returns
// it. A nil field is missing or failed its type or size check; the caller
// checks every present value again before using it.
type StoredPrintTemplate struct {
	ClubName    *string
	Footer      *string
	AccentColor *string // nil also when no accent colour is set
	Font        *string
	PageNumbers *int64
	// LogoType is SQLite's type of logo_png: "null" without a logo, "blob"
	// for a logo, anything else for a wrong type.
	LogoType   string
	LogoLength *int64
	// Logo holds the logo bytes only if they are a blob of at most 3 MiB.
	Logo       []byte
	LogoWidth  *int64
	LogoHeight *int64
	UpdatedAt  time.Time
}

// PrintTemplateFields are the values of the template without the logo, as
// they are written. AccentColor "" is stored as NULL.
type PrintTemplateFields struct {
	ClubName    string
	AccentColor string
	Font        string
	Footer      string
	PageNumbers bool
}

// GetPrintTemplate reads the print template with the guarded query. It
// returns ErrNotFound when the database has no template row.
func (s *Store) GetPrintTemplate(ctx context.Context) (StoredPrintTemplate, error) {
	var t StoredPrintTemplate
	var name, footer, color, font, updated sql.NullString
	var pageNumbers, logoLen, width, height sql.NullInt64
	err := s.db.QueryRowContext(ctx, printTemplateQuery).Scan(
		&name, &footer, &color, &font, &pageNumbers, &t.LogoType, &logoLen, &t.Logo, &width, &height, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, err
	}
	str := func(v sql.NullString) *string {
		if !v.Valid {
			return nil
		}
		return &v.String
	}
	num := func(v sql.NullInt64) *int64 {
		if !v.Valid {
			return nil
		}
		return &v.Int64
	}
	t.ClubName, t.Footer, t.AccentColor, t.Font = str(name), str(footer), str(color), str(font)
	t.PageNumbers, t.LogoLength, t.LogoWidth, t.LogoHeight = num(pageNumbers), num(logoLen), num(width), num(height)
	if updated.Valid {
		t.UpdatedAt = parseTime(updated.String)
	}
	return t, nil
}

// SavePrintTemplate creates the template row or replaces its fields. The
// logo stays as it is. The fields must be checked by the caller.
func (s *Store) SavePrintTemplate(ctx context.Context, f PrintTemplateFields) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO print_template (id, club_name, accent_color, font, footer, page_numbers, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET club_name = excluded.club_name, accent_color = excluded.accent_color,
			font = excluded.font, footer = excluded.footer, page_numbers = excluded.page_numbers,
			updated_at = excluded.updated_at`,
		f.ClubName, nullIfEmpty(f.AccentColor), f.Font, f.Footer, boolInt(f.PageNumbers), db.Now())
	return mapErr(err)
}

// SetPrintTemplateLogo stores a re-encoded logo. Without a template row, the
// row is created with initial (the default template, which carries the club
// name of the app preference), so uploading a logo first loses no name.
func (s *Store) SetPrintTemplateLogo(ctx context.Context, png []byte, width, height int, initial PrintTemplateFields) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO print_template (id, club_name, accent_color, font, footer, page_numbers, logo_png, logo_width, logo_height, updated_at)
		VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET logo_png = excluded.logo_png, logo_width = excluded.logo_width,
			logo_height = excluded.logo_height, updated_at = excluded.updated_at`,
		initial.ClubName, nullIfEmpty(initial.AccentColor), initial.Font, initial.Footer, boolInt(initial.PageNumbers),
		png, width, height, db.Now())
	return mapErr(err)
}

// RemovePrintTemplateLogo removes the logo. Without a template row there is
// nothing to remove and nothing is created.
func (s *Store) RemovePrintTemplateLogo(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE print_template SET logo_png = NULL, logo_width = NULL, logo_height = NULL, updated_at = ? WHERE id = 1`,
		db.Now())
	return mapErr(err)
}

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
