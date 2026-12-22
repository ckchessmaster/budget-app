package privacy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
)

// ExtractWebhookSignature reads X-Privacy-HMAC, falling back to X-Lithic-HMAC.
func ExtractWebhookSignature(h http.Header) string {
	if sig := strings.TrimSpace(h.Get("X-Privacy-HMAC")); sig != "" {
		return sig
	}
	return strings.TrimSpace(h.Get("X-Lithic-HMAC"))
}

// VerifyWebhookSignature performs constant-time HMAC-SHA256 verification of rawBody
// against headerSig using secret. Accepts both base64 and hex encoded signatures.
// Fails closed when secret or headerSig is empty.
func VerifyWebhookSignature(rawBody []byte, headerSig, secret string) bool {
	if strings.TrimSpace(secret) == "" {
		return false
	}
	sig := strings.TrimSpace(headerSig)
	if sig == "" {
		return false
	}

	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(rawBody)
	expected := mac.Sum(nil)

	if decoded, err := base64.StdEncoding.DecodeString(sig); err == nil && len(decoded) == sha256.Size {
		if hmac.Equal(expected, decoded) {
			return true
		}
	}
	if decoded, err := hex.DecodeString(sig); err == nil && len(decoded) == sha256.Size {
		if hmac.Equal(expected, decoded) {
			return true
		}
	}
	return false
}
