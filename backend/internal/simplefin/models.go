package simplefin

import (
	"strings"
	"time"
)

// NormalizeOrgKey returns a canonical institution key from a SimpleFIN org's
// domain or name (lowercased, trimmed). Returns "" if both are empty.
func NormalizeOrgKey(domain, name string) string {
	if d := strings.ToLower(strings.TrimSpace(domain)); d != "" {
		return d
	}
	return strings.ToLower(strings.TrimSpace(name))
}

type AccountOrgDTO struct {
	Domain  string `json:"domain,omitempty"`
	Name    string `json:"name,omitempty"`
	SfinURL string `json:"sfin-url,omitempty"`
}

type AccountDTO struct {
	ID               string           `json:"id"`
	Name             string           `json:"name"`
	Currency         string           `json:"currency"`
	Balance          string           `json:"balance"`
	AvailableBalance string           `json:"available-balance,omitempty"`
	BalanceDate      int64            `json:"balance-date,omitempty"`
	Org              *AccountOrgDTO   `json:"org,omitempty"`
	Transactions     []TransactionDTO `json:"transactions,omitempty"`
}

type TransactionDTO struct {
	ID           string `json:"id"`
	AccountID    string `json:"account"`
	Posted       int64  `json:"posted"`
	TransactedAt int64  `json:"transacted_at,omitempty"`
	Amount       string `json:"amount"`
	Description  string `json:"description"`
	Pending      bool   `json:"pending"`
}

type DataResponse struct {
	Errors       []string         `json:"errors,omitempty"`
	Accounts     []AccountDTO     `json:"accounts"`
	Transactions []TransactionDTO `json:"transactions,omitempty"`
}

type ProbeMode string

const (
	ProbeModeBalancesOnly ProbeMode = "balances_only"
	ProbeModeFull         ProbeMode = "full"
)

type ProbeOptions struct {
	Mode         ProbeMode
	LookbackDays int
	StartDate    time.Time
}

type ProbeResponse struct {
	HTTPStatus       int
	LatencyMS        int64
	RequestURL       string
	RetryAfterSecs   int
	Data             *DataResponse
	DecodeError      string
	RawBody          string
	RawBodyTruncated bool
}
