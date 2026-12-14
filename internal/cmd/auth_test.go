package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flexprice/cli/internal/auth"
	"github.com/flexprice/cli/internal/client"
	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/exitcode"
	"github.com/flexprice/cli/internal/keyring"
	"github.com/flexprice/cli/internal/session"
	"github.com/flexprice/cli/internal/spec"
	"github.com/flexprice/cli/internal/ui"
)

func envServer(t *testing.T, envType string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "sk_good" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"invalid key"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"environments": []map[string]any{
				{"id": "env_1", "name": "Production", "type": envType},
			},
		})
	}))
}

func TestVerifyKey_AcceptsAWorkingKey(t *testing.T) {
	srv := envServer(t, "development")
	defer srv.Close()

	if err := VerifyKey(t.Context(), srv.URL, "sk_good", "test", false, nil); err != nil {
		t.Fatalf("VerifyKey: %v", err)
	}
}

// A wrong-region key returns 401, identical to an invalid key. The message must
// disambiguate. Design doc §6.
func TestVerifyKey_RejectionMentionsRegion(t *testing.T) {
	srv := envServer(t, "production")
	defer srv.Close()

	err := VerifyKey(t.Context(), srv.URL, "sk_wrong", "test", false, nil)
	if err == nil {
		t.Fatal("want an error for a rejected key")
	}
	if got := err.Error(); !strings.Contains(got, "region") {
		t.Errorf("error = %q, want it to mention region", got)
	}
}

// A rejection must stay a *client.APIError under wrapping so main.go's
// errors.As exits with exitcode.Auth, not the generic fallback.
func TestVerifyKey_RejectionPreservesAPIErrorType(t *testing.T) {
	srv := envServer(t, "production")
	defer srv.Close()

	err := VerifyKey(t.Context(), srv.URL, "sk_wrong", "test", false, nil)
	if err == nil {
		t.Fatal("want an error for a rejected key")
	}
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("errors.As(err, &apiErr) = false, want the *client.APIError to survive wrapping; err = %v", err)
	}
	if got := apiErr.ExitCode(); got != exitcode.Auth {
		t.Errorf("ExitCode() = %d, want exitcode.Auth (%d)", got, exitcode.Auth)
	}
}

// VerifyKey's own client.New must thread through debug settings, or
// `flexprice login --debug` silently produces no output.
func TestVerifyKey_DebugWritesRequestOutput(t *testing.T) {
	srv := envServer(t, "development")
	defer srv.Close()

	var buf bytes.Buffer
	if err := VerifyKey(t.Context(), srv.URL, "sk_good", "test", true, &buf); err != nil {
		t.Fatalf("VerifyKey: %v", err)
	}
	if buf.Len() == 0 {
		t.Error("debug=true produced no debug output")
	}

	buf.Reset()
	if err := VerifyKey(t.Context(), srv.URL, "sk_good", "test", false, &buf); err != nil {
		t.Fatalf("VerifyKey: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("debug=false wrote %d bytes, want none", buf.Len())
	}
}

func TestMaskKey_ShowsOnlyAPrefix(t *testing.T) {
	got := MaskKey("sk_live_abcdefghijklmnop")
	if got == "sk_live_abcdefghijklmnop" {
		t.Fatal("key was not masked")
	}
	if len(got) > 20 {
		t.Errorf("mask = %q, too revealing", got)
	}
}

// Guards the rotation display, which calls MaskKey on a key possibly shorter
// than its 8-byte prefix.
func TestMaskKey_ShortKeyDoesNotPanic(t *testing.T) {
	for _, key := range []string{"", "a", "1234567", "12345678"} {
		got := MaskKey(key)
		if got == "" {
			t.Errorf("MaskKey(%q) = %q, want a non-empty placeholder", key, got)
		}
	}
}

// huh.Select must never run when stdin is not a real terminal, or every
// scripted and CI invocation breaks.
func TestPromptRegion_NoTTYFallsBackToExactPriorBehavior(t *testing.T) {
	regions := []spec.Region{
		{Key: "us", BaseURL: "https://us.api.flexprice.io/v1"},
		{Key: "in", BaseURL: "https://api.cloud.flexprice.io/v1"},
	}
	// TTY state is injected rather than probed, asserting the behaviour directly.
	g := &Globals{UI: ui.New(ui.Options{StderrTTY: true, StdinTTY: false, Term: "dumb"})}
	_, err := promptRegion(g, regions)
	if err == nil {
		t.Fatal("want an error when stdin is not a terminal")
	}
	if !strings.Contains(err.Error(), "--region") {
		t.Errorf("error = %q, want it to name --region as the alternative", err.Error())
	}
}

func TestChooseLoginMode(t *testing.T) {
	tests := []struct {
		name                                 string
		apiKeyFlag                           string
		interactive, browserAvailable, inSSH bool
		want                                 loginMode
		wantErr                              string
	}{
		{name: "dash prompts even without a terminal", apiKeyFlag: "-", want: loginWithKeyPrompt},
		{name: "dash prompts over SSH", apiKeyFlag: "-", interactive: true, browserAvailable: true, inSSH: true, want: loginWithKeyPrompt},
		{name: "key flag", apiKeyFlag: "sk", want: loginWithKeyFlag},
		{name: "key flag beats the browser", apiKeyFlag: "sk", interactive: true, browserAvailable: true, want: loginWithKeyFlag},
		{name: "no terminal", browserAvailable: true, wantErr: errNoTerminal},
		{name: "no terminal beats SSH", inSSH: true, wantErr: errNoTerminal},
		{name: "SSH", interactive: true, browserAvailable: true, inSSH: true, wantErr: errSSH},
		{name: "SSH with no browser login falls back to the prompt", interactive: true, inSSH: true, want: loginWithKeyFallback},
		{name: "no client id falls back to the prompt", interactive: true, want: loginWithKeyFallback},
		{name: "browser", interactive: true, browserAvailable: true, want: loginWithBrowser},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := chooseLoginMode(tc.apiKeyFlag, tc.interactive, tc.browserAvailable, tc.inSSH)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("err = %v, want %q", err, tc.wantErr)
				}
				var ee *exitcode.Error
				if !errors.As(err, &ee) || ee.Code != exitcode.Usage {
					t.Errorf("err = %#v, want exit code Usage", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("mode = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestLoginCopy(t *testing.T) {
	for got, want := range map[string]string{
		errNoTerminal:     "browser login needs a terminal; pass --api-key <key>, or skip login and set FLEXPRICE_API_KEY with --region",
		errSSH:            "browser login needs a browser on this machine; use flexprice login --api-key <key>, or --api-key - to type it",
		msgNoBrowserLogin: "Browser login isn't available for region %q yet; paste an API key instead.",
	} {
		if got != want {
			t.Errorf("copy = %q, want %q", got, want)
		}
	}
}

func TestResolveLoginRegion_ReturnsPromptedKey(t *testing.T) {
	regions := []spec.Region{
		{Key: "us", BaseURL: "https://us.example/v1"},
		{Key: "in", BaseURL: "https://in.example/v1"},
	}
	prompt := func([]spec.Region) (string, error) { return "in", nil }

	key, base, err := resolveLoginRegion(&Globals{}, regions, prompt)
	if err != nil {
		t.Fatal(err)
	}
	if key != "in" || base != "https://in.example/v1" {
		t.Errorf("got (%q, %q), want (in, https://in.example/v1)", key, base)
	}
}

func TestResolveLoginRegion_FlagRegionSkipsPrompt(t *testing.T) {
	regions := []spec.Region{{Key: "us", BaseURL: "https://us.example/v1"}}
	prompt := func([]spec.Region) (string, error) { t.Fatal("prompt must not run"); return "", nil }

	key, base, err := resolveLoginRegion(&Globals{Region: "us"}, regions, prompt)
	if err != nil || key != "us" || base != "https://us.example/v1" {
		t.Errorf("got (%q, %q, %v)", key, base, err)
	}
}

func TestResolveLoginRegion_UnknownRegion(t *testing.T) {
	prompt := func([]spec.Region) (string, error) { return "", nil }
	_, _, err := resolveLoginRegion(&Globals{Region: "mars"}, nil, prompt)
	if err == nil || !strings.Contains(err.Error(), `unknown region "mars"`) {
		t.Errorf("err = %v, want unknown region", err)
	}
}

func TestResolveLoginRegion_BaseURLKeepsTheRegionFlag(t *testing.T) {
	prompt := func([]spec.Region) (string, error) { t.Fatal("prompt must not run"); return "", nil }

	key, base, err := resolveLoginRegion(&Globals{Region: "in", BaseURL: "http://localhost:8080/v1"}, nil, prompt)
	if err != nil || key != "in" || base != "http://localhost:8080/v1" {
		t.Errorf("got (%q, %q, %v)", key, base, err)
	}
}

func loadTestConfig(t *testing.T, home string) *config.Config {
	t.Helper()
	cfg, err := config.Load(filepath.Join(home, ".flexprice", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The region picked at the prompt reaches the profile even though --region
// (g.Region) was never set.
func TestLoginWithKey_SavesPromptedRegion(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	srv := envServer(t, "development")
	defer srv.Close()

	var errOut bytes.Buffer
	g := &Globals{UI: ui.New(ui.Options{Err: &errOut, Term: "dumb"})}
	if err := loginWithKey(t.Context(), g, "test", "sk_good", "in", srv.URL, "", ""); err != nil {
		t.Fatalf("loginWithKey: %v", err)
	}
	if p := loadTestConfig(t, home).Profiles["default"]; p.Region != "in" || p.BaseURL != srv.URL {
		t.Errorf("profile = %+v, want region in", p)
	}
	if want := `✓ Verified: stored as profile "default" in `; !strings.Contains(errOut.String(), want) {
		t.Errorf("output:\n%s\nwant %q", errOut.String(), want)
	}
}

// Replacing a session with a key ends the session, leaves no token entry
// behind, and never shows any part of a token, not even masked.
func TestLoginWithKey_ReplacingASessionEndsIt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	srv := envServer(t, "development")
	defer srv.Close()
	oauth := newOAuthServer(t, "unused")
	path := filepath.Join(home, ".flexprice", "config.toml")
	if err := config.Save(path, &config.Config{DefaultProfile: "default", Profiles: map[string]config.Profile{
		"default": {
			Region: "us", BaseURL: srv.URL, Label: "old", Auth: "session",
			Issuer: oauth.URL + "/auth/v1", ClientID: "cid", UserEmail: "you@example.com",
			EnvironmentID: "env_1", EnvironmentName: "Production", EnvironmentType: "production",
		},
	}}); err != nil {
		t.Fatal(err)
	}
	store, _, err := keyring.Open()
	if err != nil {
		t.Fatal(err)
	}
	old := session.Tokens{AccessToken: "old-access-0123456789", RefreshToken: "refresh-0123456789", ExpiresAt: time.Now().Add(time.Hour)}
	if err := session.Save(store, "default", old); err != nil {
		t.Fatal(err)
	}

	var errOut bytes.Buffer
	g := &Globals{UI: ui.New(ui.Options{Err: &errOut, Term: "dumb"})}
	if err := loginWithKey(t.Context(), g, "test", "sk_good", "us", srv.URL, "", ""); err != nil {
		t.Fatalf("loginWithKey: %v", err)
	}

	if got := oauth.endedSessions(); len(got) != 1 || got[0] != old.AccessToken {
		t.Errorf("ended sessions = %v, want the replaced one", got)
	}
	for _, entry := range []string{"default.refresh", "default.access"} {
		if _, err := store.Get(entry); !errors.Is(err, keyring.ErrNotFound) {
			t.Errorf("%s: err = %v, want it deleted", entry, err)
		}
	}
	if key, err := store.Get("default"); err != nil || key != "sk_good" {
		t.Errorf("stored key = %q, %v; want sk_good", key, err)
	}
	want := config.Profile{Region: "us", BaseURL: srv.URL, KeyRef: "keyring:default"}
	if p := loadTestConfig(t, home).Profiles["default"]; p != want {
		t.Errorf("profile = %+v\nwant      %+v", p, want)
	}

	out := errOut.String()
	if !strings.Contains(out, `Replacing browser session for profile "default"`+"\n") {
		t.Errorf("output missing the replace notice:\n%s", out)
	}
	for _, secret := range []string{"refresh-", "old-access", "0123456789", MaskKey(old.RefreshToken), MaskKey(old.AccessToken), "Replacing key"} {
		if strings.Contains(out, secret) {
			t.Errorf("output contains %q:\n%s", secret, out)
		}
	}
}

// The session is still replaced when it can't be ended at the server.
func TestLoginWithKey_ReplacingASessionIgnoresLogoutFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	srv := envServer(t, "development")
	defer srv.Close()
	path := filepath.Join(home, ".flexprice", "config.toml")
	if err := config.Save(path, &config.Config{DefaultProfile: "default", Profiles: map[string]config.Profile{
		"default": {Region: "us", BaseURL: srv.URL, Auth: "session", Issuer: "http://127.0.0.1:1/auth/v1", ClientID: "cid"},
	}}); err != nil {
		t.Fatal(err)
	}
	store, _, err := keyring.Open()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Save(store, "default", session.Tokens{AccessToken: "a", RefreshToken: "r", ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}

	g := &Globals{UI: ui.New(ui.Options{Term: "dumb"})}
	if err := loginWithKey(t.Context(), g, "test", "sk_good", "us", srv.URL, "", ""); err != nil {
		t.Fatalf("loginWithKey: %v", err)
	}
	for _, entry := range []string{"default.refresh", "default.access"} {
		if _, err := store.Get(entry); !errors.Is(err, keyring.ErrNotFound) {
			t.Errorf("%s: err = %v, want it deleted", entry, err)
		}
	}
	if p := loadTestConfig(t, home).Profiles["default"]; p.IsSession() {
		t.Errorf("profile = %+v, want an API-key profile", p)
	}
}

func TestLoginWithKey_ReplacingAKeyShowsItMasked(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	srv := envServer(t, "development")
	defer srv.Close()
	g := &Globals{UI: ui.New(ui.Options{Term: "dumb"})}
	if err := loginWithKey(t.Context(), g, "test", "sk_good", "us", srv.URL, "", ""); err != nil {
		t.Fatal(err)
	}

	var errOut bytes.Buffer
	g.UI = ui.New(ui.Options{Err: &errOut, Term: "dumb"})
	if err := loginWithKey(t.Context(), g, "test", "sk_good", "us", srv.URL, "", ""); err != nil {
		t.Fatal(err)
	}
	if want := `Replacing key ` + MaskKey("sk_good") + ` with ` + MaskKey("sk_good") + ` for profile "default"`; !strings.Contains(errOut.String(), want) {
		t.Errorf("output:\n%s\nwant %q", errOut.String(), want)
	}
	if strings.Contains(errOut.String(), "browser session") {
		t.Errorf("a key profile was described as a session:\n%s", errOut.String())
	}
}

func TestSaveKeyProfile_FailedReplaceKeepsTheOldCredentials(t *testing.T) {
	cases := []struct {
		name    string
		session bool
		fail    func(h *browserHarness)
		want    string
	}{
		{name: "session, key write", session: true, fail: func(h *browserHarness) { h.store.failSet["us"] = errors.New("keychain locked") }, want: "keychain locked"},
		{name: "session, config save", session: true, fail: func(h *browserHarness) { h.cfgPath = unwritableConfigPath(h.t) }, want: "create config directory"},
		{name: "key, config save", fail: func(h *browserHarness) { h.cfgPath = unwritableConfigPath(h.t) }, want: "create config directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newBrowserHarness(t, plainAccess)
			if tc.session {
				h.seedProfile("us", h.oldSessionProfile("you@example.com"), "us")
				_ = session.Save(h.store, "us", oldSessionTok)
			} else {
				h.seedProfile("us", config.Profile{Region: "us", BaseURL: h.in.baseURL, KeyRef: "keyring:us"}, "us")
				_ = h.store.Set("us", "sk_old_0123456789")
			}
			cfgPath := h.cfgPath
			cfgBefore, before := readFile(t, cfgPath), h.entries()
			tc.fail(h)

			err := saveKeyProfile(t.Context(), h.g, "test", h.store, h.cfgPath, h.cfg,
				keyLogin{apiKey: "sk_good", regionKey: "us", baseURL: h.in.baseURL, name: "us"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
			if got := h.entries(); !maps.Equal(got, before) {
				t.Errorf("store = %v, want the old credentials: %v", got, before)
			}
			if got := readFile(t, cfgPath); got != cfgBefore {
				t.Errorf("config file changed:\n%s", got)
			}
			if n := len(h.oauth.endedSessions()); n != 0 {
				t.Errorf("sessions ended = %d, want none", n)
			}
			if tc.session {
				if stored, err := session.Load(h.store, "us"); err != nil || stored != oldSessionTok {
					t.Errorf("stored = %+v, %v; want the old session usable", stored, err)
				}
			}
		})
	}
}

// The key and profile are saved and the result printed before the replaced
// session is ended.
func TestSaveKeyProfile_EndsTheReplacedSessionLast(t *testing.T) {
	h := newBrowserHarness(t, plainAccess)
	h.seedProfile("us", h.oldSessionProfile("you@example.com"), "us")
	_ = session.Save(h.store, "us", oldSessionTok)
	var atLogout map[string]string
	var cfgAtLogout, outAtLogout string
	h.oauth.onLogout = func() {
		atLogout = h.entries()
		cfgAtLogout = readFile(t, h.cfgPath)
		outAtLogout = h.stderr.String()
	}
	cfgAtSessionDelete := "(never deleted)"
	h.store.onDelete = func(name string) {
		if name == "us.refresh" {
			cfgAtSessionDelete = readFile(t, h.cfgPath)
		}
	}

	err := saveKeyProfile(t.Context(), h.g, "test", h.store, h.cfgPath, h.cfg,
		keyLogin{apiKey: "sk_good", regionKey: "us", baseURL: h.in.baseURL, name: "us"})
	if err != nil {
		t.Fatalf("saveKeyProfile: %v", err)
	}
	if !strings.Contains(cfgAtSessionDelete, `key_ref = "keyring:us"`) {
		t.Errorf("the session was deleted before the key profile was saved; config then:\n%s", cfgAtSessionDelete)
	}
	if got := h.oauth.endedSessions(); len(got) != 1 || got[0] != oldSessionTok.AccessToken {
		t.Fatalf("ended sessions = %v, want the old one", got)
	}
	if want := map[string]string{"us": "sk_good"}; !maps.Equal(atLogout, want) {
		t.Errorf("store at logout = %v, want %v", atLogout, want)
	}
	if strings.Contains(cfgAtLogout, "auth") || !strings.Contains(cfgAtLogout, `key_ref = "keyring:us"`) {
		t.Errorf("config at logout:\n%s", cfgAtLogout)
	}
	if !strings.HasPrefix(outAtLogout, `Replacing browser session for profile "us"`+"\n") ||
		!strings.Contains(outAtLogout, `Verified: stored as profile "us" in fake`) {
		t.Errorf("output at logout:\n%s", outAtLogout)
	}
}

func TestLogin_DashWithNoInputOnATerminalIsRefused(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	g := &Globals{APIKey: "-", NoInput: true, Region: "us", BaseURL: "http://127.0.0.1:1", UI: ui.New(ui.Options{NoInput: true, Term: "dumb"})}
	login := buildLoginCommand(g, "test", defaultBrowserLoginDeps(g), func() bool { return true })
	login.SetContext(t.Context())

	err := login.RunE(login, nil)
	want := "--api-key - needs the key on stdin when --no-input is set; pipe it in or pass --api-key <key>"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	var ee *exitcode.Error
	if !errors.As(err, &ee) || ee.Code != exitcode.Usage {
		t.Errorf("err = %#v, want exit code Usage", err)
	}
}

// withStdin points os.Stdin at a file holding content, as a pipe would.
func withStdin(t *testing.T, content string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdin")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	stdin := os.Stdin
	os.Stdin = f
	t.Cleanup(func() {
		os.Stdin = stdin
		_ = f.Close()
	})
}

func TestLogin_DashReadsTheKeyFromPipedStdin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	srv := envServer(t, "development")
	defer srv.Close()
	withStdin(t, "  sk_good \nignored\n")

	root := NewRootCommand("test")
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"--quiet", "--no-input", "login", "--api-key", "-", "--region", "us", "--base-url", srv.URL})
	if err := root.Execute(); err != nil {
		t.Fatalf("login: %v", err)
	}

	store, _, err := keyring.Open()
	if err != nil {
		t.Fatal(err)
	}
	if key, err := store.Get("default"); err != nil || key != "sk_good" {
		t.Errorf("stored key = %q, %v; want sk_good", key, err)
	}
	if p := loadTestConfig(t, home).Profiles["default"]; p.Region != "us" {
		t.Errorf("profile = %+v, want region us", p)
	}
}

func TestLogin_DashWithEmptyStdinHasNoKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	withStdin(t, "\n")

	g := &Globals{APIKey: "-", Region: "us", BaseURL: "http://127.0.0.1:1", UI: ui.New(ui.Options{Term: "dumb"})}
	login := newLoginCommand(g, "test")
	login.SetContext(t.Context())
	if err := login.RunE(login, nil); err == nil || err.Error() != "no API key provided" {
		t.Fatalf("err = %v, want no API key provided", err)
	}
}

// withoutTerminal points os.Stdin and os.Stderr at the null device, so the
// key prompt reads nothing instead of waiting on a real terminal.
func withoutTerminal(t *testing.T) {
	t.Helper()
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	stdin, stderr := os.Stdin, os.Stderr
	os.Stdin, os.Stderr = null, null
	t.Cleanup(func() {
		os.Stdin, os.Stderr = stdin, stderr
		_ = null.Close()
	})
}

// interactiveLogin runs login as if in a terminal, with no browser-login
// override and the given SSH_CONNECTION. browserLogin says whether the
// region's sign-in table offers browser login, whatever the real table holds.
func interactiveLogin(t *testing.T, g *Globals, sshConnection string, browserLogin bool) (string, error) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLEXPRICE_AUTH_ISSUER", "")
	t.Setenv("FLEXPRICE_AUTH_CLIENT_ID", "")
	t.Setenv("SSH_CONNECTION", sshConnection)
	t.Setenv("SSH_TTY", "")
	withoutTerminal(t)
	var errOut bytes.Buffer
	g.UI = ui.New(ui.Options{Err: &errOut, StdinTTY: true, Term: "dumb"})
	deps := defaultBrowserLoginDeps(g)
	deps.openBrowser = func(string) error {
		t.Error("the browser was opened")
		return nil
	}
	deps.regionFor = func(string) (auth.RegionConfig, bool) {
		return auth.RegionConfig{Issuer: "https://issuer.example/auth/v1", ClientID: "cli_test"}, browserLogin
	}
	login := buildLoginCommand(g, "test", deps, func() bool { return false })
	login.SetContext(t.Context())
	err := login.RunE(login, nil)
	return errOut.String(), err
}

func TestLogin_NoBrowserLoginFallsBackToTheKeyPrompt(t *testing.T) {
	out, err := interactiveLogin(t, &Globals{Region: "xx", BaseURL: "http://127.0.0.1:1"}, "", false)
	if err == nil || err.Error() != "no API key provided" {
		t.Fatalf("err = %v, want the key prompt to read nothing", err)
	}
	if want := `Browser login isn't available for region "xx" yet; paste an API key instead.` + "\n"; out != want {
		t.Errorf("stderr = %q, want %q", out, want)
	}
}

func TestLogin_SSHRefusesBrowserLogin(t *testing.T) {
	_, err := interactiveLogin(t, &Globals{Region: "us"}, "10.0.0.1 22 10.0.0.2 5000", true)
	if err == nil || err.Error() != errSSH {
		t.Fatalf("err = %v, want %q", err, errSSH)
	}
}

// Over SSH (VS Code Remote, a dev VM), a region without browser login still
// gets the key prompt: there is no browser login to refuse.
func TestLogin_SSHWithoutBrowserLoginReachesTheKeyPrompt(t *testing.T) {
	out, err := interactiveLogin(t, &Globals{Region: "us"}, "10.0.0.1 22 10.0.0.2 5000", false)
	if err == nil || err.Error() != "no API key provided" {
		t.Fatalf("err = %v, want the key prompt to read nothing", err)
	}
	if want := `Browser login isn't available for region "us" yet; paste an API key instead.` + "\n"; out != want {
		t.Errorf("stderr = %q, want %q", out, want)
	}
}

func TestLogin_NoInputWithRegionNamesAPIKey(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	err := runRoot("login", "--no-input", "--region", "us")
	if err == nil || err.Error() != errNoTerminal {
		t.Fatalf("err = %v, want %q", err, errNoTerminal)
	}
	var ee *exitcode.Error
	if !errors.As(err, &ee) || ee.Code != exitcode.Usage {
		t.Errorf("err = %#v, want exit code Usage", err)
	}
}

// An unusable session can't be ended, but its leftover entries still go.
func TestSaveKeyProfile_ReplacingAnIncompleteSessionLeavesNoSessionEntry(t *testing.T) {
	h := newBrowserHarness(t, plainAccess)
	h.seedProfile("us", h.oldSessionProfile("you@example.com"), "us")
	_ = h.store.Set("us.refresh", "old-refresh")
	_ = h.store.Set("us.access", "not json")

	err := saveKeyProfile(t.Context(), h.g, "test", h.store, h.cfgPath, h.cfg,
		keyLogin{apiKey: "sk_good", regionKey: "us", baseURL: h.in.baseURL, name: "us"})
	if err != nil {
		t.Fatalf("saveKeyProfile: %v", err)
	}
	if want := map[string]string{"us": "sk_good"}; !maps.Equal(h.entries(), want) {
		t.Errorf("store = %v, want %v", h.entries(), want)
	}
	if n := len(h.oauth.endedSessions()); n != 0 {
		t.Errorf("sessions ended = %d, want none", n)
	}
	if strings.Contains(h.stderr.String(), "old-refresh") || strings.Contains(h.stderr.String(), "not json") {
		t.Errorf("output shows stored values:\n%s", h.stderr.String())
	}
}
