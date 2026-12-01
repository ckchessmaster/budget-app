package receipts

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
)

const (
	MaxWebhookBodyBytes    = 15 << 20 // 15 MiB total inbound RFC 822 email size
	MaxAttachmentBytes     = 5 << 20  // 5 MiB per attachment (matches DB constraint)
	MaxAttachmentsPerEmail = 5
)

var allowedAttachmentTypes = map[string]bool{
	"application/pdf": true,
	"image/jpeg":      true,
	"image/png":       true,
	"image/webp":      true,
	"image/gif":       true,
}

var workspaceAliasLocalRe = regexp.MustCompile(`(?i)^w_[0-9a-f]{8}$`)

type InboundAttachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

type InboundEmail struct {
	From        string
	To          string
	Subject     string
	MessageID   string
	RawHTML     string
	RawText     string
	Attachments []InboundAttachment
}

// ParseRawMIMEEmail parses a raw RFC 822 email message into text/plain, text/html,
// headers, and allowlisted PDF/image attachments.
func ParseRawMIMEEmail(raw []byte, envelopeFrom, envelopeTo string) (*InboundEmail, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, errors.New("empty email payload")
	}

	msg, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}

	dec := mime.WordDecoder{}
	subject := msg.Header.Get("Subject")
	if decoded, decErr := dec.DecodeHeader(subject); decErr == nil {
		subject = decoded
	}

	from := strings.TrimSpace(envelopeFrom)
	if from == "" {
		from = strings.TrimSpace(msg.Header.Get("From"))
	}
	to := strings.TrimSpace(envelopeTo)
	if to == "" {
		to = strings.TrimSpace(msg.Header.Get("To"))
	}

	out := &InboundEmail{
		From:      from,
		To:        to,
		Subject:   strings.TrimSpace(subject),
		MessageID: strings.TrimSpace(msg.Header.Get("Message-ID")),
	}

	contentType := msg.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "text/plain"
	}
	transferEncoding := msg.Header.Get("Content-Transfer-Encoding")
	contentDisposition := msg.Header.Get("Content-Disposition")

	if err := walkMIMEPart(contentType, transferEncoding, contentDisposition, msg.Body, out, 0); err != nil {
		return nil, err
	}
	return out, nil
}

func walkMIMEPart(
	contentType string,
	transferEncoding string,
	contentDisposition string,
	body io.Reader,
	out *InboundEmail,
	depth int,
) error {
	if depth > 16 {
		return errors.New("mime nesting depth exceeded")
	}

	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		mediaType = "text/plain"
		params = nil
	}
	mediaType = strings.ToLower(strings.TrimSpace(mediaType))

	if strings.HasPrefix(mediaType, "multipart/") {
		boundary := params["boundary"]
		if boundary == "" {
			return nil
		}
		mr := multipart.NewReader(body, boundary)
		for {
			part, partErr := mr.NextPart()
			if errors.Is(partErr, io.EOF) {
				break
			}
			if partErr != nil {
				return partErr
			}
			pType := part.Header.Get("Content-Type")
			if pType == "" {
				pType = "text/plain"
			}
			pEnc := part.Header.Get("Content-Transfer-Encoding")
			pDisp := part.Header.Get("Content-Disposition")
			walkErr := walkMIMEPart(pType, pEnc, pDisp, part, out, depth+1)
			_ = part.Close()
			if walkErr != nil {
				return walkErr
			}
		}
		return nil
	}

	decodedReader := wrapTransferEncoding(body, transferEncoding)

	dispType, dispParams, _ := mime.ParseMediaType(contentDisposition)
	dispType = strings.ToLower(strings.TrimSpace(dispType))
	filename := strings.TrimSpace(dispParams["filename"])
	if filename == "" {
		filename = strings.TrimSpace(params["name"])
	}
	if filename != "" {
		dec := mime.WordDecoder{}
		if decoded, decErr := dec.DecodeHeader(filename); decErr == nil {
			filename = decoded
		}
	}

	isAttachment := dispType == "attachment" || allowedAttachmentTypes[mediaType]
	if isAttachment && allowedAttachmentTypes[mediaType] {
		if len(out.Attachments) >= MaxAttachmentsPerEmail {
			slog.Warn("skipping extra email attachment above limit", "filename", filename, "content_type", mediaType)
			return nil
		}
		data, readErr := io.ReadAll(io.LimitReader(decodedReader, MaxAttachmentBytes+1))
		if readErr != nil {
			return readErr
		}
		if len(data) > MaxAttachmentBytes {
			slog.Warn("skipping oversized email attachment", "filename", filename, "content_type", mediaType)
			return nil
		}
		if len(data) > 0 {
			out.Attachments = append(out.Attachments, InboundAttachment{
				Filename:    truncateString(filename, 255),
				ContentType: truncateString(mediaType, 120),
				Data:        data,
			})
		}
		return nil
	}

	if dispType == "attachment" {
		// Disallowed attachment type (e.g. .ics, .zip, .exe): ignore safely.
		return nil
	}

	switch mediaType {
	case "text/plain":
		data, readErr := io.ReadAll(io.LimitReader(decodedReader, 2<<20))
		if readErr != nil {
			return readErr
		}
		text := strings.TrimSpace(string(data))
		if text != "" {
			if out.RawText == "" {
				out.RawText = text
			} else {
				out.RawText += "\n\n" + text
			}
		}
	case "text/html":
		data, readErr := io.ReadAll(io.LimitReader(decodedReader, 4<<20))
		if readErr != nil {
			return readErr
		}
		html := strings.TrimSpace(string(data))
		if html != "" {
			if out.RawHTML == "" {
				out.RawHTML = html
			} else {
				out.RawHTML += "\n" + html
			}
		}
	}
	return nil
}

func wrapTransferEncoding(r io.Reader, encoding string) io.Reader {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		// Strip whitespace so wrapped MIME base64 lines decode cleanly.
		return base64.NewDecoder(base64.StdEncoding, &whitespaceStripper{r: r})
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	default:
		return r
	}
}

type whitespaceStripper struct {
	r io.Reader
}

func (w *whitespaceStripper) Read(p []byte) (int, error) {
	buf := make([]byte, len(p))
	n, err := w.r.Read(buf)
	outIdx := 0
	for i := 0; i < n; i++ {
		b := buf[i]
		if b != '\r' && b != '\n' && b != ' ' && b != '\t' {
			p[outIdx] = b
			outIdx++
		}
	}
	if outIdx == 0 && n > 0 && err == nil {
		return w.Read(p)
	}
	return outIdx, err
}

// ExtractAliasLocalPart extracts the normalized workspace local part (e.g. "w_1234abcd")
// from an email To / envelope recipient header.
func ExtractAliasLocalPart(toHeader string) string {
	trimmed := strings.TrimSpace(toHeader)
	if trimmed == "" {
		return ""
	}

	var addresses []string
	if parsed, err := mail.ParseAddressList(trimmed); err == nil && len(parsed) > 0 {
		for _, addr := range parsed {
			if addr != nil && addr.Address != "" {
				addresses = append(addresses, addr.Address)
			}
		}
	} else {
		for _, tok := range strings.FieldsFunc(trimmed, func(r rune) bool {
			return r == ',' || r == ';' || r == '<' || r == '>' || r == ' ' || r == '\t'
		}) {
			if strings.Contains(tok, "@") {
				addresses = append(addresses, tok)
			}
		}
	}

	fallback := ""
	for _, addr := range addresses {
		at := strings.IndexByte(addr, '@')
		if at <= 0 {
			continue
		}
		local := strings.ToLower(strings.TrimSpace(addr[:at]))
		if plus := strings.IndexByte(local, '+'); plus > 0 {
			local = local[:plus]
		}
		if workspaceAliasLocalRe.MatchString(local) {
			return local
		}
		if fallback == "" {
			fallback = local
		}
	}
	return fallback
}

func truncateString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
