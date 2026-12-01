package parser

import (
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

var genericOrderIDRe = regexp.MustCompile(`(?i)(?:order|receipt|invoice)\s*(?:#|no\.?|number|id)\s*[:#]?\s*([A-Z0-9-]{4,32})`)

func parseGeneric(subject, sender, rawHTML, rawText string) (*ParsedReceipt, error) {
	var lines []string
	method := "text_generic"
	if strings.TrimSpace(rawHTML) != "" {
		if htmlLines, err := htmlToLines(rawHTML); err == nil && len(htmlLines) > 0 {
			lines = htmlLines
			method = "html_generic"
		}
	}
	if len(lines) == 0 && strings.TrimSpace(rawText) != "" {
		lines = splitTextLines(rawText)
	}
	if len(lines) == 0 {
		return nil, ErrNoReceiptData
	}

	fullText := subject + "\n" + strings.Join(lines, "\n")
	res := &ParsedReceipt{
		Merchant:    inferGenericMerchant(subject, sender, lines),
		ParseMethod: method,
	}

	if m := genericOrderIDRe.FindStringSubmatch(fullText); len(m) == 2 {
		res.OrderID = m[1]
	}
	if d, ok := parseReceiptDate(fullText); ok {
		res.OrderDate = d
	}

	for _, ln := range lines {
		if item, ok := parseTrailingLineItem(ln); ok {
			res.LineItems = append(res.LineItems, item)
		}
	}

	if sub, ok := extractLabeledAmount(lines, "subtotal", "sub-total"); ok {
		res.Subtotal = sub
	}
	if tax, ok := extractLabeledAmount(lines, "sales tax", "estimated tax", "tax"); ok {
		res.TaxAmount = tax
	}
	if ship, ok := extractLabeledAmount(lines, "shipping", "delivery"); ok {
		res.ShippingAmount = ship
	}
	if disc, ok := extractLabeledAmount(lines, "discount", "savings", "coupon"); ok {
		res.DiscountAmount = disc
	}
	if total, ok := extractLabeledAmount(lines, "grand total", "order total", "amount due", "amount charged", "total"); ok {
		res.TotalAmount = total
	}
	if !res.TotalAmount.IsPositive() && len(res.LineItems) > 0 {
		sum := decimal.Zero
		for _, it := range res.LineItems {
			sum = sum.Add(it.Amount)
		}
		res.TotalAmount = sum.Add(res.TaxAmount).Add(res.ShippingAmount).Sub(res.DiscountAmount)
	}

	if !res.TotalAmount.IsPositive() && len(res.LineItems) == 0 {
		return nil, ErrNoReceiptData
	}
	return res, nil
}

func inferGenericMerchant(subject, sender string, lines []string) string {
	// For OCR/PDF/plain text receipts without an email sender, use the first clean header line.
	if sender == "" || strings.EqualFold(sender, "upload@local") || strings.EqualFold(sender, "manual@local") {
		for _, ln := range lines {
			if len(ln) >= 2 && len(ln) <= 64 && !strings.Contains(ln, "$") && !strings.Contains(strings.ToLower(ln), "receipt") {
				return normalizeMerchantName(ln)
			}
		}
	}

	if at := strings.IndexByte(sender, '@'); at >= 0 && at+1 < len(sender) {
		domain := strings.ToLower(strings.TrimSpace(sender[at+1:]))
		parts := strings.Split(domain, ".")
		if len(parts) >= 2 {
			brand := parts[len(parts)-2]
			if brand != "" && brand != "gmail" && brand != "yahoo" && brand != "outlook" && brand != "local" {
				return normalizeMerchantName(brand)
			}
		}
	}

	if strings.TrimSpace(subject) != "" {
		return normalizeMerchantName(subject)
	}
	if len(lines) > 0 {
		return normalizeMerchantName(lines[0])
	}
	return "Unknown Merchant"
}
