package receipts

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestExtractAliasLocalPart(t *testing.T) {
	tests := []struct {
		header string
		want   string
	}{
		{"w_789fab12@receipts.yourdomain.com", "w_789fab12"},
		{"Receipts <W_789FAB12@receipts.example.com>", "w_789fab12"},
		{"other@example.com, \"Budget\" <w_1234abcd+amazon@receipts.example.com>", "w_1234abcd"},
		{"<w_deadbeef@receipts.example.com>", "w_deadbeef"},
		{"not-an-email", ""},
		{"", ""},
	}
	for _, tc := range tests {
		if got := ExtractAliasLocalPart(tc.header); got != tc.want {
			t.Errorf("ExtractAliasLocalPart(%q) = %q, want %q", tc.header, got, tc.want)
		}
	}
}

func TestParseRawMIMEEmail_SinglePartQuotedPrintable(t *testing.T) {
	raw := strings.Join([]string{
		"From: auto-confirm@amazon.com",
		"To: w_1234abcd@receipts.example.com",
		"Subject: =?UTF-8?Q?Your_Amazon.com_order_#112-4019283-1928301?=",
		"Message-ID: <msg-1@amazon.com>",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: quoted-printable",
		"",
		"Total: =2454.20",
	}, "\r\n")

	parsed, err := ParseRawMIMEEmail([]byte(raw), "", "")
	if err != nil {
		t.Fatalf("ParseRawMIMEEmail failed: %v", err)
	}
	if parsed.From != "auto-confirm@amazon.com" {
		t.Fatalf("unexpected From: %q", parsed.From)
	}
	if parsed.Subject != "Your Amazon.com order #112-4019283-1928301" {
		t.Fatalf("unexpected Subject: %q", parsed.Subject)
	}
	if parsed.MessageID != "<msg-1@amazon.com>" {
		t.Fatalf("unexpected MessageID: %q", parsed.MessageID)
	}
	if parsed.RawText != "Total: $54.20" {
		t.Fatalf("unexpected RawText: %q", parsed.RawText)
	}
}

func TestParseRawMIMEEmail_MultipartWithAttachments(t *testing.T) {
	pdfBytes := []byte("%PDF-1.4 sample receipt pdf")
	pdfB64 := base64.StdEncoding.EncodeToString(pdfBytes)
	htmlB64 := base64.StdEncoding.EncodeToString([]byte("<html><body><p>Order Total: $42.00</p></body></html>"))

	raw := strings.Join([]string{
		"From: orders@walmart.com",
		"To: other@example.com",
		"Subject: Walmart Receipt",
		"Message-ID: <msg-multi@walmart.com>",
		"MIME-Version: 1.0",
		"Content-Type: multipart/mixed; boundary=\"MIXEDBOUNDARY\"",
		"",
		"--MIXEDBOUNDARY",
		"Content-Type: multipart/alternative; boundary=\"ALTBOUNDARY\"",
		"",
		"--ALTBOUNDARY",
		"Content-Type: text/plain; charset=utf-8",
		"",
		"Order Total: $42.00",
		"--ALTBOUNDARY",
		"Content-Type: text/html; charset=utf-8",
		"Content-Transfer-Encoding: base64",
		"",
		htmlB64,
		"--ALTBOUNDARY--",
		"--MIXEDBOUNDARY",
		"Content-Type: application/pdf; name=\"receipt.pdf\"",
		"Content-Disposition: attachment; filename=\"receipt.pdf\"",
		"Content-Transfer-Encoding: base64",
		"",
		pdfB64,
		"--MIXEDBOUNDARY",
		"Content-Type: application/zip; name=\"ignored.zip\"",
		"Content-Disposition: attachment; filename=\"ignored.zip\"",
		"Content-Transfer-Encoding: base64",
		"",
		"UEsDBAoAAAAAA",
		"--MIXEDBOUNDARY--",
	}, "\r\n")

	parsed, err := ParseRawMIMEEmail([]byte(raw), "bounce@walmart.com", "w_a1b2c3d4@receipts.example.com")
	if err != nil {
		t.Fatalf("ParseRawMIMEEmail failed: %v", err)
	}
	if parsed.To != "w_a1b2c3d4@receipts.example.com" {
		t.Fatalf("expected envelope To override, got %q", parsed.To)
	}
	if parsed.RawText != "Order Total: $42.00" {
		t.Fatalf("unexpected RawText: %q", parsed.RawText)
	}
	if !strings.Contains(parsed.RawHTML, "Order Total: $42.00") {
		t.Fatalf("unexpected RawHTML: %q", parsed.RawHTML)
	}
	if len(parsed.Attachments) != 1 {
		t.Fatalf("expected 1 allowlisted attachment (zip ignored), got %d", len(parsed.Attachments))
	}
	att := parsed.Attachments[0]
	if att.Filename != "receipt.pdf" || att.ContentType != "application/pdf" {
		t.Fatalf("unexpected attachment metadata: %+v", att)
	}
	if !bytes.Equal(att.Data, pdfBytes) {
		t.Fatalf("attachment bytes mismatch: got %q, want %q", att.Data, pdfBytes)
	}
}

func TestParseRawMIMEEmail_SkipsOversizedAttachment(t *testing.T) {
	oversized := bytes.Repeat([]byte("A"), MaxAttachmentBytes+128)
	b64 := base64.StdEncoding.EncodeToString(oversized)

	raw := strings.Join([]string{
		"From: store@example.com",
		"To: w_1234abcd@receipts.example.com",
		"Subject: Big Image",
		"MIME-Version: 1.0",
		"Content-Type: multipart/mixed; boundary=\"B1\"",
		"",
		"--B1",
		"Content-Type: text/plain",
		"",
		"See attached",
		"--B1",
		"Content-Type: image/png",
		"Content-Disposition: attachment; filename=\"huge.png\"",
		"Content-Transfer-Encoding: base64",
		"",
		b64,
		"--B1--",
	}, "\r\n")

	parsed, err := ParseRawMIMEEmail([]byte(raw), "", "")
	if err != nil {
		t.Fatalf("unexpected error for oversized attachment: %v", err)
	}
	if len(parsed.Attachments) != 0 {
		t.Fatalf("expected oversized attachment to be skipped, got %d", len(parsed.Attachments))
	}
	if parsed.RawText != "See attached" {
		t.Fatalf("expected text body preserved, got %q", parsed.RawText)
	}
}
