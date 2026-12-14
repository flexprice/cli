package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/keyring"
)

// ErrNoSession means nothing is stored for the profile: it never logged in, or
// another command removed the tokens after a refused refresh.
var ErrNoSession = errors.New("no session stored")

// ErrIncompleteSession means entries exist but cannot be used: a missing or
// unreadable field, or a half-written pair.
var ErrIncompleteSession = errors.New("stored session is incomplete")

// Tokens is a browser login's OAuth session.
type Tokens struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    time.Time
}

// Two entries keep each one under go-keyring's ~2.5 KB Windows limit, which an
// access token carrying user metadata can approach on its own. Neither is the
// entry named after the profile: every CLI version reads that one as an API
// key, so an older binary would send or print a refresh token kept there.
func refreshEntry(profile string) string { return profile + ".refresh" }

func accessEntry(profile string) string { return profile + ".access" }

type accessRecord struct {
	AccessToken string `json:"access_token"`
	ExpiresAt   string `json:"expires_at"`
}

// Save stores the refresh token under profile.refresh and the access token
// with its expiry under profile.access.
func Save(store config.Store, profile string, t Tokens) error {
	raw, err := json.Marshal(accessRecord{
		AccessToken: t.AccessToken,
		ExpiresAt:   t.ExpiresAt.UTC().Format(time.RFC3339),
	})
	if err != nil {
		return fmt.Errorf("encode the session: %w", err)
	}
	// Refresh token first: if the second write fails, the new refresh token
	// sits beside the old access token and still renews. The other order would
	// keep a refresh token the server has already rotated away.
	if err := store.Set(refreshEntry(profile), t.RefreshToken); err != nil {
		return fmt.Errorf("store the session for profile %q: %w", profile, err)
	}
	if err := store.Set(accessEntry(profile), string(raw)); err != nil {
		return fmt.Errorf("store the session for profile %q: %w", profile, err)
	}
	return nil
}

// Load reads the session Save stored. Both entries must be present. Only a
// missing entry is ErrNoSession; a keychain that cannot be read keeps its own
// error, so it is not mistaken for an ended session.
func Load(store config.Store, profile string) (Tokens, error) {
	refresh, err := store.Get(refreshEntry(profile))
	if err != nil {
		return Tokens{}, loadError(profile, err)
	}
	raw, err := store.Get(accessEntry(profile))
	if err != nil {
		return Tokens{}, loadError(profile, err)
	}

	corrupt := fmt.Errorf("the %w for profile %q; run: flexprice login", ErrIncompleteSession, profile)
	var rec accessRecord
	if json.Unmarshal([]byte(raw), &rec) != nil || rec.AccessToken == "" || refresh == "" {
		return Tokens{}, corrupt
	}
	expiresAt, err := time.Parse(time.RFC3339, rec.ExpiresAt)
	if err != nil {
		return Tokens{}, corrupt
	}
	return Tokens{AccessToken: rec.AccessToken, RefreshToken: refresh, ExpiresAt: expiresAt}, nil
}

func loadError(profile string, err error) error {
	if errors.Is(err, keyring.ErrNotFound) {
		return fmt.Errorf("%w for profile %q (%w); run: flexprice login", ErrNoSession, profile, err)
	}
	return fmt.Errorf("read the stored session for profile %q: %w", profile, err)
}

// Delete removes both entries, attempting each even if the other fails. An
// entry that is already gone is not an error. The profile's API-key entry is
// left alone.
func Delete(store config.Store, profile string) error {
	return errors.Join(deleteEntry(store, refreshEntry(profile)), deleteEntry(store, accessEntry(profile)))
}

// The OS keychain reports deleting a missing entry as not found.
func deleteEntry(store config.Store, name string) error {
	if err := store.Delete(name); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}
