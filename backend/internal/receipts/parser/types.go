package parser

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/ckchessmaster/budget-app/backend/pkg/merchant"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

var ErrNoReceiptData = errors.New("no receipt data extracted")

// LineItem represents a single itemized charge on a parsed receipt.
// Amount is the line total (already accounting for Quantity) in USD.
type LineItem struct {
	Description         string          `json:"description"`
	Amount              decimal.Decimal `json:"amount"`
	Quantity            int             `json:"quantity"`
	SuggestedCategoryID *uuid.UUID      `json:"suggested_category_id,omitempty"`
}

// ParsedReceipt is the normalized output of Tier 1 HTML/text/OCR receipt parsers.
type ParsedReceipt struct {
	OrderID        string          `json:"order_id,omitempty"`
	Merchant       string          `json:"merchant"`
	TotalAmount    decimal.Decimal `json:"total_amount"`
	Subtotal       decimal.Decimal `json:"subtotal"`
	TaxAmount      decimal.Decimal `json:"tax_amount"`
	ShippingAmount decimal.Decimal `json:"shipping_amount"`
	DiscountAmount decimal.Decimal `json:"discount_amount"`
	OrderDate      time.Time       `json:"order_date"`
	LineItems      []LineItem      `json:"line_items"`
	ParseMethod    string          `json:"parse_method"`
	Warnings       []string        `json:"warnings,omitempty"`
}

var (
	// trailingPriceRe accepts both paper receipts ("Milk $3.50") and thermal/OCR
	// prints where the currency symbol never made it onto the slip or was lost by
	// OCR ("GILD'S HAM 2.98"), optionally followed by a single-letter tax/food
	// flag ("N", "X", "T", "F") that thermal printers emit after taxable lines.
	moneyTokenRe   = regexp.MustCompile(`(?i)[-−]?\s*\$\s*([0-9]{1,6}(?:,[0-9]{3})*\.[0-9]{2})`)
	plainDecimalRe = regexp.MustCompile(`(?i)\b([0-9]{1,6}(?:,[0-9]{3})*\.[0-9]{2})\b`)
	// commaDecimalRe is the OCR fallback: thermal slips printed or OCR'd with a
	// comma decimal ("2,98") carry no dot form at all. Only strict 2-digit tails
	// match so thousands separators ("1,234") are never mistaken for decimals.
	commaDecimalRe = regexp.MustCompile(`(?i)\b([0-9]{1,6},[0-9]{2})\b`)
	// trailingPriceRe accepts both dot and comma decimal amounts ("2.98", "2,98")
	// because OCR of European-style prints and crinkled slips routinely swaps the
	// separator; decimalFromToken resolves the ambiguity deterministically.
	trailingPriceRe = regexp.MustCompile(`(?i)^(.+?)\s+(?:qty[:\s]*(\d+)\s+)?\$?\s*([0-9]{1,6}(?:[.,][0-9]{3})*(?:[.,][0-9]{2}))\s*[a-zA-Z]?\s*$`)
	qtyPrefixRe     = regexp.MustCompile(`(?i)^(\d+)\s*[x×]\s+(.+)$`)
	// numericOnlyDescRe rejects "descriptions" that are really just numbers —
	// dates, register counts, or a price the lazy match split away from its name.
	numericOnlyDescRe = regexp.MustCompile(`^[0-9\s/\-:.,#]+$`)
	// descEndsInPriceRe rejects a description that still ends in a decimal amount,
	// which means the regex split "1 @ 3 FOR 5.00  1.67" at the wrong number.
	descEndsInPriceRe = regexp.MustCompile(`[0-9][.,][0-9]{2}\s*$`)
	datePatterns      = []struct {
		re     *regexp.Regexp
		layout string
	}{
		{regexp.MustCompile(`(?i)\b(January|February|March|April|May|June|July|August|September|October|November|December)\s+\d{1,2},\s+\d{4}\b`), "January 2, 2006"},
		{regexp.MustCompile(`(?i)\b(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\.?\s+\d{1,2},\s+\d{4}\b`), "Jan 2, 2006"},
		{regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}\b`), "2006-01-02"},
		{regexp.MustCompile(`\b\d{1,2}/\d{1,2}/\d{4}\b`), "1/2/2006"},
		{regexp.MustCompile(`\b\d{1,2}/\d{1,2}/\d{2}\b`), "1/2/06"},
	}
)

var standardMerchantNormalizer = merchant.NewStandardNormalizer()

// ValidateTotals checks whether line items + tax + shipping - discount reconciles
// with TotalAmount within $0.02 and appends a non-fatal warning if mismatched.
func ValidateTotals(p *ParsedReceipt) {
	if p == nil || !p.TotalAmount.IsPositive() || len(p.LineItems) == 0 {
		return
	}
	sum := decimal.Zero
	for _, item := range p.LineItems {
		sum = sum.Add(item.Amount)
	}
	expected := sum.Add(p.TaxAmount).Add(p.ShippingAmount).Sub(p.DiscountAmount)
	diff := expected.Sub(p.TotalAmount).Abs()
	if diff.GreaterThan(decimal.NewFromFloat(0.02)) {
		p.Warnings = append(p.Warnings, fmt.Sprintf(
			"line items + tax/shipping - discount (%s) differs from total (%s) by %s",
			expected.StringFixed(2), p.TotalAmount.StringFixed(2), diff.StringFixed(2),
		))
	}
}

func normalizeMerchantName(raw string) string {
	cleaned := standardMerchantNormalizer.Clean(strings.TrimSpace(raw))
	if cleaned == "" {
		return strings.TrimSpace(raw)
	}
	return cleaned
}

func parseMoney(s string) (decimal.Decimal, bool) {
	if m := moneyTokenRe.FindAllStringSubmatch(s, -1); len(m) > 0 {
		last := m[len(m)-1][1]
		d, err := decimal.NewFromString(strings.ReplaceAll(last, ",", ""))
		if err == nil {
			return d.Round(2), true
		}
	}
	if m := plainDecimalRe.FindAllStringSubmatch(s, -1); len(m) > 0 {
		last := m[len(m)-1][1]
		d, err := decimal.NewFromString(strings.ReplaceAll(last, ",", ""))
		if err == nil {
			return d.Round(2), true
		}
	}
	// OCR comma-decimal fallback ("TAX 0,74") — only reached when no dot-form
	// amount exists anywhere in the line.
	if m := commaDecimalRe.FindAllStringSubmatch(s, -1); len(m) > 0 {
		last := m[len(m)-1][1]
		if d, err := decimal.NewFromString(strings.ReplaceAll(last, ",", ".")); err == nil {
			return d.Round(2), true
		}
	}
	return decimal.Zero, false
}

// decimalFromToken parses an amount token that may use dots or commas (OCR of
// thermal slips frequently swaps them: "3,27", "1,234.56", "1.234,56"-adjacent
// prints). normalizedDecimalString resolves the ambiguity; anything it cannot
// parse cleanly is rejected rather than guessed.
func decimalFromToken(s string) (decimal.Decimal, bool) {
	d, err := decimal.NewFromString(normalizedDecimalString(strings.TrimSpace(s)))
	if err != nil {
		return decimal.Zero, false
	}
	return d, true
}

func parseReceiptDate(text string) (time.Time, bool) {
	cleaned := strings.ReplaceAll(text, ".", "")
	for _, dp := range datePatterns {
		src := text
		if strings.Contains(dp.layout, "Jan") {
			src = cleaned
		}
		if m := dp.re.FindString(src); m != "" {
			if t, err := time.Parse(dp.layout, strings.TrimSpace(m)); err == nil {
				return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), true
			}
		}
	}
	return time.Time{}, false
}

func htmlToLines(rawHTML string) ([]string, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(rawHTML))
	if err != nil {
		return nil, err
	}
	doc.Find("script, style, noscript, head").Remove()

	var lines []string
	seen := make(map[string]struct{})
	addLine := func(s string) {
		collapsed := strings.Join(strings.Fields(s), " ")
		if collapsed == "" {
			return
		}
		if _, ok := seen[collapsed]; ok {
			return
		}
		seen[collapsed] = struct{}{}
		lines = append(lines, collapsed)
	}

	// Prefer innermost table rows first so label/amount pairs stay on one line.
	doc.Find("tr").Each(func(_ int, tr *goquery.Selection) {
		if tr.Find("tr").Length() > 0 {
			return
		}
		var cells []string
		tr.Find("th, td").Each(func(_ int, cell *goquery.Selection) {
			if cell.Find("table").Length() > 0 {
				return
			}
			txt := strings.Join(strings.Fields(cell.Text()), " ")
			if txt != "" {
				cells = append(cells, txt)
			}
		})
		if len(cells) > 0 {
			addLine(strings.Join(cells, " "))
		}
	})

	doc.Find("p, li, div, h1, h2, h3, h4, span").Each(func(_ int, el *goquery.Selection) {
		if el.Find("p, li, div, table, tr").Length() > 0 {
			return
		}
		addLine(el.Text())
	})

	if len(lines) == 0 {
		for _, ln := range strings.Split(doc.Text(), "\n") {
			addLine(ln)
		}
	}
	return lines, nil
}

func splitTextLines(rawText string) []string {
	var out []string
	for _, ln := range strings.Split(rawText, "\n") {
		collapsed := strings.Join(strings.Fields(ln), " ")
		if collapsed != "" {
			out = append(out, collapsed)
		}
	}
	return out
}

func extractLabeledAmount(lines []string, labels ...string) (decimal.Decimal, bool) {
	for _, lbl := range labels {
		l := strings.ToLower(lbl)
		for _, ln := range lines {
			lower := strings.ToLower(ln)
			if l == "total" && (strings.Contains(lower, "subtotal") || strings.Contains(lower, "sub-total") || strings.Contains(lower, "sub total")) {
				continue
			}
			if l == "tax" && strings.Contains(lower, "before tax") {
				continue
			}
			if strings.Contains(lower, l) {
				if amt, ok := parseMoney(ln); ok {
					return amt, true
				}
			}
		}
	}
	return decimal.Zero, false
}

func isSummaryOrNonItemLine(desc string) bool {
	lower := strings.ToLower(strings.TrimSpace(desc))
	if lower == "" || len(lower) < 2 {
		return true
	}
	ignorePrefixes := []string{
		"subtotal", "sub-total", "sub total",
		"tax", "estimated tax", "sales tax",
		"shipping", "delivery", "freight", "handling",
		"discount", "promotion", "promo", "savings", "coupon", "gift card", "rewards",
		"total", "order total", "grand total", "amount charged", "amount due", "balance",
		"payment", "paid", "change", "cash", "tender", "visa", "mastercard", "amex", "discover",
		"you saved", "tend", "debit", "credit", "ebt", "store credit",
	}
	ignoreContains := []string{
		"subtotal", "sub-total", "sub total",
		"sales tax", "estimated tax",
		"order total", "grand total", "amount charged", "amount due",
		"shipping & handling", "shipping and handling", "delivery fee",
		"redcard", "target circle", "promotion applied", "promo code",
		"gift card", "5% savings", "coupon savings", "your savings", "you saved",
		"tendered", "cash back", "change due", "giftcard",
	}
	for _, p := range ignorePrefixes {
		if strings.HasPrefix(lower, p) || strings.Contains(lower, p+":") {
			return true
		}
	}
	for _, sub := range ignoreContains {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func parseTrailingLineItem(line string) (LineItem, bool) {
	m := trailingPriceRe.FindStringSubmatch(strings.TrimSpace(line))
	if len(m) != 4 {
		return LineItem{}, false
	}
	desc := strings.TrimSpace(m[1])
	desc = strings.TrimRight(desc, ":-–—|•· ")
	if isSummaryOrNonItemLine(desc) || numericOnlyDescRe.MatchString(desc) || descEndsInPriceRe.MatchString(desc) {
		return LineItem{}, false
	}
	qty := 1
	if m[2] != "" {
		if q, err := strconv.Atoi(m[2]); err == nil && q > 0 {
			qty = q
		}
	} else if qm := qtyPrefixRe.FindStringSubmatch(desc); len(qm) == 3 {
		if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 {
			qty = q
			desc = strings.TrimSpace(qm[2])
		}
	}
	amt, ok := decimalFromToken(m[3])
	if !ok || !amt.IsPositive() {
		return LineItem{}, false
	}
	if len(desc) > 255 {
		desc = desc[:255]
	}
	return LineItem{
		Description: desc,
		Amount:      amt.Round(2),
		Quantity:    qty,
	}, true
}
