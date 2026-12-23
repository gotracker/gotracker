package command

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/heucuva/optional"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/gotracker/gotracker/internal/config"
	"github.com/gotracker/gotracker/internal/logging"
	"github.com/gotracker/gotracker/internal/output"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/play"
	"github.com/gotracker/gotracker/internal/playlist"
	"github.com/gotracker/playback/player/feature"
)

// persistent flags
var playbackFlags = newProfileFlags()

var playSettings = config.NewConfig(play.Settings{
	NumPremixBuffers: 64,
})

var playOutputSettings = config.NewConfig(deviceCommon.Settings{
	Channels:         2,
	SamplesPerSecond: play.DefaultProfile().SamplesPerSecond,
	BitsPerSample:    16,
	StereoSeparation: play.DefaultProfile().StereoSeparation,
	Filepath:         "output.wav",
	WAVFormatEx:      play.DefaultProfile().WAVFormatEx,
})

// flags
type playFlagCfg struct {
	LoopSong             bool `flag:"loop-song" env:"loop_song" f:"l" usage:"repeat the selected song during single-file playback (default: play once)"`
	StartingOrder        int  `flag:"starting-order" env:"starting_order" f:"o" usage:"starting order (<0 = use song/format default)"`
	StartingRow          int  `flag:"starting-row" env:"starting_row" f:"r" usage:"starting row (<0 = use song/format default)"`
	Randomized           bool `flag:"random" env:"random" f:"R" usage:"randomize the playlist"`
	StartingBPM          int  `flag:"bpm" env:"bpm" usage:"starting BPM (<0 = use song/format default)"`
	StartingTempo        int  `flag:"tempo" env:"tempo" usage:"starting Tempo (ticks per row) (<0 = use song/format default)"`
	LoopPlaylist         bool `pflag:"loop-playlist" env:"loop_playlist" pf:"L" usage:"restart the playlist after its last entry, even for a single file"`
	DisableNativeSamples bool `pflag:"disable-native-samples" env:"disable_native_samples" usage:"disable preconversion of samples to native sampling format"`
	//DisablePreconvertSamples bool `pflag:"disable-preconvert-samples" env:"disable_preconvert_samples" usage:"disable preconversion of samples to 32-bit floats"`
}

var playFlags = config.NewConfig(playFlagCfg{
	LoopSong:             false,
	StartingOrder:        -1,
	StartingRow:          -1,
	Randomized:           false,
	StartingBPM:          -1,
	StartingTempo:        -1,
	LoopPlaylist:         false,
	DisableNativeSamples: false,
	//DisablePreconvertSamples: false,
})

var logger = config.NewConfig(logging.Squelchable{
	Squelch: false,
})

var playCmd = &cobra.Command{
	Use:   "play [flags] <file(s)>",
	Short: "Play a tracked music file using Gotracker",
	Long:  "Play one or more tracked music file(s) using Gotracker.",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) > 0 && args[0] == "help" {
			return rootCmd.Help()
		}

		profile, out, err := resolvePlayback(cmd.Flags(), playbackFlags, playOutputSettings)
		if err != nil {
			return err
		}

		pl, err := getPlaylist(args, cmd.Flags(), playFlags)
		if err != nil {
			return err
		}

		playedAtLeastOne, err := playSongs(pl, profile, out)
		if err != nil {
			return err
		}

		if !playedAtLeastOne {
			return cmd.Usage()
		}

		return nil
	},
}

func getPlaylist(args []string, flags *pflag.FlagSet, options *config.Config[playFlagCfg]) (*playlist.Playlist, error) {
	cfg := options.Get()
	var pl *playlist.Playlist
	if len(args) == 1 {
		var err error
		pl, err = getPlaylistFromYaml(args[0])
		if err != nil {
			switch strings.ToLower(filepath.Ext(args[0])) {
			case ".yaml", ".yml":
				return nil, fmt.Errorf("could not read playlist %q: %w",
					args[0],
					err)
			}
		}
	}

	if pl == nil {
		pl = playlist.New()
		for _, filename := range args {
			pl.Add(playlist.Song{Filepath: filename})
		}
	}

	setStart := func(name string, dest *optional.Value[int], value int) {
		if !options.Overridden(flags, name) {
			return
		}
		if value < 0 {
			dest.Reset()
		} else {
			dest.Set(value)
		}
	}

	entries := pl.GetPlaylist()
	for _, index := range entries {
		entry := pl.GetSong(index)
		setStart("starting-order", &entry.Start.Order, cfg.StartingOrder)
		setStart("starting-row", &entry.Start.Row, cfg.StartingRow)
		setStart("bpm", &entry.BPM, cfg.StartingBPM)
		setStart("tempo", &entry.Tempo, cfg.StartingTempo)
		if options.Overridden(flags, "loop-song") {
			if !cfg.LoopSong {
				entry.Loop.Count = playlist.NewLoopCount(0)
			} else if len(entries) == 1 {
				entry.Loop.Count = playlist.NewLoopForever()
			}
		}
	}

	pl.SetLooping(cfg.LoopPlaylist)
	pl.SetRandomized(cfg.Randomized)
	return pl, nil
}

func getPlaylistFromYaml(fn string) (*playlist.Playlist, error) {
	f, err := os.Open(fn)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	pl, err := playlist.ReadYAML(f, filepath.Dir(fn))
	if err != nil {
		return nil, err
	}

	return pl, nil
}

func playSongs(pl *playlist.Playlist, profile play.PlaybackProfile, out deviceCommon.Settings) (bool, error) {
	cfg := playFlags.Get()

	var features []feature.Feature
	features = append(features, feature.UseNativeSampleFormat(!cfg.DisableNativeSamples))

	settings := *playSettings.Get()
	settings.Playback = profile
	return play.Playlist(pl, features, &settings, &out, playDebugSettings.Get(), logger.Get())
}

func registerPlayFlags(cmd *cobra.Command) {
	if cmd == nil {
		return
	}

	if err := playFlags.Overlay(config.StandardOverlays...).Update(cmd); err != nil {
		panic(err)
	}
}

func init() {
	output.Setup()

	playOutputSettings.Get().Name = output.DefaultOutputDeviceName

	if err := playbackFlags.Overlay(config.StandardOverlays...).Update(playCmd); err != nil {
		panic(err)
	}

	file := playCmd.PersistentFlags().Lookup("profiles-file")
	profilesCmd.Flags().String(file.Name, file.DefValue, file.Usage)

	if err := playCmd.RegisterFlagCompletionFunc("profile", completeProfile); err != nil {
		panic(err)
	}

	if err := playSettings.Overlay(config.StandardOverlays...).Update(playCmd); err != nil {
		panic(err)
	}

	if err := playOutputSettings.Overlay(config.StandardOverlays...).Update(playCmd); err != nil {
		panic(err)
	}

	if err := logger.Overlay(config.StandardOverlays...).Update(playCmd); err != nil {
		panic(err)
	}

	registerPlayFlags(playCmd)

	rootCmd.AddCommand(playCmd)
}
