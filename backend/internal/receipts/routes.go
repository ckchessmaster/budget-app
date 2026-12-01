package receipts

import (
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/go-chi/chi/v5"
)

func RegisterPublicRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Post("/api/v1/webhooks/receipts", h.HandleInboundWebhook)
}

func RegisterWorkspaceRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
		Get("/api/v1/workspace/receipt-settings", h.GetReceiptSettings)
	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
		Post("/api/v1/workspace/receipt-settings/dismiss-verification", h.DismissVerificationCode)
}
