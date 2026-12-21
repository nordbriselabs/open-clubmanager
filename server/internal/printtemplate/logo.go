package printtemplate

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"time"
)

// Limits of the logo (ADR 0007 section 3).
const (
	// MaxUploadBytes is the largest logo file accepted.
	MaxUploadBytes = 1 << 20
	// MaxUploadSide is the largest width or height of an uploaded logo, in
	// pixels; checked from the header before any pixel is decoded.
	MaxUploadSide = 2000
	// MaxStoredSide is the longest side of the stored logo; larger logos are
	// scaled down to it.
	MaxStoredSide = 800
	// MaxStoredBytes bounds the stored PNG.
	MaxStoredBytes = 3 << 20
	// MaxJPEGScans is the largest number of scans (SOS markers) a JPEG may
	// have. The decoder walks every block once per scan, so a progressive
	// JPEG with tens of thousands of tiny scans fits in MaxUploadBytes yet
	// costs about a minute of CPU (ADR 0007 section 8). Ordinary
	// progressive JPEGs have about ten scans, baseline JPEGs one to three.
	MaxJPEGScans = 64
)

// Reasons an uploaded or stored logo is refused.
var (
	ErrLogoTooLarge    = errors.New("logo file too large")
	ErrLogoFormat      = errors.New("logo is neither PNG nor JPEG")
	ErrLogoDimensions  = errors.New("logo dimensions out of range")
	ErrLogoUnreadable  = errors.New("logo cannot be read")
	ErrLogoStoredLarge = errors.New("stored logo too large")
	// ErrLogoBusy means another logo held the slot for longer than the
	// fixed wait bound.
	ErrLogoBusy = errors.New("another logo is being processed")
)

// Logo is a re-encoded logo as it is stored: a PNG built from decoded pixels
// and its pixel size.
type Logo struct {
	PNG    []byte
	Width  int
	Height int
}

// logoSlot serialises all logo decoding, scaling and encoding in the process
// (ADR 0007 section 3 step 0): the pixel limits bound memory, not CPU.
var logoSlot = make(chan struct{}, 1)

// logoWaitLimit bounds how long a caller waits for the logo slot, also when
// its context has no deadline. A variable only so that tests can shorten it.
var logoWaitLimit = 10 * time.Second

// acquire takes the logo slot. It fails with ctx's error when ctx ends
// first, and with ErrLogoBusy after logoWaitLimit.
func acquire(ctx context.Context) (func(), error) {
	timer := time.NewTimer(logoWaitLimit)
	defer timer.Stop()
	select {
	case logoSlot <- struct{}{}:
		return func() { <-logoSlot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, ErrLogoBusy
	}
}

var (
	pngMagic  = []byte("\x89PNG\r\n\x1a\n")
	jpegMagic = []byte{0xff, 0xd8, 0xff}
)

// ProcessUpload checks an uploaded logo and returns the re-encoded PNG that
// is stored instead of it. data is the complete file; the caller reads it
// with a limit of MaxUploadBytes before calling. Only PNG and JPEG are
// accepted, recognised by their content; the dimensions are checked from
// the header before the pixels are decoded; the result holds only pixels,
// none of the original's metadata.
func ProcessUpload(ctx context.Context, data []byte) (Logo, error) {
	if len(data) > MaxUploadBytes {
		return Logo{}, ErrLogoTooLarge
	}
	var decodeConfig func([]byte) (image.Config, error)
	var decode func([]byte) (image.Image, error)
	switch {
	case bytes.HasPrefix(data, pngMagic):
		decodeConfig = func(b []byte) (image.Config, error) { return png.DecodeConfig(bytes.NewReader(b)) }
		decode = func(b []byte) (image.Image, error) { return png.Decode(bytes.NewReader(b)) }
	case bytes.HasPrefix(data, jpegMagic):
		if jpegScanBound(data) > MaxJPEGScans {
			return Logo{}, ErrLogoUnreadable
		}
		decodeConfig = func(b []byte) (image.Config, error) { return jpeg.DecodeConfig(bytes.NewReader(b)) }
		decode = func(b []byte) (image.Image, error) { return jpeg.Decode(bytes.NewReader(b)) }
	default:
		return Logo{}, ErrLogoFormat
	}

	release, err := acquire(ctx)
	if err != nil {
		return Logo{}, err
	}
	defer release()

	cfg, err := decodeConfig(data)
	if err != nil {
		return Logo{}, ErrLogoUnreadable
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxUploadSide || cfg.Height > MaxUploadSide {
		return Logo{}, ErrLogoDimensions
	}
	img, err := decode(data)
	if err != nil {
		return Logo{}, ErrLogoUnreadable
	}
	b := img.Bounds()
	if b.Dx() != cfg.Width || b.Dy() != cfg.Height {
		return Logo{}, ErrLogoUnreadable
	}

	out := scaleDown(toNRGBA(img), MaxStoredSide)
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return Logo{}, ErrLogoUnreadable
	}
	if buf.Len() > MaxStoredBytes {
		return Logo{}, ErrLogoStoredLarge
	}
	return Logo{PNG: buf.Bytes(), Width: out.Rect.Dx(), Height: out.Rect.Dy()}, nil
}

// jpegScanBound returns an upper bound of the number of scans a JPEG
// decoder can start in data: every occurrence of the SOS marker bytes
// 0xFF 0xDA. Each scan the decoder starts is such a pair (fill bytes 0xFF
// before a marker still end in 0xFF 0xDA), and entropy-coded data never
// contains it (a 0xFF there is followed by 0x00). Counting the raw bytes
// instead of walking the segments cannot be steered by how a parser treats
// malformed segments; a stray pair inside metadata only counts against
// the limit, which keeps the bound conservative.
func jpegScanBound(data []byte) int {
	return bytes.Count(data, []byte{0xff, 0xda})
}

// CheckStored checks a logo read from the database before it is served or
// printed (ADR 0007 section 6): PNG by content, at most MaxStoredBytes, at
// most MaxStoredSide pixels per side from the header, decodable, and of the
// stored size.
func CheckStored(ctx context.Context, l Logo) error {
	return UseStored(ctx, l, nil)
}

// UseStored runs the checks of CheckStored and then calls use with the
// decoded pixels while still holding the logo slot, e.g. to encode the logo
// for a PDF. All pixel work on the logo therefore happens under the slot
// (ADR 0007 section 3 step 0); the pixels must not be kept after use
// returns. A nil use only checks. An error of use is returned as it is.
func UseStored(ctx context.Context, l Logo, use func(image.Image) error) error {
	if len(l.PNG) > MaxStoredBytes {
		return ErrLogoStoredLarge
	}
	if !bytes.HasPrefix(l.PNG, pngMagic) {
		return ErrLogoFormat
	}
	release, err := acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	img, err := decodeStored(l)
	if err != nil {
		return err
	}
	if use == nil {
		return nil
	}
	return use(img)
}

// decodeStored decodes a stored logo and checks its size; the caller holds
// the logo slot.
func decodeStored(l Logo) (image.Image, error) {
	cfg, err := png.DecodeConfig(bytes.NewReader(l.PNG))
	if err != nil {
		return nil, ErrLogoUnreadable
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > MaxStoredSide || cfg.Height > MaxStoredSide ||
		cfg.Width != l.Width || cfg.Height != l.Height {
		return nil, ErrLogoDimensions
	}
	img, err := png.Decode(bytes.NewReader(l.PNG))
	if err != nil {
		return nil, ErrLogoUnreadable
	}
	if b := img.Bounds(); b.Dx() != l.Width || b.Dy() != l.Height {
		return nil, ErrLogoUnreadable
	}
	return img, nil
}

// toNRGBA converts any decoded image to 8-bit, non-premultiplied RGBA at
// origin (0, 0). Palette, grayscale, 16-bit, YCbCr and CMYK input all end up
// here. The PNG encoder writes an NRGBA image without alpha channel when
// every pixel is opaque.
func toNRGBA(img image.Image) *image.NRGBA {
	b := img.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			out.SetNRGBA(x, y, c)
		}
	}
	return out
}

// scaleDown shrinks img so that its longer side is at most maxSide pixels,
// keeping the aspect ratio, by averaging the source pixels that fall into
// each target pixel. Colours are averaged weighted by alpha, so transparent
// pixels do not darken the edges. Smaller images are returned unchanged.
func scaleDown(img *image.NRGBA, maxSide int) *image.NRGBA {
	sw, sh := img.Rect.Dx(), img.Rect.Dy()
	if sw <= maxSide && sh <= maxSide {
		return img
	}
	dw, dh := maxSide, maxSide
	if sw >= sh {
		dh = max(1, (sh*maxSide+sw/2)/sw)
	} else {
		dw = max(1, (sw*maxSide+sh/2)/sh)
	}
	out := image.NewNRGBA(image.Rect(0, 0, dw, dh))
	for oy := 0; oy < dh; oy++ {
		y0, y1 := oy*sh/dh, max((oy+1)*sh/dh, oy*sh/dh+1)
		for ox := 0; ox < dw; ox++ {
			x0, x1 := ox*sw/dw, max((ox+1)*sw/dw, ox*sw/dw+1)
			var r, g, bl, a, n uint64
			for y := y0; y < y1; y++ {
				row := img.Pix[y*img.Stride:]
				for x := x0; x < x1; x++ {
					p := row[x*4 : x*4+4]
					pa := uint64(p[3])
					r += uint64(p[0]) * pa
					g += uint64(p[1]) * pa
					bl += uint64(p[2]) * pa
					a += pa
					n++
				}
			}
			var c color.NRGBA
			if a > 0 {
				c = color.NRGBA{
					R: uint8((r + a/2) / a),
					G: uint8((g + a/2) / a),
					B: uint8((bl + a/2) / a),
					A: uint8((a + n/2) / n),
				}
			}
			out.SetNRGBA(ox, oy, c)
		}
	}
	return out
}
