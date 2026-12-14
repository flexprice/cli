package cmd

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flexprice/cli/internal/client"
	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/exitcode"
	"github.com/flexprice/cli/internal/keyring"
	"github.com/flexprice/cli/internal/session"
)

type fakeStore struct {
	mu      sync.Mutex
	entries map[string]string
}

func newFakeStore() *fakeStore { return &fakeStore{entries: map[string]string{}} }

func (s *fakeStore) Set(name, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[name] = value
	return nil
}

func (s *fakeStore) Get(name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.entries[name]
	if !ok {
		return "", fmt.Errorf("%w: secret not found", keyring.ErrNotFound)
	}
	return v, nil
}

func (s *fakeStore) Delete(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, name)
	return nil
}

func (s *fakeStore) Name() string { return "fake" }

// fakeServer plays both the API (/v1/...) and the sign-in server (/auth/v1/...).
type fakeServer struct {
	*httptest.Server
	mu         sync.Mutex
	apiHeaders []http.Header
	apiStatus  int
	apiBody    string
	tokenCalls int
	tokenCode  int
	tokenBody  string
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	s := &fakeServer{}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if r.URL.Path == "/auth/v1/oauth/token" {
			s.tokenCalls++
			code, body := s.tokenCode, s.tokenBody
			if code == 0 {
				code, body = http.StatusOK, `{"access_token":"renewed","refresh_token":"refresh-2","expires_in":3600}`
			}
			w.WriteHeader(code)
			_, _ = w.Write([]byte(body))
			return
		}
		s.apiHeaders = append(s.apiHeaders, r.Header.Clone())
		code, body := s.apiStatus, s.apiBody
		if code == 0 {
			code, body = http.StatusOK, `{}`
		}
		w.WriteHeader(code)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(s.Close)
	return s
}

func sessionRC(srv *fakeServer, store config.Store) config.RuntimeContext {
	return config.RuntimeContext{
		ProfileName: "us",
		Profile: config.Profile{
			Region: "us", BaseURL: srv.URL + "/v1", Auth: "session",
			Issuer: srv.URL + "/auth/v1", ClientID: "cid",
			EnvironmentID: "env_1", EnvironmentName: "Sandbox",
		},
		BaseURL: srv.URL + "/v1",
		Session: true,
		Store:   store,
	}
}

func seedSession(t *testing.T, store config.Store, left time.Duration) {
	t.Helper()
	err := session.Save(store, "us", session.Tokens{AccessToken: "access-1", RefreshToken: "refresh-1", ExpiresAt: time.Now().Add(left)})
	if err != nil {
		t.Fatal(err)
	}
}

func TestNewAPIClient_SessionSendsBearerAndEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)
	store := newFakeStore()
	seedSession(t, store, time.Hour)

	cl, err := newAPIClient(testGlobals(), sessionRC(srv, store), "test")
	if err != nil {
		t.Fatalf("newAPIClient: %v", err)
	}
	if _, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	h := srv.apiHeaders[0]
	if got := h.Get("Authorization"); got != "Bearer access-1" {
		t.Errorf("Authorization = %q", got)
	}
	if got := h.Get("X-Environment-ID"); got != "env_1" {
		t.Errorf("X-Environment-ID = %q", got)
	}
	if h.Get("x-api-key") != "" {
		t.Error("a session request carried an API key")
	}
}

func TestNewAPIClient_ExpiringTokenIsRenewedBeforeTheRequest(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)
	store := newFakeStore()
	seedSession(t, store, 10*time.Second)

	cl, err := newAPIClient(testGlobals(), sessionRC(srv, store), "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	if got := srv.apiHeaders[0].Get("Authorization"); got != "Bearer renewed" {
		t.Errorf("Authorization = %q, want the renewed token", got)
	}
}

// Review Focus 4: a key never travels with the bearer or environment headers.
func TestNewAPIClient_APIKeySendsOnlyTheKey(t *testing.T) {
	srv := newFakeServer(t)
	rc := config.RuntimeContext{
		ProfileName: "us",
		Profile:     config.Profile{Auth: "session", EnvironmentID: "env_1"},
		APIKey:      "sk_flag",
		BaseURL:     srv.URL + "/v1",
	}
	cl, err := newAPIClient(testGlobals(), rc, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil); err != nil {
		t.Fatalf("Do: %v", err)
	}
	h := srv.apiHeaders[0]
	if h.Get("x-api-key") != "sk_flag" {
		t.Errorf("x-api-key = %q", h.Get("x-api-key"))
	}
	if h.Get("Authorization") != "" || h.Get("X-Environment-ID") != "" {
		t.Errorf("a key request carried session headers: %v", h)
	}
}

func TestNewAPIClient_EnvironmentDeniedNamesTheEnvironment(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)
	srv.apiStatus, srv.apiBody = http.StatusForbidden, `{"message":"Invalid or inaccessible environment"}`
	store := newFakeStore()
	seedSession(t, store, time.Hour)

	cl, _ := newAPIClient(testGlobals(), sessionRC(srv, store), "test")
	_, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "you no longer have access to environment Sandbox; run: flexprice switch") {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "Your key") {
		t.Errorf("err = %q, a session has no key to blame", err)
	}
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.ExitCode() != exitcode.Auth {
		t.Errorf("want an API error with the auth exit code, got %#v", err)
	}
}

// A role denial is the API's to explain; a session has no key to blame.
func TestNewAPIClient_SessionRoleDenialShowsOnlyTheAPIMessage(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)
	srv.apiStatus, srv.apiBody = http.StatusForbidden, `{"message":"insufficient permissions"}`
	store := newFakeStore()
	seedSession(t, store, time.Hour)

	cl, _ := newAPIClient(testGlobals(), sessionRC(srv, store), "test")
	_, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	if want := "GET /customers failed (HTTP 403)\n  insufficient permissions"; err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestNewAPIClient_KeyRoleDenialKeepsTheKeyHint(t *testing.T) {
	srv := newFakeServer(t)
	srv.apiStatus, srv.apiBody = http.StatusForbidden, `{"message":"insufficient permissions"}`
	rc := config.RuntimeContext{ProfileName: "key", APIKey: "sk_key", BaseURL: srv.URL + "/v1"}

	cl, _ := newAPIClient(testGlobals(), rc, "test")
	_, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "Your key may be invalid or from a different region. Check: flexprice whoami") {
		t.Fatalf("err = %v, want the key hint", err)
	}
}

func assertSessionEnded(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "your session has ended; run: flexprice login") {
		t.Fatalf("err = %v, want the session-ended text", err)
	}
	var ec interface{ ExitCode() int }
	if !errors.As(err, &ec) || ec.ExitCode() != exitcode.Auth {
		t.Errorf("err = %#v, want the auth exit code", err)
	}
}

func TestNewAPIClient_PersistingUnauthorizedMeansTheSessionEnded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)
	srv.apiStatus, srv.apiBody = http.StatusUnauthorized, `{"message":"expired"}`
	store := newFakeStore()
	seedSession(t, store, time.Hour)

	cl, _ := newAPIClient(testGlobals(), sessionRC(srv, store), "test")
	_, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	assertSessionEnded(t, err)
	if len(srv.apiHeaders) != 2 || srv.tokenCalls != 1 {
		t.Errorf("api calls = %d, renewals = %d, want the request replayed once after one renewal", len(srv.apiHeaders), srv.tokenCalls)
	}
}

func TestNewAPIClient_RefusedRefreshMeansTheSessionEnded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)
	srv.tokenCode, srv.tokenBody = http.StatusBadRequest, `{"error":"invalid_grant"}`
	store := newFakeStore()
	seedSession(t, store, 10*time.Second)

	cl, _ := newAPIClient(testGlobals(), sessionRC(srv, store), "test")
	_, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	assertSessionEnded(t, err)
	if len(srv.apiHeaders) != 0 {
		t.Error("a request went out after the session ended")
	}
}

func TestNewAPIClient_TokensRemovedByAnotherCommandMeanTheSessionEnded(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)

	cl, _ := newAPIClient(testGlobals(), sessionRC(srv, newFakeStore()), "test")
	_, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	assertSessionEnded(t, err)
	if strings.Contains(err.Error(), "no session stored") {
		t.Errorf("err = %q, want the fixed session-ended text", err)
	}
}

func TestNewAPIClient_IncompleteSessionProfileIsRefused(t *testing.T) {
	srv := newFakeServer(t)
	rc := sessionRC(srv, newFakeStore())
	rc.Profile.Issuer = ""
	if _, err := newAPIClient(testGlobals(), rc, "test"); err == nil || !strings.Contains(err.Error(), "run: flexprice login") {
		t.Fatalf("err = %v, want an incomplete-session error", err)
	}
}

func TestStatusLine_SessionNamesTheEnvironment(t *testing.T) {
	rc := config.RuntimeContext{
		ProfileName: "us", Session: true,
		Profile: config.Profile{Region: "us", EnvironmentID: "env_1", EnvironmentName: "Sandbox"},
	}
	if got := statusLine(rc, "1.0.0"); !strings.Contains(got, "environment: Sandbox") {
		t.Errorf("statusLine = %q, want the environment name", got)
	}
	rc.Profile.EnvironmentName = ""
	if got := statusLine(rc, "1.0.0"); !strings.Contains(got, "environment: env_1") {
		t.Errorf("statusLine = %q, want the id when the name is unknown", got)
	}
}

func TestStatusLine_KeyOverrideHidesTheSessionEnvironment(t *testing.T) {
	rc := config.RuntimeContext{
		ProfileName: "us", APIKey: "sk",
		Profile: config.Profile{Region: "us", Auth: "session", EnvironmentName: "Sandbox"},
	}
	if got := statusLine(rc, "1.0.0"); strings.Contains(got, "Sandbox") || strings.Contains(got, "environment") {
		t.Errorf("statusLine = %q, a key request must not claim an environment", got)
	}
}

// writeSessionConfig stores a session profile named "us" pointing at srv.
func writeSessionConfig(t *testing.T, srv *fakeServer) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	t.Setenv("FLEXPRICE_API_KEY", "")
	path, err := config.DefaultPath()
	if err != nil {
		t.Fatal(err)
	}
	err = config.Save(path, &config.Config{DefaultProfile: "us", Profiles: map[string]config.Profile{"us": {
		Region: "us", BaseURL: srv.URL + "/v1", Auth: "session",
		Issuer: srv.URL + "/auth/v1", ClientID: "cid", EnvironmentID: "env_1", EnvironmentName: "Sandbox",
	}}})
	if err != nil {
		t.Fatal(err)
	}
}

func runRoot(args ...string) error {
	root := NewRootCommand("test")
	root.SetArgs(args)
	root.SetOut(&strings.Builder{})
	root.SetErr(&strings.Builder{})
	return root.Execute()
}

// Review Focus 3: nothing is sent when the session's server is not the target.
func TestSessionProfile_OtherRegionFailsBeforeAnyRequest(t *testing.T) {
	srv := newFakeServer(t)
	writeSessionConfig(t, srv)

	err := runRoot("get", "/customers", "--region", "in")
	if err == nil || !strings.Contains(err.Error(), "this profile's session is for us; run flexprice login --region in, or pass --api-key") {
		t.Fatalf("err = %v", err)
	}
	if len(srv.apiHeaders) != 0 || srv.tokenCalls != 0 {
		t.Errorf("requests went out: %d api, %d token", len(srv.apiHeaders), srv.tokenCalls)
	}
}

// Review Focus 4: a flag key wins over the session and no bearer is sent.
func TestSessionProfile_FlagKeyWinsAndSendsNoBearer(t *testing.T) {
	srv := newFakeServer(t)
	writeSessionConfig(t, srv)

	if err := runRoot("get", "/customers", "--api-key", "sk_flag"); err != nil {
		t.Fatalf("get: %v", err)
	}
	h := srv.apiHeaders[0]
	if h.Get("x-api-key") != "sk_flag" || h.Get("Authorization") != "" || h.Get("X-Environment-ID") != "" {
		t.Errorf("headers = %v, want only the flag key", h)
	}
}

func TestDashKeyIsRefusedOutsideLogin(t *testing.T) {
	srv := newFakeServer(t)
	writeSessionConfig(t, srv)

	err := runRoot("get", "/customers", "--api-key", "-")
	if err == nil || !strings.Contains(err.Error(), "--api-key - only works with flexprice login") {
		t.Fatalf("err = %v", err)
	}
	if len(srv.apiHeaders) != 0 {
		t.Error("a request went out with the dash as the key")
	}
}

// A store that cannot be read says so; it must not read as an ended session.
func TestNewAPIClient_UnreadableKeychainKeepsItsCauseAndExitCode(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)
	cause := errors.New("OS keychain get timed out after 8s")

	cl, _ := newAPIClient(testGlobals(), sessionRC(srv, brokenStore{newFakeStore(), cause}), "test")
	_, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	if !errors.Is(err, cause) {
		t.Fatalf("err = %v, want the keychain cause", err)
	}
	if strings.Contains(err.Error(), "session has ended") {
		t.Errorf("err = %q, a keychain failure is not an ended session", err)
	}
	var ec interface{ ExitCode() int }
	if errors.As(err, &ec) {
		t.Errorf("err carries exit code %d, want the generic one", ec.ExitCode())
	}
}

type brokenStore struct {
	*fakeStore
	err error
}

func (s brokenStore) Get(string) (string, error) { return "", s.err }

func TestNewAPIClient_IncompleteStoredSessionKeepsTheCause(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	srv := newFakeServer(t)
	store := newFakeStore()
	_ = store.Set("us.refresh", "refresh-1")
	_ = store.Set("us.access", "not json")

	cl, _ := newAPIClient(testGlobals(), sessionRC(srv, store), "test")
	_, err := cl.Do(context.Background(), http.MethodGet, "/customers", nil, nil)
	const want = "your session has ended (stored session is incomplete); run: flexprice login"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	var ec interface{ ExitCode() int }
	if !errors.As(err, &ec) || ec.ExitCode() != exitcode.Auth {
		t.Errorf("err = %#v, want the auth exit code", err)
	}
}
