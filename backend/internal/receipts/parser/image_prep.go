package parser

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	_ "image/png"
	"strings"
)

// defaultMaxOCREdge is the longest edge phone camera photos are downscaled to
// before tesseract sees them. Receipt text stays legible at 1800px while
// cutting OCR CPU and memory dramatically versus full-resolution color input.
const defaultMaxOCREdge = 1800

// prepareImageForOCR normalizes a receipt photo for OCR: it applies the EXIF
// orientation (decoding a phone JPEG and re-encoding it strips the tag, so the
// pixels must be rotated up front), downscales proportionally when the longest
// edge exceeds maxEdge, converts to 8-bit grayscale, and re-encodes as a fast
// lossless PNG. Content types it cannot decode (image/webp, corrupt or
// synthetic bytes) fall back to the original data and extension untouched so
// tesseract still gets its chance.
func prepareImageForOCR(contentType string, data []byte, maxEdge int) ([]byte, string) {
	ct := normalizeImageContentType(contentType)
	fallbackExt := extForImageMIME(ct)
	if maxEdge <= 0 {
		maxEdge = defaultMaxOCREdge
	}
	if len(data) == 0 {
		return data, fallbackExt
	}

	orientation := 1
	if ct == "image/jpeg" {
		orientation = readJPEGExifOrientation(data)
	}

	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, fallbackExt
	}

	img := applyExifOrientation(src, orientation)

	gray := downscaleToGray(img, maxEdge)
	gray = stretchContrast(gray)

	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, gray); err != nil {
		return data, fallbackExt
	}
	return out.Bytes(), ".png"
}

func normalizeImageContentType(contentType string) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}
	return ct
}

// downscaleToGray converts and (when needed) downsamples in a single pass, so the
// peak allocation is the small grayscale output rather than a full-resolution
// 4-byte-per-pixel color copy. A 12 MP phone photo used to cost ~48 MiB for the
// NRGBA buffer alone inside the 512 MiB worker pod, on top of whatever tesseract
// itself allocated; sampling straight from the decoded image removes that copy.
//
// Downsampling is box-average (area) sampling: averaging rather than
// point-sampling keeps receipt text sharp instead of aliasing it away, and the
// same averaging folds naturally into the grayscale luma weights.
func downscaleToGray(src image.Image, maxEdge int) *image.Gray {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	longest := w
	if h > longest {
		longest = h
	}

	dstW, dstH := w, h
	if longest > maxEdge && maxEdge > 0 {
		scale := float64(maxEdge) / float64(longest)
		dstW = maxInt(1, int(float64(w)*scale))
		dstH = maxInt(1, int(float64(h)*scale))
	}

	if dstW == w && dstH == h {
		if g, ok := src.(*image.Gray); ok {
			return g
		}
	}

	gray := image.NewGray(image.Rect(0, 0, dstW, dstH))
	for dy := 0; dy < dstH; dy++ {
		y0 := b.Min.Y + dy*h/dstH
		y1 := b.Min.Y + (dy+1)*h/dstH
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for dx := 0; dx < dstW; dx++ {
			x0 := b.Min.X + dx*w/dstW
			x1 := b.Min.X + (dx+1)*w/dstW
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var sumLuma, count uint64
			for sy := y0; sy < y1 && sy < b.Max.Y; sy++ {
				for sx := x0; sx < x1 && sx < b.Max.X; sx++ {
					sumLuma += uint64(lumaOf(src.At(sx, sy)))
					count++
				}
			}
			if count == 0 {
				count = 1
			}
			gray.Pix[dy*gray.Stride+dx] = byte(sumLuma / count)
		}
	}
	return gray
}

// lumaOf converts a color to 8-bit luminance using the ITU-R BT.601 weights,
// which is what tesseract's LSTM pipeline expects for best accuracy on photos.
// RGBA() returns plain values, so this allocates nothing per pixel.
func lumaOf(c color.Color) uint32 {
	r, g, b, _ := c.RGBA()
	r8, g8, b8 := r>>8, g>>8, b>>8
	return (299*r8 + 587*g8 + 114*b8) / 1000
}

// stretchContrast applies a gentle percentile contrast stretch: the 2nd and 98th
// percentile luminances are mapped to 0 and 255 and everything between is
// rescaled linearly. Faded thermal paper — where printed text sits within a few
// levels of the paper background — comes out dramatically more legible to
// tesseract. Images that are already full-range, near-monochrome, or so flat that
// stretching would only amplify sensor noise are returned untouched.
func stretchContrast(gray *image.Gray) *image.Gray {
	const (
		percentileCut  = 0.02
		minUsefulRange = 32
	)

	var hist [256]uint64
	total := uint64(0)
	for _, v := range gray.Pix {
		hist[v]++
		total++
	}
	if total == 0 {
		return gray
	}

	lowCut, highCut := -1, -1
	cumsum := uint64(0)
	for v := 0; v < 256; v++ {
		cumsum += hist[v]
		if lowCut < 0 && float64(cumsum) >= percentileCut*float64(total) {
			lowCut = v
		}
		if float64(cumsum) >= (1-percentileCut)*float64(total) {
			highCut = v
			break
		}
	}
	if lowCut < 0 || highCut <= lowCut || highCut-lowCut < minUsefulRange {
		return gray
	}

	span := uint32(highCut - lowCut)
	lowCutByte := uint8(lowCut)
	stretched := image.NewGray(gray.Rect)
	for i, v := range gray.Pix {
		// Pixels darker than the percentile cut clamp to black. Comparing before
		// subtracting matters: uint8(v) - uint8(lowCut) would underflow in
		// uint32 arithmetic and clampByte would turn those pixels white.
		if v <= lowCutByte {
			stretched.Pix[i] = 0
			continue
		}
		stretched.Pix[i] = byte(clampByte(uint32(v-lowCutByte) * 255 / span))
	}
	return stretched
}

func clampByte(v uint32) uint8 {
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// transformImg re-maps source coordinates through a pixel transformation so
// EXIF orientation can be applied without copying pixel data twice.
type transformImg struct {
	src    image.Image
	bounds image.Rectangle
	// back maps a coordinate in the transformed image back to the source.
	back func(x, y int) (int, int)
}

func (t transformImg) ColorModel() color.Model { return t.src.ColorModel() }
func (t transformImg) Bounds() image.Rectangle { return t.bounds }
func (t transformImg) At(x, y int) color.Color {
	ox, oy := t.back(x, y)
	return t.src.At(ox, oy)
}

// applyExifOrientation applies one of the eight EXIF orientation values
// (TIFF 6.0 / EXIF 2.32) so pixels are stored the way the photographer held
// the phone. Unknown or missing orientation is the identity transform.
func applyExifOrientation(src image.Image, orientation int) image.Image {
	b := src.Bounds()
	min, max := b.Min, b.Max
	w, h := b.Dx(), b.Dy()

	switch orientation {
	case 2: // flip horizontal
		return transformImg{src: src, bounds: b, back: func(x, y int) (int, int) {
			return max.X - 1 - x, y
		}}
	case 3: // rotate 180
		return transformImg{src: src, bounds: b, back: func(x, y int) (int, int) {
			return max.X - 1 - x, max.Y - 1 - y
		}}
	case 4: // flip vertical
		return transformImg{src: src, bounds: b, back: func(x, y int) (int, int) {
			return x, max.Y - 1 - y
		}}
	case 5: // transpose (flip across the top-left/bottom-right diagonal)
		swapped := image.Rect(0, 0, h, w)
		return transformImg{src: src, bounds: shifted(swapped, min), back: func(x, y int) (int, int) {
			return min.X + y, min.Y + x
		}}
	case 6: // rotate 90 CW
		swapped := image.Rect(0, 0, h, w)
		return transformImg{src: src, bounds: shifted(swapped, min), back: func(x, y int) (int, int) {
			return min.X + y, min.Y + max.Y - 1 - x
		}}
	case 7: // transverse (flip across the top-right/bottom-left diagonal)
		swapped := image.Rect(0, 0, h, w)
		return transformImg{src: src, bounds: shifted(swapped, min), back: func(x, y int) (int, int) {
			return min.X + max.X - 1 - y, min.Y + max.Y - 1 - x
		}}
	case 8: // rotate 270 CW
		swapped := image.Rect(0, 0, h, w)
		return transformImg{src: src, bounds: shifted(swapped, min), back: func(x, y int) (int, int) {
			return min.X + max.X - 1 - y, min.Y + x
		}}
	default:
		return src
	}
}

func shifted(r image.Rectangle, min image.Point) image.Rectangle {
	return image.Rect(min.X, min.Y, min.X+r.Dx(), min.Y+r.Dy())
}

// readJPEGExifOrientation walks the JPEG segments looking for the APP1 EXIF
// block and returns the IFD0 Orientation tag (0x0112), 1..8. Any malformed,
// missing, or out-of-range value yields 1 so a broken tag can never corrupt
// the pixels.
func readJPEGExifOrientation(data []byte) int {
	const (
		soIMarker = 0xD8
		app1      = 0xE1
	)
	if len(data) < 4 || data[0] != 0xFF || data[1] != soIMarker {
		return 1
	}

	i := 2
	for i+3 < len(data) {
		if data[i] != 0xFF {
			// Not a marker: scan forward to the next 0xFF byte.
			i++
			continue
		}
		marker := int(data[i+1])
		i += 2

		// Standalone markers without a length payload.
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0xFF {
			continue
		}
		if i+2 > len(data) {
			return 1
		}
		segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
		if segLen < 2 || i+segLen > len(data) {
			return 1
		}
		payload := data[i+2 : i+segLen]

		if marker == app1 && len(payload) >= 6 &&
			bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
			return exifOrientationFromTIFF(payload[6:])
		}
		i += segLen
	}
	return 1
}

// exifOrientationFromTIFF parses the TIFF header and IFD0 inside an APP1
// EXIF payload (everything after the "Exif\x00\x00" prefix).
func exifOrientationFromTIFF(tiff []byte) int {
	const (
		tagOrientation = 0x0112
		typeShort      = 3
	)
	if len(tiff) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch {
	case tiff[0] == 'I' && tiff[1] == 'I':
		bo = binary.LittleEndian
	case tiff[0] == 'M' && tiff[1] == 'M':
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(tiff[2:4]) != 42 {
		return 1
	}
	ifd0Offset := int(bo.Uint32(tiff[4:8]))
	if ifd0Offset < 0 || ifd0Offset+2 > len(tiff) {
		return 1
	}
	entryCount := int(bo.Uint16(tiff[ifd0Offset : ifd0Offset+2]))
	for e := 0; e < entryCount; e++ {
		entryStart := ifd0Offset + 2 + e*12
		if entryStart+12 > len(tiff) {
			return 1
		}
		tag := int(bo.Uint16(tiff[entryStart : entryStart+2]))
		typ := int(bo.Uint16(tiff[entryStart+2 : entryStart+4]))
		if tag == tagOrientation && typ == typeShort {
			value := int(bo.Uint16(tiff[entryStart+8 : entryStart+10]))
			if value >= 1 && value <= 8 {
				return value
			}
			return 1
		}
	}
	return 1
}
