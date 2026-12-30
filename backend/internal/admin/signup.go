package admin

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/ckchessmaster/budget-app/backend/internal/idp"
	"github.com/ckchessmaster/budget-app/backend/pkg/db"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// ValidateSignupInvite validates a raw platform invite token via GET /api/v1/signup/validate?invite=...
func (h *Handler) ValidateSignupInvite(w http.ResponseWriter, r *http.Request) {
	rawToken := strings.TrimSpace(r.URL.Query().Get("invite"))
	if rawToken == "" {
		writeErr(w, http.StatusBadRequest, "invite_required")
		return
	}
	tokenHash := hashInviteToken(rawToken)

	tx, err := db.BeginPlatformInviteTokenTx(r.Context(), h.pool, tokenHash)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_validate_invite")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var (
		status         string
		expiresAt      time.Time
		recipientEmail string
	)
	err = tx.QueryRow(r.Context(), `
		SELECT status::text, expires_at, recipient_email
		FROM platform_invitations
		WHERE token_hash = $1
	`, tokenHash).Scan(&status, &expiresAt, &recipientEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "invitation_not_found")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_validate_invite")
		return
	}

	effective := effectiveInviteStatus(status, expiresAt, time.Now().UTC())
	switch effective {
	case "REDEEMED":
		writeErr(w, http.StatusConflict, "invitation_already_redeemed")
		return
	case "REVOKED":
		writeErr(w, http.StatusConflict, "invitation_revoked")
		return
	case "EXPIRED":
		writeErr(w, http.StatusGone, "invitation_expired")
		return
	}

	resp := map[string]any{
		"valid":      true,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
	}
	if strings.TrimSpace(recipientEmail) != "" {
		resp["email"] = recipientEmail
	}
	writeJSON(w, http.StatusOK, resp)
}

// RedeemSignupInvite validates a platform invite token, checks that the email is not
// already registered in Postgres or Authentik, mints or reuses a single-use Authentik
// enrollment invitation (handling 404 gracefully if deleted in Authentik), records
// authentik_invitation_pk + enrolling_email, and returns the enrollment URL.
//
// The invite remains ACTIVE until the user completes enrollment and signs in via OIDC,
// when EnsureActivePlatformUser creates platform_users and marks the invite REDEEMED.
func (h *Handler) RedeemSignupInvite(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
		Email string `json:"email"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}

	rawToken := strings.TrimSpace(req.Token)
	if rawToken == "" {
		writeErr(w, http.StatusBadRequest, "token_required")
		return
	}
	if !isValidEmail(req.Email) {
		writeErr(w, http.StatusBadRequest, "invalid_email")
		return
	}
	normalizedEmail := strings.ToLower(strings.TrimSpace(req.Email))
	tokenHash := hashInviteToken(rawToken)

	tx, err := db.BeginPlatformAdminSerializableTx(r.Context(), h.pool)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_redeem_invite")
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()

	var (
		invID          uuid.UUID
		status         string
		expiresAt      time.Time
		recipientEmail string
		existingAKPK   string
		enrollingEmail string
	)
	err = tx.QueryRow(r.Context(), `
		SELECT id, status::text, expires_at,
		       COALESCE(recipient_email, ''),
		       COALESCE(authentik_invitation_pk, ''),
		       COALESCE(enrolling_email, '')
		FROM platform_invitations
		WHERE token_hash = $1
		FOR UPDATE
	`, tokenHash).Scan(&invID, &status, &expiresAt, &recipientEmail, &existingAKPK, &enrollingEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "invitation_not_found")
		return
	}
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40001" {
			writeErr(w, http.StatusConflict, "invitation_already_redeemed")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_redeem_invite")
		return
	}

	effective := effectiveInviteStatus(status, expiresAt, time.Now().UTC())
	switch effective {
	case "REDEEMED":
		writeErr(w, http.StatusConflict, "invitation_already_redeemed")
		return
	case "REVOKED":
		writeErr(w, http.StatusConflict, "invitation_revoked")
		return
	case "EXPIRED":
		writeErr(w, http.StatusGone, "invitation_expired")
		return
	}

	if strings.TrimSpace(recipientEmail) != "" && !strings.EqualFold(normalizedEmail, strings.TrimSpace(recipientEmail)) {
		writeErr(w, http.StatusForbidden, "email_mismatch")
		return
	}
	// Lock open single-use invites to the first email that starts enrollment so a
	// second email cannot mint a second Authentik account or hijack redemption attribution.
	if strings.TrimSpace(enrollingEmail) != "" && !strings.EqualFold(normalizedEmail, strings.TrimSpace(enrollingEmail)) {
		writeErr(w, http.StatusConflict, "invitation_already_claimed")
		return
	}

	var emailExists bool
	if err := tx.QueryRow(r.Context(), `
		SELECT EXISTS(SELECT 1 FROM platform_users WHERE LOWER(email) = LOWER($1))
	`, normalizedEmail).Scan(&emailExists); err != nil {
		writeErr(w, http.StatusInternalServerError, "failed_to_check_existing_user")
		return
	}
	if emailExists {
		writeErr(w, http.StatusConflict, "email_already_registered")
		return
	}

	idpExists, err := h.idpAdmin.EmailExists(r.Context(), normalizedEmail)
	if err != nil {
		slog.Error("failed to check existing user in identity provider during signup", "invitation_id", invID, "email", normalizedEmail, "error", err)
		writeErr(w, http.StatusBadGateway, "identity_provider_error")
		return
	}
	if idpExists {
		writeErr(w, http.StatusConflict, "email_already_registered")
		return
	}

	nextURL := idp.BuildSafeReturnURL(h.appPublicURL, "/login?next="+url.QueryEscape("/budget"))
	inv, err := h.idpAdmin.EnsureEnrollmentInvitation(r.Context(), existingAKPK, normalizedEmail, expiresAt, nextURL)
	if err != nil {
		switch {
		case errors.Is(err, idp.ErrEmailAlreadyExists):
			writeErr(w, http.StatusConflict, "email_already_registered")
		case errors.Is(err, idp.ErrInvitationEmailMismatch):
			writeErr(w, http.StatusConflict, "invitation_already_claimed")
		default:
			slog.Error("failed to ensure enrollment invitation in identity provider during signup", "invitation_id", invID, "email", normalizedEmail, "error", err)
			writeErr(w, http.StatusBadGateway, "identity_provider_error")
		}
		return
	}

	cleanupNewInvitation := func() {
		if !inv.Reused && strings.TrimSpace(inv.InvitationPK) != "" {
			if delErr := h.idpAdmin.DeleteInvitation(r.Context(), inv.InvitationPK); delErr != nil {
				slog.Warn("failed to roll back newly minted authentik invitation after db error",
					"invitation_id", invID, "authentik_invitation_pk", inv.InvitationPK, "error", delErr)
			}
		}
	}

	if _, err := tx.Exec(r.Context(), `
		UPDATE platform_invitations
		SET authentik_invitation_pk = $1,
		    enrolling_email = COALESCE(NULLIF(enrolling_email, ''), $2)
		WHERE id = $3
		  AND status = 'ACTIVE'
		  AND (enrolling_email IS NULL OR enrolling_email = '' OR LOWER(enrolling_email) = LOWER($2))
	`, inv.InvitationPK, normalizedEmail, invID); err != nil {
		cleanupNewInvitation()
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40001" {
			writeErr(w, http.StatusConflict, "invitation_already_redeemed")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_update_invitation")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		cleanupNewInvitation()
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "40001" {
			writeErr(w, http.StatusConflict, "invitation_already_redeemed")
			return
		}
		writeErr(w, http.StatusInternalServerError, "failed_to_commit_signup")
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"setup_url": inv.EnrollmentURL,
	})
}
