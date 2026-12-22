package privacy

import (
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/go-chi/chi/v5"
)

func RegisterPublicRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Post("/api/v1/privacy/webhook/{workspaceId}", h.HandleWebhook)
}

func RegisterWorkspaceRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Route("/api/v1/privacy", func(r chi.Router) {
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/status", h.GetStatus)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/connect", h.Connect)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Patch("/settings", h.UpdateSettings)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Delete("/", h.Disconnect)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/sync", h.TriggerSync)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/cards", h.ListCards)
		r.With(middleware.RequireRole(middleware.RoleOwner)).
			Post("/cards", h.CreateCard)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Patch("/cards/{cardToken}", h.UpdateCard)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
			Get("/declined", h.ListDeclined)
		r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
			Post("/declined/{id}/dismiss", h.DismissDeclined)
	})
}
