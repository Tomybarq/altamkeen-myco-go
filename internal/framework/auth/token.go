package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// TokenPrefix identifies MyCo personal access tokens in logs and secret
// scanners, mirroring Laravel Sanctum's "id|" prefix convention.
const TokenPrefix = "myco_"

// NewToken returns a fresh opaque bearer token and the SHA-256 hash that is
// persisted in personal_access_tokens.token_hash. The plaintext token is
// shown to the user once and never stored.
func NewToken() (plain, hash string, err error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", fmt.Errorf("auth: generate token: %w", err)
	}
	plain = TokenPrefix + hex.EncodeToString(b[:])
	return plain, HashToken(plain), nil
}

// HashToken returns the lowercase hex SHA-256 of a plaintext token.
func HashToken(plain string) string {
	sum := sha256.Sum256([]byte(plain))
	return hex.EncodeToString(sum[:])
}

// IsTokenFormat reports whether s looks like a MyCo token (used to reject
// obviously malformed Authorization headers before touching the database).
func IsTokenFormat(s string) bool {
	if !strings.HasPrefix(s, TokenPrefix) {
		return false
	}
	rest := s[len(TokenPrefix):]
	if len(rest) != 64 {
		return false
	}
	for _, c := range rest {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
