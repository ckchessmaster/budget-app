package parser

import (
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
