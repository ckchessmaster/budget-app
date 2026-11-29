package middleware

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/ckchessmaster/budget-app/backend/pkg/db"
)

type ContextKey string

const (
	UserIDKey     ContextKey = "current_user_id"
	UserEmailKey  ContextKey = "current_user_email"
	UserNameKey   ContextKey = "current_user_name"
	UserGroupsKey ContextKey = "current_user_groups"
)

var (
	ErrMissingToken = errors.New("missing_token")
	ErrInvalidToken = errors.New("invalid_token")
	ErrUserNotFound = errors.New("user_id not found in context")
)

type OIDCVerifier interface {
	Verify(ctx context.Context, rawToken string) (string, error)
}

func AuthMiddleware(verifier OIDCVerifier) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			authHeader := r.Header.Get("Authorization")
			if authHeader == "" || !strings.HasPrefix(strings.ToLower(authHeader), "bearer ") {
				writeErrorJSON(w, http.StatusUnauthorized, "missing_token")
				return
			}

			rawToken := strings.TrimSpace(authHeader[7:])
			if rawToken == "" {
				writeErrorJSON(w, http.StatusUnauthorized, "missing_token")
				return
			}

			var subject, email, name string
			var groups []string
			if cv, ok := verifier.(ClaimsVerifier); ok {
				claims, err := cv.VerifyClaims(r.Context(), rawToken)
				if err != nil {
					writeErrorJSON(w, http.StatusUnauthorized, "invalid_token")
					return
				}
				subject = claims.Subject
				email = claims.Email
				name = claims.Name
				groups = claims.Groups
			} else {
				sub, err := verifier.Verify(r.Context(), rawToken)
				if err != nil {
					writeErrorJSON(w, http.StatusUnauthorized, "invalid_token")
					return
				}
				subject = sub
			}

			userID, err := uuid.Parse(subject)
			if err != nil {
				writeErrorJSON(w, http.StatusUnauthorized, "invalid_token")
				return
			}

			ctx := context.WithValue(r.Context(), UserIDKey, userID)
			if email != "" {
				ctx = context.WithValue(ctx, UserEmailKey, email)
				ctx = db.WithUserEmail(ctx, email)
			}
			if name != "" {
				ctx = context.WithValue(ctx, UserNameKey, name)
			}
			if len(groups) > 0 {
				ctx = context.WithValue(ctx, UserGroupsKey, groups)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

func GetUserID(ctx context.Context) (uuid.UUID, error) {
	val := ctx.Value(UserIDKey)
	if val == nil {
		return uuid.Nil, ErrUserNotFound
	}
	userID, ok := val.(uuid.UUID)
	if !ok {
		return uuid.Nil, ErrUserNotFound
	}
	return userID, nil
}

func GetUserEmail(ctx context.Context) string {
	val, _ := ctx.Value(UserEmailKey).(string)
	return strings.TrimSpace(val)
}

func GetUserName(ctx context.Context) string {
	val, _ := ctx.Value(UserNameKey).(string)
	return strings.TrimSpace(val)
}

func GetUserGroups(ctx context.Context) []string {
	val, _ := ctx.Value(UserGroupsKey).([]string)
	return val
}

func WithUserContext(ctx context.Context, userID uuid.UUID, email, name string, groups []string) context.Context {
	ctx = context.WithValue(ctx, UserIDKey, userID)
	if strings.TrimSpace(email) != "" {
		ctx = context.WithValue(ctx, UserEmailKey, strings.TrimSpace(email))
		ctx = db.WithUserEmail(ctx, email)
	}
	if strings.TrimSpace(name) != "" {
		ctx = context.WithValue(ctx, UserNameKey, strings.TrimSpace(name))
	}
	if len(groups) > 0 {
		ctx = context.WithValue(ctx, UserGroupsKey, groups)
	}
	return ctx
}

func writeErrorJSON(w http.ResponseWriter, statusCode int, errMsg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"error": errMsg,
	})
}
