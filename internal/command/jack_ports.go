//go:build windows && amd64 && jack

package command

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/host"
)

var jackPortsCmd = &cobra.Command{
	Use:   "jack-ports <profiles.yaml> <profile> <route>",
	Short: "List JACK ports using one approved client library",
	Args:  cobra.ExactArgs(3),
	RunE: func(cmd *cobra.Command, args []string) error {
		profiles, err := host.ReadProfiles(args[0])
		if err != nil {
			return err
		}

		route := profiles[args[1]].Routes[args[2]]
		if !route.Approved || route.JACK == nil {
			return fmt.Errorf("missing approved JACK route %q", args[2])
		}

		ports, err := host.JACKPorts(*route.JACK)
		if err != nil {
			return err
		}

		for _, name := range ports {
			fmt.Fprintln(cmd.OutOrStdout(), name)
		}

		return nil
	},
}

func init() {
	rootCmd.AddCommand(jackPortsCmd)
}
