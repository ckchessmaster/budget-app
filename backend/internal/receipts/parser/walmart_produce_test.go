package parser

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

// TestParseReceiptContent_WalmartWeighedProduceMarkdown covers the current
// Walmart weighed-produce print ("3.38 lb. @ 1.00 lb. / 0.50  1.69 N") that the
// legacy "@ unit/LB" regex never matched, routed by the user-supplied merchant
// hint because the OCR'd header is garbled.
func TestParseReceiptContent_WalmartWeighedProduceMarkdown(t *testing.T) {
	ocrText := `
— e NATHANTEL
GV SHR TRIP 076742039770 F 2.97 N
ORGANIC APPLES
0423676034308
3.38 lb. @ 1.00 lb. / 0.50  1.69 N
BANAMAS 86211211011 F
SUBTOTAL 4.66
TAX 0.00
TOTAL 4.66
`
	res, err := ParseReceiptContent("", "upload@local", "", ocrText, "Walmart")
	if err != nil {
		t.Fatalf("ParseReceiptContent failed: %v", err)
	}
	if res.Merchant != "Walmart" {
		t.Fatalf("Merchant = %q, want Walmart (merchant hint routing)", res.Merchant)
	}
	if res.OrderDate.IsZero() {
		t.Log("no date parsed (acceptable for this garbled slip)")
	}

	var sawProduce, sawTrip bool
	for _, it := range res.LineItems {
		if strings.Contains(it.Description, "ORGANIC APPLES") {
			sawProduce = true
			if !it.Amount.Equal(decimal.RequireFromString("1.69")) {
				t.Fatalf("produce amount = %s, want 1.69 (line total, not unit price)", it.Amount)
			}
		}
		// "GV SHR TRIP 076742039770 F 2.97 N" must come out as a clean
		// description: UPC digits and the trailing food flag both stripped.
		if strings.Contains(strings.ToUpper(it.Description), "GV SHR TRIP") {
			sawTrip = true
			if strings.Contains(it.Description, "F") || strings.Contains(it.Description, "076742039770") {
				t.Fatalf("trailing flag/UPC not stripped from %q", it.Description)
			}
		}
		// A priceless UPC line must never become an item.
		if strings.Contains(it.Description, "86211211011") {
			t.Fatalf("bare UPC line became an item: %q", it.Description)
		}
	}
	if !sawProduce {
		t.Fatalf("expected ORGANIC APPLES weighed item, got %+v", res.LineItems)
	}
	if !sawTrip {
		t.Fatalf("expected GV SHR TRIP item with flag and UPC stripped, got %+v", res.LineItems)
	}
}

// TestParseReceiptContent_WalmartCommaDecimalOCR covers OCR'd thermal slips
// where the decimal separator came out as a comma ("2,98", "0,74", "13,08").
func TestParseReceiptContent_WalmartCommaDecimalOCR(t *testing.T) {
	ocrText := `
ST# 020 OP# 00123 TE# 045 TR# 67890
GILD'S HAM 2,98 N
SUBTOTAL 12,34
TAX 0,74
TOTAL 13,08
`
	res, err := ParseReceiptContent("", "upload@local", "", ocrText)
	if err != nil {
		t.Fatalf("ParseReceiptContent failed: %v", err)
	}
	if res.Merchant != "Walmart" {
		t.Fatalf("Merchant = %q", res.Merchant)
	}
	if len(res.LineItems) != 1 || !res.LineItems[0].Amount.Equal(decimal.RequireFromString("2.98")) {
		t.Fatalf("line items = %+v, want one item at 2.98", res.LineItems)
	}
	if !res.Subtotal.Equal(decimal.RequireFromString("12.34")) {
		t.Fatalf("Subtotal = %s, want 12.34", res.Subtotal)
	}
	if !res.TaxAmount.Equal(decimal.RequireFromString("0.74")) {
		t.Fatalf("TaxAmount = %s, want 0.74", res.TaxAmount)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("13.08")) {
		t.Fatalf("TotalAmount = %s, want 13.08", res.TotalAmount)
	}
}

// TestParseWalmart_ThousandsStillWork guards the comma/thousands boundary:
// "$1,234.56" must not become 123456 or 1.23456.
func TestParseWalmart_ThousandsStillWork(t *testing.T) {
	ocrText := `
ST# 001 OP# 00001
BULK ITEM 1,234.56
SUBTOTAL 1,234.56
TOTAL 1,234.56
`
	res, err := ParseReceiptContent("", "upload@local", "", ocrText)
	if err != nil {
		t.Fatalf("ParseReceiptContent failed: %v", err)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("1234.56")) {
		t.Fatalf("TotalAmount = %s, want 1234.56", res.TotalAmount)
	}
	if len(res.LineItems) != 1 || !res.LineItems[0].Amount.Equal(decimal.RequireFromString("1234.56")) {
		t.Fatalf("line items = %+v, want one item at 1234.56", res.LineItems)
	}
}
