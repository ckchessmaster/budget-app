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
