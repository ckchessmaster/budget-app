package receipts

import (
	"net/mail"
	"regexp"
	"strings"
)

var (
	confirmationCodeRe = regexp.MustCompile(`(?i)confirmation\s+code\s*[:#]?\s*([0-9]{6,9})`)
	fallbackCodeRe     = regexp.MustCompile(`\b([0-9]{6,9})\b`)
	htmlTagRe          = regexp.MustCompile(`<[^>]*>`)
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
