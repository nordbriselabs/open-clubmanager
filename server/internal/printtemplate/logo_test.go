package printtemplate

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"sync"
	"testing"
	"time"
)

// testImage is a w×h gradient; with alpha, the left half is half
// transparent.
func testImage(w, h int, alpha bool) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if alpha && x < w/2 {
				a = 128
			}
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x), G: uint8(y), B: 90, A: a})
		}
	}
	return img
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// pngHeaderOnly builds a tiny PNG whose header claims w×h pixels: a
// decompression bomb in miniature. It has no valid pixel data.
func pngHeaderOnly(w, h uint32) []byte {
	chunk := func(typ string, data []byte) []byte {
		var out bytes.Buffer
		_ = binary.Write(&out, binary.BigEndian, uint32(len(data)))
		out.WriteString(typ)
		out.Write(data)
		_ = binary.Write(&out, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
		return out.Bytes()
	}
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	ihdr[8], ihdr[9] = 8, 2 // 8-bit RGB
	out := append([]byte{}, pngMagic...)
	out = append(out, chunk("IHDR", ihdr)...)
	out = append(out, chunk("IDAT", []byte{0x78, 0x9c, 0x03, 0x00, 0x00, 0x00, 0x00, 0x01})...)
	return append(out, chunk("IEND", nil)...)
}

// withExif inserts an APP1 Exif segment with a GPS marker after the SOI of
// a JPEG file.
func withExif(jpg []byte, payload string) []byte {
	body := append([]byte("Exif\x00\x00"), payload...)
	seg := []byte{0xff, 0xe1, byte((len(body) + 2) >> 8), byte(len(body) + 2)}
	out := append([]byte{}, jpg[:2]...)
	out = append(out, seg...)
	out = append(out, body...)
	return append(out, jpg[2:]...)
}

// pngColorType returns the colour type byte of a PNG's IHDR (2 = RGB,
// 6 = RGBA).
func pngColorType(t *testing.T, b []byte) byte {
	t.Helper()
	if len(b) < 26 || string(b[12:16]) != "IHDR" {
		t.Fatalf("not a PNG with IHDR first")
	}
	return b[25]
}

func TestProcessUploadAcceptsPNGAndJPEG(t *testing.T) {
	ctx := context.Background()
	opaque, err := ProcessUpload(ctx, encodePNG(t, testImage(120, 40, false)))
	if err != nil {
		t.Fatal(err)
	}
	if opaque.Width != 120 || opaque.Height != 40 {
		t.Fatalf("size %d×%d", opaque.Width, opaque.Height)
	}
	if ct := pngColorType(t, opaque.PNG); ct != 2 {
		t.Fatalf("opaque logo stored with colour type %d, want RGB without alpha", ct)
	}
	if err := CheckStored(ctx, opaque); err != nil {
		t.Fatalf("stored logo fails its own check: %v", err)
	}

	transparent, err := ProcessUpload(ctx, encodePNG(t, testImage(64, 64, true)))
	if err != nil {
		t.Fatal(err)
	}
	if ct := pngColorType(t, transparent.PNG); ct != 6 {
		t.Fatalf("logo with alpha stored with colour type %d, want RGBA", ct)
	}

	jpg, err := ProcessUpload(ctx, encodeJPEG(t, testImage(100, 50, false)))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(jpg.PNG, pngMagic) || jpg.Width != 100 || jpg.Height != 50 {
		t.Fatalf("JPEG not re-encoded as PNG: %d×%d", jpg.Width, jpg.Height)
	}
}

func TestProcessUploadRefusesOtherFormats(t *testing.T) {
	var gifBuf bytes.Buffer
	if err := gif.Encode(&gifBuf, testImage(10, 10, false), nil); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"gif":   gifBuf.Bytes(),
		"svg":   []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="10" height="10"><script>alert(1)</script></svg>`),
		"webp":  []byte("RIFF\x24\x00\x00\x00WEBPVP8 \x18\x00\x00\x00"),
		"text":  []byte("this is not an image"),
		"pdf":   []byte("%PDF-1.4\n"),
		"empty": nil,
	} {
		if _, err := ProcessUpload(context.Background(), data); !errors.Is(err, ErrLogoFormat) {
			t.Errorf("%s: err = %v, want ErrLogoFormat", name, err)
		}
	}
}

func TestProcessUploadRefusesTooLargeFile(t *testing.T) {
	data := encodePNG(t, testImage(10, 10, false))
	data = append(data, make([]byte, MaxUploadBytes+1-len(data))...)
	if _, err := ProcessUpload(context.Background(), data); !errors.Is(err, ErrLogoTooLarge) {
		t.Fatalf("err = %v, want ErrLogoTooLarge", err)
	}
}

func TestProcessUploadRefusesTooManyPixels(t *testing.T) {
	for name, data := range map[string][]byte{
		"png 2001 wide":  encodePNG(t, testImage(MaxUploadSide+1, 2, false)),
		"png 2001 high":  encodePNG(t, testImage(2, MaxUploadSide+1, false)),
		"jpeg 2001 wide": encodeJPEG(t, testImage(MaxUploadSide+1, 8, false)),
		"jpeg 2001 high": encodeJPEG(t, testImage(8, MaxUploadSide+1, false)),
		// A few hundred bytes claiming 100000×100000 pixels: refused from the
		// header, before any pixel buffer is allocated.
		"bomb": pngHeaderOnly(100000, 100000),
	} {
		if _, err := ProcessUpload(context.Background(), data); !errors.Is(err, ErrLogoDimensions) {
			t.Errorf("%s: err = %v, want ErrLogoDimensions", name, err)
		}
	}
}

func TestProcessUploadRefusesBrokenFiles(t *testing.T) {
	good := encodePNG(t, testImage(50, 50, false))
	jpg := encodeJPEG(t, testImage(50, 50, false))
	for name, data := range map[string][]byte{
		"png truncated":  good[:len(good)/2],
		"png magic only": append([]byte{}, pngMagic...),
		"png no pixels":  pngHeaderOnly(20, 20),
		"jpeg truncated": jpg[:len(jpg)/3],
		"jpeg magic":     {0xff, 0xd8, 0xff, 0xe0, 0x00},
	} {
		if _, err := ProcessUpload(context.Background(), data); !errors.Is(err, ErrLogoUnreadable) {
			t.Errorf("%s: err = %v, want ErrLogoUnreadable", name, err)
		}
	}
}

func TestProcessUploadDropsMetadata(t *testing.T) {
	const marker = "GPSLatitude 53.5511N GPSLongitude 9.9937E SerialNumber CAM-4711"
	jpg := withExif(encodeJPEG(t, testImage(80, 40, false)), marker)
	logo, err := ProcessUpload(context.Background(), jpg)
	if err != nil {
		t.Fatal(err)
	}
	for _, needle := range []string{"Exif", "GPSLatitude", "CAM-4711"} {
		if bytes.Contains(logo.PNG, []byte(needle)) {
			t.Fatalf("stored logo contains %q of the original", needle)
		}
	}
	if bytes.Contains(logo.PNG, jpg[:64]) {
		t.Fatal("stored logo contains bytes of the original file")
	}
}

func TestProcessUploadScalesDown(t *testing.T) {
	start := time.Now()
	logo, err := ProcessUpload(context.Background(), encodeJPEG(t, testImage(MaxUploadSide, MaxUploadSide/2, false)))
	if err != nil {
		t.Fatal(err)
	}
	if logo.Width != MaxStoredSide || logo.Height != MaxStoredSide/2 {
		t.Fatalf("scaled to %d×%d, want %d×%d", logo.Width, logo.Height, MaxStoredSide, MaxStoredSide/2)
	}
	// A 2000×2000 logo is the largest accepted; it must be handled within a
	// fixed time bound (ADR 0007 section 8).
	logo, err = ProcessUpload(context.Background(), encodePNG(t, testImage(MaxUploadSide, MaxUploadSide, true)))
	if err != nil {
		t.Fatal(err)
	}
	if logo.Width != MaxStoredSide || logo.Height != MaxStoredSide || pngColorType(t, logo.PNG) != 6 {
		t.Fatalf("scaled to %d×%d", logo.Width, logo.Height)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("processing took %v", d)
	}
}

func TestScaleDownAveragesWithAlpha(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	// Left 2×2 block: one opaque red pixel and three fully transparent ones.
	src.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	// Right 2×2 block: all opaque blue.
	for y := 0; y < 2; y++ {
		for x := 2; x < 4; x++ {
			src.SetNRGBA(x, y, color.NRGBA{B: 200, A: 255})
		}
	}
	out := scaleDown(src, 2)
	if got := out.NRGBAAt(0, 0); got != (color.NRGBA{R: 255, A: 64}) {
		t.Fatalf("left pixel %v", got)
	}
	if got := out.NRGBAAt(1, 0); got != (color.NRGBA{B: 200, A: 255}) {
		t.Fatalf("right pixel %v", got)
	}
}

func TestLogoProcessingRunsOneAtATime(t *testing.T) {
	data := encodePNG(t, testImage(30, 30, false))

	// While another logo is being processed, an upload waits and gives up
	// when its request ends.
	release, err := acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := ProcessUpload(ctx, data); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v, want the deadline while the slot is taken", err)
	}
	if err := CheckStored(ctx, Logo{PNG: data, Width: 30, Height: 30}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("CheckStored err = %v, want the deadline while the slot is taken", err)
	}
	release()

	// Concurrent uploads all succeed, one after the other.
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	for range 4 {
		wg.Go(func() {
			_, err := ProcessUpload(context.Background(), data)
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestCheckStored(t *testing.T) {
	ctx := context.Background()
	good, err := ProcessUpload(ctx, encodePNG(t, testImage(40, 20, false)))
	if err != nil {
		t.Fatal(err)
	}
	big := encodePNG(t, testImage(MaxStoredSide+1, 2, false))
	for name, tc := range map[string]struct {
		logo Logo
		want error
	}{
		"wrong size":  {Logo{PNG: good.PNG, Width: 41, Height: 20}, ErrLogoDimensions},
		"too wide":    {Logo{PNG: big, Width: MaxStoredSide + 1, Height: 2}, ErrLogoDimensions},
		"jpeg bytes":  {Logo{PNG: encodeJPEG(t, testImage(4, 4, false)), Width: 4, Height: 4}, ErrLogoFormat},
		"truncated":   {Logo{PNG: good.PNG[:len(good.PNG)-20], Width: 40, Height: 20}, ErrLogoUnreadable},
		"too large":   {Logo{PNG: make([]byte, MaxStoredBytes+1), Width: 1, Height: 1}, ErrLogoStoredLarge},
		"header only": {Logo{PNG: pngHeaderOnly(10, 10), Width: 10, Height: 10}, ErrLogoUnreadable},
	} {
		if err := CheckStored(ctx, tc.logo); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", name, err, tc.want)
		}
	}
}

// progressiveJPEG builds a grayscale progressive JPEG of w×h pixels (w and
// h multiples of 8, 16384 to 32767 blocks) with one DC scan and acScans AC
// scans. Every block is zero: the DC scan codes a difference of 0 per
// block, each AC scan is a single end-of-band run over all blocks. Such a
// file stays small, yet the decoder walks every block once per scan.
func progressiveJPEG(w, h, acScans int) []byte {
	blocks := (w / 8) * (h / 8)
	if blocks < 1<<14 || blocks >= 1<<15 {
		panic("the block count must fit one EOB run with 14 extra bits")
	}
	var b bytes.Buffer
	b.Write([]byte{0xff, 0xd8})
	// DQT: table 0, all ones.
	b.Write([]byte{0xff, 0xdb, 0x00, 0x43, 0x00})
	b.Write(bytes.Repeat([]byte{0x01}, 64))
	// SOF2: 8 bit, h×w, one component (id 1, 1×1 sampling, table 0).
	b.Write([]byte{0xff, 0xc2, 0x00, 0x0b, 0x08, byte(h >> 8), byte(h), byte(w >> 8), byte(w), 0x01, 0x01, 0x11, 0x00})
	// DHT DC 0: one code of length 1 for symbol 0 (difference 0).
	b.Write([]byte{0xff, 0xc4, 0x00, 0x14, 0x00, 0x01})
	b.Write(make([]byte, 16))
	// DHT AC 0: one code of length 1 for symbol 0xE0 (EOB run, 14 extra bits).
	b.Write([]byte{0xff, 0xc4, 0x00, 0x14, 0x10, 0x01})
	b.Write(make([]byte, 15))
	b.WriteByte(0xe0)
	// DC scan: one zero bit per block, padded with ones.
	b.Write([]byte{0xff, 0xda, 0x00, 0x08, 0x01, 0x01, 0x00, 0x00, 0x00, 0x00})
	b.Write(make([]byte, blocks/8))
	if rest := blocks % 8; rest > 0 {
		b.WriteByte(byte(0xff >> rest))
	}
	// AC scan: code 0, 14 extra bits so that the run covers all blocks,
	// one padding bit.
	bits := uint16(blocks-1<<14)<<1 | 1
	ac := []byte{0xff, 0xda, 0x00, 0x08, 0x01, 0x01, 0x00, 0x01, 0x3f, 0x00, byte(bits >> 8), byte(bits)}
	for range acScans {
		b.Write(ac)
	}
	b.Write([]byte{0xff, 0xd9})
	return b.Bytes()
}

// TestProcessUploadBoundsProgressiveScans: a progressive JPEG with tens of
// thousands of scans fits in 1 MiB and passes the header checks, but would
// keep the decoder busy for about a minute. It is refused within the time
// bound of ADR 0007 section 8; a file at the scan limit is still accepted
// within the same bound.
func TestProcessUploadBoundsProgressiveScans(t *testing.T) {
	const bound = 5 * time.Second
	bomb := progressiveJPEG(1000, 2000, 87044)
	if len(bomb) > MaxUploadBytes {
		t.Fatalf("test file has %d bytes", len(bomb))
	}
	if cfg, err := jpeg.DecodeConfig(bytes.NewReader(bomb)); err != nil || cfg.Width != 1000 || cfg.Height != 2000 {
		t.Fatalf("test file header: %+v %v", cfg, err)
	}
	start := time.Now()
	if _, err := ProcessUpload(context.Background(), bomb); !errors.Is(err, ErrLogoUnreadable) {
		t.Fatalf("err = %v, want ErrLogoUnreadable", err)
	}
	if d := time.Since(start); d > bound {
		t.Fatalf("refusal took %v", d)
	}

	// One DC scan plus MaxJPEGScans-1 AC scans: exactly at the limit.
	start = time.Now()
	logo, err := ProcessUpload(context.Background(), progressiveJPEG(1000, 2000, MaxJPEGScans-1))
	if err != nil {
		t.Fatalf("%d scans: %v", MaxJPEGScans, err)
	}
	if d := time.Since(start); d > bound {
		t.Fatalf("accepting took %v", d)
	}
	if logo.Width != 400 || logo.Height != MaxStoredSide {
		t.Fatalf("stored size %d×%d", logo.Width, logo.Height)
	}

	if _, err := ProcessUpload(context.Background(), progressiveJPEG(1000, 2000, MaxJPEGScans)); !errors.Is(err, ErrLogoUnreadable) {
		t.Fatalf("one scan over the limit: err = %v", err)
	}
}

// TestUseStoredRunsUnderTheSlot: the caller's work on the decoded pixels
// (e.g. encoding the logo for a PDF) runs while the slot is held, so no
// other logo can be processed at the same time (ADR 0007 section 3 step 0);
// afterwards the slot is free again, also when use fails.
func TestUseStoredRunsUnderTheSlot(t *testing.T) {
	t.Cleanup(SetWaitLimitForTesting(20 * time.Millisecond))
	data := encodePNG(t, testImage(10, 10, false))
	l := Logo{PNG: data, Width: 10, Height: 10}
	called := false
	err := UseStored(context.Background(), l, func(img image.Image) error {
		called = true
		if b := img.Bounds(); b.Dx() != 10 || b.Dy() != 10 {
			t.Errorf("pixels %v", b)
		}
		if err := CheckStored(context.Background(), l); !errors.Is(err, ErrLogoBusy) {
			t.Errorf("second logo inside use: err = %v, want ErrLogoBusy", err)
		}
		return nil
	})
	if err != nil || !called {
		t.Fatalf("UseStored err = %v, called = %v", err, called)
	}
	failed := errors.New("encode failed")
	if err := UseStored(context.Background(), l, func(image.Image) error { return failed }); !errors.Is(err, failed) {
		t.Fatalf("error of use: %v", err)
	}
	if err := CheckStored(context.Background(), l); err != nil {
		t.Fatalf("slot not released: %v", err)
	}
}

// TestLogoSlotWaitIsBounded: a request without a deadline does not wait for
// the slot forever; it gives up after the fixed wait bound with ErrLogoBusy.
func TestLogoSlotWaitIsBounded(t *testing.T) {
	old := logoWaitLimit
	logoWaitLimit = 50 * time.Millisecond
	t.Cleanup(func() { logoWaitLimit = old })

	release, err := acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	data := encodePNG(t, testImage(10, 10, false))
	start := time.Now()
	if _, err := ProcessUpload(context.Background(), data); !errors.Is(err, ErrLogoBusy) {
		t.Fatalf("ProcessUpload err = %v, want ErrLogoBusy", err)
	}
	if err := CheckStored(context.Background(), Logo{PNG: data, Width: 10, Height: 10}); !errors.Is(err, ErrLogoBusy) {
		t.Fatalf("CheckStored err = %v, want ErrLogoBusy", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("waiting took %v", d)
	}
}
