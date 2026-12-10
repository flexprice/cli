package auth

import (
	"strconv"
	"strings"
)

// RegionConfig is what browser login needs to talk to one region's login server.
type RegionConfig struct {
	Issuer   string
	ClientID string
	// Ports are the fixed loopback ports registered as redirect URIs.
	Ports []int
	// AnonKey is sent as the apikey header on logout when set. Empty until the
	// spike shows a region's logout endpoint requires it.
	AnonKey string
	// ConsoleURL is the portal's origin. When set, the browser is sent to its
	// /cli/authorized page after the redirect; empty serves the built-in page.
	ConsoleURL string
}

// Client ids are public and stay empty until rollout, which keeps login on the
// key prompt for that region.
var regions = map[string]RegionConfig{
	"in": {Issuer: "https://vnswkuldxqmqhyiewgsq.supabase.co/auth/v1"},
	"us": {Issuer: "https://ablfvmyqjitkfpoixeuv.supabase.co/auth/v1"},
}

// ForRegion returns the login settings for a region. ok is false when browser
// login isn't available there. FLEXPRICE_AUTH_ISSUER plus
// FLEXPRICE_AUTH_CLIENT_ID (and optionally FLEXPRICE_AUTH_PORTS and
// FLEXPRICE_AUTH_CONSOLE_URL) override the table for any region, for
// development.
func ForRegion(region string, getenv func(string) string) (RegionConfig, bool) {
	issuer, clientID := getenv("FLEXPRICE_AUTH_ISSUER"), getenv("FLEXPRICE_AUTH_CLIENT_ID")
	if issuer != "" && clientID != "" {
		cfg := RegionConfig{Issuer: issuer, ClientID: clientID, ConsoleURL: getenv("FLEXPRICE_AUTH_CONSOLE_URL")}
		for _, p := range strings.Split(getenv("FLEXPRICE_AUTH_PORTS"), ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil {
				cfg.Ports = append(cfg.Ports, n)
			}
		}
		return cfg, true
	}
	cfg, ok := regions[region]
	if !ok || cfg.ClientID == "" {
		return RegionConfig{}, false
	}
	cfg.Ports = append([]int(nil), cfg.Ports...)
	return cfg, true
}
