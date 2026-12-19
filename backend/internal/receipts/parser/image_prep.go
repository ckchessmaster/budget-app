package parser

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	"image/png"
	"strings"
)

// defaultMaxOCREdge is the longest edge phone camera photos are downscaled to
// before tesseract sees them. Narrow thermal-slip characters and decimal points
// need the resolution: 2400px after slip cropping stays legible while keeping
// the grayscale buffer small (a cropped slip is far fewer pixels than the
// original full-frame photo).
const defaultMaxOCREdge = 2400

// defaultVisionMaxEdge is the longest edge images sent to a vision LLM are
// downscaled to. 1600px keeps tall thermal slips readable to the model without
// blowing up VRAM or the request body.
const defaultVisionMaxEdge = 1600

// prepareImageForOCR normalizes a receipt photo for OCR: it applies the EXIF
// orientation (decoding a phone JPEG and re-encoding it strips the tag, so the
// pixels must be rotated up front), downscales proportionally when the longest
// edge exceeds maxEdge, auto-crops the paper slip out of the background,
// flattens wrinkles and shadows with local illumination normalization, and
// re-encodes as a fast lossless PNG. Content types it cannot decode (image/webp,
// corrupt or synthetic bytes) fall back to the original data and extension
// untouched so tesseract still gets its chance.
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
	gray = cropReceiptSlip(gray)
	gray = normalizeIllumination(gray)
	gray = stretchContrast(gray)

	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, gray); err != nil {
		return data, fallbackExt
	}
	return out.Bytes(), ".png"
}

// prepareImageForVision EXIF-rotates, proportionally downscales (longest edge
// 1600px), and JPEG-encodes an image for a vision model at quality 85. Unlike
// the OCR path it keeps color — logos and thermal-print density help the model —
// and it does NOT crop or flatten illumination: vision models tolerate uneven
// lighting and a wrong crop would cost them context. Images that cannot be
// decoded are passed through with their original MIME type so the endpoint still
// gets a chance (OpenAI-compatible servers accept png/jpeg/webp/gif data URIs).
func prepareImageForVision(contentType string, data []byte) ([]byte, string, error) {
	ct := normalizeImageContentType(contentType)
	if len(data) == 0 {
		return data, ct, nil
	}
	orientation := 1
	if ct == "image/jpeg" {
		orientation = readJPEGExifOrientation(data)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, ct, nil
	}
	img := applyExifOrientation(src, orientation)
	scaled := downscaleColor(img, defaultVisionMaxEdge)

	var out bytes.Buffer
	if encErr := jpeg.Encode(&out, scaled, &jpeg.Options{Quality: 85}); encErr != nil {
		return data, ct, nil
	}
	return out.Bytes(), "image/jpeg", nil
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

// downscaleColor is downscaleToGray's color-preserving twin for the vision path:
// box-average sampling into an *image.RGBA capped at maxEdge on the longest
// edge, so peak allocation stays at the small output rather than a full-size
// 4-byte-per-pixel copy.
func downscaleColor(src image.Image, maxEdge int) *image.RGBA {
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

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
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
			var sumR, sumG, sumB, count uint64
			for sy := y0; sy < y1 && sy < b.Max.Y; sy++ {
				for sx := x0; sx < x1 && sx < b.Max.X; sx++ {
					r, g, bl, _ := src.At(sx, sy).RGBA()
					sumR += uint64(r >> 8)
					sumG += uint64(g >> 8)
					sumB += uint64(bl >> 8)
					count++
				}
			}
			if count == 0 {
				count = 1
			}
			o := dy*dst.Stride + dx*4
			dst.Pix[o+0] = byte(sumR / count)
			dst.Pix[o+1] = byte(sumG / count)
			dst.Pix[o+2] = byte(sumB / count)
			dst.Pix[o+3] = 255
		}
	}
	return dst
}

// cropReceiptSlip detects a bright paper slip against a darker background (a
// wood table, a dark countertop) and crops the background away, because Tesseract
// reads a clean cropped slip dramatically better than a full-frame photo. It is
// deliberately conservative: cropping only happens when the luminance profile is
// clearly bimodal (Otsu threshold in a usable band) and the detected bright
// region covers most but not all of the frame, so a photo that is already a
// close-up of the receipt is returned untouched rather than risk cutting printed
// content. Padding around the detected region absorbs the detection error.
func cropReceiptSlip(gray *image.Gray) *image.Gray {
	b := gray.Rect
	w, h := b.Dx(), b.Dy()
	if w < 120 || h < 120 {
		return gray
	}

	colMean := make([]uint32, w)
	for x := 0; x < w; x++ {
		var sum uint64
		for y := 0; y < h; y++ {
			sum += uint64(gray.Pix[y*gray.Stride+x])
		}
		colMean[x] = uint32(sum / uint64(h))
	}
	if profileSpread(colMean) < 50 {
		return gray
	}
	thrX := otsuThreshold1D(colMean)
	if thrX < 0 {
		return gray
	}
	x0, x1 := widestRunAbove(colMean, thrX)
	runW := x1 - x0
	if runW < w*3/10 || runW > w*97/100 {
		return gray
	}
	// The bright class as a whole must cover most but not all of the frame,
	// and the widest run must be its dominant contiguous piece. Together these
	// reject a dark slip on a bright background (whose bright margins are
	// fragmented into two runs) without ever cropping real receipt content.
	totalBright := 0
	for _, v := range colMean {
		if int(v) > thrX {
			totalBright++
		}
	}
	if totalBright < w*3/10 || totalBright > w*97/100 || runW*5 < totalBright*3 {
		return gray
	}
	// The detected run must be genuinely brighter than everything outside it.
	if !runIsBrighterOutside(colMean, x0, x1, 40) {
		return gray
	}

	rowMean := make([]uint32, h)
	for y := 0; y < h; y++ {
		var sum uint64
		for x := x0; x < x1; x++ {
			sum += uint64(gray.Pix[y*gray.Stride+x])
		}
		rowMean[y] = uint32(sum / uint64(x1-x0))
	}
	// Vertical pass: reuse the column threshold (which separates background
	// level from paper level) instead of re-running Otsu on the row profile —
	// dense text rows sit between the two clusters and would otherwise pull the
	// row threshold down into the paper itself.
	y0, y1 := b.Min.Y, b.Max.Y
	if profileSpread(rowMean) >= 50 {
		ry0, ry1 := widestRunAbove(rowMean, thrX)
		runH := ry1 - ry0
		totalBrightY := 0
		for _, v := range rowMean {
			if int(v) > thrX {
				totalBrightY++
			}
		}
		if runH >= h*3/10 && runH <= h*97/100 &&
			totalBrightY >= h*3/10 && totalBrightY <= h*97/100 &&
			runH*5 >= totalBrightY*3 &&
			runIsBrighterOutside(rowMean, ry0, ry1, 40) {
			y0, y1 = b.Min.Y+ry0, b.Min.Y+ry1
		}
	}

	// Safe padding: 2% per side so a slightly-off detection edge never clips
	// printed characters at the slip boundary.
	padX := maxInt(1, runW*2/100)
	padY := maxInt(1, (y1-y0)*2/100)
	x0 -= padX
	x1 += padX
	y0 -= padY
	y1 += padY
	if x0 < b.Min.X {
		x0 = b.Min.X
	}
	if y0 < b.Min.Y {
		y0 = b.Min.Y
	}
	if x1 > b.Max.X {
		x1 = b.Max.X
	}
	if y1 > b.Max.Y {
		y1 = b.Max.Y
	}
	if x1-x0 >= w*95/100 && y1-y0 >= h*95/100 {
		// The detected region was nearly the whole frame: cropping would buy
		// nothing, so skip it.
		return gray
	}

	// Deep-copy the crop instead of returning gray.SubImage: a sub-image shares
	// the parent's stride and its Pix slice runs to the end of the parent
	// buffer, so any downstream pass that iterates Pix flat (histograms,
	// percentile stretches) would read stride-gap and cropped-out background
	// bytes — and can panic writing into a tightly packed output. The cropped
	// slip is small, so the copy is cheap, and origin (0,0) keeps every
	// downstream y*Stride+x indexing correct.
	cw, ch := x1-x0, y1-y0
	cropped := image.NewGray(image.Rect(0, 0, cw, ch))
	for y := 0; y < ch; y++ {
		copy(
			cropped.Pix[y*cropped.Stride:(y+1)*cw],
			gray.Pix[(y0+y)*gray.Stride+x0:(y0+y)*gray.Stride+x0+cw],
		)
	}
	return cropped
}

// runIsBrighterOutside reports whether the mean of profile[start:end) exceeds
// the mean of everything outside it by at least margin — the sanity check that
// the widest bright run really is the paper slip and not a background margin
// around a darker subject.
func runIsBrighterOutside(profile []uint32, start, end int, margin int) bool {
	if start <= 0 || end <= start || end > len(profile) {
		return false
	}
	var runSum, outSum uint64
	var runN, outN uint64
	for i, v := range profile {
		if i >= start && i < end {
			runSum += uint64(v)
			runN++
			continue
		}
		outSum += uint64(v)
		outN++
	}
	if runN == 0 || outN == 0 {
		return false
	}
	return float64(runSum)/float64(runN) >= float64(outSum)/float64(outN)+float64(margin)
}

// profileSpread reports max-min of a 0..255 luminance profile, used to reject
// profiles that are too flat for a meaningful background/slip split.
func profileSpread(vals []uint32) int {
	if len(vals) == 0 {
		return 0
	}
	lo, hi := vals[0], vals[0]
	for _, v := range vals[1:] {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	return int(hi - lo)
}

// otsuThreshold1D returns the Otsu separation threshold for a 1-D profile of
// 0..255 values: the cut that maximizes between-class variance.
func otsuThreshold1D(vals []uint32) int {
	var hist [256]int
	total := len(vals)
	if total == 0 {
		return -1
	}
	var sum int
	for _, v := range vals {
		vi := int(v)
		if vi > 255 {
			vi = 255
		}
		hist[vi]++
		sum += vi
	}
	wide, sumB := 0, 0
	var bestVar float64 = -1
	thr := -1
	for t := 0; t < 256; t++ {
		wide += hist[t]
		if wide == 0 {
			continue
		}
		wNarrow := total - wide
		if wNarrow == 0 {
			break
		}
		sumB += t * hist[t]
		meanB := float64(sumB) / float64(wide)
		meanN := float64(sum-sumB) / float64(wNarrow)
		d := meanB - meanN
		between := float64(wide) * float64(wNarrow) * d * d
		if between > bestVar {
			bestVar = between
			thr = t
		}
	}
	return thr
}

// widestRunAbove returns [start,end) indices of the longest contiguous run of
// values strictly above the threshold. Otsu's threshold can land exactly on the
// background level (the histogram is flat between the two clusters), so the
// comparison must be strict or the background itself counts as "above".
func widestRunAbove(vals []uint32, threshold int) (int, int) {
	bestS, bestE := 0, 0
	curS := -1
	for i, v := range vals {
		if int(v) > threshold {
			if curS < 0 {
				curS = i
			}
			if i+1-curS > bestE-bestS {
				bestS, bestE = curS, i+1
			}
			continue
		}
		curS = -1
	}
	if bestE <= bestS {
		return 0, len(vals)
	}
	return bestS, bestE
}

// normalizeIllumination flattens uneven lighting — shadows across a crumpled
// slip, a phone-flash hotspot, one end of the photo darker than the other — by
// dividing every pixel by the local box mean of an integral image and rescaling
// to the global mean. Text (which is thin and dark relative to the box) survives;
// slow illumination gradients are removed, which is exactly the failure mode
// that made Tesseract read a wood-table photo as garbage. Images that are already
// uniformly lit are returned untouched so sensor noise is never amplified.
func normalizeIllumination(gray *image.Gray) *image.Gray {
	b := gray.Rect
	w, h := b.Dx(), b.Dy()
	if w < 64 || h < 64 {
		return gray
	}

	// Integral image of luminance (uint32 is ample: 255 * 2400 * 3200 < 2^32).
	iw := w + 1
	integral := make([]uint32, iw*(h+1))
	var total uint64
	for y := 0; y < h; y++ {
		rowOff, prevOff := (y+1)*iw, y*iw
		var rowSum uint64
		for x := 0; x < w; x++ {
			v := uint64(gray.Pix[y*gray.Stride+x])
			rowSum += v
			total += v
			integral[rowOff+x+1] = integral[prevOff+x+1] + uint32(rowSum)
		}
	}

	boxSum := func(x0, y0, x1, y1 int) uint64 {
		return uint64(integral[y1*iw+x1]) - uint64(integral[y0*iw+x1]) -
			uint64(integral[y1*iw+x0]) + uint64(integral[y0*iw+x0])
	}

	// Uniformity guard: sample box means on a coarse grid; if the local means do
	// not vary meaningfully the image is already flat and dividing would only
	// amplify noise.
	win := w / 8
	if h/8 < win {
		win = h / 8
	}
	win = maxInt(48, minInt(400, win))
	half := win / 2
	step := maxInt(1, minInt(w, h)/64)
	var gMin, gMax uint64
	first := true
	for gy := half; gy < h; gy += step {
		for gx := half; gx < w; gx += step {
			x0, x1 := maxInt(0, gx-half), minInt(w, gx+half)
			y0, y1 := maxInt(0, gy-half), minInt(h, gy+half)
			area := uint64((x1 - x0) * (y1 - y0))
			if area == 0 {
				continue
			}
			m := boxSum(x0, y0, x1, y1) / area
			if first {
				gMin, gMax, first = m, m, false
			} else {
				if m < gMin {
					gMin = m
				}
				if m > gMax {
					gMax = m
				}
			}
		}
	}
	if first || gMax-gMin < 12 {
		return gray
	}

	ref := float64(total) / float64(uint64(w)*uint64(h))
	out := image.NewGray(gray.Rect)
	for y := 0; y < h; y++ {
		y0 := maxInt(0, y-half)
		y1 := minInt(h, y+half)
		for x := 0; x < w; x++ {
			x0 := maxInt(0, x-half)
			x1 := minInt(w, x+half)
			area := uint64((x1 - x0) * (y1 - y0))
			mean := float64(boxSum(x0, y0, x1, y1)) / float64(area)
			if mean < 8 {
				mean = 8
			}
			v := float64(gray.Pix[y*gray.Stride+x]) * ref / mean
			out.Pix[y*out.Stride+x] = byte(clampByte(uint32(v + 0.5)))
		}
	}
	return out
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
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

	// Iterate rows through the stride rather than flat over Pix: a Gray whose
	// Pix slice runs past its bounds (any sub-image or padded buffer) would
	// otherwise pollute the percentile histogram with out-of-bounds bytes.
	// image.Gray indexes Pix as (y-Min.Y)*Stride+(x-Min.X), so relative
	// row/column offsets are always y*Stride+x regardless of the image origin.
	bounds := gray.Bounds()
	gw, gh := bounds.Dx(), bounds.Dy()
	var hist [256]uint64
	total := uint64(0)
	for y := 0; y < gh; y++ {
		rowStart := y * gray.Stride
		for _, v := range gray.Pix[rowStart : rowStart+gw] {
			hist[v]++
			total++
		}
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
	for y := 0; y < gh; y++ {
		srcStart := y * gray.Stride
		dstStart := y * stretched.Stride
		for x := 0; x < gw; x++ {
			v := gray.Pix[srcStart+x]
			// Pixels darker than the percentile cut clamp to black. Comparing before
			// subtracting matters: uint8(v) - uint8(lowCut) would underflow in
			// uint32 arithmetic and clampByte would turn those pixels white.
			if v <= lowCutByte {
				stretched.Pix[dstStart+x] = 0
				continue
			}
			stretched.Pix[dstStart+x] = byte(clampByte(uint32(v-lowCutByte) * 255 / span))
		}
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
