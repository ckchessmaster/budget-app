package parser

import (
	"image"
	"image/color"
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
