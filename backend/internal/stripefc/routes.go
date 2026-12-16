package stripefc

import (
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/go-chi/chi/v5"
)

func RegisterPublicRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Post("/api/v1/stripe/webhook", h.HandleWebhook)
}

func RegisterAdminRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Get("/api/v1/admin/stripe/overview", h.AdminOverview)
	r.Put("/api/v1/admin/stripe/workspaces/{workspaceId}/quota", h.UpdateWorkspaceQuota)
	r.Post("/api/v1/admin/stripe/accounts/{accountId}/refresh-balance", h.AdminRefreshBalance)
	r.Delete("/api/v1/admin/stripe/accounts/{accountId}", h.AdminDisconnectAccount)
}

func RegisterWorkspaceRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Route("/api/v1/stripe", func(r chi.Router) {
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/status", h.GetStatus)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/sessions", h.CreateSession)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/complete-link", h.CompleteLink)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/link-accounts", h.LinkAccounts)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/accounts/{accountId}/sync", h.TriggerAccountSync)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Delete("/accounts/{accountId}", h.RemoveAccount)
	})
}
