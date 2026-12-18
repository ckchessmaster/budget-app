package parser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var (
	ErrOCRUnavailable         = errors.New("ocr or pdf extraction tools unavailable")
	ErrUnsupportedContentType = errors.New("unsupported receipt attachment content type")
	ErrEmptyExtraction        = errors.New("no text extracted from receipt attachment")
)

type DocumentExtractor interface {
	ExtractText(ctx context.Context, contentType string, data []byte) (text string, method string, err error)
}

type CLIExtractor struct {
	RunCmd func(ctx context.Context, name string, args ...string) ([]byte, error)
	// Timeout bounds a single OCR job. 60s stays well inside the
	// ParseReceiptActivity 2-minute StartToCloseTimeout while giving multi-page
	// scanned PDFs room to finish.
	Timeout time.Duration
	// MaxImageEdge is the longest pixel edge camera photos are downscaled to
	// before OCR; values <= 0 fall back to defaultMaxOCREdge.
	MaxImageEdge int
	// sem serializes OCR jobs within one worker process so a burst of uploads
	// cannot stack concurrent tesseract runs against the container memory limit.
	// A zero-value CLIExtractor (tests) has sem == nil and skips locking.
	sem chan struct{}
}

func NewCLIExtractor() *CLIExtractor {
	return &CLIExtractor{
		RunCmd: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, name, args...)
			// Tesseract/Leptonica default to one OpenMP thread per host core,
			// which inside a cgroup-limited pod means heavy CFS throttling.
			cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
			return cmd.Output()
		},
		Timeout:      60 * time.Second,
		MaxImageEdge: defaultMaxOCREdge,
		sem:          make(chan struct{}, 1),
	}
}

func (e *CLIExtractor) ExtractText(ctx context.Context, contentType string, data []byte) (string, string, error) {
	if len(data) == 0 {
		return "", "", ErrEmptyExtraction
	}
	maxEdge := e.MaxImageEdge
	if maxEdge <= 0 {
		maxEdge = defaultMaxOCREdge
	}

	// Acquire the concurrency slot BEFORE applying the per-job timeout so a
	// queued job does not burn its timeout budget waiting for the previous
	// OCR run to finish.
	if e.sem != nil {
		select {
		case e.sem <- struct{}{}:
			defer func() { <-e.sem }()
		case <-ctx.Done():
			return "", "", ctx.Err()
		}
	}

	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	run := e.RunCmd
	if run == nil {
		run = func(c context.Context, name string, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(c, name, args...)
			cmd.Env = append(os.Environ(), "OMP_THREAD_LIMIT=1")
			return cmd.Output()
		}
	}

	ct := strings.ToLower(strings.TrimSpace(contentType))
	if idx := strings.IndexByte(ct, ';'); idx >= 0 {
		ct = strings.TrimSpace(ct[:idx])
	}

	tmpDir, err := os.MkdirTemp("", "receipt-ocr-*")
	if err != nil {
		return "", "", err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	switch ct {
	case "application/pdf":
		pdfPath := filepath.Join(tmpDir, "receipt.pdf")
		if err := os.WriteFile(pdfPath, data, 0600); err != nil {
			return "", "", err
		}

		// 1. Try fast native PDF text extraction first.
		out, pdfErr := run(ctx, "pdftotext", "-layout", pdfPath, "-")
		if pdfErr != nil && isBinaryMissing(pdfErr) {
			return "", "", fmt.Errorf("%w: pdftotext", ErrOCRUnavailable)
		}
		if pdfErr == nil {
			trimmed := strings.TrimSpace(string(out))
			if countNonWhitespace(trimmed) >= 20 {
				return trimmed, "pdf_text", nil
			}
		}

		// 2. Scanned PDF fallback: render up to 3 pages via pdftoppm (grayscale,
		// 180dpi — enough for receipt text and much cheaper than color 200dpi)
		// and OCR each with tesseract.
		prefix := filepath.Join(tmpDir, "page")
		if _, ppmErr := run(ctx, "pdftoppm", "-png", "-gray", "-r", "180", "-f", "1", "-l", "3", pdfPath, prefix); ppmErr != nil {
			if isBinaryMissing(ppmErr) {
				return "", "", fmt.Errorf("%w: pdftoppm", ErrOCRUnavailable)
			}
			return "", "", fmt.Errorf("pdftoppm failed: %w", ppmErr)
		}

		matches, globErr := filepath.Glob(prefix + "-*.png")
		if globErr != nil {
			return "", "", globErr
		}
		sort.Strings(matches)
		if len(matches) == 0 {
			return "", "", ErrEmptyExtraction
		}

		var pages []string
		for _, imgPath := range matches {
			ocrOut, tessErr := run(ctx, "tesseract", imgPath, "stdout", "--psm", "6")
			if tessErr != nil {
				if isBinaryMissing(tessErr) {
					return "", "", fmt.Errorf("%w: tesseract", ErrOCRUnavailable)
				}
				continue
			}
			if txt := strings.TrimSpace(string(ocrOut)); txt != "" {
				pages = append(pages, txt)
			}
		}
		joined := strings.TrimSpace(strings.Join(pages, "\n\n"))
		if joined == "" {
			return "", "", ErrEmptyExtraction
		}
		return joined, "ocr_pdf", nil

	case "image/jpeg", "image/png", "image/webp", "image/gif":
		// EXIF-rotate, downscale, and grayscale the photo before OCR; phone
		// photos at full resolution and color depth are the main cause of the
		// CPU and memory spikes this extractor used to produce.
		prepared, ext := prepareImageForOCR(ct, data, maxEdge)
		imgPath := filepath.Join(tmpDir, "receipt"+ext)
		if err := os.WriteFile(imgPath, prepared, 0600); err != nil {
			return "", "", err
		}
		ocrOut, tessErr := run(ctx, "tesseract", imgPath, "stdout", "--psm", "6")
		if tessErr != nil {
			if isBinaryMissing(tessErr) {
				return "", "", fmt.Errorf("%w: tesseract", ErrOCRUnavailable)
			}
			return "", "", fmt.Errorf("tesseract failed: %w", tessErr)
		}
		txt := strings.TrimSpace(string(ocrOut))
		// --psm 6 assumes a uniform block of text; a photo taken at an angle or a
		// tall narrow slip often comes back empty or nearly empty from it. Retry
		// once with --psm 4 (a column of variable-size text) and keep whichever
		// pass read more.
		if txt == "" || countNonWhitespace(txt) < 10 {
			if altOut, altErr := run(ctx, "tesseract", imgPath, "stdout", "--psm", "4"); altErr == nil {
				if alt := strings.TrimSpace(string(altOut)); countNonWhitespace(alt) > countNonWhitespace(txt) {
					txt = alt
				}
			}
		}
		if txt == "" {
			return "", "", ErrEmptyExtraction
		}
		return txt, "ocr_image", nil

	default:
		return "", "", fmt.Errorf("%w: %s", ErrUnsupportedContentType, ct)
	}
}

func isBinaryMissing(err error) bool {
	var execErr *exec.Error
	return errors.Is(err, exec.ErrNotFound) || errors.As(err, &execErr) && errors.Is(execErr.Err, exec.ErrNotFound)
}

func countNonWhitespace(s string) int {
	n := 0
	for _, r := range s {
		if r != ' ' && r != '\t' && r != '\n' && r != '\r' {
			n++
		}
	}
	return n
}

func extForImageMIME(ct string) string {
	switch ct {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".img"
	}
}
