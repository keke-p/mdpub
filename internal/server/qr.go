package server

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strconv"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
)

const (
	qrMinSize     = 64
	qrMaxSize     = 2048
	qrDefaultSize = 256
	qrMaxPathLen  = 1024
)

// handleQR renders a PNG QR code for BASE_URL + path.
//
//	GET /_admin/qr?path=/notes/hello/&size=256[&download=1]
//
// Only site-relative paths are accepted so the code always points at the
// public site (BASE_URL), never at an arbitrary URL.
func (s *Server) handleQR(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	path := q.Get("path")
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || len(path) > qrMaxPathLen ||
		strings.ContainsAny(path, " \t\r\n\\") {
		s.adminError(w, r, http.StatusBadRequest, "path は / で始まるサイト内パスを指定してください")
		return
	}
	size := qrDefaultSize
	if v := q.Get("size"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < qrMinSize || n > qrMaxSize {
			s.adminError(w, r, http.StatusBadRequest,
				"size は "+strconv.Itoa(qrMinSize)+"〜"+strconv.Itoa(qrMaxSize)+" の整数で指定してください")
			return
		}
		size = n
	}

	data, err := qrPNG(s.cfg.BaseURL+path, size)
	if err != nil {
		s.adminError(w, r, http.StatusBadRequest, "QRコードを生成できません: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if q.Get("download") == "1" {
		w.Header().Set("Content-Disposition", `attachment; filename="`+qrFilename(path, size)+`"`)
	}
	w.Write(data)
}

// qrPNG draws the code with whole-pixel modules (so every module has the same
// width, which matters for scanning at small sizes) centred on a size×size
// white canvas. The library's bitmap already includes the 4-module quiet zone.
func qrPNG(text string, size int) ([]byte, error) {
	code, err := qrcode.New(text, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	bm := code.Bitmap()
	modules := len(bm)
	scale := size / modules
	if scale < 1 {
		scale = 1
		size = modules
	}
	offset := (size - modules*scale) / 2

	img := image.NewPaletted(image.Rect(0, 0, size, size), color.Palette{color.White, color.Black})
	for my, row := range bm {
		for mx, black := range row {
			if !black {
				continue
			}
			x0, y0 := offset+mx*scale, offset+my*scale
			for y := y0; y < y0+scale; y++ {
				line := img.Pix[y*img.Stride:]
				for x := x0; x < x0+scale; x++ {
					line[x] = 1
				}
			}
		}
	}
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestCompression}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// qrFilename turns "/notes/hello/" into "qr-notes-hello-256.png".
func qrFilename(path string, size int) string {
	name := strings.Trim(path, "/")
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			return r
		}
		return '-'
	}, name)
	if name == "" {
		name = "top"
	}
	return "qr-" + name + "-" + strconv.Itoa(size) + ".png"
}
