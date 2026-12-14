package cmd

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/flexprice/cli/internal/auth"
	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/exitcode"
	"github.com/flexprice/cli/internal/keyring"
	"github.com/flexprice/cli/internal/session"
	"github.com/flexprice/cli/internal/spec"
	"github.com/flexprice/cli/internal/ui"
)

// testJWT is shaped like a Supabase access token. The signature segment is a
// marker that must never reach the config file or the output.
func testJWT(claims string) string {
	return "eyJhbGciOiJub25lIn0." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".sig-secret"
}

var (
	plainAccess   = testJWT(`{"email":"you@example.com"}`)
	production    = environment{ID: "env_1", Name: "Production", Type: "production"}
	sandbox       = environment{ID: "env_2", Name: "Sandbox", Type: "development"}
	oldSessionTok = session.Tokens{AccessToken: "old-access", RefreshToken: "old-refresh", ExpiresAt: time.Now().Add(time.Hour).UTC().Truncate(time.Second)}
)

// oauthServer plays the region's sign-in server: the code exchange and logout.
type oauthServer struct {
	*httptest.Server
	access string

	mu      sync.Mutex
	forms   []url.Values
	logouts []string
	// onLogout runs as each logout arrives, to see what was stored by then.
	onLogout func()
	// onRefresh runs as each refresh_token grant arrives.
	onRefresh func()
}

func newOAuthServer(t *testing.T, access string) *oauthServer {
	t.Helper()
	s := &oauthServer{access: access}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/auth/v1/oauth/token":
			_ = r.ParseForm()
			if r.PostForm.Get("grant_type") == "refresh_token" && s.onRefresh != nil {
				s.onRefresh()
			}
			s.mu.Lock()
			s.forms = append(s.forms, r.PostForm)
			s.mu.Unlock()
			fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"rt-new","expires_in":3600}`, s.access)
		case r.Method == http.MethodPost && r.URL.Path == "/auth/v1/logout" && r.URL.Query().Get("scope") == "local":
			if s.onLogout != nil {
				s.onLogout()
			}
			s.mu.Lock()
			s.logouts = append(s.logouts, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			s.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *oauthServer) tokenForms() []url.Values {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]url.Values(nil), s.forms...)
}

func (s *oauthServer) endedSessions() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.logouts...)
}

// envAPI plays GET /v1/environments.
type envAPI struct {
	*httptest.Server
	envs   []environment
	status int

	mu      sync.Mutex
	headers []http.Header
}

func newEnvAPI(t *testing.T, envs ...environment) *envAPI {
	t.Helper()
	a := &envAPI{envs: envs}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/environments" {
			http.NotFound(w, r)
			return
		}
		a.mu.Lock()
		a.headers = append(a.headers, r.Header.Clone())
		a.mu.Unlock()
		if a.status != 0 {
			w.WriteHeader(a.status)
			_, _ = w.Write([]byte(`{"message":"environments unavailable"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(environmentsResponse{Environments: a.envs})
	}))
	t.Cleanup(a.Close)
	return a
}

// flakyStore fails the next Set of each named entry once, and every Delete of
// an entry in failDelete.
type flakyStore struct {
	*fakeStore
	failSet    map[string]error
	failDelete map[string]error
	// onSet and onDelete run as each write arrives, to act at that moment or
	// see what was saved by then.
	onSet    func(name string)
	onDelete func(name string)
}

func (s *flakyStore) Set(name, value string) error {
	if s.onSet != nil {
		s.onSet(name)
	}
	if err := s.failSet[name]; err != nil {
		delete(s.failSet, name)
		return err
	}
	return s.fakeStore.Set(name, value)
}

func (s *flakyStore) Delete(name string) error {
	if s.onDelete != nil {
		s.onDelete(name)
	}
	if err := s.failDelete[name]; err != nil {
		return err
	}
	return s.fakeStore.Delete(name)
}

// lockedBuffer is read by fake servers while login writes to it.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testAuthCode is the authorization code the fake browser brings back.
const testAuthCode = "authcode-secret"

type browserHarness struct {
	t       *testing.T
	g       *Globals
	stderr  *lockedBuffer
	store   *flakyStore
	cfgPath string
	cfg     *config.Config
	oauth   *oauthServer
	api     *envAPI
	in      browserLoginInput
	d       browserLoginDeps
	authURL string
}

func newBrowserHarness(t *testing.T, access string, envs ...environment) *browserHarness {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	stderr := &lockedBuffer{}
	h := &browserHarness{
		t:       t,
		g:       &Globals{UI: ui.New(ui.Options{Err: stderr, StdinTTY: true, Term: "dumb"})},
		stderr:  stderr,
		store:   &flakyStore{fakeStore: newFakeStore(), failSet: map[string]error{}},
		cfgPath: filepath.Join(home, ".flexprice", "config.toml"),
		cfg:     &config.Config{Profiles: map[string]config.Profile{}},
		oauth:   newOAuthServer(t, access),
		api:     newEnvAPI(t, envs...),
	}
	h.in = browserLoginInput{
		regionKey: "us",
		baseURL:   h.api.URL + "/v1",
		region:    auth.RegionConfig{Issuer: h.oauth.URL + "/auth/v1", ClientID: "cli_test"},
		lockDir:   filepath.Join(home, ".flexprice", "locks"),
	}
	h.d = browserLoginDeps{
		openBrowser: h.browserRedirecting(func(state string) url.Values {
			return url.Values{"code": {testAuthCode}, "state": {state}}
		}),
		selectEnv: func([]ui.Option) (string, error) {
			t.Error("environment picker shown")
			return "", errors.New("unexpected picker")
		},
		ask: func(q string) (bool, error) {
			t.Errorf("asked %q", q)
			return false, errors.New("unexpected question")
		},
		getenv:  func(string) string { return "" },
		timeout: 10 * time.Second,
	}
	return h
}

// browserRedirecting stands in for the user in the browser: it sends the
// redirect the sign-in server would, with the given query.
func (h *browserHarness) browserRedirecting(query func(state string) url.Values) func(string) error {
	return func(authURL string) error {
		h.authURL = authURL
		u, err := url.Parse(authURL)
		if err != nil {
			return err
		}
		target := u.Query().Get("redirect_uri") + "?" + query(u.Query().Get("state")).Encode()
		go func() {
			resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(target)
			if err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
}

func (h *browserHarness) run() error {
	return runBrowserLogin(h.t.Context(), h.g, "test", h.store, h.cfgPath, h.cfg, h.in, h.d)
}

func (h *browserHarness) savedConfig() *config.Config {
	h.t.Helper()
	cfg, err := config.Load(h.cfgPath)
	if err != nil {
		h.t.Fatalf("load saved config: %v", err)
	}
	return cfg
}

func (h *browserHarness) entries() map[string]string {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	return maps.Clone(h.store.entries)
}

// seedProfile writes a profile to the config file and the in-memory config,
// as login would find it.
func (h *browserHarness) seedProfile(name string, p config.Profile, defaultProfile string) {
	h.t.Helper()
	h.cfg.Profiles[name] = p
	h.cfg.DefaultProfile = defaultProfile
	if err := config.Save(h.cfgPath, h.cfg); err != nil {
		h.t.Fatal(err)
	}
}

func (h *browserHarness) oldSessionProfile(email string) config.Profile {
	return config.Profile{
		Region: "us", BaseURL: h.in.baseURL, Auth: "session",
		Issuer: h.in.region.Issuer, ClientID: "cli_test", UserEmail: email,
		EnvironmentID: "env_1", EnvironmentName: "Production", EnvironmentType: "production",
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestBrowserLogin_HappyPath(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}

	stored, err := session.Load(h.store, "us")
	if err != nil {
		t.Fatalf("load stored session: %v", err)
	}
	if stored.AccessToken != plainAccess || stored.RefreshToken != "rt-new" {
		t.Errorf("stored session = %+v", stored)
	}
	if got := h.entries(); len(got) != 2 || got["us.refresh"] != "rt-new" || !strings.Contains(got["us.access"], plainAccess) {
		t.Errorf("store entries = %v, want the refresh token under us.refresh and the access token under us.access", got)
	}

	cfg := h.savedConfig()
	want := config.Profile{
		Region: "us", BaseURL: h.in.baseURL, Auth: "session",
		Issuer: h.in.region.Issuer, ClientID: "cli_test", UserEmail: "you@example.com",
		EnvironmentID: "env_1", EnvironmentName: "Production", EnvironmentType: "production",
	}
	if got := cfg.Profiles["us"]; got != want {
		t.Errorf("profile = %+v\nwant      %+v", got, want)
	}
	if cfg.DefaultProfile != "us" {
		t.Errorf("DefaultProfile = %q, want us", cfg.DefaultProfile)
	}

	forms := h.oauth.tokenForms()
	if len(forms) != 1 {
		t.Fatalf("token exchanges = %d, want 1", len(forms))
	}
	authorize, err := url.Parse(h.authURL)
	if err != nil {
		t.Fatal(err)
	}
	aq := authorize.Query()
	if f := forms[0]; f.Get("grant_type") != "authorization_code" || f.Get("code") != testAuthCode ||
		f.Get("client_id") != "cli_test" || f.Get("redirect_uri") != aq.Get("redirect_uri") {
		t.Errorf("token form = %v, authorize query = %v", f, aq)
	}
	if auth.Challenge(forms[0].Get("code_verifier")) != aq.Get("code_challenge") {
		t.Error("code_verifier does not match the code_challenge sent to the browser")
	}

	if len(h.api.headers) != 1 {
		t.Fatalf("environment requests = %d, want 1", len(h.api.headers))
	}
	if hd := h.api.headers[0]; hd.Get("Authorization") != "Bearer "+plainAccess || hd.Get("X-Environment-ID") != "" || hd.Get("x-api-key") != "" {
		t.Errorf("environment list headers = %v, want the bearer token and no environment header", hd)
	}
	if n := len(h.oauth.endedSessions()); n != 0 {
		t.Errorf("sessions ended = %d, want none", n)
	}

	cfgFile := readFile(t, h.cfgPath)
	for _, secret := range []string{"sig-secret", "rt-new"} {
		if strings.Contains(cfgFile, secret) {
			t.Errorf("config file contains %q", secret)
		}
		if strings.Contains(h.stderr.String(), secret) {
			t.Errorf("output contains %q", secret)
		}
	}

	wantOut := "Opening your browser to sign in…\n  If it didn't open, visit: " + h.authURL + "\n" +
		"✓ Signed in as you@example.com\n" +
		"✓ Using environment Production\n" +
		`Now using profile "us"` + "\n"
	if got := h.stderr.String(); got != wantOut {
		t.Errorf("output:\n%s\nwant:\n%s", got, wantOut)
	}
}

func TestBrowserLogin_EnvironmentFromToken(t *testing.T) {
	access := testJWT(`{"email":"you@example.com","user_metadata":{"mcp_environments":{"other_app":"env_1","cli_test":"env_2"}}}`)
	h := newBrowserHarness(t, access, production, sandbox)

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	p := h.savedConfig().Profiles["us"]
	if p.EnvironmentID != "env_2" || p.EnvironmentName != "Sandbox" || p.EnvironmentType != "development" {
		t.Errorf("profile = %+v, want the token's env_2", p)
	}
	if !strings.Contains(h.stderr.String(), "Using environment Sandbox\n") {
		t.Errorf("output:\n%s", h.stderr.String())
	}
}

func TestBrowserLogin_EnvironmentFromCallback(t *testing.T) {
	tokenEnv2 := testJWT(`{"email":"you@example.com","user_metadata":{"mcp_environments":{"cli_test":"env_2"}}}`)
	noEnvInToken := testJWT(`{"email":"you@example.com"}`)
	tests := []struct {
		name, access, callbackEnv, want string
		picked                          string
	}{
		{"callback beats the token", tokenEnv2, "env_1", "env_1", ""},
		{"invalid callback id is ignored", tokenEnv2, "env_1 ", "env_2", ""},
		{"unlisted callback id falls back to the token", tokenEnv2, "env_gone", "env_2", ""},
		{"unlisted callback id and no token hint asks", noEnvInToken, "env_gone", "env_1", "env_1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newBrowserHarness(t, tc.access, production, sandbox)
			h.d.openBrowser = h.browserRedirecting(func(state string) url.Values {
				return url.Values{"code": {testAuthCode}, "state": {state}, "environment_id": {tc.callbackEnv}}
			})
			if tc.picked != "" {
				h.d.selectEnv = func([]ui.Option) (string, error) { return tc.picked, nil }
			}
			if err := h.run(); err != nil {
				t.Fatalf("runBrowserLogin: %v", err)
			}
			if p := h.savedConfig().Profiles["us"]; p.EnvironmentID != tc.want {
				t.Errorf("environment = %q, want %q", p.EnvironmentID, tc.want)
			}
		})
	}
}

func TestBrowserLogin_PickerWhenTokenEnvironmentIsNotListed(t *testing.T) {
	access := testJWT(`{"email":"you@example.com","user_metadata":{"mcp_environments":{"cli_test":"env_gone"}}}`)
	h := newBrowserHarness(t, access, production, sandbox)
	var labels []string
	h.d.selectEnv = func(opts []ui.Option) (string, error) {
		for _, o := range opts {
			labels = append(labels, o.Label)
		}
		return "env_2", nil
	}

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	if got := strings.Join(labels, "|"); got != "Production (production)|Sandbox (development)" {
		t.Errorf("picker labels = %q", got)
	}
	if p := h.savedConfig().Profiles["us"]; p.EnvironmentID != "env_2" {
		t.Errorf("profile = %+v, want the picked env_2", p)
	}
}

// The browser can take minutes. A profile another command saved meanwhile is
// kept, and the login is still applied.
func TestBrowserLogin_KeepsAProfileSavedDuringTheWait(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.seedProfile("work", config.Profile{Region: "in", BaseURL: "https://in.example/v1", KeyRef: "keyring:work"}, "work")
	open := h.d.openBrowser
	h.d.openBrowser = func(u string) error {
		cfg, err := config.Load(h.cfgPath)
		if err != nil {
			t.Error(err)
			return err
		}
		cfg.Profiles["added"] = config.Profile{Region: "in", BaseURL: "https://in.example/v1", Label: "meanwhile", KeyRef: "keyring:added"}
		if err := config.Save(h.cfgPath, cfg); err != nil {
			t.Error(err)
			return err
		}
		return open(u)
	}

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	cfg := h.savedConfig()
	if p := cfg.Profiles["added"]; p.Label != "meanwhile" {
		t.Errorf("profile saved during the wait = %+v, want it kept", p)
	}
	if _, ok := cfg.Profiles["work"]; !ok {
		t.Error("profile work lost")
	}
	if p := cfg.Profiles["us"]; !p.IsSession() || p.EnvironmentID != "env_1" || cfg.DefaultProfile != "us" {
		t.Errorf("profiles = %+v, default %q; want the new session as the default", cfg.Profiles, cfg.DefaultProfile)
	}
}

func TestBrowserLogin_NoEnvironmentsEndsTheNewSession(t *testing.T) {
	h := newBrowserHarness(t, plainAccess)

	err := h.run()
	if err == nil || !strings.Contains(err.Error(), "no environments") {
		t.Fatalf("err = %v, want the no-environments error", err)
	}
	if got := h.oauth.endedSessions(); len(got) != 1 || got[0] != plainAccess {
		t.Errorf("ended sessions = %v, want the new one", got)
	}
	if len(h.entries()) != 0 {
		t.Errorf("store = %v, want empty", h.entries())
	}
}

// A 401 to the new session means the API and the sign-in server disagree,
// typically a different region; the key advice would be wrong.
func TestBrowserLogin_UnauthorizedEnvironmentListNamesTheRegionMismatch(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.api.status = http.StatusUnauthorized

	err := h.run()
	want := "The API did not accept this sign-in. Check that the API and the sign-in server belong to the same region, then run flexprice login again."
	if err == nil || !strings.HasSuffix(err.Error(), "\n\n  "+want) {
		t.Fatalf("err = %v, want it to end with %q", err, want)
	}
	if strings.Contains(err.Error(), "Your key") {
		t.Errorf("err = %q, a session has no key to blame", err)
	}
	if len(h.entries()) != 0 {
		t.Errorf("store = %v, want empty", h.entries())
	}
	if got := h.oauth.endedSessions(); len(got) != 1 {
		t.Errorf("ended sessions = %v, want the new one", got)
	}
}

func TestBrowserLogin_DeniedStoresNothing(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.d.openBrowser = h.browserRedirecting(func(state string) url.Values {
		return url.Values{"error": {"access_denied"}, "state": {state}}
	})

	err := h.run()
	if !errors.Is(err, auth.ErrDenied) || err.Error() != "login cancelled in the browser" {
		t.Fatalf("err = %v, want ErrDenied", err)
	}
	if n := len(h.oauth.tokenForms()); n != 0 {
		t.Errorf("token exchanges = %d, want 0", n)
	}
	if len(h.entries()) != 0 {
		t.Errorf("store = %v, want empty", h.entries())
	}
	if _, err := os.Stat(h.cfgPath); !os.IsNotExist(err) {
		t.Errorf("config file was written (stat err = %v)", err)
	}
}

func TestBrowserLogin_TimesOut(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.d.timeout = 50 * time.Millisecond
	h.d.openBrowser = func(string) error { return nil }

	err := h.run()
	want := "timed out after 5m waiting for the browser.\n  No Flexprice account yet? Sign up first, then run flexprice login again"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if n := len(h.oauth.tokenForms()); n != 0 {
		t.Errorf("token exchanges = %d, want 0", n)
	}
}

func TestBrowserLogin_CancelReturnsContextError(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.d.openBrowser = func(string) error {
		cancel()
		return nil
	}

	err := runBrowserLogin(ctx, h.g, "test", h.store, h.cfgPath, h.cfg, h.in, h.d)
	if !errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "timed out") {
		t.Errorf("err = %v, want context.Canceled unchanged", err)
	}
}

func TestBrowserLogin_LinkShownWhenQuietAndBrowserFails(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.g.UI = ui.New(ui.Options{Err: h.stderr, Quiet: true, StdinTTY: true, Term: "dumb"})
	open := h.d.openBrowser
	h.d.openBrowser = func(u string) error {
		_ = open(u)
		return errors.New("no xdg-open")
	}

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	if want := "If it didn't open, visit: " + h.authURL + "\n"; !strings.Contains(h.stderr.String(), want) {
		t.Errorf("link not shown under --quiet:\n%s", h.stderr.String())
	}
	if strings.Contains(h.stderr.String(), "Now using profile") {
		t.Error("--quiet still printed commentary")
	}
}

func TestBrowserLogin_ProfileNameFlag(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.in.profileName = "Work Account"
	h.in.label = "main"

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	cfg := h.savedConfig()
	if p, ok := cfg.Profiles["work-account"]; !ok || p.Label != "main" || !p.IsSession() {
		t.Errorf("profiles = %+v, want work-account with label main", cfg.Profiles)
	}
	if _, err := session.Load(h.store, "work-account"); err != nil {
		t.Errorf("session not stored under the profile name: %v", err)
	}
}

// Same name, region and account: a refresh, so nothing is asked, and the
// replaced session is ended only once the new one is saved.
func TestBrowserLogin_SameAccountReplacesSilently(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	old := h.oldSessionProfile("you@example.com")
	old.Label = "mine"
	h.seedProfile("us", old, "other")
	h.cfg.Profiles["other"] = config.Profile{Region: "in", BaseURL: "https://in.example/v1", KeyRef: "keyring:other"}
	if err := session.Save(h.store, "us", oldSessionTok); err != nil {
		t.Fatal(err)
	}
	var atLogout map[string]string
	var cfgAtLogout, outAtLogout string
	h.oauth.onLogout = func() {
		atLogout = h.entries()
		cfgAtLogout = readFile(t, h.cfgPath)
		outAtLogout = h.stderr.String()
	}

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}

	if got := h.oauth.endedSessions(); len(got) != 1 || got[0] != "old-access" {
		t.Fatalf("ended sessions = %v, want only the old one", got)
	}
	if atLogout["us.refresh"] != "rt-new" || !strings.Contains(cfgAtLogout, `default_profile = "us"`) {
		t.Errorf("old session ended before the new one was saved: store %v\nconfig:\n%s", atLogout, cfgAtLogout)
	}
	if !strings.Contains(outAtLogout, "Using environment Production") {
		t.Errorf("old session ended before the result was printed:\n%s", outAtLogout)
	}
	if stored, err := session.Load(h.store, "us"); err != nil || stored.RefreshToken != "rt-new" {
		t.Errorf("stored = %+v, %v; want the new session", stored, err)
	}
	cfg := h.savedConfig()
	if p := cfg.Profiles["us"]; p.Label != "mine" || p.UserEmail != "you@example.com" {
		t.Errorf("profile = %+v, want the label kept", p)
	}
	if cfg.DefaultProfile != "us" || !strings.Contains(h.stderr.String(), `Now using profile "us"`) {
		t.Errorf("DefaultProfile = %q, want us announced:\n%s", cfg.DefaultProfile, h.stderr.String())
	}
}

func TestBrowserLogin_DefaultUnchangedIsNotAnnounced(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.seedProfile("us", h.oldSessionProfile("you@example.com"), "us")
	if err := session.Save(h.store, "us", oldSessionTok); err != nil {
		t.Fatal(err)
	}

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	if strings.Contains(h.stderr.String(), "Now using profile") {
		t.Errorf("announced a default that did not change:\n%s", h.stderr.String())
	}
}

func TestBrowserLogin_OtherProfileAsksThenKeeps(t *testing.T) {
	cases := []struct {
		name     string
		profile  func(h *browserHarness) config.Profile
		seed     func(h *browserHarness)
		question string
	}{
		{
			name: "API key profile",
			profile: func(h *browserHarness) config.Profile {
				return config.Profile{Region: "us", BaseURL: h.in.baseURL, Label: "sandbox", KeyRef: "keyring:us"}
			},
			seed:     func(h *browserHarness) { _ = h.store.Set("us", "sk_old_0123456789") },
			question: `Profile "us" already exists (API key, region us, label "sandbox"). Replace it?`,
		},
		{
			name:     "another account",
			profile:  func(h *browserHarness) config.Profile { return h.oldSessionProfile("other@example.com") },
			seed:     func(h *browserHarness) { _ = session.Save(h.store, "us", oldSessionTok) },
			question: `Profile "us" already exists (region us, other@example.com, Production). Replace it?`,
		},
		{
			name: "another region",
			profile: func(h *browserHarness) config.Profile {
				p := h.oldSessionProfile("you@example.com")
				p.Region, p.BaseURL = "in", "https://in.example/v1"
				return p
			},
			seed:     func(h *browserHarness) { _ = session.Save(h.store, "us", oldSessionTok) },
			question: `Profile "us" already exists (region in, you@example.com, Production). Replace it?`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newBrowserHarness(t, plainAccess, production)
			h.seedProfile("us", tc.profile(h), "us")
			tc.seed(h)
			before, cfgBefore := h.entries(), readFile(t, h.cfgPath)
			var asked []string
			h.d.ask = func(q string) (bool, error) {
				asked = append(asked, q)
				return false, nil
			}

			err := h.run()
			if err == nil || err.Error() != `kept profile "us"; choose another name with --profile-name` {
				t.Fatalf("err = %v, want the kept-profile error", err)
			}
			var coded *exitcode.Error
			if !errors.As(err, &coded) || coded.Code != exitcode.Usage {
				t.Errorf("err = %#v, want exit code Usage", err)
			}
			if len(asked) != 1 || asked[0] != tc.question {
				t.Errorf("asked %q, want %q", asked, tc.question)
			}
			if got := h.entries(); !maps.Equal(got, before) {
				t.Errorf("store = %v, want it untouched: %v", got, before)
			}
			if got := readFile(t, h.cfgPath); got != cfgBefore {
				t.Errorf("config changed:\n%s", got)
			}
			if got := h.oauth.endedSessions(); len(got) != 1 || got[0] != plainAccess {
				t.Errorf("ended sessions = %v, want only the new one", got)
			}
		})
	}
}

// A replaced key is removed from the keychain once the session profile is
// saved, never revoked.
func TestBrowserLogin_ConfirmedReplaceOfAPIKeyProfile(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.seedProfile("us", config.Profile{Region: "us", BaseURL: h.in.baseURL, Label: "sandbox", KeyRef: "keyring:us"}, "")
	_ = h.store.Set("us", "sk_old_0123456789")
	h.d.ask = func(string) (bool, error) { return true, nil }
	cfgAtKeyDelete := "(never deleted)"
	h.store.onDelete = func(name string) {
		if name == "us" {
			cfgAtKeyDelete = readFile(t, h.cfgPath)
		}
	}

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	for name, v := range h.entries() {
		if strings.Contains(v, "sk_old") {
			t.Errorf("store entry %q still holds the old key", name)
		}
	}
	if got := h.entries(); len(got) != 2 || got["us.refresh"] != "rt-new" || got["us.access"] == "" {
		t.Errorf("store = %v, want only the new session's two entries", got)
	}
	if !strings.Contains(cfgAtKeyDelete, `auth = "session"`) {
		t.Errorf("the old key was deleted before the session profile was saved; config then:\n%s", cfgAtKeyDelete)
	}
	if p := h.savedConfig().Profiles["us"]; !p.IsSession() || p.Label != "" || p.KeyRef != "" {
		t.Errorf("profile = %+v, want a fresh session profile", p)
	}
	if n := len(h.oauth.endedSessions()); n != 0 {
		t.Errorf("sessions ended = %d, want none", n)
	}
}

func TestBrowserLogin_ConfirmedReplaceOfOtherAccountEndsItsSession(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.seedProfile("us", h.oldSessionProfile("other@example.com"), "us")
	_ = session.Save(h.store, "us", oldSessionTok)
	h.d.ask = func(string) (bool, error) { return true, nil }

	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	if got := h.oauth.endedSessions(); len(got) != 1 || got[0] != "old-access" {
		t.Errorf("ended sessions = %v, want the replaced one", got)
	}
	if p := h.savedConfig().Profiles["us"]; p.UserEmail != "you@example.com" {
		t.Errorf("profile = %+v", p)
	}
}

// unwritableConfigPath is a config path that loads as empty but that
// config.Save can't write, even when the tests run as root: its directory is a
// symlink to nowhere, so reading finds no file and creating the directory
// fails.
func unwritableConfigPath(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	link := filepath.Join(dir, "config-dir")
	if err := os.Symlink(filepath.Join(dir, "missing", "dir"), link); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(link, "config.toml")
}

func TestBrowserLogin_FailureAfterExchangeLeavesOldProfile(t *testing.T) {
	cases := []struct {
		name string
		fail func(h *browserHarness)
		want string
	}{
		{name: "environment list", fail: func(h *browserHarness) { h.api.status = http.StatusBadRequest }, want: "environments unavailable"},
		{name: "keychain write", fail: func(h *browserHarness) { h.store.failSet["us.access"] = errors.New("keychain locked") }, want: "keychain locked"},
		{name: "config save", fail: func(h *browserHarness) { h.cfgPath = unwritableConfigPath(h.t) }, want: "create config directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newBrowserHarness(t, plainAccess, production)
			old := h.oldSessionProfile("you@example.com")
			h.seedProfile("us", old, "us")
			_ = session.Save(h.store, "us", oldSessionTok)
			cfgPath := h.cfgPath
			cfgBefore, before := readFile(t, cfgPath), h.entries()
			tc.fail(h)

			err := h.run()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
			if got := h.entries(); !maps.Equal(got, before) {
				t.Errorf("store = %v, want the old session back: %v", got, before)
			}
			if got := readFile(t, cfgPath); got != cfgBefore {
				t.Errorf("config file changed:\n%s", got)
			}
			if h.cfg.Profiles["us"] != old || h.cfg.DefaultProfile != "us" {
				t.Errorf("in-memory config changed: %+v", h.cfg)
			}
			if got := h.oauth.endedSessions(); len(got) != 1 || got[0] != plainAccess {
				t.Errorf("ended sessions = %v, want only the new one", got)
			}
		})
	}
}

// breakConfigSave makes every later config.Save to path fail, even when the
// tests run as root, after login has already read config.toml: the directory
// moves aside and a symlink to nowhere takes its place. repair moves it back.
func breakConfigSave(t *testing.T, path string) (repair func()) {
	t.Helper()
	dir := filepath.Dir(path)
	aside := dir + ".aside"
	if err := os.Rename(dir, aside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(aside, "missing"), dir); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := os.Remove(dir); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(aside, dir); err != nil {
			t.Fatal(err)
		}
	}
}

// failConfigSaveAfterSessionWrite breaks config.Save once login has written the
// session's access entry, which it does after re-reading config.toml. Call
// repair before reading config.toml.
func (h *browserHarness) failConfigSaveAfterSessionWrite(name string) (repair func()) {
	repair = func() {}
	h.store.onSet = func(entry string) {
		if entry == name+".access" {
			h.store.onSet = nil
			repair = breakConfigSave(h.t, h.cfgPath)
		}
	}
	return func() { repair() }
}

// The key is never touched before the session profile is saved, so a failed
// login leaves it working, removes the new session's entries and ends the
// session, even when those entries can't be removed: nothing reads them.
func TestBrowserLogin_FailureOverAKeyProfileKeepsTheKey(t *testing.T) {
	cases := []struct {
		name string
		// fail returns what to call before reading config.toml again.
		fail      func(h *browserHarness) func()
		want      string
		leftovers bool
	}{
		{
			name: "keychain write",
			fail: func(h *browserHarness) func() {
				h.store.failSet["us.access"] = errors.New("keychain locked")
				return func() {}
			},
			want: "keychain locked",
		},
		{
			name: "config save",
			fail: func(h *browserHarness) func() { return h.failConfigSaveAfterSessionWrite("us") },
			want: "create config directory",
		},
		{
			name: "config save and the cleanup",
			fail: func(h *browserHarness) func() {
				h.store.failDelete = map[string]error{"us.refresh": errors.New("keychain locked")}
				return h.failConfigSaveAfterSessionWrite("us")
			},
			want:      `restore the previous credentials for profile "us": keychain locked`,
			leftovers: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newBrowserHarness(t, plainAccess, production)
			h.seedProfile("us", config.Profile{Region: "us", BaseURL: h.in.baseURL, KeyRef: "keyring:us"}, "us")
			_ = h.store.Set("us", "sk_old_0123456789")
			h.d.ask = func(string) (bool, error) { return true, nil }
			cfgPath := h.cfgPath
			cfgBefore := readFile(t, cfgPath)
			repair := tc.fail(h)

			err := h.run()
			repair()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
			got := h.entries()
			if got["us"] != "sk_old_0123456789" {
				t.Errorf("store = %v, want the old key kept under us", got)
			}
			if !tc.leftovers && len(got) != 1 {
				t.Errorf("store = %v, want no session entries", got)
			}
			if got := readFile(t, cfgPath); got != cfgBefore {
				t.Errorf("config file changed:\n%s", got)
			}
			if got := h.oauth.endedSessions(); len(got) != 1 || got[0] != plainAccess {
				t.Errorf("ended sessions = %v, want the new one", got)
			}
		})
	}
}

// Every CLI version reads the entry named after the profile as an API key, so
// a session is kept out of it, on the file backend as in the keychain.
func TestBrowserLogin_KeepsTheSessionOutOfTheKeyEntry(t *testing.T) {
	for _, overKey := range []bool{false, true} {
		t.Run(fmt.Sprintf("over a key profile %v", overKey), func(t *testing.T) {
			h := newBrowserHarness(t, plainAccess, production)
			store := &keyring.FileStore{Dir: t.TempDir()}
			if overKey {
				h.seedProfile("us", config.Profile{Region: "us", BaseURL: h.in.baseURL, KeyRef: "keyring:us"}, "us")
				if err := store.Set("us", "sk_old_0123456789"); err != nil {
					t.Fatal(err)
				}
				h.d.ask = func(string) (bool, error) { return true, nil }
			}

			if err := runBrowserLogin(t.Context(), h.g, "test", store, h.cfgPath, h.cfg, h.in, h.d); err != nil {
				t.Fatalf("runBrowserLogin: %v", err)
			}
			if _, err := store.Get("us"); !errors.Is(err, keyring.ErrNotFound) {
				t.Errorf("entry us: err = %v, want it absent", err)
			}
			for _, name := range []string{"us.refresh", "us.access"} {
				if _, err := store.Get(name); err != nil {
					t.Errorf("entry %s: %v, want it stored", name, err)
				}
			}
		})
	}
}

func TestBrowserLogin_FailedNewProfileLeavesNothing(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.cfgPath = unwritableConfigPath(t)

	if err := h.run(); err == nil {
		t.Fatal("want the save error")
	}
	if len(h.entries()) != 0 || len(h.cfg.Profiles) != 0 || h.cfg.DefaultProfile != "" {
		t.Errorf("store = %v, config = %+v, want both empty", h.entries(), h.cfg)
	}
	if got := h.oauth.endedSessions(); len(got) != 1 || got[0] != plainAccess {
		t.Errorf("ended sessions = %v, want the new one", got)
	}
}

// If the old tokens can't be put back, the keychain may hold only the new
// session, so it is kept alive rather than ended.
func TestBrowserLogin_RestoreFailureKeepsTheNewSession(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.seedProfile("us", h.oldSessionProfile("you@example.com"), "us")
	_ = session.Save(h.store, "us", oldSessionTok)
	// config.toml still names the session profile when the save fails.
	defer h.failConfigSaveAfterSessionWrite("us")()
	restoreErr := errors.New("keychain locked")
	// The new session's two writes succeed; the restore's first write fails.
	failing := &countingStore{flakyStore: h.store, failAfter: 2, err: restoreErr}

	err := runBrowserLogin(t.Context(), h.g, "test", failing, h.cfgPath, h.cfg, h.in, h.d)
	if !errors.Is(err, restoreErr) || !strings.Contains(err.Error(), "create config directory") ||
		!strings.Contains(err.Error(), `restore the previous credentials for profile "us"`) {
		t.Fatalf("err = %v, want both the save and the restore failure", err)
	}
	if n := len(h.oauth.endedSessions()); n != 0 {
		t.Errorf("sessions ended = %d, want none: the keychain may hold only the new session", n)
	}
}

// countingStore fails every Set after the first failAfter.
type countingStore struct {
	*flakyStore
	failAfter int
	err       error
	writes    int
}

func (s *countingStore) Set(name, value string) error {
	s.writes++
	if s.writes > s.failAfter {
		return s.err
	}
	return s.flakyStore.Set(name, value)
}

func TestDescribeProfile(t *testing.T) {
	cases := []struct {
		p    config.Profile
		want string
	}{
		{config.Profile{Region: "us", Auth: "session", UserEmail: "you@x.com", EnvironmentID: "env_1", EnvironmentName: "Production"}, "region us, you@x.com, Production"},
		{config.Profile{Region: "us", Auth: "session", EnvironmentID: "env_1"}, "region us, env_1"},
		{config.Profile{Region: "us", Label: "sandbox"}, `API key, region us, label "sandbox"`},
		{config.Profile{BaseURL: "http://localhost:8080/v1"}, "API key, http://localhost:8080/v1"},
	}
	for _, tc := range cases {
		if got := describeProfile(tc.p); got != tc.want {
			t.Errorf("describeProfile(%+v) = %q, want %q", tc.p, got, tc.want)
		}
	}
}

func TestDefaultBrowserLoginDeps(t *testing.T) {
	g := &Globals{UI: ui.New(ui.Options{NoInput: true})}
	d := defaultBrowserLoginDeps(g)

	if d.timeout != 5*time.Minute {
		t.Errorf("timeout = %v, want 5m", d.timeout)
	}
	if d.openBrowser == nil || d.getenv == nil {
		t.Error("a dependency is nil")
	}
	opts := []ui.Option{{Label: "A (production)", Value: "env_a"}, {Label: "B (development)", Value: "env_b"}}
	if _, err := d.selectEnv(opts); err == nil {
		t.Error("selectEnv without a terminal must refuse")
	}
	if ok, err := d.ask("Replace?"); ok || err == nil {
		t.Errorf("ask without a terminal = %v, %v; want a refusal", ok, err)
	}
}

func TestBrowserLogin_DebugShowsNoTokens(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.g.Debug = true
	h.seedProfile("us", h.oldSessionProfile("you@example.com"), "us")
	_ = session.Save(h.store, "us", oldSessionTok)
	debugFile := filepath.Join(t.TempDir(), "stderr")
	f, err := os.Create(debugFile)
	if err != nil {
		t.Fatal(err)
	}
	stderr := os.Stderr
	os.Stderr = f
	err = h.run()
	os.Stderr = stderr
	_ = f.Close()
	if err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}

	debug := readFile(t, debugFile)
	if !strings.Contains(debug, "/oauth/token") || !strings.Contains(debug, "/logout") {
		t.Fatalf("debug output missing the requests:\n%s", debug)
	}
	forms := h.oauth.tokenForms()
	if len(forms) != 1 || forms[0].Get("code_verifier") == "" {
		t.Fatalf("token forms = %v", forms)
	}
	for _, secret := range []string{"sig-secret", "rt-new", "old-access", "old-refresh", testAuthCode, forms[0].Get("code_verifier")} {
		if strings.Contains(debug, secret) {
			t.Errorf("debug output contains %q:\n%s", secret, debug)
		}
	}
}

// The old session's logout never holds login up for longer than its bound,
// even when its expired token must be renewed first, which ctx doesn't bound.
func TestBrowserLogin_OldSessionLogoutIsBounded(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	h.seedProfile("us", h.oldSessionProfile("you@example.com"), "us")
	expiring := oldSessionTok
	expiring.ExpiresAt = time.Now().Add(10 * time.Second).UTC().Truncate(time.Second)
	_ = session.Save(h.store, "us", expiring)
	release := make(chan struct{})
	t.Cleanup(func() {
		close(release)
		// Let the abandoned renewal drop its lock before the temp dir goes.
		lock := filepath.Join(h.in.lockDir, "us.login.lock")
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
			if _, err := os.Stat(lock); os.IsNotExist(err) {
				return
			}
		}
	})
	h.oauth.onRefresh = func() { <-release }
	bound := endSessionTimeout
	endSessionTimeout = 100 * time.Millisecond
	t.Cleanup(func() { endSessionTimeout = bound })

	start := time.Now()
	if err := h.run(); err != nil {
		t.Fatalf("runBrowserLogin: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("login took %v with a hanging renewal, want it bounded", elapsed)
	}
	if stored, err := session.Load(h.store, "us"); err != nil || stored.RefreshToken != "rt-new" {
		t.Errorf("stored = %+v, %v; want the new session", stored, err)
	}
	if !strings.Contains(h.stderr.String(), "Using environment Production") {
		t.Errorf("output:\n%s", h.stderr.String())
	}
}

func TestDefaultEndSessionTimeout(t *testing.T) {
	if endSessionTimeout != 5*time.Second {
		t.Errorf("endSessionTimeout = %v, want 5s", endSessionTimeout)
	}
}

// Through the command: the flags, --region and --base-url reach the browser
// flow, which stores the session under the flag's profile name.
func TestLogin_BrowserWiring(t *testing.T) {
	h := newBrowserHarness(t, plainAccess, production)
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	t.Setenv("FLEXPRICE_AUTH_ISSUER", h.in.region.Issuer)
	t.Setenv("FLEXPRICE_AUTH_CLIENT_ID", "cli_test")
	t.Setenv("FLEXPRICE_AUTH_PORTS", "")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	h.g.Region, h.g.BaseURL = "in", h.in.baseURL

	login := buildLoginCommand(h.g, "test", h.d, func() bool { return false })
	login.SetContext(t.Context())
	if err := login.ParseFlags([]string{"--profile-name", "Work", "--label", "main"}); err != nil {
		t.Fatal(err)
	}
	if err := login.RunE(login, nil); err != nil {
		t.Fatalf("login: %v\n%s", err, h.stderr.String())
	}

	cfg, err := config.Load(filepath.Join(os.Getenv("HOME"), ".flexprice", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Profiles["work"]
	if p.Region != "in" || p.BaseURL != h.in.baseURL || p.Label != "main" || !p.IsSession() ||
		p.Issuer != h.in.region.Issuer || p.ClientID != "cli_test" || p.EnvironmentID != "env_1" {
		t.Errorf("profile = %+v", p)
	}
	if cfg.DefaultProfile != "work" {
		t.Errorf("DefaultProfile = %q, want work", cfg.DefaultProfile)
	}
	store, _, err := keyring.Open()
	if err != nil {
		t.Fatal(err)
	}
	if stored, err := session.Load(store, "work"); err != nil || stored.RefreshToken != "rt-new" {
		t.Errorf("stored = %+v, %v; want the new session under work", stored, err)
	}
}

func TestBrowserRegion(t *testing.T) {
	regions := []spec.Region{{Key: "us", BaseURL: "https://us.api.flexprice.io/v1"}}
	configured := func(key string) (auth.RegionConfig, bool) {
		return auth.RegionConfig{Issuer: "https://issuer.example", ClientID: "cli"}, key == "us"
	}
	noEnv := func(string) string { return "" }
	override := func(k string) string {
		return map[string]string{"FLEXPRICE_AUTH_ISSUER": "https://dev.example", "FLEXPRICE_AUTH_CLIENT_ID": "dev"}[k]
	}
	half := func(k string) string { return map[string]string{"FLEXPRICE_AUTH_ISSUER": "https://dev.example"}[k] }

	tests := []struct {
		name, region, baseURL string
		getenv                func(string) string
		wantOK, wantCustom    bool
	}{
		{name: "the region's own address", region: "us", baseURL: "https://us.api.flexprice.io/v1", getenv: noEnv, wantOK: true},
		{name: "trailing slash is the same address", region: "us", baseURL: "https://us.api.flexprice.io/v1/", getenv: noEnv, wantOK: true},
		{name: "custom base URL with a configured region", region: "us", baseURL: "http://x.example/v1", getenv: noEnv, wantCustom: true},
		{name: "custom base URL with the development override", region: "us", baseURL: "http://x.example/v1", getenv: override, wantOK: true},
		{name: "half an override does not count", region: "us", baseURL: "http://x.example/v1", getenv: half, wantCustom: true},
		{name: "no region at all", region: "", baseURL: "http://x.example/v1", getenv: noEnv},
		{name: "region with no client id", region: "in", baseURL: "https://api.cloud.flexprice.io/v1", getenv: noEnv},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, ok, custom := browserRegion(tc.region, tc.baseURL, regions, configured, tc.getenv)
			if ok != tc.wantOK || custom != tc.wantCustom {
				t.Errorf("available, customURL = %v, %v; want %v, %v", ok, custom, tc.wantOK, tc.wantCustom)
			}
		})
	}
}

// A custom --base-url with a configured region must not start browser login:
// its bearer token would go to that address. The key prompt runs instead.
func TestLogin_CustomBaseURLWithRegionNeverStartsBrowserLogin(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	t.Setenv("FLEXPRICE_AUTH_ISSUER", "")
	t.Setenv("FLEXPRICE_AUTH_CLIENT_ID", "")
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")

	var mu sync.Mutex
	var bearer []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := r.Header.Get("Authorization"); h != "" {
			mu.Lock()
			bearer = append(bearer, r.URL.Path+" "+h)
			mu.Unlock()
		}
		if r.Header.Get("x-api-key") != "sk_good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"environments":[{"id":"env_1","name":"Production","type":"production"}]}`))
	}))
	defer srv.Close()
	withStdin(t, "sk_good\n")

	stderr := &lockedBuffer{}
	g := &Globals{Region: "us", BaseURL: srv.URL, UI: ui.New(ui.Options{Err: stderr, StdinTTY: true, Term: "dumb"})}
	browserStarted := false
	deps := defaultBrowserLoginDeps(g)
	deps.openBrowser = func(string) error { browserStarted = true; return nil }
	deps.regionFor = func(key string) (auth.RegionConfig, bool) {
		return auth.RegionConfig{Issuer: srv.URL + "/auth/v1", ClientID: "cli_test"}, key == "us"
	}
	login := buildLoginCommand(g, "test", deps, func() bool { return false })
	login.SetContext(t.Context())

	if err := login.RunE(login, nil); err != nil {
		t.Fatalf("login: %v\n%s", err, stderr.String())
	}
	if browserStarted {
		t.Error("the browser was opened")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(bearer) != 0 {
		t.Errorf("bearer credentials reached the custom address: %v", bearer)
	}
	if !strings.Contains(stderr.String(), "Browser login isn't available with a custom --base-url; paste an API key instead.") {
		t.Errorf("stderr = %q, want the custom base URL notice", stderr.String())
	}
	cfg, err := config.Load(filepath.Join(os.Getenv("HOME"), ".flexprice", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Profiles["default"]; p.IsSession() || p.BaseURL != srv.URL || p.KeyRef == "" {
		t.Errorf("profile = %+v, want an API-key profile for the custom address", p)
	}
}
