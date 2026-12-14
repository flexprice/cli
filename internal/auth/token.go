package auth

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"strings"
)

// EmailFromToken reads the email claim from a JWT without verifying it; the
// value is only shown to the user. Any failure returns an empty string.
func EmailFromToken(accessToken string) string {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		Email string `json:"email"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	return claims.Email
}

var environmentIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// EnvironmentFromToken reads the environment chosen on the consent page from
// user_metadata.mcp_environments, keyed by the token's client_id claim or, when
// absent, clientID. The top-level environment_id claim is deliberately ignored:
// a token carrying it would be bound to that environment by the API.
// No signature check; the API verifies the token. Any failure returns "".
func EnvironmentFromToken(accessToken, clientID string) string {
	parts := strings.Split(accessToken, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var claims struct {
		ClientID     string `json:"client_id"`
		UserMetadata struct {
			Environments map[string]any `json:"mcp_environments"`
		} `json:"user_metadata"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return ""
	}
	key := clientID
	if claims.ClientID != "" {
		key = claims.ClientID
	}
	id, _ := claims.UserMetadata.Environments[key].(string)
	if !environmentIDPattern.MatchString(id) {
		return ""
	}
	return id
}
