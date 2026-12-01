package merchant

import (
	"regexp"
	"strings"
	"unicode"
)

type Normalizer interface {
	Clean(raw string) string
}

type standardNormalizer struct{}

func NewStandardNormalizer() Normalizer {
	return &standardNormalizer{}
}

var (
	aggregatorPrefixRe  = regexp.MustCompile(`(?i)^(SQ\s*\*|TST\s*\*|PAYPAL\s*\*|SP\s*\*|STRIPE\s*\*|PY\s*\*)\s*`)
	amznOrderSuffixRe   = regexp.MustCompile(`(?i)\s*US\*[A-Z0-9]+`)
	orderTokenSuffixRe  = regexp.MustCompile(`(?i)\*[A-Z0-9]*\d[A-Z0-9]{5,}`)
	maskedPIIRunRe      = regexp.MustCompile(`(?i)\bX{4,}\d*\b`)
	gluedOrderOrMaskRe  = regexp.MustCompile(`(?i)\b([a-z]{3,})(?:x{4,}\d*|\d{8,})\b`)
	storeLocationRe     = regexp.MustCompile(`(?i)(#\d+|STORE\s+\d+|\b\d{4,}\b)`)
	trailingStateRe     = regexp.MustCompile(`(?i)\s+(ATLANTA\s+GA|SAN\s+FRANCISCO\s+CA|NEW\s+YORK\s+NY|[A-Z]{2}\s+USA?|USA?|[A-Z]{2})$`)
	multiSpaceRe        = regexp.MustCompile(`\s+`)
	walmartOnlineRe     = regexp.MustCompile(`(?i)^(?:WALMART(?:\.COM|[0-9X]{6,})\b|WAL-?MART\b.*(?:\.COM|BENTONVILLE|8009666546|X{4,}6546))`)
	walmartInStoreRe    = regexp.MustCompile(`(?i)^(?:WM\s+SUPERCENTER|WAL-?MART(?:\s+SUPERCENTER|\s+NEIGHBORHOOD|\s+GROCERY)?)\b`)
	amazonRetailerRe    = regexp.MustCompile(`(?i)^(?:AMAZON|AMZN)(?:\s*(?:MKTPL|MKTPLACE|MKTP|MARKETPLACE|DIGI|DIGITAL|RETAIL|\.COM)\b|\s*\*)`)
	targetOnlineRe      = regexp.MustCompile(`(?i)^TARGET\.COM\b`)
)

func (n *standardNormalizer) Clean(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}

	// Step 1: Strip payment aggregator prefixes (preserve PWP* for existing Privacy rules).
	s = aggregatorPrefixRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)

	// Step 2: Canonical retailer detection before generic token stripping.
	switch {
	case walmartOnlineRe.MatchString(s):
		return "Walmart.com"
	case walmartInStoreRe.MatchString(s):
		return "Walmart"
	case amazonRetailerRe.MatchString(s):
		return "Amazon"
	case targetOnlineRe.MatchString(s):
		return "Target.com"
	}

	// Step 3: Strip Amazon-style order suffixes, masked PII runs, glued order numbers, and store/terminal numbers.
	s = amznOrderSuffixRe.ReplaceAllString(s, "")
	s = orderTokenSuffixRe.ReplaceAllString(s, "")
	s = gluedOrderOrMaskRe.ReplaceAllString(s, "$1")
	s = maskedPIIRunRe.ReplaceAllString(s, " ")
	s = storeLocationRe.ReplaceAllString(s, " ")

	// Step 4: Strip trailing city/state/country abbreviations.
	s = strings.TrimSpace(s)
	for i := 0; i < 2; i++ {
		next := strings.TrimSpace(trailingStateRe.ReplaceAllString(s, ""))
		if next == s || next == "" {
			break
		}
		s = next
	}

	// Step 5: Normalize whitespace and title-case.
	s = strings.TrimSpace(multiSpaceRe.ReplaceAllString(s, " "))
	return titleCase(s)
}

func titleCase(s string) string {
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		runes := []rune(w)
		capNext := true
		for j, r := range runes {
			if capNext && unicode.IsLetter(r) {
				runes[j] = unicode.ToUpper(r)
				capNext = false
			} else if r == '-' || r == '\'' {
				capNext = true
			} else {
				capNext = false
			}
		}
		words[i] = string(runes)
	}
	return strings.Join(words, " ")
}
