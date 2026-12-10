package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flexprice/cli/internal/client"
)

var base = time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)

type logoutCall struct {
	method, path, query string
	header              http.Header
}

// oauthServer fakes the sign-in server's token and logout endpoints under
// /auth/v1, like a Supabase issuer.
type oauthServer struct {
	*httptest.Server

	mu           sync.Mutex
	tokenCalls   int
	forms        []url.Values
	tokenHeaders []http.Header
	logouts      []logoutCall

	status       int    // token endpoint status; 0 means 200
	body         string // token endpoint body; empty means fresh tokens numbered by call
	delay        time.Duration
	logoutStatus int
	logoutBody   string
	// logoutFirst, when set, answers the first logout call instead of logoutStatus.
	logoutFirst int
	// onToken runs inside each token call, before the response is written.
	onToken func()
}

func newOAuthServer(t *testing.T) *oauthServer {
	t.Helper()
	s := &oauthServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	t.Cleanup(s.Close)
	return s
}

func (s *oauthServer) issuer() string { return s.URL + "/auth/v1" }

func (s *oauthServer) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/auth/v1/oauth/token":
		raw, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(raw))
		s.mu.Lock()
		s.tokenCalls++
		n := s.tokenCalls
		s.forms = append(s.forms, form)
		s.tokenHeaders = append(s.tokenHeaders, r.Header.Clone())
		status, body, delay, onToken := s.status, s.body, s.delay, s.onToken
		s.mu.Unlock()

		time.Sleep(delay)
		if onToken != nil {
			onToken()
		}
		if status == 0 {
			status = http.StatusOK
		}
		if body == "" {
			body = fmt.Sprintf(`{"access_token":"access-%d","refresh_token":"refresh-%d","expires_in":3600,"token_type":"bearer"}`, n+1, n+1)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	case "/auth/v1/logout":
		s.mu.Lock()
		s.logouts = append(s.logouts, logoutCall{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone()})
		status, body := s.logoutStatus, s.logoutBody
		if len(s.logouts) == 1 && s.logoutFirst != 0 {
			status = s.logoutFirst
		}
		s.mu.Unlock()
		if status == 0 {
			status = http.StatusNoContent
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	default:
		http.NotFound(w, r)
	}
}

func (s *oauthServer) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokenCalls
}

func (s *oauthServer) logoutCalls() []logoutCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]logoutCall(nil), s.logouts...)
}

func newManager(store *memStore, srv *oauthServer, lockDir string) *Manager {
	return &Manager{
		Store:    store,
		Profile:  "us",
		Issuer:   srv.issuer(),
		ClientID: "cli-client",
		LockDir:  lockDir,
		Version:  "test",
		Now:      func() time.Time { return base },
	}
}

// seed stores access-1/refresh-1 expiring after left.
func seed(t *testing.T, store *memStore, left time.Duration) {
	t.Helper()
	if err := Save(store, "us", Tokens{AccessToken: "access-1", RefreshToken: "refresh-1", ExpiresAt: base.Add(left)}); err != nil {
		t.Fatal(err)
	}
}

func mustLoad(t *testing.T, store *memStore) Tokens {
	t.Helper()
	tok, err := Load(store, "us")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return tok
}

func TestToken_FreshTokenMakesNoCall(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, 2*time.Minute)

	got, err := newManager(store, srv, t.TempDir()).Token(t.Context())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if got != "access-1" {
		t.Errorf("Token = %q, want the stored token", got)
	}
	if n := srv.calls(); n != 0 {
		t.Errorf("token endpoint calls = %d, want 0", n)
	}
}

func TestToken_RenewsWhenUnderSixtySecondsRemain(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, 59*time.Second)
	lockDir := t.TempDir()

	got, err := newManager(store, srv, lockDir).Token(t.Context())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if got != "access-2" {
		t.Errorf("Token = %q, want the renewed token", got)
	}
	if n := srv.calls(); n != 1 {
		t.Fatalf("token endpoint calls = %d, want 1", n)
	}

	form := srv.forms[0]
	want := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {"refresh-1"}, "client_id": {"cli-client"}}
	if form.Encode() != want.Encode() {
		t.Errorf("form = %v, want %v", form, want)
	}
	h := srv.tokenHeaders[0]
	for _, name := range []string{"Authorization", "X-Api-Key", "X-Environment-Id", "Apikey"} {
		if v := h.Get(name); v != "" {
			t.Errorf("token request sent %s = %q, want no credentials", name, v)
		}
	}

	stored := mustLoad(t, store)
	if stored.AccessToken != "access-2" || stored.RefreshToken != "refresh-2" {
		t.Errorf("stored = %+v, want the renewed access token and the rotated refresh token", stored)
	}
	if !stored.ExpiresAt.Equal(base.Add(time.Hour)) {
		t.Errorf("stored ExpiresAt = %v, want now + expires_in", stored.ExpiresAt)
	}
	if _, err := os.Stat(filepath.Join(lockDir, "us.lock")); !os.IsNotExist(err) {
		t.Errorf("lock file left behind: %v", err)
	}
}

func TestToken_ExactlySixtySecondsLeftIsNotRenewed(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, 60*time.Second)

	got, err := newManager(store, srv, t.TempDir()).Token(t.Context())
	if err != nil || got != "access-1" || srv.calls() != 0 {
		t.Errorf("Token = %q, %v after %d calls; want access-1 without a call", got, err, srv.calls())
	}
}

// main.go cancels the context on Ctrl-C. Once the server may have rotated the
// refresh token, its answer must still be saved or the session is lost.
func TestToken_CancelledCallerStillSavesTheRotatedToken(t *testing.T) {
	srv := newOAuthServer(t)
	srv.delay = 300 * time.Millisecond
	store := newMemStore()
	seed(t, store, 30*time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	srv.onToken = cancel // the user presses Ctrl-C while the server answers
	_, _ = newManager(store, srv, t.TempDir()).Token(ctx)

	if srv.calls() != 1 {
		t.Fatalf("token endpoint calls = %d, want 1", srv.calls())
	}
	if got := mustLoad(t, store); got.RefreshToken != "refresh-2" || got.AccessToken != "access-2" {
		t.Errorf("stored = %+v, want the rotated tokens saved", got)
	}
}

func TestRenew_AlwaysRenews(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, time.Hour)

	got, err := newManager(store, srv, t.TempDir()).Renew(t.Context())
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if got != "access-2" || srv.calls() != 1 {
		t.Errorf("Renew = %q after %d calls, want access-2 after 1", got, srv.calls())
	}
}

func TestRenew_KeepsTheRefreshTokenWhenNoneIsReturned(t *testing.T) {
	srv := newOAuthServer(t)
	srv.body = `{"access_token":"access-9","expires_in":3600}`
	store := newMemStore()
	seed(t, store, time.Hour)

	if _, err := newManager(store, srv, t.TempDir()).Renew(t.Context()); err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if got := mustLoad(t, store); got.AccessToken != "access-9" || got.RefreshToken != "refresh-1" {
		t.Errorf("stored = %+v, want access-9 with the old refresh token", got)
	}
}

// Review Focus 1: two commands renewing together spend the refresh token once.
func TestToken_TwoManagersRenewOnce(t *testing.T) {
	srv := newOAuthServer(t)
	srv.delay = 200 * time.Millisecond
	store := newMemStore()
	seed(t, store, 30*time.Second)
	lockDir := t.TempDir()

	managers := []*Manager{newManager(store, srv, lockDir), newManager(store, srv, lockDir)}
	start := make(chan struct{})
	tokens := make([]string, len(managers))
	errs := make([]error, len(managers))
	var wg sync.WaitGroup
	for i, m := range managers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tokens[i], errs[i] = m.Token(context.Background())
		}()
	}
	close(start)
	wg.Wait()

	for i := range managers {
		if errs[i] != nil {
			t.Fatalf("manager %d: %v", i, errs[i])
		}
		if tokens[i] != "access-2" {
			t.Errorf("manager %d got %q, want access-2", i, tokens[i])
		}
	}
	if n := srv.calls(); n != 1 {
		t.Errorf("token endpoint calls = %d, want exactly 1", n)
	}
	if got := mustLoad(t, store); got.RefreshToken != "refresh-2" {
		t.Errorf("stored refresh token = %q, want refresh-2", got.RefreshToken)
	}
}

func TestToken_UsesARenewalMadeWhileWaitingForTheLock(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, 30*time.Second)
	lockDir := t.TempDir()

	// Plays the other process, mid-renewal.
	release, err := acquireLock(t.Context(), lockDir, "us")
	if err != nil {
		t.Fatal(err)
	}

	type result struct {
		tok string
		err error
	}
	got := make(chan result, 1)
	go func() {
		tok, err := newManager(store, srv, lockDir).Token(context.Background())
		got <- result{tok, err}
	}()
	select {
	case r := <-got:
		t.Fatalf("Token returned while the lock was held: %+v", r)
	case <-time.After(150 * time.Millisecond):
	}

	if err := Save(store, "us", Tokens{AccessToken: "access-7", RefreshToken: "refresh-7", ExpiresAt: base.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	release()

	r := <-got
	if r.err != nil {
		t.Fatalf("Token: %v", r.err)
	}
	if r.tok != "access-7" {
		t.Errorf("Token = %q, want the other process's access-7", r.tok)
	}
	if n := srv.calls(); n != 0 {
		t.Errorf("token endpoint calls = %d, want 0", n)
	}
}

func TestRenew_UsesAnotherProcessRenewal(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, time.Hour)
	m := newManager(store, srv, t.TempDir())

	if _, err := m.Token(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Another process renews after this one handed out access-1.
	if err := Save(store, "us", Tokens{AccessToken: "access-7", RefreshToken: "refresh-7", ExpiresAt: base.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}

	got, err := m.Renew(t.Context())
	if err != nil {
		t.Fatalf("Renew: %v", err)
	}
	if got != "access-7" || srv.calls() != 0 {
		t.Errorf("Renew = %q after %d calls, want access-7 without a call", got, srv.calls())
	}
}

func TestToken_RefusedRefreshEndsTheSession(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"invalid_grant", http.StatusBadRequest, `{"error":"invalid_grant","error_description":"Invalid Refresh Token"}`},
		{"supabase 400", http.StatusBadRequest, `{"code":400,"error_code":"refresh_token_not_found","msg":"Invalid Refresh Token: Refresh Token Not Found"}`},
		{"401", http.StatusUnauthorized, `{"msg":"unauthorized"}`},
		{"invalid_grant with another status", http.StatusForbidden, `{"error":"invalid_grant"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newOAuthServer(t)
			srv.status, srv.body = tc.status, tc.body
			store := newMemStore()
			seed(t, store, 30*time.Second)
			_ = store.Set("in", "other-profile")

			_, err := newManager(store, srv, t.TempDir()).Token(t.Context())
			if !errors.Is(err, ErrSessionEnded) {
				t.Fatalf("err = %v, want ErrSessionEnded", err)
			}
			if err.Error() != "your session has ended; run: flexprice login" {
				t.Errorf("err = %q", err)
			}
			if store.has("us.refresh") || store.has("us.access") {
				t.Errorf("tokens kept after a refused refresh: %v", store.entries)
			}
			if !store.has("in") {
				t.Error("another profile's entry was removed")
			}
		})
	}
}

// A command whose lock was broken under it spends a refresh token another
// command has already rotated. The refusal must not wipe the other's tokens.
func TestToken_RefusalAfterAnotherCommandRenewedKeepsItsTokens(t *testing.T) {
	srv := newOAuthServer(t)
	srv.status, srv.body = http.StatusBadRequest, `{"error":"invalid_grant"}`
	store := newMemStore()
	seed(t, store, 30*time.Second)
	srv.onToken = func() {
		_ = Save(store, "us", Tokens{AccessToken: "access-7", RefreshToken: "refresh-7", ExpiresAt: base.Add(time.Hour)})
	}

	got, err := newManager(store, srv, t.TempDir()).Token(t.Context())
	if err != nil {
		t.Fatalf("Token: %v", err)
	}
	if got != "access-7" {
		t.Errorf("Token = %q, want the other command's access-7", got)
	}
	if stored := mustLoad(t, store); stored.RefreshToken != "refresh-7" {
		t.Errorf("stored = %+v, want the other command's tokens kept", stored)
	}
}

// The other command may have written its new refresh token but not yet its
// access token, or its access token may be about to expire. Neither is usable,
// and neither is proof that the session ended.
func TestToken_RefusalWhileAnotherCommandIsMidRenewalKeepsTheTokens(t *testing.T) {
	cases := []struct {
		name  string
		other Tokens
	}{
		{"access token not yet written", Tokens{AccessToken: "access-1", RefreshToken: "refresh-7", ExpiresAt: base.Add(30 * time.Second)}},
		{"other access token about to expire", Tokens{AccessToken: "access-7", RefreshToken: "refresh-7", ExpiresAt: base.Add(10 * time.Second)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newOAuthServer(t)
			srv.status, srv.body = http.StatusBadRequest, `{"error":"invalid_grant"}`
			store := newMemStore()
			seed(t, store, 30*time.Second)
			srv.onToken = func() { _ = Save(store, "us", tc.other) }

			_, err := newManager(store, srv, t.TempDir()).Token(t.Context())
			if err == nil || errors.Is(err, ErrSessionEnded) {
				t.Fatalf("err = %v, want a non-ending error", err)
			}
			if !strings.Contains(err.Error(), "being renewed by another command; try again") {
				t.Errorf("err = %q", err)
			}
			if stored := mustLoad(t, store); stored != tc.other {
				t.Errorf("stored = %+v, want %+v kept", stored, tc.other)
			}
		})
	}
}

// A fresh stored access token is no proof of another renewal when it is the
// very token this command already held.
func TestToken_RefusalWithTheSameFreshAccessTokenIsNotAnEndedSession(t *testing.T) {
	srv := newOAuthServer(t)
	srv.status, srv.body = http.StatusBadRequest, `{"error":"invalid_grant"}`
	store := newMemStore()
	seed(t, store, 30*time.Second)
	other := Tokens{AccessToken: "access-1", RefreshToken: "refresh-7", ExpiresAt: base.Add(time.Hour)}
	srv.onToken = func() { _ = Save(store, "us", other) }

	_, err := newManager(store, srv, t.TempDir()).Token(t.Context())
	if err == nil || errors.Is(err, ErrSessionEnded) {
		t.Fatalf("err = %v, want a non-ending error", err)
	}
	if !strings.Contains(err.Error(), "being renewed by another command; try again") {
		t.Errorf("err = %q", err)
	}
	if stored := mustLoad(t, store); stored != other {
		t.Errorf("stored = %+v, want %+v kept", stored, other)
	}
}

func TestToken_CancelledBeforeTheRefreshMakesNoCall(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, 30*time.Second)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newManager(store, srv, t.TempDir()).Token(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if srv.calls() != 0 {
		t.Errorf("token endpoint calls = %d, want 0 once the caller has gone", srv.calls())
	}
	if got := mustLoad(t, store); got.RefreshToken != "refresh-1" {
		t.Errorf("stored = %+v, want the tokens untouched", got)
	}
}

func TestToken_ServerErrorKeepsTheTokens(t *testing.T) {
	for _, status := range []int{http.StatusInternalServerError, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := newOAuthServer(t)
			srv.status, srv.body = status, `{"msg":"try later"}`
			store := newMemStore()
			seed(t, store, 30*time.Second)

			_, err := newManager(store, srv, t.TempDir()).Token(t.Context())
			if err == nil || errors.Is(err, ErrSessionEnded) {
				t.Fatalf("err = %v, want a plain error", err)
			}
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) || apiErr.Status != status {
				t.Errorf("err = %v, want it to wrap the HTTP %d", err, status)
			}
			if got := mustLoad(t, store); got.RefreshToken != "refresh-1" || got.AccessToken != "access-1" {
				t.Errorf("stored = %+v, want the tokens kept", got)
			}
			if n := srv.calls(); n != 1 {
				t.Errorf("token endpoint calls = %d, want 1: a refresh is never retried", n)
			}
		})
	}
}

func TestToken_NetworkErrorKeepsTheTokens(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, 30*time.Second)
	m := newManager(store, srv, t.TempDir())
	srv.Close()

	_, err := m.Token(t.Context())
	if err == nil || errors.Is(err, ErrSessionEnded) {
		t.Fatalf("err = %v, want a network error", err)
	}
	if got := mustLoad(t, store); got.RefreshToken != "refresh-1" {
		t.Errorf("stored = %+v, want the tokens kept", got)
	}
}

func TestManager_NeverWritesTokensToDebugOutput(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, 30*time.Second)
	var debug bytes.Buffer
	m := newManager(store, srv, t.TempDir())
	m.Debug, m.DebugOut = true, &debug

	if _, err := m.Token(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := m.Logout(t.Context()); err != nil {
		t.Fatal(err)
	}

	out := debug.String()
	if !strings.Contains(out, "/oauth/token") || !strings.Contains(out, "/logout") {
		t.Fatalf("debug output = %q, want both requests logged", out)
	}
	for _, secret := range []string{"access-1", "refresh-1", "access-2", "refresh-2"} {
		if strings.Contains(out, secret) {
			t.Errorf("debug output contains %q:\n%s", secret, out)
		}
	}
}

func TestLogout_SendsTheBearerTokenToTheLogoutPath(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, time.Hour)

	if err := newManager(store, srv, t.TempDir()).Logout(t.Context()); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	calls := srv.logoutCalls()
	if len(calls) != 1 {
		t.Fatalf("logout calls = %d, want 1", len(calls))
	}
	c := calls[0]
	if c.method != http.MethodPost || c.path != "/auth/v1/logout" || c.query != "scope=local" {
		t.Errorf("request = %s %s?%s, want POST /auth/v1/logout?scope=local", c.method, c.path, c.query)
	}
	if got := c.header.Get("Authorization"); got != "Bearer access-1" {
		t.Errorf("Authorization = %q, want the access token", got)
	}
	if _, ok := c.header["Apikey"]; ok {
		t.Error("apikey sent without an AnonKey")
	}
	if c.header.Get("X-Environment-Id") != "" || c.header.Get("X-Api-Key") != "" {
		t.Errorf("unexpected headers: %v", c.header)
	}
	if srv.calls() != 0 {
		t.Errorf("token endpoint calls = %d, want 0 for a fresh token", srv.calls())
	}
}

func TestLogout_SendsTheAnonKeyWhenSet(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, time.Hour)
	m := newManager(store, srv, t.TempDir())
	m.AnonKey = "anon-key"

	if err := m.Logout(t.Context()); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if got := srv.logoutCalls()[0].header.Get("apikey"); got != "anon-key" {
		t.Errorf("apikey = %q, want anon-key", got)
	}
}

func TestLogout_RenewsAnExpiringTokenFirst(t *testing.T) {
	srv := newOAuthServer(t)
	store := newMemStore()
	seed(t, store, 30*time.Second)

	if err := newManager(store, srv, t.TempDir()).Logout(t.Context()); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	if srv.calls() != 1 {
		t.Errorf("token endpoint calls = %d, want 1", srv.calls())
	}
	if got := srv.logoutCalls()[0].header.Get("Authorization"); got != "Bearer access-2" {
		t.Errorf("Authorization = %q, want the renewed token", got)
	}
}

func TestLogout_RejectedTokenIsRenewedOnce(t *testing.T) {
	srv := newOAuthServer(t)
	srv.logoutFirst = http.StatusUnauthorized
	store := newMemStore()
	seed(t, store, time.Hour)

	if err := newManager(store, srv, t.TempDir()).Logout(t.Context()); err != nil {
		t.Fatalf("Logout: %v", err)
	}
	calls := srv.logoutCalls()
	if len(calls) != 2 || srv.calls() != 1 {
		t.Fatalf("logout calls = %d, token calls = %d; want 2 and 1", len(calls), srv.calls())
	}
	if got := calls[1].header.Get("Authorization"); got != "Bearer access-2" {
		t.Errorf("retried with %q, want the renewed token", got)
	}
}

func TestLogout_AnEndedSessionIsNotAnError(t *testing.T) {
	srv := newOAuthServer(t)
	srv.status, srv.body = http.StatusBadRequest, `{"error":"invalid_grant"}`
	store := newMemStore()
	seed(t, store, 30*time.Second)

	if err := newManager(store, srv, t.TempDir()).Logout(t.Context()); err != nil {
		t.Fatalf("Logout = %v, want nil: the server already holds no session", err)
	}
	if n := len(srv.logoutCalls()); n != 0 {
		t.Errorf("logout calls = %d, want 0", n)
	}
}

func TestLogout_ServerErrorIsOneLine(t *testing.T) {
	srv := newOAuthServer(t)
	srv.logoutStatus, srv.logoutBody = http.StatusInternalServerError, `{"code":500,"msg":"database unavailable"}`
	store := newMemStore()
	seed(t, store, time.Hour)

	err := newManager(store, srv, t.TempDir()).Logout(t.Context())
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "database unavailable") || !strings.Contains(err.Error(), "500") {
		t.Errorf("err = %q, want the server's message and status", err)
	}
	if strings.Contains(err.Error(), "\n") {
		t.Errorf("err = %q, want one line: it is shown inside a sentence", err)
	}
}

func TestExchange_PostsTheCodeAndReturnsTokens(t *testing.T) {
	srv := newOAuthServer(t)
	srv.body = `{"access_token":"access-1","refresh_token":"refresh-1","expires_in":3600,"token_type":"bearer"}`

	got, err := Exchange(t.Context(), srv.issuer(), "cli-client", "code-1", "verifier-1",
		"http://127.0.0.1:5000/callback", ExchangeOptions{Version: "test", Now: func() time.Time { return base }})
	if err != nil {
		t.Fatalf("Exchange: %v", err)
	}
	if got.AccessToken != "access-1" || got.RefreshToken != "refresh-1" || !got.ExpiresAt.Equal(base.Add(time.Hour)) {
		t.Errorf("Exchange = %+v", got)
	}

	want := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {"code-1"},
		"redirect_uri":  {"http://127.0.0.1:5000/callback"},
		"client_id":     {"cli-client"},
		"code_verifier": {"verifier-1"},
	}
	if srv.forms[0].Encode() != want.Encode() {
		t.Errorf("form = %v, want %v", srv.forms[0], want)
	}
	h := srv.tokenHeaders[0]
	if h.Get("Authorization") != "" || h.Get("X-Api-Key") != "" {
		t.Errorf("token exchange sent credentials: %v", h)
	}
}

func TestExchange_RequiresTheTokens(t *testing.T) {
	cases := map[string]string{
		"no refresh token": `{"access_token":"access-1","expires_in":3600}`,
		"no access token":  `{"refresh_token":"refresh-1","expires_in":3600}`,
		"no expires_in":    `{"access_token":"access-1","refresh_token":"refresh-1"}`,
		"not json":         `<html>`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			srv := newOAuthServer(t)
			srv.body = body
			if _, err := Exchange(t.Context(), srv.issuer(), "c", "code", "v", "r", ExchangeOptions{}); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}

func TestExchange_ErrorsCarryTheServerDescription(t *testing.T) {
	cases := []struct {
		name, body, want string
	}{
		{"error_description", `{"error":"invalid_grant","error_description":"code expired"}`, "code expired"},
		{"msg", `{"error_code":"bad_code","msg":"nope"}`, "nope"},
		{"message", `{"message":"No API key found in request"}`, "No API key found in request"},
		{"error only", `{"error":"invalid_grant"}`, "invalid_grant"},
		{"error_code only", `{"error_code":"bad_code"}`, "bad_code"},
		{"unparseable", `<html>`, "Bad Request"},
		{"description wins over msg", `{"error":"e","error_description":"desc","msg":"other-msg"}`, "desc"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := newOAuthServer(t)
			srv.status, srv.body = http.StatusBadRequest, tc.body

			_, err := Exchange(t.Context(), srv.issuer(), "c", "code", "v", "http://127.0.0.1/callback", ExchangeOptions{})
			if err == nil {
				t.Fatal("want an error")
			}
			if !strings.Contains(err.Error(), "sign-in failed: "+tc.want) {
				t.Errorf("error = %q, want it to contain %q", err, tc.want)
			}
			if !strings.Contains(err.Error(), "--region") {
				t.Errorf("error = %q, want it to mention --region", err)
			}
			var apiErr *client.APIError
			if !errors.As(err, &apiErr) {
				t.Errorf("error does not wrap *client.APIError: %v", err)
			}
		})
	}
}
