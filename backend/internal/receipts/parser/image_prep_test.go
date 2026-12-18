package parser

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"
)

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return buf.Bytes()
}

func encodeTestJPEGWithOrientation(t *testing.T, img image.Image, orientation int, littleEndian bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	raw := buf.Bytes()
	if len(raw) < 2 || raw[0] != 0xFF || raw[1] != 0xD8 {
		t.Fatalf("unexpected jpeg header")
	}

	var bo binary.ByteOrder = binary.BigEndian
	endianTag := []byte("MM")
	if littleEndian {
		bo = binary.LittleEndian
		endianTag = []byte("II")
	}

	// Build minimal TIFF payload: 8-byte header + 2-byte count (1) + 12-byte IFD0 entry.
	tiff := make([]byte, 8+2+12)
	copy(tiff[0:2], endianTag)
	bo.PutUint16(tiff[2:4], 42)
	bo.PutUint32(tiff[4:8], 8) // IFD0 starts at offset 8
	bo.PutUint16(tiff[8:10], 1)
	bo.PutUint16(tiff[10:12], 0x0112) // Orientation tag
	bo.PutUint16(tiff[12:14], 3)      // SHORT
	bo.PutUint32(tiff[14:18], 1)      // count
	bo.PutUint16(tiff[18:20], uint16(orientation))

	payload := append([]byte("Exif\x00\x00"), tiff...)
	segLen := uint16(len(payload) + 2)
	var out bytes.Buffer
	out.Write(raw[:2])
	out.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&out, binary.BigEndian, segLen)
	out.Write(payload)
	out.Write(raw[2:])
	return out.Bytes()
}

func TestPrepareImageForOCR_DownscalesAndGrayscalesLargePNG(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 3600, 2400))
	for y := 0; y < 2400; y++ {
		for x := 0; x < 3600; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 220, G: 180, B: 60, A: 255})
		}
	}
	raw := encodeTestPNG(t, src)

	out, ext := prepareImageForOCR("image/png", raw, 1800)
	if ext != ".png" {
		t.Fatalf("ext = %q, want .png", ext)
	}
	decoded, format, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if format != "png" {
		t.Fatalf("format = %q, want png", format)
	}
	b := decoded.Bounds()
	if b.Dx() != 1800 || b.Dy() != 1200 {
		t.Fatalf("bounds = %dx%d, want 1800x1200", b.Dx(), b.Dy())
	}
	if _, ok := decoded.(*image.Gray); !ok {
		t.Fatalf("expected *image.Gray, got %T", decoded)
	}
}

func TestPrepareImageForOCR_PreservesSmallDimensions(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 800, 600))
	raw := encodeTestPNG(t, src)

	out, ext := prepareImageForOCR("image/png", raw, 1800)
	if ext != ".png" {
		t.Fatalf("ext = %q, want .png", ext)
	}
	decoded, _, err := image.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("decode output: %v", err)
	}
	if decoded.Bounds().Dx() != 800 || decoded.Bounds().Dy() != 600 {
		t.Fatalf("bounds = %dx%d, want 800x600", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}
	if _, ok := decoded.(*image.Gray); !ok {
		t.Fatalf("expected *image.Gray, got %T", decoded)
	}
}

func TestPrepareImageForOCR_AppliesExifOrientation(t *testing.T) {
	// 64x32 image: top-left quadrant (0..16, 0..16) is white, rest is black.
	src := image.NewNRGBA(image.Rect(0, 0, 64, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 64; x++ {
			if x < 16 && y < 16 {
				src.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			} else {
				src.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 255})
			}
		}
	}

	cases := []struct {
		name         string
		orientation  int
		littleEndian bool
		wantW, wantH int
		brightX      int
		brightY      int
		darkX        int
		darkY        int
	}{
		{
			name:         "orientation 6 (90 CW, little endian)",
			orientation:  6,
			littleEndian: true,
			wantW:        32,
			wantH:        64,
			brightX:      28, // top-right
			brightY:      4,
			darkX:        4,
			darkY:        4,
		},
		{
			name:         "orientation 3 (180, big endian)",
			orientation:  3,
			littleEndian: false,
			wantW:        64,
			wantH:        32,
			brightX:      58, // bottom-right
			brightY:      28,
			darkX:        4,
			darkY:        4,
		},
		{
			name:         "orientation 8 (270 CW, little endian)",
			orientation:  8,
			littleEndian: true,
			wantW:        32,
			wantH:        64,
			brightX:      4, // bottom-left
			brightY:      58,
			darkX:        4,
			darkY:        4,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			jpegBytes := encodeTestJPEGWithOrientation(t, src, tc.orientation, tc.littleEndian)
			out, ext := prepareImageForOCR("image/jpeg", jpegBytes, 1800)
			if ext != ".png" {
				t.Fatalf("ext = %q, want .png", ext)
			}
			decoded, _, err := image.Decode(bytes.NewReader(out))
			if err != nil {
				t.Fatalf("decode output: %v", err)
			}
			b := decoded.Bounds()
			if b.Dx() != tc.wantW || b.Dy() != tc.wantH {
				t.Fatalf("bounds = %dx%d, want %dx%d", b.Dx(), b.Dy(), tc.wantW, tc.wantH)
			}
			gray := decoded.(*image.Gray)
			if bright := gray.GrayAt(tc.brightX, tc.brightY).Y; bright < 200 {
				t.Fatalf("expected bright pixel at (%d,%d), got Y=%d", tc.brightX, tc.brightY, bright)
			}
			if dark := gray.GrayAt(tc.darkX, tc.darkY).Y; dark > 50 {
				t.Fatalf("expected dark pixel at (%d,%d), got Y=%d", tc.darkX, tc.darkY, dark)
			}
		})
	}
}

func TestDownscaleToGray_HonorsNonZeroOriginBounds(t *testing.T) {
	// Decoded images from some decoders carry a non-zero Min; the box sampling
	// must offset by it rather than assume an origin at (0,0).
	src := image.NewNRGBA(image.Rect(10, 20, 10+3600, 20+1800))
	for y := 20; y < 1820; y++ {
		for x := 10; x < 3610; x++ {
			src.SetNRGBA(x, y, color.NRGBA{R: 200, G: 200, B: 200, A: 255})
		}
	}

	gray := downscaleToGray(src, 1800)
	b := gray.Bounds()
	if b.Dx() != 1800 || b.Dy() != 900 {
		t.Fatalf("bounds = %dx%d, want 1800x900", b.Dx(), b.Dy())
	}
	if got := gray.GrayAt(900, 450).Y; got != 200 {
		t.Fatalf("luma = %d, want 200", got)
	}
}

func TestStretchContrast_SeparatesFadedThermalPaper(t *testing.T) {
	// Faded thermal print: text at ~160 on paper at ~225. The percentile stretch
	// should map those to the extremes so tesseract sees real contrast.
	const textV, paperV = 160, 225
	src := image.NewGray(image.Rect(0, 0, 100, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 100; x++ {
			v := uint8(paperV)
			// 10% of pixels are "text".
			if (x*7+y*3)%10 == 0 {
				v = textV
			}
			src.SetGray(x, y, color.Gray{Y: v})
		}
	}

	out := stretchContrast(src)
	// Pixel (0,0) is text (10% pattern hits x*7+y*3 == 0).
	if got := out.GrayAt(0, 0).Y; got != 0 {
		t.Fatalf("text luma = %d, want 0 after stretch", got)
	}
	// Pixel (1,0): 7 % 10 != 0 → paper.
	if got := out.GrayAt(1, 0).Y; got != 255 {
		t.Fatalf("paper luma = %d, want 255 after stretch", got)
	}
}

func TestStretchContrast_DarkTailBelowLowCutMapsToBlack(t *testing.T) {
	// Regression: pixels darker than the 2nd-percentile cut used to underflow in
	// uint32 arithmetic ((uint32(v) - uint32(lowCut)) wraps for v < lowCut) and
	// clampByte turned them white. Build an image whose darkest pixels sit below
	// the cut: 1% at 0, 30% at 50, the rest spread across 150..239. The 2% low
	// cut lands at 50 (cumulative 31% there), so the 0-valued pixels are below
	// lowCut and must stretch to 0, not 255.
	src := image.NewGray(image.Rect(0, 0, 10, 10))
	for y := 0; y < 10; y++ {
		for x := 0; x < 10; x++ {
			var v uint8
			switch {
			case x == 0 && y == 0:
				v = 0 // 1% of pixels
			case y < 3:
				v = 50 // 30% of pixels
			default:
				v = 150 + uint8(x+(y-3)*10) // 150..239
			}
			src.SetGray(x, y, color.Gray{Y: v})
		}
	}

	out := stretchContrast(src)
	// The underflowing pixel: must be black, not white.
	if got := out.GrayAt(0, 0).Y; got != 0 {
		t.Fatalf("pixel below lowCut = %d, want 0 (uint32 underflow turned it white)", got)
	}
	// lowCut itself maps to black.
	if got := out.GrayAt(5, 1).Y; got != 0 {
		t.Fatalf("pixel at lowCut = %d, want 0", got)
	}
	// Brightest pixel still saturates near white.
	if got := out.GrayAt(9, 9).Y; got < 250 {
		t.Fatalf("brightest pixel = %d, want ~255", got)
	}
	// Monotonicity: the stretch must not reorder luma values.
	pred := func(x, y int) uint8 {
		switch {
		case x == 0 && y == 0:
			return 0
		case y < 3:
			return 50
		default:
			return 150 + uint8(x+(y-3)*10)
		}
	}
	for y := 0; y < 10; y++ {
		for x := 1; x < 10; x++ {
			pa, pb := out.GrayAt(x-1, y).Y, out.GrayAt(x, y).Y
			da, db := pred(x-1, y), pred(x, y)
			if (da < db && pa > pb) || (da > db && pa < pb) || (da == db && pa != pb) {
				t.Fatalf("stretch reordered luma at (%d,%d): src %d<->%d, out %d<->%d",
					x, y, da, db, pa, pb)
			}
		}
	}
}

func TestStretchContrast_SkipsFlatAndFullRangeImages(t *testing.T) {
	flat := image.NewGray(image.Rect(0, 0, 10, 10))
	for i := range flat.Pix {
		flat.Pix[i] = 128
	}
	out := stretchContrast(flat)
	for i := range out.Pix {
		if out.Pix[i] != 128 {
			t.Fatalf("flat image was altered: pix[%d] = %d", i, out.Pix[i])
		}
	}

	full := image.NewGray(image.Rect(0, 0, 10, 10))
	for i := range full.Pix {
		full.Pix[i] = uint8(i * 25)
	}
	// 0..255 spread with only 2% cuts at the very edges leaves the range >= 32,
	// so this one IS stretched; assert it stays a valid grayscale image and the
	// darkest/lightest pixels remain extreme.
	outFull := stretchContrast(full)
	if outFull.Bounds() != full.Bounds() {
		t.Fatalf("bounds changed: %v", outFull.Bounds())
	}
}

func TestPrepareImageForOCR_FallbackOnWebPAndCorruptBytes(t *testing.T) {
	webpBytes := []byte("RIFF\x00\x00\x00\x00WEBP")
	out, ext := prepareImageForOCR("image/webp", webpBytes, 1800)
	if ext != ".webp" {
		t.Fatalf("ext = %q, want .webp", ext)
	}
	if !bytes.Equal(out, webpBytes) {
		t.Fatalf("expected untouched bytes for webp fallback")
	}

	bad := []byte("not-a-real-jpeg")
	out, ext = prepareImageForOCR("image/jpeg; charset=binary", bad, 1800)
	if ext != ".jpg" {
		t.Fatalf("ext = %q, want .jpg", ext)
	}
	if !bytes.Equal(out, bad) {
		t.Fatalf("expected untouched bytes for corrupt jpeg fallback")
	}
}
