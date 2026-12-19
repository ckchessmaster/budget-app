package parser

import "strings"

// ParseRetailerHTML parses a retailer HTML email into a normalized ParsedReceipt.
// It detects Amazon, Walmart, and Target emails first and falls back to generic HTML parsing.
func ParseRetailerHTML(rawHTML string) (*ParsedReceipt, error) {
	return ParseReceiptContent("", "", rawHTML, "")
}

// ParseReceiptContent parses receipt metadata and line items from email/OCR/text content,
// routing to retailer-specific Tier 1 parsers when recognized and falling back to generic parsing.
// The optional merchantHint is a user-supplied merchant name (for example the
// "merchant_name" override on an upload); it joins the routing signal so a photo
// of a Walmart slip still reaches parseWalmart when the OCR'd header is garbled.
func ParseReceiptContent(subject, sender, rawHTML, rawText string, merchantHint ...string) (*ParsedReceipt, error) {
	hint := ""
	if len(merchantHint) > 0 {
		hint = strings.TrimSpace(merchantHint[0])
	}
	combinedHint := strings.ToLower(subject + " " + sender + " " + rawHTML + " " + rawText + " " + hint)

	var candidates []*ParsedReceipt
	switch {
	case strings.Contains(combinedHint, "amazon.com") || strings.Contains(combinedHint, "amazon") || amazonOrderIDRe.MatchString(combinedHint):
		if res, err := parseAmazon(subject, rawHTML, rawText); err == nil {
			candidates = append(candidates, res)
		}
	case strings.Contains(combinedHint, "walmart.com") || strings.Contains(combinedHint, "walmart") || strings.Contains(combinedHint, "wm supercenter") || walmartThermalRe.MatchString(combinedHint):
		if res, err := parseWalmart(subject, rawHTML, rawText); err == nil {
			candidates = append(candidates, res)
		}
	case strings.Contains(combinedHint, "target.com") || strings.Contains(combinedHint, "orders@oe.target.com") || strings.Contains(combinedHint, "redcard"):
		if res, err := parseTarget(subject, rawHTML, rawText); err == nil {
			candidates = append(candidates, res)
		}
	case strings.Contains(combinedHint, "privacy.com") || strings.Contains(combinedHint, "lithic, inc.") || strings.Contains(combinedHint, "amount paid to privacy.com") || strings.Contains(combinedHint, "privacy card transactions"):
		if res, err := parsePrivacy(subject, rawHTML, rawText); err == nil {
			candidates = append(candidates, res)
		}
	case strings.Contains(combinedHint, "publix"):
		if res, err := parsePublix(subject, rawHTML, rawText); err == nil {
			candidates = append(candidates, res)
		}
	}

	if len(candidates) == 0 {
		if res, err := parseGeneric(subject, sender, rawHTML, rawText); err == nil {
			candidates = append(candidates, res)
		}
	}

	if len(candidates) == 0 {
		return nil, ErrNoReceiptData
	}

	best := candidates[0]
	ValidateTotals(best)
	return best, nil
}
