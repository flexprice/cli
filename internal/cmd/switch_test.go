package cmd

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/exitcode"
	"github.com/flexprice/cli/internal/keyring"
	"github.com/flexprice/cli/internal/session"
	"github.com/flexprice/cli/internal/ui"
)

// sessionFixture is a signed-in profile "us" against fake servers, with the
// tokens in a file-backed keychain under a temporary HOME.
type sessionFixture struct {
	t      *testing.T
	api    *envAPI
	oauth  *oauthServer
	store  config.Store
	cfgDir string
	out    *lockedBuffer
	errOut *lockedBuffer
	g      *Globals
}

func newSessionFixture(t *testing.T, envs ...environment) *sessionFixture {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("FLEXPRICE_KEY_BACKEND", "file")
	t.Setenv("FLEXPRICE_API_KEY", "")
	f := &sessionFixture{
		t:      t,
		api:    newEnvAPI(t, envs...),
		oauth:  newOAuthServer(t, "renewed-access"),
		out:    &lockedBuffer{},
		errOut: &lockedBuffer{},
	}
	store, _, err := keyring.Open()
	if err != nil {
		t.Fatal(err)
	}
	f.store = store
	f.cfgDir = filepath.Join(home, ".flexprice")
	f.g = &Globals{UI: ui.New(ui.Options{Out: f.out, Err: f.errOut, StdinTTY: true, Term: "dumb"})}
	f.writeConfig("us", map[string]config.Profile{"us": f.sessionProfile()})
	tok := session.Tokens{AccessToken: "access-secret", RefreshToken: "refresh-secret", ExpiresAt: time.Now().Add(time.Hour)}
	if err := session.Save(store, "us", tok); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *sessionFixture) sessionProfile() config.Profile {
	return config.Profile{
		Region: "us", BaseURL: f.api.URL + "/v1", Auth: "session",
		Issuer: f.oauth.URL + "/auth/v1", ClientID: "cid", UserEmail: "you@example.com",
		EnvironmentID: "env_1", EnvironmentName: "Production", EnvironmentType: "production",
	}
}

func (f *sessionFixture) writeConfig(def string, profiles map[string]config.Profile) {
	f.t.Helper()
	if err := config.Save(filepath.Join(f.cfgDir, "config.toml"), &config.Config{DefaultProfile: def, Profiles: profiles}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *sessionFixture) config() *config.Config {
	f.t.Helper()
	cfg, err := config.Load(filepath.Join(f.cfgDir, "config.toml"))
	if err != nil {
		f.t.Fatal(err)
	}
	return cfg
}

func (f *sessionFixture) requests() []http.Header {
	f.api.mu.Lock()
	defer f.api.mu.Unlock()
	return append([]http.Header(nil), f.api.headers...)
}

func exitCodeOf(err error) int {
	var coded *exitcode.Error
	if errors.As(err, &coded) {
		return coded.Code
	}
	return -1
}

func noPicker(t *testing.T) func([]ui.Option) (string, error) {
	return func([]ui.Option) (string, error) {
		t.Error("environment picker shown")
		return "", errors.New("unexpected picker")
	}
}

func runSwitch(f *sessionFixture, pick func([]ui.Option) (string, error), args ...string) error {
	c := buildSwitchCommand(f.g, "test", pick)
	c.SetArgs(args)
	c.SetOut(&strings.Builder{})
	c.SetErr(&strings.Builder{})
	return c.ExecuteContext(f.t.Context())
}

func TestSwitch_ByNameIgnoresCaseAndSavesTheProfile(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)

	if err := runSwitch(f, noPicker(t), "sAnDbOx"); err != nil {
		t.Fatalf("switch: %v", err)
	}
	p := f.config().Profiles["us"]
	if p.EnvironmentID != "env_2" || p.EnvironmentName != "Sandbox" || p.EnvironmentType != "development" {
		t.Errorf("profile environment = %+v", p)
	}
	if want := "Now using Sandbox\n"; !strings.Contains(f.errOut.String(), want) {
		t.Errorf("output %q does not contain %q", f.errOut.String(), want)
	}
	reqs := f.requests()
	if len(reqs) != 1 {
		t.Fatalf("API requests = %d, want 1", len(reqs))
	}
	if reqs[0].Get("X-Environment-ID") != "" {
		t.Errorf("listing sent X-Environment-ID %q", reqs[0].Get("X-Environment-ID"))
	}
	if reqs[0].Get("Authorization") != "Bearer access-secret" {
		t.Errorf("Authorization = %q", reqs[0].Get("Authorization"))
	}
}

func TestSwitch_ByIDMatchesExactly(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)

	if err := runSwitch(f, noPicker(t), "env_2"); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if got := f.config().Profiles["us"].EnvironmentID; got != "env_2" {
		t.Errorf("environment_id = %q", got)
	}

	f = newSessionFixture(t, production, sandbox)
	err := runSwitch(f, noPicker(t), "ENV_2")
	if err == nil || !strings.Contains(err.Error(), `environment "ENV_2" not found`) {
		t.Fatalf("a differently cased id: err = %v, want not found", err)
	}
}

func TestSwitch_UnknownListsTheNames(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	before := f.config().Profiles["us"]

	err := runSwitch(f, noPicker(t), "staging")
	want := `environment "staging" not found; available: Production, Sandbox`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if got := f.config().Profiles["us"]; got != before {
		t.Errorf("profile changed to %+v", got)
	}
}

func TestSwitch_AmbiguousNameListsTheIDs(t *testing.T) {
	f := newSessionFixture(t,
		environment{ID: "env_3", Name: "Staging", Type: "development"},
		environment{ID: "env_4", Name: "staging", Type: "production"},
		production)

	err := runSwitch(f, noPicker(t), "STAGING")
	want := `"STAGING" matches more than one environment; use its id: env_3, env_4`
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if got := f.config().Profiles["us"].EnvironmentID; got != "env_1" {
		t.Errorf("environment_id = %q, want it unchanged", got)
	}

	if err := runSwitch(f, noPicker(t), "env_4"); err != nil {
		t.Fatalf("switch by id: %v", err)
	}
	if got := f.config().Profiles["us"].EnvironmentID; got != "env_4" {
		t.Errorf("environment_id = %q", got)
	}
}

func TestSwitch_PickerShowsNameTypeAndCurrent(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	var got []ui.Option
	pick := func(opts []ui.Option) (string, error) {
		got = opts
		return "env_2", nil
	}

	if err := runSwitch(f, pick); err != nil {
		t.Fatalf("switch: %v", err)
	}
	want := []ui.Option{
		{Label: "Production (production) (current)", Value: "env_1"},
		{Label: "Sandbox (development)", Value: "env_2"},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("options = %+v, want %+v", got, want)
	}
	if id := f.config().Profiles["us"].EnvironmentID; id != "env_2" {
		t.Errorf("environment_id = %q", id)
	}
	if f.config().DefaultProfile != "us" {
		t.Error("default profile changed")
	}
}

func TestSwitch_PickerErrorLeavesTheProfile(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	before := f.config().Profiles["us"]
	boom := errors.New("cancelled")

	err := runSwitch(f, func([]ui.Option) (string, error) { return "", boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := f.config().Profiles["us"]; got != before {
		t.Errorf("profile changed to %+v", got)
	}
}

// The picker waits on the user. A profile another command saved meanwhile is
// kept, and the choice is still applied.
func TestSwitch_KeepsAProfileSavedWhileChoosing(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	pick := func([]ui.Option) (string, error) {
		cfg := f.config()
		cfg.Profiles["added"] = config.Profile{Region: "in", BaseURL: "https://in.example/v1", Label: "meanwhile", KeyRef: "keyring:added"}
		f.writeConfig(cfg.DefaultProfile, cfg.Profiles)
		return "env_2", nil
	}

	if err := runSwitch(f, pick); err != nil {
		t.Fatalf("switch: %v", err)
	}
	cfg := f.config()
	if p := cfg.Profiles["added"]; p.Label != "meanwhile" {
		t.Errorf("profile saved while choosing = %+v, want it kept", p)
	}
	if p := cfg.Profiles["us"]; p.EnvironmentID != "env_2" || p.EnvironmentName != "Sandbox" || !p.IsSession() {
		t.Errorf("profile us = %+v, want the chosen environment", p)
	}
}

// A profile removed while choosing is not brought back as a stub.
func TestSwitch_ProfileRemovedWhileChoosingIsNotRecreated(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	pick := func([]ui.Option) (string, error) {
		f.writeConfig("other", map[string]config.Profile{"other": {Region: "in", KeyRef: "keyring:other"}})
		return "env_2", nil
	}

	err := runSwitch(f, pick)
	if err == nil || err.Error() != `profile "us" was removed or changed by another command; nothing was saved` {
		t.Fatalf("err = %v", err)
	}
	if _, ok := f.config().Profiles["us"]; ok {
		t.Error("profile us was recreated")
	}
}

func TestSwitch_NoTerminalNoArgumentIsAUsageError(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	f.g.UI = ui.New(ui.Options{Out: f.out, Err: f.errOut, StdinTTY: false, Term: "dumb"})

	err := runSwitch(f, noPicker(t))
	if err == nil || err.Error() != "pass an environment: flexprice switch <name or id>" {
		t.Fatalf("err = %v", err)
	}
	if exitCodeOf(err) != exitcode.Usage {
		t.Errorf("exit code = %d, want %d", exitCodeOf(err), exitcode.Usage)
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("API requests = %d, want none", n)
	}

	// An argument needs no terminal.
	if err := runSwitch(f, noPicker(t), "Sandbox"); err != nil {
		t.Fatalf("switch with an argument and no terminal: %v", err)
	}
}

func TestSwitch_APIKeyProfileIsRefusedBeforeAnyRequest(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	f.writeConfig("key", map[string]config.Profile{
		"key": {Region: "us", BaseURL: f.api.URL + "/v1", KeyRef: "keyring:key"},
	})
	if err := f.store.Set("key", "sk_live"); err != nil {
		t.Fatal(err)
	}

	err := runSwitch(f, noPicker(t), "Sandbox")
	want := "this profile uses an API key, which belongs to one environment; run flexprice login to sign in with your browser, or flexprice config use <profile>"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
	if n := len(f.requests()); n != 0 {
		t.Errorf("API requests = %d, want none", n)
	}
}

// A key from the flag or the environment overrides a session profile; switch
// names the override rather than calling the profile a key profile.
func TestSwitch_KeyOverridingASessionIsNamed(t *testing.T) {
	for _, from := range []string{"--api-key", "FLEXPRICE_API_KEY"} {
		t.Run(from, func(t *testing.T) {
			f := newSessionFixture(t, production, sandbox)
			before := f.config().Profiles["us"]
			if from == "--api-key" {
				f.g.APIKey = "sk_flag"
			} else {
				t.Setenv("FLEXPRICE_API_KEY", "sk_env")
			}

			err := runSwitch(f, noPicker(t), "Sandbox")
			want := "a key from --api-key or FLEXPRICE_API_KEY is overriding this profile's session; unset it to use flexprice switch"
			if err == nil || err.Error() != want {
				t.Fatalf("err = %v, want %q", err, want)
			}
			if n := len(f.requests()); n != 0 {
				t.Errorf("API requests = %d, want none", n)
			}
			if got := f.config().Profiles["us"]; got != before {
				t.Errorf("profile changed to %+v", got)
			}
		})
	}
}

func TestSwitch_NoEnvironments(t *testing.T) {
	f := newSessionFixture(t)

	err := runSwitch(f, noPicker(t), "Sandbox")
	if err == nil || !strings.Contains(err.Error(), "no environments") {
		t.Fatalf("err = %v", err)
	}
}

// The next command after a switch is scoped to the new environment.
func TestSwitch_NextRequestCarriesTheNewEnvironment(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	if err := runSwitch(f, noPicker(t), "Sandbox"); err != nil {
		t.Fatalf("switch: %v", err)
	}

	if err := runRoot("get", "/environments"); err != nil {
		t.Fatalf("get: %v", err)
	}
	reqs := f.requests()
	if len(reqs) != 2 {
		t.Fatalf("API requests = %d, want 2", len(reqs))
	}
	if got := reqs[1].Get("X-Environment-ID"); got != "env_2" {
		t.Errorf("X-Environment-ID after the switch = %q, want env_2", got)
	}
}

func TestSwitch_RegisteredInTheSetupGroup(t *testing.T) {
	root := NewRootCommand("test")
	c, _, err := root.Find([]string{"switch"})
	if err != nil || c.Name() != "switch" {
		t.Fatalf("Find: %v, %v", c, err)
	}
	if c.GroupID != groupSetup {
		t.Errorf("group = %q, want %q", c.GroupID, groupSetup)
	}
}

func TestSwitch_UnauthorizedListingEndsTheSession(t *testing.T) {
	f := newSessionFixture(t, production)
	f.api.status = http.StatusUnauthorized

	err := runSwitch(f, noPicker(t), "Production")
	if err == nil || !strings.Contains(err.Error(), "your session has ended; run: flexprice login") {
		t.Fatalf("err = %v", err)
	}
}

// Another login can replace the profile while the picker is open. An
// environment chosen from one account's list must not be written onto
// another session.
func TestSwitch_ProfileReplacedByAnotherSessionWhileChoosingIsRefused(t *testing.T) {
	tests := []struct {
		name   string
		change func(p *config.Profile)
	}{
		{"another account", func(p *config.Profile) { p.UserEmail = "someone-else@example.com" }},
		{"another sign-in server", func(p *config.Profile) { p.Issuer = "https://other.example/auth/v1" }},
		{"another app", func(p *config.Profile) { p.ClientID = "other-cid" }},
		{"another API address", func(p *config.Profile) { p.BaseURL = "https://other.example/v1" }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newSessionFixture(t, production, sandbox)
			var replaced config.Profile
			pick := func([]ui.Option) (string, error) {
				replaced = f.sessionProfile()
				tc.change(&replaced)
				replaced.EnvironmentID, replaced.EnvironmentName = "env_9", "Theirs"
				f.writeConfig("us", map[string]config.Profile{"us": replaced})
				return "env_2", nil
			}

			err := runSwitch(f, pick)
			if err == nil || err.Error() != `profile "us" was removed or changed by another command; nothing was saved` {
				t.Fatalf("err = %v", err)
			}
			if got := f.config().Profiles["us"]; got != replaced {
				t.Errorf("profile us = %+v, want the replacement untouched %+v", got, replaced)
			}
		})
	}
}

// The same session written again meanwhile (another switch, say) is still the
// session the list came from, so the choice is saved.
func TestSwitch_SameSessionRewrittenWhileChoosingStillSaves(t *testing.T) {
	f := newSessionFixture(t, production, sandbox)
	pick := func([]ui.Option) (string, error) {
		p := f.sessionProfile()
		p.EnvironmentID, p.EnvironmentName = "env_1", "Production"
		f.writeConfig("us", map[string]config.Profile{"us": p})
		return "env_2", nil
	}

	if err := runSwitch(f, pick); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if p := f.config().Profiles["us"]; p.EnvironmentID != "env_2" {
		t.Errorf("profile us = %+v, want env_2", p)
	}
}
