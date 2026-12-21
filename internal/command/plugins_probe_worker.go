//go:build windows && amd64 && vst2

package command

import (
	"encoding/json"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/vst"
)

var pluginsProbeWorkerCmd = &cobra.Command{
	Use:     "probe-worker <file> <fingerprint>",
	Short:   "Run a trusted VST2 metadata probe in a separate process (not a sandbox)",
	Hidden:  true,
	Args:    cobra.ExactArgs(2),
	PreRunE: requireProbeExecution,
	RunE: func(cmd *cobra.Command, args []string) error {
		result, err := vst.ProbeWorker(args[0], args[1])
		if err != nil {
			return err
		}

		return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
	},
}

func init() {
	pluginsProbeWorkerCmd.Flags().Bool("allow-execution", false, "authorize this probe only")

	pluginsCmd.AddCommand(pluginsProbeWorkerCmd)
}
