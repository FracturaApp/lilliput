package lilliput

// #include "opencv.hpp"
import "C"

import (
	"errors"
	"image"
)

// Crop extracts the rectangular sub-region described by rect and writes it
// into dst without resampling. rect is clamped to the framebuffer bounds; if
// nothing is left after clamping, ErrInvalidCropRect is returned. dst must be
// a different Framebuffer, created (via NewFramebuffer) large enough to hold
// the cropped dimensions; its contents are replaced.
//
// Unlike Fit, which performs a centre crop towards a target aspect ratio, Crop
// extracts an arbitrary, caller-positioned rectangle.
func (f *Framebuffer) Crop(rect image.Rectangle, dst *Framebuffer) error {
	if f == nil || f.mat == nil {
		return ErrFrameBufNoPixels
	}
	if dst == nil {
		return errors.New("lilliput: Crop destination framebuffer is nil")
	}
	if dst == f {
		return errors.New("lilliput: Crop destination must differ from the source framebuffer")
	}

	rect = clampCropRect(rect, f.width, f.height)
	if rect.Empty() {
		return ErrInvalidCropRect
	}
	w, h := rect.Dx(), rect.Dy()

	cropped := C.opencv_mat_crop(f.mat, C.int(rect.Min.X), C.int(rect.Min.Y), C.int(w), C.int(h))
	if cropped == nil {
		return ErrInvalidCropRect
	}
	defer C.opencv_mat_release(cropped)

	if err := dst.resizeMat(w, h, f.pixelType); err != nil {
		return err
	}
	if !C.opencv_mat_copy_to(cropped, dst.mat) {
		return errors.New("lilliput: failed to copy cropped region")
	}
	return nil
}

// clampCropRect normalises rect and clamps it to a width x height image.
func clampCropRect(rect image.Rectangle, width, height int) image.Rectangle {
	return rect.Canon().Intersect(image.Rect(0, 0, width, height))
}
