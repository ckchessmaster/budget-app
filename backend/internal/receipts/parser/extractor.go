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
	RunCmd  func(ctx context.Context, name string, args ...string) ([]byte, error)
	Timeout time.Duration
}

func NewCLIExtractor() *CLIExtractor {
	return &CLIExtractor{
		RunCmd: func(ctx context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(ctx, name, args...).Output()
		},
		Timeout: 30 * time.Second,
	}
}

func (e *CLIExtractor) ExtractText(ctx context.Context, contentType string, data []byte) (string, string, error) {
	if len(data) == 0 {
		return "", "", ErrEmptyExtraction
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	run := e.RunCmd
	if run == nil {
		run = func(c context.Context, name string, args ...string) ([]byte, error) {
			return exec.CommandContext(c, name, args...).Output()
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

		// 2. Scanned PDF fallback: render up to 3 pages via pdftoppm and OCR each with tesseract.
		prefix := filepath.Join(tmpDir, "page")
		if _, ppmErr := run(ctx, "pdftoppm", "-png", "-r", "200", "-f", "1", "-l", "3", pdfPath, prefix); ppmErr != nil {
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
		ext := extForImageMIME(ct)
		imgPath := filepath.Join(tmpDir, "receipt"+ext)
		if err := os.WriteFile(imgPath, data, 0600); err != nil {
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
