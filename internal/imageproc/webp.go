package imageproc

import (
	"bytes"
	"encoding/binary"
	"errors"
)

// VP8X feature flags.
const (
	vp8xFlagXMP  = 0x04
	vp8xFlagEXIF = 0x08
)

var errBadWebP = errors.New("invalid WebP file")

// processWebP removes EXIF and XMP chunks without re-encoding.
func processWebP(data []byte) (*Result, error) {
	out, w, h, err := StripWebPMetadata(data)
	if err != nil {
		return nil, err
	}
	if err := checkSize(w, h); err != nil {
		return nil, err
	}
	return &Result{Data: out, Format: WebP, Width: w, Height: h}, nil
}

// StripWebPMetadata returns a copy of a WebP file without "EXIF" and
// "XMP " chunks (clearing the corresponding VP8X flags), plus its size.
func StripWebPMetadata(data []byte) (out []byte, width, height int, err error) {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return nil, 0, 0, errBadWebP
	}
	riffSize := int(binary.LittleEndian.Uint32(data[4:]))
	end := 8 + riffSize
	if riffSize < 4 || end > len(data) {
		return nil, 0, 0, errBadWebP
	}
	var buf bytes.Buffer
	buf.Write(data[:12]) // RIFF size patched below
	vp8xPos := -1
	for i := 12; i < end; {
		if i+8 > end {
			return nil, 0, 0, errBadWebP
		}
		fourcc := string(data[i : i+4])
		n := int(binary.LittleEndian.Uint32(data[i+4:]))
		padded := n + n&1
		if n < 0 || i+8+n > end {
			return nil, 0, 0, errBadWebP
		}
		chunkEnd := min(i+8+padded, end)
		payload := data[i+8 : i+8+n]
		switch fourcc {
		case "EXIF", "XMP ":
			// dropped
		default:
			if fourcc == "VP8X" {
				if n < 10 {
					return nil, 0, 0, errBadWebP
				}
				vp8xPos = buf.Len()
				width = 1 + (int(payload[4]) | int(payload[5])<<8 | int(payload[6])<<16)
				height = 1 + (int(payload[7]) | int(payload[8])<<8 | int(payload[9])<<16)
			} else if width == 0 {
				switch fourcc {
				case "VP8 ":
					// frame tag (3) + start code 9d 01 2a + 14-bit width/height
					if n >= 10 && payload[3] == 0x9d && payload[4] == 0x01 && payload[5] == 0x2a {
						width = int(binary.LittleEndian.Uint16(payload[6:]) & 0x3fff)
						height = int(binary.LittleEndian.Uint16(payload[8:]) & 0x3fff)
					}
				case "VP8L":
					if n >= 5 && payload[0] == 0x2f {
						bits := binary.LittleEndian.Uint32(payload[1:])
						width = int(bits&0x3fff) + 1
						height = int((bits>>14)&0x3fff) + 1
					}
				}
			}
			buf.Write(data[i:chunkEnd])
			if chunkEnd-i < 8+padded { // odd-sized last chunk without padding
				buf.WriteByte(0)
			}
		}
		i = chunkEnd
	}
	if width == 0 || height == 0 {
		return nil, 0, 0, errBadWebP
	}
	out = buf.Bytes()
	if vp8xPos >= 0 {
		out[vp8xPos+8] &^= vp8xFlagEXIF | vp8xFlagXMP
	}
	binary.LittleEndian.PutUint32(out[4:], uint32(len(out)-8))
	return out, width, height, nil
}
