package command

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"
	"go.yaml.in/yaml/v3"

	"github.com/gotracker/gotracker/internal/config"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/play"
)

type profileDefinition struct {
	Extends     string               `yaml:"extends"`
	Description string               `yaml:"description"`
	Aliases     []string             `yaml:"aliases"`
	CardMap     []int                `yaml:"card-map"`
	Options     map[string]yaml.Node `yaml:",inline"`
}

func (definition profileDefinition) apply(name string, base play.PlaybackProfile) (play.PlaybackProfile, error) {
	cmd := &cobra.Command{}
	options := newProfileFlags()
	if err := options.Overlay(config.PFlags).Update(cmd); err != nil {
		return play.PlaybackProfile{}, err
	}

	flags := cmd.PersistentFlags()
	output := config.NewConfig(deviceCommon.Settings{})
	flags.IntVar(&output.Values.SamplesPerSecond, "sample-rate", 0, "")
	flags.IntVar(&output.Values.StereoSeparation, "stereo-separation", 0, "")
	flags.BoolVar(&output.Values.WAVFormatEx, "wav-format-ex", false, "")
	for key, value := range definition.Options {
		if key == "profile" || key == "profiles-file" || flags.Lookup(key) == nil {
			return play.PlaybackProfile{}, fmt.Errorf("unknown profile setting %q",
				key)
		}

		if value.Kind != yaml.ScalarNode || value.ShortTag() == "!!null" {
			return play.PlaybackProfile{}, fmt.Errorf("expected a value for %q",
				key)
		}

		if err := flags.Set(key, value.Value); err != nil {
			return play.PlaybackProfile{}, err
		}
	}

	profile, out, err := applyPlayback(base, flags, options, output)
	if err != nil {
		return play.PlaybackProfile{}, err
	}

	if out.SamplesPerSecond <= 0 || out.StereoSeparation < 0 || out.StereoSeparation > 100 {
		return play.PlaybackProfile{}, errors.New("expected positive sample-rate and stereo-separation between 0 and 100")
	}

	profile.Name, profile.Aliases, profile.Description = name, definition.Aliases, definition.Description
	if definition.CardMap != nil {
		profile.CardMap = definition.CardMap
		user := profile.Settings()
		if _, err := user.CardAssignments(0); err != nil {
			return play.PlaybackProfile{}, err
		}
	}

	explicit := &profile.Explicit
	explicit.Interpolation = explicit.Interpolation || flags.Changed("interpolation") || flags.Changed("cubic-interpolation")
	explicit.Mix = explicit.Mix || flags.Changed("mix-profile") || flags.Changed("soft-panning")
	explicit.Quirks = explicit.Quirks || flags.Changed("quirks")
	explicit.Paula = explicit.Paula || flags.Changed("paula")
	explicit.FM = explicit.FM || flags.Changed("opl3") || flags.Changed("dual-opl2") || flags.Changed("opl2-rhythm")
	if profile.Description == "" {
		profile.Description = "Based on " + base.Name
	}

	profile.SamplesPerSecond, profile.StereoSeparation, profile.WAVFormatEx = out.SamplesPerSecond, out.StereoSeparation, out.WAVFormatEx
	return profile, nil
}
