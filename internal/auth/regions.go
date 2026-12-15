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
	// AnonKey is sent as the apikey header on logout, which the login server's
	// gateway requires. It is public: the portal ships the same key.
	AnonKey string
	// ConsoleURL is the portal's origin. When set, the browser is sent to its
	// /cli/authorized page after the redirect; empty gets a plain-text reply.
	ConsoleURL string
}

// loopbackPorts must match the redirect URIs registered on every region's OAuth
// app: the login server compares them exactly, port included.
var loopbackPorts = []int{53682, 53683, 53684}

// Client ids are public. An empty one keeps login on the key prompt for that
// region.
var regions = map[string]RegionConfig{
	"in": {
		Issuer:     "https://vnswkuldxqmqhyiewgsq.supabase.co/auth/v1",
		ClientID:   "8c4c0c3d-d6b4-4c87-88c1-991532bf4df6",
		Ports:      loopbackPorts,
		AnonKey:    "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJpc3MiOiJzdXBhYmFzZSIsInJlZiI6InZuc3drdWxkeHFtcWh5aWV3Z3NxIiwicm9sZSI6ImFub24iLCJpYXQiOjE3MTQzOTgyNjgsImV4cCI6MjAyOTk3NDI2OH0.bfyVXH--fR50KeYnzImhFrPJ8VHpw5VDu6uRXohL4as",
		ConsoleURL: "https://in.app.flexprice.io",
	},
	"us": {
		Issuer:     "https://ablfvmyqjitkfpoixeuv.supabase.co/auth/v1",
		ClientID:   "b04c7047-1af9-4dad-8f11-0fd871b3a7b5",
		Ports:      loopbackPorts,
		AnonKey:    "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJpc3MiOiJzdXBhYmFzZSIsInJlZiI6ImFibGZ2bXlxaml0a2Zwb2l4ZXV2Iiwicm9sZSI6ImFub24iLCJpYXQiOjE3Njg1NzAwOTMsImV4cCI6MjA4NDE0NjA5M30.4ix06XI61_lCdCsNtMqAxoryWhGw141PKsbpt6UbNZA",
		ConsoleURL: "https://app.flexprice.io",
	},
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
