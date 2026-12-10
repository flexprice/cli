package config

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/flexprice/cli/internal/exitcode"
)

var errNotFound = errors.New("credential not found")

// Store mirrors keyring.Store. It is redeclared here so that config does not
// import keyring, keeping the dependency one-directional and the tests stubbable.
type Store interface {
	Set(profile, key string) error
	// Get wraps keyring.ErrNotFound when the entry is absent; any other error
	// means the entry could not be read.
	Get(profile string) (string, error)
	Delete(profile string) error
	Name() string
}

// Overrides carries per-invocation flags. Regions maps a region key to its base
// URL and comes from the embedded spec's servers[].
type Overrides struct {
	Profile string
	APIKey  string
	BaseURL string
	Region  string
	Regions map[string]string
}

// RuntimeContext is everything a command needs to build a client.
type RuntimeContext struct {
	ProfileName string
	Profile     Profile
	// APIKey is empty when Session is set.
	APIKey  string
	BaseURL string
	// Session means the profile's browser session is the credential. Store
	// holds its tokens.
	Session bool
	Store   Store
}

const (
	errDashOnlyForLogin   = "--api-key - only works with flexprice login; pass the key itself"
	errSessionOtherServer = "this profile's session is for %s; run flexprice login --region %s, or pass --api-key"
	errSessionNoAddress   = "this profile's session has no API address; run flexprice login again"
	// errSessionOtherServer needs a region key; a custom --base-url has none.
	errSessionOtherURL = "this profile's session is for %s; pass --api-key to call %s"
)

// ResolveContext applies credential precedence: flag, environment variable,
// keyring, config file. Design doc §6.
func ResolveContext(cfg *Config, store Store, o Overrides) (RuntimeContext, error) {
	var rc RuntimeContext

	name, profile, profileErr := cfg.Resolve(o.Profile)
	if profileErr == nil {
		rc.ProfileName = name
		rc.Profile = profile
		rc.BaseURL = profile.BaseURL
	}

	switch {
	case o.BaseURL != "":
		rc.BaseURL = o.BaseURL
	case o.Region != "":
		url, ok := o.Regions[o.Region]
		if !ok {
			return rc, fmt.Errorf("unknown region %q (available: %s) — run `flexprice login` to see the available regions", o.Region, availableRegions(o.Regions))
		}
		rc.BaseURL = url
	}

	explicitKey := o.APIKey
	if explicitKey == "" {
		explicitKey = os.Getenv("FLEXPRICE_API_KEY")
	}
	switch {
	case explicitKey == "-":
		return rc, exitcode.Wrap(exitcode.Usage, errors.New(errDashOnlyForLogin))
	case explicitKey != "":
		rc.APIKey = explicitKey
	case rc.ProfileName != "" && profile.IsSession():
		if rc.BaseURL != "" && !sameURL(rc.BaseURL, profile.BaseURL) {
			return rc, exitcode.Wrap(exitcode.Usage, sessionOtherServer(profile, rc.BaseURL, o.Regions))
		}
		if rc.BaseURL == "" {
			return rc, exitcode.Wrap(exitcode.Usage, errors.New(errSessionNoAddress))
		}
		rc.Session = true
		rc.Store = store
	case rc.ProfileName != "":
		key, err := store.Get(rc.ProfileName)
		if err != nil {
			return rc, exitcode.Wrap(exitcode.Auth,
				fmt.Errorf("no stored key for profile %q — run: flexprice login --profile %s", rc.ProfileName, rc.ProfileName))
		}
		rc.APIKey = key
	}

	if rc.APIKey == "" && !rc.Session {
		return rc, exitcode.Wrap(exitcode.Auth, fmt.Errorf("not authenticated — run: flexprice init"))
	}
	if rc.BaseURL == "" {
		return rc, exitcode.Wrap(exitcode.Usage, fmt.Errorf(
			"a key alone does not identify a region — pass --region (us, in) or --base-url,\n"+
				"or run `flexprice login` to store a profile"))
	}
	return rc, nil
}

func sameURL(a, b string) bool {
	return strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

func sessionOtherServer(p Profile, requested string, regions map[string]string) error {
	own := p.Region
	if own == "" {
		own = p.BaseURL
	}
	for key, url := range regions {
		if sameURL(url, requested) {
			return fmt.Errorf(errSessionOtherServer, own, key)
		}
	}
	return fmt.Errorf(errSessionOtherURL, own, requested)
}

// Falls back to a placeholder when regions is empty, so the message never
// degrades to an empty list.
func availableRegions(regions map[string]string) string {
	if len(regions) == 0 {
		return "none configured"
	}
	names := make([]string, 0, len(regions))
	for name := range regions {
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
