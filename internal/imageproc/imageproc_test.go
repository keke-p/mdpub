package imageproc

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"testing"
)

var marker = []byte("SecretCam")

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func isRed(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return r > 0xc000 && g < 0x4000 && b < 0x4000
}

func isBlue(c color.Color) bool {
	r, g, b, _ := c.RGBA()
	return b > 0xc000 && r < 0x4000 && g < 0x4000
}

func TestDetect(t *testing.T) {
	cases := map[string]Format{
		"orientation6.jpg": JPEG,
		"exif.png":         PNG,
		"meta.webp":        WebP,
	}
	for name, want := range cases {
		got, err := Detect(readTestdata(t, name))
		if err != nil || got != want {
			t.Errorf("Detect(%s) = %v, %v; want %v", name, got, err, want)
		}
	}
	for _, bad := range [][]byte{
		[]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`),
		[]byte(`<?xml version="1.0"?><svg/>`),
		[]byte("RIFF\x00\x00\x00\x00WAVEfmt "),
		{},
	} {
		if _, err := Detect(bad); err != ErrUnsupported {
			t.Errorf("Detect(%q) err = %v, want ErrUnsupported", bad, err)
		}
	}
}

func TestJPEGOrientationAndExifRemoval(t *testing.T) {
	in := readTestdata(t, "orientation6.jpg")
	if !bytes.Contains(in, marker) || jpegOrientation(in) != 6 {
		t.Fatal("test image does not carry the expected EXIF data")
	}
	res, err := Process(in, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if res.Format != JPEG || res.Ext() != "jpg" {
		t.Errorf("format = %v", res.Format)
	}
	if bytes.Contains(res.Data, marker) || bytes.Contains(res.Data, []byte("Exif\x00\x00")) {
		t.Error("EXIF data was not removed")
	}
	// 64x32 rotated 90° clockwise -> 32x64; the red left half is now on top.
	if res.Width != 32 || res.Height != 64 {
		t.Fatalf("size = %dx%d, want 32x64", res.Width, res.Height)
	}
	img, err := jpeg.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatal(err)
	}
	if !isRed(img.At(16, 8)) || !isBlue(img.At(16, 56)) {
		t.Errorf("unexpected orientation: top=%v bottom=%v", img.At(16, 8), img.At(16, 56))
	}
	sum := sha256.Sum256(res.Data)
	if res.Hash != hex.EncodeToString(sum[:]) {
		t.Error("hash is not sha256 of the output")
	}
}

func TestPNGExifRemoval(t *testing.T) {
	in := readTestdata(t, "exif.png")
	res, err := Process(in, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(res.Data, marker) || bytes.Contains(res.Data, []byte("eXIf")) || bytes.Contains(res.Data, []byte("tEXt")) {
		t.Error("PNG metadata was not removed")
	}
	// Orientation 3 = rotate 180: red half moves to the right.
	img, err := png.Decode(bytes.NewReader(res.Data))
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 40 || res.Height != 20 || !isBlue(img.At(5, 10)) || !isRed(img.At(35, 10)) {
		t.Errorf("unexpected result %dx%d left=%v right=%v", res.Width, res.Height, img.At(5, 10), img.At(35, 10))
	}
}

func TestResize(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 300, 120))
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	res, err := Process(buf.Bytes(), 100)
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 100 || res.Height != 40 {
		t.Errorf("size = %dx%d, want 100x40", res.Width, res.Height)
	}
	// Small images are not enlarged.
	res, err = Process(buf.Bytes(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 300 || res.Height != 120 {
		t.Errorf("size = %dx%d, want 300x120", res.Width, res.Height)
	}
}

func TestWebPChunksStripped(t *testing.T) {
	in := readTestdata(t, "meta.webp")
	res, err := Process(in, 2000)
	if err != nil {
		t.Fatal(err)
	}
	out := res.Data
	if bytes.Contains(out, marker) || bytes.Contains(out, []byte("EXIF")) || bytes.Contains(out, []byte("XMP ")) {
		t.Error("EXIF/XMP chunks were not removed")
	}
	if res.Width != 16 || res.Height != 8 {
		t.Errorf("size = %dx%d, want 16x8", res.Width, res.Height)
	}
	// RIFF size must match, VP8X flags must be cleared, the image data unchanged.
	if got := int(out[4]) | int(out[5])<<8 | int(out[6])<<16 | int(out[7])<<24; got != len(out)-8 {
		t.Errorf("RIFF size = %d, want %d", got, len(out)-8)
	}
	if string(out[12:16]) != "VP8X" || out[20]&(vp8xFlagEXIF|vp8xFlagXMP) != 0 {
		t.Errorf("VP8X flags not cleared: % x", out[12:24])
	}
	vp8l := bytes.Index(in, []byte("VP8L"))
	if !bytes.Contains(out, in[vp8l:vp8l+8+0x19]) {
		t.Error("image bitstream was modified")
	}
}

func TestWebPSimpleFormats(t *testing.T) {
	// Plain lossless WebP without VP8X: dimensions come from the VP8L header.
	in, _ := hex.DecodeString("5249464626000000574542505650384c190000002f0fc001000f10f3bffff31f0ec482c9fca53b5388e87fe40000")
	res, err := Process(in, 2000)
	if err != nil {
		t.Fatal(err)
	}
	if res.Width != 16 || res.Height != 8 || !bytes.Equal(res.Data, in) {
		t.Errorf("got %dx%d, changed=%v", res.Width, res.Height, !bytes.Equal(res.Data, in))
	}
	if _, err := Process([]byte("RIFF\x04\x00\x00\x00WEBP"), 2000); err == nil {
		t.Error("expected error for truncated WebP")
	}
}

func TestGIFKeptAsIs(t *testing.T) {
	pal := color.Palette{color.Black, color.White}
	g := &gif.GIF{}
	for i := 0; i < 3; i++ {
		frame := image.NewPaletted(image.Rect(0, 0, 10, 6), pal)
		frame.SetColorIndex(i, 0, 1)
		g.Image = append(g.Image, frame)
		g.Delay = append(g.Delay, 10)
	}
	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, g); err != nil {
		t.Fatal(err)
	}
	res, err := Process(buf.Bytes(), 4) // maxEdge does not apply to GIF
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(res.Data, buf.Bytes()) || res.Width != 10 || res.Height != 6 {
		t.Error("GIF was modified")
	}
	out, err := gif.DecodeAll(bytes.NewReader(res.Data))
	if err != nil || len(out.Image) != 3 {
		t.Errorf("animation broken: %v frames, %v", len(out.Image), err)
	}
}

func TestApplyOrientationAll(t *testing.T) {
	// 2x1 image: [A B]. Expected layouts for each orientation.
	a, b := []byte{1, 0, 0, 255}, []byte{2, 0, 0, 255}
	src := image.NewRGBA(image.Rect(0, 0, 2, 1))
	copy(src.Pix[0:4], a)
	copy(src.Pix[4:8], b)
	want := map[int][]byte{ // first pixel value(s) in row-major order
		1: {1, 2}, 2: {2, 1}, 3: {2, 1}, 4: {1, 2},
		5: {1, 2}, 6: {1, 2}, 7: {2, 1}, 8: {2, 1},
	}
	for o, w := range want {
		out := applyOrientation(src, o)
		var got []byte
		for i := 0; i < len(out.Pix); i += 4 {
			got = append(got, out.Pix[i])
		}
		if !bytes.Equal(got, w) {
			t.Errorf("orientation %d: got %v want %v (bounds %v)", o, got, w, out.Bounds())
		}
		if o >= 5 && out.Bounds().Dx() != 1 {
			t.Errorf("orientation %d: axes not swapped", o)
		}
	}
}

func TestDecompressionBombRejected(t *testing.T) {
	// A PNG header claiming 20000x20000 pixels.
	src := image.NewGray(image.Rect(0, 0, 1, 1))
	var buf bytes.Buffer
	png.Encode(&buf, src)
	b := buf.Bytes()
	b[16], b[17], b[18], b[19] = 0, 0, 0x4e, 0x20 // width 20000
	b[20], b[21], b[22], b[23] = 0, 0, 0x4e, 0x20 // height 20000
	if _, err := Process(b, 2000); err == nil {
		t.Error("expected error for oversized image")
	}
}
