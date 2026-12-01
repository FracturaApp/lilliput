package lilliput

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"testing"
)

func TestImageRoundTrip(t *testing.T) {
	nrgba := image.NewNRGBA(image.Rect(0, 0, 7, 5))
	for i := range nrgba.Pix {
		nrgba.Pix[i] = uint8(i * 7)
	}
	gray := image.NewGray(image.Rect(0, 0, 7, 5))
	for i := range gray.Pix {
		gray.Pix[i] = uint8(i * 3)
	}
	opaque := image.NewRGBA(image.Rect(0, 0, 7, 5))
	for i := range opaque.Pix {
		opaque.Pix[i] = uint8(i * 5)
		if i%4 == 3 {
			opaque.Pix[i] = 0xFF
		}
	}

	cases := []struct {
		name     string
		img      image.Image
		channels int
	}{
		{"nrgba with alpha", nrgba, 4},
		{"gray", gray, 1},
		{"opaque rgba", opaque, 3},
		{"sub-image with offset bounds", nrgba.SubImage(image.Rect(2, 1, 6, 4)), 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fb, err := NewFramebufferFromImage(tc.img)
			if err != nil {
				t.Fatalf("NewFramebufferFromImage: %v", err)
			}
			defer fb.Close()
			b := tc.img.Bounds()
			if fb.Width() != b.Dx() || fb.Height() != b.Dy() || fb.PixelType().Channels() != tc.channels {
				t.Fatalf("got %dx%d %dch, want %dx%d %dch", fb.Width(), fb.Height(), fb.PixelType().Channels(), b.Dx(), b.Dy(), tc.channels)
			}
			out, err := fb.ToImage()
			if err != nil {
				t.Fatalf("ToImage: %v", err)
			}
			for y := 0; y < b.Dy(); y++ {
				for x := 0; x < b.Dx(); x++ {
					want := color.NRGBAModel.Convert(tc.img.At(b.Min.X+x, b.Min.Y+y))
					got := color.NRGBAModel.Convert(out.At(x, y))
					if want != got {
						t.Fatalf("pixel (%d,%d): got %v, want %v", x, y, got, want)
					}
				}
			}
		})
	}
}

// ToImage of a decoded PNG must agree with the standard library's decoder.
func TestToImageMatchesImagePNG(t *testing.T) {
	data := quadrantPNG(t, 30, 20)
	want, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	fb := decodeToFramebuffer(t, data)
	defer fb.Close()
	got, err := fb.ToImage()
	if err != nil {
		t.Fatalf("ToImage: %v", err)
	}
	for y := 0; y < 20; y++ {
		for x := 0; x < 30; x++ {
			if a, b := color.NRGBAModel.Convert(got.At(x, y)), color.NRGBAModel.Convert(want.At(x, y)); a != b {
				t.Fatalf("pixel (%d,%d): got %v, want %v", x, y, a, b)
			}
		}
	}
}

// Video frames use a padded row stride; ToImage must honour it.
func TestToImageFromVideoFrame(t *testing.T) {
	// 100px wide: not a multiple of 32, so the decoder pads each row.
	data, err := os.ReadFile("testdata/testsrc_100x60.mp4")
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
	fb := NewFramebuffer(hdr.Width()+32, hdr.Height())
	defer fb.Close()
	if err := dec.DecodeTo(fb); err != nil {
		t.Fatalf("DecodeTo: %v", err)
	}
	img, err := fb.ToImage()
	if err != nil {
		t.Fatalf("ToImage: %v", err)
	}
	if img.Bounds().Dx() != hdr.Width() || img.Bounds().Dy() != hdr.Height() {
		t.Fatalf("got %v, want %dx%d", img.Bounds(), hdr.Width(), hdr.Height())
	}
	// Compare against the same frame decoded by ffmpeg. Ignoring the padded
	// stride shears the picture and blows the error up by an order of magnitude.
	refData, err := os.ReadFile("testdata/testsrc_100x60_frame0.png")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	ref, err := png.Decode(bytes.NewReader(refData))
	if err != nil {
		t.Fatalf("png.Decode: %v", err)
	}
	var diff, n int
	for y := 0; y < hdr.Height(); y++ {
		for x := 0; x < hdr.Width(); x++ {
			a := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			b := color.NRGBAModel.Convert(ref.At(x, y)).(color.NRGBA)
			diff += absDiff(a.R, b.R) + absDiff(a.G, b.G) + absDiff(a.B, b.B)
			n += 3
		}
	}
	if mean := float64(diff) / float64(n); mean > maxMeanFrameError {
		t.Fatalf("mean per-channel error vs ffmpeg reference = %.1f, want <= %d", mean, maxMeanFrameError)
	} else {
		t.Logf("mean per-channel error vs ffmpeg reference = %.2f", mean)
	}
}

const maxMeanFrameError = 20

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}

// Encoders must work with no source decoder, as when encoding an image.Image.
func TestEncodeImageWithoutDecoder(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 40, 30))
	draw.Draw(src, src.Bounds(), &image.Uniform{color.NRGBA{R: 200, G: 30, B: 90, A: 255}}, image.Point{}, draw.Src)
	draw.Draw(src, image.Rect(0, 0, 20, 30), &image.Uniform{color.NRGBA{R: 10, G: 220, B: 40, A: 128}}, image.Point{}, draw.Src)

	fb, err := NewFramebufferFromImage(src)
	if err != nil {
		t.Fatalf("NewFramebufferFromImage: %v", err)
	}
	defer fb.Close()

	for _, ext := range []string{".png", ".jpeg", ".webp", ".avif"} {
		t.Run(ext, func(t *testing.T) {
			enc, err := NewEncoder(ext, nil, make([]byte, 1<<20), nil)
			if err != nil {
				t.Fatalf("NewEncoder: %v", err)
			}
			defer enc.Close()
			out, err := enc.Encode(fb, nil)
			if err != nil {
				t.Fatalf("Encode: %v", err)
			}
			if out == nil {
				if out, err = enc.Encode(nil, nil); err != nil {
					t.Fatalf("Encode(flush): %v", err)
				}
			}
			got := decodeToFramebuffer(t, out)
			defer got.Close()
			if got.Width() != 40 || got.Height() != 30 {
				t.Fatalf("decoded %dx%d, want 40x30", got.Width(), got.Height())
			}
		})
	}
}

func TestLoadImageFromJPEG(t *testing.T) {
	// image/jpeg decodes to *image.YCbCr, which takes the generic path.
	src := image.NewRGBA(image.Rect(0, 0, 16, 16))
	draw.Draw(src, src.Bounds(), &image.Uniform{color.RGBA{R: 255, A: 255}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 100}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	ycc, err := jpeg.Decode(&buf)
	if err != nil {
		t.Fatalf("jpeg.Decode: %v", err)
	}
	fb, err := NewFramebufferFromImage(ycc)
	if err != nil {
		t.Fatalf("NewFramebufferFromImage: %v", err)
	}
	defer fb.Close()
	if fb.PixelType().Channels() != 3 {
		t.Fatalf("got %d channels, want 3 for an opaque YCbCr image", fb.PixelType().Channels())
	}
	if b, g, r := bgrAt(fb, 8, 8); r < 240 || g > 15 || b > 15 {
		t.Fatalf("centre pixel = (%d,%d,%d) BGR, want red", b, g, r)
	}
}

func TestLoadImageTooLarge(t *testing.T) {
	fb := NewFramebuffer(4, 4)
	defer fb.Close()
	if err := fb.LoadImage(image.NewNRGBA(image.Rect(0, 0, 10, 10))); err != ErrBufTooSmall {
		t.Fatalf("got %v, want ErrBufTooSmall", err)
	}
	if _, err := (&Framebuffer{}).ToImage(); err != ErrFrameBufNoPixels {
		t.Fatalf("got %v, want ErrFrameBufNoPixels", err)
	}
}
