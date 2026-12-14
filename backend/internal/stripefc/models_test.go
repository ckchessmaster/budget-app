package stripefc

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/account"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadConfigFromEnv(t *testing.T) {
	t.Setenv("STRIPE_SECRET_KEY", "")
	t.Setenv("STRIPE_PUBLISHABLE_KEY", "")
	t.Setenv("STRIPE_WEBHOOK_SECRET", "")

	cfg, err := LoadConfigFromEnv()
	require.NoError(t, err)
	assert.False(t, cfg.Enabled)

	t.Setenv("STRIPE_SECRET_KEY", "sk_test_123")
	_, err = LoadConfigFromEnv()
	require.ErrorIs(t, err, ErrPartialConfig)

	t.Setenv("STRIPE_PUBLISHABLE_KEY", "pk_test_123")
	_, err = LoadConfigFromEnv()
	require.ErrorIs(t, err, ErrPartialConfig)

	t.Setenv("STRIPE_WEBHOOK_SECRET", "whsec_123")
	cfg, err = LoadConfigFromEnv()
	require.NoError(t, err)
	assert.True(t, cfg.Enabled)
	assert.Equal(t, "sk_test_123", cfg.SecretKey)
	assert.Equal(t, "pk_test_123", cfg.PublishableKey)
	assert.Equal(t, "whsec_123", cfg.WebhookSecret)
}

func TestLedgerAmountFromStripe(t *testing.T) {
	assert.True(t, LedgerAmountFromStripe(-1250).Equal(decimal.RequireFromString("-12.50")))
	assert.True(t, LedgerAmountFromStripe(420000).Equal(decimal.RequireFromString("4200.00")))
	assert.True(t, LedgerAmountFromStripe(0).Equal(decimal.RequireFromString("0.00")))
}

func TestMapStripeAccountType(t *testing.T) {
	assert.Equal(t, account.Checking, MapStripeAccountType("cash", "checking"))
	assert.Equal(t, account.Savings, MapStripeAccountType("cash", "savings"))
	assert.Equal(t, account.CreditCard, MapStripeAccountType("credit", "credit_card"))
	assert.Equal(t, account.Loan, MapStripeAccountType("credit", "line_of_credit"))
	assert.Equal(t, account.Loan, MapStripeAccountType("credit", "mortgage"))
	assert.Equal(t, account.Investment, MapStripeAccountType("investment", "other"))
	assert.Equal(t, account.Checking, MapStripeAccountType("other", "other"))
}

func TestNormalizeInstitutionName(t *testing.T) {
	assert.Equal(t, "chase", NormalizeInstitutionName("  Chase  "))
	assert.Equal(t, "bank of america", NormalizeInstitutionName("Bank of America"))
}

func TestConstructWebhookEvent(t *testing.T) {
	secret := "whsec_test_secret"
	c := NewClient(Config{
		SecretKey:      "sk_test_123",
		PublishableKey: "pk_test_123",
		WebhookSecret:  secret,
		Enabled:        true,
	})

	payload := []byte(`{"id":"evt_1","object":"event","api_version":"2020-08-27","type":"financial_connections.account.refreshed_transactions","data":{"object":{"id":"fca_1","status":"active"}}}`)
	ts := time.Now().Unix()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(fmt.Sprintf("%d.%s", ts, string(payload))))
	sig := fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))

	ev, err := c.ConstructWebhookEvent(payload, sig)
	require.NoError(t, err)
	assert.Equal(t, "financial_connections.account.refreshed_transactions", string(ev.Type))

	_, err = c.ConstructWebhookEvent(payload, "t=123,v1=deadbeef")
	require.Error(t, err)
}
