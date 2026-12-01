package lilliput

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"testing"
)

// noisePNG returns a w x h opaque PNG of random pixels: the worst case for
// any lossy codec, so an exact round trip proves the encode was lossless.
func noisePNG(t *testing.T, w, h int, seed int64) []byte {
	t.Helper()
	r := rand.New(rand.NewSource(seed))
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i] = uint8(r.Intn(256))
		img.Pix[i+1] = uint8(r.Intn(256))
		img.Pix[i+2] = uint8(r.Intn(256))
		img.Pix[i+3] = 255
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

// encodeFramebuffer decodes src and re-encodes it to ext with opts.
func encodeFramebuffer(t *testing.T, src []byte, ext string, opts map[int]int) ([]byte, *Framebuffer) {
	t.Helper()
	dec, err := NewDecoder(src)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	hdr, err := dec.Header()
	if err != nil {
		t.Fatalf("Header: %v", err)
	}
	fb := NewFramebuffer(hdr.Width(), hdr.Height())
	if err := dec.DecodeTo(fb); err != nil {
		t.Fatalf("DecodeTo: %v", err)
	}
	enc, err := NewEncoder(ext, dec, make([]byte, 8<<20), nil)
	if err != nil {
		t.Fatalf("NewEncoder: %v", err)
	}
	defer enc.Close()
	out, err := enc.Encode(fb, opts)
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	if out == nil {
		// Some encoders only emit on flush.
		if out, err = enc.Encode(nil, opts); err != nil {
			t.Fatalf("Encode(flush): %v", err)
		}
	}
	return append([]byte(nil), out...), fb
}

// bgrPixels returns the decoded image as packed BGR bytes.
func bgrPixels(t *testing.T, fb *Framebuffer) []byte {
	t.Helper()
	ch := fb.PixelType().Channels()
	out := make([]byte, 0, fb.Width()*fb.Height()*3)
	for i := 0; i < fb.Width()*fb.Height(); i++ {
		out = append(out, fb.buf[i*ch:i*ch+3]...)
	}
	return out
}

func TestLosslessRoundTrip(t *testing.T) {
	src := noisePNG(t, 48, 32, 1)
	cases := []struct {
		name string
		ext  string
		opts map[int]int
	}{
		{"webp", ".webp", map[int]int{WebpLossless: 1}},
		// A low quality alongside the lossless flag must not win, whatever
		// order the options are visited in.
		{"webp with low quality", ".webp", map[int]int{WebpQuality: 10, WebpLossless: 1}},
		{"avif", ".avif", map[int]int{AvifLossless: 1, AvifSpeed: 10}},
		{"avif with low quality and 420", ".avif", map[int]int{AvifLossless: 1, AvifQuality: 10, AvifChromaSubsampling: AvifChroma420, AvifSpeed: 10}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for i := 0; i < 4; i++ { // vary map iteration order
				out, srcFb := encodeFramebuffer(t, src, tc.ext, tc.opts)
				got := decodeToFramebuffer(t, out)
				if !bytes.Equal(bgrPixels(t, got), bgrPixels(t, srcFb)) {
					got.Close()
					srcFb.Close()
					t.Fatalf("pixels differ after %s round trip", tc.ext)
				}
				got.Close()
				srcFb.Close()
			}
		})
	}
}

func TestLossyIsNotLossless(t *testing.T) {
	// Sanity check that the round-trip comparison above can fail.
	src := noisePNG(t, 48, 32, 2)
	out, srcFb := encodeFramebuffer(t, src, ".webp", map[int]int{WebpQuality: 50})
	defer srcFb.Close()
	got := decodeToFramebuffer(t, out)
	defer got.Close()
	if bytes.Equal(bgrPixels(t, got), bgrPixels(t, srcFb)) {
		t.Fatal("lossy WebP unexpectedly reproduced noise exactly")
	}
}

// av1cSubsampling reads chroma_subsampling_x/y from the first av1C box.
func av1cSubsampling(t *testing.T, avif []byte) (int, int) {
	t.Helper()
	i := bytes.Index(avif, []byte("av1C"))
	if i < 0 || i+7 > len(avif) {
		t.Fatal("no av1C box in output")
	}
	b := avif[i+4+2] // marker/version, profile/level, then this byte
	return int(b>>3) & 1, int(b>>2) & 1
}

func TestAvifChromaSubsampling(t *testing.T) {
	src := noisePNG(t, 32, 32, 3)
	cases := []struct {
		mode   int
		sx, sy int
	}{
		{AvifChroma444, 0, 0},
		{AvifChroma422, 1, 0},
		{AvifChroma420, 1, 1},
	}
	for _, tc := range cases {
		out, fb := encodeFramebuffer(t, src, ".avif", map[int]int{AvifChromaSubsampling: tc.mode, AvifSpeed: 10})
		fb.Close()
		if sx, sy := av1cSubsampling(t, out); sx != tc.sx || sy != tc.sy {
			t.Errorf("mode %d: got subsampling (%d,%d), want (%d,%d)", tc.mode, sx, sy, tc.sx, tc.sy)
		}
		decodeToFramebuffer(t, out).Close()
	}

	dec, err := NewDecoder(src)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	fb := decodeToFramebuffer(t, src)
	defer fb.Close()
	enc, err := NewEncoder(".avif", dec, make([]byte, 1<<20), nil)
	if err != nil {
		t.Fatalf("NewEncoder: %v", err)
	}
	defer enc.Close()
	if _, err := enc.Encode(fb, map[int]int{AvifChromaSubsampling: 411}); err == nil {
		t.Fatal("expected an error for an unsupported subsampling mode")
	}
}

func TestResizeInterpolation(t *testing.T) {
	// A 2x2 checkerboard of black and white.
	img := image.NewGray(image.Rect(0, 0, 2, 2))
	img.SetGray(0, 0, color.Gray{Y: 255})
	img.SetGray(1, 1, color.Gray{Y: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	src := decodeToFramebuffer(t, buf.Bytes())
	defer src.Close()

	distinct := func(interp Interpolation) int {
		dst := NewFramebuffer(16, 16)
		defer dst.Close()
		if err := src.ResizeToWithInterpolation(16, 16, dst, interp); err != nil {
			t.Fatalf("ResizeToWithInterpolation(%d): %v", interp, err)
		}
		seen := map[byte]bool{}
		for _, v := range dst.buf[:16*16*dst.PixelType().Channels()] {
			seen[v] = true
		}
		return len(seen)
	}
	if n := distinct(InterpolationNearest); n != 2 {
		t.Errorf("nearest produced %d distinct values, want 2", n)
	}
	for _, interp := range []Interpolation{InterpolationLinear, InterpolationCubic, InterpolationLanczos} {
		if n := distinct(interp); n <= 2 {
			t.Errorf("interpolation %d produced only %d distinct values", interp, n)
		}
	}

	dst := NewFramebuffer(16, 16)
	defer dst.Close()
	if err := src.ResizeToWithInterpolation(16, 16, dst, Interpolation(99)); err == nil {
		t.Fatal("expected an error for an unknown interpolation")
	}
	if err := src.FitWithInterpolation(16, 16, dst, Interpolation(-1)); err == nil {
		t.Fatal("expected an error for an unknown interpolation")
	}
	if err := src.FitWithInterpolation(16, 16, dst, InterpolationNearest); err != nil || errors.Is(err, ErrResizeFailed) {
		t.Fatalf("FitWithInterpolation: %v", err)
	}
}

func TestTransformInterpolationOption(t *testing.T) {
	img := image.NewGray(image.Rect(0, 0, 2, 2))
	img.SetGray(0, 0, color.Gray{Y: 255})
	img.SetGray(1, 1, color.Gray{Y: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	dec, err := NewDecoder(buf.Bytes())
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	ops := NewImageOps(64)
	defer ops.Close()
	out, err := ops.Transform(dec, &ImageOptions{
		FileType:      ".png",
		Width:         16,
		Height:        16,
		ResizeMethod:  ImageOpsResize,
		Interpolation: InterpolationNearest,
	}, make([]byte, 1<<20))
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	fb := decodeToFramebuffer(t, out)
	defer fb.Close()
	seen := map[byte]bool{}
	for _, v := range fb.buf[:16*16*fb.PixelType().Channels()] {
		seen[v] = true
	}
	if len(seen) != 2 {
		t.Fatalf("nearest-neighbour Transform produced %d distinct values, want 2", len(seen))
	}
}
