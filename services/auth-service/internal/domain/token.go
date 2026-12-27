package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"time"
)

const tokenBytes = 32

// TokenHash is the only form in which a refresh token is stored. A fast hash
// is enough, because the token itself is random.
type TokenHash [sha256.Size]byte

// NewToken is a refresh token that is about to be stored.
type NewToken struct {
	ID   string
	Hash TokenHash
}

// UsedToken is a refresh token that was just exchanged for a new one.
type UsedToken struct {
	UserID          string
	FamilyID        string
	FamilyExpiresAt time.Time
}

// RevokeReason explains why a session ended.
type RevokeReason string

// Reasons known to the database.
const (
	RevokedByLogout RevokeReason = "logout"
	RevokedByReuse  RevokeReason = "reuse_detected"
	RevokedDisabled RevokeReason = "user_disabled"
)

// GenerateToken returns a random refresh token and its hash.
func GenerateToken() (token string, hash TokenHash) {
	raw := make([]byte, tokenBytes)
	_, _ = rand.Read(raw) // never fails, see crypto/rand
	token = base64.RawURLEncoding.EncodeToString(raw)
	return token, sha256.Sum256([]byte(token))
}

// HashToken returns the hash of a token sent by a client. ok is false when the
// value cannot be a refresh token.
func HashToken(token string) (hash TokenHash, ok bool) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(raw) != tokenBytes {
		return TokenHash{}, false
	}
	return sha256.Sum256([]byte(token)), true
}
