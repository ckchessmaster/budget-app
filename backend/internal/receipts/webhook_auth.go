package receipts

import (
	"crypto/subtle"
	"strings"
)

// VerifyWebhookSecret performs a constant-time comparison of the configured webhook
// secret against the X-Webhook-Secret header supplied on an inbound request.
func VerifyWebhookSecret(expected, provided string) bool {
	exp := strings.TrimSpace(expected)
	prov := strings.TrimSpace(provided)
	if exp == "" || prov == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(exp), []byte(prov)) == 1
}
