package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestJWTRequiresExpectedIdentity(t *testing.T) {
	signingKey := make([]byte, 32)
	for _, identity := range []struct{ issuer, subject string }{
		{"", jwtSubject}, {jwtIssuer, ""}, {"other", jwtSubject}, {jwtIssuer, "other"},
	} {
		signed, err := signToken(signingKey, jwt.RegisteredClaims{
			Issuer: identity.issuer, Subject: identity.subject, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := verifyToken(signingKey, signed); err == nil {
			t.Error("expected identity mismatch to be rejected")
		}
	}
}

func TestJWT_SignAndVerify(t *testing.T) {
	secret := []byte("super-secret-key-32-bytes-long!")
	now := time.Now().Unix()

	claims := jwt.RegisteredClaims{
		Subject:   "admin",
		Issuer:    "miyabi",
		IssuedAt:  jwt.NewNumericDate(time.Unix(now, 0)),
		ExpiresAt: jwt.NewNumericDate(time.Unix(now+3600, 0)),
	}

	token, err := signToken(secret, claims)
	if err != nil {
		t.Fatalf("signToken failed: %v", err)
	}

	if token == "" {
		t.Fatal("generated token is empty")
	}

	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 parts, got %d", len(parts))
	}

	verified, err := verifyToken(secret, token)
	if err != nil {
		t.Fatalf("VerifyToken failed: %v", err)
	}

	if verified.Subject != "admin" {
		t.Errorf("expected subject 'admin', got %s", verified.Subject)
	}
	if verified.Issuer != "miyabi" {
		t.Errorf("expected issuer 'miyabi', got %s", verified.Issuer)
	}
	if verified.ExpiresAt == nil || verified.ExpiresAt.Unix() != claims.ExpiresAt.Unix() {
		t.Errorf("expected expires_at %d, got %v", claims.ExpiresAt.Unix(), verified.ExpiresAt)
	}
}

func TestJWT_ExpiredToken(t *testing.T) {
	secret := []byte("secret")
	now := time.Now().Unix()

	claims := jwt.RegisteredClaims{
		Subject:   "admin",
		Issuer:    "miyabi",
		IssuedAt:  jwt.NewNumericDate(time.Unix(now-7200, 0)),
		ExpiresAt: jwt.NewNumericDate(time.Unix(now-3600, 0)), // Expired 1 hour ago
	}

	token, err := signToken(secret, claims)
	if err != nil {
		t.Fatalf("signToken failed: %v", err)
	}

	_, err = verifyToken(secret, token)
	if !errors.Is(err, ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired, got %v", err)
	}
}

func TestJWT_TamperedSignature(t *testing.T) {
	secret := []byte("secret")
	claims := jwt.RegisteredClaims{
		Subject:   "admin",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}

	token, err := signToken(secret, claims)
	if err != nil {
		t.Fatalf("signToken failed: %v", err)
	}

	tampered := token + "tampered"
	_, err = verifyToken(secret, tampered)
	if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
}

func TestJWT_TamperedPayload(t *testing.T) {
	secret := []byte("secret")
	claims := jwt.RegisteredClaims{
		Subject:   "admin",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}

	token, err := signToken(secret, claims)
	if err != nil {
		t.Fatalf("signToken failed: %v", err)
	}

	parts := strings.Split(token, ".")
	tampered := parts[0] + ".eyJzdWIiOiJoYWNrZXIifQ." + parts[2]
	_, err = verifyToken(secret, tampered)
	if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
}

func TestJWT_WrongSecret(t *testing.T) {
	secret1 := []byte("secret1")
	secret2 := []byte("secret2")

	claims := jwt.RegisteredClaims{
		Subject:   "admin",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}

	token, err := signToken(secret1, claims)
	if err != nil {
		t.Fatalf("signToken failed: %v", err)
	}

	_, err = verifyToken(secret2, token)
	if !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("expected ErrInvalidToken, got %v", err)
	}
}

func TestJWT_MalformedToken(t *testing.T) {
	secret := []byte("secret")

	for _, malformed := range []string{
		"",
		"part1.part2",
		"part1.part2.part3.part4",
		"invalid-base64.invalid-base64.invalid-base64",
	} {
		_, err := verifyToken(secret, malformed)
		if !errors.Is(err, ErrInvalidToken) {
			t.Errorf("for input %q: expected ErrInvalidToken, got %v", malformed, err)
		}
	}
}

func TestJWT_LegacyTokenRemainsValid(t *testing.T) {
	secret := []byte("secret")
	now := time.Now().Unix()

	// Sign a token with the legacy claim fields directly, bypassing the current
	// signer, so tokens issued before the switch to golang-jwt keep working.
	payload, err := json.Marshal(jwt.RegisteredClaims{
		Subject:   "admin",
		Issuer:    "miyabi",
		IssuedAt:  jwt.NewNumericDate(time.Unix(now, 0)),
		ExpiresAt: jwt.NewNumericDate(time.Unix(now+3600, 0)),
	})
	if err != nil {
		t.Fatal(err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`)) +
		"." + base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(signingInput))
	legacy := signingInput + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))

	verified, err := verifyToken(secret, legacy)
	if err != nil {
		t.Fatalf("legacy token rejected: %v", err)
	}
	if verified.Subject != "admin" || verified.Issuer != "miyabi" ||
		verified.ExpiresAt == nil || verified.ExpiresAt.Unix() != now+3600 {
		t.Fatalf("unexpected legacy claims: %+v", verified)
	}
}
