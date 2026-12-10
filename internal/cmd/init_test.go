package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/flexprice/cli/internal/style"
	"github.com/flexprice/cli/internal/ui"
)

// Checks printInitBanner directly; the full login flow is in auth_test.go.
func TestInitCommand_QuietSuppressesBanner(t *testing.T) {
	var out bytes.Buffer
	printInitBanner(&out, &Globals{Quiet: true})

	if out.Len() != 0 {
		t.Errorf("banner printed despite --quiet: %q", out.String())
	}
}

func TestInitCommand_BannerShowsWithoutQuiet(t *testing.T) {
	var out bytes.Buffer
	printInitBanner(&out, &Globals{})

	got := out.String()
	// Assert on the tagline plus the presence of block/box characters, not on a
	// particular row: that would break on every retouch of the art.
	if !strings.Contains(got, "Usage-based billing from your terminal") {
		t.Errorf("banner missing the tagline: %q", got)
	}
	if !strings.ContainsAny(got, "█┌─┐") {
		t.Errorf("banner missing the wordmark art: %q", got)
	}
}

// The wordmark's own characters carry it; color is decoration on top.
func TestInitBanner_ReadableWithColorDisabled(t *testing.T) {
	style.Disable()
	defer style.EnableForTests()

	var out bytes.Buffer
	printInitBanner(&out, &Globals{})

	got := out.String()
	if strings.Contains(got, "\x1b[") {
		t.Errorf("banner contains ANSI codes with color disabled: %q", got)
	}
	if !strings.Contains(got, "Usage-based billing from your terminal") {
		t.Errorf("banner text missing with color disabled: %q", got)
	}
	if !strings.ContainsAny(got, "█┌─┐") {
		t.Errorf("wordmark art missing with color disabled: %q", got)
	}
}

// The intro promises browser login only where login will offer it; until then
// it is main's API-key line.
func TestInit_IntroCopy(t *testing.T) {
	const (
		browserLine = "Sign in to Flexprice and pick an environment; you can switch later with flexprice switch.\n"
		keyLine     = "Your API key is scoped to one environment — you can add more later with `flexprice login`.\n"
	)
	cases := []struct {
		name          string
		browser       bool
		want, notWant string
	}{
		{name: "browser login available", browser: true, want: browserLine, notWant: keyLine},
		{name: "browser login not available yet", browser: false, want: keyLine, notWant: browserLine},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			withoutTerminal(t)
			var errBuf bytes.Buffer
			g := &Globals{UI: ui.New(ui.Options{Err: &errBuf, NoInput: true})}

			// Login stops at the region prompt (no terminal, no --region); the
			// intro is printed by then.
			init := buildInitCommand(g, "test", func() bool { return tc.browser })
			err := init.RunE(&cobra.Command{}, nil)
			if err == nil || !strings.Contains(err.Error(), "--region") {
				t.Fatalf("err = %v, want login's region refusal", err)
			}

			got := errBuf.String()
			if !strings.Contains(got, tc.want) {
				t.Errorf("init copy missing %q in: %q", tc.want, got)
			}
			if strings.Contains(got, tc.notWant) {
				t.Errorf("init copy has %q in: %q", tc.notWant, got)
			}
		})
	}
}

func TestBrowserLoginOffered_DevelopmentOverride(t *testing.T) {
	override := func(k string) string {
		return map[string]string{"FLEXPRICE_AUTH_ISSUER": "https://dev.example/auth/v1", "FLEXPRICE_AUTH_CLIENT_ID": "dev"}[k]
	}
	if !browserLoginOffered(override) {
		t.Error("browserLoginOffered with the development override = false, want true")
	}
}
