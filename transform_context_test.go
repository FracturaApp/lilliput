package lilliput

import (
	"context"
	"errors"
	"os"
	"testing"
)

func newAnimatedGIFDecoder(t *testing.T) Decoder {
	t.Helper()
	data, err := os.ReadFile("testdata/party-discord.gif")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	dec, err := NewDecoder(data)
	if err != nil {
		t.Fatalf("NewDecoder: %v", err)
	}
	return dec
}

// A zero EncodeTimeout used to time out after the first frame of every
// multi-frame encode; it now means "no timeout".
func TestTransformZeroEncodeTimeoutMeansUnlimited(t *testing.T) {
	dec := newAnimatedGIFDecoder(t)
	defer dec.Close()
	ops := NewImageOps(1024)
	defer ops.Close()

	out, err := ops.Transform(dec, &ImageOptions{
		FileType:     ".webp",
		Width:        64,
		Height:       64,
		ResizeMethod: ImageOpsFit,
	}, make([]byte, 8<<20))
	if err != nil {
		t.Fatalf("Transform: %v", err)
	}
	outDec, err := NewDecoder(out)
	if err != nil {
		t.Fatalf("decoding output: %v", err)
	}
	defer outDec.Close()
	hdr, err := outDec.Header()
	if err != nil {
		t.Fatalf("Header: %v", err)
	}
	if !hdr.IsAnimated() {
		t.Fatal("output is not animated")
	}
}

func TestTransformContextAlreadyCancelled(t *testing.T) {
	dec := newAnimatedGIFDecoder(t)
	defer dec.Close()
	ops := NewImageOps(1024)
	defer ops.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ops.TransformContext(ctx, dec, &ImageOptions{FileType: ".webp", Width: 64, Height: 64, ResizeMethod: ImageOpsFit}, make([]byte, 8<<20))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

// cancellingDecoder cancels its context once it has decoded a few frames.
type cancellingDecoder struct {
	Decoder
	cancel  context.CancelFunc
	after   int
	decoded int
}

func (d *cancellingDecoder) DecodeTo(f *Framebuffer) error {
	err := d.Decoder.DecodeTo(f)
	d.decoded++
	if d.decoded == d.after {
		d.cancel()
	}
	return err
}

func TestTransformContextCancelledMidAnimation(t *testing.T) {
	inner := newAnimatedGIFDecoder(t)
	defer inner.Close()
	ops := NewImageOps(1024)
	defer ops.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dec := &cancellingDecoder{Decoder: inner, cancel: cancel, after: 3}
	_, err := ops.TransformContext(ctx, dec, &ImageOptions{FileType: ".webp", Width: 64, Height: 64, ResizeMethod: ImageOpsFit}, make([]byte, 8<<20))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
	if dec.decoded != 3 {
		t.Fatalf("decoded %d frames after cancellation, want 3", dec.decoded)
	}
}
