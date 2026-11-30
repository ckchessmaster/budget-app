package plaid

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// Config holds server-wide Plaid Developer credentials and environment settings.
type Config struct {
	ClientID   string
	Secret     string
	Env        string
	BaseURL    string
	WebhookURL string
	Enabled    bool
}

var (
	ErrPartialConfig     = errors.New("partial Plaid configuration: both PLAID_CLIENT_ID and PLAID_SECRET are required")
	ErrInvalidEnv        = errors.New("invalid PLAID_ENV: must be sandbox, development, or production")
	ErrInvalidWebhookURL = errors.New("invalid PLAID_WEBHOOK_URL: must start with http:// or https://")
)

func baseURLForEnv(env string) (string, error) {
	switch env {
	case "sandbox":
		return "https://sandbox.plaid.com", nil
	case "development":
		return "https://development.plaid.com", nil
	case "production":
		return "https://production.plaid.com", nil
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalidEnv, env)
	}
}

// LoadConfigFromEnv loads opt-in Plaid configuration.
// Leaving both PLAID_CLIENT_ID and PLAID_SECRET unset disables Plaid cleanly without error.
func LoadConfigFromEnv(appPublicURL string) (Config, error) {
	clientID := strings.TrimSpace(os.Getenv("PLAID_CLIENT_ID"))
	secret := strings.TrimSpace(os.Getenv("PLAID_SECRET"))
	env := strings.ToLower(strings.TrimSpace(os.Getenv("PLAID_ENV")))
	if env == "" {
		env = "sandbox"
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("PLAID_BASE_URL")), "/")
	webhookURL := strings.TrimSpace(os.Getenv("PLAID_WEBHOOK_URL"))

	if clientID == "" && secret == "" {
		return Config{Env: env, Enabled: false}, nil
	}
	if clientID == "" || secret == "" {
		return Config{Env: env, Enabled: false}, ErrPartialConfig
	}

	defaultBaseURL, err := baseURLForEnv(env)
	if err != nil {
		return Config{Env: env, Enabled: false}, err
	}
	if baseURL == "" {
		baseURL = defaultBaseURL
	}

	if webhookURL != "" {
		lower := strings.ToLower(webhookURL)
		if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") {
			return Config{Env: env, Enabled: false}, ErrInvalidWebhookURL
		}
	} else {
		trimmedPublic := strings.TrimRight(strings.TrimSpace(appPublicURL), "/")
		if strings.HasPrefix(strings.ToLower(trimmedPublic), "https://") {
			webhookURL = trimmedPublic + "/api/v1/plaid/webhook"
		}
	}

	return Config{
		ClientID:   clientID,
		Secret:     secret,
		Env:        env,
		BaseURL:    baseURL,
		WebhookURL: webhookURL,
		Enabled:    true,
	}, nil
}
