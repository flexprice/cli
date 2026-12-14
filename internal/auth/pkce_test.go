package auth

import (
	"net/url"
	"regexp"
	"testing"
)

func TestChallenge_MatchesRFC7636Vector(t *testing.T) {
	got := Challenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")
	if got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("got %q", got)
	}
}

func TestNewVerifier_Is43URLSafeCharsAndRandom(t *testing.T) {
	a, err := NewVerifier()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewVerifier()
	if err != nil {
		t.Fatal(err)
	}
	if len(a) != 43 {
		t.Fatalf("len = %d", len(a))
	}
	if !regexp.MustCompile(`^[A-Za-z0-9_-]+$`).MatchString(a) {
		t.Fatalf("not url-safe: %q", a)
	}
	if a == b {
		t.Fatal("two verifiers are identical")
	}
}

func TestNewState_IsRandom(t *testing.T) {
	a, err := NewState()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewState()
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("two states are identical")
	}
	if len(a) != 43 {
		t.Fatalf("len = %d", len(a))
	}
}

func TestAuthorizeURL_CarriesEveryParameter(t *testing.T) {
	raw := AuthorizeURL("https://x.supabase.co/auth/v1", "cid", "http://127.0.0.1:5/callback", "st", "ch")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Host != "x.supabase.co" || u.Path != "/auth/v1/oauth/authorize" {
		t.Fatalf("url = %s", raw)
	}
	want := map[string]string{
		"response_type":         "code",
		"client_id":             "cid",
		"redirect_uri":          "http://127.0.0.1:5/callback",
		"scope":                 "email profile",
		"state":                 "st",
		"code_challenge":        "ch",
		"code_challenge_method": "S256",
	}
	q := u.Query()
	for k, v := range want {
		if got := q.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}
