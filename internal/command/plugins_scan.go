package command

import (
	"encoding/json"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/vst"
)

var pluginsScanCmd = &cobra.Command{
	Use:   "scan <directories...>",
	Short: "Inventory DLLs without loading them",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		items, err := vst.Scan(args)
		if err != nil {
			return err
		}

		return json.NewEncoder(cmd.OutOrStdout()).Encode(items)
	},
}

func init() {
	pluginsCmd.AddCommand(pluginsScanCmd)
}
