package pdfdoc

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
)

// MaxImageSide is the largest width or height in pixels AddImage accepts. It
// bounds the memory one image can take; callers check and scale images down
// before (ADR 0007: uploads at most 2000 pixels, stored logos at most 800).
const MaxImageSide = 2000

// Image is a picture embedded in one document. It is written once as an image
// XObject, however often it is drawn.
type Image struct {
	doc *Doc
	// name is the resource name (Im1, Im2, ...), fixed when the image is added.
	name string
	w, h int
	// rgb and alpha hold the zlib-compressed pixel rows; alpha is nil for an
	// image without any transparent pixel.
	rgb, alpha []byte
}

// EncodedImage is a picture converted to 8-bit RGB plus an optional 8-bit
// alpha channel and compressed with zlib (FlateDecode), ready to be added to
// any number of documents. It is never changed after EncodeImage; documents
// only share its bytes.
type EncodedImage struct {
	w, h int
	// rgb and alpha hold the zlib-compressed pixel rows; alpha is nil for an
	// image without any transparent pixel.
	rgb, alpha []byte
}

// Size returns the width and height of the image in pixels.
func (e *EncodedImage) Size() (int, int) { return e.w, e.h }

// AddImage encodes an already decoded and checked image (EncodeImage) and
// adds it to the document for DrawImage and SetLogo. An image that is never
// drawn is not written.
func (d *Doc) AddImage(img image.Image) (*Image, error) {
	e, err := EncodeImage(img)
	if err != nil {
		return nil, err
	}
	return d.AddEncodedImage(e), nil
}

// AddEncodedImage adds an image encoded by EncodeImage to the document for
// DrawImage and SetLogo without touching its pixels again. nil adds nothing
// and returns nil, which DrawImage and SetLogo ignore.
func (d *Doc) AddEncodedImage(e *EncodedImage) *Image {
	if e == nil {
		return nil
	}
	im := &Image{doc: d, name: fmt.Sprintf("Im%d", len(d.images)+1), w: e.w, h: e.h, rgb: e.rgb, alpha: e.alpha}
	d.images = append(d.images, im)
	return im
}

// EncodeImage converts an already decoded and checked image into 8-bit RGB
// plus an 8-bit alpha channel when any pixel is not fully opaque and
// compresses both with zlib. This is all the pixel work of embedding an
// image: callers that must bound it, like the logo slot of ADR 0007 section
// 3, run it under their lock and pass the result to AddEncodedImage. Only
// the pixels are kept; nothing of an original file can reach the PDF.
func EncodeImage(img image.Image) (*EncodedImage, error) {
	if img == nil {
		return nil, errors.New("pdfdoc: no image")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 || w > MaxImageSide || h > MaxImageSide {
		return nil, fmt.Errorf("pdfdoc: image size %dx%d outside 1..%d", w, h, MaxImageSide)
	}
	rgb := make([]byte, 0, w*h*3)
	alpha := make([]byte, 0, w*h)
	opaque := true
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			rgb = append(rgb, c.R, c.G, c.B)
			alpha = append(alpha, c.A)
			if c.A != 0xff {
				opaque = false
			}
		}
	}
	e := &EncodedImage{w: w, h: h}
	var err error
	if e.rgb, err = deflate(rgb); err != nil {
		return nil, err
	}
	if !opaque {
		if e.alpha, err = deflate(alpha); err != nil {
			return nil, err
		}
	}
	return e, nil
}

func deflate(raw []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// fitBox scales an image of w x h pixels into a box of maxW x maxH points,
// keeping its aspect ratio.
func fitBox(w, h int, maxW, maxH float64) (float64, float64) {
	s := math.Min(maxW/float64(w), maxH/float64(h))
	return float64(w) * s, float64(h) * s
}

// drawOp returns the content stream operators that draw im at (x, y), the
// lower left corner in points, with the given size.
func drawOp(im *Image, x, y, w, h float64) string {
	return fmt.Sprintf("q %s 0 0 %s %s %s cm /%s Do Q\n", num(w), num(h), num(x), num(y), im.name)
}

// DrawImage draws an image of this document on the current page, scaled into
// a box of at most maxW x maxH points with its aspect ratio kept. (x, y) is
// the lower left corner of the box in points from the lower left page corner.
// It takes no space from the text flow. A nil image, an image of another
// document or a box that is empty or not finite draws nothing.
func (d *Doc) DrawImage(im *Image, x, y, maxW, maxH float64) {
	if im == nil || im.doc != d || !finite(x, y, maxW, maxH) || maxW <= 0 || maxH <= 0 {
		return
	}
	w, h := fitBox(im.w, im.h, maxW, maxH)
	d.cur.WriteString(drawOp(im, x, y, w, h))
	d.useImage(im)
}

// useImage records that the current page shows im.
func (d *Doc) useImage(im *Image) {
	for _, u := range d.curImages {
		if u == im {
			return
		}
	}
	d.curImages = append(d.curImages, im)
}

// xObjects returns the /XObject resource entry for the images a page shows,
// or "" when it shows none, so pages without images stay as before.
func xObjects(shown []*Image, obj map[*Image]int) string {
	if len(shown) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(" /XObject <<")
	seen := map[*Image]bool{}
	for _, im := range shown {
		if seen[im] {
			continue
		}
		seen[im] = true
		fmt.Fprintf(&b, " /%s %d 0 R", im.name, obj[im])
	}
	b.WriteString(" >>")
	return b.String()
}

// imageStream is the object of an image XObject with 8 bits per component
// and zlib-compressed rows.
func imageStream(w, h int, space, extra string, data []byte) string {
	return fmt.Sprintf("<< /Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /%s /BitsPerComponent 8 /Filter /FlateDecode%s /Length %d >>\nstream\n%s\nendstream",
		w, h, space, extra, len(data), data)
}

func finite(vs ...float64) bool {
	for _, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}
