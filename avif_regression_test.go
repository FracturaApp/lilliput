package lilliput

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"testing"
	"time"
)

// A grayscale JPEG decodes to a single-channel framebuffer. The AVIF encoder
// used to treat every input as BGR, reading three bytes per pixel from a
// one-byte-per-pixel buffer.
func TestGrayscaleJPEGToAVIF(t *testing.T) {
	const w, h = 64, 48
	src := image.NewGray(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			src.SetGray(x, y, color.Gray{Y: uint8((x * 255) / (w - 1))})
		}
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, src, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}

	dec, err := NewDecoder(jpg.Bytes())
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	hdr, err := dec.Header()
	if err != nil {
		t.Fatalf("Header: %v", err)
	}
	if hdr.PixelType().Channels() != 1 {
		t.Skipf("decoder produced %d channels, test needs a single-channel source", hdr.PixelType().Channels())
	}

	ops := NewImageOps(256)
	defer ops.Close()
	out, err := ops.Transform(dec, &ImageOptions{
		FileType:      ".avif",
		Width:         w,
		Height:        h,
		ResizeMethod:  ImageOpsNoResize,
		EncodeTimeout: time.Minute,
	}, make([]byte, 1<<20))
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	if !isAvif(out) {
		t.Fatalf("output is not AVIF")
	}

	avifDec, err := NewDecoder(out)
	if err != nil {
		t.Fatalf("decoding output: %v", err)
	}
	defer avifDec.Close()
	outHdr, err := avifDec.Header()
	if err != nil {
		t.Fatalf("output Header: %v", err)
	}
	if outHdr.Width() != w || outHdr.Height() != h {
		t.Fatalf("output is %dx%d, want %dx%d", outHdr.Width(), outHdr.Height(), w, h)
	}

	fb := NewFramebuffer(w, h)
	defer fb.Close()
	if err := avifDec.DecodeTo(fb); err != nil {
		t.Fatalf("DecodeTo: %v", err)
	}
	// The gradient runs dark (left) to light (right); check it survived.
	ch := fb.PixelType().Channels()
	left := fb.buf[(h/2*w+2)*ch]
	right := fb.buf[(h/2*w+w-3)*ch]
	if int(right)-int(left) < 150 {
		t.Fatalf("gradient lost: left=%d right=%d", left, right)
	}
}

// Opaque AVIFs advertise a 3-channel pixel type. The decoder used to always
// merge to 4 channels, which made OpenCV reallocate the destination Mat and
// leave the caller's framebuffer untouched (all zeroes, no error).
func TestOpaqueAVIFDecodeToFillsFramebuffer(t *testing.T) {
	buf, err := os.ReadFile("testdata/colors_sdr_srgb.avif")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	dec, err := NewDecoder(buf)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	hdr, err := dec.Header()
	if err != nil {
		t.Fatalf("Header: %v", err)
	}
	if hdr.HasAlpha() {
		t.Fatalf("test image unexpectedly has alpha")
	}
	fb := NewFramebuffer(hdr.Width(), hdr.Height())
	defer fb.Close()
	if err := dec.DecodeTo(fb); err != nil {
		t.Fatalf("DecodeTo: %v", err)
	}
	n := hdr.Width() * hdr.Height() * fb.PixelType().Channels()
	for _, b := range fb.buf[:n] {
		if b != 0 {
			return
		}
	}
	t.Fatal("decoded framebuffer is entirely zero")
}
