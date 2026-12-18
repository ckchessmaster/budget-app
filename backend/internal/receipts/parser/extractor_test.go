package parser

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCLIExtractor(t *testing.T) {
	t.Run("digital PDF via pdftotext", func(t *testing.T) {
		ext := &CLIExtractor{
			RunCmd: func(_ context.Context, name string, args ...string) ([]byte, error) {
				if name != "pdftotext" {
					t.Fatalf("unexpected command %s", name)
				}
				return []byte("Amazon Order #112-4019283-1928301\nUSB-C Cable $12.99\nTotal $14.03"), nil
			},
		}
		txt, method, err := ext.ExtractText(context.Background(), "application/pdf", []byte("%PDF-1.4"))
		if err != nil {
			t.Fatalf("ExtractText failed: %v", err)
		}
		if method != "pdf_text" {
			t.Fatalf("method = %q, want pdf_text", method)
		}
		if txt == "" {
			t.Fatal("expected non-empty extracted text")
		}
	})

	t.Run("scanned PDF falls back to pdftoppm and tesseract", func(t *testing.T) {
		ext := &CLIExtractor{
			RunCmd: func(_ context.Context, name string, args ...string) ([]byte, error) {
				switch name {
				case "pdftotext":
					return []byte("   "), nil
				case "pdftoppm":
					prefix := args[len(args)-1]
					if err := os.WriteFile(prefix+"-1.png", []byte("png"), 0600); err != nil {
						return nil, err
					}
					return nil, nil
				case "tesseract":
					return []byte("Coffee Shop\nLatte $5.50\nTotal $5.50"), nil
				default:
					t.Fatalf("unexpected command %s", name)
					return nil, nil
				}
			},
		}
		txt, method, err := ext.ExtractText(context.Background(), "application/pdf", []byte("%PDF-1.4"))
		if err != nil {
			t.Fatalf("ExtractText failed: %v", err)
		}
		if method != "ocr_pdf" {
			t.Fatalf("method = %q, want ocr_pdf", method)
		}
		if txt == "" {
			t.Fatal("expected OCR text")
		}
	})

	t.Run("image OCR via tesseract", func(t *testing.T) {
		ext := &CLIExtractor{
			RunCmd: func(_ context.Context, name string, args ...string) ([]byte, error) {
				if name != "tesseract" {
					t.Fatalf("expected tesseract, got %s", name)
				}
				return []byte("Target\nSoap $4.99\nTotal $5.40"), nil
			},
		}
		txt, method, err := ext.ExtractText(context.Background(), "image/png", []byte("pngdata"))
		if err != nil {
			t.Fatalf("ExtractText failed: %v", err)
		}
		if method != "ocr_image" {
			t.Fatalf("method = %q, want ocr_image", method)
		}
		if txt == "" {
			t.Fatal("expected OCR text")
		}
	})

	t.Run("image OCR retries with psm 4 on low-signal psm 6 output", func(t *testing.T) {
		var psms []string
		ext := &CLIExtractor{
			RunCmd: func(_ context.Context, _ string, args ...string) ([]byte, error) {
				for i, a := range args {
					if a == "--psm" && i+1 < len(args) {
						psms = append(psms, args[i+1])
					}
				}
				if len(psms) == 1 {
					return []byte(" x "), nil
				}
				return []byte("MILK 3.89\nEGGS 2.45\nTOTAL 6.34"), nil
			},
		}
		txt, _, err := ext.ExtractText(context.Background(), "image/png", []byte("pngdata"))
		if err != nil {
			t.Fatalf("ExtractText failed: %v", err)
		}
		if len(psms) != 2 || psms[0] != "6" || psms[1] != "4" {
			t.Fatalf("psm sequence = %v, want [6 4]", psms)
		}
		if !strings.Contains(txt, "MILK 3.89") {
			t.Fatalf("expected the psm 4 result, got %q", txt)
		}
	})

	t.Run("missing binary returns ErrOCRUnavailable", func(t *testing.T) {
		ext := &CLIExtractor{
			RunCmd: func(_ context.Context, name string, _ ...string) ([]byte, error) {
				return nil, &exec.Error{Name: name, Err: exec.ErrNotFound}
			},
		}
		_, _, err := ext.ExtractText(context.Background(), "image/jpeg", []byte("jpg"))
		if !errors.Is(err, ErrOCRUnavailable) {
			t.Fatalf("expected ErrOCRUnavailable, got %v", err)
		}
	})

	t.Run("unsupported MIME returns ErrUnsupportedContentType", func(t *testing.T) {
		ext := NewCLIExtractor()
		_, _, err := ext.ExtractText(context.Background(), "application/zip", []byte("PK"))
		if !errors.Is(err, ErrUnsupportedContentType) {
			t.Fatalf("expected ErrUnsupportedContentType, got %v", err)
		}
	})

	t.Run("semaphore serializes concurrent OCR runs", func(t *testing.T) {
		var inFlight atomic.Int32
		var maxInFlight atomic.Int32
		ext := NewCLIExtractor()
		ext.RunCmd = func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			cur := inFlight.Add(1)
			for {
				prev := maxInFlight.Load()
				if cur <= prev || maxInFlight.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			inFlight.Add(-1)
			return []byte("Coffee\nTotal $4.50"), nil
		}

		errs := make(chan error, 3)
		for range 3 {
			go func() {
				_, _, err := ext.ExtractText(context.Background(), "image/png", []byte("png"))
				errs <- err
			}()
		}
		for range 3 {
			if err := <-errs; err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		}
		if got := maxInFlight.Load(); got != 1 {
			t.Fatalf("maxInFlight = %d, want 1", got)
		}
	})

	t.Run("semaphore unblocks immediately on canceled context", func(t *testing.T) {
		ext := NewCLIExtractor()
		started := make(chan struct{})
		release := make(chan struct{})
		var once sync.Once
		// The extractor may invoke the command more than once (the --psm 4 retry
		// after a low-signal --psm 6 pass), so signalling has to be idempotent.
		ext.RunCmd = func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			once.Do(func() { close(started) })
			<-release
			return []byte("ok"), nil
		}

		doneFirst := make(chan error, 1)
		go func() {
			_, _, err := ext.ExtractText(context.Background(), "image/png", []byte("png"))
			doneFirst <- err
		}()
		<-started

		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _, err := ext.ExtractText(ctx, "image/png", []byte("png"))
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}

		close(release)
		if err := <-doneFirst; err != nil {
			t.Fatalf("first ExtractText failed: %v", err)
		}
	})
}
