package command

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/heucuva/optional"
	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/playlist"
)

var (
	pmPath   string = filepath.Join(".", "2ND_PM.S3M")
	skavPath string = filepath.Join(".", "2ND_SKAV.S3M")

	playlistExampleOutputFilepath string
)

var playlistExampleCmd = &cobra.Command{
	Use:   "example",
	Short: "Create an example playlist file",
	Long:  `Create an example playlist file.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		pl := playlist.New()
		pl.Add(playlist.Song{
			Filepath: skavPath,
			End: playlist.Position{
				Order: optional.NewValue(15),
				//Row:   optional.NewValue(0),
			},
		})
		pl.Add(playlist.Song{
			Filepath: pmPath,
			End: playlist.Position{
				Order: optional.NewValue(83),
				Row:   optional.NewValue(56),
			},
		})
		pl.Add(playlist.Song{
			Filepath: skavPath,
			Start: playlist.Position{
				Order: optional.NewValue(18),
				//Row:   optional.NewValue(0),
			},
			Loop: playlist.Loop{
				Count: playlist.NewLoopForever(),
			},
		})

		if playlistExampleOutputFilepath == "" {
			return pl.WriteYAML(cmd.OutOrStdout())
		}

		if err := os.MkdirAll(filepath.Dir(playlistExampleOutputFilepath), 0755); err != nil {
			return err
		}

		file, err := os.Create(playlistExampleOutputFilepath)
		if err != nil {
			return err
		}

		return errors.Join(pl.WriteYAML(file), file.Close())
	},
}

func init() {
	if flags := playlistExampleCmd.Flags(); flags != nil {
		flags.StringVarP(&playlistExampleOutputFilepath, "output", "o", playlistExampleOutputFilepath, "output path [blank for stdout]")
	}

	playlistCmd.AddCommand(playlistExampleCmd)
}
