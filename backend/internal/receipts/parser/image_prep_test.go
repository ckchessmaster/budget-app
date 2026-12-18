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
