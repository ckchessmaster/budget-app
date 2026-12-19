package parser

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/shopspring/decimal"
)

var (
	walmartOrderIDRe = regexp.MustCompile(`(?i)order\s*(?:#|number|id)?\s*[:#]?\s*([0-9]{7,}(?:-[0-9]{4,})?)`)
	// walmartThermalRe matches the register header every Walmart thermal receipt
	// prints ("ST# 20 OP# 00123 TE# 045 TR# 67890") or its transaction certificate
	// ("TC# 0012 3456 7890"), so a photo of the slip still routes here when the
	// store logo was cropped out of the frame.
	walmartThermalRe = regexp.MustCompile(`(?i)\bST#\s*\d+\b[\s\S]*?\bOP#\s*\d+|\bTC#\s*[0-9][0-9\s]{5,}`)
	// walmartTCRe pulls the TC# certificate number used as the OrderID on thermal
	// slips. The capture is space-only so it cannot swallow digits from the next line.
	walmartTCRe = regexp.MustCompile(`(?i)\bTC#\s*[:#]?\s*([0-9][0-9 ]{5,})`)
	// weightedItemRe matches the weighed-produce line(s) a Walmart register prints:
	//   "1.24 LB @ 0.58/LB   0.72 N"          (legacy weight @ unit-price/LB form)
	//   "3.38 lb. @ 1.00 lb. / 0.50  1.69 N"  (current markdown form: weight @ was
	//                                          price lb. / now price, then line total)
	// and their OCR'd variants with comma decimals ("3,38", "1,69"). The anchored
	// trailing capture takes the LAST two-decimal amount on the line — the line
	// total — no matter how many unit-price tokens sit between "@" and it.
	weightedItemRe = regexp.MustCompile(`(?i)^[0-9]+(?:[.,][0-9]{1,3})?\s*(?:lb|oz|ct|ea)\b\.?\s*@.*?([0-9]+(?:[.,][0-9]{3})*(?:[.,][0-9]{2}))\s*[a-zA-Z]?\s*$`)
	// bareUPCRe is a line (or description fragment) that is nothing but a UPC/EAN.
	bareUPCRe = regexp.MustCompile(`^0?[0-9]{8,14}$`)
	// upcTokenRe strips embedded UPCs out of an item description.
	upcTokenRe = regexp.MustCompile(`\b0?[0-9]{9,13}\b`)
	// trailingFlagRe strips the single-letter food/tax flags ("N", "F", "X", "T")
	// that thermal printers emit and that survive UPC removal on item descriptions
	// ("BANAMAS 86211211011 F" → "BANAMAS").
	trailingFlagRe = regexp.MustCompile(`\s+[FNXTfxtn]\s*$`)
	// tenderLineRe matches a payment line ending in its amount ("DEBIT TEND 15.00",
	// "GIFT CARD 10.00", "VISA *1234 15,00").
	tenderLineRe = regexp.MustCompile(`(?i)^(.{2,48}?)\s+\$?\s*([0-9]{1,6}(?:[.,][0-9]{3})*(?:[.,][0-9]{2}))\s*$`)
)

// tenderKeywordGroups classifies a tender line into gift-card/store-credit money
// versus money that actually hit a bank account or card network. Cash is neither:
// a cash-and-gift split leaves the printed total alone.
var (
	giftTenderKeywords = []string{"gift card", "giftcard", "store credit", "ebt"}
	cardTenderKeywords = []string{"debit", "credit", "visa", "mastercard", "amex", "american express", "discover"}
)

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
	if m := walmartTCRe.FindStringSubmatch(fullText); len(m) == 2 {
		res.OrderID = strings.Join(strings.Fields(m[1]), "")
	} else if m := walmartOrderIDRe.FindStringSubmatch(fullText); len(m) == 2 {
		res.OrderID = m[1]
	}
	if d, ok := parseReceiptDate(fullText); ok {
		res.OrderDate = d
	}

	res.LineItems = extractWalmartLineItems(lines)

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

	// Split tender (gift card / store credit + card): the printed TOTAL includes
	// the gift-card portion, but only the card portion is what the bank or card
	// network will ever charge. Re-basing TotalAmount on the card tender and
	// recording the gift portion as a discount is what lets transaction
	// auto-matching and the proportional split in the UI work on these receipts.
	if gift, card, ok := extractSplitTender(lines); ok {
		res.TotalAmount = card
		res.DiscountAmount = res.DiscountAmount.Add(gift)
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"split tender detected: %s gift card/store credit applied, %s charged to card",
			gift.StringFixed(2), card.StringFixed(2),
		))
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

// thermalSectionBreakRe marks the line where itemization ends and money talk begins.
var thermalSectionBreakRe = regexp.MustCompile(`(?i)^(sub[-\s]?total|grand\s+total|total|amount\s+due|amount\s+charged|tender|change|cash\s+back|balance)`)

// extractWalmartLineItems pulls item lines from a receipt, thermal or email-shaped.
//
// Thermal slips need three behaviors the plain trailing-price parser does not have:
// itemization stops at the SUBTOTAL/TOTAL block, bare UPC lines are skipped instead
// of becoming items, and the second line of a weighed item ("1.24 LB @ 0.58/LB
// 0.72 N") attaches to the product name printed above it.
func extractWalmartLineItems(lines []string) []LineItem {
	var items []LineItem
	var pendingDesc string

	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			continue
		}
		if thermalSectionBreakRe.MatchString(trimmed) {
			break
		}

		if m := weightedItemRe.FindStringSubmatch(trimmed); len(m) == 2 {
			amt, ok := decimalFromToken(m[1])
			if !ok || !amt.IsPositive() {
				continue
			}
			desc := pendingDesc
			if desc == "" {
				desc = "Weighed Item"
			}
			items = append(items, LineItem{Description: truncateDesc(desc), Amount: amt.Round(2), Quantity: 1})
			pendingDesc = ""
			continue
		}

		if item, ok := parseTrailingLineItem(trimmed); ok {
			desc := strings.TrimSpace(upcTokenRe.ReplaceAllString(item.Description, ""))
			desc = strings.TrimSpace(trailingFlagRe.ReplaceAllString(desc, ""))
			item.Description = truncateDesc(desc)
			if item.Description == "" {
				pendingDesc = ""
				continue
			}
			items = append(items, item)
			pendingDesc = ""
			continue
		}

		// Non-item line: a bare UPC is noise to drop (it usually sits between the
		// product name and the weighed-item line, so it must not clear the
		// pending description); anything else is the best available description
		// for a following weighed-item line. Header and address lines get
		// overwritten by the product name before it matters.
		if bareUPCRe.MatchString(strings.ReplaceAll(trimmed, " ", "")) {
			continue
		}
		if !isSummaryOrNonItemLine(trimmed) && len(trimmed) <= 64 && !strings.Contains(trimmed, "@") {
			// Strip a trailing food/tax flag now: the UPC on this line often sits
			// between the product name and the flag ("BANAMAS 86211211011 F").
			pendingDesc = strings.TrimSpace(trailingFlagRe.ReplaceAllString(
				strings.TrimSpace(upcTokenRe.ReplaceAllString(trimmed, "")), ""))
		}
	}
	return items
}

// extractSplitTender totals gift-card/store-credit tenders and card tenders found
// on a receipt. ok is true only when both kinds are present — a single tender
// (even a card-only one) is the normal case and must not rewrite anything.
func extractSplitTender(lines []string) (gift, card decimal.Decimal, ok bool) {
	gift = decimal.Zero
	card = decimal.Zero
	for _, ln := range lines {
		m := tenderLineRe.FindStringSubmatch(strings.TrimSpace(ln))
		if len(m) != 3 {
			continue
		}
		lower := strings.ToLower(m[1])
		amt, ok := decimalFromToken(m[2])
		if !ok || !amt.IsPositive() {
			continue
		}
		isGift := false
		for _, kw := range giftTenderKeywords {
			if strings.Contains(lower, kw) {
				isGift = true
				break
			}
		}
		if isGift {
			gift = gift.Add(amt)
			continue
		}
		isCard := false
		for _, kw := range cardTenderKeywords {
			if strings.Contains(lower, kw) {
				isCard = true
				break
			}
		}
		if isCard {
			card = card.Add(amt)
		}
	}
	return gift, card, gift.IsPositive() && card.IsPositive()
}

func truncateDesc(desc string) string {
	if len(desc) > 255 {
		return desc[:255]
	}
	return desc
}
