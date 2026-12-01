package receipts

import (
	"os"
	"strings"
)

// Config controls inbound receipt email webhook ingestion and alias formatting.
type Config struct {
	Enabled       bool
	WebhookSecret string
	Domain        string
}

// LoadConfigFromEnv loads receipt ingestion configuration from environment variables.
// Leaving RECEIPT_WEBHOOK_SECRET (and legacy CLOUDFLARE_WEBHOOK_SECRET) unset disables
// inbound webhook ingestion cleanly while keeping workspace alias generation active.
func LoadConfigFromEnv() Config {
	secret := strings.TrimSpace(os.Getenv("RECEIPT_WEBHOOK_SECRET"))
	if secret == "" {
		secret = strings.TrimSpace(os.Getenv("CLOUDFLARE_WEBHOOK_SECRET"))
	}

	domain := strings.TrimSpace(os.Getenv("RECEIPT_DOMAIN"))
	if domain == "" {
		domain = "receipts.yourdomain.com"
	}

	return Config{
		Enabled:       secret != "",
		WebhookSecret: secret,
		Domain:        domain,
	}
}
