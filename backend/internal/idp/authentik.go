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
	"time"

	"github.com/google/uuid"
)

var (
	ErrEmailAlreadyExists    = errors.New("email already exists in identity provider")
	ErrUsernameAlreadyExists = errors.New("username already exists in identity provider")
	ErrUserNotFound          = errors.New("user not found in identity provider")
)

const DefaultAuthentikGroup = "budget-users"

type ProvisionedUser struct {
	UserUUID         uuid.UUID
	Email            string
	DisplayName      string
	IsNewUser        bool
	PasswordSetupURL string
}

type IdentityProvisioner interface {
	EnsureUser(ctx context.Context, email string, displayName string) (ProvisionedUser, error)
}

// PlatformIdentityAdmin manages user lifecycle in the configured identity provider
// (Authentik in production, deterministic no-op in local Dex development).
type PlatformIdentityAdmin interface {
	CreateUserAndRecoveryLink(ctx context.Context, email, name, username string) (userUUID uuid.UUID, setupURL string, err error)
	SetUserActive(ctx context.Context, userUUID uuid.UUID, active bool) error
	DeleteUser(ctx context.Context, userUUID uuid.UUID) error
}

type AuthentikProvisioner struct {
	BaseURL      string
	APIToken     string
	DefaultGroup string
	RecoveryApp  string
	HTTPClient   *http.Client
}

func NewAuthentikProvisioner(baseURL, apiToken string, httpClient *http.Client) *AuthentikProvisioner {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &AuthentikProvisioner{
		BaseURL:    strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIToken:   strings.TrimSpace(apiToken),
		HTTPClient: httpClient,
	}
}

func (p *AuthentikProvisioner) EnsureUser(ctx context.Context, email string, displayName string) (ProvisionedUser, error) {
	trimmedEmail := strings.TrimSpace(email)
	if trimmedEmail == "" {
		return ProvisionedUser{}, fmt.Errorf("email is required for identity provisioning")
	}
	trimmedName := strings.TrimSpace(displayName)
	if trimmedName == "" {
		if at := strings.IndexByte(trimmedEmail, '@'); at > 0 {
			trimmedName = trimmedEmail[:at]
		} else {
			trimmedName = trimmedEmail
		}
	}

	// 1. Lookup existing user by email
	lookupURL := fmt.Sprintf("%s/api/v3/core/users/?email=%s", p.BaseURL, url.QueryEscape(trimmedEmail))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, lookupURL, nil)
	if err != nil {
		return ProvisionedUser{}, fmt.Errorf("build authentik lookup request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+p.APIToken)
	req.Header.Set("Accept", "application/json")

	resp, err := p.client().Do(req)
	if err != nil {
		return ProvisionedUser{}, fmt.Errorf("authentik user lookup failed: %w", err)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ProvisionedUser{}, fmt.Errorf("authentik user lookup HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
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
				resolvedName = trimmedName
			}
			return ProvisionedUser{
				UserUUID:    parsedUUID,
				Email:       trimmedEmail,
				DisplayName: resolvedName,
				IsNewUser:   false,
			}, nil
		}
	}

	// 2. Net-new user: resolve optional default group before creating user
	groupPK, err := p.resolveDefaultGroupPK(ctx)
	if err != nil {
		return ProvisionedUser{}, err
	}

	userPayload := map[string]any{
		"username":  trimmedEmail,
		"email":     trimmedEmail,
		"name":      trimmedName,
		"is_active": true,
		"type":      "internal",
	}
	if groupPK != "" {
		userPayload["groups"] = []string{groupPK}
	}
	createPayload, err := json.Marshal(userPayload)
	if err != nil {
		return ProvisionedUser{}, fmt.Errorf("marshal authentik create payload: %w", err)
	}

	createReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/api/v3/core/users/", bytes.NewReader(createPayload))
	if err != nil {
		return ProvisionedUser{}, fmt.Errorf("build authentik create request: %w", err)
	}
	createReq.Header.Set("Authorization", "Bearer "+p.APIToken)
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set("Accept", "application/json")

	createResp, err := p.client().Do(createReq)
	if err != nil {
		return ProvisionedUser{}, fmt.Errorf("authentik user creation failed: %w", err)
	}
	createBody, _ := io.ReadAll(io.LimitReader(createResp.Body, 64*1024))
	createResp.Body.Close()

	if createResp.StatusCode < 200 || createResp.StatusCode >= 300 {
		return ProvisionedUser{}, fmt.Errorf("authentik user creation HTTP %d: %s", createResp.StatusCode, strings.TrimSpace(string(createBody)))
	}

	var created struct {
		PK     int      `json:"pk"`
		UUID   string   `json:"uuid"`
		Name   string   `json:"name"`
		Groups []string `json:"groups"`
	}
	if err := json.Unmarshal(createBody, &created); err != nil {
		return ProvisionedUser{}, fmt.Errorf("decode authentik create response: %w", err)
	}
	parsedUUID, err := uuid.Parse(strings.TrimSpace(created.UUID))
	if err != nil {
		return ProvisionedUser{}, fmt.Errorf("invalid created authentik user uuid %q: %w", created.UUID, err)
	}

	if err := p.ensureUserInDefaultGroup(ctx, created.PK, created.Groups, groupPK); err != nil {
		if delErr := p.deleteUserByPK(ctx, created.PK); delErr != nil {
			return ProvisionedUser{}, fmt.Errorf("%w (rollback delete failed: %v)", err, delErr)
		}
		return ProvisionedUser{}, err
	}

	// 3. Generate one-time password/passkey setup recovery link; roll back newly created user on failure.
	setupURL, err := p.createRecoveryLink(ctx, created.PK)
	if err != nil {
		if delErr := p.deleteUserByPK(ctx, created.PK); delErr != nil {
			return ProvisionedUser{}, fmt.Errorf("%w (rollback delete failed: %v)", err, delErr)
		}
		return ProvisionedUser{}, err
	}

	resolvedName := strings.TrimSpace(created.Name)
	if resolvedName == "" {
		resolvedName = trimmedName
	}
	return ProvisionedUser{
		UserUUID:         parsedUUID,
		Email:            trimmedEmail,
		DisplayName:      resolvedName,
		IsNewUser:        true,
		PasswordSetupURL: setupURL,
	}, nil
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

// CreateUserAndRecoveryLink provisions a net-new Authentik user with an explicit
// email, display name, and username, then generates a one-time recovery/setup URL.
func (p *AuthentikProvisioner) CreateUserAndRecoveryLink(ctx context.Context, email, name, username string) (uuid.UUID, string, error) {
	trimmedEmail := strings.TrimSpace(email)
	trimmedName := strings.TrimSpace(name)
	trimmedUsername := strings.TrimSpace(username)
	if trimmedEmail == "" || trimmedUsername == "" {
		return uuid.Nil, "", fmt.Errorf("email and username are required")
	}
	if trimmedName == "" {
		trimmedName = trimmedUsername
	}

	// Check existing email
	emailURL := fmt.Sprintf("%s/api/v3/core/users/?email=%s", p.BaseURL, url.QueryEscape(trimmedEmail))
	status, body, err := p.doJSONRequest(ctx, http.MethodGet, emailURL, nil)
	if err != nil {
		return uuid.Nil, "", err
	}
	if status < 200 || status >= 300 {
		return uuid.Nil, "", fmt.Errorf("authentik email lookup HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	var emailList struct {
		Results []struct {
			Email string `json:"email"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &emailList); err != nil {
		return uuid.Nil, "", fmt.Errorf("decode authentik email lookup: %w", err)
	}
	for _, u := range emailList.Results {
		if strings.EqualFold(strings.TrimSpace(u.Email), trimmedEmail) {
			return uuid.Nil, "", ErrEmailAlreadyExists
		}
	}

	// Check existing username
	userURL := fmt.Sprintf("%s/api/v3/core/users/?username=%s", p.BaseURL, url.QueryEscape(trimmedUsername))
	status, body, err = p.doJSONRequest(ctx, http.MethodGet, userURL, nil)
	if err != nil {
		return uuid.Nil, "", err
	}
	if status < 200 || status >= 300 {
		return uuid.Nil, "", fmt.Errorf("authentik username lookup HTTP %d: %s", status, strings.TrimSpace(string(body)))
	}
	var userList struct {
		Results []struct {
			Username string `json:"username"`
		} `json:"results"`
	}
	if err := json.Unmarshal(body, &userList); err != nil {
		return uuid.Nil, "", fmt.Errorf("decode authentik username lookup: %w", err)
	}
	for _, u := range userList.Results {
		if strings.EqualFold(strings.TrimSpace(u.Username), trimmedUsername) {
			return uuid.Nil, "", ErrUsernameAlreadyExists
		}
	}

	// Resolve optional default group before creating user
	groupPK, err := p.resolveDefaultGroupPK(ctx)
	if err != nil {
		return uuid.Nil, "", err
	}

	// Create internal user
	createPayload := map[string]any{
		"username":  trimmedUsername,
		"email":     trimmedEmail,
		"name":      trimmedName,
		"is_active": true,
		"type":      "internal",
	}
	if groupPK != "" {
		createPayload["groups"] = []string{groupPK}
	}
	createStatus, createBody, err := p.doJSONRequest(ctx, http.MethodPost, p.BaseURL+"/api/v3/core/users/", createPayload)
	if err != nil {
		return uuid.Nil, "", err
	}
	if createStatus == http.StatusBadRequest || createStatus == http.StatusConflict {
		lower := strings.ToLower(string(createBody))
		if strings.Contains(lower, "email") {
			return uuid.Nil, "", ErrEmailAlreadyExists
		}
		if strings.Contains(lower, "username") {
			return uuid.Nil, "", ErrUsernameAlreadyExists
		}
	}
	if createStatus < 200 || createStatus >= 300 {
		return uuid.Nil, "", fmt.Errorf("authentik user creation HTTP %d: %s", createStatus, strings.TrimSpace(string(createBody)))
	}

	var created struct {
		PK     int      `json:"pk"`
		UUID   string   `json:"uuid"`
		Groups []string `json:"groups"`
	}
	if err := json.Unmarshal(createBody, &created); err != nil {
		return uuid.Nil, "", fmt.Errorf("decode authentik create response: %w", err)
	}
	parsedUUID, err := uuid.Parse(strings.TrimSpace(created.UUID))
	if err != nil {
		return uuid.Nil, "", fmt.Errorf("invalid created authentik user uuid %q: %w", created.UUID, err)
	}

	if err := p.ensureUserInDefaultGroup(ctx, created.PK, created.Groups, groupPK); err != nil {
		if delErr := p.deleteUserByPK(ctx, created.PK); delErr != nil {
			return uuid.Nil, "", fmt.Errorf("%w (rollback delete failed: %v)", err, delErr)
		}
		return uuid.Nil, "", err
	}

	setupURL, err := p.createRecoveryLink(ctx, created.PK)
	if err != nil {
		if delErr := p.deleteUserByPK(ctx, created.PK); delErr != nil {
			return uuid.Nil, "", fmt.Errorf("%w (rollback delete failed: %v)", err, delErr)
		}
		return uuid.Nil, "", err
	}

	return parsedUUID, setupURL, nil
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

func (p *AuthentikProvisioner) createRecoveryLink(ctx context.Context, pk int) (string, error) {
	recURL := fmt.Sprintf("%s/api/v3/core/users/%d/recovery/", p.BaseURL, pk)
	recStatus, recBody, err := p.doJSONRequest(ctx, http.MethodPost, recURL, map[string]any{})
	if err != nil {
		return "", err
	}
	if recStatus < 200 || recStatus >= 300 {
		return "", fmt.Errorf("authentik recovery link HTTP %d: %s", recStatus, strings.TrimSpace(string(recBody)))
	}
	var recovery struct {
		Link string `json:"link"`
	}
	if err := json.Unmarshal(recBody, &recovery); err != nil {
		return "", fmt.Errorf("decode authentik recovery response: %w", err)
	}
	return appendRecoveryAppParam(strings.TrimSpace(recovery.Link), p.RecoveryApp), nil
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

func appendRecoveryAppParam(rawURL, appKey string) string {
	trimmedURL := strings.TrimSpace(rawURL)
	trimmedApp := strings.TrimSpace(appKey)
	if trimmedURL == "" || trimmedApp == "" {
		return trimmedURL
	}
	parsed, err := url.Parse(trimmedURL)
	if err != nil {
		return trimmedURL
	}
	q := parsed.Query()
	if q.Get("app") == "" {
		q.Set("app", trimmedApp)
		parsed.RawQuery = q.Encode()
	}
	return parsed.String()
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
// static accounts) when AUTHENTIK_API_TOKEN is empty.
type NoopIdentityProvisioner struct {
	AppPublicURL string
}

var localDexUsers = map[string]uuid.UUID{
	"admin@dev.local":  uuid.MustParse("00000000-0000-0000-0000-000000000001"),
	"member@dev.local": uuid.MustParse("00000000-0000-0000-0000-000000000002"),
}

func (n *NoopIdentityProvisioner) EnsureUser(_ context.Context, email string, displayName string) (ProvisionedUser, error) {
	trimmedEmail := strings.TrimSpace(email)
	lower := strings.ToLower(trimmedEmail)
	id, ok := localDexUsers[lower]
	if !ok {
		id = uuid.NewSHA1(uuid.NameSpaceDNS, []byte("budget-app-dev:"+lower))
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		if at := strings.IndexByte(trimmedEmail, '@'); at > 0 {
			name = trimmedEmail[:at]
		} else {
			name = trimmedEmail
		}
	}
	return ProvisionedUser{
		UserUUID:    id,
		Email:       trimmedEmail,
		DisplayName: name,
		IsNewUser:   false,
	}, nil
}

func (n *NoopIdentityProvisioner) CreateUserAndRecoveryLink(_ context.Context, email, _ string, _ string) (uuid.UUID, string, error) {
	trimmedEmail := strings.TrimSpace(email)
	lower := strings.ToLower(trimmedEmail)
	id, ok := localDexUsers[lower]
	if !ok {
		id = uuid.NewSHA1(uuid.NameSpaceDNS, []byte("budget-app-dev:"+lower))
	}
	baseURL := strings.TrimRight(strings.TrimSpace(n.AppPublicURL), "/")
	if baseURL == "" {
		baseURL = "http://localhost:5173"
	}
	return id, baseURL + "/login", nil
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

func recoveryAppFromEnv() string {
	val, ok := os.LookupEnv("AUTHENTIK_RECOVERY_APP")
	if !ok {
		return "budget"
	}
	return strings.TrimSpace(val)
}

func NewProvisionerFromEnv() IdentityProvisioner {
	token := strings.TrimSpace(os.Getenv("AUTHENTIK_API_TOKEN"))
	baseURL := strings.TrimSpace(os.Getenv("AUTHENTIK_BASE_URL"))
	if token == "" || baseURL == "" {
		return &NoopIdentityProvisioner{}
	}
	p := NewAuthentikProvisioner(baseURL, token, nil)
	p.DefaultGroup = defaultGroupFromEnv()
	if p.DefaultGroup == "" {
		slog.Warn("authentik default group explicitly disabled via AUTHENTIK_DEFAULT_GROUP; provisioned users will not be assigned to a group", "base_url", p.BaseURL)
	}
	p.RecoveryApp = recoveryAppFromEnv()
	return p
}

func NewPlatformAdminFromEnv(appPublicURL string) PlatformIdentityAdmin {
	token := strings.TrimSpace(os.Getenv("AUTHENTIK_API_TOKEN"))
	baseURL := strings.TrimSpace(os.Getenv("AUTHENTIK_BASE_URL"))
	if token == "" || baseURL == "" {
		return &NoopIdentityProvisioner{AppPublicURL: appPublicURL}
	}
	p := NewAuthentikProvisioner(baseURL, token, nil)
	p.DefaultGroup = defaultGroupFromEnv()
	if p.DefaultGroup == "" {
		slog.Warn("authentik default group explicitly disabled via AUTHENTIK_DEFAULT_GROUP; provisioned users will not be assigned to a group", "base_url", p.BaseURL)
	}
	p.RecoveryApp = recoveryAppFromEnv()
	return p
}
