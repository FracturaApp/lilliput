# lilliput

[lilliput](https://en.wiktionary.org/wiki/lilliputian#Adjective) resizes images in Go.

Lilliput relies on mature, high-performance C libraries to do most of the work of
decompressing, resizing and compressing images. It aims to do as little memory
allocation as possible and especially not to create garbage in Go. As a result,
it is suitable for very high throughput image resizing services.

Lilliput supports resizing JPEG, PNG, WebP (both static and animated), AVIF (both static and animated), and animated GIFs. It can also convert between these formats.
Lilliput also has some support for getting the first frame from MOV and WEBM
videos.

**Lilliput presently only supports OSX ARM64 and Linux.**

## Example

Lilliput comes with a [fully working example](examples/main.go) that runs on the command line. The
example takes a user supplied filename and prints some basic info about the file.
It then resizes and transcodes the image (if flags are supplied) and saves the
resulting file.

To use the example, `go get github.com/FracturaApp/lilliput` and then run
`go build` from the examples/ directory.

## License

Lilliput is released under MIT license (see [LICENSE](LICENSE)). Additionally, lilliput ships with other
libraries, each provided under its own license. See [third-party-licenses](third-party-licenses/) for
more info.

## Usage

First, `import "github.com/FracturaApp/lilliput"`.

### Decoder

Lilliput is concerned with in-memory images, so the decoder requires image
data to be in a []byte buffer.

```go
func lilliput.NewDecoder([]byte buf) (lilliput.Decoder, error)
```

Create a new `Decoder` object from the compressed image contained by `buf`.
This will return an error when the magic bytes of the buffer don't match
one of the supported image types.

```go
func (d lilliput.Decoder) Header() (lilliput.ImageHeader, error)
```

Read and return the image's header. The header contains the image's metadata.
Returns error if the image has a malformed header. An image with a malformed
header cannot be decoded.

```go
func (d lilliput.Decoder) Description() string
```

Returns a string describing the image's type, e.g. `"JPEG"` or `"PNG"`.

```go
func (h lilliput.Decoder) Duration() time.Duration
```

Returns the length of the content. Returns 0 for static images and
animated GIFs.

```go
func (d lilliput.Decoder) DecodeTo(f *lilliput.Framebuffer) error
```

Fully decodes the image and writes its pixel data to `f`. Returns an error
if the decoding process fails. If the image contains multiple frames,
then each call returns a subsequent frame. `io.EOF` is returned when the image
does not contain any more data to be decoded.

**Users of lilliput generally should not call `DecodeTo` and should instead
use an ImageOps object.**

```go
func (d lilliput.Decoder) Close()
```

Closes the decoder and releases resources. The Decoder object must have
`.Close()` called when it is no longer in use.

### ImageOps

Lilliput provides a convenience object to handle image resizing and encoding from an
open Decoder object. The ImageOps object can be created and then reused, which reduces memory
allocations. Generally, users should prefer the ImageOps object over manually controlling
the resize and encode process.

```go
func lilliput.NewImageOps(dimension int) *lilliput.ImageOps
```

Create an ImageOps object that can operate on images up to `dimension x dimension` pixels in size.
This object can be reused for multiple operations.

```go
func (o *lilliput.ImageOps) Transform(decoder lilliput.Decoder, opts *lilliput.ImageOptions, dst []byte) ([]byte, error)
```

Transform the compressed image contained in a Decoder object into the desired output type. **The decoder must not
have DecodeTo() called on it already.** However, it is ok to call `decoder.Header()` if you would like to check
image properties before transforming the image. Returns an error if the resize or encoding process fails.

The resulting compressed image will be written into `dst`. The returned []byte
slice will point to the same region as `dst` but with a different length, so that you can tell where the image ends.

```go
func (o *lilliput.ImageOps) TransformContext(ctx context.Context, decoder lilliput.Decoder, opts *lilliput.ImageOptions, dst []byte) ([]byte, error)
```

Like `Transform`, but stops early and returns `ctx.Err()` once `ctx` is cancelled or its deadline passes.
Cancellation is checked before each frame, so it is most useful for long animations; a single frame
already being decoded or encoded is not interrupted.

Fields for `lilliput.ImageOptions` are as follows

* `FileType`: file extension type, e.g. `".jpeg"`

* `Width`: number of pixels of width of output image

* `Height`: number of pixels of height of output image

* `ResizeMethod`: one of `lilliput.ImageOpsNoResize`, `lilliput.ImageOpsFit` or `lilliput.ImageOpsResize`.
`Fit` behavior is the same as `Framebuffer.Fit()` -- it performs a cropping resize that does not stretch
the image. `Resize` behaves like `Framebuffer.ResizeTo()` and stretches to exactly `Width` x `Height`.

* `Interpolation`: the resampling filter used when resizing: `InterpolationArea` (the default; best
for downscaling), `InterpolationNearest` (keeps hard pixel edges), `InterpolationLinear`,
`InterpolationCubic` or `InterpolationLanczos` (sharpest, slowest).

* `CropRect`: optional `*image.Rectangle` selecting a region of the source to keep before resizing.
Coordinates are in the image's upright orientation (after EXIF/AVIF orientation is undone). The
rectangle is clamped to the image bounds, and `ErrInvalidCropRect` is returned if nothing remains.
`Width`/`Height` then apply to the cropped region, so with `ImageOpsNoResize` the output is exactly
the cropped region. Animated images have the same region cropped from every frame.

* `NormalizeOrientation`: retained for compatibility; it has no effect. `Transform()` always rotates
and flips the output to undo EXIF (and AVIF `irot`/`imir`) orientation, because the output carries no
orientation tag a viewer could apply instead.

* `EncodeOptions`: Of type `map[int]int`, same options accepted as [Encoder.Encode()](#encoder). This
controls output encode quality.

* `EncodeTimeout`: best-effort limit on the total time spent encoding an animation, checked between
frames. Zero (the default) means no limit. See also `TransformContext`.

* `MaxEncodeFrames` / `MaxEncodeDuration`: stop after this many frames, or this much animation
time. Zero means no limit.

* `DisableAnimatedOutput`: encode only the first frame of an animated source.

* `KeepEXIF`: copy the source's EXIF metadata (from JPEG, PNG, WebP or AVIF) into the output (JPEG,
PNG, WebP or AVIF). EXIF is dropped by default. The Orientation tag is reset to normal to match the
upright pixels; other tags are copied unchanged. EXIF that cannot be parsed is dropped.

* `StripGPS`: with `KeepEXIF`, remove GPS location data from the kept EXIF. EXIF can reveal where a
photo was taken, so consider setting this when publishing user content.

* `StripICC`: write no ICC colour profile. By default the source's profile is carried into the output
so that wide-gamut images keep their colours.

* `ForceSdr`: enable HDR to SDR tone mapping for images with PQ (Perceptual Quantizer) ICC
profiles. Only applies to WebP and PNG output.

```go
func (o *lilliput.ImageOps) Clear()
```

Clear out all pixel data contained in ImageOps object from any previous operations.
This function does not need to be called between Transform() calls. The user may choose
to do this if they want to remove image data from memory.

```go
func (o *lilliput.ImageOps) Close()
```

Close the ImageOps object and release resources. The ImageOps object must have `.Close()` called when it is no longer in use.

### ImageHeader

This interface returns basic metadata about an image. It is created by
calling `Decoder.Header()`.

```go
func (h lilliput.ImageHeader) Width() int
```

Returns the image's width in number of pixels.

```go
func (h lilliput.ImageHeader) Height() int
```

Returns the image's height in number of pixels.

```go
func (h lilliput.ImageHeader) PixelType() lilliput.PixelType
```

Returns the basic pixel type for the image's pixels.

```go
func (h lilliput.ImageHeader) Orientation() lilliput.ImageOrientation
```

Returns the metadata-based orientation of the image. This function can
be called on all image types but presently only detects orientation in
JPEG images. An orientation value of 1 indicates default orientation.
All other values indicate some kind of rotation or mirroring.

### PixelType

```go
func (p lilliput.PixelType) Depth() int
```

Returns the number of bits per pixel.

```go
func (p lilliput.PixelType) Channels() int
```

Returns the number of channels per pixel, e.g. 3 for RGB or 4 for RGBA.

### Framebuffer

This type contains a raw array of pixels, decompressed from an image.
In general, you will want to use the ImageOps object instead of operating on
Framebuffers manually.

```go
func lilliput.NewFramebuffer(width, height int) *lilliput.Framebuffer
```

Create a new Framebuffer with given dimensions without any pixel data.

```go
func (f *lilliput.Framebuffer) Clear()
```

Set contents of framebuffer to 0, clearing out any previous pixel data.

```go
func (f *lilliput.Framebuffer) Width() int
```

Returns the width in number of pixels of the contained pixel data, if any.
This does not return the capacity of the buffer.

```go
func (f *lilliput.Framebuffer) Height() int
```

Returns the height in number of pixels of the contained pixel data, if any.
This does not return the capacity of the buffer.

```go
func (f *lilliput.Framebuffer) PixelType() lilliput.PixelType
```

Returns the `PixelType` of the contained pixel data, if any.

```go
func (f *lilliput.Framebuffer) OrientationTransform(orientation lilliput.ImageOrientation)
```

Rotate and/or mirror framebuffer according to orientation value. If you
pass the `orientation` value given by the image's `ImageHeader`, then the
resulting image has its orientation normalized to the
default orientation.

```go
func (f *lilliput.Framebuffer) ResizeTo(width, height int, dst *lilliput.Framebuffer) error
```

Perform a resize into `dst` of `f` according to given dimensions. This function does not
preserve the source's aspect ratio if the new dimensions have a different ratio. The
resize can fail if the destination is not large enough to hold the new image.

```go
func (f *lilliput.Framebuffer) Fit(width, height int, dst *lilliput.Framebuffer) error
```

Perform a cropping resize into `dst` of `f` according to given dimensions. This function
does preserve the source's aspect ratio. The image will be cropped along one axis if
the new dimensions have a different ratio than the source. The cropping will occur equally
on the edges, e.g. if the source image is too tall for the new ratio, then the destination will
have rows of pixels from the top and bottom removed. Returns error if the destination is
not large enough to contain the resized image.

```go
func (f *lilliput.Framebuffer) ResizeToWithInterpolation(width, height int, dst *lilliput.Framebuffer, interp lilliput.Interpolation) error
func (f *lilliput.Framebuffer) FitWithInterpolation(width, height int, dst *lilliput.Framebuffer, interp lilliput.Interpolation) error
```

Like `ResizeTo` and `Fit`, which use `InterpolationArea`, but with the given resampling filter.

```go
func (f *lilliput.Framebuffer) Crop(rect image.Rectangle, dst *lilliput.Framebuffer) error
```

Copy the region of `f` described by `rect` into `dst` without resampling. `rect` is clamped to the
bounds of `f`; `ErrInvalidCropRect` is returned if nothing remains. `dst` must be a different
Framebuffer that is large enough to hold the cropped region.

```go
func (f *lilliput.Framebuffer) ToImage() (image.Image, error)
```

Return a copy of the pixels as a standard library image (`*image.Gray`, `*image.RGBA` or
`*image.NRGBA` for 1, 3 or 4 channel framebuffers), for use with the rest of the Go image ecosystem.

```go
func lilliput.NewFramebufferFromImage(img image.Image) (*lilliput.Framebuffer, error)
func (f *lilliput.Framebuffer) LoadImage(img image.Image) error
```

Copy any `image.Image` into a Framebuffer, ready to be resized or passed to an `Encoder` (with a `nil`
`decodedBy`). Grayscale images are stored with 1 channel, opaque images with 3 and everything else with 4.
`LoadImage` reuses an existing Framebuffer and returns `ErrBufTooSmall` if it is too small.

```go
func (f *lilliput.Framebuffer) Close()
```

Closes the framebuffer and releases resources. The `Framebuffer` object must have `.Close()` called when it is no longer in use.

### Encoder

The Encoder takes a Framebuffer and writes the pixels into a compressed format.

```go
func lilliput.NewEncoder(extension string, decodedBy lilliput.Decoder, dst []byte, config *lilliput.EncodeConfig) (lilliput.Encoder, error)
```

Create a new Encoder object that writes to `dst`. `extension` should be a file extension-like string,
e.g. `".jpeg"` or `".png"`. `decodedBy` should be the `Decoder` used to decompress the image, if any.
`decodedBy` may be left as `nil` in most cases but is required when creating a `.gif` encoder. That is,
`.gif` outputs can only be created from source GIFs.

The source image's ICC colour profile, if any, is carried into JPEG, PNG, WebP and AVIF output.
`config` may be `nil`. Its fields are:

* `ICCOverride`: embed this profile instead of the source's.
* `StripICC`: embed no profile at all.
* `EXIF`: write this EXIF payload (JPEG, PNG, WebP and AVIF output), e.g. one returned by
`ExtractEXIF`. No EXIF is written by default.

```go
func lilliput.ExtractEXIF(d lilliput.Decoder) []byte
```

Return the EXIF payload (starting with the TIFF header) of a JPEG, PNG, WebP or AVIF source, or `nil`.

```go
func (e lilliput.Encoder) Encode(buffer lilliput.Framebuffer, opts map[int]int) ([]byte, error)
```

Encodes the Framebuffer supplied into the output `dst` given when the `Encoder` was created. The
returned []byte will point to the same buffer as `dst` but can be a shorter slice, so that if `dst`
has 50MB of capacity but the image only occupies 30KB, you can tell where the image data ends. This
function returns an error if the encoding process fails.

`opts` is optional and may be left `nil`. It is used to control encoder behavior
e.g. `map[int]int{lilliput.JpegQuality: 80}` to set JPEG outputquality to `80`.

Valid keys/values for `opts` are

* `JpegQuality` (1 - 100), `JpegProgressive` (0 or 1)
* `PngCompression` (0 - 9)
* `WebpQuality` (0 - 100), `WebpLossless` (0 or 1), `WebpMethod` (0 - 6), and the other `Webp*`
tuning keys
* `AvifQuality` (0 - 100), `AvifSpeed` (0 - 10), `AvifLossless` (0 or 1)
* `AvifChromaSubsampling`: `AvifChroma444` (default), `AvifChroma422` or `AvifChroma420`. Ignored
for lossless output.

```go
func (e lilliput.Encoder) Close()
```

Close the Encoder and release resources. The `Encoder` object must have `.Close()` called when it is no longer in use.

## Building Dependencies

Go does not provide any mechanism for arbitrary building of dependencies, e.g. invoking
`make` or `cmake`. In order to make lilliput usable as a standard Go package, prebuilt
static libraries have been provided for all of lilliput's dependencies on Linux and
OSX. In order to automate this process, lilliput ships with build scripts alongside
compressed archives of the sources of its dependencies. These build scripts are provided
for [OSX](deps/build-deps-osx.sh) and [Linux](deps/build-deps-linux.sh).

## Fork of discord/lilliput

This repository is a fork of [discord/lilliput](https://github.com/discord/lilliput),
maintained by FracturaApp since Discord stopped maintaining the original in
October 2026 (see [discord/lilliput#303](https://github.com/discord/lilliput/issues/303)).
Many thanks to Discord and all the original contributors for building and
open-sourcing it. The original copyright notice is retained in [LICENSE](LICENSE).

If you are migrating from the original package, replace the import path
`github.com/discord/lilliput` with `github.com/FracturaApp/lilliput`.
