// Package imageproc validates and sanitises uploaded images.
//
//   - The format is detected from magic bytes, never from Content-Type.
//   - JPEG/PNG are decoded, rotated according to EXIF Orientation, shrunk
//     to MaxEdge and re-encoded, which drops all metadata (EXIF, XMP, ...).
//   - WebP is not re-encoded; EXIF and XMP chunks are removed at the RIFF level.
//   - GIF is stored unchanged so animations keep working.
//   - SVG and anything else are rejected.
package imageproc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
)

// MaxPixels guards against decompression bombs.
const MaxPixels = 100_000_000

// JPEGQuality is used when re-encoding JPEG.
const JPEGQuality = 90

// ErrUnsupported is returned for formats other than JPEG/PNG/GIF/WebP.
var ErrUnsupported = errors.New("unsupported image format (allowed: JPEG, PNG, GIF, WebP)")

// Format is a detected image format.
type Format string

// Supported formats.
const (
	JPEG Format = "jpeg"
	PNG  Format = "png"
	GIF  Format = "gif"
	WebP Format = "webp"
)

// Ext returns the file extension for the format.
func (f Format) Ext() string {
	if f == JPEG {
		return "jpg"
	}
	return string(f)
}

// Detect returns the format from the leading magic bytes.
func Detect(b []byte) (Format, error) {
	switch {
	case len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF:
		return JPEG, nil
	case len(b) >= 8 && bytes.Equal(b[:8], []byte("\x89PNG\r\n\x1a\n")):
		return PNG, nil
	case len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a"))):
		return GIF, nil
	case len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")):
		return WebP, nil
	}
	return "", ErrUnsupported
}

// Result is a processed image.
type Result struct {
	Data   []byte
	Format Format
	Width  int
	Height int
	Hash   string // hex sha256 of Data
}

// Ext returns the file extension.
func (r *Result) Ext() string { return r.Format.Ext() }

// Process sanitises an uploaded image. maxEdge limits the longer side of
// JPEG/PNG output.
func Process(data []byte, maxEdge int) (*Result, error) {
	f, err := Detect(data)
	if err != nil {
		return nil, err
	}
	var res *Result
	switch f {
	case JPEG, PNG:
		res, err = processRaster(data, f, maxEdge)
	case GIF:
		res, err = processGIF(data)
	case WebP:
		res, err = processWebP(data)
	}
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(res.Data)
	res.Hash = hex.EncodeToString(sum[:])
	return res, nil
}

func checkSize(w, h int) error {
	if w <= 0 || h <= 0 {
		return errors.New("invalid image dimensions")
	}
	if w*h > MaxPixels {
		return fmt.Errorf("image is too large (%dx%d)", w, h)
	}
	return nil
}

func processRaster(data []byte, f Format, maxEdge int) (*Result, error) {
	var cfg image.Config
	var err error
	if f == JPEG {
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(data))
	} else {
		cfg, err = png.DecodeConfig(bytes.NewReader(data))
	}
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", f, err)
	}
	if err := checkSize(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}

	orientation := 1
	if f == JPEG {
		orientation = jpegOrientation(data)
	} else {
		orientation = pngOrientation(data)
	}

	var img image.Image
	if f == JPEG {
		img, err = jpeg.Decode(bytes.NewReader(data))
	} else {
		img, err = png.Decode(bytes.NewReader(data))
	}
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", f, err)
	}

	b := img.Bounds()
	needsResize := maxEdge > 0 && (b.Dx() > maxEdge || b.Dy() > maxEdge)
	if orientation != 1 || needsResize {
		rgba := toRGBA(img)
		rgba = applyOrientation(rgba, orientation)
		if needsResize {
			rgba = resize(rgba, maxEdge)
		}
		img = rgba
	}

	var buf bytes.Buffer
	if f == JPEG {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: JPEGQuality})
	} else {
		err = (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, img)
	}
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", f, err)
	}
	ob := img.Bounds()
	return &Result{Data: buf.Bytes(), Format: f, Width: ob.Dx(), Height: ob.Dy()}, nil
}

func toRGBA(img image.Image) *image.RGBA {
	if r, ok := img.(*image.RGBA); ok && r.Bounds().Min == (image.Point{}) {
		return r
	}
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
	return dst
}

// resize scales img so that its longer side is maxEdge.
func resize(img *image.RGBA, maxEdge int) *image.RGBA {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	nw, nh := maxEdge, maxEdge
	if w >= h {
		nh = max(1, int(float64(h)*float64(maxEdge)/float64(w)+0.5))
	} else {
		nw = max(1, int(float64(w)*float64(maxEdge)/float64(h)+0.5))
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), draw.Src, nil)
	return dst
}

// applyOrientation returns img transformed so that it displays upright for
// the given EXIF orientation (1-8).
func applyOrientation(img *image.RGBA, o int) *image.RGBA {
	if o < 2 || o > 8 {
		return img
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	dw, dh := w, h
	if o >= 5 { // 5-8 swap axes
		dw, dh = h, w
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch o {
			case 2: // mirror horizontal
				dx, dy = w-1-x, y
			case 3: // rotate 180
				dx, dy = w-1-x, h-1-y
			case 4: // mirror vertical
				dx, dy = x, h-1-y
			case 5: // transpose
				dx, dy = y, x
			case 6: // rotate 90 CW
				dx, dy = h-1-y, x
			case 7: // transverse
				dx, dy = h-1-y, w-1-x
			case 8: // rotate 90 CCW
				dx, dy = y, w-1-x
			}
			si := y*img.Stride + x*4
			di := dy*dst.Stride + dx*4
			copy(dst.Pix[di:di+4], img.Pix[si:si+4])
		}
	}
	return dst
}

func processGIF(data []byte) (*Result, error) {
	cfg, err := gif.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode gif: %w", err)
	}
	if err := checkSize(cfg.Width, cfg.Height); err != nil {
		return nil, err
	}
	return &Result{Data: data, Format: GIF, Width: cfg.Width, Height: cfg.Height}, nil
}
