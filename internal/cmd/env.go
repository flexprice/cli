package cmd

import (
	"github.com/spf13/cobra"

	"github.com/flexprice/cli/internal/output"
	"github.com/flexprice/cli/internal/style"
)

// A key is scoped to one environment, so its listing can't say which. A session
// reaches them all and names the current one; flexprice switch changes it.
func newEnvCommand(g *Globals, version string) *cobra.Command {
	env := &cobra.Command{Use: "env", Short: "Inspect environments"}

	env.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List environments and which have a local profile",
		RunE: func(c *cobra.Command, _ []string) error {
			rc, _, err := runtimeContext(g)
			if err != nil {
				return err
			}
			cl, err := newDiscoveryClient(g, rc, version)
			if err != nil {
				return err
			}
			environments, err := fetchEnvironments(c.Context(), cl)
			if err != nil {
				return err
			}

			// PadGrid, not text/tabwriter, which miscounts the styled header.
			header := []string{style.Header("ENVIRONMENT"), style.Header("TYPE"), style.Header("ID")}
			if rc.Session {
				header = append(header, style.Header("CURRENT"))
			}
			grid := [][]string{header}
			for _, e := range environments {
				row := []string{e.Name, e.Type, e.ID}
				if rc.Session {
					marker := ""
					if e.ID == rc.Profile.EnvironmentID {
						marker = "*"
					}
					row = append(row, marker)
				}
				grid = append(grid, row)
			}
			for _, line := range output.PadGrid(grid) {
				g.UI.Data("%s", line)
			}
			if rc.Session {
				g.UI.Info("\nSwitch with: flexprice switch")
			} else {
				g.UI.Info("\nYour key is scoped to one of these, but the API does not say which.")
			}
			return nil
		},
	})

	return env
}
