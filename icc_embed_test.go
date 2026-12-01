package lilliput

import (
	"bytes"
	"os"
	"testing"
	"time"
)

func readICC(t *testing.T, data []byte) []byte {
	t.Helper()
	dec, err := NewDecoder(data)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	return dec.ICC()
}

// JPEG and PNG output go through OpenCV, which drops colour profiles. The
// source profile must survive a Transform into either format.
func TestICCPreservedInJPEGAndPNGOutput(t *testing.T) {
	sources := []string{"testdata/ferry_sunset.jpg", "testdata/ferry_sunset.png"}
	outputs := []string{".jpeg", ".png"}

	for _, srcPath := range sources {
		src, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		wantICC := readICC(t, src)
		if len(wantICC) == 0 {
			t.Fatalf("%s has no ICC profile", srcPath)
		}
		for _, ext := range outputs {
			t.Run(srcPath+"->"+ext, func(t *testing.T) {
				dec, err := NewDecoder(src)
				if err != nil {
					t.Fatalf("NewDecoder: %v", err)
				}
				defer dec.Close()
				ops := NewImageOps(2048)
				defer ops.Close()
				out, err := ops.Transform(dec, &ImageOptions{
					FileType:      ext,
					Width:         64,
					Height:        64,
					ResizeMethod:  ImageOpsFit,
					EncodeTimeout: time.Minute,
				}, make([]byte, 4<<20))
				if err != nil {
					t.Fatalf("Transform: %v", err)
				}
				if got := readICC(t, out); !bytes.Equal(got, wantICC) {
					t.Fatalf("output ICC (%d bytes) does not match source (%d bytes)", len(got), len(wantICC))
				}
				// The output must still decode as an image of the right size.
				fb := decodeToFramebuffer(t, out)
				defer fb.Close()
				if fb.Width() != 64 || fb.Height() != 64 {
					t.Fatalf("output is %dx%d, want 64x64", fb.Width(), fb.Height())
				}
			})
		}
	}
}

func TestICCNotAddedWithoutSourceProfile(t *testing.T) {
	src, err := os.ReadFile("testdata/ferry_sunset_no_icc.jpg")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	dec, err := NewDecoder(src)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	ops := NewImageOps(2048)
	defer ops.Close()
	out, err := ops.Transform(dec, &ImageOptions{
		FileType: ".png", Width: 32, Height: 32, ResizeMethod: ImageOpsFit, EncodeTimeout: time.Minute,
	}, make([]byte, 4<<20))
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	if icc := readICC(t, out); len(icc) != 0 {
		t.Fatalf("unexpected %d-byte ICC profile in output", len(icc))
	}
}

func TestEmbedICCInJPEGSplitsLargeProfiles(t *testing.T) {
	// SOI, APP0 (JFIF, 16 bytes), then EOI.
	jpg := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0, 1, 1, 0, 0, 1, 0, 1, 0, 0, 0xFF, 0xD9}
	icc := bytes.Repeat([]byte{0xAB}, jpegMaxSegmentData*2+10)

	buf := make([]byte, len(jpg), len(jpg)+len(icc)+1024)
	copy(buf, jpg)
	out := embedICCInJPEG(buf, len(jpg), icc)

	if len(out) == len(jpg) {
		t.Fatal("profile was not embedded")
	}
	// APP2 segments must come after the JFIF APP0 segment.
	if out[20] != 0xFF || out[21] != 0xE2 {
		t.Fatalf("APP2 not inserted after APP0: % x", out[18:24])
	}
	if n := bytes.Count(out, []byte(jpegICCSignature)); n != 3 {
		t.Fatalf("got %d ICC segments, want 3", n)
	}
	if !bytes.HasSuffix(out, []byte{0xFF, 0xD9}) {
		t.Fatal("trailing data was not preserved")
	}

	// A second pass must not duplicate the profile.
	again := embedICCInJPEG(out[:cap(out)], len(out), icc)
	if len(again) != len(out) {
		t.Fatal("profile was embedded twice")
	}
}

func TestEmbedICCRespectsBufferCapacity(t *testing.T) {
	jpg := []byte{0xFF, 0xD8, 0xFF, 0xD9}
	icc := bytes.Repeat([]byte{1}, 100)
	buf := make([]byte, len(jpg), len(jpg)+10) // far too small
	copy(buf, jpg)
	if out := embedICCInJPEG(buf, len(jpg), icc); !bytes.Equal(out, jpg) {
		t.Fatalf("output changed despite insufficient capacity: % x", out)
	}

	png := buildOversizedPNG(t, 1, 1)
	pbuf := make([]byte, len(png), len(png)+4)
	copy(pbuf, png)
	if out := embedICCInPNG(pbuf, len(png), icc); !bytes.Equal(out, png) {
		t.Fatal("PNG output changed despite insufficient capacity")
	}
}
