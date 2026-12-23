package command

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/play"
)

var profilesCmd = &cobra.Command{
	Use:   "profiles [name]",
	Short: "List playback presets or inspect a preset or player/platform pair",
	Args:  cobra.MaximumNArgs(1),
	ValidArgsFunction: func(cmd *cobra.Command, args []string, prefix string) ([]string, cobra.ShellCompDirective) {
		if len(args) != 0 {
			return nil, cobra.ShellCompDirectiveNoFileComp
		}

		return completeProfile(cmd, args, prefix)
	},
	RunE: func(cmd *cobra.Command, args []string) error {
		custom, err := commandProfiles(cmd)
		if err != nil {
			return err
		}

		profiles := append(play.PlaybackProfiles(), custom...)
		if len(args) == 1 {
			selected, err := custom.lookup(args[0])
			if err != nil {
				return err
			}

			profiles = []play.PlaybackProfile{selected}
		}

		out := cmd.OutOrStdout()
		for _, profile := range profiles {
			label := profile.Name
			if len(profile.Aliases) != 0 {
				label += " (" + strings.Join(profile.Aliases, ", ") + ")"
			}

			fmt.Fprintf(out, "%s: %s\n",
				label,
				profile.Description)
			if len(args) == 1 {
				base := profile.Settings()
				interpolation, tracker := "song", string(profile.Quirks)
				if mode, set := profile.Interpolation.Get(); set {
					interpolation = interpolationNames[mode]
				}

				if tracker == "" {
					tracker = "song"
				}

				fmt.Fprintf(out, "  interpolation: %s\n  mix-profile: %s\n  quirks: %s\n  paula: %s\n",
					interpolation,
					mixNames[profile.Mix],
					tracker,
					paulaNames[base.Paula])
				if !profile.Interpolation.IsSet() {
					fmt.Fprintf(out, "  interpolation-fallback: %s\n",
						interpolationNames[base.Resampler.Mode()])
				}

				fmt.Fprintf(out, "  sample-rate: %d\n",
					profile.SamplesPerSecond)
				platform := profile.CardName()
				if profile.Layout != "" {
					fmt.Fprintf(out, "  layout: %s\n  bass-feed: %t\n",
						profile.Layout,
						profile.BassFeed)
				}

				if len(profile.CardMap) != 0 {
					fmt.Fprintf(out, "  card-map: %v\n",
						profile.CardMap)
				}

				fmt.Fprintf(out, "  player: %s\n  platform: %s\n  use-hardware-limits: %t\n",
					base.Player,
					platform,
					base.UseHardwareLimits)
				if base.Player.IsScreamTracker() && base.Platform.UsesST3SoundBlaster() {
					fmt.Fprintf(out, "  sbpro-stereo: %t\n",
						base.SBProStereo)
				}

				fmt.Fprintf(out, "  raw-mod-periods: %t\n  sound-blaster-filter: %t\n  dual-opl2: %t\n  opl2-rhythm: %t\n",
					base.RawMODPeriods,
					base.SoundBlasterFilter,
					base.DualOPL2,
					base.OPL2Rhythm)
				fmt.Fprintf(out, "  stereo-separation: %d%%\n  opl3: %t\n  it-all-subsongs: %t\n  wav-format-ex: %t\n",
					profile.StereoSeparation,
					base.OpenMPTOPL3,
					base.ITAllSubsongs,
					profile.WAVFormatEx)
			}
		}

		return nil
	},
}

func commandProfiles(cmd *cobra.Command) (profileCatalog, error) {
	if flag := cmd.Flags().Lookup("profiles-file"); flag != nil {
		return loadProfiles(flag.Value.String())
	}

	return nil, nil
}

func completeProfile(cmd *cobra.Command, _ []string, prefix string) ([]string, cobra.ShellCompDirective) {
	custom, err := commandProfiles(cmd)
	if err != nil {
		return nil, cobra.ShellCompDirectiveError
	}

	prefix = strings.ToLower(prefix)
	var names []string
	seen := make(map[string]bool)
	add := func(name, description string) {
		if !seen[name] && strings.HasPrefix(name, prefix) {
			names = append(names, name+"\t"+description)
			seen[name] = true
		}
	}

	for _, profile := range append(play.ProfileSuggestions(prefix), custom...) {
		for _, name := range append([]string{profile.Name}, profile.Aliases...) {
			add(name, profile.Description)
		}
	}

	if player, cards, ok := strings.Cut(prefix, "/"); ok {
		if _, err := play.LookupTarget("player", player, play.Players); err == nil {
			group := cards[:strings.LastIndexAny(cards, "+*")+1]
			for _, platform := range play.Platforms {
				add(player+"/"+group+platform.Name(), platform.Description)
			}
		}
	}

	return names, cobra.ShellCompDirectiveNoFileComp
}

func init() {
	rootCmd.AddCommand(profilesCmd)
}
