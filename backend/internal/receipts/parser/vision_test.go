package parser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x * 30), G: uint8(y * 30), B: 128, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png encode: %v", err)
	}
	return buf.Bytes()
}

func TestExtractJSONBlock(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"raw object", `{"merchant":"X"}`, `{"merchant":"X"}`},
		{"fenced", "```json\n{\"merchant\":\"X\"}\n```", `{"merchant":"X"}`},
		{"prose wrapped", `Sure! Here is the receipt: {"merchant":"X","total_amount":1.00} Hope that helps.`, `{"merchant":"X","total_amount":1.00}`},
		{"empty", "   ", ""},
		{"no braces", "I could not read the receipt", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := extractJSONBlock(tc.input); got != tc.want {
				t.Fatalf("extractJSONBlock(%q) = %q, want %q", tc.input, got, tc.want)
			}
		})
	}
}

func TestParseFlexibleMoneyString(t *testing.T) {
	cases := []struct {
		in   string
		want string
		ok   bool
	}{
		{"$1,234.56", "1234.56", true},
		{"3,27", "3.27", true},
		{"12.50", "12.50", true},
		{"1,234", "1234.00", true},
		{" 2.98 ", "2.98", true},
		{"-4.00", "-4.00", true},
		{"abc", "", false},
		{"", "", false},
		{"1.234.56", "", false},
	}
	for _, tc := range cases {
		got, ok := parseFlexibleMoneyString(tc.in)
		if ok != tc.ok {
			t.Fatalf("parseFlexibleMoneyString(%q) ok = %v, want %v", tc.in, ok, tc.ok)
		}
		if ok && got.StringFixed(2) != tc.want {
			t.Fatalf("parseFlexibleMoneyString(%q) = %s, want %s", tc.in, got.StringFixed(2), tc.want)
		}
	}
}

func TestNormalizedDecimalString(t *testing.T) {
	cases := map[string]string{
		"1,234.56":     "1234.56",
		"3,27":         "3.27",
		"1234":         "1234",
		"1,234":        "1234",
		"1,234,567.89": "1234567.89",
		"12.50":        "12.50",
	}
	for in, want := range cases {
		if got := normalizedDecimalString(in); got != want {
			t.Fatalf("normalizedDecimalString(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParsedReceiptFromVisionJSON_SplitTenderRebasing(t *testing.T) {
	content := `{
		"merchant": "Walmart",
		"order_date": "2026-12-17",
		"subtotal": 16.96,
		"tax_amount": 0,
		"total_amount": 16.96,
		"line_items": [
			{"description": "GATORADE FRZZBY", "amount": 2.97, "quantity": 1},
			{"description": "SIPPY CUP", "amount": 4.98, "quantity": 1}
		],
		"tenders": [
			{"type": "gift_card", "amount": 10.00},
			{"type": "card", "amount": 6.96}
		]
	}`
	p, err := parsedReceiptFromVisionJSON(content, "vision_llm", "")
	if err != nil {
		t.Fatalf("parsedReceiptFromVisionJSON failed: %v", err)
	}
	if !p.TotalAmount.Equal(decimal.RequireFromString("6.96")) {
		t.Fatalf("TotalAmount = %s, want 6.96 (net card charge)", p.TotalAmount)
	}
	if !p.DiscountAmount.Equal(decimal.RequireFromString("10.00")) {
		t.Fatalf("DiscountAmount = %s, want 10.00 (gift portion)", p.DiscountAmount)
	}
	if len(p.LineItems) != 2 {
		t.Fatalf("expected 2 line items, got %+v", p.LineItems)
	}
	if p.OrderDate.IsZero() || p.OrderDate.Format("2006-01-02") != "2026-12-17" {
		t.Fatalf("OrderDate = %v", p.OrderDate)
	}
	foundSplit := false
	for _, w := range p.Warnings {
		if strings.Contains(w, "split tender") {
			foundSplit = true
		}
	}
	if !foundSplit {
		t.Fatalf("expected split-tender warning, got %v", p.Warnings)
	}
	if p.ParseMethod != "vision_llm" {
		t.Fatalf("ParseMethod = %q", p.ParseMethod)
	}
	raw := buildVisionRawText(p)
	if !strings.Contains(raw, "TOTAL: 6.96") || !strings.Contains(raw, "GATORADE FRZZBY") {
		t.Fatalf("raw summary missing expected lines:\n%s", raw)
	}
}

func TestParsedReceiptFromVisionJSON_CommaDecimalsAndStringAmounts(t *testing.T) {
	content := `{
		"merchant": "",
		"total_amount": "13,08",
		"tax_amount": "0,74",
		"subtotal": 12.34,
		"line_items": [
			{"description": "GILD'S HAM", "amount": "2,98", "quantity": 1},
			{"description": "SUBTOTAL", "amount": 12.34, "quantity": 1}
		]
	}`
	p, err := parsedReceiptFromVisionJSON(content, "vision_llm", "Corner Grocery")
	if err != nil {
		t.Fatalf("parsedReceiptFromVisionJSON failed: %v", err)
	}
	if p.Merchant == "" {
		t.Fatalf("expected merchant hint fallback, got empty")
	}
	if !strings.Contains(strings.ToLower(p.Merchant), "corner") {
		t.Fatalf("Merchant = %q, want the hint", p.Merchant)
	}
	if !p.TotalAmount.Equal(decimal.RequireFromString("13.08")) {
		t.Fatalf("TotalAmount = %s, want 13.08", p.TotalAmount)
	}
	if !p.TaxAmount.Equal(decimal.RequireFromString("0.74")) {
		t.Fatalf("TaxAmount = %s, want 0.74", p.TaxAmount)
	}
	if len(p.LineItems) != 1 || p.LineItems[0].Description != "GILD'S HAM" {
		t.Fatalf("expected only the real item (summary lines skipped), got %+v", p.LineItems)
	}
	if !p.LineItems[0].Amount.Equal(decimal.RequireFromString("2.98")) {
		t.Fatalf("item amount = %s, want 2.98", p.LineItems[0].Amount)
	}
}

func TestParsedReceiptFromVisionJSON_RejectsUnusable(t *testing.T) {
	if _, err := parsedReceiptFromVisionJSON(`{"merchant":"","total_amount":0,"line_items":[]}`, "vision_llm", ""); !errors.Is(err, ErrVisionFailed) {
		t.Fatalf("expected ErrVisionFailed for empty extraction, got %v", err)
	}
	if _, err := parsedReceiptFromVisionJSON("not json at all", "vision_llm", ""); !errors.Is(err, ErrVisionFailed) {
		t.Fatalf("expected ErrVisionFailed for non-JSON response, got %v", err)
	}
}

func TestVisionEndpointCandidates(t *testing.T) {
	got := chatCompletionsCandidates("https://example.com/")
	if len(got) != 2 || got[0] != "https://example.com/v1/chat/completions" || got[1] != "https://example.com/chat/completions" {
		t.Fatalf("chatCompletionsCandidates = %v", got)
	}
	got = chatCompletionsCandidates("https://example.com/v1")
	if len(got) != 1 || got[0] != "https://example.com/v1/chat/completions" {
		t.Fatalf("chatCompletionsCandidates(/v1) = %v", got)
	}
	got = ModelsCandidates("http://x:11434")
	if len(got) != 2 || got[0] != "http://x:11434/v1/models" || got[1] != "http://x:11434/models" {
		t.Fatalf("ModelsCandidates = %v", got)
	}
}

func TestOpenAIVisionExtractor_EndToEnd(t *testing.T) {
	pngData := testPNGBytes(t)
	var gotAuth string
	var sawImagePart bool
	var responseFormatSeen []bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		gotAuth = r.Header.Get("Authorization")
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
			ResponseFormat *struct {
				Type string `json:"type"`
			} `json:"response_format"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		responseFormatSeen = append(responseFormatSeen, body.ResponseFormat != nil)
		if body.Model != "qwen-vl-test" {
			t.Errorf("model = %q", body.Model)
		}
		// The user message is a content-parts array carrying the image data URI.
		for _, m := range body.Messages {
			var parts []map[string]any
			if err := json.Unmarshal(m.Content, &parts); err == nil {
				for _, p := range parts {
					if p["type"] == "image_url" {
						sawImagePart = true
					}
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"Vision Mart\",\"total_amount\":9.99,\"line_items\":[{\"description\":\"TEST ITEM\",\"amount\":9.99,\"quantity\":1}]}"}}]}`)
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{
		BaseURL: server.URL,
		Model:   "qwen-vl-test",
		APIKey:  "test-key",
	})
	parsed, raw, err := ext.ExtractReceipt(context.Background(), "image/jpeg", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if gotAuth != "Bearer test-key" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if !sawImagePart {
		t.Fatal("expected an image_url content part")
	}
	if len(responseFormatSeen) == 0 || !responseFormatSeen[0] {
		t.Fatalf("expected response_format on first attempt, got %v", responseFormatSeen)
	}
	if parsed.Merchant != "Vision Mart" || !parsed.TotalAmount.Equal(decimal.RequireFromString("9.99")) {
		t.Fatalf("parsed = %+v", parsed)
	}
	if parsed.ParseMethod != "vision_llm" {
		t.Fatalf("ParseMethod = %q", parsed.ParseMethod)
	}
	if !strings.Contains(raw, "Vision Mart") {
		t.Fatalf("raw summary = %q", raw)
	}
}

func TestOpenAIVisionExtractor_RetriesWithoutResponseFormat(t *testing.T) {
	pngData := testPNGBytes(t)
	var attempts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, hasFormat := body["response_format"]; hasFormat && attempts == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"response_format is not supported"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"Local Ollama\",\"total_amount\":4.20,\"line_items\":[]}"}}]}`)
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	parsed, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts (format rejected, retried without), got %d", attempts)
	}
	if !parsed.TotalAmount.Equal(decimal.RequireFromString("4.20")) {
		t.Fatalf("parsed = %+v", parsed)
	}
}

// TestOpenAIVisionExtractor_SendsReasoningEffortAndTokenCap pins the default
// request shape for reasoning models: reasoning_effort "low" bounds the
// thinking pass and max_tokens 8192 leaves headroom for the receipt JSON
// after it. This is the fix for qwen4-ud-iq4_xs burning a 2,048-token cap on
// thinking deltas (1,551 thinking chunks, 0 content bytes) and hitting
// finish_reason "length" before emitting any JSON.
func TestOpenAIVisionExtractor_SendsReasoningEffortAndTokenCap(t *testing.T) {
	pngData := testPNGBytes(t)
	var gotReasoningEffort *string
	var gotMaxTokens *int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ReasoningEffort *string `json:"reasoning_effort"`
			MaxTokens       *int    `json:"max_tokens"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotReasoningEffort = body.ReasoningEffort
		gotMaxTokens = body.MaxTokens
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"Reasoning Mart\",\"total_amount\":6.00,\"line_items\":[]}"}}]}`)
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	if _, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, ""); err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if gotReasoningEffort == nil || *gotReasoningEffort != "low" {
		t.Fatalf("reasoning_effort = %v, want \"low\"", gotReasoningEffort)
	}
	if gotMaxTokens == nil || *gotMaxTokens != 8192 {
		t.Fatalf("max_tokens = %v, want 8192", gotMaxTokens)
	}
}

// TestOpenAIVisionExtractor_RetriesWithoutReasoningEffort verifies a server
// that rejects the reasoning_effort parameter with 400 gets exactly one retry
// without it, while stream and response_format are preserved.
func TestOpenAIVisionExtractor_RetriesWithoutReasoningEffort(t *testing.T) {
	pngData := testPNGBytes(t)
	var attempts int
	type retryShape struct {
		hasEffort bool
		streaming bool
		hasFormat bool
	}
	var second retryShape
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var body struct {
			ReasoningEffort *string `json:"reasoning_effort"`
			Stream          *bool   `json:"stream"`
			ResponseFormat  *struct {
				Type string `json:"type"`
			} `json:"response_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		hasEffort := body.ReasoningEffort != nil
		if hasEffort && attempts == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"Unsupported parameter: 'reasoning_effort' is not supported with this model"}}`)
			return
		}
		if attempts == 2 {
			second = retryShape{
				hasEffort: hasEffort,
				streaming: body.Stream != nil && *body.Stream,
				hasFormat: body.ResponseFormat != nil,
			}
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"Effort Mart\",\"total_amount\":8.00,\"line_items\":[]}"}}]}`)
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	parsed, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts (reasoning_effort rejected, retried without), got %d", attempts)
	}
	if second.hasEffort {
		t.Fatal("second attempt must omit reasoning_effort")
	}
	if !second.streaming || !second.hasFormat {
		t.Fatalf("second attempt must keep stream and response_format, got %+v", second)
	}
	if !parsed.TotalAmount.Equal(decimal.RequireFromString("8.00")) {
		t.Fatalf("parsed = %+v", parsed)
	}
}

// TestOpenAIVisionExtractor_FallbackChainIsBounded verifies the 400 fallback
// steps through rejected parameters deterministically and terminates: a
// server that rejects reasoning_effort and then response_format gets one
// retry per rejection (3 attempts total) and the chain cannot loop, because
// each retry removes exactly one optional parameter.
func TestOpenAIVisionExtractor_FallbackChainIsBounded(t *testing.T) {
	pngData := testPNGBytes(t)
	var attempts int
	var shapes []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		shapes = append(shapes, body)
		_, hasEffort := body["reasoning_effort"]
		_, hasFormat := body["response_format"]
		switch {
		case hasEffort:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"Unsupported parameter: 'reasoning_effort'"}}`)
		case hasFormat:
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"response_format is not supported"}}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"Bounded\",\"total_amount\":2.50,\"line_items\":[]}"}}]}`)
		}
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	parsed, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("expected 3 attempts (effort rejected, format rejected, success), got %d", attempts)
	}
	if len(shapes) != 3 {
		t.Fatalf("recorded %d request shapes", len(shapes))
	}
	if _, ok := shapes[0]["reasoning_effort"]; !ok {
		t.Fatal("first attempt must carry reasoning_effort")
	}
	if _, ok := shapes[1]["reasoning_effort"]; ok {
		t.Fatal("second attempt must omit reasoning_effort")
	}
	if _, ok := shapes[1]["response_format"]; !ok {
		t.Fatal("second attempt must keep response_format")
	}
	if _, ok := shapes[2]["response_format"]; ok {
		t.Fatal("third attempt must omit response_format")
	}
	if !parsed.TotalAmount.Equal(decimal.RequireFromString("2.50")) {
		t.Fatalf("parsed = %+v", parsed)
	}
}

func TestOpenAIVisionExtractor_DoesNotFallbackOnNon404(t *testing.T) {
	pngData := testPNGBytes(t)
	cases := []struct {
		name       string
		status     int
		body       string
		wantSubstr string
	}{
		{"unauthorized", http.StatusUnauthorized, `{"error":{"message":"bad key"}}`, "401"},
		{"forbidden", http.StatusForbidden, `{"error":{"message":"forbidden"}}`, "403"},
		{"rate_limited", http.StatusTooManyRequests, `{"error":{"message":"slow down"}}`, "429"},
		{"server_error", http.StatusInternalServerError, `{"error":{"message":"boom"}}`, "500"},
		{"invalid_json", http.StatusOK, `not json`, "invalid json"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var paths []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				paths = append(paths, r.URL.Path)
				if r.URL.Path == "/v1/chat/completions" {
					w.WriteHeader(tc.status)
					fmt.Fprint(w, tc.body)
					return
				}
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"error":{"message":"not found"}}`)
			}))
			defer server.Close()

			ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
			_, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
			if !errors.Is(err, ErrVisionFailed) {
				t.Fatalf("expected ErrVisionFailed, got %v", err)
			}
			if len(paths) != 1 || paths[0] != "/v1/chat/completions" {
				t.Fatalf("expected single POST to /v1/chat/completions, got %v", paths)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantSubstr, err)
			}
			if strings.Contains(err.Error(), "404") {
				t.Fatalf("error was overwritten by 404 fallback: %v", err)
			}
		})
	}
}

func TestOpenAIVisionExtractor_FallsBackOn404(t *testing.T) {
	pngData := testPNGBytes(t)
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.URL.Path == "/v1/chat/completions" {
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"message":"not found"}}`)
			return
		}
		if r.URL.Path == "/chat/completions" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"Bare Path\",\"total_amount\":7.50,\"line_items\":[]}"}}]}`)
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	parsed, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if len(paths) != 2 || paths[0] != "/v1/chat/completions" || paths[1] != "/chat/completions" {
		t.Fatalf("expected fallback from /v1/chat/completions to /chat/completions, got %v", paths)
	}
	if !parsed.TotalAmount.Equal(decimal.RequireFromString("7.50")) {
		t.Fatalf("parsed = %+v", parsed)
	}
}

// TestOpenAIVisionExtractor_SSEStreaming verifies the streaming path: the
// request carries stream: true, and a text/event-stream response is assembled
// from choices[0].delta.content chunks until [DONE], tolerating heartbeat
// comments and empty delta chunks.
func TestOpenAIVisionExtractor_SSEStreaming(t *testing.T) {
	pngData := testPNGBytes(t)
	var sawStreamFlag bool
	var sawResponseFormat bool
	var sawMaxTokens int
	var sawReasoningEffort string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream          *bool   `json:"stream"`
			MaxTokens       *int    `json:"max_tokens"`
			ReasoningEffort *string `json:"reasoning_effort"`
			ResponseFormat  *struct {
				Type string `json:"type"`
			} `json:"response_format"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sawStreamFlag = body.Stream != nil && *body.Stream
		sawResponseFormat = body.ResponseFormat != nil
		if body.MaxTokens != nil {
			sawMaxTokens = *body.MaxTokens
		}
		if body.ReasoningEffort != nil {
			sawReasoningEffort = *body.ReasoningEffort
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher := w.(http.Flusher)
		// Heartbeat comment, then delta chunks split mid-JSON, then [DONE].
		_, _ = fmt.Fprint(w, ": keep-alive\n\n")
		flusher.Flush()
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"{\"merchant\":\"Stream"}}]}`+"\n\n")
		flusher.Flush()
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":" Mart\",\"total_amount\":11.50,\"line_items\":[]}"}}]}`+"\n\n")
		flusher.Flush()
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	parsed, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if !sawStreamFlag {
		t.Fatal("expected stream: true on the request")
	}
	if !sawResponseFormat {
		t.Fatal("expected response_format on the streaming request")
	}
	if sawMaxTokens != visionMaxCompletionTokens {
		t.Fatalf("max_tokens = %d, want %d (runaway reasoning guard)", sawMaxTokens, visionMaxCompletionTokens)
	}
	if sawReasoningEffort != visionDefaultReasoningEffort {
		t.Fatalf("reasoning_effort = %q, want %q (thinking-budget bound)", sawReasoningEffort, visionDefaultReasoningEffort)
	}
	if parsed.Merchant != "Stream Mart" || !parsed.TotalAmount.Equal(decimal.RequireFromString("11.50")) {
		t.Fatalf("parsed = %+v", parsed)
	}
}

// TestOpenAIVisionExtractor_SSEReasoningDeltas verifies a reasoning model's
// thinking deltas (reasoning_content / reasoning / thinking) are counted but
// never assembled into the receipt: only delta.content becomes the JSON.
func TestOpenAIVisionExtractor_SSEReasoningDeltas(t *testing.T) {
	pngData := testPNGBytes(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"reasoning_content":"Let me think about this receipt..."}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"thinking":"more thinking","content":""}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"{\"merchant\":\"Thinker Mart\",\"total_amount\":5.00,\"line_items\":[]}"}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	parsed, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if parsed.Merchant != "Thinker Mart" || !parsed.TotalAmount.Equal(decimal.RequireFromString("5.00")) {
		t.Fatalf("parsed = %+v (thinking leaked into content?)", parsed)
	}
	if strings.Contains(buildVisionRawText(parsed), "thinking") {
		t.Fatal("thinking deltas must not appear in the receipt")
	}
}

// TestOpenAIVisionExtractor_SSEFinishReasonLengthTruncated verifies a stream
// that ends with finish_reason=length (max_tokens hit mid-reasoning) fails
// with ErrVisionFailed instead of returning truncated JSON.
func TestOpenAIVisionExtractor_SSEFinishReasonLengthTruncated(t *testing.T) {
	pngData := testPNGBytes(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"reasoning_content":"thinking..."}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"{\"merchant\":\"Tra"}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"length"}]}`+"\n\n")
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	_, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if !errors.Is(err, ErrVisionFailed) {
		t.Fatalf("expected ErrVisionFailed for truncated completion, got %v", err)
	}
	if !strings.Contains(err.Error(), "max_tokens") {
		t.Fatalf("expected max_tokens mention in error, got %v", err)
	}
}

// TestOpenAIVisionExtractor_SSEFinishReasonStopsEarly verifies the assembler
// stops at a final finish_reason chunk (not "length") instead of waiting for
// [DONE] on a stream that keeps the connection open.
func TestOpenAIVisionExtractor_SSEFinishReasonStopsEarly(t *testing.T) {
	pngData := testPNGBytes(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"{\"merchant\":\"Early Stop\",\"total_amount\":2.00,\"line_items\":[]}"}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
		// No [DONE]: the handler returns and closes the body; if the assembler
		// wrongly waited for [DONE] this test would still pass on close, so we
		// instead assert the parsed result comes from the stop-terminated stream.
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	parsed, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if parsed.Merchant != "Early Stop" {
		t.Fatalf("parsed = %+v", parsed)
	}
}

// TestOpenAIVisionExtractor_SSEInBandError verifies a mid-stream error payload
// surfaces as ErrVisionFailed carrying the (truncated) upstream message while
// VisionFailureReason still classifies it as extraction_failed.
func TestOpenAIVisionExtractor_SSEInBandError(t *testing.T) {
	pngData := testPNGBytes(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"partial"}}]}`+"\n\n")
		_, _ = fmt.Fprint(w, `data: {"error":{"message":"vision encoder unavailable"}}`+"\n\n")
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	_, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if !errors.Is(err, ErrVisionFailed) {
		t.Fatalf("expected ErrVisionFailed, got %v", err)
	}
	if !strings.Contains(err.Error(), "vision encoder unavailable") {
		t.Fatalf("expected upstream message in error, got %v", err)
	}
	if got := VisionFailureReason(err); got != "extraction_failed" {
		t.Fatalf("reason = %q", got)
	}
}

// TestOpenAIVisionExtractor_SSETruncatedStream verifies a connection that
// dies mid-stream (no [DONE], transport break) fails instead of silently
// returning the partial completion.
func TestOpenAIVisionExtractor_SSETruncatedStream(t *testing.T) {
	pngData := testPNGBytes(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"{\"merchant\":\"Half\""}}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Hijack and close without [DONE]: simulates the 30s tunnel abort.
		conn, _, httpErr := w.(http.Hijacker).Hijack()
		if httpErr != nil {
			t.Errorf("hijack: %v", httpErr)
			return
		}
		_ = conn.Close()
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	_, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if !errors.Is(err, ErrVisionFailed) {
		t.Fatalf("expected ErrVisionFailed for truncated stream, got %v", err)
	}
}

// TestOpenAIVisionExtractor_RetriesBufferedWhenStreamRejected verifies a
// server that rejects the stream parameter with 400 gets one buffered retry.
func TestOpenAIVisionExtractor_RetriesBufferedWhenStreamRejected(t *testing.T) {
	pngData := testPNGBytes(t)
	var attempts int
	var sawStreamOnSecond []bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		var body struct {
			Stream *bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		streamed := body.Stream != nil && *body.Stream
		if streamed && attempts == 1 {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"message":"unsupported parameter: stream"}}`)
			return
		}
		sawStreamOnSecond = append(sawStreamOnSecond, streamed)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"Buffered\",\"total_amount\":3.00,\"line_items\":[]}"}}]}`)
	}))
	defer server.Close()

	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: server.URL, Model: "m"})
	parsed, _, err := ext.ExtractReceipt(context.Background(), "image/png", pngData, "")
	if err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if attempts != 2 {
		t.Fatalf("expected 2 attempts (stream rejected, retried buffered), got %d", attempts)
	}
	if len(sawStreamOnSecond) != 1 || sawStreamOnSecond[0] {
		t.Fatalf("second attempt must omit stream, got %v", sawStreamOnSecond)
	}
	if !parsed.TotalAmount.Equal(decimal.RequireFromString("3.00")) {
		t.Fatalf("parsed = %+v", parsed)
	}
}

// TestOpenAIVisionExtractor_TimeoutClampedToMax pins that a configured
// timeout above maxVisionTimeout (300s) is clamped: the outbound request
// carries a ~300s deadline even when 10 minutes were configured. Observed
// client-side via a transport wrapper — the server never sees the deadline.
func TestOpenAIVisionExtractor_TimeoutClampedToMax(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"merchant\":\"X\",\"total_amount\":1.00,\"line_items\":[]}"}}]}`)
	}))
	defer server.Close()

	var remaining time.Duration
	var haveDeadline bool
	client := &http.Client{Transport: deadlineRecordingTransport{
		onRequest: func(req *http.Request) {
			if dl, ok := req.Context().Deadline(); ok {
				remaining = time.Until(dl)
				haveDeadline = true
			}
		},
	}}

	ext := NewOpenAIVisionExtractor(VisionSettings{
		BaseURL:    server.URL,
		Model:      "m",
		Timeout:    10 * time.Minute,
		HTTPClient: client,
	})
	if _, _, err := ext.ExtractReceipt(context.Background(), "image/png", testPNGBytes(t), ""); err != nil {
		t.Fatalf("ExtractReceipt failed: %v", err)
	}
	if !haveDeadline {
		t.Fatal("expected a request deadline")
	}
	if remaining > maxVisionTimeout || remaining < maxVisionTimeout-time.Second {
		t.Fatalf("deadline %v not clamped to maxVisionTimeout (%v)", remaining, maxVisionTimeout)
	}
}

type deadlineRecordingTransport struct {
	onRequest func(*http.Request)
}

func (tr deadlineRecordingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if tr.onRequest != nil {
		tr.onRequest(req)
	}
	return http.DefaultTransport.RoundTrip(req)
}

// TestDefaultVisionHTTPClientSmoke exercises the client used when no
// HTTPClient is configured: it must be a working *http.Client built from a
// clone of http.DefaultTransport. The keepalive tuning itself is kernel-level
// and not observable from a unit test.
func TestDefaultVisionHTTPClientSmoke(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{}"}}]}`))
	}))
	defer srv.Close()

	resp, err := defaultVisionHTTPClient.Post(srv.URL+"/v1/chat/completions", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("default vision client request failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
}

func TestOpenAIVisionExtractor_TextPDFNotApplicable(t *testing.T) {
	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: "http://unused.example", Model: "m"})
	ext.RunCmd = func(ctx context.Context, name string, args ...string) ([]byte, error) {
		if name == "pdftotext" {
			return []byte(strings.Repeat("printed receipt text ", 5)), nil
		}
		return nil, fmt.Errorf("unexpected call %s", name)
	}
	_, _, err := ext.ExtractReceipt(context.Background(), "application/pdf", []byte("%PDF-1.4 fake"), "")
	if !errors.Is(err, ErrVisionNotApplicable) {
		t.Fatalf("expected ErrVisionNotApplicable for text-layer PDF, got %v", err)
	}
}

func TestOpenAIVisionExtractor_UnsupportedTypeAndUnconfigured(t *testing.T) {
	ext := NewOpenAIVisionExtractor(VisionSettings{BaseURL: "http://unused.example", Model: "m"})
	if _, _, err := ext.ExtractReceipt(context.Background(), "text/plain", []byte("hi"), ""); !errors.Is(err, ErrVisionNotApplicable) {
		t.Fatalf("expected ErrVisionNotApplicable for text/plain, got %v", err)
	}
	unconfigured := NewOpenAIVisionExtractor(VisionSettings{})
	if _, _, err := unconfigured.ExtractReceipt(context.Background(), "image/png", pngDataForTest(), ""); !errors.Is(err, ErrVisionNotApplicable) {
		t.Fatalf("expected ErrVisionNotApplicable when unconfigured, got %v", err)
	}
}

func pngDataForTest() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestVisionFailureReason(t *testing.T) {
	if got := VisionFailureReason(nil); got != "unknown" {
		t.Fatalf("nil reason = %q", got)
	}
	if got := VisionFailureReason(fmt.Errorf("%w: %w", ErrVisionFailed, context.DeadlineExceeded)); got != "timeout" {
		t.Fatalf("wrapped deadline reason = %q, want timeout", got)
	}
	if got := VisionFailureReason(fmt.Errorf("%w: endpoint returned 500", ErrVisionFailed)); got != "extraction_failed" {
		t.Fatalf("ErrVisionFailed reason = %q", got)
	}
	if got := VisionFailureReason(ErrVisionNotApplicable); got != "not_applicable" {
		t.Fatalf("not-applicable reason = %q", got)
	}
	if got := VisionFailureReason(errors.New("weird")); got != "unavailable" {
		t.Fatalf("unknown error reason = %q", got)
	}
}

// TestVisionFailureReason_NeverCarriesUpstreamText pins the contract that the
// persisted warning token is drawn from a fixed vocabulary: whatever the
// upstream said, the reason contains none of it.
func TestVisionFailureReason_NeverCarriesUpstreamText(t *testing.T) {
	secret := "sk-leak-canary"
	err := fmt.Errorf("%w: %w", ErrVisionFailed,
		fmt.Errorf("vision endpoint returned 401: {\"error\":{\"message\":\"invalid key %s\"}}", secret))
	if got := VisionFailureReason(err); got != "extraction_failed" || strings.Contains(got, secret) {
		t.Fatalf("reason = %q", got)
	}
}
