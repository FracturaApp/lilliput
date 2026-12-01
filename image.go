package lilliput

// #include "opencv.hpp"
import "C"

import (
	"errors"
	"image"
	"image/color"
)

// ToImage returns a copy of the framebuffer's pixels as a standard library
// image, for use with the rest of the Go image ecosystem:
//
//   - 1-channel framebuffers become *image.Gray
//   - 3-channel (BGR) framebuffers become *image.RGBA (fully opaque)
//   - 4-channel (BGRA) framebuffers become *image.NRGBA
//
// The returned image does not share memory with the framebuffer.
func (f *Framebuffer) ToImage() (image.Image, error) {
	if f == nil || f.mat == nil || f.width <= 0 || f.height <= 0 {
		return nil, ErrFrameBufNoPixels
	}
	if f.pixelType.Depth() != 8 {
		return nil, errors.New("lilliput: ToImage supports only 8-bit framebuffers")
	}
	w, h := f.width, f.height
	stride := int(C.opencv_mat_get_step(f.mat))
	rect := image.Rect(0, 0, w, h)

	switch ch := f.pixelType.Channels(); ch {
	case 1:
		img := image.NewGray(rect)
		for y := 0; y < h; y++ {
			copy(img.Pix[y*img.Stride:y*img.Stride+w], f.buf[y*stride:])
		}
		return img, nil
	case 3, 4:
		var pix []uint8
		var pixStride int
		var out image.Image
		if ch == 3 {
			img := image.NewRGBA(rect)
			pix, pixStride, out = img.Pix, img.Stride, img
		} else {
			img := image.NewNRGBA(rect)
			pix, pixStride, out = img.Pix, img.Stride, img
		}
		for y := 0; y < h; y++ {
			src := f.buf[y*stride : y*stride+w*ch]
			dst := pix[y*pixStride : y*pixStride+w*4]
			for x, s, d := 0, 0, 0; x < w; x, s, d = x+1, s+ch, d+4 {
				dst[d] = src[s+2]
				dst[d+1] = src[s+1]
				dst[d+2] = src[s]
				if ch == 4 {
					dst[d+3] = src[s+3]
				} else {
					dst[d+3] = 0xFF
				}
			}
		}
		return out, nil
	default:
		return nil, errors.New("lilliput: ToImage supports only 1, 3 or 4 channel framebuffers")
	}
}

// NewFramebufferFromImage creates a Framebuffer holding a copy of img's
// pixels, ready to be resized or passed to an Encoder. See LoadImage for how
// the pixel format is chosen.
func NewFramebufferFromImage(img image.Image) (*Framebuffer, error) {
	if img == nil {
		return nil, errors.New("lilliput: image is nil")
	}
	b := img.Bounds()
	f := NewFramebuffer(b.Dx(), b.Dy())
	if err := f.LoadImage(img); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// LoadImage replaces the framebuffer's contents with a copy of img's pixels.
// Grayscale images (*image.Gray) are stored with 1 channel, images that report
// themselves opaque with 3 (BGR), and everything else with 4 (BGRA,
// non-premultiplied). Returns ErrBufTooSmall if the framebuffer was not
// created large enough to hold img.
func (f *Framebuffer) LoadImage(img image.Image) error {
	if img == nil {
		return errors.New("lilliput: image is nil")
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return ErrInvalidImage
	}

	channels := 4
	pixelType := PixelType(C.CV_8UC4)
	if _, ok := img.(*image.Gray); ok {
		channels, pixelType = 1, PixelType(C.CV_8UC1)
	} else if o, ok := img.(interface{ Opaque() bool }); ok && o.Opaque() {
		channels, pixelType = 3, PixelType(C.CV_8UC3)
	}

	if err := f.resizeMat(w, h, pixelType); err != nil {
		return err
	}
	stride := int(C.opencv_mat_get_step(f.mat))
	f.duration = 0
	f.xOffset, f.yOffset = 0, 0
	f.dispose, f.blend = DisposeToBackgroundColor, NoBlend

	switch src := img.(type) {
	case *image.Gray:
		for y := 0; y < h; y++ {
			off := src.PixOffset(b.Min.X, b.Min.Y+y)
			copy(f.buf[y*stride:y*stride+w], src.Pix[off:off+w])
		}
		return nil
	case *image.NRGBA:
		for y := 0; y < h; y++ {
			s := src.Pix[src.PixOffset(b.Min.X, b.Min.Y+y):]
			d := f.buf[y*stride:]
			for x := 0; x < w; x++ {
				d[x*channels], d[x*channels+1], d[x*channels+2] = s[x*4+2], s[x*4+1], s[x*4]
				if channels == 4 {
					d[x*channels+3] = s[x*4+3]
				}
			}
		}
		return nil
	}

	// Generic path: convert every pixel through the non-premultiplied model.
	for y := 0; y < h; y++ {
		d := f.buf[y*stride:]
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			d[x*channels], d[x*channels+1], d[x*channels+2] = c.B, c.G, c.R
			if channels == 4 {
				d[x*channels+3] = c.A
			}
		}
	}
	return nil
}
