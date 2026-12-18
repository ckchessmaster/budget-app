package parser

import (
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func TestParseRetailerHTML_Amazon(t *testing.T) {
	html := `
	<html>
	  <body>
	    <h1>Amazon.com Order Confirmation</h1>
	    <p>Order #112-4019283-1928301</p>
	    <p>Order placed: November 28, 2026</p>
	    <table>
	      <tr data-item="1">
	        <td class="item-title">Anker USB-C Charger</td>
	        <td class="item-price">$29.99</td>
	      </tr>
	      <tr data-item="2">
	        <td class="item-title">Paper Towels 12-Pack</td>
	        <td class="item-price">$20.00</td>
	      </tr>
	      <tr><td>Item(s) Subtotal:</td><td>$49.99</td></tr>
	      <tr><td>Shipping &amp; Handling:</td><td>$0.00</td></tr>
	      <tr><td>Estimated tax to be collected:</td><td>$4.21</td></tr>
	      <tr><td>Order Total:</td><td>$54.20</td></tr>
	    </table>
	  </body>
	</html>`

	res, err := ParseRetailerHTML(html)
	if err != nil {
		t.Fatalf("ParseRetailerHTML failed: %v", err)
	}
	if res.Merchant != "Amazon" {
		t.Fatalf("Merchant = %q, want Amazon", res.Merchant)
	}
	if res.OrderID != "112-4019283-1928301" {
		t.Fatalf("OrderID = %q, want 112-4019283-1928301", res.OrderID)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("54.20")) {
		t.Fatalf("TotalAmount = %s, want 54.20", res.TotalAmount)
	}
	if !res.TaxAmount.Equal(decimal.RequireFromString("4.21")) {
		t.Fatalf("TaxAmount = %s, want 4.21", res.TaxAmount)
	}
	if len(res.LineItems) != 2 {
		t.Fatalf("expected 2 line items, got %d: %+v", len(res.LineItems), res.LineItems)
	}
	if res.OrderDate.Format("2006-01-02") != "2026-11-28" {
		t.Fatalf("OrderDate = %s, want 2026-11-28", res.OrderDate.Format("2006-01-02"))
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}
}

func TestParseRetailerHTML_Walmart(t *testing.T) {
	html := `
	<html><body>
	  <h2>Thanks for your Walmart.com order</h2>
	  <p>Order number: 2000112-44556677</p>
	  <p>Placed on Dec 1, 2026</p>
	  <table>
	    <tr><td>Great Value Whole Milk</td><td>$3.98</td></tr>
	    <tr><td>Bananas 3 lb</td><td>$1.84</td></tr>
	    <tr><td>Subtotal</td><td>$5.82</td></tr>
	    <tr><td>Sales Tax</td><td>$0.47</td></tr>
	    <tr><td>Order Total</td><td>$6.29</td></tr>
	  </table>
	</body></html>`

	res, err := ParseRetailerHTML(html)
	if err != nil {
		t.Fatalf("ParseRetailerHTML failed: %v", err)
	}
	if res.Merchant != "Walmart.com" {
		t.Fatalf("Merchant = %q, want Walmart.com", res.Merchant)
	}
	if res.OrderID != "2000112-44556677" {
		t.Fatalf("OrderID = %q, want 2000112-44556677", res.OrderID)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("6.29")) {
		t.Fatalf("TotalAmount = %s, want 6.29", res.TotalAmount)
	}
	if len(res.LineItems) != 2 {
		t.Fatalf("expected 2 items, got %d", len(res.LineItems))
	}
}

func TestParseRetailerHTML_Target(t *testing.T) {
	html := `
	<html><body>
	  <div>Your Target.com order is confirmed</div>
	  <div>Order #9988776655</div>
	  <div>11/30/2026</div>
	  <table>
	    <tr><td>Up &amp; Up Dish Soap</td><td>$4.99</td></tr>
	    <tr><td>Threshold Bath Towel</td><td>$14.00</td></tr>
	    <tr><td>Subtotal</td><td>$18.99</td></tr>
	    <tr><td>RedCard 5% Savings</td><td>$0.95</td></tr>
	    <tr><td>Estimated Tax</td><td>$1.44</td></tr>
	    <tr><td>Order Total</td><td>$19.48</td></tr>
	  </table>
	</body></html>`

	res, err := ParseRetailerHTML(html)
	if err != nil {
		t.Fatalf("ParseRetailerHTML failed: %v", err)
	}
	if res.Merchant != "Target.com" {
		t.Fatalf("Merchant = %q, want Target.com", res.Merchant)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("19.48")) {
		t.Fatalf("TotalAmount = %s, want 19.48", res.TotalAmount)
	}
	if len(res.LineItems) != 2 {
		t.Fatalf("expected 2 items, got %d", len(res.LineItems))
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("expected clean reconciliation with discount+tax, got warnings %v", res.Warnings)
	}
}

func TestParseReceiptContent_GenericOCRText(t *testing.T) {
	ocrText := `
	TRADER JOE'S #124
	Date: 2026-11-29
	Receipt #TJ-8821
	2 x Organic Avocados $5.98
	Mandarin Chicken $4.99
	Subtotal $10.97
	Sales Tax $0.55
	Total $11.52
	VISA *4421 $11.52
	`
	res, err := ParseReceiptContent("", "upload@local", "", ocrText)
	if err != nil {
		t.Fatalf("ParseReceiptContent failed: %v", err)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("11.52")) {
		t.Fatalf("TotalAmount = %s, want 11.52", res.TotalAmount)
	}
	if len(res.LineItems) != 2 {
		t.Fatalf("expected 2 items (VISA payment line excluded), got %d: %+v", len(res.LineItems), res.LineItems)
	}
	if res.LineItems[0].Quantity != 2 || res.LineItems[0].Description != "Organic Avocados" {
		t.Fatalf("unexpected first item: %+v", res.LineItems[0])
	}
	if res.OrderID != "TJ-8821" {
		t.Fatalf("OrderID = %q, want TJ-8821", res.OrderID)
	}
}

func TestParseReceiptContent_Privacy(t *testing.T) {
	html := `
	<html><body>
	  <div>PRIVACY</div>
	  <div>TRANSACTION RECEIPT</div>
	  <p>We just processed a payment from your Debit Card for your recent Privacy Card transactions.</p>
	  <table>
	    <tr>
	      <td>November 25</td>
	      <td>LINK.COM* SIMPLEFIN BR</td>
	      <td>$15.00</td>
	    </tr>
	    <tr><td colspan="3">SimpleFIN••••5071</td></tr>
	    <tr><td>Amount paid to Privacy.com:</td><td>$15.00</td></tr>
	  </table>
	  <p>Lithic, Inc. (DBA Privacy.com) · Privacy.com</p>
	</body></html>`

	res, err := ParseReceiptContent("Privacy.com Transaction Receipt", "support@privacy.com", html, "")
	if err != nil {
		t.Fatalf("ParseReceiptContent(Privacy HTML) failed: %v", err)
	}
	if res.Merchant != "Privacy.com" {
		t.Fatalf("Merchant = %q, want Privacy.com", res.Merchant)
	}
	if res.ParseMethod != "html_privacy" {
		t.Fatalf("ParseMethod = %q, want html_privacy", res.ParseMethod)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("15.00")) {
		t.Fatalf("TotalAmount = %s, want 15.00", res.TotalAmount)
	}
	if len(res.LineItems) != 1 {
		t.Fatalf("expected 1 line item, got %d: %+v", len(res.LineItems), res.LineItems)
	}
	if res.LineItems[0].Description != "LINK.COM* SIMPLEFIN BR (SimpleFIN••••5071)" {
		t.Fatalf("unexpected description: %q", res.LineItems[0].Description)
	}
	if res.OrderDate.IsZero() || res.OrderDate.Format("01-02") != "11-25" {
		t.Fatalf("expected OrderDate on Nov 25, got %v", res.OrderDate)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}

	batchText := `
	PRIVACY TRANSACTION RECEIPT
	November 26  DIGITALOCEAN.COM        $12.00
	CloudVPS••••1122
	November 26  FASTMAIL PTY LTD         $5.00
	Email••••3344
	Amount paid to Privacy.com:          $17.00
	`
	batchRes, err := ParseReceiptContent("", "noreply@privacy.com", "", batchText)
	if err != nil {
		t.Fatalf("ParseReceiptContent(Privacy batch) failed: %v", err)
	}
	if len(batchRes.LineItems) != 2 || !batchRes.TotalAmount.Equal(decimal.RequireFromString("17.00")) {
		t.Fatalf("unexpected batch result: %+v", batchRes)
	}
	if len(batchRes.Warnings) != 0 {
		t.Fatalf("unexpected batch warnings: %v", batchRes.Warnings)
	}
}

func TestParseReceiptContent_Publix(t *testing.T) {
	publixText := `
	Publix.
	1210BKR013292
	Hibernia Pavilion
	865 Hibernia Road Suite 200
	Fleming Island, FL 32003
	Store Manager: Bryan Smith
	904-529-1250
	DICED YELLOW ONION          3.49   F
	ORGANIC THYME
	1 @   3 FOR      5.00        1.67   F
	  You Saved       0.62
	WTRMLN CHKS SDLS             4.23   F
	CARROTS MATCHSTICK           2.49   F
	BE STEAMFRESH                3.49   F
	BE STEAMFRESH                3.49   F
	  Promotion                 -3.49   F
	BE STEAMFRESH                3.49   F
	BE STEAMFRESH                3.49   F
	  Promotion                 -3.49   F
	SIS SCHU ROLL
	1 @   2 FOR      8.00        4.00   F
	  You Saved       0.79
	SIS SCHU SAUSAGE            11.09   F
	PEDIALYTE ADV BERR           6.59   F
	BLUEY SIP & SEE             10.99   T
	MANIS NOODLE
	1 @   2 FOR      5.00        2.50   F
	  You Saved       0.69
	MARDI GRAS CHKN              7.59   T
	  You Saved       0.40
	SWANSON CHKN BROTH           3.06   F
	SWANSON CHKN BROTH           3.06   F
	  Promotion                 -3.06   F
	SWANSON CHKN BROTH           3.06   F
	SWANSON CHKN BROTH           3.06   F
	  Promotion                 -3.06   F
	LIPTON NOODLE SOUP           2.49   F
	L/D CAKES
	1 @   2 FOR      6.00        3.00
	LIPTON NOODLE SOUP           2.49   F
	Order Total                 75.72
	Sales Tax                    1.39
	Grand Total                 77.11
	Credit Payment              77.11
	`

	res, err := ParseReceiptContent("Your Publix Receipt", "receipts@publix.com", "", publixText)
	if err != nil {
		t.Fatalf("ParseReceiptContent(Publix) failed: %v", err)
	}
	if res.Merchant != "Publix" {
		t.Fatalf("Merchant = %q, want Publix", res.Merchant)
	}
	if res.OrderID != "1210BKR013292" {
		t.Fatalf("OrderID = %q, want 1210BKR013292", res.OrderID)
	}
	if !res.Subtotal.Equal(decimal.RequireFromString("75.72")) {
		t.Fatalf("Subtotal = %s, want 75.72", res.Subtotal)
	}
	if !res.TaxAmount.Equal(decimal.RequireFromString("1.39")) {
		t.Fatalf("TaxAmount = %s, want 1.39", res.TaxAmount)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("77.11")) {
		t.Fatalf("TotalAmount = %s, want 77.11", res.TotalAmount)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("expected 0 reconciliation warnings, got %v", res.Warnings)
	}
	// Verify multi-buy item description pairing worked (ORGANIC THYME -> 1.67, not "1 @ 3 FOR").
	foundThyme := false
	for _, it := range res.LineItems {
		if it.Description == "ORGANIC THYME" && it.Amount.Equal(decimal.RequireFromString("1.67")) {
			foundThyme = true
		}
	}
	if !foundThyme {
		t.Fatalf("expected ORGANIC THYME at 1.67, got line items: %+v", res.LineItems)
	}

	// Verify Publix HTML table with duplicate BOGO rows preserves all items cleanly.
	html := `<html><body><table>` +
		`<tr><td>Publix.</td></tr>` +
		`<tr><td>BE STEAMFRESH</td><td>3.49</td><td>F</td></tr>` +
		`<tr><td>BE STEAMFRESH</td><td>3.49</td><td>F</td></tr>` +
		`<tr><td>Promotion</td><td>-3.49</td><td>F</td></tr>` +
		`<tr><td>BE STEAMFRESH</td><td>3.49</td><td>F</td></tr>` +
		`<tr><td>BE STEAMFRESH</td><td>3.49</td><td>F</td></tr>` +
		`<tr><td>Promotion</td><td>-3.49</td><td>F</td></tr>` +
		`<tr><td>Order Total</td><td>6.98</td></tr>` +
		`<tr><td>Sales Tax</td><td>0.00</td></tr>` +
		`<tr><td>Grand Total</td><td>6.98</td></tr>` +
		`</table></body></html>`
	htmlRes, err := ParseRetailerHTML(html)
	if err != nil {
		t.Fatalf("ParseRetailerHTML(Publix HTML) failed: %v", err)
	}
	if !htmlRes.TotalAmount.Equal(decimal.RequireFromString("6.98")) || len(htmlRes.Warnings) != 0 {
		t.Fatalf("unexpected Publix HTML duplicate BOGO parse: total=%s warnings=%v items=%+v", htmlRes.TotalAmount, htmlRes.Warnings, htmlRes.LineItems)
	}
}

func TestParseReceiptContent_AmazonMultiLineBlocks(t *testing.T) {
	textReceipt := `
	Your Amazon.com order
	Order #114-9876543-1234567
	Ordered on December 1, 2026
	Arriving Dec 4, 2026

	Anker USB-C Cable 2-Pack
	Qty: 2
	Sold by: Amazon.com Services, Inc
	$19.99

	Silicone Kitchen Spatula
	Condition: New
	Sold by: KitchenCo
	$12.50

	Item(s) Subtotal: $32.49
	Shipping & Handling: $0.00
	Estimated tax to be collected: $2.27
	Order Total: $34.76
	`

	res, err := ParseReceiptContent("Your Amazon.com order of Anker USB-C Cable...", "auto-confirm@amazon.com", "", textReceipt)
	if err != nil {
		t.Fatalf("ParseReceiptContent(Amazon multi-line text) failed: %v", err)
	}
	if res.Merchant != "Amazon" {
		t.Fatalf("Merchant = %q, want Amazon", res.Merchant)
	}
	if res.OrderID != "114-9876543-1234567" {
		t.Fatalf("OrderID = %q, want 114-9876543-1234567", res.OrderID)
	}
	if res.OrderDate.Format("2006-01-02") != "2026-12-01" {
		t.Fatalf("OrderDate = %s, want 2026-12-01", res.OrderDate.Format("2006-01-02"))
	}
	if len(res.LineItems) != 2 {
		t.Fatalf("expected 2 line items, got %d: %+v", len(res.LineItems), res.LineItems)
	}
	if res.LineItems[0].Description != "Anker USB-C Cable 2-Pack" || res.LineItems[0].Quantity != 2 || !res.LineItems[0].Amount.Equal(decimal.RequireFromString("19.99")) {
		t.Fatalf("unexpected first item: %+v", res.LineItems[0])
	}
	if res.LineItems[1].Description != "Silicone Kitchen Spatula" || res.LineItems[1].Quantity != 1 || !res.LineItems[1].Amount.Equal(decimal.RequireFromString("12.50")) {
		t.Fatalf("unexpected second item: %+v", res.LineItems[1])
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("34.76")) {
		t.Fatalf("TotalAmount = %s, want 34.76", res.TotalAmount)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}

	// HTML multi-line item blocks (e.g. <p>/<br>/<div> without table rows) including identical prices.
	htmlReceipt := `
	<html><body>
	  <div>Amazon.com</div>
	  <div>Order #114-2222222-3333333</div>
	  <div>Placed on Dec 1, 2026</div>
	  <p>USB-C Braided Cable<br/>Qty: 2<br/>Sold by: Amazon.com<br/>$19.99</p>
	  <p>HDMI 2.1 Cable<br/>Qty: 1<br/>Sold by: AnkerDirect<br/>Condition: New<br/>$19.99</p>
	  <div>Order Total: $39.98</div>
	</body></html>`

	htmlRes, err := ParseReceiptContent("Your Amazon.com order", "auto-confirm@amazon.com", htmlReceipt, "")
	if err != nil {
		t.Fatalf("ParseReceiptContent(Amazon multi-line HTML) failed: %v", err)
	}
	if len(htmlRes.LineItems) != 2 {
		t.Fatalf("expected 2 HTML multi-line items, got %d: %+v", len(htmlRes.LineItems), htmlRes.LineItems)
	}
	if htmlRes.LineItems[0].Quantity != 2 || !htmlRes.LineItems[0].Amount.Equal(decimal.RequireFromString("19.99")) {
		t.Fatalf("unexpected first HTML item: %+v", htmlRes.LineItems[0])
	}
	if htmlRes.LineItems[1].Description != "HDMI 2.1 Cable" || !htmlRes.LineItems[1].Amount.Equal(decimal.RequireFromString("19.99")) {
		t.Fatalf("unexpected second HTML item: %+v", htmlRes.LineItems[1])
	}
	if !htmlRes.TotalAmount.Equal(decimal.RequireFromString("39.98")) || len(htmlRes.Warnings) != 0 {
		t.Fatalf("unexpected HTML total/warnings: total=%s warnings=%v", htmlRes.TotalAmount, htmlRes.Warnings)
	}
}

func TestParseReceiptContent_AmazonPlainTableRows(t *testing.T) {
	html := `
	<html><body>
	  <p>Thanks for your Amazon order</p>
	  <p>Order #111-7654321-0987654</p>
	  <p>Shipped on 12/01/2026</p>
	  <table>
	    <tr>
	      <td><img src="https://example.com/item1.jpg" alt="thumb" /></td>
	      <td>
	        <div><a href="https://amazon.com/dp/B001">Logitech MX Master 3S</a></div>
	        <div>Qty: 1</div>
	        <div>Sold by: Amazon.com</div>
	      </td>
	      <td><span>$99.99</span></td>
	      <td><a href="https://amazon.com/track">Track package</a></td>
	    </tr>
	    <tr>
	      <td><img src="https://example.com/item2.jpg" alt="thumb" /></td>
	      <td>
	        <div><a href="https://amazon.com/dp/B002">AA Batteries 24-Pack</a></div>
	        <div>Qty: 2</div>
	      </td>
	      <td><span>$18.00</span></td>
	      <td><a href="https://amazon.com/buy">Buy it again</a></td>
	    </tr>
	    <tr><td>Item(s) Subtotal:</td><td>$117.99</td></tr>
	    <tr><td>Shipping &amp; Handling:</td><td>$0.00</td></tr>
	    <tr><td>Promotion Applied:</td><td>-$10.00</td></tr>
	    <tr><td>Estimated tax to be collected:</td><td>$7.56</td></tr>
	    <tr><td>Order Total:</td><td>$115.55</td></tr>
	  </table>
	</body></html>`

	res, err := ParseRetailerHTML(html)
	if err != nil {
		t.Fatalf("ParseRetailerHTML(Amazon plain table) failed: %v", err)
	}
	if res.Merchant != "Amazon" {
		t.Fatalf("Merchant = %q, want Amazon", res.Merchant)
	}
	if res.OrderID != "111-7654321-0987654" {
		t.Fatalf("OrderID = %q, want 111-7654321-0987654", res.OrderID)
	}
	if res.OrderDate.Format("2006-01-02") != "2026-12-01" {
		t.Fatalf("OrderDate = %s, want 2026-12-01", res.OrderDate.Format("2006-01-02"))
	}
	if len(res.LineItems) != 2 {
		t.Fatalf("expected 2 line items (summary rows skipped), got %d: %+v", len(res.LineItems), res.LineItems)
	}
	if res.LineItems[0].Description != "Logitech MX Master 3S" || !res.LineItems[0].Amount.Equal(decimal.RequireFromString("99.99")) {
		t.Fatalf("unexpected item 0: %+v", res.LineItems[0])
	}
	if res.LineItems[1].Description != "AA Batteries 24-Pack" || res.LineItems[1].Quantity != 2 || !res.LineItems[1].Amount.Equal(decimal.RequireFromString("18.00")) {
		t.Fatalf("unexpected item 1: %+v", res.LineItems[1])
	}
	if !res.DiscountAmount.Equal(decimal.RequireFromString("10.00")) {
		t.Fatalf("DiscountAmount = %s, want 10.00", res.DiscountAmount)
	}
	if !res.TaxAmount.Equal(decimal.RequireFromString("7.56")) {
		t.Fatalf("TaxAmount = %s, want 7.56", res.TaxAmount)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("115.55")) {
		t.Fatalf("TotalAmount = %s, want 115.55", res.TotalAmount)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}
}

func TestParseReceiptContent_WalmartThermalOCR(t *testing.T) {
	// A photo of a Walmart thermal slip: no "walmart" word anywhere (the logo was
	// cropped), no $ symbols, tax flags, bare UPC lines, a two-line weighted item,
	// and a split tender of gift card + debit.
	ocrText := `
ST# 020 OP# 00123 TE# 045 TR# 67890
TC# 0012 3456 7890
12/18/26 10:31A

GILD'S HAM & SWISS     2.98 N
0037000113120
MARUCHAN RAMEN CHX     1.29
0746760007442
ORGANIC BANANAS
0423676034308
1.24 LB @ 0.58/LB      0.72 N
BLUEY SIP & SEE       10.99 T

SUBTOTAL              15.98
TAX                    0.98
TOTAL                 16.96
GIFT CARD TEND        10.00
DEBIT TEND             6.96
CHANGE                 0.00
THANK YOU
`
	res, err := ParseReceiptContent("", "upload@local", "", ocrText)
	if err != nil {
		t.Fatalf("ParseReceiptContent(Walmart thermal) failed: %v", err)
	}
	if res.Merchant != "Walmart" {
		t.Fatalf("Merchant = %q, want Walmart", res.Merchant)
	}
	if res.OrderID != "001234567890" {
		t.Fatalf("OrderID = %q, want 001234567890 (TC#)", res.OrderID)
	}
	if res.OrderDate.Format("2006-01-02") != "2026-12-18" {
		t.Fatalf("OrderDate = %s, want 2026-12-18", res.OrderDate.Format("2006-01-02"))
	}

	// Items: UPC lines dropped, tax flags stripped, weighted line attached to its
	// product name, and extraction stopped at SUBTOTAL.
	wantItems := []struct {
		desc string
		amt  string
	}{
		{"GILD'S HAM & SWISS", "2.98"},
		{"MARUCHAN RAMEN CHX", "1.29"},
		{"ORGANIC BANANAS", "0.72"},
		{"BLUEY SIP & SEE", "10.99"},
	}
	if len(res.LineItems) != len(wantItems) {
		t.Fatalf("expected %d items, got %d: %+v", len(wantItems), len(res.LineItems), res.LineItems)
	}
	for i, want := range wantItems {
		got := res.LineItems[i]
		if got.Description != want.desc || !got.Amount.Equal(decimal.RequireFromString(want.amt)) {
			t.Fatalf("item %d = %+v, want %q @ %s", i, got, want.desc, want.amt)
		}
	}

	// Split tender: the printed TOTAL (16.96) includes the 10.00 gift card; only
	// the 6.96 debit portion is what the card network will charge.
	if !res.TotalAmount.Equal(decimal.RequireFromString("6.96")) {
		t.Fatalf("TotalAmount = %s, want 6.96 (net card charge)", res.TotalAmount)
	}
	if !res.DiscountAmount.Equal(decimal.RequireFromString("10.00")) {
		t.Fatalf("DiscountAmount = %s, want 10.00 (gift card tender)", res.DiscountAmount)
	}
	foundSplitWarning := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "split tender") {
			foundSplitWarning = true
		}
	}
	if !foundSplitWarning {
		t.Fatalf("expected a split-tender warning, got %v", res.Warnings)
	}
}

func TestParseReceiptContent_GenericThermalNoDollarSigns(t *testing.T) {
	ocrText := `
CORNER GROCERY
12/15/26
WHOLE MILK GALLON      3.89
EGGS DOZEN             2.45
BREAD 7 GRAIN          3.29
SUBTOTAL               9.63
TAX                    0.62
TOTAL                 10.25
VISA *1111            10.25
`
	res, err := ParseReceiptContent("", "upload@local", "", ocrText)
	if err != nil {
		t.Fatalf("ParseReceiptContent(generic thermal) failed: %v", err)
	}
	if res.Merchant != "Corner Grocery" {
		t.Fatalf("Merchant = %q, want Corner Grocery", res.Merchant)
	}
	if len(res.LineItems) != 3 {
		t.Fatalf("expected 3 items (summary/tender lines excluded), got %d: %+v", len(res.LineItems), res.LineItems)
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("10.25")) {
		t.Fatalf("TotalAmount = %s, want 10.25", res.TotalAmount)
	}
	if !res.TaxAmount.Equal(decimal.RequireFromString("0.62")) {
		t.Fatalf("TaxAmount = %s, want 0.62", res.TaxAmount)
	}
}

func TestParseReceiptContent_AmazonShipmentNotification(t *testing.T) {
	subject := "Shipped 3 items: Supplements, Bathroom Fixtures"
	rawHTML := `
	<html><body>
	  <div>Your package is on the way!</div>
	  <div>Arriving 2026-12-03</div>
	  <div>Order #113-5152186-2368219</div>
	  <div>Ordered on 2026-12-01</div>
	  <table>
	    <tr>
	      <td>Magnesium Glycinate Supplements</td>
	      <td>Qty: 2</td>
	    </tr>
	    <tr>
	      <td>Brushed Nickel Bathroom Fixtures</td>
	      <td>Qty: 1</td>
	    </tr>
	    <tr><td>Shipping &amp; Handling:</td><td>$0.00</td></tr>
	    <tr><td>Total:</td><td>$77.21</td></tr>
	  </table>
	</body></html>`

	res, err := ParseReceiptContent(subject, "shipment-tracking@amazon.com", rawHTML, "")
	if err != nil {
		t.Fatalf("ParseReceiptContent(Amazon shipment HTML) failed: %v", err)
	}
	if res.Merchant != "Amazon" {
		t.Fatalf("Merchant = %q, want Amazon", res.Merchant)
	}
	if res.OrderID != "113-5152186-2368219" {
		t.Fatalf("OrderID = %q, want 113-5152186-2368219", res.OrderID)
	}
	if res.OrderDate.Format("2006-01-02") != "2026-12-01" {
		t.Fatalf("OrderDate = %s, want 2026-12-01", res.OrderDate.Format("2006-01-02"))
	}
	if !res.TotalAmount.Equal(decimal.RequireFromString("77.21")) {
		t.Fatalf("TotalAmount = %s, want 77.21", res.TotalAmount)
	}
	if len(res.LineItems) != 0 {
		t.Fatalf("expected 0 line items (no bogus $0 or mismatched items), got %d: %+v", len(res.LineItems), res.LineItems)
	}
	if len(res.Warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", res.Warnings)
	}

	// Plain text shipment email where Order Total precedes $77.21 on the next line.
	rawText := `
	Shipped 3 items: Supplements, Bathroom Fixtures
	Order #113-5152186-2368219
	Shipped on December 1, 2026
	Magnesium Glycinate Supplements
	Qty: 2
	Brushed Nickel Bathroom Fixtures
	Qty: 1
	Order Total
	$77.21
	`
	textRes, err := ParseReceiptContent(subject, "shipment-tracking@amazon.com", "", rawText)
	if err != nil {
		t.Fatalf("ParseReceiptContent(Amazon shipment text) failed: %v", err)
	}
	if textRes.Merchant != "Amazon" || textRes.OrderID != "113-5152186-2368219" {
		t.Fatalf("unexpected text shipment metadata: %+v", textRes)
	}
	if textRes.OrderDate.Format("2006-01-02") != "2026-12-01" {
		t.Fatalf("OrderDate = %s, want 2026-12-01", textRes.OrderDate.Format("2006-01-02"))
	}
	if !textRes.TotalAmount.Equal(decimal.RequireFromString("77.21")) {
		t.Fatalf("TotalAmount = %s, want 77.21", textRes.TotalAmount)
	}
	if len(textRes.LineItems) != 0 {
		t.Fatalf("expected 0 line items in text shipment, got %d: %+v", len(textRes.LineItems), textRes.LineItems)
	}
}
