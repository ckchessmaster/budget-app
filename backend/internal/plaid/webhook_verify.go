package plaid

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"
)

const maxWebhookAge = 5 * time.Minute

var (
	ErrMissingSignature    = errors.New("missing Plaid-Verification header")
	ErrInvalidSignature    = errors.New("invalid Plaid-Verification signature")
	ErrExpiredWebhookToken = errors.New("expired Plaid-Verification token")
	ErrBodyHashMismatch    = errors.New("webhook request body SHA-256 mismatch")
)

type WebhookVerifier struct {
	client Client
	now    func() time.Time

	mu    sync.RWMutex
	cache map[string]WebhookJWK
}

func NewWebhookVerifier(client Client) *WebhookVerifier {
	return &WebhookVerifier{
		client: client,
		now:    time.Now,
		cache:  make(map[string]WebhookJWK),
	}
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
}

type jwtClaims struct {
	Iat               int64  `json:"iat"`
	RequestBodySHA256 string `json:"request_body_sha256"`
}

func (v *WebhookVerifier) Verify(ctx context.Context, verificationHeader string, rawBody []byte) error {
	token := strings.TrimSpace(verificationHeader)
	if token == "" {
		return ErrMissingSignature
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ErrInvalidSignature
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return ErrInvalidSignature
	}
	var hdr jwtHeader
	if err := json.Unmarshal(headerBytes, &hdr); err != nil {
		return ErrInvalidSignature
	}
	if hdr.Alg != "ES256" || strings.TrimSpace(hdr.Kid) == "" {
		return ErrInvalidSignature
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ErrInvalidSignature
	}
	var claims jwtClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return ErrInvalidSignature
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sigBytes) != 64 {
		return ErrInvalidSignature
	}

	jwk, err := v.getKey(ctx, hdr.Kid)
	if err != nil {
		return err
	}
	if jwk.ExpiredAt != nil {
		return ErrInvalidSignature
	}

	pubKey, err := ecdsaPublicKeyFromJWK(jwk)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidSignature, err)
	}

	signingInput := parts[0] + "." + parts[1]
	digest := sha256.Sum256([]byte(signingInput))
	r := new(big.Int).SetBytes(sigBytes[:32])
	s := new(big.Int).SetBytes(sigBytes[32:])
	if !ecdsa.Verify(pubKey, digest[:], r, s) {
		return ErrInvalidSignature
	}

	now := v.now().UTC()
	issuedAt := time.Unix(claims.Iat, 0).UTC()
	if issuedAt.Before(now.Add(-maxWebhookAge)) || issuedAt.After(now.Add(maxWebhookAge)) {
		return ErrExpiredWebhookToken
	}

	bodySum := sha256.Sum256(rawBody)
	expectedHex := hex.EncodeToString(bodySum[:])
	actualHex := strings.ToLower(strings.TrimSpace(claims.RequestBodySHA256))
	if len(actualHex) != len(expectedHex) || subtle.ConstantTimeCompare([]byte(actualHex), []byte(expectedHex)) != 1 {
		return ErrBodyHashMismatch
	}

	return nil
}

func (v *WebhookVerifier) getKey(ctx context.Context, kid string) (WebhookJWK, error) {
	v.mu.RLock()
	cached, ok := v.cache[kid]
	v.mu.RUnlock()
	if ok && cached.ExpiredAt == nil {
		return cached, nil
	}

	if v.client == nil {
		return WebhookJWK{}, ErrInvalidSignature
	}
	resp, err := v.client.GetWebhookVerificationKey(ctx, kid)
	if err != nil || resp == nil {
		return WebhookJWK{}, ErrInvalidSignature
	}

	v.mu.Lock()
	v.cache[kid] = resp.Key
	v.mu.Unlock()
	return resp.Key, nil
}

func ecdsaPublicKeyFromJWK(jwk WebhookJWK) (*ecdsa.PublicKey, error) {
	if jwk.Kty != "EC" || jwk.Crv != "P-256" {
		return nil, errors.New("unsupported JWK curve or key type")
	}
	xBytes, err := base64.RawURLEncoding.DecodeString(jwk.X)
	if err != nil {
		return nil, err
	}
	yBytes, err := base64.RawURLEncoding.DecodeString(jwk.Y)
	if err != nil {
		return nil, err
	}
	x := new(big.Int).SetBytes(xBytes)
	y := new(big.Int).SetBytes(yBytes)
	curve := elliptic.P256()
	if !curve.IsOnCurve(x, y) {
		return nil, errors.New("JWK coordinates are not on P-256 curve")
	}
	return &ecdsa.PublicKey{
		Curve: curve,
		X:     x,
		Y:     y,
	}, nil
}
