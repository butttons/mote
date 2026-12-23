package daemon

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var bearerHeaderPattern = regexp.MustCompile(`(?i)^Bearer\s+(.+)$`)

func AuthTokenPathFor(configDir string) string {
	return filepath.Join(configDir, "auth-token")
}

// ReadAuthToken returns the persisted token (or "" if missing/unreadable).
func ReadAuthToken(configDir string) string {
	data, err := os.ReadFile(AuthTokenPathFor(configDir))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// EnsureAuthToken loads or creates ~/.config/mote/auth-token with 0600 perms.
func EnsureAuthToken(configDir string) (token string, path string, created bool, err error) {
	if err := os.MkdirAll(configDir, 0o700); err != nil {
		return "", "", false, err
	}
	tokenPath := AuthTokenPathFor(configDir)
	if data, readErr := os.ReadFile(tokenPath); readErr == nil {
		existing := strings.TrimSpace(string(data))
		if existing != "" {
			_ = os.Chmod(tokenPath, 0o600)
			return existing, tokenPath, false, nil
		}
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", "", false, err
	}
	token = hex.EncodeToString(buf)
	if err := os.WriteFile(tokenPath, []byte(token+"\n"), 0o600); err != nil {
		return "", "", false, err
	}
	_ = os.Chmod(tokenPath, 0o600)
	return token, tokenPath, true, nil
}

func BearerTokenFromHeader(header string) string {
	header = strings.TrimSpace(header)
	if header == "" {
		return ""
	}
	match := bearerHeaderPattern.FindStringSubmatch(header)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

func tokenEqual(expected, provided string) bool {
	if expected == "" {
		return true
	}
	if provided == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(provided)) == 1
}

// AuthorizedHTTP checks Authorization Bearer header and ?token= query token.
func AuthorizedHTTP(r *http.Request, expected string) bool {
	if expected == "" {
		return true
	}
	if tokenEqual(expected, BearerTokenFromHeader(r.Header.Get("Authorization"))) {
		return true
	}
	return tokenEqual(expected, r.URL.Query().Get("token"))
}

// AuthorizedWS checks Authorization Bearer header and ?token= query token for upgrades.
func AuthorizedWS(r *http.Request, expected string) bool {
	return AuthorizedHTTP(r, expected)
}
