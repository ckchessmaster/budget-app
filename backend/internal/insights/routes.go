package insights

import (
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func RegisterRoutes(r chi.Router, pool *pgxpool.Pool) {
	h := NewHandler(pool)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
		Get("/api/v1/insights/pulse", h.GetPulse)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
		Put("/api/v1/insights/essentials", h.UpdateEssentials)
}
