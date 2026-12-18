package admin

import "github.com/go-chi/chi/v5"

func RegisterPublicRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Get("/api/v1/signup/validate", h.ValidateSignupInvite)
	r.Post("/api/v1/signup/redeem", h.RedeemSignupInvite)
}

func RegisterAdminRoutes(r chi.Router, h *Handler) {
	if h == nil {
		return
	}
	r.Post("/api/v1/admin/invitations", h.CreateInvitation)
	r.Get("/api/v1/admin/invitations", h.ListInvitations)
	r.Delete("/api/v1/admin/invitations/{id}", h.RevokeInvitation)

	r.Get("/api/v1/admin/users", h.ListUsers)
	r.Patch("/api/v1/admin/users/{userId}/status", h.UpdateUserStatus)
	r.Delete("/api/v1/admin/users/{userId}", h.DeleteUser)

	r.Get("/api/v1/admin/workspaces", h.ListWorkspaces)
	r.Delete("/api/v1/admin/workspaces/{workspaceId}", h.DeleteWorkspace)
	r.Get("/api/v1/admin/health", h.GetHealth)
	r.Delete("/api/v1/admin/health/schedules/{scheduleId}", h.DeleteTemporalSchedule)

	r.Get("/api/v1/admin/receipt-vision", h.GetReceiptVisionSettings)
	r.Put("/api/v1/admin/receipt-vision", h.UpdateReceiptVisionSettings)
	r.Post("/api/v1/admin/receipt-vision/test", h.TestReceiptVision)
}
