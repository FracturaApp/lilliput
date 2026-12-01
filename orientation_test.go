package lilliput

import (
	"os"
	"testing"
	"time"
)

// Transform always rotates frames to undo their orientation (output never
// carries an orientation tag that a viewer could apply instead), so the
// canvas it composites onto must be sized for the rotated frames whatever
// NormalizeOrientation is set to.
func TestTransformOrientationIndependentOfFlag(t *testing.T) {
	cases := []struct {
		file string
		ext  string
		w, h int
	}{
		{"testdata/rotation-irot90.avif", ".png", 32, 64},
		{"testdata/rotation-animated-irot90.avif", ".webp", 32, 64},
	}
	for _, tc := range cases {
		for _, normalize := range []bool{true, false} {
			buf, err := os.ReadFile(tc.file)
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			dec, err := NewDecoder(buf)
			if err != nil {
				t.Fatalf("NewDecoder: %v", err)
			}
			ops := NewImageOps(1024)
			out, err := ops.Transform(dec, &ImageOptions{
				FileType:             tc.ext,
				NormalizeOrientation: normalize,
				ResizeMethod:         ImageOpsNoResize,
				EncodeTimeout:        time.Minute,
			}, make([]byte, 4<<20))
			ops.Close()
			dec.Close()
			if err != nil {
				t.Errorf("%s normalize=%v: Transform: %v", tc.file, normalize, err)
				continue
			}
			fb := decodeToFramebuffer(t, out)
			if fb.Width() != tc.w || fb.Height() != tc.h {
				t.Errorf("%s normalize=%v: output %dx%d, want %dx%d", tc.file, normalize, fb.Width(), fb.Height(), tc.w, tc.h)
			}
			fb.Close()
		}
	}
}
