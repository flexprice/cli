package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/flexprice/cli/internal/config"
	"github.com/flexprice/cli/internal/exitcode"
	"github.com/flexprice/cli/internal/ui"
)

const (
	msgNowUsingEnv       = "Now using %s"
	errSwitchNoTerminal  = "pass an environment: flexprice switch <name or id>"
	errSwitchUnknown     = "environment %q not found; available: %s"
	errSwitchAmbiguous   = "%q matches more than one environment; use its id: %s"
	errSwitchAPIKey      = "this profile uses an API key, which belongs to one environment; run flexprice login to sign in with your browser, or flexprice config use <profile>"
	errSwitchKeyOverride = "a key from --api-key or FLEXPRICE_API_KEY is overriding this profile's session; unset it to use flexprice switch"
	errSwitchNone        = "this account has no environments; create one in the dashboard"
	errSwitchGone        = "profile %q was removed or changed by another command; nothing was saved"
)

func newSwitchCommand(g *Globals, version string) *cobra.Command {
	return buildSwitchCommand(g, version, func(opts []ui.Option) (string, error) {
		return g.UI.Select("Environment", opts)
	})
}

func buildSwitchCommand(g *Globals, version string, pick func([]ui.Option) (string, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "switch [environment]",
		Short: "Change the environment a browser login works in",
		Long: "Lists the environments of your account and saves the one you choose to the\n" +
			"active profile. Pass an environment name or id to skip the list.\n\n" +
			"An API key belongs to one environment, so a key profile can't switch.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(c *cobra.Command, args []string) error {
			rc, _, err := runtimeContext(g)
			if err != nil {
				return err
			}
			switch {
			case !rc.Session && rc.Profile.IsSession():
				return errors.New(errSwitchKeyOverride)
			case !rc.Session:
				return errors.New(errSwitchAPIKey)
			}
			if len(args) == 0 && g.UI.NoInput() {
				return exitcode.Wrap(exitcode.Usage, errors.New(errSwitchNoTerminal))
			}

			cl, err := newDiscoveryClient(g, rc, version)
			if err != nil {
				return err
			}
			envs, err := fetchEnvironments(c.Context(), cl)
			if err != nil {
				return err
			}
			if len(envs) == 0 {
				return errors.New(errSwitchNone)
			}

			var env environment
			if len(args) == 1 {
				env, err = findEnvironment(envs, args[0])
			} else {
				env, err = pickEnvironment(envs, rc.Profile.EnvironmentID, pick)
			}
			if err != nil {
				return err
			}

			// The picker waits on the user, so the choice is applied to
			// config.toml as it is now: a change another command made meanwhile
			// is kept.
			path, err := config.DefaultPath()
			if err != nil {
				return err
			}
			cfg, err := config.Load(path)
			if err != nil {
				return err
			}
			p, ok := cfg.Profiles[rc.ProfileName]
			if !ok || !sameSession(p, rc.Profile) {
				return fmt.Errorf(errSwitchGone, rc.ProfileName)
			}
			p.EnvironmentID, p.EnvironmentName, p.EnvironmentType = env.ID, env.Name, env.Type
			cfg.Profiles[rc.ProfileName] = p
			if err := config.Save(path, cfg); err != nil {
				return err
			}
			g.UI.Success(msgNowUsingEnv, environmentLabel(p))
			return nil
		},
	}
}

// sameSession reports whether the profile now on disk is still the session
// whose environments were listed: another login may have replaced it while the
// picker was open.
func sameSession(now, listed config.Profile) bool {
	return now.IsSession() && listed.IsSession() &&
		now.Issuer == listed.Issuer && now.ClientID == listed.ClientID && now.UserEmail == listed.UserEmail &&
		strings.TrimRight(now.BaseURL, "/") == strings.TrimRight(listed.BaseURL, "/")
}

// findEnvironment resolves what was typed: an id exactly, otherwise a name
// ignoring case.
func findEnvironment(envs []environment, arg string) (environment, error) {
	for _, e := range envs {
		if e.ID == arg {
			return e, nil
		}
	}
	var named []environment
	for _, e := range envs {
		if strings.EqualFold(e.Name, arg) {
			named = append(named, e)
		}
	}
	switch len(named) {
	case 1:
		return named[0], nil
	case 0:
		names := make([]string, len(envs))
		for i, e := range envs {
			names[i] = e.Name
		}
		return environment{}, fmt.Errorf(errSwitchUnknown, arg, strings.Join(names, ", "))
	}
	ids := make([]string, len(named))
	for i, e := range named {
		ids[i] = e.ID
	}
	return environment{}, fmt.Errorf(errSwitchAmbiguous, arg, strings.Join(ids, ", "))
}

func pickEnvironment(envs []environment, currentID string, pick func([]ui.Option) (string, error)) (environment, error) {
	opts := make([]ui.Option, len(envs))
	for i, e := range envs {
		label := fmt.Sprintf("%s (%s)", e.Name, e.Type)
		if e.ID == currentID {
			label += " (current)"
		}
		opts[i] = ui.Option{Label: label, Value: e.ID}
	}
	id, err := pick(opts)
	if err != nil {
		return environment{}, err
	}
	if i := slices.IndexFunc(envs, func(e environment) bool { return e.ID == id }); i >= 0 {
		return envs[i], nil
	}
	return environment{}, fmt.Errorf("unknown environment %q", id)
}
