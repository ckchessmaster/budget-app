package parser

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/shopspring/decimal"
	"golang.org/x/net/html"
)

var (
	amazonOrderIDRe            = regexp.MustCompile(`\b([0-9]{3}-[0-9]{7}-[0-9]{7})\b`)
	amazonStandalonePriceRe    = regexp.MustCompile(`(?i)^\s*\$\s*([0-9]{1,6}(?:,[0-9]{3})*\.[0-9]{2})\s*$`)
	amazonAnyStandaloneMoneyRe = regexp.MustCompile(`(?i)^\s*[-−]?\s*\$\s*([0-9]{1,6}(?:,[0-9]{3})*\.[0-9]{2})\s*$`)
	amazonPriceCellRe          = regexp.MustCompile(`(?i)^\s*(?:price[:\s]*)?\$\s*([0-9]{1,6}(?:,[0-9]{3})*\.[0-9]{2})(?:\s*(?:ea|each))?\s*$`)
	amazonNegativeMoneyRe      = regexp.MustCompile(`^\s*[-−]\s*\$\s*[0-9]`)
	amazonQtyExtractRe         = regexp.MustCompile(`(?i)\b(?:qty|quantity)\s*[:#]?\s*(\d+)\b`)
	amazonMetaLineRe           = regexp.MustCompile(`(?i)^(?:(?:qty|quantity)\s*[:#]?\s*\d+|sold\s+by\s*:?|supplied\s+by\s*:?|condition\s*:?|return\s+(?:window|eligible)|eligible\s+for\s+return|gift\s+options|style\s*:|size\s*:|color\s*:)\b`)
	amazonTrailingMetaRe       = regexp.MustCompile(`(?i)\s+(?:sold\s+by|supplied\s+by|condition)\s*:.*$`)
	amazonTrailingQtyRe        = regexp.MustCompile(`(?i)\s+(?:qty|quantity)\s*[:#]?\s*(\d+)\s*$`)
	amazonActionLinkRe         = regexp.MustCompile(`(?i)^(?:track\s+(?:your\s+)?package|buy\s+it\s+again|view\s+(?:or\s+manage\s+)?order|write\s+a\s+product\s+review|leave\s+(?:seller\s+)?feedback|archive\s+order|return\s+or\s+replace|get\s+product\s+support)$`)
	amazonHeaderSkipRe         = regexp.MustCompile(`(?i)^(?:ordered\s+on|order\s+placed|placed\s+on|order\s+date|shipped\s+on|ship\s+date|arriving\b|estimated\s+delivery|delivery\s+(?:date|estimate)|your\s+package|track\s+(?:your\s+)?package|shipped\s+\d+\s+items?|shipment\s+(?:\d+|details)|view\s+(?:or\s+manage\s+)?order|order\s+(?:details|summary|confirmation)|shipping\s+(?:confirmation|address)|billing\s+address|ship\s+to\b|payment\s+method|paid\s+with|charged\s+to|thank\s+you\s+for|thanks\s+for|hello[,!\s]|hi[,!\s]|amazon\.com|your\s+amazon|need\s+help|customer\s+service|tracking\s+number|items?\s+in\s+this\s+shipment|item\(s\)|https?://)`)
	amazonExtraNonItemRe       = regexp.MustCompile(`(?i)^(?:free\s+shipping|free\s+prime|gift[- ]wrap|import\s+fees|marketplace\s+facilitator|subscribe\s*&\s*save|reward\s+points|amazon\s+points|shipment\s+total|total\s+before\s+tax|estimated\s+total|item\(s\)|items\s+subtotal)`)

	amazonLabeledOrderDateRe   = regexp.MustCompile(`(?i)\b(?:ordered\s+on|order\s+placed(?:\s+on)?|placed\s+on|order\s+date)\s*[:\-]?\s*([^\n;|]{3,48})`)
	amazonLabeledShipDateRe    = regexp.MustCompile(`(?i)\b(?:shipped\s+on|ship\s+date)\s*[:\-]?\s*([^\n;|]{3,48})`)
	amazonLabeledArriveDateRe  = regexp.MustCompile(`(?i)\b(?:arriving(?:\s+on)?|estimated\s+delivery(?:\s+date)?|delivery\s+date)\s*[:\-]?\s*([^\n;|]{3,48})`)
	amazonNoCommaMonthDayYrRe  = regexp.MustCompile(`(?i)\b(January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\s+\d{1,2}\s+\d{4}\b`)
	amazonWeekdayPrefixRe      = regexp.MustCompile(`(?i)^(?:Monday|Tuesday|Wednesday|Thursday|Friday|Saturday|Sunday|Mon|Tue|Wed|Thu|Fri|Sat|Sun),?\s+`)
	amazonMonthDayOnlyRe       = regexp.MustCompile(`(?i)\b((?:January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec)\.?\s+\d{1,2})\b`)
	amazonSeptRe               = regexp.MustCompile(`(?i)\bSept\.?\b`)
	amazonBreakReplacer        = strings.NewReplacer("<br>", "\n", "<br/>", "\n", "<br />", "\n", "<BR>", "\n", "<BR/>", "\n", "<BR />", "\n")
)

func parseAmazon(subject, rawHTML, rawText string) (*ParsedReceipt, error) {
	var htmlRes *ParsedReceipt
	if strings.TrimSpace(rawHTML) != "" {
		if res, err := parseAmazonHTML(subject, rawHTML); err == nil {
			if res.TotalAmount.IsPositive() || len(res.LineItems) > 0 || strings.TrimSpace(rawText) == "" {
				return res, nil
			}
			htmlRes = res
		}
	}
	if strings.TrimSpace(rawText) != "" {
		if res, err := parseAmazonText(subject, rawText); err == nil {
			return res, nil
		}
	}
	if htmlRes != nil {
		return htmlRes, nil
	}
	return nil, ErrNoReceiptData
}

func parseAmazonHTML(subject, rawHTML string) (*ParsedReceipt, error) {
	normalizedHTML := amazonBreakReplacer.Replace(rawHTML)
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(normalizedHTML))
	if err != nil {
		return nil, err
	}
	doc.Find("script, style, noscript, head").Remove()

	res := &ParsedReceipt{
		Merchant:    "Amazon",
		ParseMethod: "html_amazon",
	}

	lines := amazonHTMLLines(doc)
	if len(lines) == 0 {
		lines = splitTextLines(doc.Text())
	}

	fullText := subject + "\n" + strings.Join(lines, "\n")
	if m := amazonOrderIDRe.FindStringSubmatch(fullText); len(m) == 2 {
		res.OrderID = m[1]
	}
	if d, ok := parseAmazonDate(fullText); ok {
		res.OrderDate = d
	}

	// Structured line items via explicit data-testid / order-item / data-item containers.
	doc.Find("[data-testid='order-item'], tr.order-item, tr[data-item]").Each(func(_ int, s *goquery.Selection) {
		titleSel := s.Find("[data-testid='item-title'], .item-title, .description").First()
		priceSel := s.Find("[data-testid='item-price'], .item-price, .price").First()

		var desc, priceText string
		qty := 1

		if titleSel.Length() > 0 {
			desc, qty = cleanAmazonItemTitle(extractSelectionLines(titleSel))
		}
		if priceSel.Length() > 0 {
			priceText = strings.Join(strings.Fields(priceSel.Text()), " ")
		}

		if (desc == "" || priceText == "") && s.Is("tr") {
			if item, ok := extractAmazonItemFromTableRow(s); ok {
				res.LineItems = append(res.LineItems, item)
			}
			return
		}

		if qty == 1 {
			if qm := amazonQtyExtractRe.FindStringSubmatch(s.Text()); len(qm) == 2 {
				if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 {
					qty = q
				}
			}
		}
		if desc == "" || isAmazonNonItemLine(desc) || isAmazonHeaderLine(desc) {
			return
		}
		if amazonNegativeMoneyRe.MatchString(priceText) {
			return
		}
		if amt, ok := parseMoney(priceText); ok && amt.IsPositive() {
			res.LineItems = append(res.LineItems, LineItem{
				Description: truncateString(desc, 255),
				Amount:      amt,
				Quantity:    qty,
			})
		}
	})

	// Fallback to modern Amazon HTML tables where title and price live in adjacent <td>s
	// or nested blocks inside an innermost <tr> without explicit item attributes/classes.
	if len(res.LineItems) == 0 {
		doc.Find("tr").Each(func(_ int, tr *goquery.Selection) {
			if tr.Find("tr").Length() > 0 {
				return
			}
			if tr.Find("th").Length() > 0 && tr.Find("td").Length() == 0 {
				return
			}
			if item, ok := extractAmazonItemFromTableRow(tr); ok {
				res.LineItems = append(res.LineItems, item)
			}
		})
	}

	populateAmazonFromLines(res, lines)
	if !res.TotalAmount.IsPositive() && strings.TrimSpace(subject) != "" {
		if total, ok := extractAmazonTotal(splitTextLines(subject)); ok {
			res.TotalAmount = total
		}
	}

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
	if d, ok := parseAmazonDate(fullText); ok {
		res.OrderDate = d
	}
	lines := splitTextLines(rawText)
	populateAmazonFromLines(res, lines)
	if !res.TotalAmount.IsPositive() && strings.TrimSpace(subject) != "" {
		if total, ok := extractAmazonTotal(splitTextLines(subject)); ok {
			res.TotalAmount = total
		}
	}

	if !res.TotalAmount.IsPositive() && len(res.LineItems) == 0 && res.OrderID == "" {
		return nil, ErrNoReceiptData
	}
	return res, nil
}

func populateAmazonFromLines(res *ParsedReceipt, lines []string) {
	if len(res.LineItems) == 0 {
		for i := 0; i < len(lines); i++ {
			ln := lines[i]
			if isAmazonNonItemLine(ln) || isAmazonHeaderLine(ln) || amazonOrderIDRe.MatchString(ln) {
				continue
			}
			if item, ok := parseAmazonSingleLineItem(ln); ok {
				res.LineItems = append(res.LineItems, item)
				continue
			}
			if item, nextIdx, ok := parseAmazonMultiLineItem(lines, i); ok {
				res.LineItems = append(res.LineItems, item)
				i = nextIdx
			}
		}
	}

	if sub, ok := extractAmazonLabeledAmount(lines, "item(s) subtotal", "items subtotal", "subtotal"); ok {
		res.Subtotal = sub
	}
	if tax, ok := extractAmazonLabeledAmount(lines, "estimated tax to be collected", "estimated tax", "sales tax", "tax"); ok {
		res.TaxAmount = tax
	}
	if ship, ok := extractAmazonLabeledAmount(lines, "shipping & handling", "shipping and handling", "shipping"); ok {
		res.ShippingAmount = ship
	}
	if disc, ok := extractAmazonLabeledAmount(lines, "promotion applied", "your coupon savings", "discount", "gift card"); ok {
		res.DiscountAmount = disc
	}
	if total, ok := extractAmazonTotal(lines); ok {
		res.TotalAmount = total
	}
	if !res.TotalAmount.IsPositive() && len(res.LineItems) > 0 {
		sum := decimal.Zero
		for _, it := range res.LineItems {
			sum = sum.Add(it.Amount)
		}
		res.TotalAmount = sum.Add(res.TaxAmount).Add(res.ShippingAmount).Sub(res.DiscountAmount)
	}
}

func extractAmazonTotal(lines []string) (decimal.Decimal, bool) {
	if total, ok := extractAmazonLabeledAmount(lines, "order total", "grand total", "total for this order", "shipment total", "total charged"); ok {
		return total, true
	}
	if total, ok := extractAmazonLabeledAmount(lines, "total"); ok {
		return total, true
	}
	if total, ok := extractAmazonLabeledAmount(lines, "total before tax"); ok {
		return total, true
	}
	return decimal.Zero, false
}

func extractAmazonLabeledAmount(lines []string, labels ...string) (decimal.Decimal, bool) {
	for _, lbl := range labels {
		l := strings.ToLower(lbl)
		for i, ln := range lines {
			lower := strings.ToLower(ln)
			if l == "total" && (strings.Contains(lower, "subtotal") || strings.Contains(lower, "sub-total") || strings.Contains(lower, "sub total") || strings.Contains(lower, "total before tax")) {
				continue
			}
			if l == "tax" && strings.Contains(lower, "before tax") {
				continue
			}
			if strings.Contains(lower, l) {
				if amt, ok := parseMoney(ln); ok {
					return amt, true
				}
				if i+1 < len(lines) && isCleanAmazonLabelLine(lower, l) {
					if amt, ok := parseStandaloneAnyMoney(lines[i+1]); ok {
						return amt, true
					}
				}
			}
		}
	}
	return decimal.Zero, false
}

func isCleanAmazonLabelLine(lowerLine, label string) bool {
	trimmed := strings.TrimSpace(strings.TrimRight(lowerLine, ": -"))
	return trimmed == label || strings.HasPrefix(trimmed, label+" (")
}

func parseAmazonSingleLineItem(line string) (LineItem, bool) {
	item, ok := parseTrailingLineItem(line)
	if !ok {
		return LineItem{}, false
	}
	desc := amazonTrailingMetaRe.ReplaceAllString(item.Description, "")
	if qm := amazonTrailingQtyRe.FindStringSubmatch(desc); len(qm) == 2 {
		if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 && item.Quantity == 1 {
			item.Quantity = q
		}
		desc = amazonTrailingQtyRe.ReplaceAllString(desc, "")
	}
	desc = strings.TrimSpace(strings.TrimRight(desc, ":-–—|•· "))
	if desc == "" || isAmazonNonItemLine(desc) || isAmazonHeaderLine(desc) || amazonOrderIDRe.MatchString(desc) {
		return LineItem{}, false
	}
	item.Description = truncateString(desc, 255)
	return item, true
}

func parseAmazonMultiLineItem(lines []string, start int) (LineItem, int, bool) {
	title := strings.TrimSpace(lines[start])
	if len(title) < 2 || len(title) > 300 {
		return LineItem{}, start, false
	}
	if strings.Contains(title, "$") {
		return LineItem{}, start, false
	}
	if amazonMetaLineRe.MatchString(title) || amazonActionLinkRe.MatchString(title) {
		return LineItem{}, start, false
	}
	if isAmazonNonItemLine(title) || isAmazonHeaderLine(title) || amazonOrderIDRe.MatchString(title) {
		return LineItem{}, start, false
	}
	if isPureAmazonDateLine(title) {
		return LineItem{}, start, false
	}

	qty := 1
	if qm := qtyPrefixRe.FindStringSubmatch(title); len(qm) == 3 {
		if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 {
			qty = q
			title = strings.TrimSpace(qm[2])
		}
	}

	metaCount := 0
	for j := start + 1; j < len(lines) && metaCount <= 3; j++ {
		cand := strings.TrimSpace(lines[j])
		if cand == "" {
			continue
		}
		if amt, ok := parseStandalonePositivePrice(cand); ok {
			return LineItem{
				Description: truncateString(title, 255),
				Amount:      amt,
				Quantity:    qty,
			}, j, true
		}
		if isAmazonNonItemLine(cand) || isAmazonHeaderLine(cand) || amazonOrderIDRe.MatchString(cand) || amazonNegativeMoneyRe.MatchString(cand) {
			return LineItem{}, start, false
		}
		if amazonMetaLineRe.MatchString(cand) {
			if qm := amazonQtyExtractRe.FindStringSubmatch(cand); len(qm) == 2 {
				if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 {
					qty = q
				}
			}
			metaCount++
			continue
		}
		return LineItem{}, start, false
	}
	return LineItem{}, start, false
}

type amazonCellData struct {
	collapsed string
	lines     []string
}

func extractAmazonItemFromTableRow(tr *goquery.Selection) (LineItem, bool) {
	var cells []amazonCellData
	tr.Find("td").Each(func(_ int, td *goquery.Selection) {
		if td.Find("table").Length() > 0 {
			return
		}
		cellLines := extractSelectionLines(td)
		if len(cellLines) == 0 {
			return
		}
		cells = append(cells, amazonCellData{
			collapsed: strings.Join(cellLines, " "),
			lines:     cellLines,
		})
	})

	if len(cells) < 2 {
		return LineItem{}, false
	}

	priceIdx := -1
	var priceAmt decimal.Decimal
	for i := len(cells) - 1; i >= 0; i-- {
		if amt, ok := parseAmazonCellPrice(cells[i]); ok {
			priceIdx = i
			priceAmt = amt
			break
		}
	}
	if priceIdx <= 0 || !priceAmt.IsPositive() {
		return LineItem{}, false
	}

	for i := 0; i < priceIdx; i++ {
		if isAmazonNonItemLine(cells[i].collapsed) || isAmazonHeaderLine(cells[i].collapsed) {
			return LineItem{}, false
		}
	}

	var desc string
	qty := 1
	for i := 0; i < len(cells); i++ {
		if i == priceIdx {
			continue
		}
		for _, ln := range cells[i].lines {
			if amazonMetaLineRe.MatchString(ln) {
				if qm := amazonQtyExtractRe.FindStringSubmatch(ln); len(qm) == 2 {
					if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 {
						qty = q
					}
				}
				continue
			}
			if amazonActionLinkRe.MatchString(ln) || strings.HasPrefix(strings.ToLower(ln), "http") {
				continue
			}
			if desc == "" && i < priceIdx {
				cleaned, extractedQty := cleanAmazonItemTitle([]string{ln})
				if extractedQty > 1 && qty == 1 {
					qty = extractedQty
				}
				if cleaned != "" && !isAmazonNonItemLine(cleaned) && !isAmazonHeaderLine(cleaned) && !amazonOrderIDRe.MatchString(cleaned) && !isPureAmazonDateLine(cleaned) {
					if _, isPrice := parseStandaloneAnyMoney(cleaned); !isPrice {
						desc = cleaned
					}
				}
			}
		}
	}

	if desc == "" || isAmazonNonItemLine(desc) || isAmazonHeaderLine(desc) {
		return LineItem{}, false
	}

	return LineItem{
		Description: truncateString(desc, 255),
		Amount:      priceAmt.Round(2),
		Quantity:    qty,
	}, true
}

func parseAmazonCellPrice(cell amazonCellData) (decimal.Decimal, bool) {
	if amazonNegativeMoneyRe.MatchString(cell.collapsed) {
		return decimal.Zero, false
	}
	if m := amazonPriceCellRe.FindStringSubmatch(cell.collapsed); len(m) == 2 {
		amt, err := decimal.NewFromString(strings.ReplaceAll(m[1], ",", ""))
		if err == nil && amt.IsPositive() {
			return amt.Round(2), true
		}
	}
	if len(cell.lines) > 0 && len(cell.lines) <= 2 {
		if amt, ok := parseStandalonePositivePrice(cell.lines[0]); ok {
			return amt, true
		}
	}
	return decimal.Zero, false
}

func cleanAmazonItemTitle(lines []string) (string, int) {
	qty := 1
	var title string
	for _, ln := range lines {
		if amazonMetaLineRe.MatchString(ln) {
			if qm := amazonQtyExtractRe.FindStringSubmatch(ln); len(qm) == 2 {
				if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 {
					qty = q
				}
			}
			continue
		}
		if amazonActionLinkRe.MatchString(ln) {
			continue
		}
		if title == "" {
			title = ln
		}
	}
	if title == "" {
		return "", qty
	}
	title = amazonTrailingMetaRe.ReplaceAllString(title, "")
	if qm := amazonTrailingQtyRe.FindStringSubmatch(title); len(qm) == 2 {
		if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 && qty == 1 {
			qty = q
		}
		title = amazonTrailingQtyRe.ReplaceAllString(title, "")
	}
	if qm := qtyPrefixRe.FindStringSubmatch(title); len(qm) == 3 {
		if q, err := strconv.Atoi(qm[1]); err == nil && q > 0 && qty == 1 {
			qty = q
			title = strings.TrimSpace(qm[2])
		}
	}
	return strings.TrimSpace(strings.TrimRight(title, ":-–—|•· ")), qty
}

func parseStandalonePositivePrice(s string) (decimal.Decimal, bool) {
	m := amazonStandalonePriceRe.FindStringSubmatch(strings.TrimSpace(s))
	if len(m) != 2 {
		return decimal.Zero, false
	}
	amt, err := decimal.NewFromString(strings.ReplaceAll(m[1], ",", ""))
	if err != nil || !amt.IsPositive() {
		return decimal.Zero, false
	}
	return amt.Round(2), true
}

func parseStandaloneAnyMoney(s string) (decimal.Decimal, bool) {
	m := amazonAnyStandaloneMoneyRe.FindStringSubmatch(strings.TrimSpace(s))
	if len(m) != 2 {
		return decimal.Zero, false
	}
	amt, err := decimal.NewFromString(strings.ReplaceAll(m[1], ",", ""))
	if err != nil {
		return decimal.Zero, false
	}
	return amt.Round(2), true
}

func isAmazonNonItemLine(s string) bool {
	if isSummaryOrNonItemLine(s) {
		return true
	}
	return amazonExtraNonItemRe.MatchString(strings.TrimSpace(s))
}

func isAmazonHeaderLine(s string) bool {
	trimmed := strings.TrimSpace(s)
	return amazonHeaderSkipRe.MatchString(trimmed) || amazonActionLinkRe.MatchString(trimmed)
}

func isPureAmazonDateLine(s string) bool {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) > 40 {
		return false
	}
	stripped := amazonWeekdayPrefixRe.ReplaceAllString(trimmed, "")
	if _, ok := parseAmazonDateSlice(stripped, false); ok {
		// Check whether the line is mostly just the date (no extra product words).
		withoutDate := amazonNoCommaMonthDayYrRe.ReplaceAllString(stripped, "")
		for _, dp := range datePatterns {
			withoutDate = dp.re.ReplaceAllString(withoutDate, "")
		}
		withoutDate = amazonMonthDayOnlyRe.ReplaceAllString(withoutDate, "")
		withoutDate = strings.Trim(withoutDate, " ,.-:/")
		return withoutDate == ""
	}
	return false
}

func parseAmazonDate(text string) (time.Time, bool) {
	for _, re := range []*regexp.Regexp{amazonLabeledOrderDateRe, amazonLabeledShipDateRe, amazonLabeledArriveDateRe} {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			if len(m) == 2 {
				if d, ok := parseAmazonDateSlice(m[1], true); ok {
					return d, true
				}
			}
		}
	}
	return parseAmazonDateSlice(text, false)
}

func parseAmazonDateSlice(raw string, allowMonthDayOnly bool) (time.Time, bool) {
	collapsed := strings.Join(strings.Fields(raw), " ")
	normalized := amazonSeptRe.ReplaceAllString(collapsed, "Sep")
	if d, ok := parseReceiptDate(normalized); ok {
		return d, true
	}
	if m := amazonNoCommaMonthDayYrRe.FindString(normalized); m != "" {
		for _, layout := range []string{"January 2 2006", "Jan 2 2006"} {
			if t, err := time.Parse(layout, strings.TrimSpace(m)); err == nil {
				return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC), true
			}
		}
	}
	if allowMonthDayOnly {
		stripped := amazonWeekdayPrefixRe.ReplaceAllString(normalized, "")
		if m := amazonMonthDayOnlyRe.FindStringSubmatch(stripped); len(m) == 2 {
			if d, ok := resolveMonthDayDate(m[1], time.Now().UTC()); ok {
				return d, true
			}
		}
	}
	return time.Time{}, false
}

func amazonHTMLLines(doc *goquery.Document) []string {
	var lines []string
	emitText := func(raw string) {
		for _, part := range strings.Split(raw, "\n") {
			collapsed := strings.Join(strings.Fields(part), " ")
			if collapsed != "" {
				lines = append(lines, collapsed)
			}
		}
	}

	root := doc.Find("body")
	if root.Length() == 0 {
		root = doc.Selection
	}

	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			emitText(n.Data)
		case html.ElementNode:
			tag := strings.ToLower(n.Data)
			switch tag {
			case "script", "style", "noscript", "head":
				return
			case "br":
				return
			case "tr":
				if !hasDescendantTag(n, "tr") {
					sel := &goquery.Selection{Nodes: []*html.Node{n}}
					var cellTexts []string
					multiLine := false
					sel.Find("th, td").Each(func(_ int, cell *goquery.Selection) {
						if cell.Find("table").Length() > 0 {
							return
						}
						cl := extractSelectionLines(cell)
						if len(cl) == 0 {
							return
						}
						if len(cl) > 1 {
							multiLine = true
						}
						cellTexts = append(cellTexts, cl...)
					})
					if !multiLine && len(cellTexts) > 0 {
						lines = append(lines, strings.Join(cellTexts, " "))
						return
					}
					if multiLine && len(cellTexts) > 0 {
						lines = append(lines, cellTexts...)
						return
					}
				}
			}

			if isAmazonBlockTag(tag) && !hasDescendantBlockTag(n) {
				emitText(extractNodeTextWithBreaks(n))
				return
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		default:
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
	}

	for _, n := range root.Nodes {
		walk(n)
	}
	return lines
}

func extractSelectionLines(sel *goquery.Selection) []string {
	var lines []string
	emit := func(raw string) {
		for _, part := range strings.Split(raw, "\n") {
			collapsed := strings.Join(strings.Fields(part), " ")
			if collapsed != "" {
				lines = append(lines, collapsed)
			}
		}
	}

	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		switch n.Type {
		case html.TextNode:
			emit(n.Data)
		case html.ElementNode:
			tag := strings.ToLower(n.Data)
			if tag == "script" || tag == "style" || tag == "noscript" {
				return
			}
			if tag == "br" {
				return
			}
			if isAmazonBlockTag(tag) && !hasDescendantBlockTag(n) {
				emit(extractNodeTextWithBreaks(n))
				return
			}
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
	}
	for _, n := range sel.Nodes {
		walk(n)
	}
	return lines
}

func extractNodeTextWithBreaks(n *html.Node) string {
	var b strings.Builder
	var walk func(cur *html.Node)
	walk = func(cur *html.Node) {
		switch cur.Type {
		case html.TextNode:
			b.WriteString(cur.Data)
		case html.ElementNode:
			tag := strings.ToLower(cur.Data)
			if tag == "script" || tag == "style" || tag == "noscript" {
				return
			}
			if tag == "br" {
				b.WriteByte('\n')
				return
			}
			for c := cur.FirstChild; c != nil; c = c.NextSibling {
				walk(c)
			}
		}
	}
	walk(n)
	return b.String()
}

func hasDescendantTag(n *html.Node, target string) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			if strings.EqualFold(c.Data, target) || hasDescendantTag(c, target) {
				return true
			}
		}
	}
	return false
}

func hasDescendantBlockTag(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			tag := strings.ToLower(c.Data)
			if isAmazonBlockTag(tag) || hasDescendantBlockTag(c) {
				return true
			}
		}
	}
	return false
}

func isAmazonBlockTag(tag string) bool {
	switch tag {
	case "table", "thead", "tbody", "tfoot", "tr", "td", "th",
		"p", "div", "li", "ul", "ol", "h1", "h2", "h3", "h4", "h5", "h6",
		"section", "article", "header", "footer", "blockquote", "pre":
		return true
	default:
		return false
	}
}
