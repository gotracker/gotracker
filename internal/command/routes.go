package command

import (
	"fmt"
	"maps"
	"slices"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/host"
)

var routesCmd = &cobra.Command{
	Use:   "routes [profiles.yaml]",
	Short: "List MIDI and audio ports or routing profiles",
	Args:  cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 1 {
			profiles, err := host.ReadProfiles(args[0])
			if err != nil {
				return err
			}

			for _, name := range slices.Sorted(maps.Keys(profiles)) {
				profile := profiles[name]
				if profile.Clock == "" {
					profile.Clock = "independent"
				}

				fmt.Fprintf(cmd.OutOrStdout(), "%s: clock=%s slots=%v overrides=%v instruments=%v\n", name, profile.Clock, profile.Slots, profile.Overrides, profile.Instruments)
				for _, key := range slices.Sorted(maps.Keys(profile.Routes)) {
					route := profile.Routes[key]
					fmt.Fprintf(cmd.OutOrStdout(), "  %s: approved=%t input=%q output=%q channel=%d\n", key, route.Approved, route.Input, route.Output, route.Channel)
					fmt.Fprintln(cmd.OutOrStdout(), "   ", route.Capabilities())
					if route.Plugin != nil {
						fmt.Fprintf(cmd.OutOrStdout(), "    VST2 ID=%#x shell=%#x proxy=%t offline=%t path=%q\n", route.Plugin.ID, route.Plugin.Shell, route.Plugin.Proxy, route.Plugin.Offline, route.Plugin.Path)
					}
					if route.Audio != nil {
						fmt.Fprintf(cmd.OutOrStdout(), "    send=%q return=%q\n", route.Audio.Send, route.Audio.Return)
					}
					if route.OSC != nil {
						fmt.Fprintf(cmd.OutOrStdout(), "    OSC %s %q\n", route.OSC.Mode, route.OSC.Remote)
					}
				}
			}

			return nil
		}

		for _, input := range []bool{true, false} {
			ports, err := host.SystemPorts.List(input)
			if err != nil {
				return err
			}

			direction := "out"
			if input {
				direction = "in"
			}

			for _, port := range ports {
				fmt.Fprintf(cmd.OutOrStdout(), "%s %d %s\n", direction, port.ID, port.Name)
			}

			audio, err := host.SystemAudio.ListAudio(input)
			if err != nil {
				return err
			}

			for index, name := range audio {
				fmt.Fprintf(cmd.OutOrStdout(), "audio %s %d %s\n", direction, index, name)
			}
		}

		return nil
	},
}

func init() {
	rootCmd.AddCommand(routesCmd)
}
