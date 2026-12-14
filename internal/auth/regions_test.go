package auth

import (
	"reflect"
	"testing"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestForRegion_UnconfiguredClientIDIsUnavailable(t *testing.T) {
	if _, ok := ForRegion("in", envFrom(nil)); ok {
		t.Fatal("region with an empty client id must be unavailable")
	}
}

func TestForRegion_UnknownRegionIsUnavailable(t *testing.T) {
	if _, ok := ForRegion("eu", envFrom(nil)); ok {
		t.Fatal("unknown region must be unavailable")
	}
}

func TestForRegion_DevOverrideNeedsBoth(t *testing.T) {
	if _, ok := ForRegion("in", envFrom(map[string]string{"FLEXPRICE_AUTH_ISSUER": "https://i"})); ok {
		t.Fatal("issuer alone must not enable login")
	}
	if _, ok := ForRegion("in", envFrom(map[string]string{"FLEXPRICE_AUTH_CLIENT_ID": "c"})); ok {
		t.Fatal("client id alone must not enable login")
	}

	both := map[string]string{"FLEXPRICE_AUTH_ISSUER": "https://i", "FLEXPRICE_AUTH_CLIENT_ID": "c"}
	for _, region := range []string{"in", "us", ""} {
		cfg, ok := ForRegion(region, envFrom(both))
		if !ok || cfg.Issuer != "https://i" || cfg.ClientID != "c" || len(cfg.Ports) != 0 {
			t.Errorf("region %q: cfg = %+v, ok = %v", region, cfg, ok)
		}
	}

	both["FLEXPRICE_AUTH_PORTS"] = "5001,5002"
	cfg, ok := ForRegion("in", envFrom(both))
	if !ok || !reflect.DeepEqual(cfg.Ports, []int{5001, 5002}) {
		t.Fatalf("cfg = %+v, ok = %v", cfg, ok)
	}
}

func TestForRegion_ReturnsCopyOfPorts(t *testing.T) {
	orig := regions["in"]
	regions["in"] = RegionConfig{Issuer: "https://i", ClientID: "c", Ports: []int{5001, 5002}}
	t.Cleanup(func() { regions["in"] = orig })

	first, ok := ForRegion("in", envFrom(nil))
	if !ok {
		t.Fatal("region must be available")
	}
	first.Ports[0] = 9999

	second, _ := ForRegion("in", envFrom(nil))
	if !reflect.DeepEqual(second.Ports, []int{5001, 5002}) {
		t.Fatalf("table was mutated through the returned slice: %v", second.Ports)
	}
}

func TestForRegion_AnonKeyIsEmptyUntilTheSpikeNeedsIt(t *testing.T) {
	for region, cfg := range regions {
		if cfg.AnonKey != "" {
			t.Errorf("region %q: AnonKey = %q, want empty", region, cfg.AnonKey)
		}
	}
	both := map[string]string{"FLEXPRICE_AUTH_ISSUER": "https://i", "FLEXPRICE_AUTH_CLIENT_ID": "c"}
	if cfg, _ := ForRegion("us", envFrom(both)); cfg.AnonKey != "" {
		t.Errorf("dev override AnonKey = %q, want empty", cfg.AnonKey)
	}
}

func TestForRegion_ConsoleURL(t *testing.T) {
	for _, region := range []string{"us", "in"} {
		if cfg := regions[region]; cfg.ConsoleURL != "" {
			t.Errorf("region %q: ConsoleURL = %q, want empty", region, cfg.ConsoleURL)
		}
	}

	orig := regions["in"]
	regions["in"] = RegionConfig{Issuer: "https://i", ClientID: "c", ConsoleURL: "https://console.example.com"}
	t.Cleanup(func() { regions["in"] = orig })
	if cfg, ok := ForRegion("in", envFrom(nil)); !ok || cfg.ConsoleURL != "https://console.example.com" {
		t.Errorf("table ConsoleURL: cfg = %+v, ok = %v", cfg, ok)
	}

	env := map[string]string{"FLEXPRICE_AUTH_ISSUER": "https://i", "FLEXPRICE_AUTH_CLIENT_ID": "c"}
	if cfg, _ := ForRegion("us", envFrom(env)); cfg.ConsoleURL != "" {
		t.Errorf("override without console url: %q", cfg.ConsoleURL)
	}
	env["FLEXPRICE_AUTH_CONSOLE_URL"] = "https://console.example.com"
	if cfg, _ := ForRegion("us", envFrom(env)); cfg.ConsoleURL != "https://console.example.com" {
		t.Errorf("override ConsoleURL = %q", cfg.ConsoleURL)
	}
}

// Every region where browser login is on sends the browser to the portal's
// done page; the plain-text fallback is only for the development override.
func TestRegions_BrowserLoginHasAConsoleURL(t *testing.T) {
	for name, cfg := range regions {
		if cfg.ClientID == "" {
			continue
		}
		if _, ok := doneURL(cfg.ConsoleURL, statusAuthorized); !ok {
			t.Errorf("region %q has a client id but no usable ConsoleURL (%q)", name, cfg.ConsoleURL)
		}
	}
}
