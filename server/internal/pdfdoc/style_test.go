package pdfdoc

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"io"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// sampleDoc builds a document that uses every feature pdfdoc had before
// styles and images: header, columns, wrapping, page breaks, a repeated table
// head and escaped text.
func sampleDoc(landscape bool) *Doc {
	d := New(landscape)
	d.SetHeader("TV Musterstadt (1880) e.V.")
	d.Line(16, true, "Mitgliederliste – Stand 2026 €")
	d.OnNewPage(func() { d.Row(9, true, Cell{Text: "Nr."}, Cell{X: 40, Text: "Name"}) })
	d.Row(9, true, Cell{Text: "Nr."}, Cell{X: 40, Text: "Name"})
	for i := 0; i < 120; i++ {
		d.Row(9, false, Cell{Text: strconv.Itoa(i)}, Cell{X: 40, Text: "Müller, Jörg \\ (Ä)"})
	}
	d.NeedSpace(3, 12)
	d.Line(10, false, strings.Repeat("Ein langer Absatz, der umbrochen wird. ", 12))
	return d
}

// TestOutputWithoutOptionsIsUnchanged pins the bytes pdfdoc wrote before
// accent colour, fonts, footer, page numbers and images existed. The hashes
// were taken from the code on main before this change.
func TestOutputWithoutOptionsIsUnchanged(t *testing.T) {
	for _, tc := range []struct {
		landscape bool
		want      string
	}{
		{false, goldenPortrait},
		{true, goldenLandscape},
	} {
		sum := sha256.Sum256(sampleDoc(tc.landscape).Bytes())
		if got := hex.EncodeToString(sum[:]); got != tc.want {
			t.Errorf("landscape=%v: output changed, sha256 %s, want %s", tc.landscape, got, tc.want)
		}
	}
}

const (
	goldenPortrait  = "159447437dd51553ef50305ab0b7e0a6781bf5def277c5baf888d38d996f4f3f"
	goldenLandscape = "50159f9f988bd63daf671ec01ae97e4ada8e29ad390f44b2892f7088a9c78aed"
)

// pdfObjects splits a pdfdoc PDF into its numbered objects and checks that
// every xref offset points at the object it names.
func pdfObjects(t *testing.T, pdf []byte) map[int][]byte {
	t.Helper()
	objs := map[int][]byte{}
	re := regexp.MustCompile(`(?m)^(\d+) 0 obj\n`)
	locs := re.FindAllSubmatchIndex(pdf, -1)
	for i, loc := range locs {
		n, _ := strconv.Atoi(string(pdf[loc[2]:loc[3]]))
		end := len(pdf)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		body := pdf[loc[1]:end]
		objs[n] = body[:bytes.LastIndex(body, []byte("\nendobj\n"))]
	}
	xref := bytes.LastIndex(pdf, []byte("\nxref\n"))
	if xref < 0 {
		t.Fatal("no xref")
	}
	lines := strings.Split(string(pdf[xref+1:]), "\n")
	for i := 1; i <= len(objs); i++ {
		off, err := strconv.Atoi(strings.Fields(lines[2+i])[0])
		if err != nil {
			t.Fatalf("xref line %d: %v", i, err)
		}
		if !bytes.HasPrefix(pdf[off:], []byte(fmt.Sprintf("%d 0 obj\n", i))) {
			t.Fatalf("xref offset of object %d is wrong", i)
		}
	}
	return objs
}

// streamData returns the dictionary and the raw stream bytes of an object.
func streamData(t *testing.T, obj []byte) (string, []byte) {
	t.Helper()
	i := bytes.Index(obj, []byte("\nstream\n"))
	if i < 0 {
		t.Fatalf("not a stream: %.80q", obj)
	}
	dict := string(obj[:i])
	rest := obj[i+len("\nstream\n"):]
	m := regexp.MustCompile(`/Length (\d+)`).FindStringSubmatch(dict)
	if m == nil {
		t.Fatalf("no length in %q", dict)
	}
	n, _ := strconv.Atoi(m[1])
	if n > len(rest) {
		t.Fatalf("/Length %d beyond the object", n)
	}
	// After the data only an optional end-of-line and the keyword follow.
	if tail := string(rest[n:]); tail != "endstream" && tail != "\nendstream" {
		t.Fatalf("/Length %d does not end at endstream: %q", n, tail)
	}
	return dict, rest[:n]
}

func inflate(t *testing.T, data []byte) []byte {
	t.Helper()
	r, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// imageObjects returns the object numbers of all image XObjects.
func imageObjects(objs map[int][]byte) []int {
	var out []int
	for n := 1; n <= len(objs); n++ {
		if bytes.Contains(objs[n], []byte("/Subtype /Image")) {
			out = append(out, n)
		}
	}
	return out
}

func opaqueImage(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 200, 255})
		}
	}
	return img
}

func TestOpaqueImageHasNoSMask(t *testing.T) {
	d := New(false)
	im, err := d.AddImage(opaqueImage(4, 2))
	if err != nil {
		t.Fatal(err)
	}
	d.DrawImage(im, 100, 200, 80, 80)
	objs := pdfObjects(t, d.Bytes())
	imgs := imageObjects(objs)
	if len(imgs) != 1 {
		t.Fatalf("want one image XObject, got %d", len(imgs))
	}
	dict, data := streamData(t, objs[imgs[0]])
	for _, want := range []string{"/Type /XObject", "/Width 4", "/Height 2", "/ColorSpace /DeviceRGB", "/BitsPerComponent 8", "/Filter /FlateDecode"} {
		if !strings.Contains(dict, want) {
			t.Errorf("image dict lacks %s: %s", want, dict)
		}
	}
	if strings.Contains(dict, "/SMask") {
		t.Errorf("opaque image has an SMask: %s", dict)
	}
	raw := inflate(t, data)
	if len(raw) != 4*2*3 {
		t.Fatalf("decoded %d bytes, want %d", len(raw), 4*2*3)
	}
	// Pixel (3,1) is the last one: R=3, G=1, B=200.
	if got := raw[len(raw)-3:]; !bytes.Equal(got, []byte{3, 1, 200}) {
		t.Errorf("last pixel %v", got)
	}
	// 4:2 into an 80 x 80 box keeps the aspect ratio: 80 x 40.
	if !bytes.Contains(objs[6], []byte("q 80 0 0 40 100 200 cm /Im1 Do Q")) {
		t.Errorf("image not drawn at the expected place: %s", objs[6])
	}
	if !bytes.Contains(objs[5], []byte("/XObject << /Im1 7 0 R >>")) {
		t.Errorf("page does not reference the image: %s", objs[5])
	}
}

func TestImageWithAlphaHasSMask(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 3, 3))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	img.SetNRGBA(1, 1, color.NRGBA{10, 20, 30, 128})
	img.SetNRGBA(2, 2, color.NRGBA{0, 0, 0, 0})
	d := New(false)
	im, err := d.AddImage(img)
	if err != nil {
		t.Fatal(err)
	}
	d.DrawImage(im, 0, 0, 30, 60)
	objs := pdfObjects(t, d.Bytes())
	imgs := imageObjects(objs)
	if len(imgs) != 2 {
		t.Fatalf("want colour image and soft mask, got %d image objects", len(imgs))
	}
	colorDict, colorData := streamData(t, objs[imgs[0]])
	maskDict, maskData := streamData(t, objs[imgs[1]])
	if !strings.Contains(colorDict, fmt.Sprintf("/SMask %d 0 R", imgs[1])) {
		t.Fatalf("colour image does not point to its mask: %s", colorDict)
	}
	for _, want := range []string{"/ColorSpace /DeviceGray", "/BitsPerComponent 8", "/Filter /FlateDecode", "/Width 3", "/Height 3"} {
		if !strings.Contains(maskDict, want) {
			t.Errorf("mask dict lacks %s: %s", want, maskDict)
		}
	}
	rgb, alpha := inflate(t, colorData), inflate(t, maskData)
	if len(rgb) != 27 || len(alpha) != 9 {
		t.Fatalf("sizes rgb %d alpha %d", len(rgb), len(alpha))
	}
	// Colour is stored un-premultiplied.
	if !bytes.Equal(rgb[12:15], []byte{10, 20, 30}) || alpha[4] != 128 || alpha[8] != 0 || alpha[0] != 255 {
		t.Errorf("pixels wrong: rgb %v alpha %v", rgb, alpha)
	}
	// 3:3 into a 30 x 60 box: 30 x 30.
	if !bytes.Contains(objs[6], []byte("q 30 0 0 30 0 0 cm /Im1 Do Q")) {
		t.Errorf("image not scaled into the box: %s", objs[6])
	}
}

func TestImageIsEmbeddedOnceForManyPages(t *testing.T) {
	d := New(false)
	im, err := d.AddImage(opaqueImage(2, 2))
	if err != nil {
		t.Fatal(err)
	}
	d.SetLogo(im)
	d.SetHeader("Verein")
	manyRows(d)
	pdf := d.Bytes()
	objs := pdfObjects(t, pdf)
	if n := len(imageObjects(objs)); n != 1 {
		t.Fatalf("image embedded %d times", n)
	}
	pages := bytes.Count(pdf, []byte("/Type /Page "))
	if pages < 2 {
		t.Fatal("expected several pages")
	}
	// The logo sits in the top margin: 36 pt high, lower edge 4 pt above the
	// body, and the club name moves to its right.
	if got := bytes.Count(pdf, []byte("q 36 0 0 36 50 796 cm /Im1 Do Q")); got != pages {
		t.Errorf("logo on %d of %d pages", got, pages)
	}
	if got := bytes.Count(pdf, []byte("BT /F2 10 Tf 94 810 Td (Verein) Tj ET")); got != pages {
		t.Errorf("club name next to the logo on %d of %d pages", got, pages)
	}
}

func TestLogoKeepsAspectRatioWithinLimits(t *testing.T) {
	d := New(false)
	im, err := d.AddImage(opaqueImage(400, 50))
	if err != nil {
		t.Fatal(err)
	}
	d.SetLogo(im)
	// A wide logo is limited by the 144 pt maximum width: 144 x 18.
	if !bytes.Contains(d.Bytes(), []byte("q 144 0 0 18 50 796 cm /Im1 Do Q")) {
		t.Errorf("wide logo not limited to 144 pt:\n%s", d.Bytes())
	}
}

func TestAddImageRefusesBadSizes(t *testing.T) {
	d := New(false)
	for _, img := range []image.Image{
		image.NewRGBA(image.Rect(0, 0, 0, 5)),
		image.NewRGBA(image.Rect(0, 0, MaxImageSide+1, 1)),
		nil,
	} {
		if _, err := d.AddImage(img); err == nil {
			t.Errorf("image %v accepted", img)
		}
	}
}

func TestDrawImageIgnoresInvalidInput(t *testing.T) {
	d, other := New(false), New(false)
	im, err := other.AddImage(opaqueImage(1, 1))
	if err != nil {
		t.Fatal(err)
	}
	d.DrawImage(im, 0, 0, 10, 10) // image of another document
	d.DrawImage(nil, 0, 0, 10, 10)
	own, _ := d.AddImage(opaqueImage(1, 1))
	d.DrawImage(own, 0, 0, 0, 10)
	d.DrawImage(own, 0, 0, -1, 10)
	pdf := d.Bytes()
	if bytes.Contains(pdf, []byte(" Do ")) {
		t.Errorf("invalid draw calls produced output:\n%s", pdf)
	}
	// An image that is added but never drawn is not written.
	if bytes.Contains(pdf, []byte("/Subtype /Image")) {
		t.Errorf("unused image embedded")
	}
}

func TestFooterAndPageNumbersOnEveryPage(t *testing.T) {
	d := New(false)
	d.SetFooter("TV Musterstadt e.V. (Kassenwart)")
	d.SetPageNumbers(func(page, total int) string { return fmt.Sprintf("Seite %d von %d", page, total) })
	manyRows(d)
	pdf := d.Bytes()
	pages := bytes.Count(pdf, []byte("/Type /Page "))
	if pages < 2 {
		t.Fatal("expected several pages")
	}
	if got := bytes.Count(pdf, []byte(`(TV Musterstadt e.V. \(Kassenwart\)) Tj`)); got != pages {
		t.Errorf("footer on %d of %d pages", got, pages)
	}
	for p := 1; p <= pages; p++ {
		if !bytes.Contains(pdf, []byte(fmt.Sprintf("(Seite %d von %d) Tj", p, pages))) {
			t.Errorf("page %d has no page number", p)
		}
	}
	// The footer sits in the bottom margin, below every body row.
	if !bytes.Contains(pdf, []byte("BT /F1 8 Tf 50 30 Td (TV Musterstadt")) {
		t.Errorf("footer not in the bottom margin")
	}
}

func TestPageNumbersWithoutFooterText(t *testing.T) {
	d := New(true)
	d.SetPageNumbers(func(page, total int) string { return fmt.Sprintf("Page %d of %d", page, total) })
	d.Line(10, false, "x")
	if !bytes.Contains(d.Bytes(), []byte("(Page 1 of 1) Tj")) {
		t.Error("no page number")
	}
}

func TestTimesFont(t *testing.T) {
	d := New(false)
	d.SetFont(Times)
	d.Line(10, false, "x")
	pdf := d.Bytes()
	for _, want := range []string{"/BaseFont /Times-Roman /Encoding /WinAnsiEncoding", "/BaseFont /Times-Bold /Encoding /WinAnsiEncoding"} {
		if !bytes.Contains(pdf, []byte(want)) {
			t.Errorf("missing %s", want)
		}
	}
	if bytes.Contains(pdf, []byte("Helvetica")) {
		t.Error("Helvetica still referenced")
	}
}

func TestTimesWrapsWithItsOwnWidth(t *testing.T) {
	text := strings.Repeat("abcde ", 100)
	helv, times := New(false), New(false)
	times.SetFont(Times)
	helv.Line(10, false, text)
	times.Line(10, false, text)
	h := bytes.Count(helv.Bytes(), []byte(" Tj"))
	tm := bytes.Count(times.Bytes(), []byte(" Tj"))
	if tm >= h {
		t.Errorf("Times needs fewer lines than Helvetica: times %d, helvetica %d", tm, h)
	}
}

func TestAccentColourOnRules(t *testing.T) {
	d := New(false)
	d.SetAccent(RGB{R: 0x12, G: 0x80, B: 0xff})
	d.SetHeader("Verein")
	d.Row(9, true, Cell{Text: "Nr."})
	d.Rule()
	pdf := string(d.Bytes())
	color := "0.071 0.502 1 RG"
	// One rule below the page header, one below the table head.
	if got := strings.Count(pdf, color); got != 2 {
		t.Fatalf("accent colour used %d times, want 2:\n%s", got, pdf)
	}
	if !strings.Contains(pdf, "q "+color+" 0.75 w 50 794 m 545 794 l S Q") {
		t.Errorf("header rule missing:\n%s", pdf)
	}
	if !strings.Contains(pdf, "q "+color+" 0.75 w 50 776 m 545 776 l S Q") {
		t.Errorf("table head rule missing:\n%s", pdf)
	}
}

func TestRuleWithoutAccentDrawsNothing(t *testing.T) {
	plain, ruled := New(false), New(false)
	plain.Row(9, true, Cell{Text: "Nr."})
	ruled.Row(9, true, Cell{Text: "Nr."})
	ruled.Rule()
	if !bytes.Equal(plain.Bytes(), ruled.Bytes()) {
		t.Error("Rule without accent changed the document")
	}
}
