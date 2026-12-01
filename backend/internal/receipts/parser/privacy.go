package parser

import (
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

var (
	monthDayPrefixRe = regexp.MustCompile(`(?i)^((?:January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Sept|Oct|Nov|Dec)\.?\s+\d{1,2}(?:,\s*\d{4})?)\s+(.+)$`)
	monthDayOnlyRe   = regexp.MustCompile(`(?i)^(January|February|March|April|May|June|July|August|September|October|November|December|Jan|Feb|Mar|Apr|Jun|Jul|Aug|Sep|Sept|Oct|Nov|Dec)\.?\s+(\d{1,2})$`)
	cardNicknameRe   = regexp.MustCompile(`(?i)^.+?(?:•{2,}|\*{2,}|x{2,}|·{2,})\s*\d{4}\s*$`)
	privacySignAmtRe = regexp.MustCompile(`(?i)^(.+?)\s+([-−])?\s*\$\s*([0-9]{1,6}(?:,[0-9]{3})*\.[0-9]{2})\s*$`)
)

func parsePrivacy(subject, rawHTML, rawText string) (*ParsedReceipt, error) {
	var lines []string
	method := "text_privacy"
	if strings.TrimSpace(rawHTML) != "" {
		if htmlLines, err := htmlToLines(rawHTML); err == nil && len(htmlLines) > 0 {
			lines = htmlLines
			method = "html_privacy"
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
		Merchant:    "Privacy.com",
		ParseMethod: method,
	}

	if d, ok := parseReceiptDate(fullText); ok {
		res.OrderDate = d
	}

	if total, ok := extractLabeledAmount(lines, "amount paid to privacy.com", "total paid", "amount charged", "total"); ok {
		res.TotalAmount = total
	}

	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		lower := strings.ToLower(trimmed)

		// Stop/skip summary & footer prose sections.
		if strings.HasPrefix(lower, "what does this mean") ||
			strings.HasPrefix(lower, "we just processed") ||
			strings.HasPrefix(lower, "we process these") ||
			strings.HasPrefix(lower, "lithic, inc") ||
			strings.HasPrefix(lower, "amount paid") {
			continue
		}

		// Capture standalone card label + last-4 subtitle right underneath the merchant line (e.g. "SimpleFIN••••5071").
		if len(res.LineItems) > 0 && !strings.Contains(trimmed, "$") && cardNicknameRe.MatchString(trimmed) {
			last := &res.LineItems[len(res.LineItems)-1]
			if !strings.Contains(last.Description, trimmed) {
				last.Description = truncateString(last.Description+" ("+trimmed+")", 255)
			}
			continue
		}

		if item, itemDate, isRefund, ok := parsePrivacyTransactionLine(trimmed, time.Now().UTC()); ok {
			if res.OrderDate.IsZero() && !itemDate.IsZero() {
				res.OrderDate = itemDate
			}
			if isRefund {
				res.DiscountAmount = res.DiscountAmount.Add(item.Amount)
			} else {
				res.LineItems = append(res.LineItems, item)
			}
		}
	}

	if !res.TotalAmount.IsPositive() && len(res.LineItems) > 0 {
		sum := decimal.Zero
		for _, it := range res.LineItems {
			sum = sum.Add(it.Amount)
		}
		res.TotalAmount = sum.Sub(res.DiscountAmount)
	}

	if !res.TotalAmount.IsPositive() && len(res.LineItems) == 0 {
		return nil, ErrNoReceiptData
	}
	return res, nil
}

func parsePrivacyTransactionLine(line string, refNow time.Time) (LineItem, time.Time, bool, bool) {
	m := privacySignAmtRe.FindStringSubmatch(line)
	if len(m) != 4 {
		return LineItem{}, time.Time{}, false, false
	}
	left := strings.TrimSpace(m[1])
	isNegative := m[2] != ""
	amt, err := decimal.NewFromString(strings.ReplaceAll(m[3], ",", ""))
	if err != nil || !amt.IsPositive() {
		return LineItem{}, time.Time{}, false, false
	}

	var parsedDate time.Time
	desc := left
	if dm := monthDayPrefixRe.FindStringSubmatch(left); len(dm) == 3 {
		if d, ok := resolveMonthDayDate(dm[1], refNow); ok {
			parsedDate = d
		}
		desc = strings.TrimSpace(dm[2])
	}

	desc = strings.TrimRight(desc, ":-–—|•· ")
	if isSummaryOrNonItemLine(desc) {
		return LineItem{}, time.Time{}, false, false
	}

	return LineItem{
		Description: truncateString(desc, 255),
		Amount:      amt.Round(2),
		Quantity:    1,
	}, parsedDate, isNegative, true
}

func resolveMonthDayDate(raw string, refNow time.Time) (time.Time, bool) {
	if full, ok := parseReceiptDate(raw); ok {
		return full, true
	}
	cleaned := strings.ReplaceAll(strings.TrimSpace(raw), ".", "")
	m := monthDayOnlyRe.FindStringSubmatch(cleaned)
	if len(m) != 3 {
		return time.Time{}, false
	}
	monthToken := m[1]
	if strings.EqualFold(monthToken, "Sept") {
		monthToken = "Sep"
	}
	year := refNow.UTC().Year()
	for _, layout := range []string{"January 2 2006", "Jan 2 2006"} {
		if t, err := time.Parse(layout, monthToken+" "+m[2]+" "+intToStr(year)); err == nil {
			cand := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
			if cand.Sub(refNow.UTC()) > 7*24*time.Hour {
				cand = cand.AddDate(-1, 0, 0)
			}
			return cand, true
		}
	}
	return time.Time{}, false
}

func intToStr(n int) string {
	if n == 0 {
		return "0"
	}
	var digits [12]byte
	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}
	return string(digits[i:])
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen]
}
