package cmd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/flexprice/cli/internal/auth"
	"github.com/flexprice/cli/internal/client"
	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/exitcode"
	"github.com/flexprice/cli/internal/keyring"
	"github.com/flexprice/cli/internal/session"
	"github.com/flexprice/cli/internal/ui"
)

const (
	msgOpening         = "Opening your browser to sign in…\n  If it didn't open, visit: %s"
	msgSignedIn        = "Signed in as %s"
	msgUsingEnv        = "Using environment %s"
	msgNowUsingProfile = "Now using profile %q"
	msgReplace         = "Profile %q already exists (%s). Replace it?"
	errKeptProfile     = "kept profile %q; choose another name with --profile-name"
	errTimeout         = "timed out after 5m waiting for the browser.\n  No Flexprice account yet? Sign up first, then run flexprice login again"
	errNoEnvironments  = "this account has no environments; create one in the dashboard, then run flexprice login again"
	// hintSignInRejected follows a 401 to the new session: the API and the
	// sign-in server disagree, usually because they are different regions.
	hintSignInRejected = "The API did not accept this sign-in. Check that the API and the sign-in server belong to the same region, then run flexprice login again."
)

// endSessionTimeout bounds the best-effort logout of a session login doesn't
// keep. A variable so tests can shorten it.
var endSessionTimeout = 5 * time.Second

type browserLoginDeps struct {
	openBrowser func(string) error
	selectEnv   func([]ui.Option) (string, error)
	ask         func(string) (bool, error)
	getenv      func(string) string
	timeout     time.Duration
	// regionFor looks up a region's sign-in settings; nil means auth.ForRegion.
	regionFor func(string) (auth.RegionConfig, bool)
}

func defaultBrowserLoginDeps(g *Globals) browserLoginDeps {
	return browserLoginDeps{
		openBrowser: auth.OpenBrowser,
		selectEnv:   func(opts []ui.Option) (string, error) { return g.UI.Select("Environment", opts) },
		ask:         func(q string) (bool, error) { return g.UI.Ask(q, "Replace", "Cancel") },
		getenv:      os.Getenv,
		timeout:     5 * time.Minute,
	}
}

type browserLoginInput struct {
	regionKey, baseURL string
	region             auth.RegionConfig
	profileName, label string
	lockDir            string
}

func browserLogin(ctx context.Context, g *Globals, version string, in browserLoginInput, d browserLoginDeps) error {
	store, warn, err := keyring.Open()
	if err != nil {
		return err
	}
	if warn != "" {
		g.UI.Info("%s", warn)
	}
	path, err := config.DefaultPath()
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if in.lockDir, err = session.DefaultLockDir(); err != nil {
		return err
	}
	return runBrowserLogin(ctx, g, version, store, path, cfg, in, d)
}

// runBrowserLogin signs in through the browser and stores the session as a
// profile. Nothing is written before the profile question is answered, and a
// failure after sign-in leaves the existing profile and its tokens as they
// were and ends the new session.
func runBrowserLogin(ctx context.Context, g *Globals, version string, store config.Store, cfgPath string, cfg *config.Config, in browserLoginInput, d browserLoginDeps) (err error) {
	cb, verifier, redirectURI, err := browserSignIn(ctx, g, in.region, d)
	if err != nil {
		return err
	}
	tokens, err := session.Exchange(ctx, in.region.Issuer, in.region.ClientID, cb.Code, verifier, redirectURI,
		session.ExchangeOptions{Version: version, Debug: g.Debug, DebugOut: os.Stderr})
	if err != nil {
		return err
	}

	name := config.ProfileName(cmp.Or(in.profileName, in.regionKey))
	// The new session stays out of the keychain until the user has agreed to
	// replace whatever is there.
	fresh := memoryManager(tokens, name, in.region.Issuer, in.region.ClientID, in.region.AnonKey, in.lockDir, version, g)
	keepFresh := false
	defer func() {
		if err != nil && !keepFresh {
			endSession(ctx, fresh)
		}
	}()

	cl := client.New(client.Options{
		BaseURL: in.baseURL, Session: fresh, UnauthorizedHint: hintSignInRejected,
		Version: version, Debug: g.Debug, DebugOut: os.Stderr,
	})
	envs, err := fetchEnvironments(ctx, cl)
	if err != nil {
		return err
	}
	env, err := chooseEnvironment(envs, []string{cb.EnvironmentID, auth.EnvironmentFromToken(tokens.AccessToken, in.region.ClientID)}, d.selectEnv)
	if err != nil {
		return err
	}

	email := auth.EmailFromToken(tokens.AccessToken)
	old, existed := cfg.Profiles[name]
	sameAccount := existed && old.IsSession() && email != "" && old.UserEmail == email &&
		old.Region == in.regionKey && old.BaseURL == in.baseURL
	if existed && !sameAccount {
		ok, err := d.ask(fmt.Sprintf(msgReplace, name, describeProfile(old)))
		if err != nil {
			return err
		}
		if !ok {
			return exitcode.Wrap(exitcode.Usage, fmt.Errorf(errKeptProfile, name))
		}
	}

	// The browser and the questions can take minutes, so the login is applied
	// to config.toml as it is now: a change another command made meanwhile is
	// kept. The answers above stand.
	latest, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	replaced, replacing := latest.Profiles[name]

	prior, err := readPrior(store, name)
	if err != nil {
		return err
	}
	undo := func(cause error) error {
		if rerr := prior.restoreSession(store, name); rerr != nil {
			// The session entries may now hold only the new session. That
			// matters only to a session profile: a key profile reads the key
			// entry, which login has not touched, so its key still works.
			keepFresh = replacing && replaced.IsSession()
			return errors.Join(cause, fmt.Errorf("restore the previous credentials for profile %q: %w", name, rerr))
		}
		return cause
	}

	// Listing the environments may have renewed the tokens.
	current, err := session.Load(fresh.Store, fresh.Profile)
	if err != nil {
		return err
	}
	if err := session.Save(store, name, current); err != nil {
		return undo(err)
	}

	label := in.label
	if label == "" && sameAccount {
		label = old.Label
	}
	prevDefault := latest.DefaultProfile
	latest.Profiles[name] = config.Profile{
		Region: in.regionKey, BaseURL: in.baseURL, Label: label,
		Auth: "session", Issuer: in.region.Issuer, ClientID: in.region.ClientID, UserEmail: email,
		EnvironmentID: env.ID, EnvironmentName: env.Name, EnvironmentType: env.Type,
	}
	latest.DefaultProfile = name
	if err := config.Save(cfgPath, latest); err != nil {
		return undo(err)
	}
	// The key entry goes only now that config.toml no longer names a key
	// profile here. Best effort: a session profile never reads that entry, and
	// logout removes it.
	if prior.key != nil {
		_ = store.Delete(name)
	}

	if email != "" {
		g.UI.Success(msgSignedIn, email)
	}
	g.UI.Success(msgUsingEnv, cmp.Or(env.Name, env.ID))
	if prevDefault != name {
		g.UI.Info(msgNowUsingProfile, name)
	}
	if replacing && replaced.IsSession() && prior.tokens != nil {
		endOldSession(ctx, g, version, in.lockDir, d.getenv, name, replaced, *prior.tokens)
	}
	return nil
}

// browserSignIn runs the authorization request and returns what the code
// exchange needs. The listener is closed by the time it returns.
func browserSignIn(ctx context.Context, g *Globals, region auth.RegionConfig, d browserLoginDeps) (cb auth.Callback, verifier, redirectURI string, err error) {
	verifier, err = auth.NewVerifier()
	if err != nil {
		return auth.Callback{}, "", "", err
	}
	state, err := auth.NewState()
	if err != nil {
		return auth.Callback{}, "", "", err
	}
	ln, err := auth.Listen(region.Ports)
	if err != nil {
		return auth.Callback{}, "", "", err
	}
	defer func() { _ = ln.Close() }()

	redirectURI = ln.RedirectURI()
	authURL := auth.AuthorizeURL(region.Issuer, region.ClientID, redirectURI, state, auth.Challenge(verifier))
	g.UI.Notice(msgOpening, authURL)
	// A failed launch needs nothing more: the printed link is the fallback.
	_ = d.openBrowser(authURL)

	waitCtx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	cb, err = ln.Wait(waitCtx, state, region.ConsoleURL)
	switch {
	case err == nil:
		return cb, verifier, redirectURI, nil
	case ctx.Err() != nil:
		return auth.Callback{}, "", "", ctx.Err()
	case waitCtx.Err() != nil:
		return auth.Callback{}, "", "", errors.New(errTimeout)
	}
	return auth.Callback{}, "", "", err
}

func fetchEnvironments(ctx context.Context, cl *client.Client) ([]environment, error) {
	raw, err := cl.Do(ctx, http.MethodGet, "/environments", nil, nil)
	if err != nil {
		return nil, err
	}
	var resp environmentsResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("parse environments: %w", err)
	}
	return resp.Environments, nil
}

// chooseEnvironment takes the first preferred id (the one the browser sent,
// then the token's) that is still listed, otherwise the only environment,
// otherwise asks.
func chooseEnvironment(envs []environment, preferred []string, pick func([]ui.Option) (string, error)) (environment, error) {
	for _, id := range preferred {
		if id == "" {
			continue
		}
		for _, e := range envs {
			if e.ID == id {
				return e, nil
			}
		}
	}
	switch len(envs) {
	case 0:
		return environment{}, errors.New(errNoEnvironments)
	case 1:
		return envs[0], nil
	}
	opts := make([]ui.Option, len(envs))
	for i, e := range envs {
		opts[i] = ui.Option{Label: fmt.Sprintf("%s (%s)", e.Name, e.Type), Value: e.ID}
	}
	id, err := pick(opts)
	if err != nil {
		return environment{}, err
	}
	for _, e := range envs {
		if e.ID == id {
			return e, nil
		}
	}
	return environment{}, fmt.Errorf("unknown environment %q", id)
}

// describeProfile is the short summary in the question before replacing p.
func describeProfile(p config.Profile) string {
	var parts []string
	if !p.IsSession() {
		parts = append(parts, "API key")
	}
	if p.Region != "" {
		parts = append(parts, "region "+p.Region)
	} else {
		parts = append(parts, p.BaseURL)
	}
	if p.IsSession() {
		parts = append(parts, p.UserEmail, environmentLabel(p))
	}
	if p.Label != "" {
		parts = append(parts, fmt.Sprintf("label %q", p.Label))
	}
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), ", ")
}

// priorEntries is what the keychain held for a profile before login wrote
// there, so a failed login can put it back. Browser login writes only the
// session's entries and key login only the key entry, so each restores only
// its own.
type priorEntries struct {
	// tokens is the profile's session, when it is usable.
	tokens *session.Tokens
	// key is the entry an API-key profile reads: a key, or a refresh token an
	// earlier build kept there.
	key *string
}

func readPrior(store config.Store, name string) (priorEntries, error) {
	var p priorEntries
	t, err := session.Load(store, name)
	switch {
	case err == nil:
		p.tokens = &t
	case !errors.Is(err, session.ErrNoSession) && !errors.Is(err, session.ErrIncompleteSession):
		// Load names the read as a session's; here it is just what the profile
		// holds, so only its cause is kept.
		return priorEntries{}, unreadableCredentials(name, cmp.Or(errors.Unwrap(err), err))
	}
	key, err := store.Get(name)
	switch {
	case err == nil:
		p.key = &key
	case !errors.Is(err, keyring.ErrNotFound):
		return priorEntries{}, unreadableCredentials(name, err)
	}
	return p, nil
}

func unreadableCredentials(name string, cause error) error {
	return fmt.Errorf("read the stored credentials for profile %q: %w; check your keychain, or run flexprice logout --profile %s",
		name, cause, name)
}

// restoreSession undoes browser login's write: the replaced session goes
// back, or the new one is removed. A session that was unusable stays gone.
func (p priorEntries) restoreSession(store config.Store, name string) error {
	if p.tokens != nil {
		return session.Save(store, name, *p.tokens)
	}
	return session.Delete(store, name)
}

// restoreKey undoes key login's write to the key entry.
func (p priorEntries) restoreKey(store config.Store, name string) error {
	if p.key != nil {
		return store.Set(name, *p.key)
	}
	return deleteKeyEntry(store, name)
}

// memoryStore holds a session outside the keychain.
type memoryStore map[string]string

func (s memoryStore) Set(name, value string) error {
	s[name] = value
	return nil
}

func (s memoryStore) Get(name string) (string, error) {
	v, ok := s[name]
	if !ok {
		return "", keyring.ErrNotFound
	}
	return v, nil
}

func (s memoryStore) Delete(name string) error {
	delete(s, name)
	return nil
}

func (s memoryStore) Name() string { return "memory" }

// memoryManager runs a session that isn't in the keychain: a new one until
// login stores it, or a replaced one while it is ended. Its lock name is never
// a profile's, so an abandoned renewal can't hold up that profile's commands.
func memoryManager(t session.Tokens, name, issuer, clientID, anonKey, lockDir, version string, g *Globals) *session.Manager {
	m := &session.Manager{
		Store: memoryStore{}, Profile: name + ".login", Issuer: issuer, ClientID: clientID, AnonKey: anonKey,
		LockDir: lockDir, Version: version, Debug: g.Debug, DebugOut: os.Stderr,
	}
	// Can't fail: a memoryStore write always succeeds.
	_ = session.Save(m.Store, m.Profile, t)
	return m
}

// endOldSession ends a replaced session at its own sign-in server, best
// effort, from its tokens: the keychain no longer holds them.
func endOldSession(ctx context.Context, g *Globals, version, lockDir string, getenv func(string) string, name string, p config.Profile, t session.Tokens) {
	anonKey := ""
	if r, ok := auth.ForRegion(p.Region, getenv); ok {
		anonKey = r.AnonKey
	}
	endSession(ctx, memoryManager(t, name, p.Issuer, p.ClientID, anonKey, lockDir, version, g))
}

// endSession signs a session out, best effort, and waits at most
// endSessionTimeout: a renewal inside Logout is not bound by ctx. It outlives
// a cancelled login, which is often why the session is being ended.
func endSession(ctx context.Context, m *session.Manager) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), endSessionTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = m.Logout(ctx)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
}
