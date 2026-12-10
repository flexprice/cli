// Package session keeps a browser login's OAuth session: the tokens in the
// keychain, renewal under a cross-process lock, the login's code exchange and
// logout. Every request goes through internal/client.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/flexprice/cli/internal/client"
	"github.com/flexprice/cli/internal/config"
)

// ErrSessionEnded means the sign-in server refused the refresh token. The
// stored tokens have been deleted; only a new login helps.
var ErrSessionEnded = errors.New("your session has ended; run: flexprice login")

// An access token with less than this left is renewed before use.
const renewWindow = 60 * time.Second

// Bounds the refresh POST. The keychain calls around it are bounded only at 8s
// each (two reads, two writes), so in the worst case a holder keeps the lock
// for about 52s, past lockStale. releaseLock and refused allow for a lock
// broken under its holder.
const renewTimeout = 20 * time.Second

// Manager hands out a valid access token for one session profile, renewing it
// when needed. Use it through a pointer.
type Manager struct {
	Store    config.Store
	Profile  string
	Issuer   string
	ClientID string
	// AnonKey is sent as the apikey header on logout, and only when set.
	AnonKey  string
	LockDir  string
	Version  string
	Debug    bool
	DebugOut io.Writer
	// Now defaults to time.Now.
	Now func() time.Time

	mu sync.Mutex
	// last is the access token most recently handed out. Renew compares the
	// stored token against it to tell whether another process renewed.
	last string
}

var _ client.TokenSource = (*Manager)(nil)

// Token returns the stored access token, renewing it first when fewer than 60
// seconds remain.
func (m *Manager) Token(ctx context.Context) (string, error) {
	t, err := Load(m.Store, m.Profile)
	if err != nil {
		return "", err
	}
	if m.fresh(t) {
		m.remember(t.AccessToken)
		return t.AccessToken, nil
	}
	return m.renew(ctx, t.AccessToken)
}

// Renew replaces the access token even if it has time left, unless another
// process already replaced the one this Manager handed out.
func (m *Manager) Renew(ctx context.Context) (string, error) {
	m.mu.Lock()
	had := m.last
	m.mu.Unlock()
	if had == "" {
		t, err := Load(m.Store, m.Profile)
		if err != nil {
			return "", err
		}
		had = t.AccessToken
	}
	return m.renew(ctx, had)
}

// renew spends the refresh token, at most once across processes: had is the
// access token the caller holds, and a different, fresh one found under the
// lock is another process's renewal.
func (m *Manager) renew(ctx context.Context, had string) (string, error) {
	release, err := acquireLock(ctx, m.LockDir, m.Profile)
	if err != nil {
		return "", err
	}
	defer release()

	cur, err := Load(m.Store, m.Profile)
	if err != nil {
		return "", err
	}
	if cur.AccessToken != had && m.fresh(cur) {
		m.remember(cur.AccessToken)
		return cur.AccessToken, nil
	}

	if err := ctx.Err(); err != nil {
		return "", err
	}

	// Not cancelled with the caller (Ctrl-C): once the server may have rotated
	// the refresh token, its answer must be saved or the session is lost.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), renewTimeout)
	defer cancel()
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {cur.RefreshToken},
		"client_id":     {m.ClientID},
	}
	raw, err := m.client(client.Options{}).Do(ctx, http.MethodPost, "/oauth/token", nil, form)
	if err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && refreshRefused(apiErr.Status, raw) {
			return m.refused(cur.RefreshToken, had)
		}
		return "", fmt.Errorf("renew the session: %w", err)
	}

	next, err := parseTokens(raw, m.now())
	if err != nil {
		return "", fmt.Errorf("renew the session: %w", err)
	}
	if next.RefreshToken == "" {
		next.RefreshToken = cur.RefreshToken
	}
	if err := Save(m.Store, m.Profile, next); err != nil {
		return "", err
	}
	m.remember(next.AccessToken)
	return next.AccessToken, nil
}

// refused handles a refused refresh. If the stored refresh token is no longer
// the one spent, another command renewed meanwhile (one of the two had its
// lock broken as stale), so its access token is used when it is new and fresh
// rather than deleting the tokens. Otherwise that command is still mid-write
// or its token is about to expire: the error does not end the session, and a
// retry finds the finished renewal.
func (m *Manager) refused(spent, had string) (string, error) {
	cur, err := Load(m.Store, m.Profile)
	if err == nil && cur.RefreshToken != spent {
		if cur.AccessToken != had && m.fresh(cur) {
			m.remember(cur.AccessToken)
			return cur.AccessToken, nil
		}
		return "", errors.New("the session is being renewed by another command; try again")
	}
	if err == nil {
		// A failed delete only means the next command is refused again.
		_ = Delete(m.Store, m.Profile)
	}
	return "", ErrSessionEnded
}

// Logout ends the session at the sign-in server, renewing the access token
// first if needed. It leaves the stored tokens in place; Delete removes them.
func (m *Manager) Logout(ctx context.Context) error {
	var header http.Header
	if m.AnonKey != "" {
		header = http.Header{}
		header.Set("apikey", m.AnonKey)
	}
	c := m.client(client.Options{Session: m, Header: header})
	raw, err := c.Do(ctx, http.MethodPost, "/logout", url.Values{"scope": {"local"}}, nil)
	if errors.Is(err, ErrSessionEnded) {
		// The refresh was refused, so the server holds no session to end.
		return nil
	}
	var apiErr *client.APIError
	if errors.As(err, &apiErr) {
		// One line: the caller shows it inside a sentence.
		return fmt.Errorf("%s (HTTP %d)", oauthErrorText(raw, apiErr.Status), apiErr.Status)
	}
	return err
}

// ExchangeOptions configures the client Exchange uses.
type ExchangeOptions struct {
	Version  string
	Debug    bool
	DebugOut io.Writer
	// Now defaults to time.Now.
	Now func() time.Time
}

// Exchange trades the login's authorization code for a session. A response
// without a refresh token is an error: the session could not be renewed.
func Exchange(ctx context.Context, issuer, clientID, code, verifier, redirectURI string, opts ExchangeOptions) (Tokens, error) {
	c := client.New(client.Options{BaseURL: issuer, Version: opts.Version, Debug: opts.Debug, DebugOut: opts.DebugOut})
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {clientID},
		"code_verifier": {verifier},
	}
	raw, err := c.Do(ctx, http.MethodPost, "/oauth/token", nil, form)
	if err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) {
			return Tokens{}, fmt.Errorf(
				"sign-in failed: %s\n"+
					"  If your account is in another region, re-run with --region (for example: flexprice login --region in): %w",
				oauthErrorText(raw, apiErr.Status), err)
		}
		return Tokens{}, err
	}

	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	t, err := parseTokens(raw, now())
	if err != nil {
		return Tokens{}, err
	}
	if t.RefreshToken == "" {
		return Tokens{}, errors.New("the sign-in server returned no refresh token")
	}
	return t, nil
}

func (m *Manager) client(o client.Options) *client.Client {
	o.BaseURL, o.Version, o.Debug, o.DebugOut = m.Issuer, m.Version, m.Debug, m.DebugOut
	return client.New(o)
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Manager) fresh(t Tokens) bool {
	return t.ExpiresAt.Sub(m.now()) >= renewWindow
}

func (m *Manager) remember(token string) {
	m.mu.Lock()
	m.last = token
	m.mu.Unlock()
}

func parseTokens(raw []byte, now time.Time) (Tokens, error) {
	var resp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Tokens{}, fmt.Errorf("parse token response: %w", err)
	}
	if resp.AccessToken == "" {
		return Tokens{}, errors.New("token response had no access_token")
	}
	if resp.ExpiresIn <= 0 {
		return Tokens{}, errors.New("token response had no expires_in")
	}
	return Tokens{
		AccessToken:  resp.AccessToken,
		RefreshToken: resp.RefreshToken,
		ExpiresAt:    now.Add(time.Duration(resp.ExpiresIn) * time.Second),
	}, nil
}

// refreshRefused reports whether the token endpoint rejected the refresh token
// itself, as opposed to failing to answer.
func refreshRefused(status int, raw []byte) bool {
	if status == http.StatusBadRequest || status == http.StatusUnauthorized {
		return true
	}
	var e struct {
		Error string `json:"error"`
	}
	return json.Unmarshal(raw, &e) == nil && e.Error == "invalid_grant"
}

// Standard OAuth errors carry error and error_description; Supabase's own
// carry error_code and msg; gateways answer with message.
func oauthErrorText(raw []byte, status int) string {
	var e struct {
		Error       string `json:"error"`
		Description string `json:"error_description"`
		ErrorCode   string `json:"error_code"`
		Msg         string `json:"msg"`
		Message     string `json:"message"`
	}
	_ = json.Unmarshal(raw, &e)
	for _, s := range []string{e.Description, e.Msg, e.Message, e.Error, e.ErrorCode} {
		if s != "" {
			return s
		}
	}
	if t := http.StatusText(status); t != "" {
		return t
	}
	return fmt.Sprintf("HTTP %d", status)
}
