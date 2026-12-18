package temporal

import (
	"fmt"

	"github.com/google/uuid"
)

const (
	SignalTransactionsSynced = "transactions_synced"
	SignalReceiptResolved    = "receipt_resolved"
)

// ReceiptReconcileWorkflowID returns the deterministic Temporal workflow ID for a receipt,
// embedding workspaceID so status reads satisfy workspace authorization.
func ReceiptReconcileWorkflowID(workspaceID, receiptID uuid.UUID) string {
	return fmt.Sprintf("receipt-reconcile-%s-%s", workspaceID.String(), receiptID.String())
}

// ReceiptReparseWorkflowID returns the Temporal workflow ID for a forced reparse.
// Unlike the reconcile ID it carries a timestamp: a reparse is new work every
// time the user clicks Re-run Parser, and it must not collide with a
// still-running reconcile execution for the same receipt.
func ReceiptReparseWorkflowID(workspaceID, receiptID uuid.UUID, tsUnixNano int64) string {
	return fmt.Sprintf("receipt-reparse-%s-%s-%d", workspaceID.String(), receiptID.String(), tsUnixNano)
}
