package insights

import (
	"github.com/ckchessmaster/budget-app/backend/internal/middleware"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func RegisterRoutes(r chi.Router, pool *pgxpool.Pool, scheduler ...SnapshotScheduler) {
	var sched SnapshotScheduler
	if len(scheduler) > 0 {
		sched = scheduler[0]
	}
	h := NewHandler(pool, sched)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
		Get("/api/v1/insights/pulse", h.GetPulse)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
		Get("/api/v1/insights/balance-sheet", h.GetBalanceSheet)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
		Get("/api/v1/insights/drift-and-merchants", h.GetDriftAndMerchants)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember, middleware.RoleReadOnly)).
		Get("/api/v1/insights/debt-paydown", h.GetDebtPaydown)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
		Put("/api/v1/insights/essentials", h.UpdateEssentials)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
		Post("/api/v1/insights/manual-items", h.CreateManualItem)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
		Patch("/api/v1/insights/manual-items/{id}", h.UpdateManualItem)

	r.With(middleware.RequireRole(middleware.RoleOwner, middleware.RoleMember)).
		Delete("/api/v1/insights/manual-items/{id}", h.DeleteManualItem)
}
