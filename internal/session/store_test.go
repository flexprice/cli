package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flexprice/cli/internal/keyring"
)

// memStore is a race-safe stand-in for the keychain.
type memStore struct {
	mu      sync.Mutex
	entries map[string]string
}

func newMemStore() *memStore { return &memStore{entries: map[string]string{}} }

func (s *memStore) Set(name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[name] = value
	return nil
}

func (s *memStore) Get(name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.entries[name]
	if !ok {
		return "", fmt.Errorf("%w: secret not found", keyring.ErrNotFound)
	}
	return v, nil
}

func (s *memStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, name)
	return nil
}

func (s *memStore) Name() string { return "memory" }

// failingStore refuses to write one entry.
type failingStore struct {
	*memStore
	failSet string
}

func (s failingStore) Set(name, value string) error {
	if name == s.failSet {
		return errors.New("keychain write failed")
	}
	return s.memStore.Set(name, value)
}

func (s *memStore) has(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.entries[name]
	return ok
}

func (s *memStore) raw(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.entries[name]
}

func TestSaveLoad_RoundTrip(t *testing.T) {
	store := newMemStore()
	ist := time.FixedZone("IST", 5*3600+1800)
	want := Tokens{
		AccessToken:  "access-1",
		RefreshToken: "refresh-1",
		ExpiresAt:    time.Date(2026, 12, 8, 15, 30, 0, 0, ist),
	}

	if err := Save(store, "us", want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(store, "us")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.AccessToken != want.AccessToken || got.RefreshToken != want.RefreshToken || !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("Load = %+v, want %+v", got, want)
	}

	if store.raw("us.refresh") != "refresh-1" {
		t.Errorf("entry %q = %q, want the refresh token", "us.refresh", store.raw("us.refresh"))
	}
	// An older CLI reads the entry named after the profile as an API key.
	if store.has("us") {
		t.Errorf("entry %q written: an older CLI would send it as an API key", "us")
	}
	var rec map[string]string
	if err := json.Unmarshal([]byte(store.raw("us.access")), &rec); err != nil {
		t.Fatalf("entry us.access is not JSON: %v", err)
	}
	if rec["access_token"] != "access-1" {
		t.Errorf("access_token = %q", rec["access_token"])
	}
	if rec["expires_at"] != "2026-12-08T10:00:00Z" {
		t.Errorf("expires_at = %q, want RFC 3339 UTC", rec["expires_at"])
	}
}

func TestSave_EachEntryFitsTheWindowsLimit(t *testing.T) {
	store := newMemStore()
	tok := Tokens{
		AccessToken:  strings.Repeat("a", 2048),
		RefreshToken: strings.Repeat("r", 2048),
		ExpiresAt:    time.Now(),
	}
	if err := Save(store, "us", tok); err != nil {
		t.Fatalf("Save: %v", err)
	}
	for _, name := range []string{"us.refresh", "us.access"} {
		if n := len(store.raw(name)); n == 0 || n >= 2500 {
			t.Errorf("entry %q is %d bytes, want under 2500", name, n)
		}
	}
}

// If the second write fails, the new refresh token must already be stored: the
// server has rotated the old one away, while the old access token still renews.
func TestSave_WritesTheRefreshTokenFirst(t *testing.T) {
	mem := newMemStore()
	_ = mem.Set("us.refresh", "refresh-1")
	_ = mem.Set("us.access", `{"access_token":"access-1","expires_at":"2026-12-08T10:00:00Z"}`)
	store := failingStore{memStore: mem, failSet: "us.access"}

	err := Save(store, "us", Tokens{AccessToken: "access-2", RefreshToken: "refresh-2", ExpiresAt: time.Now()})
	if err == nil {
		t.Fatal("want the failed write reported")
	}
	if got := mem.raw("us.refresh"); got != "refresh-2" {
		t.Errorf("refresh entry = %q, want the new refresh token", got)
	}
}

func TestSaveLoad_FileBackend(t *testing.T) {
	store := &keyring.FileStore{Dir: t.TempDir()}
	want := Tokens{AccessToken: "access-1", RefreshToken: "refresh-1", ExpiresAt: time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)}
	if err := Save(store, "in", want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(store, "in")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if got.AccessToken != want.AccessToken || got.RefreshToken != want.RefreshToken || !got.ExpiresAt.Equal(want.ExpiresAt) {
		t.Errorf("Load = %+v, want %+v", got, want)
	}
}

func TestLoad_FailsWhenAnEntryIsMissing(t *testing.T) {
	access := `{"access_token":"a","expires_at":"2026-12-08T10:00:00Z"}`
	cases := map[string]map[string]string{
		"no refresh token": {"us.access": access},
		"no access token":  {"us.refresh": "refresh-1"},
		"nothing":          {},
		// An earlier build kept the refresh token in the key entry.
		"refresh token in the key entry": {"us": "refresh-1", "us.access": access},
	}
	for name, entries := range cases {
		t.Run(name, func(t *testing.T) {
			store := &memStore{entries: entries}
			_, err := Load(store, "us")
			if err == nil {
				t.Fatal("want an error")
			}
			if !strings.Contains(err.Error(), `"us"`) || !strings.Contains(err.Error(), "flexprice login") {
				t.Errorf("error = %q, want it to name the profile and flexprice login", err)
			}
		})
	}
}

func TestLoad_CorruptAccessEntry(t *testing.T) {
	cases := map[string]string{
		"not json":       "secret-ish{",
		"no token":       `{"expires_at":"2026-12-08T10:00:00Z"}`,
		"bad expires_at": `{"access_token":"a","expires_at":"tomorrow"}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			store := &memStore{entries: map[string]string{"us.refresh": "refresh-1", "us.access": raw}}
			_, err := Load(store, "us")
			if err == nil {
				t.Fatal("want an error")
			}
			if strings.Contains(err.Error(), "secret-ish") {
				t.Errorf("error leaks the stored value: %q", err)
			}
		})
	}
}

func TestDelete_RemovesBothEntries(t *testing.T) {
	store := newMemStore()
	if err := Save(store, "us", Tokens{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	_ = store.Set("other", "kept")
	_ = store.Set("us", "sk_key")

	if err := Delete(store, "us"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if store.has("us.refresh") || store.has("us.access") {
		t.Errorf("entries left after Delete: %v", store.entries)
	}
	if !store.has("other") {
		t.Error("Delete removed another profile's entry")
	}
	if store.raw("us") != "sk_key" {
		t.Error("Delete removed the API-key entry")
	}
}

func TestLoad_MissingEntriesAreErrNoSession(t *testing.T) {
	store := newMemStore()
	_, err := Load(store, "us")
	if !errors.Is(err, ErrNoSession) {
		t.Fatalf("err = %v, want ErrNoSession", err)
	}
	if want := `no session stored for profile "us" (no stored credential: secret not found); run: flexprice login`; err.Error() != want {
		t.Errorf("err = %q, want %q", err, want)
	}

	_ = store.Set("us.refresh", "refresh-1")
	if _, err := Load(store, "us"); !errors.Is(err, ErrNoSession) {
		t.Errorf("a missing access entry: err = %v, want ErrNoSession", err)
	}
}

// getFailStore fails every read with err.
type getFailStore struct {
	*memStore
	err error
}

func (s getFailStore) Get(string) (string, error) { return "", s.err }

// A keychain that cannot be read is not an ended session: the cause survives
// and nothing says the session is missing.
func TestLoad_UnreadableKeychainIsNotErrNoSession(t *testing.T) {
	cause := errors.New("OS keychain get timed out after 8s")
	_, err := Load(getFailStore{newMemStore(), cause}, "us")
	if err == nil || errors.Is(err, ErrNoSession) {
		t.Fatalf("err = %v, want an error other than ErrNoSession", err)
	}
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %q, want the cause kept", err)
	}
	if strings.Contains(err.Error(), "no session stored") {
		t.Errorf("err = %q claims there is no session", err)
	}
}

func TestLoad_IncompleteEntryIsErrIncompleteSession(t *testing.T) {
	store := newMemStore()
	_ = store.Set("us.refresh", "refresh-1")
	_ = store.Set("us.access", "not json")
	if _, err := Load(store, "us"); !errors.Is(err, ErrIncompleteSession) {
		t.Fatalf("err = %v, want ErrIncompleteSession", err)
	}
}

// goneStore reports a Delete as the OS keychain does for an entry that is
// already gone, except for the entry in failing.
type goneStore struct {
	*memStore
	failing string
}

func (s goneStore) Delete(name string) error {
	if name == s.failing {
		return errors.New("keychain locked")
	}
	return fmt.Errorf("%w: %w", keyring.ErrNotFound, errors.New("secret not found in keyring"))
}

// An entry that is already gone is removed as far as Delete is concerned; any
// other failure is still reported.
func TestDelete_ToleratesEntriesAlreadyGone(t *testing.T) {
	if err := Delete(goneStore{memStore: newMemStore()}, "us"); err != nil {
		t.Errorf("both entries gone: err = %v, want nil", err)
	}
	for _, failing := range []string{"us.refresh", "us.access"} {
		err := Delete(goneStore{memStore: newMemStore(), failing: failing}, "us")
		if err == nil || err.Error() != "keychain locked" {
			t.Errorf("%s fails: err = %v, want only that failure", failing, err)
		}
	}
}
