package lilliput

// #include "opencv.hpp"
import "C"

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"strings"
	"time"
	"unsafe"
)

type ImageOpsSizeMethod int

const (
	ImageOpsNoResize ImageOpsSizeMethod = iota
	ImageOpsFit
	ImageOpsResize
)

// ImageOptions controls how ImageOps resizes and encodes the
// pixel data decoded from a Decoder
type ImageOptions struct {
	// FileType should be a string starting with '.', e.g.
	// ".jpeg"
	FileType string

	// Width controls the width of the output image
	Width int

	// Height controls the height of the output image
	Height int

	// ResizeMethod controls how the image will be transformed to
	// its output size. Notably, ImageOpsFit will do a cropping
	// resize, while ImageOpsResize will stretch the image.
	ResizeMethod ImageOpsSizeMethod

	// NormalizeOrientation is retained for compatibility and has no effect:
	// Transform always flips and rotates frames to undo EXIF (or AVIF
	// irot/imir) orientation, because the output carries no orientation tag
	// a viewer could apply instead. (Kept EXIF, see KeepEXIF, has its
	// Orientation reset to normal accordingly.)
	NormalizeOrientation bool

	// EncodeOptions controls the encode quality options
	EncodeOptions map[int]int

	// MaxEncodeFrames controls the maximum number of frames that will be resized
	MaxEncodeFrames int

	// MaxEncodeDuration controls the maximum duration of animated image that will be resized
	MaxEncodeDuration time.Duration

	// EncodeTimeout is a best effort timeout when encoding multiple frames.
	// It is checked between frames, so a single slow frame can overrun it.
	// Zero (the default) means no timeout. For cancellation, see
	// ImageOps.TransformContext.
	EncodeTimeout time.Duration

	// DisableAnimatedOutput controls the encoder behavior when given a multi-frame input
	DisableAnimatedOutput bool

	// Interpolation selects the resampling filter used when resizing. The
	// zero value, InterpolationArea, is the historical behaviour.
	Interpolation Interpolation

	// CropRect, when set, selects a region of the source image to keep before
	// any resizing takes place. Coordinates are in the orientation the frames
	// have once their orientation has been normalized. The
	// rectangle is clamped to the image; Transform returns ErrInvalidCropRect
	// if nothing remains. For animated images the same region is cropped from
	// every composited frame.
	//
	// The requested Width and Height then apply to the cropped region, so with
	// ImageOpsNoResize the output is exactly the cropped region.
	CropRect *image.Rectangle

	// KeepEXIF copies the source's EXIF metadata (JPEG, PNG, WebP or AVIF
	// sources) into the output (JPEG, PNG, WebP or AVIF). By default EXIF is
	// dropped. The Orientation tag is reset to normal because the pixels are
	// always rotated upright. Other tags are copied unchanged, so values such
	// as the original pixel dimensions describe the source image.
	//
	// EXIF can identify the camera, the time a photo was taken and, via GPS
	// tags, where. Consider StripGPS when publishing user content.
	KeepEXIF bool

	// StripGPS removes GPS location data from EXIF kept with KeepEXIF. If the
	// EXIF cannot be parsed reliably it is dropped entirely instead.
	StripGPS bool

	// StripICC writes no ICC colour profile to the output. By default the
	// source's profile is carried over so colours render as intended.
	StripICC bool

	// ForceSdr enables HDR to SDR tone mapping for images with PQ (Perceptual Quantizer) profiles.
	// When enabled, images with HDR color profiles will be tone-mapped to SDR for better compatibility.
	// Only applies to WebP and PNG output formats.
	ForceSdr bool
}

// ImageOps is a reusable object that can resize and encode images.
type ImageOps struct {
	frames                  []*Framebuffer
	frameIndex              int
	animatedCompositeBuffer *Framebuffer
	// cropBuffer holds the cropped region when ImageOptions.CropRect is set.
	cropBuffer *Framebuffer
	// Colour signalling resolved from the source container (PNG cICP).
	// `tonemapCICP` is set for an HDR source whose frames must be tone-mapped
	// on the way through; `outputCICP` is an SDR descriptor to re-emit on the
	// output. At most one is ever set.
	tonemapCICP *CICP
	outputCICP  *CICP
}

// NewImageOps creates a new ImageOps object that will operate
// on images up to maxSize on each axis. It initializes two framebuffers
// for double-buffering operations.
func NewImageOps(maxSize int) *ImageOps {
	frames := make([]*Framebuffer, 2)
	frames[0] = NewFramebuffer(maxSize, maxSize)
	frames[1] = NewFramebuffer(maxSize, maxSize)
	return &ImageOps{
		frames:     frames,
		frameIndex: 0,
	}
}

// active returns the currently active framebuffer used for operations
func (o *ImageOps) active() *Framebuffer {
	return o.frames[o.frameIndex]
}

// secondary returns the secondary framebuffer used for double-buffering operations
func (o *ImageOps) secondary() *Framebuffer {
	return o.frames[1-o.frameIndex]
}

// swap toggles between the active and secondary framebuffers
func (o *ImageOps) swap() {
	o.frameIndex = 1 - o.frameIndex
}

// Clear frees the pixel data held in all framebuffers. While not required between
// Transform operations, you can call this to reduce memory usage when the ImageOps
// object will be idle for a while.
func (o *ImageOps) Clear() {
	o.frames[0].Clear()
	o.frames[1].Clear()
	if o.animatedCompositeBuffer != nil {
		o.animatedCompositeBuffer.Clear()
	}
}

// Close releases resources associated with ImageOps
func (o *ImageOps) Close() {
	o.frames[0].Close()
	o.frames[1].Close()
	if o.animatedCompositeBuffer != nil {
		o.animatedCompositeBuffer.Close()
		o.animatedCompositeBuffer = nil
	}
}

// setupAnimatedFrameBuffers initializes the composite buffer needed for animated image processing.
// It creates a buffer with the appropriate number of channels based on whether the image has alpha.
// Returns an error if buffer creation fails.
func (o *ImageOps) setupAnimatedFrameBuffers(d Decoder, inputCanvasWidth, inputCanvasHeight int, hasAlpha bool) error {
	// Create a buffer to hold the composite of the current frame and the previous frame
	if o.animatedCompositeBuffer == nil {
		o.animatedCompositeBuffer = NewFramebuffer(inputCanvasWidth, inputCanvasHeight)
		if !hasAlpha {
			if err := o.animatedCompositeBuffer.Create3Channel(inputCanvasWidth, inputCanvasHeight); err != nil {
				return err
			}
		} else {
			if err := o.animatedCompositeBuffer.Create4Channel(inputCanvasWidth, inputCanvasHeight); err != nil {
				return err
			}
		}
		rect := image.Rect(0, 0, inputCanvasWidth, inputCanvasHeight)
		return o.animatedCompositeBuffer.ClearToTransparent(rect)
	}

	return nil
}

// decode reads the current frame from the decoder into the active framebuffer.
// Returns an error if decoding fails.
func (o *ImageOps) decode(d Decoder) error {
	active := o.active()
	if err := d.DecodeTo(active); err != nil {
		return err
	}
	// Tone-map HDR pixels immediately after decode, before any resize or
	// composite, so every later stage operates on SDR data.
	if o.tonemapCICP != nil {
		active.TonemapToSDR(*o.tonemapCICP)
	}
	return nil
}

// cropSource returns src, or the crop region of src when crop is non-nil.
// The cropped pixels live in o.cropBuffer, which is reused across frames.
func (o *ImageOps) cropSource(src *Framebuffer, crop *image.Rectangle) (*Framebuffer, error) {
	if crop == nil {
		return src, nil
	}
	if o.cropBuffer == nil {
		o.cropBuffer = NewFramebuffer(crop.Dx(), crop.Dy())
	}
	if err := src.Crop(*crop, o.cropBuffer); err != nil {
		return nil, err
	}
	return o.cropBuffer, nil
}

// fit resizes the active frame to fit within the specified dimensions while maintaining aspect ratio.
// For animated images, it handles frame compositing and disposal.
// When crop is non-nil, the input canvas dimensions must already describe the cropped region.
// Returns (true, nil) if resizing was performed successfully, (false, error) if an error occurred.
func (o *ImageOps) fit(d Decoder, canvasWidth, canvasHeight, inputCanvasWidth, inputCanvasHeight, outputCanvasWidth, outputCanvasHeight int, crop *image.Rectangle, interp Interpolation, isAnimated, hasAlpha bool) (bool, error) {
	newWidth, newHeight := calculateExpectedSize(inputCanvasWidth, inputCanvasHeight, outputCanvasWidth, outputCanvasHeight)

	if isAnimated {
		if err := o.setupAnimatedFrameBuffers(d, canvasWidth, canvasHeight, hasAlpha); err != nil {
			return false, err
		}

		// blend transparent pixels of the active frame with corresponding pixels of the previous canvas, creating a composite
		if err := o.applyBlendMethod(d); err != nil {
			return false, err
		}

		src, err := o.cropSource(o.animatedCompositeBuffer, crop)
		if err != nil {
			return false, err
		}

		// resize the composite to the output canvas size
		if err := src.FitWithInterpolation(newWidth, newHeight, o.secondary(), interp); err != nil {
			return false, err
		}

		// apply dispose method of the active frame to the composite
		if err := o.applyDisposeMethod(d); err != nil {
			return false, err
		}

		o.copyFramePropertiesAndSwap()
		return true, nil
	}

	// If the image is not animated, we can fit it directly.
	src, err := o.cropSource(o.active(), crop)
	if err != nil {
		return false, err
	}
	if err := src.FitWithInterpolation(newWidth, newHeight, o.secondary(), interp); err != nil {
		return false, err
	}
	o.copyFramePropertiesAndSwap()
	return true, nil
}

// resize scales the active frame to exactly match the specified dimensions.
// For animated images, it handles frame compositing and disposal.
// Returns (true, nil) if resizing was performed successfully, (false, error) if an error occurred.
func (o *ImageOps) resize(d Decoder, canvasWidth, canvasHeight, outputCanvasWidth, outputCanvasHeight int, crop *image.Rectangle, interp Interpolation, isAnimated, hasAlpha bool) (bool, error) {
	// If the image is animated, we need to resize the frame to the input canvas size
	// and then copy the previous frame's data to the working buffer.
	if isAnimated {
		if err := o.setupAnimatedFrameBuffers(d, canvasWidth, canvasHeight, hasAlpha); err != nil {
			return false, err
		}

		if err := o.applyBlendMethod(d); err != nil {
			return false, err
		}

		src, err := o.cropSource(o.animatedCompositeBuffer, crop)
		if err != nil {
			return false, err
		}

		if err := src.ResizeToWithInterpolation(outputCanvasWidth, outputCanvasHeight, o.secondary(), interp); err != nil {
			return false, err
		}

		if err := o.applyDisposeMethod(d); err != nil {
			return false, err
		}

		o.copyFramePropertiesAndSwap()
		return true, nil
	}

	src, err := o.cropSource(o.active(), crop)
	if err != nil {
		return false, err
	}
	if err := src.ResizeToWithInterpolation(outputCanvasWidth, outputCanvasHeight, o.secondary(), interp); err != nil {
		return false, err
	}
	o.copyFramePropertiesAndSwap()

	return true, nil
}

// calculateExpectedSize determines the final dimensions for an image based on
// original and requested sizes, handling special cases for square resizing
// and oversized requests.
func calculateExpectedSize(origWidth, origHeight, reqWidth, reqHeight int) (int, int) {
	if reqWidth == reqHeight && reqWidth > min(origWidth, origHeight) {
		// Square resize request larger than smaller original dimension
		minDim := min(origWidth, origHeight)
		return minDim, minDim
	} else if reqWidth > origWidth && reqHeight > origHeight && reqWidth != reqHeight {
		// Both dimensions larger than original and not square
		return origWidth, origHeight
	} else {
		// All other cases
		return reqWidth, reqHeight
	}
}

// normalizeOrientation applies EXIF orientation corrections to the active frame
// by performing the necessary flips and rotations.
func (o *ImageOps) normalizeOrientation(orientation ImageOrientation) {
	active := o.active()
	active.OrientationTransform(orientation)
}

// encode writes the active frame to an encoded format using the provided encoder
// and encoding options. Returns the encoded bytes or an error.
func (o *ImageOps) encode(e Encoder, opt map[int]int) ([]byte, error) {
	active := o.active()
	content, err := e.Encode(active, opt)
	if err != nil {
		return nil, err
	}
	return o.applyOutputCICP(content), nil
}

// encodeEmpty signals the encoder to finalize the encoding process without
// additional frame data. Used for handling animation termination.
func (o *ImageOps) encodeEmpty(e Encoder, opt map[int]int) ([]byte, error) {
	content, err := e.Encode(nil, opt)
	if err != nil {
		return nil, err
	}
	return o.applyOutputCICP(content), nil
}

// outputTagsICC reports whether an output format embeds an ICC profile at all.
// WebP and AVIF do; JPEG, PNG and GIF outputs carry none through the OpenCV
// encoder, and PNG has its own cICP channel so it never needs a synthesized
// profile.
func outputTagsICC(fileType string) bool {
	switch strings.ToLower(fileType) {
	case ".webp", ".avif":
		return true
	default:
		return false
	}
}

// applyOutputCICP re-attaches an SDR cICP chunk to a finished PNG so the
// source's colour signalling survives the transform. No-op for any other
// output format, and for HDR sources (whose pixels have been tone-mapped, so
// the source descriptor no longer applies).
func (o *ImageOps) applyOutputCICP(content []byte) []byte {
	if o.outputCICP == nil || len(content) == 0 {
		return content
	}
	if !bytes.HasPrefix(content, pngMagic) {
		return content
	}
	c := o.outputCICP
	var fullRange uint8
	if c.FullRange {
		fullRange = 1
	}
	newLen := C.opencv_png_insert_cicp(
		unsafe.Pointer(&content[0]),
		C.size_t(len(content)),
		C.size_t(cap(content)),
		C.uint8_t(c.Primaries),
		C.uint8_t(c.Transfer),
		C.uint8_t(c.Matrix),
		C.uint8_t(fullRange),
	)
	return content[:int(newLen)]
}

// skipToEnd advances the decoder to the final frame of an animation.
// Returns io.EOF when the end is reached or an error if seeking fails.
func (o *ImageOps) skipToEnd(d Decoder) error {
	var err error
	for {
		err = d.SkipFrame()
		if err != nil {
			return err
		}
	}
}

// Transform performs the requested transform operations on the Decoder specified by d.
// The result is written into the output buffer dst. A new slice pointing to dst is returned
// with its length set to the length of the resulting image. Errors may occur if the decoded
// image is too large for ImageOps or if Encoding fails.
//
// It is important that .Decode() not have been called already on d.
func (o *ImageOps) Transform(d Decoder, opt *ImageOptions, dst []byte) ([]byte, error) {
	return o.TransformContext(context.Background(), d, opt, dst)
}

// TransformContext is like Transform but stops early, returning ctx.Err(),
// once ctx is cancelled or its deadline passes. Cancellation is checked
// before each frame is decoded; an individual frame decode, resize or encode
// already in progress is not interrupted.
func (o *ImageOps) TransformContext(ctx context.Context, d Decoder, opt *ImageOptions, dst []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	defer func() {
		if o.animatedCompositeBuffer != nil {
			o.animatedCompositeBuffer.Close()
			o.animatedCompositeBuffer = nil
		}
		if o.cropBuffer != nil {
			o.cropBuffer.Close()
			o.cropBuffer = nil
		}
	}()

	inputHeader, enc, err := o.initializeTransform(d, opt, dst)
	if err != nil {
		return nil, err
	}
	defer enc.Close()

	frameCount := 0
	duration := time.Duration(0)
	encodeTimeoutTime := time.Now().Add(opt.EncodeTimeout)

	// transform the frames and encode them until we run out of frames or the timeout is reached
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		err = o.decode(d)
		emptyFrame := false
		if err != nil {
			if err != io.EOF {
				return nil, err
			}
			// io.EOF means we are out of frames, so we should signal to encoder to wrap up
			emptyFrame = true
		}

		duration += o.active().Duration()

		if opt.MaxEncodeDuration != 0 && duration > opt.MaxEncodeDuration {
			err = o.skipToEnd(d)
			if err != io.EOF {
				return nil, err
			}
			return o.encodeEmpty(enc, opt.EncodeOptions)
		}

		o.normalizeOrientation(inputHeader.Orientation())

		// transform the frame, resizing if necessary
		var swapped bool
		if !emptyFrame {
			swapped, err = o.transformCurrentFrame(d, opt, inputHeader, frameCount)
			if err != nil {
				return nil, err
			}
		}

		// encode the frame to the output buffer
		var content []byte
		if emptyFrame {
			content, err = o.encodeEmpty(enc, opt.EncodeOptions)
		} else {
			content, err = o.encode(enc, opt.EncodeOptions)
		}

		// content == nil and err == nil -- this is encoder telling us to do another frame
		if err != nil {
			return nil, err
		}

		if content != nil {
			return content, nil
		}

		frameCount++

		// break out if we're creating a single frame and we've already done one
		if opt.DisableAnimatedOutput {
			return o.encodeEmpty(enc, opt.EncodeOptions)
		}

		if opt.MaxEncodeFrames != 0 && frameCount == opt.MaxEncodeFrames {
			err = o.skipToEnd(d)
			if err != io.EOF {
				return nil, err
			}
			return o.encodeEmpty(enc, opt.EncodeOptions)
		}

		if opt.EncodeTimeout > 0 && time.Now().After(encodeTimeoutTime) {
			return nil, ErrEncodeTimeout
		}

		// for mulitple frames/gifs we need the decoded frame to be active again
		if swapped {
			o.swap()
		}
	}
}

// transformCurrentFrame applies the requested resize operation to the current frame.
// Handles both static and animated images, managing frame compositing when needed.
// Returns (true, nil) if transformation was performed, (false, error) if an error occurred.
func (o *ImageOps) transformCurrentFrame(d Decoder, opt *ImageOptions, inputHeader *ImageHeader, frameCount int) (bool, error) {
	if opt.ResizeMethod == ImageOpsNoResize && !inputHeader.IsAnimated() && opt.CropRect == nil {
		return false, nil
	}

	canvasWidth, canvasHeight := inputCanvasSize(opt, inputHeader)
	inputWidth, inputHeight := canvasWidth, canvasHeight

	var crop *image.Rectangle
	if opt.CropRect != nil {
		r := clampCropRect(*opt.CropRect, canvasWidth, canvasHeight)
		if r.Empty() {
			return false, ErrInvalidCropRect
		}
		crop = &r
		inputWidth, inputHeight = r.Dx(), r.Dy()
	}

	outputWidth, outputHeight := opt.Width, opt.Height
	if opt.ResizeMethod == ImageOpsNoResize {
		outputWidth, outputHeight = inputWidth, inputHeight
	}

	switch opt.ResizeMethod {
	case ImageOpsFit, ImageOpsNoResize:
		return o.fit(d, canvasWidth, canvasHeight, inputWidth, inputHeight, outputWidth, outputHeight, crop, opt.Interpolation, inputHeader.IsAnimated(), inputHeader.HasAlpha())
	case ImageOpsResize:
		return o.resize(d, canvasWidth, canvasHeight, outputWidth, outputHeight, crop, opt.Interpolation, inputHeader.IsAnimated(), inputHeader.HasAlpha())
	default:
		return false, fmt.Errorf("unknown resize method: %v", opt.ResizeMethod)
	}
}

// inputCanvasSize returns the canvas dimensions the decoded frames actually
// occupy. normalizeOrientation runs (unconditionally) before the frames are
// fitted or composited, so a 90/270 degree orientation has already swapped
// their axes by that point.
func inputCanvasSize(opt *ImageOptions, inputHeader *ImageHeader) (int, int) {
	if inputHeader.Orientation().SwapsAxes() {
		return inputHeader.Height(), inputHeader.Width()
	}
	return inputHeader.Width(), inputHeader.Height()
}

// initializeTransform prepares for image transformation by reading the input header
// and creating an appropriate encoder. Returns the header, encoder, and any error.
func (o *ImageOps) initializeTransform(d Decoder, opt *ImageOptions, dst []byte) (*ImageHeader, Encoder, error) {
	inputHeader, err := d.Header()
	if err != nil {
		return nil, nil, err
	}

	// Build encode config, including ICC override for HDR→SDR conversion
	encodeConfig := &EncodeConfig{
		StripICC: opt.StripICC,
	}
	if opt.KeepEXIF {
		// Frames are always rotated to the normal orientation, so the kept
		// EXIF must say so too.
		encodeConfig.EXIF = prepareEXIFForOutput(ExtractEXIF(d), opt.StripGPS)
	}
	if opt.ForceSdr {
		icc := d.ICC()
		if len(icc) > 0 && IsHDRICCProfile(icc) {
			encodeConfig.ICCOverride = SRGBICCProfile
		}
	}

	// Container-signalled colour (PNG cICP). Per PNG 3rd edition this takes
	// precedence over an embedded ICC profile, so it is resolved separately
	// from the ICC check above rather than folded into it: a source can carry
	// a cICP chunk with no ICC at all, which is exactly the HDR screenshot
	// case that previously fell through untouched and was rendered as sRGB.
	//
	// HDR sources are tone-mapped unconditionally rather than only under
	// ForceSdr, mirroring the AVIF decoder, which tone-maps HDR whenever
	// tone-mapping is enabled on the decoder. An SDR cICP is signalling only:
	// the pixels are already displayable, so the chunk is carried through to
	// the output untouched.
	if cicpSource, ok := d.(interface{ CICP() (CICP, bool) }); ok {
		if cicp, present := cicpSource.CICP(); present {
			if cicp.IsHDR() {
				o.tonemapCICP = &cicp
				// The pixels are tone-mapped to SDR BT.709 on decode, so any
				// profile embedded in the source no longer describes them.
				encodeConfig.ICCOverride = SRGBICCProfile
			} else {
				o.outputCICP = &cicp
			}

			// PNG is the only output format with a cICP channel of its own.
			// For every other sink the signalling would simply be dropped, so
			// carry it as a synthesized ICC profile instead. This also resolves
			// the PNG 3rd edition precedence rule: when a source carries both
			// cICP and iCCP, cICP wins, so the source profile is *replaced*
			// rather than merged, which is what discards a malformed source
			// iCCP blob.
			//
			// Restricted to the formats that embed a profile at all: JPEG and
			// GIF output carry none (cv::imencode drops it), so populating an
			// override for them would be inert at best. An HDR source is
			// excluded because its pixels have been tone-mapped to BT.709 and
			// the source primaries no longer describe them.
			if !cicp.IsHDR() && outputTagsICC(opt.FileType) {
				if synthesized := cicp.SynthesizeICC(); ICCHeaderIsSane(synthesized) {
					encodeConfig.ICCOverride = synthesized
				}
			}
		}
	}

	enc, err := NewEncoder(opt.FileType, d, dst, encodeConfig)
	if err != nil {
		return nil, nil, err
	}

	return inputHeader, enc, nil
}

// applyDisposeMethod handles frame disposal according to the active frame's
// dispose method in animated images. For frames marked with DisposeToBackgroundColor,
// it clears the affected region to transparent. For NoDispose, the previous frame's
// content is preserved.
func (o *ImageOps) applyDisposeMethod(d Decoder) error {
	active := o.active()
	switch active.dispose {
	case DisposeToBackgroundColor:
		rect := image.Rect(active.xOffset, active.yOffset, active.xOffset+active.Width(), active.yOffset+active.Height())
		return o.animatedCompositeBuffer.ClearToTransparent(rect)
	case NoDispose:
		// Do nothing
	}
	return nil
}

// applyBlendMethod composites the active frame onto the animation buffer using
// the specified blending mode (alpha blending or direct copy).
func (o *ImageOps) applyBlendMethod(d Decoder) error {
	active := o.active()
	rect := image.Rect(
		active.xOffset,
		active.yOffset,
		active.xOffset+active.Width(),
		active.yOffset+active.Height(),
	)

	switch active.blend {
	case UseAlphaBlending:
		return o.animatedCompositeBuffer.CopyToOffsetWithAlphaBlending(active, rect)
	case NoBlend:
		return o.animatedCompositeBuffer.CopyToOffsetNoBlend(active, rect)
	}
	return nil
}

// copyFramePropertiesAndSwap transfers animation metadata (duration, disposal method,
// and blend mode) from the active frame to the secondary frame, then swaps buffers.
func (o *ImageOps) copyFramePropertiesAndSwap() {
	o.secondary().duration = o.active().duration
	o.secondary().dispose = o.active().dispose
	o.secondary().blend = o.active().blend
	o.swap()
}
