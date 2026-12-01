package lilliput

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
	"time"
)

// quadrantPNG returns an opaque w x h PNG whose four quadrants are red,
// green, blue and white (top-left, top-right, bottom-left, bottom-right).
func quadrantPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var c color.NRGBA
			switch {
			case x < w/2 && y < h/2:
				c = color.NRGBA{R: 255, A: 255}
			case y < h/2:
				c = color.NRGBA{G: 255, A: 255}
			case x < w/2:
				c = color.NRGBA{B: 255, A: 255}
			default:
				c = color.NRGBA{R: 255, G: 255, B: 255, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func decodeToFramebuffer(t *testing.T, data []byte) *Framebuffer {
	t.Helper()
	dec, err := NewDecoder(data)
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
	return fb
}

// bgrAt returns the B, G, R values of pixel (x, y).
func bgrAt(fb *Framebuffer, x, y int) (uint8, uint8, uint8) {
	ch := fb.PixelType().Channels()
	i := (y*fb.Width() + x) * ch
	return fb.buf[i], fb.buf[i+1], fb.buf[i+2]
}

func TestFramebufferCrop(t *testing.T) {
	src := decodeToFramebuffer(t, quadrantPNG(t, 40, 20))
	defer src.Close()

	t.Run("quadrant", func(t *testing.T) {
		dst := NewFramebuffer(20, 10)
		defer dst.Close()
		if err := src.Crop(image.Rect(20, 0, 40, 10), dst); err != nil {
			t.Fatalf("Crop: %v", err)
		}
		if dst.Width() != 20 || dst.Height() != 10 {
			t.Fatalf("got %dx%d, want 20x10", dst.Width(), dst.Height())
		}
		for _, p := range []image.Point{{0, 0}, {19, 9}, {10, 5}} {
			if b, g, r := bgrAt(dst, p.X, p.Y); b != 0 || g != 255 || r != 0 {
				t.Fatalf("pixel %v = (%d,%d,%d) BGR, want green", p, b, g, r)
			}
		}
	})

	t.Run("clamped to bounds", func(t *testing.T) {
		dst := NewFramebuffer(40, 20)
		defer dst.Close()
		if err := src.Crop(image.Rect(30, 15, 100, 100), dst); err != nil {
			t.Fatalf("Crop: %v", err)
		}
		if dst.Width() != 10 || dst.Height() != 5 {
			t.Fatalf("got %dx%d, want 10x5", dst.Width(), dst.Height())
		}
		if b, g, r := bgrAt(dst, 0, 0); b != 255 || g != 255 || r != 255 {
			t.Fatalf("pixel = (%d,%d,%d) BGR, want white", b, g, r)
		}
	})

	t.Run("empty after clamping", func(t *testing.T) {
		dst := NewFramebuffer(40, 20)
		defer dst.Close()
		if err := src.Crop(image.Rect(50, 50, 60, 60), dst); !errors.Is(err, ErrInvalidCropRect) {
			t.Fatalf("got %v, want ErrInvalidCropRect", err)
		}
	})

	t.Run("destination too small", func(t *testing.T) {
		dst := NewFramebuffer(2, 2)
		defer dst.Close()
		if err := src.Crop(image.Rect(0, 0, 20, 10), dst); !errors.Is(err, ErrBufTooSmall) {
			t.Fatalf("got %v, want ErrBufTooSmall", err)
		}
	})

	t.Run("destination is source", func(t *testing.T) {
		if err := src.Crop(image.Rect(0, 0, 10, 10), src); err == nil {
			t.Fatal("expected an error when cropping into the source framebuffer")
		}
	})
}

func TestTransformCropRect(t *testing.T) {
	data := quadrantPNG(t, 200, 100)

	cases := []struct {
		name         string
		opt          ImageOptions
		wantW, wantH int
		wantB, wantG uint8
		wantR        uint8
	}{
		{
			name:  "no resize keeps the cropped region",
			opt:   ImageOptions{CropRect: &image.Rectangle{Min: image.Pt(0, 50), Max: image.Pt(100, 100)}, ResizeMethod: ImageOpsNoResize},
			wantW: 100, wantH: 50,
			wantB: 255, // blue quadrant
		},
		{
			name:  "resize scales the cropped region",
			opt:   ImageOptions{CropRect: &image.Rectangle{Min: image.Pt(100, 0), Max: image.Pt(200, 50)}, ResizeMethod: ImageOpsResize, Width: 30, Height: 30},
			wantW: 30, wantH: 30,
			wantG: 255, // green quadrant
		},
		{
			name:  "fit within the cropped region",
			opt:   ImageOptions{CropRect: &image.Rectangle{Min: image.Pt(100, 50), Max: image.Pt(200, 100)}, ResizeMethod: ImageOpsFit, Width: 20, Height: 20},
			wantW: 20, wantH: 20,
			wantB: 255, wantG: 255, wantR: 255, // white quadrant
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dec, err := NewDecoder(data)
			if err != nil {
				t.Fatalf("NewDecoder: %v", err)
			}
			defer dec.Close()
			ops := NewImageOps(256)
			defer ops.Close()
			opt := tc.opt
			opt.FileType = ".png"
			opt.EncodeTimeout = time.Minute
			out, err := ops.Transform(dec, &opt, make([]byte, 1<<20))
			if err != nil {
				t.Fatalf("Transform: %v", err)
			}
			fb := decodeToFramebuffer(t, out)
			defer fb.Close()
			if fb.Width() != tc.wantW || fb.Height() != tc.wantH {
				t.Fatalf("got %dx%d, want %dx%d", fb.Width(), fb.Height(), tc.wantW, tc.wantH)
			}
			if b, g, r := bgrAt(fb, fb.Width()/2, fb.Height()/2); b != tc.wantB || g != tc.wantG || r != tc.wantR {
				t.Fatalf("centre pixel = (%d,%d,%d) BGR, want (%d,%d,%d)", b, g, r, tc.wantB, tc.wantG, tc.wantR)
			}
		})
	}

	t.Run("rect outside image", func(t *testing.T) {
		dec, err := NewDecoder(data)
		if err != nil {
			t.Fatalf("NewDecoder: %v", err)
		}
		defer dec.Close()
		ops := NewImageOps(256)
		defer ops.Close()
		_, err = ops.Transform(dec, &ImageOptions{
			FileType:      ".png",
			CropRect:      &image.Rectangle{Min: image.Pt(500, 500), Max: image.Pt(600, 600)},
			EncodeTimeout: time.Minute,
		}, make([]byte, 1<<20))
		if !errors.Is(err, ErrInvalidCropRect) {
			t.Fatalf("got %v, want ErrInvalidCropRect", err)
		}
	})
}

func TestTransformCropRectAnimated(t *testing.T) {
	data, err := os.ReadFile("testdata/party-discord.gif")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	dec, err := NewDecoder(data)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	defer dec.Close()
	hdr, err := dec.Header()
	if err != nil {
		t.Fatalf("Header: %v", err)
	}
	if !hdr.IsAnimated() {
		t.Fatal("test image is not animated")
	}
	cropW, cropH := hdr.Width()/2, hdr.Height()/2

	ops := NewImageOps(1024)
	defer ops.Close()
	out, err := ops.Transform(dec, &ImageOptions{
		FileType:      ".webp",
		CropRect:      &image.Rectangle{Max: image.Pt(cropW, cropH)},
		ResizeMethod:  ImageOpsNoResize,
		EncodeTimeout: time.Minute,
	}, make([]byte, 8<<20))
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	outDec, err := NewDecoder(out)
	if err != nil {
		t.Fatalf("decoding output: %v", err)
	}
	defer outDec.Close()
	outHdr, err := outDec.Header()
	if err != nil {
		t.Fatalf("output Header: %v", err)
	}
	if outHdr.Width() != cropW || outHdr.Height() != cropH {
		t.Fatalf("got %dx%d, want %dx%d", outHdr.Width(), outHdr.Height(), cropW, cropH)
	}
	if !outHdr.IsAnimated() {
		t.Fatal("output lost its animation")
	}
}
