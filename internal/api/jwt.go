package api

import (
	"errors"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/ppxb/miyabi/internal/domain"
)

var (
	ErrInvalidToken = domain.E(domain.KindUnauthorized, "无效的认证令牌", nil)
	ErrTokenExpired = domain.E(domain.KindUnauthorized, "认证令牌已过期，请重新登录", nil)
)

// jwtClaims represents standard JWT claims for Miyabi session authentication.
type jwtClaims struct {
	Subject   string `json:"sub"`
	Issuer    string `json:"iss"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

// jwtClockSkew tolerates small clock differences when checking expiration.
const jwtClockSkew = 60 * time.Second
const jwtIssuer = "miyabi"
const jwtSubject = "admin"

// signToken generates an HS256 JWT string for the session claims.
func signToken(secret []byte, claims jwtClaims) (string, error) {
	if len(secret) == 0 {
		return "", errors.New("jwt secret must not be empty")
	}

	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Subject:   claims.Subject,
		Issuer:    claims.Issuer,
		IssuedAt:  jwt.NewNumericDate(time.Unix(claims.IssuedAt, 0)),
		ExpiresAt: jwt.NewNumericDate(time.Unix(claims.ExpiresAt, 0)),
	})
	return token.SignedString(secret)
}

// verifyToken decodes and cryptographically validates an HS256 JWT string.
func verifyToken(secret []byte, tokenString string) (*jwtClaims, error) {
	if len(secret) == 0 {
		return nil, errors.New("jwt secret must not be empty")
	}

	registered := &jwt.RegisteredClaims{}
	_, err := jwt.ParseWithClaims(
		tokenString,
		registered,
		func(*jwt.Token) (any, error) { return secret, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithExpirationRequired(),
		jwt.WithIssuer(jwtIssuer),
		jwt.WithSubject(jwtSubject),
		jwt.WithLeeway(jwtClockSkew),
	)
	if err != nil {
		if errors.Is(err, jwt.ErrTokenExpired) {
			return nil, ErrTokenExpired
		}
		return nil, ErrInvalidToken
	}

	claims := &jwtClaims{
		Subject:   registered.Subject,
		Issuer:    registered.Issuer,
		ExpiresAt: registered.ExpiresAt.Unix(),
	}
	if registered.IssuedAt != nil {
		claims.IssuedAt = registered.IssuedAt.Unix()
	}
	return claims, nil
}
