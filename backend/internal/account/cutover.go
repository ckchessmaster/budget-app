package account

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

var ErrInvalidCutoverDate = errors.New("cutover_date must be YYYY-MM-DD")

// ParseCutoverDate parses an optional YYYY-MM-DD string into a UTC midnight date.
func ParseCutoverDate(raw *string) (*time.Time, error) {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil, nil
	}
	parsed, err := time.Parse("2006-01-02", strings.TrimSpace(*raw))
	if err != nil {
		return nil, ErrInvalidCutoverDate
	}
	out := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC)
	return &out, nil
}

// ComputeFeedCutoverDate resolves the effective feed cutover date for an account being
// (re)linked to a bank feed. An explicit override wins; otherwise the cutover is seven
// days before the latest persisted POSTED bank-feed date, leaving a one-week overlap
// window for cross-provider in-place adoption. A nil latestPosted (no history yet) yields nil.
func ComputeFeedCutoverDate(latestPosted *time.Time, override *time.Time) *time.Time {
	if override != nil {
		c := override.UTC()
		out := time.Date(c.Year(), c.Month(), c.Day(), 0, 0, 0, 0, time.UTC)
		return &out
	}
	if latestPosted == nil {
		return nil
	}
	latest := latestPosted.UTC()
	out := time.Date(latest.Year(), latest.Month(), latest.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, -7)
	return &out
}

// ResolveFeedCutoverDate queries the latest POSTED BANK_FEED transaction date for an
// existing budget account and resolves its effective feed_cutover_date.
func ResolveFeedCutoverDate(
	ctx context.Context,
	tx pgx.Tx,
	workspaceID, accountID uuid.UUID,
	override *time.Time,
) (*time.Time, error) {
	if override != nil {
		return ComputeFeedCutoverDate(nil, override), nil
	}
	var latestPosted *time.Time
	if err := tx.QueryRow(ctx, `
		SELECT MAX(transaction_date)
		FROM transactions
		WHERE workspace_id = $1 AND account_id = $2
		  AND origin = 'BANK_FEED' AND status = 'POSTED'
	`, workspaceID, accountID).Scan(&latestPosted); err != nil {
		return nil, err
	}
	return ComputeFeedCutoverDate(latestPosted, nil), nil
}
