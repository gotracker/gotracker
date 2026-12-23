package command

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/play"
)

func targetCommand[T ~string](kind, pluralKind string, targets []play.PlaybackTarget[T]) *cobra.Command {
	return &cobra.Command{
		Use:   pluralKind + " [name]",
		Short: "List playback " + pluralKind + " or inspect one by name",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			selected := targets
			if len(args) == 1 {
				target, err := play.LookupTarget(kind, args[0], targets)
				if err != nil {
					return err
				}

				selected = []play.PlaybackTarget[T]{target}
			}

			for _, target := range selected {
				name := target.Name()
				if len(target.Aliases) != 0 {
					name += " (" + strings.Join(target.Aliases, ", ") + ")"
				}

				fmt.Fprintf(cmd.OutOrStdout(), "%s: %s\n",
					name,
					target.Description)
			}

			return nil
		},
	}
}

func init() {
	rootCmd.AddCommand(targetCommand("platform", "platforms", play.Platforms),
		targetCommand("player", "players", play.Players))
}
