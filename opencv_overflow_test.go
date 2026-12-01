package lilliput

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"math"
	"testing"
)

// buildOversizedPNG returns a structurally valid PNG whose IHDR declares the
// given dimensions as 8-bit RGBA, followed by a few rows of real pixel data.
func buildOversizedPNG(t *testing.T, width, height uint32) []byte {
	t.Helper()
	var out bytes.Buffer
	out.Write(pngMagic)

	writeChunk := func(typ string, data []byte) {
		var hdr [4]byte
		binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
		out.Write(hdr[:])
		out.WriteString(typ)
		out.Write(data)
		crc := crc32.NewIEEE()
		crc.Write([]byte(typ))
		crc.Write(data)
		binary.BigEndian.PutUint32(hdr[:], crc.Sum32())
		out.Write(hdr[:])
	}

	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:], width)
	binary.BigEndian.PutUint32(ihdr[4:], height)
	ihdr[8] = 8 // bit depth
	ihdr[9] = 6 // colour type: RGBA
	writeChunk("IHDR", ihdr)

	// A handful of filter-type-0 rows filled with 0x41 so that, if a decode
	// were allowed to proceed, it would write well past a small framebuffer.
	var raw bytes.Buffer
	row := make([]byte, 1+int(width)*4)
	for i := 1; i < len(row); i++ {
		row[i] = 0x41
	}
	for i := 0; i < 4; i++ {
		raw.Write(row)
	}
	var idat bytes.Buffer
	zw := zlib.NewWriter(&idat)
	zw.Write(raw.Bytes())
	zw.Close()
	writeChunk("IDAT", idat.Bytes())
	writeChunk("IEND", nil)
	return out.Bytes()
}

// TestResizeMatRejectsOverflowingDimensions guards against the
// width*height*elemsize product wrapping around in opencv_mat_create_from_data,
// which previously let a tiny buffer be wrapped by a huge cv::Mat and turned
// the subsequent decode into a heap out-of-bounds write.
func TestResizeMatRejectsOverflowingDimensions(t *testing.T) {
	png := buildOversizedPNG(t, 32768, 32768) // 32768*32768*4 == 1<<32
	dec, err := NewDecoder(png)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	hdr, err := dec.Header()
	if err != nil {
		t.Fatalf("Header: %v", err)
	}
	pixelType := hdr.PixelType()

	cases := []struct {
		name          string
		width, height int
	}{
		{"product wraps to zero", 32768, 32768},
		{"product wraps to small value", 46341, 46341},
		{"negative width", -1, 16},
		{"negative height", 16, -1},
		{"both negative", -65536, -65536},
		{"width truncated by C.int", math.MaxInt32 + 2, 1},
		{"height truncated by C.int", 1, math.MaxInt32 + 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fb := NewFramebuffer(16, 16)
			defer fb.Close()
			if err := fb.resizeMat(tc.width, tc.height, pixelType); !errors.Is(err, ErrBufTooSmall) {
				t.Fatalf("resizeMat(%d, %d) = %v, want ErrBufTooSmall", tc.width, tc.height, err)
			}
		})
	}
}

// TestDecodeOversizedPNGIntoSmallFramebuffer is the end-to-end version of the
// above: decoding the crafted image into a small framebuffer must fail cleanly.
func TestDecodeOversizedPNGIntoSmallFramebuffer(t *testing.T) {
	png := buildOversizedPNG(t, 32768, 32768)
	dec, err := NewDecoder(png)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()

	fb := NewFramebuffer(64, 64)
	defer fb.Close()
	if err := dec.DecodeTo(fb); err == nil {
		t.Fatal("DecodeTo succeeded on an image far larger than the framebuffer")
	}
}

func TestNewFramebufferInvalidDimensions(t *testing.T) {
	for _, dims := range [][2]int{{0, 0}, {-1, 5}, {5, -1}, {math.MaxInt / 2, 3}} {
		fb := NewFramebuffer(dims[0], dims[1])
		fb.Clear()
		if err := fb.Create4Channel(1, 1); !errors.Is(err, ErrBufTooSmall) {
			t.Fatalf("NewFramebuffer(%d, %d).Create4Channel = %v, want ErrBufTooSmall", dims[0], dims[1], err)
		}
		fb.Close()
	}
}
