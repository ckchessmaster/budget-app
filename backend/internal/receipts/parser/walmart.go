package parser

import (
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

var walmartOrderIDRe = regexp.MustCompile(`(?i)order\s*(?:#|number|id)?\s*[:#]?\s*([0-9]{7,}(?:-[0-9]{4,})?)`)

func parseWalmart(subject, rawHTML, rawText string) (*ParsedReceipt, error) {
	var lines []string
	method := "text_walmart"
	if strings.TrimSpace(rawHTML) != "" {
		if htmlLines, err := htmlToLines(rawHTML); err == nil && len(htmlLines) > 0 {
			lines = htmlLines
			method = "html_walmart"
		}
	}
	if len(lines) == 0 && strings.TrimSpace(rawText) != "" {
		lines = splitTextLines(rawText)
	}
	if len(lines) == 0 {
		return nil, ErrNoReceiptData
	}

	fullText := subject + "\n" + strings.Join(lines, "\n")
	lower := strings.ToLower(fullText)
	merchantName := "Walmart"
	if strings.Contains(lower, "walmart.com") || strings.Contains(lower, "delivery") || strings.Contains(lower, "shipping") {
		merchantName = "Walmart.com"
	}

	res := &ParsedReceipt{
		Merchant:    merchantName,
		ParseMethod: method,
	}
	if m := walmartOrderIDRe.FindStringSubmatch(fullText); len(m) == 2 {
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

	if sub, ok := extractLabeledAmount(lines, "subtotal"); ok {
		res.Subtotal = sub
	}
	if tax, ok := extractLabeledAmount(lines, "estimated tax", "sales tax", "tax"); ok {
		res.TaxAmount = tax
	}
	if ship, ok := extractLabeledAmount(lines, "delivery fee", "shipping", "delivery"); ok {
		res.ShippingAmount = ship
	}
	if disc, ok := extractLabeledAmount(lines, "savings", "promo", "discount"); ok {
		res.DiscountAmount = disc
	}
	if total, ok := extractLabeledAmount(lines, "order total", "total"); ok {
		res.TotalAmount = total
	}
	if !res.TotalAmount.IsPositive() && len(res.LineItems) > 0 {
		sum := decimal.Zero
		for _, it := range res.LineItems {
			sum = sum.Add(it.Amount)
		}
		res.TotalAmount = sum.Add(res.TaxAmount).Add(res.ShippingAmount).Sub(res.DiscountAmount)
	}

	if !res.TotalAmount.IsPositive() && len(res.LineItems) == 0 && res.OrderID == "" {
		return nil, ErrNoReceiptData
	}
	return res, nil
}
