package privacy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"testing"
)

func TestVerifyWebhookSignature(t *testing.T) {
	body := []byte(`{"token":"tx-123","amount":1842}`)
	secret := "whsec_test_privacy"

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	sum := mac.Sum(nil)
	hexSig := hex.EncodeToString(sum)
	b64Sig := base64.StdEncoding.EncodeToString(sum)

	if !VerifyWebhookSignature(body, hexSig, secret) {
		t.Fatal("expected valid hex signature to pass")
	}
	if !VerifyWebhookSignature(body, b64Sig, secret) {
		t.Fatal("expected valid base64 signature to pass")
	}
	if VerifyWebhookSignature(body, "", secret) {
		t.Fatal("expected missing signature to fail when secret is set")
	}
	if VerifyWebhookSignature([]byte(`{"token":"tampered"}`), hexSig, secret) {
		t.Fatal("expected tampered body to fail")
	}
	if VerifyWebhookSignature(body, hexSig, "") {
		t.Fatal("expected empty secret to fail closed")
	}
	if VerifyWebhookSignature(body, "", "") {
		t.Fatal("expected empty secret and signature to fail closed")
	}
	if VerifyWebhookSignature(body, hexSig, "   ") {
		t.Fatal("expected whitespace-only secret to fail closed")
	}

	h := http.Header{}
	h.Set("X-Lithic-HMAC", hexSig)
	if got := ExtractWebhookSignature(h); got != hexSig {
		t.Fatalf("expected fallback X-Lithic-HMAC, got %q", got)
	}
	h.Set("X-Privacy-HMAC", b64Sig)
	if got := ExtractWebhookSignature(h); got != b64Sig {
		t.Fatalf("expected X-Privacy-HMAC precedence, got %q", got)
	}
}
