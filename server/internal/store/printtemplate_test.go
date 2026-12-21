package store

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
)

func TestPrintTemplateSaveAndRead(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)

	if _, err := s.GetPrintTemplate(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("new database: err = %v, want ErrNotFound", err)
	}

	fields := PrintTemplateFields{ClubName: "TV Musterstadt e.V.", AccentColor: "#1a2b3c", Font: "times", Footer: "VR 1234", PageNumbers: true}
	if err := s.SavePrintTemplate(ctx, fields); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPrintTemplate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if *got.ClubName != fields.ClubName || *got.AccentColor != "#1a2b3c" || *got.Font != "times" || *got.Footer != "VR 1234" || *got.PageNumbers != 1 {
		t.Fatalf("read back %+v", got)
	}
	if got.LogoType != "null" || got.Logo != nil || got.LogoLength != nil || got.UpdatedAt.IsZero() {
		t.Fatalf("logo/updated of a template without logo: %+v", got)
	}

	// No accent colour is stored as NULL.
	fields.AccentColor, fields.PageNumbers = "", false
	if err := s.SavePrintTemplate(ctx, fields); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetPrintTemplate(ctx)
	if got.AccentColor != nil || *got.PageNumbers != 0 {
		t.Fatalf("after clearing the colour: %+v", got)
	}
}

func TestPrintTemplateLogo(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)

	// Removing without a row creates none.
	if err := s.RemovePrintTemplateLogo(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetPrintTemplate(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("remove created a row: %v", err)
	}

	// A logo uploaded before the template was saved creates the row with
	// the initial fields, here the club name from the app preference.
	png := []byte("\x89PNG fake bytes")
	if err := s.SetPrintTemplateLogo(ctx, png, 10, 5, PrintTemplateFields{ClubName: "Aus der Config", Font: "helvetica"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetPrintTemplate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if *got.ClubName != "Aus der Config" || *got.Font != "helvetica" || !bytes.Equal(got.Logo, png) ||
		got.LogoType != "blob" || *got.LogoLength != int64(len(png)) || *got.LogoWidth != 10 || *got.LogoHeight != 5 {
		t.Fatalf("after upload: %+v", got)
	}

	// Saving the fields keeps the logo; a new logo keeps the fields.
	if err := s.SavePrintTemplate(ctx, PrintTemplateFields{ClubName: "Neu", Font: "times"}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetPrintTemplateLogo(ctx, []byte("second"), 3, 4, PrintTemplateFields{ClubName: "ignored", Font: "helvetica"}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetPrintTemplate(ctx)
	if *got.ClubName != "Neu" || *got.Font != "times" || string(got.Logo) != "second" || *got.LogoWidth != 3 {
		t.Fatalf("after save and second upload: %+v", got)
	}

	if err := s.RemovePrintTemplateLogo(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ = s.GetPrintTemplate(ctx)
	if got.LogoType != "null" || got.Logo != nil || got.LogoWidth != nil || got.LogoHeight != nil || *got.ClubName != "Neu" {
		t.Fatalf("after remove: %+v", got)
	}
}

// TestPrintTemplateGuardedRead writes values directly into the table, as a
// crafted backup could, and checks that the guarded query returns NULL for
// them instead of loading them (ADR 0007 section 6). Run with the pure Go
// driver the app uses; it checks only what comes back, not memory use.
func TestPrintTemplateGuardedRead(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	if err := s.SavePrintTemplate(ctx, PrintTemplateFields{ClubName: "Verein", Font: "helvetica"}); err != nil {
		t.Fatal(err)
	}
	set := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.ExecContext(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}

	// A logo blob of 3 MiB + 1 byte: type and length are reported, the
	// bytes are not loaded.
	set(`UPDATE print_template SET logo_png = zeroblob(3145729), logo_width = 1, logo_height = 1`)
	got, err := s.GetPrintTemplate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.LogoType != "blob" || got.LogoLength == nil || *got.LogoLength != 3145729 || got.Logo != nil {
		t.Fatalf("oversized logo: type %q length %v loaded %d bytes", got.LogoType, got.LogoLength, len(got.Logo))
	}
	set(`UPDATE print_template SET logo_png = zeroblob(3145728)`)
	if got, _ = s.GetPrintTemplate(ctx); len(got.Logo) != 3145728 {
		t.Fatalf("logo at the bound not loaded: %d bytes", len(got.Logo))
	}

	// A TEXT value in logo_png is refused by its type, even with few
	// characters.
	set(`UPDATE print_template SET logo_png = 'PNG as text'`)
	if got, _ = s.GetPrintTemplate(ctx); got.LogoType != "text" || got.Logo != nil || got.LogoLength != nil {
		t.Fatalf("text logo: %+v", got)
	}

	// Blobs in integer columns, oversized texts, and a wrongly typed font.
	set(`UPDATE print_template SET page_numbers = zeroblob(1048576), logo_width = zeroblob(1048576), logo_height = 'twelve',
		club_name = ?, footer = ?, font = ?, accent_color = ?`,
		strings.Repeat("x", 481), strings.Repeat("y", 801), strings.Repeat("h", 17), "#1234567")
	got, err = s.GetPrintTemplate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got.PageNumbers != nil || got.LogoWidth != nil || got.LogoHeight != nil || got.ClubName != nil ||
		got.Footer != nil || got.Font != nil || got.AccentColor != nil {
		t.Fatalf("oversized or wrongly typed values came back: %+v", got)
	}
	set(`UPDATE print_template SET font = x'68656c766574696361', club_name = x'566572656966'`)
	if got, _ = s.GetPrintTemplate(ctx); got.Font != nil || got.ClubName != nil {
		t.Fatalf("blob font or blob name came back: %+v", got)
	}

	// Values at the SQL bounds are returned (Go checks the exact limits).
	set(`UPDATE print_template SET club_name = ?, footer = ?`, strings.Repeat("ä", 480), strings.Repeat("y", 800))
	if got, _ = s.GetPrintTemplate(ctx); got.ClubName == nil || got.Footer == nil {
		t.Fatalf("values at the SQL bounds not returned: %+v", got)
	}
}
