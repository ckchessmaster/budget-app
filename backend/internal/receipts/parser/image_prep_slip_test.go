package parser

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"testing"
)

// makeSlipPhoto renders a bright vertical receipt slip on a dark wood-like
// background, with dark text rows on the slip, mimicking the phone photo that
// defeated the old global-contrast pipeline.
func makeSlipPhoto(w, h int) *image.Gray {
	g := image.NewGray(image.Rect(0, 0, w, h))
	slipX0, slipX1 := w/4, w*3/4
	slipY0, slipY1 := h/12, h*11/12
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(35) // dark background
			if x >= slipX0 && x < slipX1 && y >= slipY0 && y < slipY1 {
				v = 225 // bright paper
			}
			g.SetGray(x, y, color.Gray{Y: v})
		}
	}
	// A few dark "text" rows on the slip so column means inside the slip stay
	// high but not uniform.
	for row := 0; row < 6; row++ {
		y := slipY0 + 20 + row*(slipY1-slipY0-40)/6
		for x := slipX0 + 10; x < slipX1-10; x += 3 {
			g.SetGray(x, y, color.Gray{Y: 40})
			g.SetGray(x+1, y, color.Gray{Y: 40})
		}
	}
	return g
}

func TestCropReceiptSlip_DetectsBrightSlipOnDarkBackground(t *testing.T) {
	g := makeSlipPhoto(400, 600)
	cropped := cropReceiptSlip(g)
	b := cropped.Bounds()
	dw, dh := b.Dx(), b.Dy()

	// The slip is 200px wide (50%) and ~83% tall; after 2% padding the crop
	// should stay close to the slip and clearly shrink the frame.
	if dw >= 400 || dh >= 600 {
		t.Fatalf("expected a crop smaller than the source, got %dx%d", dw, dh)
	}
	if dw < 190 || dw > 240 {
		t.Fatalf("cropped width = %d, expected ~200-210 (slip 200 + padding)", dw)
	}
	if dh < 460 || dh > 540 {
		t.Fatalf("cropped height = %d, expected ~500 (slip 500 + padding)", dh)
	}
}

func TestCropReceiptSlip_LeavesUniformImageUntouched(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 300, 400))
	for y := 0; y < 400; y++ {
		for x := 0; x < 300; x++ {
			g.SetGray(x, y, color.Gray{Y: 180})
		}
	}
	cropped := cropReceiptSlip(g)
	if cropped.Bounds() != g.Bounds() {
		t.Fatalf("uniform image should not be cropped: %v", cropped.Bounds())
	}
}

func TestNormalizeIllumination_FlattensShadowGradient(t *testing.T) {
	const w, h = 480, 640
	g := image.NewGray(image.Rect(0, 0, w, h))
	// Left edge sits in shadow (60), right edge is bright (220), linear ramp.
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := 60 + (220-60)*x/(w-1)
			g.SetGray(x, y, color.Gray{Y: uint8(v)})
		}
	}

	regionMean := func(img *image.Gray, x0, x1 int) float64 {
		var sum uint64
		var n uint64
		for y := 0; y < img.Bounds().Dy(); y++ {
			for x := x0; x < x1; x++ {
				sum += uint64(img.GrayAt(x, y).Y)
				n++
			}
		}
		return float64(sum) / float64(n)
	}

	flat := normalizeIllumination(g)
	before := regionMean(g, 0, w/8) - regionMean(g, w*7/8, w)
	after := regionMean(flat, 0, w/8) - regionMean(flat, w*7/8, w)
	// The edge-mean difference must shrink dramatically in magnitude.
	if math.Abs(after) >= math.Abs(before)/2 {
		t.Fatalf("illumination normalization did not flatten the gradient: before=%f after=%f", before, after)
	}
}

func TestNormalizeIllumination_SkipsFlatImage(t *testing.T) {
	g := image.NewGray(image.Rect(0, 0, 200, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 200; x++ {
			g.SetGray(x, y, color.Gray{Y: 150})
		}
	}
	out := normalizeIllumination(g)
	if out != g {
		t.Fatalf("flat image should be returned untouched")
	}
}

// TestPrepareImageForOCR_UniformCroppedSlipDoesNotPanic is the regression test
// for the slice-bounds panic: a uniformly lit cropped slip makes
// normalizeIllumination return early, handing stretchContrast an image whose
// Pix slice runs past its bounds — the flat Pix iteration then wrote past the
// tightly packed output.
func TestPrepareImageForOCR_UniformCroppedSlipDoesNotPanic(t *testing.T) {
	const w, h = 400, 600
	g := image.NewGray(image.Rect(0, 0, w, h))
	slipX0, slipX1, slipY0, slipY1 := w/4, w*3/4, h/12, h*11/12
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8(35)
			if x >= slipX0 && x < slipX1 && y >= slipY0 && y < slipY1 {
				v = 225 // uniform bright paper, no text rows
			}
			g.SetGray(x, y, color.Gray{Y: v})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, g); err != nil {
		t.Fatalf("png encode: %v", err)
	}

	out, ext := prepareImageForOCR("image/png", buf.Bytes(), 2400)
	if ext != ".png" {
		t.Fatalf("ext = %q", ext)
	}
	decoded, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("output is not a decodable PNG: %v", err)
	}
	// The uniform slip should have been cropped to roughly the slip region.
	if decoded.Width < 190 || decoded.Width > 240 {
		t.Fatalf("output width = %d, expected ~208 (slip + padding)", decoded.Width)
	}
}

// TestStretchContrast_IgnoresBytesOutsideBounds feeds stretchContrast a Gray
// whose Pix slice is wider than its bounds (stride padding plus trailing
// garbage, as a sub-image would have) and asserts the out-of-bounds bytes are
// excluded from the percentile histogram instead of skewing it or panicking.
func TestStretchContrast_IgnoresBytesOutsideBounds(t *testing.T) {
	const gw, gh, stride = 8, 6, 12
	pix := make([]uint8, (gh+2)*stride+7)
	for i := range pix {
		pix[i] = 250 // bright garbage everywhere outside the bounds
	}
	// In-bounds pixels: half at 120, half at 200 (range 80 > minUsefulRange).
	for y := 0; y < gh; y++ {
		for x := 0; x < gw; x++ {
			v := uint8(120)
			if y*gw+x >= gw*gh/2 {
				v = 200
			}
			pix[y*stride+x] = v
		}
	}
	in := &image.Gray{
		Pix:    pix,
		Stride: stride,
		Rect:   image.Rect(0, 0, gw, gh),
	}

	out := stretchContrast(in)

	if out.Bounds() != image.Rect(0, 0, gw, gh) {
		t.Fatalf("output bounds = %v", out.Bounds())
	}
	if len(out.Pix) != gh*out.Stride {
		t.Fatalf("output Pix length = %d, want %d (tightly packed)", len(out.Pix), gh*out.Stride)
	}
	// With the garbage excluded, the stretch maps 120→0 and 200→255 exactly.
	// If the 250 garbage were counted, highCut would be 250 and the 200 pixel
	// would map to ~157 instead.
	if out.Pix[0] != 0 {
		t.Fatalf("dark pixel mapped to %d, want 0", out.Pix[0])
	}
	if out.Pix[3*out.Stride+0] != 255 {
		t.Fatalf("bright pixel mapped to %d, want 255 (histogram polluted?)", out.Pix[3*out.Stride+0])
	}
}
