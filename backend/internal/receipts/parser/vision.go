package parser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

var (
	// ErrVisionNotApplicable reports that this attachment cannot benefit from a
	// vision model (text-layer PDFs, unsupported types). Callers fall back to the
	// local OCR pipeline without counting it as a vision failure.
	ErrVisionNotApplicable = errors.New("vision extraction not applicable")
	// ErrVisionFailed wraps transport, timeout, and payload failures from the
	// vision endpoint. Callers fall back to the local pipeline.
	ErrVisionFailed = errors.New("vision extraction failed")
)

// VisionExtractor extracts structured receipt data through an OpenAI-compatible
// vision endpoint. rawText is a human-readable summary of the extraction, kept
// so "View OCR Text" / "View Raw Text" stays informative when the vision path wins.
type VisionExtractor interface {
	ExtractReceipt(ctx context.Context, contentType string, data []byte, merchantHint string) (*ParsedReceipt, string, error)
}

// VisionSettings configures the OpenAI-compatible extractor. The API key is
// decrypted in memory by the worker only and must never be logged, placed in
// Temporal payloads, or returned through error strings.
type VisionSettings struct {
	BaseURL string
	Model   string
	APIKey  string
	// Timeout bounds a single chat/completions call. Values above
	// maxVisionTimeout are clamped: ParseReceiptActivity has a 7-minute
	// StartToCloseTimeout and the local OCR fallback still has to fit inside it.
	// HTTPClient must not impose a shorter Client.Timeout than this: request
	// cancellation is driven by the context, and a client-level timeout would
	// cut slow vision prefill off regardless of the configured value.
	Timeout    time.Duration
	HTTPClient *http.Client
}

const (
	// The activity budget is the real ceiling: ParseReceiptActivity has a
	// 7-minute StartToCloseTimeout and the local OCR fallback (itself bounded
	// at 60s) still has to fit inside it after a vision attempt.
	maxVisionTimeout     = 300 * time.Second
	defaultVisionTimeout = 45 * time.Second
	// visionPDFTextThreshold matches the local extractor: fewer than 20
	// non-whitespace characters from pdftotext means the PDF is a scan.
	visionPDFTextThreshold = 20
	// visionMaxPDFPages caps how many rendered pages are sent to the model so a
	// long scan cannot blow up the token budget or the request body.
	visionMaxPDFPages = 3
	// visionSSEMaxBytes caps a streamed completion body; a receipt JSON object
	// is orders of magnitude smaller than this.
	visionSSEMaxBytes = 4 << 20
	// visionMaxCompletionTokens caps the completion so a reasoning model cannot
	// burn the whole timeout budget on an endless thinking loop (observed:
	// 7,423 tokens of a 195,924-token thinking budget at 25 tok/s, mid-thought
	// when the deadline fired). Reasoning models also send
	// visionDefaultReasoningEffort to bound the thinking pass; 8,192 leaves
	// room for low-effort reasoning plus a verbose receipt layout without
	// letting a runaway generation consume the entire phase.
	visionMaxCompletionTokens = 8192
	// visionDefaultReasoningEffort is sent as reasoning_effort on every chat
	// completions request. Reasoning models (qwen4-ud-iq4_xs et al.) otherwise
	// spend the whole completion budget on thinking deltas and hit
	// finish_reason "length" before emitting any content (observed: 1,551
	// thinking chunks, 0 content bytes at a 2,048-token cap). "low" keeps the
	// thinking pass short enough that the receipt JSON still fits inside the
	// cap. Servers that reject the parameter are retried once without it
	// (see postChatCompletion's 400 fallback).
	visionDefaultReasoningEffort = "low"
)

// OpenAIVisionExtractor talks to any OpenAI-compatible /chat/completions
// endpoint (OpenAI, Ollama, vLLM, LM Studio, gateways) with receipt images.
type OpenAIVisionExtractor struct {
	settings VisionSettings
	// RunCmd executes pdftoppm for scanned-PDF rendering; nil uses os/exec.
	RunCmd func(ctx context.Context, name string, args ...string) ([]byte, error)
}

func NewOpenAIVisionExtractor(settings VisionSettings) *OpenAIVisionExtractor {
	return &OpenAIVisionExtractor{settings: settings}
}

// visionKeepAlive is the TCP keepalive probe period for the default vision
// HTTP client. The LAN path to the self-hosted vision gateway drops
// connections that carry no packets for 30 seconds: every unexpected-EOF
// failure died at 30.008-30.013s with zero response bytes, and the ingress
// logged a 499 with 0 upstream bytes while this client was still waiting out
// its own (much longer) timeout. Go's default keepalive period is 30s, so the
// first probe lands at exactly the moment the path's idle timer fires - a race
// this client always loses by milliseconds. Probing every 10s keeps the flow
// non-idle through the whole vision prefill, which can legitimately run for
// minutes on a cold start.
const visionKeepAlive = 10 * time.Second

// defaultVisionHTTPClient is used by requestCompletion when no HTTPClient is
// configured. It clones http.DefaultTransport (keeping its proxy, HTTP/2, and
// timeout settings) and only shortens the dialer's TCP keepalive period.
var defaultVisionHTTPClient = newVisionHTTPClient()

func newVisionHTTPClient() *http.Client {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return &http.Client{}
	}
	transport := base.Clone()
	transport.DialContext = (&net.Dialer{
		Timeout:   30 * time.Second, // matches http.DefaultTransport
		KeepAlive: visionKeepAlive,
	}).DialContext
	return &http.Client{Transport: transport}
}

// NormalizeVisionBaseURL trims whitespace and trailing slashes so callers can
// concatenate endpoint paths without doubling separators.
func NormalizeVisionBaseURL(raw string) string {
	return strings.TrimRight(strings.TrimSpace(raw), "/")
}

// chatCompletionsCandidates lists endpoint URLs to try in order. An explicit
// /v1 suffix is respected; otherwise the /v1-prefixed path is tried first with
// the bare path as a fallback for servers that mount the API at the root.
func chatCompletionsCandidates(base string) []string {
	b := NormalizeVisionBaseURL(base)
	if b == "" {
		return nil
	}
	if strings.HasSuffix(b, "/v1") {
		return []string{b + "/chat/completions"}
	}
	return []string{b + "/v1/chat/completions", b + "/chat/completions"}
}

// ModelsCandidates lists the GET /models URLs a connectivity probe tries, in order.
func ModelsCandidates(base string) []string {
	b := NormalizeVisionBaseURL(base)
	if b == "" {
		return nil
	}
	if strings.HasSuffix(b, "/v1") {
		return []string{b + "/models"}
	}
	return []string{b + "/v1/models", b + "/models"}
}

func (e *OpenAIVisionExtractor) ExtractReceipt(
	ctx context.Context,
	contentType string,
	data []byte,
	merchantHint string,
) (*ParsedReceipt, string, error) {
	if e == nil || strings.TrimSpace(e.settings.BaseURL) == "" || strings.TrimSpace(e.settings.Model) == "" {
		return nil, "", fmt.Errorf("%w: vision endpoint not configured", ErrVisionNotApplicable)
	}
	if len(data) == 0 {
		return nil, "", ErrVisionNotApplicable
	}
	slog.Info("vision extraction starting",
		"model", e.settings.Model, "content_type", contentType, "bytes", len(data),
		"max_tokens", visionMaxCompletionTokens)

	ct := normalizeImageContentType(contentType)
	timeout := e.settings.Timeout
	if timeout <= 0 {
		timeout = defaultVisionTimeout
	}
	if timeout > maxVisionTimeout {
		timeout = maxVisionTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var (
		images []visionImageData
		method string
		err    error
	)
	switch {
	case strings.HasPrefix(ct, "image/"):
		images, err = prepareVisionImages(ct, data)
		method = "vision_llm"
	case ct == "application/pdf":
		images, err = prepareVisionPDFPages(ctx, e.run, data)
		method = "vision_pdf"
	default:
		return nil, "", fmt.Errorf("%w: %s", ErrVisionNotApplicable, ct)
	}
	if err != nil {
		return nil, "", err
	}
	if len(images) == 0 {
		return nil, "", ErrVisionNotApplicable
	}

	content, pErr := e.requestCompletion(ctx, images, merchantHint)
	if pErr != nil {
		return nil, "", pErr
	}

	parsed, convErr := parsedReceiptFromVisionJSON(content, method, merchantHint)
	if convErr != nil {
		return nil, "", convErr
	}
	return parsed, buildVisionRawText(parsed), nil
}

type visionImageData struct {
	mimeType string
	base64   string
}

func (e *OpenAIVisionExtractor) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if e.RunCmd != nil {
		return e.RunCmd(ctx, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.Output()
}

// prepareVisionImages EXIF-rotates, downscales, and JPEG-encodes a phone photo
// for the vision model. Tall thermal slips stay readable at a 1600px longest
// edge without blowing up VRAM or the request body.
func prepareVisionImages(ct string, data []byte) ([]visionImageData, error) {
	jpeg, mime, err := prepareImageForVision(ct, data)
	if err != nil {
		return nil, fmt.Errorf("%w: image prep: %v", ErrVisionFailed, err)
	}
	return []visionImageData{{mimeType: mime, base64: base64.StdEncoding.EncodeToString(jpeg)}}, nil
}

// prepareVisionPDFPages renders a scanned PDF (a PDF whose native text layer is
// empty) to JPEG pages via pdftoppm. Text-layer PDFs return
// ErrVisionNotApplicable so the cheaper local pdftotext pipeline handles them.
func prepareVisionPDFPages(ctx context.Context, run func(context.Context, string, ...string) ([]byte, error), data []byte) ([]visionImageData, error) {
	tmpDir, err := mkTempDir()
	if err != nil {
		return nil, err
	}
	defer func() { _ = cleanupTempDir(tmpDir) }()

	pdfPath := filepath.Join(tmpDir, "receipt.pdf")
	if wErr := writeTempFile(pdfPath, data); wErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrVisionFailed, wErr)
	}

	if out, pdfErr := run(ctx, "pdftotext", "-layout", pdfPath, "-"); pdfErr == nil {
		if countNonWhitespace(strings.TrimSpace(string(out))) >= visionPDFTextThreshold {
			// Native text layer: the local extractor parses it far more cheaply.
			return nil, fmt.Errorf("%w: pdf has a text layer", ErrVisionNotApplicable)
		}
	}

	prefix := filepath.Join(tmpDir, "page")
	if _, ppmErr := run(ctx, "pdftoppm", "-png", "-gray", "-r", "150", "-f", "1", "-l", fmt.Sprint(visionMaxPDFPages), pdfPath, prefix); ppmErr != nil {
		return nil, fmt.Errorf("%w: pdftoppm: %v", ErrVisionFailed, ppmErr)
	}
	matches, globErr := filepath.Glob(prefix + "-*.png")
	if globErr != nil {
		return nil, fmt.Errorf("%w: %v", ErrVisionFailed, globErr)
	}
	sort.Strings(matches)

	var images []visionImageData
	for _, imgPath := range matches {
		pngBytes, rErr := readFileLimited(imgPath, 20<<20)
		if rErr != nil {
			continue
		}
		jpeg, _, pErr := prepareImageForVision("image/png", pngBytes)
		if pErr != nil {
			jpeg = pngBytes // undecodable page: send the raw render through
		}
		mime := "image/jpeg"
		if bytes.HasPrefix(jpeg, []byte("\x89PNG")) {
			mime = "image/png"
		}
		images = append(images, visionImageData{mimeType: mime, base64: base64.StdEncoding.EncodeToString(jpeg)})
	}
	if len(images) == 0 {
		return nil, fmt.Errorf("%w: no pages rendered from pdf", ErrVisionFailed)
	}
	return images, nil
}

const visionSystemPrompt = `You are a receipt-parsing assistant for a personal budgeting app. You receive one or more images of a paper or thermal receipt and must return ONLY a single JSON object, no prose, no markdown fences, with exactly these keys:
{
  "merchant": string,            // store name as printed
  "order_id": string,            // order/transaction/receipt number as printed, else ""
  "order_date": string,          // YYYY-MM-DD if determinable, else ""
  "subtotal": number,            // as printed, else 0
  "tax_amount": number,          // total sales tax as printed, else 0
  "shipping_amount": number,     // shipping/delivery/handling as printed, else 0
  "discount_amount": number,     // total savings/discounts as printed, else 0
  "total_amount": number,        // final charged total as printed, else 0
  "line_items": [ {"description": string, "amount": number, "quantity": int} ],
  "tenders": [ {"type": string, "amount": number} ]  // type: "card" | "cash" | "gift_card" | "store_credit" | "other"
}
Rules:
- Transcribe printed item descriptions literally. Do NOT expand abbreviations, fix OCR-style garbling by guessing, or invent products that are not printed.
- Report numbers exactly as printed. Amounts are plain decimals (no currency symbols, no thousands separators). Use a comma only as the decimal separator if that is what is printed; otherwise use a period.
- Weighed produce lines like "3.38 LB @ 1.00 LB / 0.50   1.69 N" are ONE line item whose amount is the trailing line total (1.69), with the printed description.
- Ignore barcodes/UPC digits, register headers (ST#/OP#/TE#/TR#), loyalty text, ads, and address blocks as line items.
- Report gift cards, store credit, and card payments in "tenders" exactly as printed; do not merge or re-base them.
- Skip subtotal/tax/total lines in "line_items"; they belong in the top-level total keys.
- If a value is unreadable, use "" or 0 rather than guessing.`

type visionChatMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type visionChatContentPart struct {
	Type     string       `json:"type"`
	Text     string       `json:"text,omitempty"`
	ImageURL *visionImage `json:"image_url,omitempty"`
}

type visionImage struct {
	URL string `json:"url"`
}

type visionChatRequest struct {
	Model           string              `json:"model"`
	Messages        []visionChatMessage `json:"messages"`
	Temperature     float64             `json:"temperature"`
	Stream          bool                `json:"stream,omitempty"`
	MaxTokens       int                 `json:"max_tokens,omitempty"`
	ResponseFormat  *visionRespFormat   `json:"response_format,omitempty"`
	ReasoningEffort string              `json:"reasoning_effort,omitempty"`
}

type visionRespFormat struct {
	Type string `json:"type"`
}

type visionChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// visionStreamChunk is one SSE chunk of a streamed chat completion: the
// incremental content lives in choices[0].delta.content. Servers may also
// surface transport-level failures as an in-band error payload, and
// reasoning models stream their thinking in a separate delta field (which we
// count for progress logging but never assemble into the receipt).
type visionStreamChunk struct {
	Choices []struct {
		Delta        visionStreamDelta `json:"delta"`
		FinishReason string            `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

type visionStreamDelta struct {
	Content      string `json:"content"`
	Reasoning    string `json:"reasoning_content"`
	ReasoningAlt string `json:"reasoning"`
	Thinking     string `json:"thinking"`
}

// requestCompletion posts the images to the configured endpoint, retrying once
// without reasoning_effort (some servers reject it), once without
// response_format (some local servers reject it), once buffered when the
// server rejects streaming, and once at the next candidate URL on 404.
// Requests are sent with stream: true so the connection carries SSE chunks
// during slow vision prefill instead of going idle (idle tunnels/proxies
// abort the connection at their own idle timeout).
func (e *OpenAIVisionExtractor) requestCompletion(ctx context.Context, images []visionImageData, merchantHint string) (string, error) {
	client := e.settings.HTTPClient
	if client == nil {
		client = defaultVisionHTTPClient
	}

	userText := "Extract this receipt into the JSON schema from your instructions."
	if hint := strings.TrimSpace(merchantHint); hint != "" {
		userText += fmt.Sprintf(" The user labeled the merchant as %q; use it when the printed header is unreadable.", hint)
	}

	var parts []visionChatContentPart
	parts = append(parts, visionChatContentPart{Type: "text", Text: userText})
	for _, img := range images {
		parts = append(parts, visionChatContentPart{
			Type: "image_url",
			ImageURL: &visionImage{
				URL: "data:" + img.mimeType + ";base64," + img.base64,
			},
		})
	}
	userContent, cErr := json.Marshal(parts)
	if cErr != nil {
		return "", fmt.Errorf("%w: %v", ErrVisionFailed, cErr)
	}

	candidates := chatCompletionsCandidates(e.settings.BaseURL)
	if len(candidates) == 0 {
		return "", fmt.Errorf("%w: invalid base url", ErrVisionNotApplicable)
	}

	var lastErr error
	for _, endpoint := range candidates {
		// response_format, stream, reasoning_effort: all three optional
		// parameters on by default; each is dropped on a 400 that names it.
		content, err := e.postChatCompletion(ctx, client, endpoint, userContent, true, true, true)
		if err == nil {
			return content, nil
		}
		var notFound *visionStatusError
		if errors.As(err, &notFound) && notFound.code == http.StatusNotFound {
			lastErr = err
			continue // try the bare /chat/completions path
		}
		// A rejected response_format is retried inside postChatCompletion;
		// anything else is terminal — do not fall through to the bare
		// /chat/completions candidate and overwrite lastErr.
		lastErr = err
		if errors.Is(err, ctx.Err()) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			// Double %w keeps the context error identifiable for VisionFailureReason.
			return "", fmt.Errorf("%w: %w", ErrVisionFailed, err)
		}
		break
	}
	if lastErr == nil {
		lastErr = errors.New("no vision endpoint candidates")
	}
	return "", fmt.Errorf("%w: %w", ErrVisionFailed, lastErr)
}

// VisionFailureReason maps a vision error to a short, fixed, user-displayable
// token for receipts.parse_warnings. Raw transport messages, endpoint URLs, and
// upstream error bodies are deliberately never included: that text is persisted
// on a row workspace users can see, while the full error stays in server logs.
func VisionFailureReason(err error) string {
	switch {
	case err == nil:
		return "unknown"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, ErrVisionNotApplicable):
		return "not_applicable"
	case errors.Is(err, ErrVisionFailed):
		return "extraction_failed"
	default:
		return "unavailable"
	}
}

type visionStatusError struct {
	code int
	msg  string
}

func (e *visionStatusError) Error() string {
	return fmt.Sprintf("vision endpoint returned %d: %s", e.code, e.msg)
}

// postChatCompletion posts one chat completion attempt to endpoint. The three
// trailing flags select the optional request parameters (response_format,
// stream, reasoning_effort). A 400 whose body names a rejected optional
// parameter retries once with that parameter omitted; every retry removes
// exactly one optional parameter, so the chain is bounded at four attempts
// per endpoint and cannot loop.
func (e *OpenAIVisionExtractor) postChatCompletion(
	ctx context.Context,
	client *http.Client,
	endpoint string,
	userContent json.RawMessage,
	withResponseFormat bool,
	stream bool,
	withReasoningEffort bool,
) (string, error) {
	body := visionChatRequest{
		Model:       e.settings.Model,
		Temperature: 0,
		Stream:      stream,
		MaxTokens:   visionMaxCompletionTokens,
		Messages: []visionChatMessage{
			{Role: "system", Content: mustJSON(visionSystemPrompt)},
			{Role: "user", Content: userContent},
		},
	}
	if withResponseFormat {
		body.ResponseFormat = &visionRespFormat{Type: "json_object"}
	}
	if withReasoningEffort {
		body.ReasoningEffort = visionDefaultReasoningEffort
	}
	payload, mErr := json.Marshal(body)
	if mErr != nil {
		return "", fmt.Errorf("%w: %v", ErrVisionFailed, mErr)
	}

	req, rErr := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if rErr != nil {
		return "", fmt.Errorf("%w: %v", ErrVisionFailed, rErr)
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(e.settings.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}

	resp, doErr := client.Do(req)
	if doErr != nil {
		// Double %w keeps transport/timeout causes identifiable for
		// VisionFailureReason while the full message stays log-only.
		return "", fmt.Errorf("%w: %w", ErrVisionFailed, doErr)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode >= 400 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if resp.StatusCode == http.StatusBadRequest && (stream || withResponseFormat || withReasoningEffort) && looksLikeUnsupportedParam(raw) {
			lower := strings.ToLower(string(raw))
			switch {
			case withReasoningEffort && strings.Contains(lower, "reasoning_effort"):
				// Server rejects the reasoning_effort parameter; retry once
				// without it, keeping streaming and response_format.
				return e.postChatCompletion(ctx, client, endpoint, userContent, withResponseFormat, stream, false)
			case stream && strings.Contains(lower, "stream"):
				// Server rejects the stream parameter; retry once buffered.
				// (stream=false omits the field entirely.)
				return e.postChatCompletion(ctx, client, endpoint, userContent, withResponseFormat, false, withReasoningEffort)
			case withResponseFormat:
				// Some local servers (older Ollama, some gateways) reject
				// response_format; retry once without it and extract fenced
				// JSON, keeping the streaming request.
				return e.postChatCompletion(ctx, client, endpoint, userContent, false, stream, withReasoningEffort)
			}
		}
		return "", &visionStatusError{code: resp.StatusCode, msg: truncateString(strings.TrimSpace(string(raw)), 200)}
	}

	if stream && isEventStreamContentType(resp.Header.Get("Content-Type")) {
		started := time.Now()
		slog.Info("vision completion streaming",
			"model", e.settings.Model, "endpoint", endpoint, "max_tokens", visionMaxCompletionTokens,
			"reasoning_effort", body.ReasoningEffort)
		content, sErr := assembleVisionSSECompletion(resp.Body)
		slog.Info("vision completion stream finished",
			"model", e.settings.Model, "duration_ms", time.Since(started).Milliseconds(),
			"content_bytes", len(content), "error", sErr)
		return content, sErr
	}

	// Non-streaming response (server ignored stream: true, or this is the
	// buffered retry): parse the whole completion as one JSON object.
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	var chatResp visionChatResponse
	if jErr := json.Unmarshal(raw, &chatResp); jErr != nil {
		return "", fmt.Errorf("%w: invalid json response", ErrVisionFailed)
	}
	if chatResp.Error != nil && strings.TrimSpace(chatResp.Error.Message) != "" {
		return "", &visionStatusError{code: resp.StatusCode, msg: truncateString(chatResp.Error.Message, 200)}
	}
	if len(chatResp.Choices) == 0 || strings.TrimSpace(chatResp.Choices[0].Message.Content) == "" {
		return "", fmt.Errorf("%w: empty completion", ErrVisionFailed)
	}
	return chatResp.Choices[0].Message.Content, nil
}

func isEventStreamContentType(contentType string) bool {
	return strings.Contains(strings.ToLower(contentType), "text/event-stream")
}

// assembleVisionSSECompletion consumes a text/event-stream chat completion and
// returns the assembled content: it accumulates choices[0].delta.content from
// every "data:" line until [DONE] or a final finish_reason chunk, tolerating
// comment/heartbeat lines, keep-alive chunks, and reasoning-model thinking
// deltas (counted, never assembled), and fails on an in-band error payload or
// a transport break. The scanner error keeps the context cause identifiable
// for VisionFailureReason (a deadline shows up as "timeout").
func assembleVisionSSECompletion(body io.Reader) (string, error) {
	var b strings.Builder
	var chunks, thinkingChunks int
	var lastLog time.Time
	var finishReason string
	scanner := bufio.NewScanner(io.LimitReader(body, visionSSEMaxBytes))
	// A single chunk can carry a large delta; default 64KB lines are too small.
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") {
			continue // keep-alive comment or blank separator
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk visionStreamChunk
		if jErr := json.Unmarshal([]byte(data), &chunk); jErr != nil {
			continue // ignore malformed/partial payloads between heartbeats
		}
		if chunk.Error != nil && strings.TrimSpace(chunk.Error.Message) != "" {
			// In-band stream failure: keep the classifier contract (fixed
			// token only) and leave the raw message log-only via the error.
			return "", fmt.Errorf("%w: upstream stream error: %s", ErrVisionFailed,
				truncateString(strings.TrimSpace(chunk.Error.Message), 200))
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		chunks++
		delta := chunk.Choices[0].Delta
		if th := delta.Reasoning + delta.ReasoningAlt + delta.Thinking; th != "" {
			thinkingChunks++
		}
		// Progress heartbeat: a reasoning model can stream thinking deltas for
		// minutes before any receipt content appears; a log every 30s keeps the
		// attempt observable in Loki without spamming per-chunk lines.
		if now := time.Now(); now.Sub(lastLog) >= 30*time.Second {
			lastLog = now
			slog.Info("vision stream progress",
				"chunks", chunks, "thinking_chunks", thinkingChunks,
				"content_bytes", b.Len(), "finish_reason", finishReason)
		}
		b.WriteString(delta.Content)
		if fr := chunk.Choices[0].FinishReason; fr != "" {
			finishReason = fr
			if fr != "length" {
				break // final chunk received; the rest of the stream is padding
			}
		}
	}
	if sErr := scanner.Err(); sErr != nil {
		return "", fmt.Errorf("%w: %w", ErrVisionFailed, sErr)
	}
	if finishReason == "length" {
		// The completion hit max_tokens mid-reasoning: the assembled JSON is
		// truncated. Fail explicitly so the caller falls back to local OCR
		// instead of persisting a partial receipt.
		return "", fmt.Errorf("%w: completion truncated at max_tokens (%d thinking chunks)",
			ErrVisionFailed, thinkingChunks)
	}
	if strings.TrimSpace(b.String()) == "" {
		return "", fmt.Errorf("%w: empty completion", ErrVisionFailed)
	}
	return b.String(), nil
}

func looksLikeUnsupportedParam(raw []byte) bool {
	lower := strings.ToLower(string(raw))
	return strings.Contains(lower, "response_format") ||
		strings.Contains(lower, "reasoning_effort") ||
		strings.Contains(lower, "unsupported") ||
		strings.Contains(lower, "unknown field") ||
		strings.Contains(lower, "unrecognized")
}

func mustJSON(s string) json.RawMessage {
	b, _ := json.Marshal(s)
	return b
}

func mkTempDir() (string, error) { return os.MkdirTemp("", "receipt-vision-*") }

func cleanupTempDir(dir string) error { return os.RemoveAll(dir) }

func writeTempFile(path string, data []byte) error { return os.WriteFile(path, data, 0600) }

func readFileLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, maxBytes))
}

// visionReceiptJSON mirrors the schema the system prompt demands. Amounts are
// `any` because models return numbers and strings interchangeably.
type visionReceiptJSON struct {
	Merchant       string `json:"merchant"`
	OrderID        string `json:"order_id"`
	OrderDate      string `json:"order_date"`
	Subtotal       any    `json:"subtotal"`
	TaxAmount      any    `json:"tax_amount"`
	ShippingAmount any    `json:"shipping_amount"`
	DiscountAmount any    `json:"discount_amount"`
	TotalAmount    any    `json:"total_amount"`
	LineItems      []struct {
		Description string `json:"description"`
		Amount      any    `json:"amount"`
		Quantity    int    `json:"quantity"`
	} `json:"line_items"`
	Tenders []struct {
		Type   string `json:"type"`
		Amount any    `json:"amount"`
	} `json:"tenders"`
}

// parsedReceiptFromVisionJSON converts the model's JSON into a ParsedReceipt,
// applying the deterministic post-processing the plan requires: split-tender
// rebasing, ValidateTotals, and a hard "nothing usable" rejection so callers
// fall back to local OCR instead of persisting an empty receipt.
func parsedReceiptFromVisionJSON(content, method, merchantHint string) (*ParsedReceipt, error) {
	jsonText := extractJSONBlock(content)
	if jsonText == "" {
		return nil, fmt.Errorf("%w: response contained no JSON object", ErrVisionFailed)
	}
	var v visionReceiptJSON
	if uErr := json.Unmarshal([]byte(jsonText), &v); uErr != nil {
		return nil, fmt.Errorf("%w: response JSON invalid: %v", ErrVisionFailed, uErr)
	}

	p := &ParsedReceipt{
		Merchant:    normalizeMerchantName(strings.TrimSpace(v.Merchant)),
		OrderID:     strings.TrimSpace(v.OrderID),
		ParseMethod: method,
	}
	if p.Merchant == "" {
		p.Merchant = normalizeMerchantName(strings.TrimSpace(merchantHint))
	}
	if d, ok := parseReceiptDate(v.OrderDate); ok {
		p.OrderDate = d
	}

	for _, item := range v.LineItems {
		desc := truncateDesc(strings.TrimSpace(item.Description))
		if desc == "" || isSummaryOrNonItemLine(desc) {
			continue
		}
		amt, ok := parseVisionAmount(item.Amount)
		if !ok || !amt.IsPositive() {
			continue
		}
		qty := item.Quantity
		if qty <= 0 {
			qty = 1
		}
		p.LineItems = append(p.LineItems, LineItem{Description: desc, Amount: amt.Round(2), Quantity: qty})
	}
	if sub, ok := parseVisionAmount(v.Subtotal); ok {
		p.Subtotal = sub.Round(2)
	}
	if tax, ok := parseVisionAmount(v.TaxAmount); ok {
		p.TaxAmount = tax.Round(2)
	}
	if ship, ok := parseVisionAmount(v.ShippingAmount); ok {
		p.ShippingAmount = ship.Round(2)
	}
	if disc, ok := parseVisionAmount(v.DiscountAmount); ok {
		p.DiscountAmount = disc.Round(2)
	}
	if total, ok := parseVisionAmount(v.TotalAmount); ok {
		p.TotalAmount = total.Round(2)
	}

	// Split-tender rebasing, identical in effect to the Walmart parser: the
	// printed TOTAL includes gift-card/store-credit money, but only the card
	// portion is what the bank will ever charge.
	var gift, card decimal.Decimal
	haveGift, haveCard := false, false
	for _, t := range v.Tenders {
		amt, ok := parseVisionAmount(t.Amount)
		if !ok || !amt.IsPositive() {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(t.Type)) {
		case "gift_card", "giftcard", "store_credit", "ebt":
			gift = gift.Add(amt)
			haveGift = true
		case "card", "debit", "credit", "visa", "mastercard", "amex", "discover":
			card = card.Add(amt)
			haveCard = true
		}
	}
	if haveGift && haveCard {
		p.TotalAmount = card.Round(2)
		p.DiscountAmount = p.DiscountAmount.Add(gift).Round(2)
		p.Warnings = append(p.Warnings, fmt.Sprintf(
			"split tender detected: %s gift card/store credit applied, %s charged to card",
			gift.StringFixed(2), card.StringFixed(2),
		))
	}

	if !p.TotalAmount.IsPositive() && len(p.LineItems) > 0 {
		sum := decimal.Zero
		for _, it := range p.LineItems {
			sum = sum.Add(it.Amount)
		}
		p.TotalAmount = sum.Add(p.TaxAmount).Add(p.ShippingAmount).Sub(p.DiscountAmount).Round(2)
	}

	if !p.TotalAmount.IsPositive() && len(p.LineItems) == 0 {
		return nil, fmt.Errorf("%w: model returned no usable receipt data", ErrVisionFailed)
	}

	ValidateTotals(p)
	return p, nil
}

// extractJSONBlock pulls the first JSON object out of a completion, tolerating
// markdown fences and prose wrappers some servers emit despite the prompt.
func extractJSONBlock(content string) string {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "```") {
		if idx := strings.Index(trimmed, "\n"); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[idx+1:])
		}
		if idx := strings.LastIndex(trimmed, "```"); idx >= 0 {
			trimmed = strings.TrimSpace(trimmed[:idx])
		}
	}
	if strings.HasPrefix(trimmed, "{") {
		return trimmed
	}
	start := strings.Index(trimmed, "{")
	end := strings.LastIndex(trimmed, "}")
	if start >= 0 && end > start {
		return trimmed[start : end+1]
	}
	return ""
}

// parseVisionAmount accepts JSON numbers, numeric strings, and currency-decorated
// strings ("$1,234.56", "1.234,56"-adjacent OCR styles) and normalizes them.
func parseVisionAmount(v any) (decimal.Decimal, bool) {
	switch t := v.(type) {
	case nil:
		return decimal.Zero, false
	case float64:
		if t <= 0 {
			return decimal.Zero, false
		}
		return decimal.NewFromFloat(t).Round(2), true
	case int:
		if t <= 0 {
			return decimal.Zero, false
		}
		return decimal.NewFromInt(int64(t)), true
	case string:
		return parseFlexibleMoneyString(t)
	default:
		return decimal.Zero, false
	}
}

// parseFlexibleMoneyString normalizes a model- or OCR-produced money string:
// strips currency symbols and whitespace, then resolves comma/dot ambiguity
// ("1,234.56" → 1234.56, "3,27" → 3.27).
func parseFlexibleMoneyString(s string) (decimal.Decimal, bool) {
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case '$', '€', '£', ' ', '\t', '\n', '\r', '\u00a0':
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if cleaned == "" {
		return decimal.Zero, false
	}
	negative := strings.HasPrefix(cleaned, "-") || strings.HasPrefix(cleaned, "(")
	cleaned = strings.Trim(cleaned, "-()")

	normalized := normalizedDecimalString(cleaned)
	d, err := decimal.NewFromString(normalized)
	if err != nil {
		return decimal.Zero, false
	}
	if negative {
		d = d.Neg()
	}
	return d, true
}

// normalizedDecimalString resolves a string containing both commas and periods
// as US format (commas are thousands separators), and a comma-only string by
// treating a trailing 2-digit group as the decimal fraction.
func normalizedDecimalString(s string) string {
	if strings.Contains(s, ".") {
		return strings.ReplaceAll(s, ",", "")
	}
	if !strings.Contains(s, ",") {
		return s
	}
	parts := strings.Split(s, ",")
	if len(parts) == 2 && len(parts[1]) == 2 {
		return parts[0] + "." + parts[1]
	}
	// Multiple comma groups or a non-2-digit tail: commas are thousands
	// separators ("1,234" → 1234).
	allThree := len(parts) > 1
	for _, p := range parts[1:] {
		if len(p) != 3 {
			allThree = false
			break
		}
	}
	if allThree {
		return strings.ReplaceAll(s, ",", "")
	}
	return strings.ReplaceAll(s, ",", ".")
}

// buildVisionRawText renders a readable summary of the extraction so the receipt
// card's "View OCR Text" stays useful when the vision path produced the parse.
func buildVisionRawText(p *ParsedReceipt) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	if p.Merchant != "" {
		b.WriteString(p.Merchant)
		b.WriteString("\n")
	}
	if !p.OrderDate.IsZero() {
		b.WriteString(p.OrderDate.Format("2006-01-02"))
		b.WriteString("\n")
	}
	if p.OrderID != "" {
		b.WriteString("Order #: ")
		b.WriteString(p.OrderID)
		b.WriteString("\n")
	}
	for _, it := range p.LineItems {
		b.WriteString(it.Description)
		if it.Quantity > 1 {
			b.WriteString(fmt.Sprintf(" x%d", it.Quantity))
		}
		b.WriteString("  ")
		b.WriteString(it.Amount.StringFixed(2))
		b.WriteString("\n")
	}
	if len(p.LineItems) > 0 {
		b.WriteString("\n")
	}
	if p.Subtotal.IsPositive() {
		b.WriteString("Subtotal: ")
		b.WriteString(p.Subtotal.StringFixed(2))
		b.WriteString("\n")
	}
	if p.TaxAmount.IsPositive() {
		b.WriteString("Tax: ")
		b.WriteString(p.TaxAmount.StringFixed(2))
		b.WriteString("\n")
	}
	if p.ShippingAmount.IsPositive() {
		b.WriteString("Shipping: ")
		b.WriteString(p.ShippingAmount.StringFixed(2))
		b.WriteString("\n")
	}
	if p.DiscountAmount.IsPositive() {
		b.WriteString("Discount: ")
		b.WriteString(p.DiscountAmount.StringFixed(2))
		b.WriteString("\n")
	}
	if p.TotalAmount.IsPositive() {
		b.WriteString("TOTAL: ")
		b.WriteString(p.TotalAmount.StringFixed(2))
		b.WriteString("\n")
	}
	for _, w := range p.Warnings {
		b.WriteString("Warning: ")
		b.WriteString(w)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}
