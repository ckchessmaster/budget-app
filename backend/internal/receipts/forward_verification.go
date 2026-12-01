package receipts

import (
	"html"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
)

var (
	confirmationCodeRe = regexp.MustCompile(`(?i)confirmation\s+code\s*[:#]?\s*([0-9]{6,9})`)
	fallbackCodeRe     = regexp.MustCompile(`\b([0-9]{6,9})\b`)
	htmlTagRe          = regexp.MustCompile(`<[^>]*>`)
	googleURLRe        = regexp.MustCompile(`https://[a-zA-Z0-9.-]+\.google\.com/[^\s"'<>()]+`)
)

// IsGmailForwardingVerification reports whether the email sender is Google's
// automated Gmail forwarding verification address.
func IsGmailForwardingVerification(from string) bool {
	trimmed := strings.TrimSpace(from)
	if trimmed == "" {
		return false
	}
	if addr, err := mail.ParseAddress(trimmed); err == nil && addr != nil {
		return strings.EqualFold(strings.TrimSpace(addr.Address), "forwarding-noreply@google.com")
	}
	return strings.Contains(strings.ToLower(trimmed), "forwarding-noreply@google.com")
}

// ExtractGmailConfirmationCode extracts the 6-to-9-digit Gmail forwarding
// confirmation code from the subject, plain-text body, or HTML body.
func ExtractGmailConfirmationCode(subject, textBody, htmlBody string) (string, bool) {
	strippedHTML := stripHTMLForCodeMatch(htmlBody)
	candidates := []string{subject, textBody, strippedHTML}

	for _, c := range candidates {
		if c == "" {
			continue
		}
		if m := confirmationCodeRe.FindStringSubmatch(c); len(m) == 2 {
			return m[1], true
		}
	}

	if strings.Contains(strings.ToLower(subject), "gmail forwarding confirmation") {
		for _, c := range candidates {
			if c == "" {
				continue
			}
			if m := fallbackCodeRe.FindStringSubmatch(c); len(m) == 2 {
				return m[1], true
			}
		}
	}

	return "", false
}

func stripHTMLForCodeMatch(rawHTML string) string {
	if rawHTML == "" {
		return ""
	}
	s := htmlTagRe.ReplaceAllString(rawHTML, " ")
	s = strings.ReplaceAll(s, "&nbsp;", " ")
	return strings.Join(strings.Fields(s), " ")
}

// ExtractGmailConfirmationLink extracts the one-click HTTPS Google confirmation URL
// (e.g., https://mail-settings.google.com/mail/vf-...) from a Gmail forwarding verification
// email. Only strict HTTPS URLs on mail-settings.google.com or mail.google.com are accepted
// so support/marketing links or arbitrary external URLs are never surfaced.
func ExtractGmailConfirmationLink(textBody, htmlBody string) (string, bool) {
	candidates := []string{textBody, html.UnescapeString(htmlBody)}
	fallback := ""

	for _, body := range candidates {
		if strings.TrimSpace(body) == "" {
			continue
		}
		for _, match := range googleURLRe.FindAllString(body, -1) {
			clean := strings.TrimRight(match, ".,;:!?)\"'")
			u, err := url.Parse(clean)
			if err != nil || !strings.EqualFold(u.Scheme, "https") {
				continue
			}
			host := strings.ToLower(u.Hostname())
			isGmailHost := host == "mail-settings.google.com" ||
				host == "mail.google.com" ||
				strings.HasSuffix(host, ".mail.google.com") ||
				strings.HasSuffix(host, ".mail-settings.google.com")
			if !isGmailHost {
				continue
			}
			if strings.Contains(u.Path, "/vf-") || strings.Contains(strings.ToLower(u.Path), "forwarding") {
				return clean, true
			}
			if fallback == "" {
				fallback = clean
			}
		}
	}

	if fallback != "" {
		return fallback, true
	}
	return "", false
}
