package plaid

import (
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/go-chi/chi/v5"
)

func RegisterPublicRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Post("/api/v1/plaid/webhook", h.HandleWebhook)
}

func RegisterAdminRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Get("/api/v1/admin/plaid/overview", h.AdminOverview)
	r.Put("/api/v1/admin/plaid/settings", h.UpdateAdminSettings)
	r.Put("/api/v1/admin/plaid/workspaces/{workspaceId}/quota", h.UpdateWorkspaceQuota)
	r.Delete("/api/v1/admin/plaid/items/{itemId}", h.AdminRevokeItem)
}

func RegisterWorkspaceRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Route("/api/v1/plaid", func(r chi.Router) {
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/status", h.GetStatus)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/link-token", h.CreateLinkToken)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/link-events", h.LogLinkEvent)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/exchange", h.ExchangePublicToken)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/items/{itemId}/link-accounts", h.LinkAccounts)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/items/{itemId}/reconnected", h.MarkReconnected)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/items/{itemId}/sync", h.TriggerItemSync)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Delete("/items/{itemId}", h.RemoveItem)
	})
}
