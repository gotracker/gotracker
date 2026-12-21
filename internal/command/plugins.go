package command

import "github.com/spf13/cobra"

var pluginsCmd = &cobra.Command{
	Use:   "plugins",
	Short: "Inspect VST2 candidates without granting playback approval",
}

func init() {
	rootCmd.AddCommand(pluginsCmd)
}
