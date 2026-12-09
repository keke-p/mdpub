//go:build ignore

// Generates the test images in this directory:
//
//	go run ./internal/imageproc/testdata/gen.go
//
// Every file carries the marker string "SecretCam" inside its metadata
// (EXIF Make / PNG tEXt / WebP XMP) so tests can check it is removed.
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
)

const dir = "internal/imageproc/testdata"

// tiff builds a little-endian TIFF/EXIF block with IFD0 entries
// Make="SecretCam" and Orientation=o.
func tiff(o uint16) []byte {
	var b bytes.Buffer
	le := binary.LittleEndian
	b.WriteString("II")
	binary.Write(&b, le, uint16(42))
	binary.Write(&b, le, uint32(8)) // IFD0 offset
	binary.Write(&b, le, uint16(2)) // entries
	make_ := []byte("SecretCam\x00")
	dataOff := uint32(8 + 2 + 2*12 + 4)
	// Make (0x010F), ASCII, count, offset
	binary.Write(&b, le, uint16(0x010F))
	binary.Write(&b, le, uint16(2))
	binary.Write(&b, le, uint32(len(make_)))
	binary.Write(&b, le, dataOff)
	// Orientation (0x0112), SHORT, 1, value
	binary.Write(&b, le, uint16(0x0112))
	binary.Write(&b, le, uint16(3))
	binary.Write(&b, le, uint32(1))
	binary.Write(&b, le, o)
	binary.Write(&b, le, uint16(0))
	binary.Write(&b, le, uint32(0)) // next IFD
	b.Write(make_)
	return b.Bytes()
}

// halves returns a w x h image: left half red, right half blue.
func halves(w, h int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.RGBA{255, 0, 0, 255}
			if x >= w/2 {
				c = color.RGBA{0, 0, 255, 255}
			}
			img.Set(x, y, c)
		}
	}
	return img
}

func jpegWithExif() []byte {
	var raw bytes.Buffer
	jpeg.Encode(&raw, halves(64, 32), &jpeg.Options{Quality: 95})
	app1 := append([]byte("Exif\x00\x00"), tiff(6)...)
	var out bytes.Buffer
	out.Write(raw.Bytes()[:2]) // SOI
	out.Write([]byte{0xFF, 0xE1})
	binary.Write(&out, binary.BigEndian, uint16(len(app1)+2))
	out.Write(app1)
	out.Write(raw.Bytes()[2:])
	return out.Bytes()
}

func pngChunk(typ string, data []byte) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.BigEndian, uint32(len(data)))
	b.WriteString(typ)
	b.Write(data)
	binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	return b.Bytes()
}

func pngWithExif() []byte {
	var raw bytes.Buffer
	png.Encode(&raw, halves(40, 20))
	b := raw.Bytes()
	// Insert eXIf (orientation 3) and tEXt right after IHDR (8 + 25 bytes).
	ihdrEnd := 8 + 25
	var out bytes.Buffer
	out.Write(b[:ihdrEnd])
	out.Write(pngChunk("eXIf", tiff(3)))
	out.Write(pngChunk("tEXt", []byte("Comment\x00SecretCam")))
	out.Write(b[ihdrEnd:])
	return out.Bytes()
}

func riffChunk(fourcc string, data []byte) []byte {
	var b bytes.Buffer
	b.WriteString(fourcc)
	binary.Write(&b, binary.LittleEndian, uint32(len(data)))
	b.Write(data)
	if len(data)%2 == 1 {
		b.WriteByte(0)
	}
	return b.Bytes()
}

func webpWithMeta() []byte {
	// 16x8 lossless WebP (left red, right blue) encoded by libwebp.
	base, _ := hex.DecodeString("5249464626000000574542505650384c190000002f0fc001000f10f3bffff31f0ec482c9fca53b5388e87fe40000")
	vp8l := base[12:] // the VP8L chunk, header included
	vp8x := make([]byte, 10)
	vp8x[0] = 0x08 | 0x04 // EXIF + XMP
	w, h := 16-1, 8-1
	vp8x[4], vp8x[5], vp8x[6] = byte(w), byte(w>>8), byte(w>>16)
	vp8x[7], vp8x[8], vp8x[9] = byte(h), byte(h>>8), byte(h>>16)
	var body bytes.Buffer
	body.WriteString("WEBP")
	body.Write(riffChunk("VP8X", vp8x))
	body.Write(vp8l)
	body.Write(riffChunk("EXIF", tiff(1)))
	body.Write(riffChunk("XMP ", []byte(`<x:xmpmeta xmlns:x="adobe:ns:meta/"><rdf:Description tiff:Make="SecretCam"/></x:xmpmeta>`)))
	var out bytes.Buffer
	out.WriteString("RIFF")
	binary.Write(&out, binary.LittleEndian, uint32(body.Len()))
	out.Write(body.Bytes())
	return out.Bytes()
}

func main() {
	files := map[string][]byte{
		"orientation6.jpg": jpegWithExif(),
		"exif.png":         pngWithExif(),
		"meta.webp":        webpWithMeta(),
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			panic(err)
		}
	}
}
