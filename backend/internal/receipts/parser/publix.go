package parser

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/PuerkitoBio/goquery"
	"github.com/shopspring/decimal"
)

var (
	publixBarcodeRe     = regexp.MustCompile(`\b(\d{4}[A-Z]{2,5}\d{5,10})\b`)
	publixItemLineRe    = regexp.MustCompile(`^(.+?)\s+([-−])?\s*\$?\s*([0-9]{1,5}(?:,[0-9]{3})*\.[0-9]{2})(?:\s+[FTN]{1,2})?\s*$`)
	publixQtyDealRe     = regexp.MustCompile(`(?i)^(\d+)\s*@\s*.*?\$?\s*([0-9]{1,5}(?:,[0-9]{3})*\.[0-9]{2})(?:\s+[FTN]{1,2})?\s*$`)
	publixYouSavedRe    = regexp.MustCompile(`(?i)^you\s+saved\b`)
	publixPromotionRe   = regexp.MustCompile(`(?i)^(?:promotion|promo|digital\s+coupon|coupon|manufacturer\s+coupon)\b`)
	publixSummaryStopRe = regexp.MustCompile(`(?i)^(?:order\s+total|subtotal|sub-total|sales\s+tax|grand\s+total|credit\s+payment|debit\s+payment|balance\s+due)\b`)
	publixHeaderSkipRe  = regexp.MustCompile(`(?i)(?:^publix\.?$|^store\s+manager\b|\b\d{3}-\d{3}-\d{4}\b|,\s*[A-Z]{2}\s+\d{5}\b|^\d+\s+.*(?:road|rd|street|st|ave|avenue|blvd|boulevard|dr|drive|suite|ste)\b)`)
	publixBreakReplacer = strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n", "<BR>", "\n", "<BR/>", "\n", "<BR />", "\n")
)

func parsePublix(subject, rawHTML, rawText string) (*ParsedReceipt, error) {
	var lines []string
	method := "text_publix"
	if strings.TrimSpace(rawHTML) != "" {
		if htmlLines := publixHTMLLines(rawHTML); len(htmlLines) > 0 {
			lines = htmlLines
			method = "html_publix"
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
		Merchant:    "Publix",
		ParseMethod: method,
	}

	if m := genericOrderIDRe.FindStringSubmatch(fullText); len(m) == 2 {
		res.OrderID = m[1]
	} else if bm := publixBarcodeRe.FindStringSubmatch(fullText); len(bm) == 2 {
		res.OrderID = bm[1]
	}
	if d, ok := parseReceiptDate(fullText); ok {
		res.OrderDate = d
	}

	populatePublixLines(res, lines)

	// In Publix receipts, "Order Total" is the pre-tax subtotal and "Grand Total" is total paid.
	if sub, ok := extractLabeledAmount(lines, "order total", "subtotal", "sub-total"); ok {
		res.Subtotal = sub
	}
	if tax, ok := extractLabeledAmount(lines, "sales tax", "tax"); ok {
		res.TaxAmount = tax
	}
	if total, ok := extractLabeledAmount(lines, "grand total", "credit payment", "debit payment", "amount charged", "total"); ok {
		res.TotalAmount = total
	}
	if !res.TotalAmount.IsPositive() {
		if res.Subtotal.IsPositive() {
			res.TotalAmount = res.Subtotal.Add(res.TaxAmount)
		} else if len(res.LineItems) > 0 {
			sum := decimal.Zero
			for _, it := range res.LineItems {
				sum = sum.Add(it.Amount)
			}
			res.TotalAmount = sum.Add(res.TaxAmount).Sub(res.DiscountAmount)
		}
	}

	if !res.TotalAmount.IsPositive() && len(res.LineItems) == 0 {
		return nil, ErrNoReceiptData
	}
	return res, nil
}

func publixHTMLLines(rawHTML string) []string {
	normalized := publixBreakReplacer.Replace(rawHTML)
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(normalized))
	if err != nil {
		return nil
	}
	doc.Find("script, style, noscript, head").Remove()

	var lines []string
	addSplitLines := func(raw string) {
		for _, part := range strings.Split(raw, "\n") {
			collapsed := strings.Join(strings.Fields(part), " ")
			if collapsed != "" {
				lines = append(lines, collapsed)
			}
		}
	}

	if doc.Find("pre").Length() > 0 {
		doc.Find("pre").Each(func(_ int, pre *goquery.Selection) {
			addSplitLines(pre.Text())
		})
	}
	if len(lines) > 0 {
		return lines
	}

	// Preserve duplicate identical item lines (e.g. multiple BOGO items in separate <tr>/<div> blocks).
	doc.Find("tr, p, li, div, h1, h2, h3, h4").Each(func(_ int, el *goquery.Selection) {
		if el.Is("tr") {
			if el.Find("tr").Length() > 0 {
				return
			}
			var cells []string
			el.Find("th, td").Each(func(_ int, cell *goquery.Selection) {
				if cell.Find("table").Length() > 0 {
					return
				}
				txt := strings.Join(strings.Fields(cell.Text()), " ")
				if txt != "" {
					cells = append(cells, txt)
				}
			})
			if len(cells) > 0 {
				lines = append(lines, strings.Join(cells, " "))
			}
			return
		}
		if el.Find("tr, table, p, li, div").Length() > 0 {
			return
		}
		addSplitLines(el.Text())
	})
	if len(lines) > 0 {
		return lines
	}
	addSplitLines(doc.Text())
	return lines
}

func populatePublixLines(res *ParsedReceipt, lines []string) {
	pendingDesc := ""
	inSummary := false

	for _, rawLn := range lines {
		ln := strings.TrimSpace(rawLn)
		if ln == "" {
			continue
		}
		if publixSummaryStopRe.MatchString(ln) {
			inSummary = true
			pendingDesc = ""
			continue
		}
		if inSummary {
			continue
		}
		if publixYouSavedRe.MatchString(ln) {
			pendingDesc = ""
			continue
		}
		if publixBarcodeRe.MatchString(ln) || publixHeaderSkipRe.MatchString(ln) {
			pendingDesc = ""
			continue
		}

		// Handle multi-buy / weighted deal row preceded by item description (e.g. "ORGANIC THYME" + "1 @ 3 FOR 5.00 1.67 F").
		if qm := publixQtyDealRe.FindStringSubmatch(ln); len(qm) == 3 {
			amt, err := decimal.NewFromString(strings.ReplaceAll(qm[2], ",", ""))
			qty, qErr := strconv.Atoi(qm[1])
			if qErr != nil || qty <= 0 {
				qty = 1
			}
			if err == nil && amt.IsPositive() {
				desc := pendingDesc
				if desc == "" {
					desc = "Publix Item"
				}
				res.LineItems = append(res.LineItems, LineItem{
					Description: truncateString(desc, 255),
					Amount:      amt.Round(2),
					Quantity:    qty,
				})
			}
			pendingDesc = ""
			continue
		}

		if m := publixItemLineRe.FindStringSubmatch(ln); len(m) == 4 {
			desc := strings.TrimSpace(strings.TrimRight(m[1], ":-–—|•· "))
			isNeg := m[2] != ""
			amt, err := decimal.NewFromString(strings.ReplaceAll(m[3], ",", ""))
			if err == nil && amt.IsPositive() {
				amt = amt.Round(2)
				if publixPromotionRe.MatchString(desc) {
					applyPublixPromotion(res, amt)
					pendingDesc = ""
					continue
				}
				if !isNeg && !isSummaryOrNonItemLine(desc) {
					res.LineItems = append(res.LineItems, LineItem{
						Description: truncateString(desc, 255),
						Amount:      amt,
						Quantity:    1,
					})
					pendingDesc = ""
					continue
				}
			}
		}

		// Track plain description line (e.g. "ORGANIC THYME", "SIS SCHU ROLL") if it doesn't look like store address/metadata.
		if !strings.ContainsAny(ln, "$") && len(ln) >= 2 && len(ln) <= 64 {
			pendingDesc = ln
		} else {
			pendingDesc = ""
		}
	}
}

// applyPublixPromotion attributes BOGO / item-level promotion lines (e.g. "Promotion -3.49 F")
// back onto the matching preceding item so per-item net prices reconcile without distorting unrelated items.
func applyPublixPromotion(res *ParsedReceipt, promoAmt decimal.Decimal) {
	n := len(res.LineItems)
	if n > 0 {
		// Check last two items for exact BOGO unit match first (e.g. Item 3.49, Item 3.49, Promotion -3.49).
		for i := n - 1; i >= 0 && i >= n-2; i-- {
			if res.LineItems[i].Amount.Equal(promoAmt) {
				if i-1 >= 0 && res.LineItems[i-1].Description == res.LineItems[i].Description {
					res.LineItems[i-1].Quantity += res.LineItems[i].Quantity
				}
				res.LineItems = append(res.LineItems[:i], res.LineItems[i+1:]...)
				return
			}
		}
		if res.LineItems[n-1].Amount.GreaterThan(promoAmt) {
			res.LineItems[n-1].Amount = res.LineItems[n-1].Amount.Sub(promoAmt).Round(2)
			return
		}
	}
	res.DiscountAmount = res.DiscountAmount.Add(promoAmt)
}
