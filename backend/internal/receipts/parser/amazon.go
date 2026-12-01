package parser

import (
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/shopspring/decimal"
)

var amazonOrderIDRe = regexp.MustCompile(`\b([0-9]{3}-[0-9]{7}-[0-9]{7})\b`)

func parseAmazon(subject, rawHTML, rawText string) (*ParsedReceipt, error) {
	if strings.TrimSpace(rawHTML) != "" {
		if res, err := parseAmazonHTML(subject, rawHTML); err == nil {
			return res, nil
		}
	}
	if strings.TrimSpace(rawText) != "" {
		return parseAmazonText(subject, rawText)
	}
	return nil, ErrNoReceiptData
}

func parseAmazonHTML(subject, rawHTML string) (*ParsedReceipt, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(rawHTML))
	if err != nil {
		return nil, err
	}

	res := &ParsedReceipt{
		Merchant:    "Amazon",
		ParseMethod: "html_amazon",
	}

	fullText := subject + "\n" + doc.Text()
	if m := amazonOrderIDRe.FindStringSubmatch(fullText); len(m) == 2 {
		res.OrderID = m[1]
	}
	if d, ok := parseReceiptDate(fullText); ok {
		res.OrderDate = d
	}

	// Structured line items via data-testid / explicit item rows or table rows.
	doc.Find("[data-testid='order-item'], tr.order-item, tr[data-item]").Each(func(_ int, s *goquery.Selection) {
		desc := strings.Join(strings.Fields(s.Find("[data-testid='item-title'], .item-title, .description, td:first-child").First().Text()), " ")
		priceText := strings.Join(strings.Fields(s.Find("[data-testid='item-price'], .item-price, .price, td:last-child").First().Text()), " ")
		if desc == "" || isSummaryOrNonItemLine(desc) {
			return
		}
		if amt, ok := parseMoney(priceText); ok && amt.IsPositive() {
			res.LineItems = append(res.LineItems, LineItem{
				Description: desc,
				Amount:      amt,
				Quantity:    1,
			})
		}
	})

	lines, err := htmlToLines(rawHTML)
	if err != nil {
		lines = splitTextLines(doc.Text())
	}
	populateAmazonFromLines(res, lines)

	if !res.TotalAmount.IsPositive() && len(res.LineItems) == 0 && res.OrderID == "" {
		return nil, ErrNoReceiptData
	}
	return res, nil
}

func parseAmazonText(subject, rawText string) (*ParsedReceipt, error) {
	res := &ParsedReceipt{
		Merchant:    "Amazon",
		ParseMethod: "text_amazon",
	}
	fullText := subject + "\n" + rawText
	if m := amazonOrderIDRe.FindStringSubmatch(fullText); len(m) == 2 {
		res.OrderID = m[1]
	}
	if d, ok := parseReceiptDate(fullText); ok {
		res.OrderDate = d
	}
	lines := splitTextLines(rawText)
	populateAmazonFromLines(res, lines)

	if !res.TotalAmount.IsPositive() && len(res.LineItems) == 0 && res.OrderID == "" {
		return nil, ErrNoReceiptData
	}
	return res, nil
}

func populateAmazonFromLines(res *ParsedReceipt, lines []string) {
	if len(res.LineItems) == 0 {
		for _, ln := range lines {
			if item, ok := parseTrailingLineItem(ln); ok {
				res.LineItems = append(res.LineItems, item)
			}
		}
	}

	if sub, ok := extractLabeledAmount(lines, "item(s) subtotal", "items subtotal", "subtotal"); ok {
		res.Subtotal = sub
	}
	if tax, ok := extractLabeledAmount(lines, "estimated tax to be collected", "estimated tax", "sales tax", "tax"); ok {
		res.TaxAmount = tax
	}
	if ship, ok := extractLabeledAmount(lines, "shipping & handling", "shipping and handling", "shipping"); ok {
		res.ShippingAmount = ship
	}
	if disc, ok := extractLabeledAmount(lines, "promotion applied", "your coupon savings", "discount", "gift card"); ok {
		res.DiscountAmount = disc
	}
	if total, ok := extractLabeledAmount(lines, "order total", "grand total", "total for this order", "total before tax"); ok {
		res.TotalAmount = total
	}
	if !res.TotalAmount.IsPositive() {
		if total, ok := extractLabeledAmount(lines, "total"); ok {
			res.TotalAmount = total
		}
	}
	if !res.TotalAmount.IsPositive() && len(res.LineItems) > 0 {
		sum := decimal.Zero
		for _, it := range res.LineItems {
			sum = sum.Add(it.Amount)
		}
		res.TotalAmount = sum.Add(res.TaxAmount).Add(res.ShippingAmount).Sub(res.DiscountAmount)
	}
}
