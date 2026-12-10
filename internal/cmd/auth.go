package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/flexprice/cli/internal/auth"
	"github.com/flexprice/cli/internal/client"
	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/exitcode"
	"github.com/flexprice/cli/internal/keyring"
	"github.com/flexprice/cli/internal/session"
	"github.com/flexprice/cli/internal/spec"
	"github.com/flexprice/cli/internal/ui"
)

// GET /v1/environments is a real authenticated route but carries no swaggo
// annotations, so it is absent from the spec and called by literal path here.
type environmentsResponse struct {
	Environments []environment `json:"environments"`
}

type environment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}

// Returns no identity deliberately: nothing reachable by an environment-scoped
// key reveals which environment it belongs to.
func VerifyKey(ctx context.Context, baseURL, apiKey, version string, debug bool, debugOut io.Writer) error {
	c := client.New(client.Options{
		BaseURL: baseURL, APIKey: apiKey, Version: version,
		Debug: debug, DebugOut: debugOut,
	})

	if _, err := c.Do(ctx, http.MethodGet, "/environments", nil, nil); err != nil {
		var apiErr *client.APIError
		if errors.As(err, &apiErr) && apiErr.Status == http.StatusUnauthorized {
			// Identical 401 for wrong-region and invalid keys, so the message
			// names the possibility. %w keeps errors.As finding the APIError.
			return fmt.Errorf(
				"this key was rejected by %s.\n"+
					"  Keys are region-specific. If your account is in another region, re-run with --region\n"+
					"  (for example: flexprice login --region in): %w", baseURL, err)
		}
		return err
	}
	return nil
}

// Enough to identify a key, not enough to use it.
func MaskKey(key string) string {
	if len(key) <= 8 {
		return "****"
	}
	return key[:8] + "…" + key[len(key)-2:]
}

// Reads without echoing, so the key never lands in shell history or the
// process table.
func readSecret(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return "", fmt.Errorf("no terminal available — pass --api-key, or set FLEXPRICE_API_KEY")
	}
	b, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", fmt.Errorf("read key: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// readAPIKey reads the key for --api-key - and the key prompt: without echo
// on a terminal, otherwise one line from stdin, so a key can be piped in.
func readAPIKey(stdinIsTerminal, noInput bool) (string, error) {
	if stdinIsTerminal {
		if noInput {
			return "", exitcode.Wrap(exitcode.Usage, errors.New(errDashNoInput))
		}
		return readSecret("API key: ")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read key: %w", err)
	}
	return strings.TrimSpace(line), nil
}

const (
	errNoTerminal     = "browser login needs a terminal; pass --api-key <key>, or skip login and set FLEXPRICE_API_KEY with --region"
	errSSH            = "browser login needs a browser on this machine; use flexprice login --api-key <key>, or --api-key - to type it"
	msgNoBrowserLogin = "Browser login isn't available for region %q yet; paste an API key instead."
	// msgNoBrowserLoginBaseURL: the sign-in server is the region's, so a session
	// from it must not be sent to, or saved for, another address.
	msgNoBrowserLoginBaseURL = "Browser login isn't available with a custom --base-url; paste an API key instead."
	errDashNoInput           = "--api-key - needs the key on stdin when --no-input is set; pipe it in or pass --api-key <key>"
)

type loginMode int

const (
	loginWithKeyFlag loginMode = iota
	loginWithKeyPrompt
	// loginWithKeyFallback is the key prompt in a region without browser login.
	loginWithKeyFallback
	loginWithBrowser
)

func chooseLoginMode(apiKeyFlag string, interactive, browserAvailable, inSSH bool) (loginMode, error) {
	switch {
	case apiKeyFlag == "-":
		return loginWithKeyPrompt, nil
	case apiKeyFlag != "":
		return loginWithKeyFlag, nil
	case !interactive:
		return 0, exitcode.Wrap(exitcode.Usage, errors.New(errNoTerminal))
	case !browserAvailable:
		return loginWithKeyFallback, nil
	case inSSH:
		return 0, exitcode.Wrap(exitcode.Usage, errors.New(errSSH))
	}
	return loginWithBrowser, nil
}

// browserRegion decides whether browser login can run for the chosen region and
// address. The sign-in belongs to the region, and its session would be sent to
// baseURL, so a custom --base-url qualifies only through the development
// override (FLEXPRICE_AUTH_ISSUER and FLEXPRICE_AUTH_CLIENT_ID), or when it is
// the region's own address. customURL is true when that rule alone ruled
// browser login out.
func browserRegion(regionKey, baseURL string, regions []spec.Region,
	lookup func(string) (auth.RegionConfig, bool), getenv func(string) string,
) (cfg auth.RegionConfig, available, customURL bool) {
	cfg, ok := lookup(regionKey)
	if !ok {
		return cfg, false, false
	}
	if getenv("FLEXPRICE_AUTH_ISSUER") != "" && getenv("FLEXPRICE_AUTH_CLIENT_ID") != "" {
		return cfg, true, false
	}
	for _, r := range regions {
		if r.Key == regionKey && strings.TrimRight(r.BaseURL, "/") == strings.TrimRight(baseURL, "/") {
			return cfg, true, false
		}
	}
	return cfg, false, true
}

// resolveLoginRegion returns the region key to save in the profile and the API
// base URL. With --base-url the region is whatever --region said, possibly empty.
func resolveLoginRegion(g *Globals, regions []spec.Region, prompt func([]spec.Region) (string, error)) (regionKey, baseURL string, err error) {
	if g.BaseURL != "" {
		return g.Region, g.BaseURL, nil
	}
	regionKey = g.Region
	if regionKey == "" {
		regionKey, err = prompt(regions)
		if err != nil {
			return "", "", err
		}
	}
	for _, r := range regions {
		if r.Key == regionKey {
			return regionKey, r.BaseURL, nil
		}
	}
	return "", "", fmt.Errorf("unknown region %q", regionKey)
}

func newLoginCommand(g *Globals, version string) *cobra.Command {
	return buildLoginCommand(g, version, defaultBrowserLoginDeps(g), func() bool {
		return term.IsTerminal(int(os.Stdin.Fd()))
	})
}

func buildLoginCommand(g *Globals, version string, browser browserLoginDeps, stdinIsTerminal func() bool) *cobra.Command {
	var profileName, label string

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Store credentials for a region and environment",
		Long: "Signs you in through your browser and keeps the session in your OS keychain.\n" +
			"The session reaches every environment of your account; login picks one, and\n" +
			"flexprice switch changes it.\n\n" +
			"Pass --api-key <key> to store an API key instead, or --api-key - to type it\n" +
			"without echo or pipe it in. An API key belongs to exactly one environment.\n" +
			"Use an API key over SSH and in regions where browser login isn't available yet.",
		RunE: func(c *cobra.Command, _ []string) error {
			ctx := c.Context()

			doc, err := spec.Load()
			if err != nil {
				return err
			}
			regionKey, baseURL, err := resolveLoginRegion(g, spec.Regions(doc), func(r []spec.Region) (string, error) {
				return promptRegion(g, r)
			})
			if err != nil {
				return err
			}

			lookup := browser.regionFor
			if lookup == nil {
				lookup = func(key string) (auth.RegionConfig, bool) { return auth.ForRegion(key, os.Getenv) }
			}
			regionCfg, browserAvailable, customURL := browserRegion(regionKey, baseURL, spec.Regions(doc), lookup, os.Getenv)
			mode, err := chooseLoginMode(g.APIKey, !g.UI.NoInput(), browserAvailable, auth.InSSH(os.Getenv))
			if err != nil {
				return err
			}

			switch mode {
			case loginWithBrowser:
				return browserLogin(ctx, g, version, browserLoginInput{
					regionKey: regionKey, baseURL: baseURL, region: regionCfg,
					profileName: profileName, label: label,
				}, browser)
			case loginWithKeyFlag:
				return loginWithKey(ctx, g, version, g.APIKey, regionKey, baseURL, profileName, label)
			case loginWithKeyFallback:
				if customURL {
					g.UI.Info(msgNoBrowserLoginBaseURL)
				} else if regionKey != "" {
					g.UI.Info(msgNoBrowserLogin, regionKey)
				}
			}
			apiKey, err := readAPIKey(stdinIsTerminal(), g.NoInput)
			if err != nil {
				return err
			}
			return loginWithKey(ctx, g, version, apiKey, regionKey, baseURL, profileName, label)
		},
	}

	cmd.Flags().StringVar(&profileName, "profile-name", "", "name for the stored profile (default: the region for browser login, \"default\" for an API key)")
	cmd.Flags().StringVar(&label, "label", "", "free-text note shown by config list and the footer, e.g. \"sandbox\"")
	return cmd
}

func loginWithKey(ctx context.Context, g *Globals, version, apiKey, regionKey, baseURL, profileName, label string) error {
	if apiKey == "" {
		return fmt.Errorf("no API key provided")
	}

	sp := g.UI.Spinner("Verifying your key…")
	verifyErr := VerifyKey(ctx, baseURL, apiKey, version, g.Debug, os.Stderr)
	sp.Stop()
	if verifyErr != nil {
		return verifyErr
	}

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
	return saveKeyProfile(ctx, g, version, store, path, cfg, keyLogin{
		apiKey: apiKey, regionKey: regionKey, baseURL: baseURL,
		name: config.ProfileName(profileName), label: label,
	})
}

const msgReplacingSession = "Replacing browser session for profile %q"

type keyLogin struct {
	apiKey, regionKey, baseURL, name, label string
}

// saveKeyProfile stores a verified key as profile k.name. A failure leaves the
// profile's previous credentials as they were. A session it replaces is ended
// only once the key is saved, so a failed login never loses a working session.
func saveKeyProfile(ctx context.Context, g *Globals, version string, store config.Store, cfgPath string, cfg *config.Config, k keyLogin) error {
	prior, err := readPrior(store, k.name)
	if err != nil {
		return err
	}

	// Show what is being replaced rather than silently overwriting. A session
	// is named, never shown: its entries are tokens, and none is ever in the
	// key entry.
	old, existed := cfg.Profiles[k.name]
	switch {
	case existed && old.IsSession():
		g.UI.Info(msgReplacingSession, k.name)
	case existed && prior.key != nil:
		g.UI.Info("Replacing key %s with %s for profile %q",
			MaskKey(*prior.key), MaskKey(k.apiKey), k.name)
	}

	if err := store.Set(k.name, k.apiKey); err != nil {
		return fmt.Errorf("store key: %w", err)
	}

	cfg.Profiles[k.name] = config.Profile{
		Region:  k.regionKey,
		BaseURL: k.baseURL,
		Label:   k.label,
		KeyRef:  "keyring:" + k.name,
	}
	if cfg.DefaultProfile == "" {
		cfg.DefaultProfile = k.name
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		if rerr := prior.restoreKey(store, k.name); rerr != nil {
			return errors.Join(err, fmt.Errorf("restore the previous credentials for profile %q: %w", k.name, rerr))
		}
		return err
	}
	// A key profile never reads a session's entries, so a replaced session's,
	// even unusable ones, would be left behind. Best effort: the session is
	// also ended below.
	_ = session.Delete(store, k.name)

	g.UI.Success("Verified: stored as profile %q in %s", k.name, store.Name())
	g.UI.Info("Note: the API does not report which environment a key belongs to, so label your\n" +
		"profiles yourself (--profile-name, --label) and check with: flexprice config list")

	if existed && old.IsSession() && prior.tokens != nil {
		lockDir, _ := session.DefaultLockDir()
		endOldSession(ctx, g, version, lockDir, os.Getenv, k.name, old, *prior.tokens)
	}
	return nil
}

// The TTY guard lives in ui.SelectWithHint, which refuses with an actionable
// message rather than hanging.
func promptRegion(g *Globals, regions []spec.Region) (string, error) {
	opts := make([]ui.Option, len(regions))
	for i, r := range regions {
		opts[i] = ui.Option{
			Label: fmt.Sprintf("%-6s  %s", r.Key, r.BaseURL),
			Value: r.Key,
		}
	}
	return g.UI.SelectWithHint("Data region", "--region", opts)
}

func newLogoutCommand(g *Globals, version string) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove a stored profile and its key",
		Long: "Removes the profile and its credentials from this machine. A browser session\n" +
			"is also ended at the sign-in server.",
		RunE: func(c *cobra.Command, _ []string) error {
			path, err := config.DefaultPath()
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			name, profile, err := cfg.Resolve(g.Profile)
			if err != nil {
				return err
			}

			store, _, err := keyring.Open()
			if err != nil {
				return err
			}
			if profile.IsSession() {
				if err := logoutSession(c.Context(), g, version, store, name, profile); err != nil {
					return err
				}
			} else if err := store.Delete(name); err != nil {
				return err
			}

			delete(cfg.Profiles, name)
			if cfg.DefaultProfile == name {
				cfg.DefaultProfile = ""
				for other := range cfg.Profiles {
					cfg.DefaultProfile = other
					break
				}
			}
			if err := config.Save(path, cfg); err != nil {
				return err
			}
			g.UI.Success("Removed profile %q", name)
			return nil
		},
	}
}

const msgLogoutRemoteFailed = "Couldn't end the session on the server (%v); it was removed from this machine."

// logoutSession ends the session at its sign-in server and deletes its tokens.
// The server failing is reported but never keeps the session on this machine.
func logoutSession(ctx context.Context, g *Globals, version string, store config.Store, name string, p config.Profile) error {
	m, err := newSessionManager(g, name, p, store, version)
	if err == nil {
		err = m.Logout(ctx)
	}
	// Tokens another command already removed leave nothing to end.
	if err != nil && !errors.Is(err, session.ErrNoSession) {
		g.UI.Info(msgLogoutRemoteFailed, err)
	}
	if err := deleteSession(store, name); err != nil {
		return fmt.Errorf("remove the stored session for profile %q: %w", name, err)
	}
	return nil
}

// deleteSession removes a session's entries, and the key entry, where an
// earlier build kept the refresh token. An entry that is already gone is not an
// error.
func deleteSession(store config.Store, name string) error {
	return errors.Join(session.Delete(store, name), deleteKeyEntry(store, name))
}

// deleteKeyEntry removes the entry an API-key profile reads. One that is
// already gone is not an error: the OS keychain reports it as not found.
func deleteKeyEntry(store config.Store, name string) error {
	if err := store.Delete(name); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}

func newWhoamiCommand(g *Globals) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show the active profile, environment and key backend",
		RunE: func(c *cobra.Command, _ []string) error {
			path, err := config.DefaultPath()
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			name, profile, err := cfg.Resolve(g.Profile)
			if err != nil {
				return err
			}

			store, _, err := keyring.Open()
			if err != nil {
				return err
			}

			// Stays on stdout via ui.Data: whoami's output is a result people
			// parse, not commentary.
			if profile.IsSession() {
				// Reads nothing from the store: no token is ever in scope here.
				g.UI.Data("Profile:      %s", name)
				g.UI.Data("Signed in as: %s", profile.UserEmail)
				g.UI.Data("Region:       %s", profile.Region)
				g.UI.Data("Environment:  %s", environmentWithType(profile))
				g.UI.Data("Base URL:     %s", profile.BaseURL)
				g.UI.Data("Credentials:  OAuth")
				return nil
			}

			// Read only to tell whether a key is stored; whoami never prints it.
			_, keyErr := store.Get(name)
			g.UI.Data("Profile:      %s", name)
			g.UI.Data("Region:       %s", profile.Region)
			g.UI.Data("Base URL:     %s", profile.BaseURL)
			if keyErr == nil {
				g.UI.Data("Credentials:  API key")
			} else {
				g.UI.Data("Credentials:  API key (not stored; run flexprice login)")
			}
			g.UI.Data("Key backend:  %s", store.Name())
			return nil
		},
	}
}

// environmentWithType is "name (type)", or the name alone when the type is not
// known.
func environmentWithType(p config.Profile) string {
	if p.EnvironmentType == "" {
		return environmentLabel(p)
	}
	return fmt.Sprintf("%s (%s)", environmentLabel(p), p.EnvironmentType)
}
