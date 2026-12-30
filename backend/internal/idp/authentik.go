package idp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

var (
	ErrEmailAlreadyExists      = errors.New("email already exists in identity provider")
	ErrUsernameAlreadyExists   = errors.New("username already exists in identity provider")
	ErrUserNotFound            = errors.New("user not found in identity provider")
	ErrInvitationNotFound      = errors.New("invitation not found in identity provider")
	ErrInvitationEmailMismatch = errors.New("invitation email mismatch in identity provider")
)

const (
	DefaultAuthentikGroup     = "budget-users"
	DefaultEnrollmentFlowSlug = "budget-enrollment"
)

type ProvisionedUser struct {
	UserUUID           uuid.UUID
	Email              string
	DisplayName        string
	IsNewUser          bool
	EnrollmentRequired bool
	InvitationPK       string
	PasswordSetupURL   string
}

type InvitationResult struct {
	InvitationPK  string
	EnrollmentURL string
	Reused        bool
}

type IdentityProvisioner interface {
	LookupOrPrepareUser(ctx context.Context, email string) (ProvisionedUser, error)
	EnsureEnrollmentInvitation(ctx context.Context, existingPK, email string, expiresAt time.Time, nextURL string) (InvitationResult, error)
	DeleteInvitation(ctx context.Context, invitationPK string) error
}

// PlatformIdentityAdmin manages user lifecycle and single-use enrollment invitations
// in the configured identity provider (Authentik in production, deterministic no-op in local Dex dev).
type PlatformIdentityAdmin interface {
	EmailExists(ctx context.Context, email string) (bool, error)
	EnsureEnrollmentInvitation(ctx context.Context, existingPK, email string, expiresAt time.Time, nextURL string) (InvitationResult, error)
	DeleteInvitation(ctx context.Context, invitationPK string) error
	SetUserActive(ctx context.Context, userUUID uuid.UUID, active bool) error
	DeleteUser(ctx context.Context, userUUID uuid.UUID) error
}

type AuthentikProvisioner struct {
	BaseURL            string
	APIToken           string
	DefaultGroup       string
	EnrollmentFlowSlug string
	HTTPClient         *http.Client

	flowMu         sync.RWMutex
	cachedFlowPK   string
	cachedFlowSlug string
}

func NewAuthentikProvisioner(baseURL, apiToken string, httpClient *http.Client) *AuthentikProvisioner {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &AuthentikProvisioner{
		BaseURL:            strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIToken:           strings.TrimSpace(apiToken),
		EnrollmentFlowSlug: DefaultEnrollmentFlowSlug,
		HTTPClient:         httpClient,
	}
}

// BuildSafeReturnURL validates rawPath is a single-slash relative path and joins it
// onto appPublicURL, preventing open redirects. Falls back to appPublicURL + "/budget".
func BuildSafeReturnURL(appPublicURL, rawPath string) string {
	base := strings.TrimRight(strings.TrimSpace(appPublicURL), "/")
	if base == "" {
		base = "http://localhost:5173"
	}
	trimmed := strings.TrimSpace(rawPath)
	if !isSafeRelativePath(trimmed) {
		return base + "/budget"
	}
	return base + trimmed
}

func isSafeRelativePath(raw string) bool {
	if raw == "" || !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return false
	}
	if strings.ContainsAny(raw, "\\\r\n") {
		return false
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Scheme != "" {
		return false
	}
	return true
}

func buildEnrollmentURL(baseURL, flowSlug, invitationPK, nextURL string) string {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	slug := strings.TrimSpace(flowSlug)
	if slug == "" {
		slug = DefaultEnrollmentFlowSlug
	}
	q := url.Values{}
	q.Set("itoken", strings.TrimSpace(invitationPK))
	if trimmedNext := strings.TrimSpace(nextURL); trimmedNext != "" {
		q.Set("next", trimmedNext)
	}
	return fmt.Sprintf("%s/if/flow/%s/?%s", base, url.PathEscape(slug), q.Encode())
}

func (p *AuthentikProvisioner) effectiveEnrollmentFlowSlug() string {
	slug := strings.TrimSpace(p.EnrollmentFlowSlug)
	if slug == "" {
		return DefaultEnrollmentFlowSlug
	}
	return slug
}

// LookupOrPrepareUser checks if an Authentik user already exists for email.
// Existing users are ensured in DefaultGroup and returned with EnrollmentRequired=false.
// Net-new emails are returned with EnrollmentRequired=true without creating a user eagerly.
func (p *AuthentikProvisioner) LookupOrPrepareUser(ctx context.Context, email string) (ProvisionedUser, error) {
	trimmedEmail := strings.TrimSpace(email)
	if trimmedEmail == "" {
		return ProvisionedUser{}, fmt.Errorf("email is required for identity lookup")
	}

	lookupURL := fmt.Sprintf("%s/api/v3/core/users/?email=%s", p.BaseURL, url.QueryEscape(trimmedEmail))
	status, body, err := p.doJSONRequest(ctx, http.MethodGet, lookupURL, nil)
	if err != nil {
		return ProvisionedUser{}, fmt.Errorf("authentik user lookup failed: %w", err)
	}
	if status < 200 || status >= 300 {
		return ProvisionedUser{}, fmt.Errorf("authentik user lookup HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}

	var listResp struct {
		Results []struct {
			PK     int      `json:"pk"`
			UUID   string   `json:"uuid"`
			Email  string   `json:"email"`
			Name   string   `json:"name"`
			Groups []string `json:"groups"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		return ProvisionedUser{}, fmt.Errorf("decode authentik lookup response: %w", err)
	}

	for _, u := range listResp.Results {
		if strings.EqualFold(strings.TrimSpace(u.Email), trimmedEmail) {
			parsedUUID, err := uuid.Parse(strings.TrimSpace(u.UUID))
			if err != nil {
				return ProvisionedUser{}, fmt.Errorf("invalid authentik user uuid %q: %w", u.UUID, err)
			}
			if strings.TrimSpace(p.DefaultGroup) != "" {
				groupPK, err := p.resolveDefaultGroupPK(ctx)
				if err != nil {
					return ProvisionedUser{}, err
				}
				if err := p.ensureUserInDefaultGroup(ctx, u.PK, u.Groups, groupPK); err != nil {
					return ProvisionedUser{}, err
				}
			}
			resolvedName := strings.TrimSpace(u.Name)
			if resolvedName == "" {
				if at := strings.IndexByte(trimmedEmail, '@'); at > 0 {
					resolvedName = trimmedEmail[:at]
				} else {
					resolvedName = trimmedEmail
				}
			}
			return ProvisionedUser{
				UserUUID:           parsedUUID,
				Email:              trimmedEmail,
				DisplayName:        resolvedName,
				IsNewUser:          false,
				EnrollmentRequired: false,
			}, nil
		}
	}

	return ProvisionedUser{
		Email:              trimmedEmail,
		IsNewUser:          true,
		EnrollmentRequired: true,
	}, nil
}

// EmailExists reports whether an Authentik user already exists with an exact
// case-insensitive match for email.
func (p *AuthentikProvisioner) EmailExists(ctx context.Context, email string) (bool, error) {
	trimmedEmail := strings.TrimSpace(email)
	if trimmedEmail == "" {
		return false, fmt.Errorf("email is required")
	}
	emailURL := fmt.Sprintf("%s/api/v3/core/users/?email=%s", p.BaseURL, url.QueryEscape(trimmedEmail))
	status, body, err := p.doJSONRequest(ctx, http.MethodGet, emailURL, nil)
	if err != nil {
		return false, err
	}
	if status < 200 || status >= 300 {
		return false, fmt.Errorf("authentik email lookup HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	var emailList struct {
		Results []struct {
			Email string `json:"email"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &emailList); err != nil {
		return false, fmt.Errorf("decode authentik email lookup: %w", err)
	}
	for _, u := range emailList.Results {
		if strings.EqualFold(strings.TrimSpace(u.Email), trimmedEmail) {
			return true, nil
		}
	}
	return false, nil
}

type authentikInvitation struct {
	PK        string         `json:"pk"`
	Expires   string         `json:"expires"`
	FixedData map[string]any `json:"fixed_data"`
}

func (p *AuthentikProvisioner) getInvitation(ctx context.Context, pk string) (*authentikInvitation, error) {
	getURL := fmt.Sprintf("%s/api/v3/stages/invitation/invitations/%s/", p.BaseURL, url.PathEscape(strings.TrimSpace(pk)))
	status, body, err := p.doJSONRequest(ctx, http.MethodGet, getURL, nil)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNotFound {
		return nil, ErrInvitationNotFound
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("authentik get invitation HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	var inv authentikInvitation
	if err := json.Unmarshal(body, &inv); err != nil {
		return nil, fmt.Errorf("decode authentik invitation response: %w", err)
	}
	if strings.TrimSpace(inv.PK) == "" {
		inv.PK = strings.TrimSpace(pk)
	}
	return &inv, nil
}

func (p *AuthentikProvisioner) resolveEnrollmentFlowPK(ctx context.Context, forceRefresh bool) (string, error) {
	slug := p.effectiveEnrollmentFlowSlug()

	if !forceRefresh {
		p.flowMu.RLock()
		if p.cachedFlowPK != "" && p.cachedFlowSlug == slug {
			pk := p.cachedFlowPK
			p.flowMu.RUnlock()
			return pk, nil
		}
		p.flowMu.RUnlock()
	}

	flowURL := fmt.Sprintf("%s/api/v3/flows/instances/%s/", p.BaseURL, url.PathEscape(slug))
	status, body, err := p.doJSONRequest(ctx, http.MethodGet, flowURL, nil)
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("authentik flow lookup for %q HTTP %d: %s", slug, status, strings.TrimSpace(string(body)))
	}
	var flow struct {
		PK   string `json:"pk"`
		Slug string `json:"slug"`
	}
	if err := json.Unmarshal(body, &flow); err != nil {
		return "", fmt.Errorf("decode authentik flow response: %w", err)
	}
	pk := strings.TrimSpace(flow.PK)
	if pk == "" {
		return "", fmt.Errorf("authentik flow %q returned empty pk", slug)
	}

	p.flowMu.Lock()
	p.cachedFlowPK = pk
	p.cachedFlowSlug = slug
	p.flowMu.Unlock()
	return pk, nil
}

func (p *AuthentikProvisioner) createInvitation(ctx context.Context, flowPK, normalizedEmail string, expiresAt time.Time) (string, error) {
	shortID := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	payload := map[string]any{
		"name":       "budget-invite-" + shortID,
		"single_use": true,
		"expires":    expiresAt.UTC().Format(time.RFC3339),
		"flow":       flowPK,
		"fixed_data": map[string]any{
			"email": normalizedEmail,
		},
	}
	createURL := p.BaseURL + "/api/v3/stages/invitation/invitations/"
	status, body, err := p.doJSONRequest(ctx, http.MethodPost, createURL, payload)
	if err != nil {
		return "", err
	}
	if status == http.StatusBadRequest && strings.Contains(strings.ToLower(string(body)), "flow") {
		return "", fmt.Errorf("%w: %s", errStaleFlowPK, strings.TrimSpace(string(body)))
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("authentik create invitation HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	var created struct {
		PK string `json:"pk"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		return "", fmt.Errorf("decode authentik create invitation response: %w", err)
	}
	pk := strings.TrimSpace(created.PK)
	if pk == "" {
		return "", fmt.Errorf("authentik create invitation returned empty pk")
	}
	return pk, nil
}

var errStaleFlowPK = errors.New("authentik flow pk rejected")

// EnsureEnrollmentInvitation reuses existingPK when it still exists in Authentik,
// is unexpired, and matches email.
//
// On HTTP 404 (e.g., deleted by an admin OR already consumed by single-use enrollment),
// it checks EmailExists first: if a user already exists for email, it returns
// ErrEmailAlreadyExists rather than minting a duplicate account. If the stored
// invitation is still live for a different email, it returns ErrInvitationEmailMismatch
// without deleting or replacing it.
func (p *AuthentikProvisioner) EnsureEnrollmentInvitation(ctx context.Context, existingPK, email string, expiresAt time.Time, nextURL string) (InvitationResult, error) {
	normalizedEmail := strings.ToLower(strings.TrimSpace(email))
	if normalizedEmail == "" {
		return InvitationResult{}, fmt.Errorf("email is required for enrollment invitation")
	}
	now := time.Now().UTC()
	if expiresAt.IsZero() || !expiresAt.After(now) {
		return InvitationResult{}, fmt.Errorf("invitation expiration must be in the future")
	}

	slug := p.effectiveEnrollmentFlowSlug()
	trimmedPK := strings.TrimSpace(existingPK)
	if trimmedPK != "" {
		inv, err := p.getInvitation(ctx, trimmedPK)
		if errors.Is(err, ErrInvitationNotFound) {
			exists, eErr := p.EmailExists(ctx, normalizedEmail)
			if eErr != nil {
				return InvitationResult{}, fmt.Errorf("verify user existence after missing authentik invitation: %w", eErr)
			}
			if exists {
				return InvitationResult{}, ErrEmailAlreadyExists
			}
			slog.Info("stored authentik invitation not found and user does not exist; minting replacement", "invitation_pk", trimmedPK)
		} else if err != nil {
			return InvitationResult{}, err
		} else {
			invEmail, _ := inv.FixedData["email"].(string)
			if !strings.EqualFold(strings.TrimSpace(invEmail), normalizedEmail) {
				return InvitationResult{}, ErrInvitationEmailMismatch
			}
			expTime, parseErr := time.Parse(time.RFC3339, strings.TrimSpace(inv.Expires))
			if parseErr == nil && expTime.After(now.Add(time.Minute)) {
				return InvitationResult{
					InvitationPK:  inv.PK,
					EnrollmentURL: buildEnrollmentURL(p.BaseURL, slug, inv.PK, nextURL),
					Reused:        true,
				}, nil
			}
			// Stale (expired, same email): best-effort cleanup before minting a new invitation.
			if delErr := p.DeleteInvitation(ctx, trimmedPK); delErr != nil {
				slog.Warn("failed to delete stale authentik invitation before replacement", "invitation_pk", trimmedPK, "error", delErr)
			}
		}
	}

	flowPK, err := p.resolveEnrollmentFlowPK(ctx, false)
	if err != nil {
		return InvitationResult{}, err
	}
	newPK, err := p.createInvitation(ctx, flowPK, normalizedEmail, expiresAt)
	if errors.Is(err, errStaleFlowPK) {
		flowPK, err = p.resolveEnrollmentFlowPK(ctx, true)
		if err != nil {
			return InvitationResult{}, err
		}
		newPK, err = p.createInvitation(ctx, flowPK, normalizedEmail, expiresAt)
	}
	if err != nil {
		return InvitationResult{}, err
	}

	return InvitationResult{
		InvitationPK:  newPK,
		EnrollmentURL: buildEnrollmentURL(p.BaseURL, slug, newPK, nextURL),
		Reused:        false,
	}, nil
}

// DeleteInvitation removes an Authentik invitation object. Empty PKs and HTTP 404
// are treated as idempotent success.
func (p *AuthentikProvisioner) DeleteInvitation(ctx context.Context, invitationPK string) error {
	pk := strings.TrimSpace(invitationPK)
	if pk == "" {
		return nil
	}
	delURL := fmt.Sprintf("%s/api/v3/stages/invitation/invitations/%s/", p.BaseURL, url.PathEscape(pk))
	status, body, err := p.doJSONRequest(ctx, http.MethodDelete, delURL, nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || (status >= 200 && status < 300) {
		return nil
	}
	return fmt.Errorf("authentik delete invitation HTTP %d: %s", status, strings.TrimSpace(string(body)))
}

func (p *AuthentikProvisioner) client() *http.Client {
	if p.HTTPClient != nil {
		return p.HTTPClient
	}
	return &http.Client{Timeout: 10 * time.Second}
}

func (p *AuthentikProvisioner) doJSONRequest(ctx context.Context, method, fullURL string, payload any) (int, []byte, error) {
	var bodyReader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, fmt.Errorf("marshal authentik payload: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, fullURL, bodyReader)
	if err != nil {
		return 0, nil, fmt.Errorf("build authentik request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+p.APIToken)
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.client().Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("authentik request failed: %w", err)
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	return resp.StatusCode, respBody, nil
}

func (p *AuthentikProvisioner) lookupUserPKByUUID(ctx context.Context, userUUID uuid.UUID) (int, error) {
	lookupURL := fmt.Sprintf("%s/api/v3/core/users/?uuid=%s", p.BaseURL, url.QueryEscape(userUUID.String()))
	status, body, err := p.doJSONRequest(ctx, http.MethodGet, lookupURL, nil)
	if err != nil {
		return 0, err
	}
	if status < 200 || status >= 300 {
		return 0, fmt.Errorf("authentik user uuid lookup HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	var listResp struct {
		Results []struct {
			PK   int    `json:"pk"`
			UUID string `json:"uuid"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		return 0, fmt.Errorf("decode authentik uuid lookup response: %w", err)
	}
	for _, u := range listResp.Results {
		if strings.EqualFold(strings.TrimSpace(u.UUID), userUUID.String()) {
			return u.PK, nil
		}
	}
	return 0, ErrUserNotFound
}

func (p *AuthentikProvisioner) resolveDefaultGroupPK(ctx context.Context) (string, error) {
	trimmed := strings.TrimSpace(p.DefaultGroup)
	if trimmed == "" {
		return "", nil
	}
	if parsed, err := uuid.Parse(trimmed); err == nil {
		return parsed.String(), nil
	}

	groupURL := fmt.Sprintf("%s/api/v3/core/groups/?name=%s", p.BaseURL, url.QueryEscape(trimmed))
	status, body, err := p.doJSONRequest(ctx, http.MethodGet, groupURL, nil)
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", fmt.Errorf("authentik group lookup HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	var listResp struct {
		Results []struct {
			PK   string `json:"pk"`
			Name string `json:"name"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		return "", fmt.Errorf("decode authentik group lookup: %w", err)
	}
	for _, g := range listResp.Results {
		if strings.EqualFold(strings.TrimSpace(g.Name), trimmed) && strings.TrimSpace(g.PK) != "" {
			return strings.TrimSpace(g.PK), nil
		}
	}
	return "", fmt.Errorf("authentik default group %q not found", trimmed)
}

func hasGroup(groups []string, groupPK string) bool {
	target := strings.TrimSpace(groupPK)
	if target == "" {
		return false
	}
	for _, g := range groups {
		if strings.EqualFold(strings.TrimSpace(g), target) {
			return true
		}
	}
	return false
}

func (p *AuthentikProvisioner) addUserToGroup(ctx context.Context, groupPK string, userPK int) error {
	addURL := fmt.Sprintf("%s/api/v3/core/groups/%s/add_user/", p.BaseURL, url.PathEscape(strings.TrimSpace(groupPK)))
	status, body, err := p.doJSONRequest(ctx, http.MethodPost, addURL, map[string]any{
		"pk": userPK,
	})
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("authentik add user %d to group %s HTTP %d: %s", userPK, groupPK, status, strings.TrimSpace(string(body)))
	}
	return nil
}

func (p *AuthentikProvisioner) ensureUserInDefaultGroup(ctx context.Context, userPK int, currentGroups []string, groupPK string) error {
	trimmedGroupPK := strings.TrimSpace(groupPK)
	if trimmedGroupPK == "" || hasGroup(currentGroups, trimmedGroupPK) {
		return nil
	}
	return p.addUserToGroup(ctx, trimmedGroupPK, userPK)
}

func (p *AuthentikProvisioner) deleteUserByPK(ctx context.Context, pk int) error {
	delURL := fmt.Sprintf("%s/api/v3/core/users/%d/", p.BaseURL, pk)
	status, body, err := p.doJSONRequest(ctx, http.MethodDelete, delURL, nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || (status >= 200 && status < 300) {
		return nil
	}
	return fmt.Errorf("authentik delete user HTTP %d: %s", status, strings.TrimSpace(string(body)))
}

// SetUserActive updates is_active in Authentik and revokes authenticated sessions
// when disabling an account.
func (p *AuthentikProvisioner) SetUserActive(ctx context.Context, userUUID uuid.UUID, active bool) error {
	pk, err := p.lookupUserPKByUUID(ctx, userUUID)
	if err != nil {
		return err
	}
	patchURL := fmt.Sprintf("%s/api/v3/core/users/%d/", p.BaseURL, pk)
	status, body, err := p.doJSONRequest(ctx, http.MethodPatch, patchURL, map[string]any{
		"is_active": active,
	})
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("authentik set active HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}

	if !active {
		sessURL := fmt.Sprintf("%s/api/v3/core/authenticated_sessions/?user=%d", p.BaseURL, pk)
		sStatus, sBody, err := p.doJSONRequest(ctx, http.MethodGet, sessURL, nil)
		if err != nil {
			return err
		}
		if sStatus < 200 || sStatus >= 300 {
			return fmt.Errorf("authentik session list HTTP %d: %s", sStatus, strings.TrimSpace(string(sBody)))
		}
		var sessions struct {
			Results []struct {
				UUID string `json:"uuid"`
			} `json:"results"`
		}
		if err := json.Unmarshal(sBody, &sessions); err != nil {
			return fmt.Errorf("decode authentik sessions response: %w", err)
		}
		for _, s := range sessions.Results {
			if strings.TrimSpace(s.UUID) == "" {
				continue
			}
			delURL := fmt.Sprintf("%s/api/v3/core/authenticated_sessions/%s/", p.BaseURL, url.PathEscape(strings.TrimSpace(s.UUID)))
			dStatus, dBody, err := p.doJSONRequest(ctx, http.MethodDelete, delURL, nil)
			if err != nil {
				return err
			}
			if dStatus != http.StatusNotFound && (dStatus < 200 || dStatus >= 300) {
				return fmt.Errorf("authentik delete session HTTP %d: %s", dStatus, strings.TrimSpace(string(dBody)))
			}
		}
	}

	return nil
}

// DeleteUser removes the user from Authentik. Missing users (404 / ErrUserNotFound)
// are treated as idempotent success; 5xx and network errors fail closed.
func (p *AuthentikProvisioner) DeleteUser(ctx context.Context, userUUID uuid.UUID) error {
	pk, err := p.lookupUserPKByUUID(ctx, userUUID)
	if errors.Is(err, ErrUserNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return p.deleteUserByPK(ctx, pk)
}

// NoopIdentityProvisioner resolves deterministic local dev UUIDs (matching dex/config.yaml
// static accounts) when AUTHENTIK_API_TOKEN or AUTHENTIK_BASE_URL is empty.
type NoopIdentityProvisioner struct {
	AppPublicURL string
}

var localDexUsers = map[string]uuid.UUID{
	"admin@dev.local":  uuid.MustParse("00000000-0000-0000-0000-000000000001"),
	"member@dev.local": uuid.MustParse("00000000-0000-0000-0000-000000000002"),
}

func (n *NoopIdentityProvisioner) LookupOrPrepareUser(_ context.Context, email string) (ProvisionedUser, error) {
	trimmedEmail := strings.TrimSpace(email)
	lower := strings.ToLower(trimmedEmail)
	id, ok := localDexUsers[lower]
	if !ok {
		id = uuid.NewSHA1(uuid.NameSpaceDNS, []byte("budget-app-dev:"+lower))
	}
	name := trimmedEmail
	if at := strings.IndexByte(trimmedEmail, '@'); at > 0 {
		name = trimmedEmail[:at]
	}
	return ProvisionedUser{
		UserUUID:           id,
		Email:              trimmedEmail,
		DisplayName:        name,
		IsNewUser:          false,
		EnrollmentRequired: false,
	}, nil
}

func (n *NoopIdentityProvisioner) EmailExists(_ context.Context, _ string) (bool, error) {
	return false, nil
}

func (n *NoopIdentityProvisioner) EnsureEnrollmentInvitation(_ context.Context, existingPK, email string, _ time.Time, nextURL string) (InvitationResult, error) {
	lower := strings.ToLower(strings.TrimSpace(email))
	pk := strings.TrimSpace(existingPK)
	reused := pk != ""
	if pk == "" {
		id := uuid.NewSHA1(uuid.NameSpaceDNS, []byte("budget-app-dev-invite:"+lower))
		pk = "dev-invite-" + strings.ReplaceAll(id.String(), "-", "")[:12]
	}
	baseURL := strings.TrimRight(strings.TrimSpace(n.AppPublicURL), "/")
	if baseURL == "" {
		baseURL = "http://localhost:5173"
	}
	redirect := baseURL + "/login"
	if trimmedNext := strings.TrimSpace(nextURL); trimmedNext != "" {
		if parsed, err := url.Parse(trimmedNext); err == nil && strings.HasPrefix(trimmedNext, baseURL) && parsed.Path != "" {
			if parsed.Path == "/login" {
				redirect = trimmedNext
			} else {
				q := url.Values{}
				rel := parsed.Path
				if parsed.RawQuery != "" {
					rel += "?" + parsed.RawQuery
				}
				q.Set("next", rel)
				redirect = baseURL + "/login?" + q.Encode()
			}
		}
	}
	return InvitationResult{
		InvitationPK:  pk,
		EnrollmentURL: redirect,
		Reused:        reused,
	}, nil
}

func (n *NoopIdentityProvisioner) DeleteInvitation(_ context.Context, _ string) error {
	return nil
}

func (n *NoopIdentityProvisioner) SetUserActive(_ context.Context, _ uuid.UUID, _ bool) error {
	return nil
}

func (n *NoopIdentityProvisioner) DeleteUser(_ context.Context, _ uuid.UUID) error {
	return nil
}

func defaultGroupFromEnv() string {
	val, ok := os.LookupEnv("AUTHENTIK_DEFAULT_GROUP")
	if !ok {
		return DefaultAuthentikGroup
	}
	return strings.TrimSpace(val)
}

func enrollmentFlowSlugFromEnv() string {
	val := strings.TrimSpace(os.Getenv("AUTHENTIK_ENROLLMENT_FLOW_SLUG"))
	if val == "" {
		return DefaultEnrollmentFlowSlug
	}
	return val
}

func newAuthentikFromEnv(token, baseURL string) *AuthentikProvisioner {
	p := NewAuthentikProvisioner(baseURL, token, nil)
	p.DefaultGroup = defaultGroupFromEnv()
	if p.DefaultGroup == "" {
		slog.Warn("authentik default group explicitly disabled via AUTHENTIK_DEFAULT_GROUP; existing users will not be assigned to a group", "base_url", p.BaseURL)
	}
	p.EnrollmentFlowSlug = enrollmentFlowSlugFromEnv()
	return p
}

func NewProvisionerFromEnv() IdentityProvisioner {
	token := strings.TrimSpace(os.Getenv("AUTHENTIK_API_TOKEN"))
	baseURL := strings.TrimSpace(os.Getenv("AUTHENTIK_BASE_URL"))
	if token == "" || baseURL == "" {
		return &NoopIdentityProvisioner{}
	}
	return newAuthentikFromEnv(token, baseURL)
}

func NewPlatformAdminFromEnv(appPublicURL string) PlatformIdentityAdmin {
	token := strings.TrimSpace(os.Getenv("AUTHENTIK_API_TOKEN"))
	baseURL := strings.TrimSpace(os.Getenv("AUTHENTIK_BASE_URL"))
	if token == "" || baseURL == "" {
		return &NoopIdentityProvisioner{AppPublicURL: appPublicURL}
	}
	return newAuthentikFromEnv(token, baseURL)
}
