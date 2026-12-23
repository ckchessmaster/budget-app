package privacy

import (
	"time"

	"github.com/google/uuid"
)

const (
	CardTypeSingleUse      = "SINGLE_USE"
	CardTypeMerchantLocked = "MERCHANT_LOCKED"
	CardTypeCategoryLocked = "CATEGORY_LOCKED"
	CardTypeUnlocked       = "UNLOCKED"
	CardTypeDigitalWallet  = "DIGITAL_WALLET"

	CardStateOpen   = "OPEN"
	CardStatePaused = "PAUSED"
	CardStateClosed = "CLOSED"

	DurationTransaction = "TRANSACTION"
	DurationForever     = "FOREVER"
	DurationMonthly     = "MONTHLY"
	DurationAnnually    = "ANNUALLY"

	TxResultApproved = "APPROVED"
	TxStatusPending  = "PENDING"
	TxStatusSettled  = "SETTLED"
	TxStatusVoided   = "VOIDED"
)

// CeilWholeDollarCents rounds a positive cent amount up to the next whole dollar
// (in cents) and clamps non-positive values to 0. Privacy.com spend limits must
// be whole dollars represented in integer cents.
func CeilWholeDollarCents(cents int64) int64 {
	if cents <= 0 {
		return 0
	}
	dollars := cents / 100
	if cents%100 > 0 {
		dollars++
	}
	return dollars * 100
}

// Connection represents a workspace's Privacy.com integration settings.
type Connection struct {
	ID                    uuid.UUID  `json:"id"`
	WorkspaceID           uuid.UUID  `json:"workspace_id"`
	ConnectedByUserID     *uuid.UUID `json:"connected_by_user_id,omitempty"`
	IsEnabled             bool       `json:"is_enabled"`
	ShowDeclinedInCatchup bool       `json:"show_declined_in_catchup"`
	ClearingAccountID     *uuid.UUID `json:"clearing_account_id,omitempty"`
	LastSyncedAt          *time.Time `json:"last_synced_at,omitempty"`
	LastSyncStatus        string     `json:"last_sync_status"`
	LastSyncError         *string    `json:"last_sync_error,omitempty"`
	SyncCursorBegin       *time.Time `json:"sync_cursor_begin,omitempty"`
	HasWebhookSecret      bool       `json:"has_webhook_secret"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// Card is the local database projection of a Privacy.com virtual card.
type Card struct {
	ID                    uuid.UUID  `json:"id"`
	WorkspaceID           uuid.UUID  `json:"workspace_id"`
	CardToken             string     `json:"card_token"`
	LastFour              string     `json:"last_four"`
	Memo                  string     `json:"memo"`
	Hostname              string     `json:"hostname"`
	CardType              string     `json:"card_type"`
	State                 string     `json:"state"`
	SpendLimitCents       int64      `json:"spend_limit_cents"`
	SpendLimitDuration    string     `json:"spend_limit_duration"`
	CategoryID            *uuid.UUID `json:"category_id"`
	CategoryName          *string    `json:"category_name,omitempty"`
	SyncEnvelopeLimit     bool       `json:"sync_envelope_limit"`
	AutoPauseWhenDepleted bool       `json:"auto_pause_when_depleted"`
	PausedByApp           bool       `json:"paused_by_app"`
	IsSpentSingleUse      bool       `json:"is_spent_single_use"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// DeclinedNotice represents an undismissed declined authorization surfaced in Catch Up.
type DeclinedNotice struct {
	ID                 uuid.UUID `json:"id"`
	PrivacyTxToken     string    `json:"privacy_tx_token"`
	CardToken          string    `json:"card_token"`
	CardMemo           string    `json:"card_memo"`
	CardLastFour       string    `json:"card_last_four"`
	AmountCents        int64     `json:"amount_cents"`
	Result             string    `json:"result"`
	MerchantDescriptor string    `json:"merchant_descriptor"`
	MerchantMCC        *string   `json:"merchant_mcc,omitempty"`
	TransactedAt       time.Time `json:"transacted_at"`
}

// RemoteCard models a card returned by Privacy.com API v1.
type RemoteCard struct {
	Token              string `json:"token"`
	LastFour           string `json:"last_four"`
	Memo               string `json:"memo"`
	Hostname           string `json:"hostname"`
	Type               string `json:"type"`
	State              string `json:"state"`
	SpendLimit         int64  `json:"spend_limit"`
	SpendLimitDuration string `json:"spend_limit_duration"`
	Created            string `json:"created"`
}

// RemoteMerchant models merchant metadata on a Privacy.com transaction.
type RemoteMerchant struct {
	Descriptor string `json:"descriptor"`
	MCC        string `json:"mcc"`
	AcceptorID string `json:"acceptor_id"`
	City       string `json:"city"`
	State      string `json:"state"`
}

// RemoteTransaction models a transaction returned by Privacy.com API v1 or webhooks.
type RemoteTransaction struct {
	Token         string         `json:"token"`
	Amount        int64          `json:"amount"`
	SettledAmount int64          `json:"settled_amount"`
	Result        string         `json:"result"`
	Status        string         `json:"status"`
	Created       string         `json:"created"`
	Settled       *string        `json:"settled"`
	Card          RemoteCard     `json:"card"`
	Merchant      RemoteMerchant `json:"merchant"`
	Events        []struct {
		Token   string `json:"token"`
		Type    string `json:"type"`
		Result  string `json:"result"`
		Amount  int64  `json:"amount"`
		Created string `json:"created"`
	} `json:"events"`
}

// CreateRemoteCardRequest is the payload sent to POST /v1/cards.
type CreateRemoteCardRequest struct {
	Type               string `json:"type"`
	Memo               string `json:"memo"`
	SpendLimit         int64  `json:"spend_limit"`
	SpendLimitDuration string `json:"spend_limit_duration"`
	State              string `json:"state,omitempty"`
}

// UpdateRemoteCardRequest is the payload sent to PATCH /v1/cards/{card_token}.
type UpdateRemoteCardRequest struct {
	State              *string `json:"state,omitempty"`
	Memo               *string `json:"memo,omitempty"`
	SpendLimit         *int64  `json:"spend_limit,omitempty"`
	SpendLimitDuration *string `json:"spend_limit_duration,omitempty"`
}

// EffectiveAmountCents returns the settled amount in cents when settled and positive, else authorization amount.
func (t RemoteTransaction) EffectiveAmountCents() int64 {
	if t.Status == TxStatusSettled && t.SettledAmount > 0 {
		return t.SettledAmount
	}
	return t.Amount
}
