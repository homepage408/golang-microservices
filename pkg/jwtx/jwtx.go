// Package jwtx issues and verifies the RS256 access tokens. Only auth-service
// holds the private key.
package jwtx

import (
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

const (
	minKeyBits = 2048
	leeway     = 30 * time.Second
)

type claims struct {
	jwt.RegisteredClaims
	Role string `json:"role"`
}

// Signer issues access tokens.
type Signer struct {
	key      *rsa.PrivateKey
	keyID    string
	issuer   string
	audience string
	ttl      time.Duration
}

// NewSigner takes the private key as base64-encoded PEM.
func NewSigner(privateKeyBase64, keyID, issuer, audience string, ttl time.Duration) (*Signer, error) {
	pem, err := base64.StdEncoding.DecodeString(privateKeyBase64)
	if err != nil {
		return nil, errors.New("JWT private key is not valid base64")
	}
	key, err := jwt.ParseRSAPrivateKeyFromPEM(pem)
	if err != nil {
		// The parser error is dropped, because it could quote key material.
		return nil, errors.New("JWT private key is not a valid RSA key in PEM format")
	}
	if key.N.BitLen() < minKeyBits {
		return nil, fmt.Errorf("JWT private key has fewer than %d bits", minKeyBits)
	}
	if keyID == "" || issuer == "" || audience == "" || ttl <= 0 {
		return nil, errors.New("JWT key ID, issuer, audience and lifetime are required")
	}
	return &Signer{key: key, keyID: keyID, issuer: issuer, audience: audience, ttl: ttl}, nil
}

// Sign returns a token for the user and how long it is valid.
func (s *Signer) Sign(userID, role string) (token string, ttl time.Duration, err error) {
	now := time.Now()
	t := jwt.NewWithClaims(jwt.SigningMethodRS256, claims{
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        uuid.NewString(),
			Issuer:    s.issuer,
			Audience:  jwt.ClaimStrings{s.audience},
			Subject:   userID,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(s.ttl)),
		},
		Role: role,
	})
	t.Header["kid"] = s.keyID
	token, err = t.SignedString(s.key)
	if err != nil {
		return "", 0, fmt.Errorf("sign access token: %w", err)
	}
	return token, s.ttl, nil
}

// User is the verified content of a token.
type User struct {
	ID   string
	Role string
}

// Verifier checks access tokens.
type Verifier struct {
	keys   map[string]*rsa.PublicKey
	parser *jwt.Parser
}

// NewVerifier takes the public keys by key ID, as base64-encoded PEM. Passing
// the previous key next to the current one allows key rotation.
func NewVerifier(publicKeysBase64 map[string]string, issuer, audience string) (*Verifier, error) {
	if len(publicKeysBase64) == 0 || issuer == "" || audience == "" {
		return nil, errors.New("JWT public key, issuer and audience are required")
	}
	keys := make(map[string]*rsa.PublicKey, len(publicKeysBase64))
	for id, encoded := range publicKeysBase64 {
		pem, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, fmt.Errorf("JWT public key %q is not valid base64", id)
		}
		key, err := jwt.ParseRSAPublicKeyFromPEM(pem)
		if err != nil {
			return nil, fmt.Errorf("JWT public key %q: %w", id, err)
		}
		if id == "" || key.N.BitLen() < minKeyBits {
			return nil, fmt.Errorf("JWT public key %q needs an ID and at least %d bits", id, minKeyBits)
		}
		keys[id] = key
	}
	return &Verifier{keys: keys, parser: jwt.NewParser(
		// Pinning the algorithm blocks "none" and signing with the public key.
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithAudience(audience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(leeway),
	)}, nil
}

// Verify returns the user of a valid token.
func (v *Verifier) Verify(token string) (User, error) {
	var c claims
	_, err := v.parser.ParseWithClaims(token, &c, func(t *jwt.Token) (any, error) {
		id, _ := t.Header["kid"].(string)
		key, ok := v.keys[id]
		if !ok {
			return nil, errors.New("unknown key ID")
		}
		return key, nil
	})
	if err != nil {
		return User{}, err
	}
	if err := uuid.Validate(c.Subject); err != nil || c.Role == "" {
		return User{}, errors.New("token has no valid subject or role")
	}
	return User{ID: c.Subject, Role: c.Role}, nil
}
