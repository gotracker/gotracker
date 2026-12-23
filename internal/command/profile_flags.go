package command

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/heucuva/optional"
	"github.com/spf13/pflag"

	"github.com/gotracker/gotracker/internal/config"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/play"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/panning"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/quirks"
)

var interpolationNames = [...]string{
	sampling.Nearest: "nearest", sampling.Linear: "linear", sampling.Cubic: "cubic",
	sampling.SINC8LP: "sinc8lp", sampling.SINC8: "sinc8",
}

var paulaNames = [...]string{
	sampling.PaulaOff: "off", sampling.PaulaA500: "a500", sampling.PaulaA1200: "a1200",
	sampling.PaulaUnfiltered: "unfiltered", sampling.PaulaAuto: "auto",
}

var mixNames = [...]string{
	panning.Default: "song", panning.Compatible: "compatible", panning.CompatibleFT2: "ft2",
	panning.SoftBalance: "soft-balance", panning.Original: "original", panning.EqualPower: "equal-power",
}

type profileFlags struct {
	File                string `pflag:"profiles-file" env:"gotracker_profiles_file" usage:"YAML file with additional playback presets (GOTRACKER_PROFILES_FILE)"`
	Name                string `pflag:"profile" env:"playback_profile" usage:"playback preset, alias or player/platform pair (e.g. pt2/sb16)"`
	Player              string `pflag:"player" env:"player" usage:"tracker behavior and version (see 'gotracker players')"`
	Platform            string `pflag:"platform" env:"platform" usage:"audio card or rack (e.g. 4*covox or gus+sb16)"`
	Layout              string `pflag:"layout" env:"speaker_layout" usage:"output speakers: mono, stereo, headphones, quad, 5.1 or 7.1"`
	BassFeed            bool   `pflag:"bass-feed" env:"bass_feed" usage:"feed low-passed audio to the LFE speaker in 5.1 or 7.1"`
	UseHardwareLimits   bool   `pflag:"use-hardware-limits" env:"use_hardware_limits" usage:"limit Amiga playback to four PCM channels or GUS playback to 32 physical voices"`
	Interpolation       string `pflag:"interpolation" env:"interpolation" usage:"PCM interpolation: song, nearest, linear, cubic, sinc8lp or sinc8"`
	Paula               string `pflag:"paula" env:"paula" usage:"Paula model for Amiga platforms or eligible MODs: off, a500, a1200, unfiltered or auto"`
	Mix                 string `pflag:"mix-profile" env:"mix_profile" usage:"panning: song, compatible, ft2, soft-balance, original or equal-power"`
	Quirks              string `pflag:"quirks" env:"quirks" usage:"tracker quirks: song, none, ft2.10, st3.21, st3.21+modlimits, it212, it214 or openmpt-current"`
	LinearSlides        bool   `pflag:"linear-slides" env:"linear_slides" usage:"override the IT/XM linear frequency slides flag"`
	PreviousPeriod      bool   `pflag:"previous-period-uses-modified-period" env:"previous_period_uses_modified_period" usage:"use the modified pitch for the previous period"`
	PortaPeriod         bool   `pflag:"porta-to-note-uses-modified-period" env:"porta_to_note_uses_modified_period" usage:"use the modified pitch for portamento to note"`
	SkipMutedEffects    bool   `pflag:"skip-muted-effects" env:"skip_muted_effects" usage:"skip effect processing on muted channels"`
	FT2ZeroSpeed        bool   `pflag:"ft2-extended-zero-speed" env:"ft2_extended_zero_speed" usage:"use FT2 extended zero-speed behavior"`
	SoftPanning         bool   `pflag:"soft-panning" env:"soft_panning" usage:"use soft balance with the original mix profile"`
	SongReverb          bool   `pflag:"song-reverb" env:"song_reverb" usage:"force song reverb on or off instead of following channel effects"`
	SongReverbDepth     uint8  `pflag:"song-reverb-depth" env:"song_reverb_depth" usage:"song reverb depth (1-16, 0 = default)"`
	MaxPhysicalVoices   int    `pflag:"max-physical-voices" env:"max_physical_voices" usage:"limit physical voices (0 = unlimited)"`
	CubicInterpolation  bool   `pflag:"cubic-interpolation" env:"cubic_interpolation" usage:"override profile interpolation with cubic (false: linear)"`
	OPL3                bool   `pflag:"opl3" env:"opl3" usage:"use OPL3 for S3M AdLib instruments (nine mono channels with the ST3 driver)"`
	DualOPL2            bool   `pflag:"dual-opl2" env:"dual_opl2" usage:"use separate left and right OPL2 chips for S3M AdLib instruments"`
	OPL2Rhythm          bool   `pflag:"opl2-rhythm" env:"opl2_rhythm" usage:"use OPL2 rhythm mode for S3M percussion instead of OPL3"`
	RawMODPeriods       bool   `pflag:"raw-mod-periods" env:"raw_mod_periods" usage:"preserve raw MOD periods"`
	LegacyST3           bool   `pflag:"st3-driver" env:"st3_driver" usage:"compatibility alias for --player=st3.21 (false: default player)"`
	SBProStereo         bool   `pflag:"sbpro-stereo" env:"sbpro_stereo" usage:"honor the SB Pro stereo bit in ST3 driver mode (ignored by the original SB16)"`
	SoundBlasterFilter  bool   `pflag:"sound-blaster-filter" env:"sound_blaster_filter" usage:"force the low-pass filter on or off for Sound Blaster S3M PCM"`
	ITAllSubsongs       bool   `pflag:"it-all-subsongs" env:"it_all_subsongs" usage:"play all IT subsongs in sequence instead of just the selected song"`
	ITLongChannelOutput bool   `pflag:"it-long" env:"it_long" usage:"enable Impulse Tracker long channel display"`
	ITEnableNNA         bool   `pflag:"it-enable-nna" env:"it_enable_nna" usage:"enable Impulse Tracker New Note Actions"`
	SkipRowText         bool   `pflag:"skip-row-text" env:"skip_row_text" usage:"skip row text when not tracing (automatic for offline exports)"`
	LegacyPPQ           bool   `pflag:"legacy-ppq" env:"legacy_ppq" usage:"use legacy transport PPQ timing"`
}

func newProfileFlags() *config.Config[profileFlags] {
	defaults := play.DefaultProfile()
	base := defaults.Settings()
	return config.NewConfig(profileFlags{
		Name: defaults.Name, Platform: "default", Player: "default", CubicInterpolation: base.CubicInterpolation,
		Interpolation: "song", Paula: paulaNames[base.Paula], Mix: mixNames[base.MixProfile], Quirks: "song",
		OPL3: base.OpenMPTOPL3, ITAllSubsongs: base.ITAllSubsongs, ITEnableNNA: base.EnableNewNoteActions,
	})
}

func parseMode[Mode ~uint8](flag, value string, names []string) (Mode, error) {
	index := slices.Index(names, strings.ToLower(strings.TrimSpace(value)))
	if index < 0 {
		return 0, fmt.Errorf("unknown %s %q; choose from %s",
			flag,
			value,
			strings.Join(names, ", "))
	}

	return Mode(index), nil
}

func resolveModes(profile *play.PlaybackProfile, flags *pflag.FlagSet, options *config.Config[profileFlags]) error {
	cfg := options.Get()
	interpolation := options.OverridePriority(flags, "interpolation")
	cubic := options.OverridePriority(flags, "cubic-interpolation")
	paula := options.OverridePriority(flags, "paula")
	if interpolation != 0 || cubic != 0 {
		profile.Explicit.Interpolation = true
	}

	switch {
	case cubic != 0 && cubic == interpolation:
		return errors.New("choose either interpolation or cubic-interpolation, not both")
	case cubic > interpolation:
		mode := sampling.Linear
		if cfg.CubicInterpolation {
			mode = sampling.Cubic
		}

		profile.Interpolation.Set(mode)
	case interpolation != 0:
		if strings.EqualFold(strings.TrimSpace(cfg.Interpolation), "song") {
			profile.Interpolation.Reset()
		} else {
			mode, err := parseMode[sampling.Mode]("interpolation", cfg.Interpolation, interpolationNames[:])
			if err != nil {
				return err
			}
			profile.Interpolation.Set(mode)
		}
	}

	paulaOutput := profile.Player.IsScreamTracker() && profile.Platform.PaulaModel() != sampling.PaulaOff
	if max(cubic, interpolation) > paula && !paulaOutput {
		profile.Paula.Set(sampling.PaulaOff)
	} else if paula != 0 {
		model, err := parseMode[sampling.PaulaModel]("paula", cfg.Paula, paulaNames[:])
		if err != nil {
			return err
		}

		profile.Paula.Set(model)
	}

	mixPriority := options.OverridePriority(flags, "mix-profile")
	softPriority := options.OverridePriority(flags, "soft-panning")
	if softPriority > mixPriority {
		profile.Mix = panning.Original
	} else if mixPriority != 0 {
		mix, err := parseMode[panning.MixProfile]("mix-profile", cfg.Mix, mixNames[:])
		if err != nil {
			return err
		}

		profile.Mix = mix
	}

	if softPriority != 0 && profile.Mix == panning.Original {
		profile.SoftPanning.Set(cfg.SoftPanning)
	} else if softPriority != 0 && softPriority == mixPriority {
		return errors.New("soft-panning requires mix-profile=original")
	}

	if options.Overridden(flags, "quirks") {
		profile.Quirks = quirks.Profile(strings.ToLower(strings.TrimSpace(cfg.Quirks)))
		switch profile.Quirks {
		case "song":
			profile.Quirks = ""
		case "none":
		default:
			if _, ok := quirks.Get(profile.Quirks); !ok {
				return fmt.Errorf("unknown tracker quirks %q",
					cfg.Quirks)
			}
		}
	}

	return nil
}

func resolveTarget(profile *play.PlaybackProfile, flags *pflag.FlagSet, options *config.Config[profileFlags]) error {
	cfg := options.Get()
	player := options.OverridePriority(flags, "player")
	legacy := options.OverridePriority(flags, "st3-driver")
	if legacy > player {
		if cfg.LegacyST3 {
			profile.SelectPlayer(settings.PlayerST321)
		} else {
			profile.Player = settings.PlayerOpenMPT
		}
	} else if player != 0 {
		selection, err := play.LookupTarget("player", cfg.Player, play.Players)
		if err != nil {
			return err
		}

		profile.SelectPlayer(selection.Value)
	}

	if options.Overridden(flags, "platform") {
		return profile.SelectCards(cfg.Platform)
	}

	return nil
}

func resolvePlayback(flags *pflag.FlagSet, options *config.Config[profileFlags], output *config.Config[deviceCommon.Settings]) (play.PlaybackProfile, deviceCommon.Settings, error) {
	cfg := options.Get()
	custom, err := loadProfiles(cfg.File)
	if err != nil {
		return play.PlaybackProfile{}, deviceCommon.Settings{}, err
	}

	profile, err := custom.lookup(cfg.Name)
	if err != nil {
		return play.PlaybackProfile{}, deviceCommon.Settings{}, err
	}

	return applyPlayback(profile, flags, options, output)
}

func applyPlayback(profile play.PlaybackProfile, flags *pflag.FlagSet, options *config.Config[profileFlags], output *config.Config[deviceCommon.Settings]) (play.PlaybackProfile, deviceCommon.Settings, error) {
	cfg := options.Get()
	if err := resolveTarget(&profile, flags, options); err != nil {
		return play.PlaybackProfile{}, deviceCommon.Settings{}, err
	}

	fmPriority := func(name string, dest *optional.Value[bool], enabled bool) int {
		priority := options.OverridePriority(flags, name)
		if priority != 0 {
			dest.Set(enabled)
		}

		if !enabled {
			return 0
		}

		return priority
	}

	stereo := fmPriority("opl3", &profile.OPL3, cfg.OPL3)
	dual := fmPriority("dual-opl2", &profile.DualOPL2, cfg.DualOPL2)
	rhythm := fmPriority("opl2-rhythm", &profile.OPL2Rhythm, cfg.OPL2Rhythm)
	if top := max(stereo, dual, rhythm); top != 0 {
		if stereo == top && (dual == top || rhythm == top) || dual == top && rhythm == top {
			return play.PlaybackProfile{}, deviceCommon.Settings{}, errors.New("enable only one of opl3, dual-opl2 and opl2-rhythm per layer")
		}

		profile.OPL3.Set(stereo == top)
		profile.DualOPL2.Set(dual == top)
		profile.OPL2Rhythm.Set(rhythm == top)
	}

	setBool := func(name string, dest *optional.Value[bool], value bool) {
		if options.Overridden(flags, name) {
			dest.Set(value)
		}
	}

	setBool("raw-mod-periods", &profile.RawMODPeriods, cfg.RawMODPeriods)
	setBool("use-hardware-limits", &profile.UseHardwareLimits, cfg.UseHardwareLimits)
	setBool("sbpro-stereo", &profile.SBProStereo, cfg.SBProStereo)
	setBool("sound-blaster-filter", &profile.FilterOverride, cfg.SoundBlasterFilter)
	setBool("it-all-subsongs", &profile.ITAllSubsongs, cfg.ITAllSubsongs)
	setBool("it-long", &profile.ITLongChannelOutput, cfg.ITLongChannelOutput)
	setBool("it-enable-nna", &profile.ITEnableNNA, cfg.ITEnableNNA)
	setBool("skip-row-text", &profile.SkipRowText, cfg.SkipRowText)
	setBool("legacy-ppq", &profile.LegacyPPQ, cfg.LegacyPPQ)
	setBool("linear-slides", &profile.LinearSlides, cfg.LinearSlides)
	setBool("previous-period-uses-modified-period", &profile.PreviousPeriod, cfg.PreviousPeriod)
	setBool("porta-to-note-uses-modified-period", &profile.PortaPeriod, cfg.PortaPeriod)
	setBool("skip-muted-effects", &profile.SkipMutedEffects, cfg.SkipMutedEffects)
	setBool("ft2-extended-zero-speed", &profile.FT2ZeroSpeed, cfg.FT2ZeroSpeed)
	setBool("song-reverb", &profile.SongReverb, cfg.SongReverb)
	if options.Overridden(flags, "song-reverb-depth") {
		if cfg.SongReverbDepth > 16 {
			return play.PlaybackProfile{}, deviceCommon.Settings{}, errors.New("song-reverb-depth must be between 0 and 16")
		}

		profile.SongReverbDepth.Set(cfg.SongReverbDepth)
	}

	if options.Overridden(flags, "max-physical-voices") {
		if cfg.MaxPhysicalVoices < 0 {
			return play.PlaybackProfile{}, deviceCommon.Settings{}, errors.New("max-physical-voices cannot be negative")
		}

		profile.MaxPhysicalVoices.Set(cfg.MaxPhysicalVoices)
	}

	if err := resolveModes(&profile, flags, options); err != nil {
		return play.PlaybackProfile{}, deviceCommon.Settings{}, err
	}

	out := *output.Get()
	layoutPriority := options.OverridePriority(flags, "layout")
	channelsPriority := output.OverridePriority(flags, "channels")
	if layoutPriority != 0 {
		profile.Layout = strings.ToLower(strings.TrimSpace(cfg.Layout))
		if mixing.SpeakerCount(profile.Layout) == 0 {
			return play.PlaybackProfile{}, out, fmt.Errorf("unknown speaker layout %q",
				cfg.Layout)
		}
	}

	if channelsPriority > layoutPriority {
		profile.Layout = ""
	} else if profile.Layout != "" {
		count := mixing.SpeakerCount(profile.Layout)
		if channelsPriority != 0 && channelsPriority == layoutPriority && count != out.Channels {
			return play.PlaybackProfile{}, out, errors.New("channels conflicts with speaker layout")
		}

		out.Channels = count
	}

	if channelsPriority != 0 && mixing.SpeakerMask(out.Channels) == 0 {
		return play.PlaybackProfile{}, out, errors.New("expected 1, 2, 4, 6 or 8 channels")
	}

	if options.Overridden(flags, "bass-feed") {
		profile.BassFeed = cfg.BassFeed
	} else if out.Channels < 6 {
		profile.BassFeed = false
	}

	if profile.BassFeed && out.Channels < 6 {
		return play.PlaybackProfile{}, out, errors.New("bass-feed requires 5.1 or 7.1 output")
	}

	if !output.Overridden(flags, "sample-rate") {
		out.SamplesPerSecond = profile.SamplesPerSecond
	}

	if !output.Overridden(flags, "stereo-separation") {
		out.StereoSeparation = profile.StereoSeparation
	}

	if !output.Overridden(flags, "wav-format-ex") {
		out.WAVFormatEx = profile.WAVFormatEx
	}

	return profile, out, nil
}
