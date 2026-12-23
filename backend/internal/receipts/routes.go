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

	r.Route("/api/v1/receipts", func(r chi.Router) {
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/", h.ListReceipts)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/", h.CreateReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/upload", h.UploadReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/{id}", h.GetReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/{id}/raw", h.GetReceiptRawContent)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Patch("/{id}", h.UpdateReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/{id}/reparse", h.ReparseReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/{id}/match", h.TryMatchReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/{id}/link", h.LinkReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/{id}/unlink", h.UnlinkReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/{id}/apply-splits", h.ApplyReceiptSplits)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/{id}/keep-existing", h.KeepExistingCategories)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/{id}/convert", h.ConvertReceiptToManual)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/{id}/dismiss", h.DismissReceipt)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/{id}/attachments/{attachmentId}", h.GetAttachment)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Delete("/{id}/attachments/{attachmentId}", h.DeleteAttachment)
	})
}
