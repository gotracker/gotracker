//go:build windows && amd64 && vst2

package command

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/vst"
)

var pluginsProbeCmd = &cobra.Command{
	Use:     "probe <files...>",
	Short:   "Run a trusted VST2 metadata probe in a separate process (not a sandbox)",
	Args:    cobra.MinimumNArgs(1),
	PreRunE: requireProbeExecution,
	RunE: func(cmd *cobra.Command, args []string) error {
		timeout, err := cmd.Flags().GetDuration("timeout")
		if err != nil {
			return err
		}

		if timeout <= 0 || timeout > 15*time.Second {
			return errors.New("probe timeout must be positive and at most 15s")
		}

		encoder := json.NewEncoder(cmd.OutOrStdout())
		seen := map[uint32]string{}
		var failures error
		for _, path := range args {
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			result, err := vst.Probe(ctx, path)
			cancel()
			if err != nil {
				failures = errors.Join(failures, fmt.Errorf("%q: %w", path, err))
				continue
			}

			if other, found := seen[result.ID]; found && other != result.Path {
				failures = errors.Join(failures, fmt.Errorf("duplicate ID %#x: %q and %q", result.ID, other, result.Path))
			}

			seen[result.ID] = result.Path
			if err := encoder.Encode(result); err != nil {
				return err
			}
		}

		return failures
	},
}

func requireProbeExecution(cmd *cobra.Command, _ []string) error {
	allowed, err := cmd.Flags().GetBool("allow-execution")
	if err != nil {
		return err
	}

	if !allowed {
		return errors.New("this executes plugin code; --allow-execution is required")
	}

	return nil
}

func init() {
	pluginsProbeCmd.Flags().Duration("timeout", 15*time.Second, "maximum time per plugin")
	pluginsProbeCmd.Flags().Bool("allow-execution", false, "authorize this probe only")

	pluginsCmd.AddCommand(pluginsProbeCmd)
}
