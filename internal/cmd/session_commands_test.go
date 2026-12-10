package cmd

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/keyring"
	"github.com/flexprice/cli/internal/session"
)

func runCmd(f *sessionFixture, c *cobra.Command, args ...string) error {
	c.SetArgs(args)
	c.SetOut(&strings.Builder{})
	c.SetErr(&strings.Builder{})
	return c.ExecuteContext(f.t.Context())
}

func TestWhoami_SessionShowsTheSpecLinesAndNoTokens(t *testing.T) {
	f := newSessionFixture(t, production)

	if err := runCmd(f, newWhoamiCommand(f.g)); err != nil {
		t.Fatalf("whoami: %v", err)
	}
	want := strings.Join([]string{
		"Profile:      us",
		"Signed in as: you@example.com",
		"Region:       us",
		"Environment:  Production (production)",
		"Base URL:     " + f.api.URL + "/v1",
		"Credentials:  OAuth",
		"",
	}, "\n")
	if got := f.out.String(); got != want {
		t.Errorf("whoami:\n%s\nwant:\n%s", got, want)
	}
	for _, secret := range []string{"access-secret", "refresh-secret", "access-s", "refresh-"} {
		if strings.Contains(f.out.String()+f.errOut.String(), secret) {
			t.Errorf("output contains %q", secret)
		}
	}
	if n := len(f.requests()) + len(f.oauth.tokenForms()) + len(f.oauth.endedSessions()); n != 0 {
		t.Errorf("whoami made %d network calls", n)
	}
}

func TestWhoami_SessionLeavesTheLabelOut(t *testing.T) {
	f := newSessionFixture(t, production)
	p := f.sessionProfile()
	p.Label = "work"
	f.writeConfig("us", map[string]config.Profile{"us": p})

	if err := runCmd(f, newWhoamiCommand(f.g)); err != nil {
		t.Fatalf("whoami: %v", err)
	}
	if strings.Contains(f.out.String(), "Label") || strings.Contains(f.out.String(), "work") {
		t.Errorf("whoami shows the label:\n%s", f.out.String())
	}
}

func TestWhoami_APIKeyProfileNamesTheCredentialsWithoutTheKeyOrLabel(t *testing.T) {
	f := newSessionFixture(t)
	f.writeConfig("key", map[string]config.Profile{
		"key": {Region: "us", BaseURL: "https://api.example.com/v1", Label: "ci", KeyRef: "keyring:key"},
	})
	if err := f.store.Set("key", "sk_live_0123456789"); err != nil {
		t.Fatal(err)
	}

	if err := runCmd(f, newWhoamiCommand(f.g)); err != nil {
		t.Fatalf("whoami: %v", err)
	}
	want := strings.Join([]string{
		"Profile:      key",
		"Region:       us",
		"Base URL:     https://api.example.com/v1",
		"Credentials:  API key",
		"Key backend:  " + f.store.Name(),
		"",
	}, "\n")
	if got := f.out.String(); got != want {
		t.Errorf("whoami:\n%s\nwant:\n%s", got, want)
	}
	for _, part := range []string{"sk_live", "6789", "89\n"} {
		if strings.Contains(f.out.String()+f.errOut.String(), part) {
			t.Errorf("whoami printed part of the key (%q)", part)
		}
	}
}

func TestWhoami_APIKeyProfileWithoutAStoredKeySaysSo(t *testing.T) {
	f := newSessionFixture(t)
	f.writeConfig("key", map[string]config.Profile{
		"key": {Region: "us", BaseURL: "https://api.example.com/v1", KeyRef: "keyring:key"},
	})

	if err := runCmd(f, newWhoamiCommand(f.g)); err != nil {
		t.Fatalf("whoami: %v", err)
	}
	if !strings.Contains(f.out.String(), "Credentials:  API key (not stored; run flexprice login)\n") {
		t.Errorf("whoami:\n%s", f.out.String())
	}
}

func TestLogout_SessionEndsItDeletesBothEntriesAndTheProfile(t *testing.T) {
	f := newSessionFixture(t, production)
	f.writeConfig("us", map[string]config.Profile{"us": f.sessionProfile(), "other": {Region: "in"}})

	if err := runCmd(f, newLogoutCommand(f.g, "test")); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if got := f.oauth.endedSessions(); len(got) != 1 || got[0] != "access-secret" {
		t.Errorf("ended sessions = %v", got)
	}
	for _, name := range []string{"us.refresh", "us.access"} {
		if _, err := f.store.Get(name); !errors.Is(err, keyring.ErrNotFound) {
			t.Errorf("entry %q: err = %v, want it deleted", name, err)
		}
	}
	cfg := f.config()
	if _, ok := cfg.Profiles["us"]; ok {
		t.Error("profile us still stored")
	}
	if cfg.DefaultProfile != "other" {
		t.Errorf("default profile = %q, want other", cfg.DefaultProfile)
	}
	if got := f.errOut.String(); got != "✓ Removed profile \"us\"\n" {
		t.Errorf("output = %q", got)
	}
}

func TestLogout_SessionRenewsFirstWhenTheAccessTokenIsExpiring(t *testing.T) {
	f := newSessionFixture(t, production)
	tok, err := session.Load(f.store, "us")
	if err != nil {
		t.Fatal(err)
	}
	tok.ExpiresAt = tok.ExpiresAt.Add(-2 * time.Hour)
	if err := session.Save(f.store, "us", tok); err != nil {
		t.Fatal(err)
	}

	if err := runCmd(f, newLogoutCommand(f.g, "test")); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if got := f.oauth.endedSessions(); len(got) != 1 || got[0] != "renewed-access" {
		t.Errorf("ended sessions = %v, want the renewed token", got)
	}
}

func TestLogout_ServerFailureStillRemovesLocally(t *testing.T) {
	f := newSessionFixture(t, production)
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"msg":"boom"}`))
	}))
	t.Cleanup(failing.Close)
	p := f.sessionProfile()
	p.Issuer = failing.URL + "/auth/v1"
	f.writeConfig("us", map[string]config.Profile{"us": p})

	if err := runCmd(f, newLogoutCommand(f.g, "test")); err != nil {
		t.Fatalf("logout: %v", err)
	}
	out := f.errOut.String()
	if !strings.Contains(out, "Couldn't end the session on the server (boom (HTTP 500)); it was removed from this machine.\n") {
		t.Errorf("output:\n%s", out)
	}
	if !strings.Contains(out, `Removed profile "us"`) {
		t.Errorf("output:\n%s", out)
	}
	if _, err := f.store.Get("us.refresh"); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("refresh entry: err = %v, want it deleted", err)
	}
	if _, ok := f.config().Profiles["us"]; ok {
		t.Error("profile still stored")
	}
	if strings.Contains(out, "access-secret") || strings.Contains(out, "refresh-secret") {
		t.Errorf("output shows a token:\n%s", out)
	}
}

// Tokens another command already removed leave nothing to end at the server.
func TestLogout_SessionWithoutTokensSaysNothingAboutTheServer(t *testing.T) {
	f := newSessionFixture(t, production)
	if err := session.Delete(f.store, "us"); err != nil {
		t.Fatal(err)
	}

	if err := runCmd(f, newLogoutCommand(f.g, "test")); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if got := f.errOut.String(); got != "✓ Removed profile \"us\"\n" {
		t.Errorf("output = %q", got)
	}
	if n := len(f.oauth.endedSessions()); n != 0 {
		t.Errorf("sessions ended = %d", n)
	}
	if _, ok := f.config().Profiles["us"]; ok {
		t.Error("profile still stored")
	}
}

// notFoundStore reports every Delete as the OS keychain does for an entry that
// is already gone.
type notFoundStore struct{ *fakeStore }

func (s notFoundStore) Delete(name string) error {
	_ = s.fakeStore.Delete(name)
	return fmt.Errorf("%w: secret not found", keyring.ErrNotFound)
}

// failingDeleteStore fails to delete one entry and reports every other as
// already gone.
type failingDeleteStore struct {
	*fakeStore
	failing string
}

func (s failingDeleteStore) Delete(name string) error {
	if name == s.failing {
		return errors.New("keychain locked")
	}
	return fmt.Errorf("%w: secret not found", keyring.ErrNotFound)
}

func TestDeleteSession_ToleratesNotFoundOnly(t *testing.T) {
	if err := deleteSession(notFoundStore{newFakeStore()}, "us"); err != nil {
		t.Errorf("not found on every entry: %v", err)
	}
	for _, failing := range []string{"us.refresh", "us.access", "us"} {
		err := deleteSession(failingDeleteStore{newFakeStore(), failing}, "us")
		if err == nil || !strings.Contains(err.Error(), "keychain locked") {
			t.Errorf("%s fails beside not-found entries: err = %v, want the failure", failing, err)
		}
	}
}

// A profile an earlier build stored keeps its refresh token in the key entry;
// logout removes that too.
func TestLogout_SessionRemovesAnEarlierBuildsEntries(t *testing.T) {
	f := newSessionFixture(t, production)
	if err := session.Delete(f.store, "us"); err != nil {
		t.Fatal(err)
	}
	_ = f.store.Set("us", "refresh-secret")
	_ = f.store.Set("us.access", `{"access_token":"access-secret","expires_at":"2099-01-01T00:00:00Z"}`)

	if err := runCmd(f, newLogoutCommand(f.g, "test")); err != nil {
		t.Fatalf("logout: %v", err)
	}
	for _, name := range []string{"us", "us.refresh", "us.access"} {
		if _, err := f.store.Get(name); !errors.Is(err, keyring.ErrNotFound) {
			t.Errorf("entry %q: err = %v, want it deleted", name, err)
		}
	}
	if _, ok := f.config().Profiles["us"]; ok {
		t.Error("profile still stored")
	}
	if got := f.errOut.String(); got != "✓ Removed profile \"us\"\n" {
		t.Errorf("output = %q", got)
	}
}

func TestLogout_APIKeyProfileIsUnchanged(t *testing.T) {
	f := newSessionFixture(t)
	f.writeConfig("key", map[string]config.Profile{"key": {Region: "us", BaseURL: f.api.URL + "/v1", KeyRef: "keyring:key"}})
	if err := f.store.Set("key", "sk_live"); err != nil {
		t.Fatal(err)
	}

	if err := runCmd(f, newLogoutCommand(f.g, "test")); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := f.store.Get("key"); !errors.Is(err, keyring.ErrNotFound) {
		t.Errorf("key entry: err = %v, want it deleted", err)
	}
	if len(f.config().Profiles) != 0 {
		t.Errorf("profiles = %v", f.config().Profiles)
	}
	if n := len(f.oauth.endedSessions()); n != 0 {
		t.Errorf("sessions ended = %d", n)
	}
	if got := f.errOut.String(); got != "✓ Removed profile \"key\"\n" {
		t.Errorf("output = %q", got)
	}
}

func runEnvList(f *sessionFixture) error {
	c := newEnvCommand(f.g, "test")
	return runCmd(f, c, "list")
}

func TestEnvList_SessionSendsNoEnvironmentHeaderAndMarksTheCurrentOne(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)

	if err := runEnvList(f); err != nil {
		t.Fatalf("env list: %v", err)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("API requests = %d, want 1", len(reqs))
	}
	if got := reqs[0].Get("X-Environment-ID"); got != "" {
		t.Errorf("X-Environment-ID = %q, want none", got)
	}
	if got := reqs[0].Get("Authorization"); got != "Bearer access-secret" {
		t.Errorf("Authorization = %q", got)
	}

	lines := strings.Split(strings.TrimSpace(f.out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("output:\n%s", f.out.String())
	}
	if !strings.Contains(lines[1], "Production") || !strings.HasSuffix(lines[1], "*") {
		t.Errorf("current environment is not marked: %q", lines[1])
	}
	if !strings.Contains(lines[2], "Sandbox") || strings.Contains(lines[2], "*") {
		t.Errorf("other environment is marked: %q", lines[2])
	}
	if got := f.errOut.String(); !strings.Contains(got, "Switch with: flexprice switch") || strings.Contains(got, "Your key") {
		t.Errorf("footer = %q", got)
	}
}

func TestEnvList_APIKeyKeepsItsTableAndFooter(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	f.g.APIKey = "sk_flag"

	if err := runEnvList(f); err != nil {
		t.Fatalf("env list: %v", err)
	}
	reqs := f.requests()
	if len(reqs) != 1 || reqs[0].Get("x-api-key") != "sk_flag" || reqs[0].Get("Authorization") != "" {
		t.Fatalf("headers = %v", reqs)
	}
	if strings.Contains(f.out.String(), "*") || strings.Contains(f.out.String(), "CURRENT") {
		t.Errorf("a key listing marks a current environment:\n%s", f.out.String())
	}
	if got := f.errOut.String(); !strings.Contains(got, "Your key is scoped to one of these, but the API does not say which.") {
		t.Errorf("footer = %q", got)
	}
}

// Fails the n-th read of every entry with a keychain error.
type unreadableStore struct {
	*fakeStore
	failOn int
	reads  int
}

func (s *unreadableStore) Get(name string) (string, error) {
	s.reads++
	if s.reads == s.failOn {
		return "", errors.New("keychain locked")
	}
	return s.fakeStore.Get(name)
}

func TestReadPrior_UnreadableKeychainNamesTheCredentialsAndTheNextStep(t *testing.T) {
	want := `read the stored credentials for profile "us": keychain locked; check your keychain, or run flexprice logout --profile us`
	// 1: the session's refresh entry. 2: the API-key entry, once the session
	// turned out to be absent.
	for _, failOn := range []int{1, 2} {
		store := &unreadableStore{fakeStore: newFakeStore(), failOn: failOn}
		_, err := readPrior(store, "us")
		if err == nil || err.Error() != want {
			t.Errorf("read %d failing: err = %v, want %q", failOn, err, want)
		}
	}
}
