// Package auth holds the pure building blocks of browser login: PKCE,
// authorize URL, callback parsing and per-region login settings.
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
)

func randomString() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// NewVerifier returns a PKCE code verifier (43 URL-safe characters).
func NewVerifier() (string, error) { return randomString() }

// NewState returns an unguessable value that ties a callback to its login.
func NewState() (string, error) { return randomString() }

// Challenge derives the S256 code challenge for a verifier.
func Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthorizeURL builds the authorization request URL for an issuer.
func AuthorizeURL(issuer, clientID, redirectURI, state, challenge string) string {
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"scope":                 {"email profile"},
		"state":                 {state},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
	}
	return strings.TrimRight(issuer, "/") + "/oauth/authorize?" + q.Encode()
}
