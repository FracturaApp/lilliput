package lilliput

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"testing"
	"time"
)

// GPS latitude values chosen to be easy to spot in a byte dump.
var testGPSLatitude = []uint32{51, 1, 30, 1, 1234, 100}

// buildTestEXIF returns a little-endian EXIF payload with Orientation=6
// (rotate 90 CW), Make="TestCam" and a GPS IFD holding a latitude.
func buildTestEXIF() []byte {
	le := binary.LittleEndian
	var b []byte
	b = append(b, 'I', 'I', 42, 0)
	b = le.AppendUint32(b, 8) // IFD0 at 8

	// IFD0: 3 entries (12 bytes each) + next-IFD pointer
	const ifd0 = 8
	const ifd0Size = 2 + 3*12 + 4
	makeOff := ifd0 + ifd0Size // "TestCam\0" (8 bytes)
	gpsOff := makeOff + 8

	entry := func(tag, typ uint16, count, value uint32) {
		b = le.AppendUint16(b, tag)
		b = le.AppendUint16(b, typ)
		b = le.AppendUint32(b, count)
		b = le.AppendUint32(b, value)
	}
	b = le.AppendUint16(b, 3)
	entry(0x010F, 2, 8, uint32(makeOff))       // Make
	entry(exifTagOrientation, 3, 1, 6)         // Orientation
	entry(exifTagGPSIFD, 4, 1, uint32(gpsOff)) // GPS IFD pointer
	b = le.AppendUint32(b, 0)
	b = append(b, "TestCam\x00"...)

	// GPS IFD: 2 entries + next pointer, then 3 rationals out of line.
	latOff := gpsOff + 2 + 2*12 + 4
	b = le.AppendUint16(b, 2)
	entry(0x0001, 2, 2, uint32('N'))    // GPSLatitudeRef "N\0"
	entry(0x0002, 5, 3, uint32(latOff)) // GPSLatitude
	b = le.AppendUint32(b, 0)
	for _, v := range testGPSLatitude {
		b = le.AppendUint32(b, v)
	}
	return b
}

// exifIFD0Tag returns the raw 4-byte value field of tag in IFD0.
func exifIFD0Tag(t *testing.T, p []byte, tag uint16) ([]byte, bool) {
	t.Helper()
	order, ok := tiffByteOrder(p)
	if !ok {
		t.Fatalf("not a TIFF payload: % x", p[:min(len(p), 8)])
	}
	ifd, ok := readIFD(p, order, int(order.Uint32(p[4:])))
	if !ok {
		t.Fatal("malformed IFD0")
	}
	for i := 0; i < ifd.entries; i++ {
		e := ifd.entry(i)
		if order.Uint16(p[e:]) == tag {
			return p[e+8 : e+12], true
		}
	}
	return nil, false
}

// testJPEGWithEXIF returns a 40x20 JPEG (wider than tall) carrying exif.
func testJPEGWithEXIF(t *testing.T, exif []byte) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 20))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{R: 200, G: 100, B: 50, A: 255}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	out := make([]byte, buf.Len(), buf.Len()+len(exif)+64)
	copy(out, buf.Bytes())
	out = embedEXIFInJPEG(out, buf.Len(), exif)
	if jpegEXIF(out) == nil {
		t.Fatal("failed to build test JPEG with EXIF")
	}
	return out
}

func transformWith(t *testing.T, src []byte, opt ImageOptions) []byte {
	t.Helper()
	dec, err := NewDecoder(src)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	ops := NewImageOps(1024)
	defer ops.Close()
	opt.EncodeTimeout = time.Minute
	out, err := ops.Transform(dec, &opt, make([]byte, 4<<20))
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	return append([]byte(nil), out...)
}

func outputEXIF(t *testing.T, data []byte) []byte {
	t.Helper()
	dec, err := NewDecoder(data)
	if err != nil {
		t.Fatalf("NewDecoder(output): %v", err)
	}
	defer dec.Close()
	return ExtractEXIF(dec)
}

func TestKeepEXIF(t *testing.T) {
	src := testJPEGWithEXIF(t, buildTestEXIF())

	srcDec, err := NewDecoder(src)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	hdr, _ := srcDec.Header()
	if hdr.Orientation() != OrientationRightTop {
		t.Fatalf("source orientation = %d, want %d", hdr.Orientation(), OrientationRightTop)
	}
	srcDec.Close()

	for _, ext := range []string{".jpeg", ".png", ".webp", ".avif"} {
		t.Run(ext, func(t *testing.T) {
			out := transformWith(t, src, ImageOptions{FileType: ext, ResizeMethod: ImageOpsNoResize, KeepEXIF: true})
			exif := outputEXIF(t, out)
			if exif == nil {
				t.Fatal("output has no EXIF")
			}
			if v, ok := exifIFD0Tag(t, exif, exifTagOrientation); !ok || binary.LittleEndian.Uint16(v) != 1 {
				t.Fatalf("Orientation = % x (present=%v), want 1", v, ok)
			}
			if !bytes.Contains(exif, []byte("TestCam\x00")) {
				t.Fatal("Make tag was not preserved")
			}
			if _, ok := exifIFD0Tag(t, exif, exifTagGPSIFD); !ok {
				t.Fatal("GPS IFD was dropped without StripGPS")
			}
			// The pixels were rotated, so the output must be taller than wide.
			fb := decodeToFramebuffer(t, out)
			defer fb.Close()
			if fb.Width() != 20 || fb.Height() != 40 {
				t.Fatalf("output %dx%d, want 20x40", fb.Width(), fb.Height())
			}
		})
	}
}

func TestStripGPS(t *testing.T) {
	src := testJPEGWithEXIF(t, buildTestEXIF())
	var lat []byte
	for _, v := range testGPSLatitude {
		lat = binary.LittleEndian.AppendUint32(lat, v)
	}

	for _, ext := range []string{".jpeg", ".png", ".webp", ".avif"} {
		t.Run(ext, func(t *testing.T) {
			out := transformWith(t, src, ImageOptions{FileType: ext, ResizeMethod: ImageOpsNoResize, KeepEXIF: true, StripGPS: true})
			exif := outputEXIF(t, out)
			if exif == nil {
				t.Fatal("output has no EXIF")
			}
			if _, ok := exifIFD0Tag(t, exif, exifTagGPSIFD); ok {
				t.Fatal("GPS IFD pointer survived StripGPS")
			}
			if bytes.Contains(exif, lat) {
				t.Fatal("GPS coordinates are still present in the payload")
			}
			if bytes.Contains(out, lat) {
				t.Fatal("GPS coordinates are still present in the output file")
			}
			if !bytes.Contains(exif, []byte("TestCam\x00")) {
				t.Fatal("non-GPS tags were lost")
			}
		})
	}
}

func TestEXIFDroppedByDefault(t *testing.T) {
	src := testJPEGWithEXIF(t, buildTestEXIF())
	for _, ext := range []string{".jpeg", ".png", ".webp", ".avif"} {
		out := transformWith(t, src, ImageOptions{FileType: ext, ResizeMethod: ImageOpsNoResize})
		if exif := outputEXIF(t, out); exif != nil {
			t.Errorf("%s: output unexpectedly carries %d bytes of EXIF", ext, len(exif))
		}
	}
}

func TestExtractEXIFFromAVIF(t *testing.T) {
	data, err := os.ReadFile("testdata/paris_icc_exif_xmp.avif")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	dec, err := NewDecoder(data)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	exif := ExtractEXIF(dec)
	if _, ok := tiffByteOrder(exif); !ok {
		t.Fatalf("ExtractEXIF returned %d bytes without a TIFF header", len(exif))
	}
}

func TestPrepareEXIFRejectsMalformed(t *testing.T) {
	good := buildTestEXIF()
	cases := map[string][]byte{
		"empty":             nil,
		"not tiff":          []byte("hello world, not exif"),
		"truncated":         good[:20],
		"ifd0 out of range": append([]byte{'I', 'I', 42, 0, 0xFF, 0xFF, 0, 0}, make([]byte, 16)...),
	}
	for name, p := range cases {
		if out := prepareEXIFForOutput(p, true); out != nil {
			t.Errorf("%s: got %d bytes, want nil", name, len(out))
		}
	}
	// "Exif\0\0"-prefixed input is accepted.
	if out := prepareEXIFForOutput(append([]byte("Exif\x00\x00"), good...), false); out == nil {
		t.Error("prefixed payload was rejected")
	}
}

func TestStripICCOption(t *testing.T) {
	src, err := os.ReadFile("testdata/ferry_sunset.jpg")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	for _, ext := range []string{".jpeg", ".png", ".webp", ".avif"} {
		withICC := transformWith(t, src, ImageOptions{FileType: ext, Width: 32, Height: 32, ResizeMethod: ImageOpsFit})
		if len(readICC(t, withICC)) == 0 {
			t.Errorf("%s: ICC missing without StripICC", ext)
		}
		stripped := transformWith(t, src, ImageOptions{FileType: ext, Width: 32, Height: 32, ResizeMethod: ImageOpsFit, StripICC: true})
		if icc := readICC(t, stripped); len(icc) != 0 {
			t.Errorf("%s: %d-byte ICC profile survived StripICC", ext, len(icc))
		}
	}
}
