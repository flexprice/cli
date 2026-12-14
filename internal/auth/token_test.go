package auth

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestEmailFromToken_ReadsEmailClaim(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"a@b.c"}`))
	if got := EmailFromToken("h." + payload + ".s"); got != "a@b.c" {
		t.Fatalf("got %q", got)
	}
}

func TestEmailFromToken_MalformedReturnsEmpty(t *testing.T) {
	for _, in := range []string{"nope", "a.!!!.c", ""} {
		if got := EmailFromToken(in); got != "" {
			t.Errorf("EmailFromToken(%q) = %q", in, got)
		}
	}
}

func jwt(t *testing.T, claims map[string]any) string {
	t.Helper()
	b, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	return "h." + base64.RawURLEncoding.EncodeToString(b) + ".s"
}

func chosen(clientID, envID string) map[string]any {
	return map[string]any{"mcp_environments": map[string]any{clientID: envID}}
}

func TestEnvironmentFromToken_UsesOwnClientIDWhenNoClaim(t *testing.T) {
	tok := jwt(t, map[string]any{"user_metadata": chosen("cli", "env_1")})
	if got := EnvironmentFromToken(tok, "cli"); got != "env_1" {
		t.Fatalf("got %q", got)
	}
	if got := EnvironmentFromToken(tok, "other"); got != "" {
		t.Fatalf("other client id got %q, want empty", got)
	}
}

func TestEnvironmentFromToken_ClientIDClaimWins(t *testing.T) {
	tok := jwt(t, map[string]any{
		"client_id":     "from-claim",
		"user_metadata": map[string]any{"mcp_environments": map[string]any{"from-claim": "env_a", "cli": "env_b"}},
	})
	if got := EnvironmentFromToken(tok, "cli"); got != "env_a" {
		t.Fatalf("got %q, want env_a", got)
	}
}

func TestEnvironmentFromToken_IgnoresTopLevelEnvironmentID(t *testing.T) {
	tok := jwt(t, map[string]any{"environment_id": "env_top"})
	if got := EnvironmentFromToken(tok, "cli"); got != "" {
		t.Fatalf("top-level environment_id must be ignored, got %q", got)
	}
	tok = jwt(t, map[string]any{"environment_id": "env_top", "user_metadata": chosen("cli", "env_1")})
	if got := EnvironmentFromToken(tok, "cli"); got != "env_1" {
		t.Fatalf("got %q, want env_1", got)
	}
}

func TestEnvironmentFromToken_InvalidIsEmpty(t *testing.T) {
	long := strings.Repeat("a", 129)
	for _, id := range []string{"", "has space", "a/b", long} {
		tok := jwt(t, map[string]any{"user_metadata": chosen("cli", id)})
		if got := EnvironmentFromToken(tok, "cli"); got != "" {
			t.Errorf("id %q accepted as %q", id, got)
		}
	}
	nonString := jwt(t, map[string]any{"user_metadata": map[string]any{"mcp_environments": map[string]any{"cli": 5}}})
	for _, in := range []string{"nope", "a.!!!.c", "", nonString} {
		if got := EnvironmentFromToken(in, "cli"); got != "" {
			t.Errorf("EnvironmentFromToken(%q) = %q", in, got)
		}
	}
}
