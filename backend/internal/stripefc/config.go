package stripefc

import (
	"errors"
	"os"
	"strings"
)

// Config holds server-wide Stripe Financial Connections credentials.
// All three environment variables are required together; leaving all three
// unset disables Stripe Financial Connections cleanly without error.
type Config struct {
	SecretKey      string
	PublishableKey string
	WebhookSecret  string
	Enabled        bool
}

var ErrPartialConfig = errors.New("partial Stripe configuration: STRIPE_SECRET_KEY, STRIPE_PUBLISHABLE_KEY, and STRIPE_WEBHOOK_SECRET are all required")

// LoadConfigFromEnv loads opt-in Stripe Financial Connections configuration.
func LoadConfigFromEnv() (Config, error) {
	secretKey := strings.TrimSpace(os.Getenv("STRIPE_SECRET_KEY"))
	pubKey := strings.TrimSpace(os.Getenv("STRIPE_PUBLISHABLE_KEY"))
	webhookSecret := strings.TrimSpace(os.Getenv("STRIPE_WEBHOOK_SECRET"))

	if secretKey == "" && pubKey == "" && webhookSecret == "" {
		return Config{Enabled: false}, nil
	}
	if secretKey == "" || pubKey == "" || webhookSecret == "" {
		return Config{Enabled: false}, ErrPartialConfig
	}

	return Config{
		SecretKey:      secretKey,
		PublishableKey: pubKey,
		WebhookSecret:  webhookSecret,
		Enabled:        true,
	}, nil
}
