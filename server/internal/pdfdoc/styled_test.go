package pdfdoc

import (
	"bytes"
	"fmt"
	"image"
	"strings"
	"testing"
)

// TestNewStyledZeroIsNew: without a style a document is byte for byte the one
// New writes, with and without a header.
func TestNewStyledZeroIsNew(t *testing.T) {
	for _, header := range []string{"", "TV Musterstadt e.V."} {
		plain := New(false)
		plain.SetHeader(header)
		plain.Line(10, false, "Inhalt")
		styled := NewStyled(false, Style{Header: header}, func(p, n int) string { return "x" })
		styled.Line(10, false, "Inhalt")
		if !bytes.Equal(plain.Bytes(), styled.Bytes()) {
			t.Errorf("header %q: styled output differs", header)
		}
	}
}

func TestNewStyledAppliesEveryField(t *testing.T) {
	s := Style{
		Header:      "TV Musterstadt e.V.",
		Logo:        mustEncode(t, opaqueImage(40, 20)),
		Accent:      &RGB{R: 255},
		Font:        Times,
		Footer:      "Amtsgericht Musterstadt VR 1234",
		PageNumbers: true,
	}
	d := NewStyled(true, s, func(p, n int) string { return fmt.Sprintf("Seite %d von %d", p, n) })
	d.Line(10, false, "Inhalt")
	pdf := string(d.Bytes())
	for _, want := range []string{
		"(TV Musterstadt e.V.) Tj",
		"/Subtype /Image",
		"/Im1 Do",
		"1 0 0 RG",
		"/BaseFont /Times-Roman",
		"(Amtsgericht Musterstadt VR 1234) Tj",
		"(Seite 1 von 1) Tj",
		"/MediaBox [0 0 842 595]",
	} {
		if !strings.Contains(pdf, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestNewStyledPageNumbersNeedFlagAndLabel(t *testing.T) {
	label := func(p, n int) string { return "Seite" }
	off := NewStyled(false, Style{}, label)
	off.Line(10, false, "x")
	if bytes.Contains(off.Bytes(), []byte("(Seite) Tj")) {
		t.Error("page numbers printed although off")
	}
	noLabel := NewStyled(false, Style{PageNumbers: true}, nil)
	noLabel.Line(10, false, "x")
	plain := New(false)
	plain.Line(10, false, "x")
	if !bytes.Equal(noLabel.Bytes(), plain.Bytes()) {
		t.Error("page numbers without label changed the document")
	}
}

// TestEncodedImageIsSharedNotReencoded: one encoded logo serves several
// documents with identical image streams, and NewStyled leaves the encoded
// bytes as they are (no pixel work while a document is built).
func TestEncodedImageIsSharedNotReencoded(t *testing.T) {
	e, err := EncodeImage(opaqueImage(5, 3))
	if err != nil {
		t.Fatal(err)
	}
	if w, h := e.Size(); w != 5 || h != 3 {
		t.Fatalf("size %dx%d", w, h)
	}
	before := append([]byte(nil), e.rgb...)
	var outs [2][]byte
	for i := range outs {
		d := NewStyled(false, Style{Header: "Verein", Logo: e}, nil)
		d.Line(10, false, "x")
		outs[i] = d.Bytes()
	}
	if !bytes.Equal(outs[0], outs[1]) || !bytes.Contains(outs[0], []byte("/Im1 Do")) {
		t.Error("shared logo not embedded identically")
	}
	if !bytes.Equal(before, e.rgb) {
		t.Error("encoded logo changed by building documents")
	}
	if d := New(false); d.AddEncodedImage(nil) != nil {
		t.Error("nil encoded image added")
	}
}

func mustEncode(t *testing.T, img image.Image) *EncodedImage {
	t.Helper()
	e, err := EncodeImage(img)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestCharsUsesTheFontWidth(t *testing.T) {
	helv, times := New(false), New(false)
	times.SetFont(Times)
	if got := helv.Chars(445, 11, true); got != 445*100/(11*58) {
		t.Errorf("Helvetica bold: %d", got)
	}
	if h, tm := helv.Chars(445, 11, true), times.Chars(445, 11, true); tm <= h {
		t.Errorf("Times fits no more characters than Helvetica: %d <= %d", tm, h)
	}
	if helv.Chars(0, 10, false) != 0 || helv.Chars(10, 0, false) != 0 {
		t.Error("non-positive input must give 0")
	}
}
