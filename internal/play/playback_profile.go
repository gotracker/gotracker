package play

import (
	"fmt"
	"slices"
	"strings"

	"github.com/heucuva/optional"

	"github.com/gotracker/playback/mixing/panning"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/quirks"
)

type PlaybackProfile struct {
	Name                string
	Aliases             []string
	Description         string
	Player              settings.Player
	Platform            settings.Platform
	Cards               []settings.Platform
	CardMap             []int
	Layout              string
	BassFeed            bool
	UseHardwareLimits   optional.Value[bool]
	OPL3                optional.Value[bool]
	DualOPL2            optional.Value[bool]
	ITAllSubsongs       optional.Value[bool]
	ITLongChannelOutput optional.Value[bool]
	ITEnableNNA         optional.Value[bool]
	SkipRowText         optional.Value[bool]
	LegacyPPQ           optional.Value[bool]
	WAVFormatEx         bool
	SamplesPerSecond    int
	StereoSeparation    int
	legacyPCM           bool
	Explicit            ProfileOverrides
	Interpolation       optional.Value[sampling.Mode]
	Paula               optional.Value[sampling.PaulaModel]
	RawMODPeriods       optional.Value[bool]
	SoundBlasterFilter  optional.Value[bool]
	SBProStereo         optional.Value[bool]
	FilterOverride      optional.Value[bool]
	OPL2Rhythm          optional.Value[bool]
	Mix                 panning.MixProfile
	SoftPanning         optional.Value[bool]
	SongReverb          optional.Value[bool]
	SongReverbDepth     optional.Value[uint8]
	MaxPhysicalVoices   optional.Value[int]
	Quirks              quirks.Profile
	LinearSlides        optional.Value[bool]
	PreviousPeriod      optional.Value[bool]
	PortaPeriod         optional.Value[bool]
	SkipMutedEffects    optional.Value[bool]
	FT2ZeroSpeed        optional.Value[bool]
}

func (p PlaybackProfile) named(name, description string, aliases ...string) PlaybackProfile {
	p.Name, p.Description, p.Aliases = name, description, aliases
	return p
}

func DefaultProfile() PlaybackProfile {
	return PlaybackProfile{
		Player:           settings.PlayerOpenMPT,
		WAVFormatEx:      true,
		SamplesPerSecond: 48000,
		StereoSeparation: 100,
	}.named("default", "Song-defined mixing, adaptive sinc PCM, A1200 on eligible MODs and stereo OPL3", "openmpt", "openmpt/current", "modern")
}

func (p *PlaybackProfile) SelectPlayer(player settings.Player) {
	replace := p.Player != settings.PlayerOpenMPT && p.Player != settings.PlayerDefault
	p.Player = player
	defaults := settings.UserSettings{Player: player, Platform: p.Platform}
	defaults.ApplyPlayerDefaults()
	defaults.ApplyPlatformDefaults()
	if profile, set := defaults.Quirks.Profile.Get(); !p.Explicit.Quirks && (set || replace) {
		p.Quirks = quirks.Profile(profile)
	}

	if !p.Explicit.Mix && (defaults.MixProfile != panning.Default || replace) {
		p.Mix = defaults.MixProfile
	}

	if !p.Explicit.Interpolation {
		if defaults.Resampler.OverridesMetadata() {
			p.Interpolation.Set(defaults.Resampler.Mode())
		} else if replace {
			p.Interpolation.Reset()
		}
	}
}

func (p *PlaybackProfile) SelectPlatform(platform settings.Platform) {
	p.Cards, p.CardMap = nil, nil
	if !p.Explicit.Interpolation && (platform.IsGUS() || p.Platform.IsGUS()) {
		defaults := settings.UserSettings{Player: p.Player, Platform: platform}
		defaults.ApplyPlayerDefaults()
		defaults.ApplyPlatformDefaults()
		p.Interpolation.Reset()
		if defaults.Resampler.OverridesMetadata() {
			p.Interpolation.Set(defaults.Resampler.Mode())
		}
	}

	p.Platform = platform
	if !p.Explicit.Paula {
		p.Paula.Reset()
	}

	if !p.Explicit.FM {
		p.OPL3.Reset()
		p.DualOPL2.Reset()
		p.OPL2Rhythm.Reset()
	}

	p.SoundBlasterFilter.Reset()
}

func PlaybackProfiles() []PlaybackProfile {
	return playbackProfiles(false)
}

func ProfileSuggestions(prefix string) []PlaybackProfile {
	return playbackProfiles(strings.Contains(prefix, "/"))
}

func playbackProfiles(includeUnlisted bool) []PlaybackProfile {
	base := DefaultProfile()

	legacy := base
	legacy.OPL3.Set(false)
	legacy.ITAllSubsongs.Set(false)
	legacy.WAVFormatEx = false
	legacy.SamplesPerSecond, legacy.StereoSeparation = 44100, 50
	legacy.legacyPCM = true

	amiga := base
	amiga.SelectPlayer(settings.PlayerPT2)
	amiga.Platform = settings.PlatformA500

	amiga1200 := amiga
	amiga1200.Platform = settings.PlatformA1200

	unfiltered := amiga
	unfiltered.Paula.Set(sampling.PaulaUnfiltered)

	st3 := base
	st3.SelectPlayer(settings.PlayerST321)

	pro1 := st3
	pro1.Platform = settings.PlatformSBPro1

	pro2 := st3
	pro2.Platform = settings.PlatformSBPro2

	sb16 := st3
	sb16.Platform = settings.PlatformSB16

	st3A500 := st3
	st3A500.Platform = settings.PlatformA500

	st3A1200 := st3
	st3A1200.Platform = settings.PlatformA1200

	rhythm := base
	rhythm.Quirks = quirks.ProfileST321
	rhythm.Interpolation.Set(sampling.Nearest)
	rhythm.SoundBlasterFilter.Set(true)
	rhythm.OPL3.Set(false)
	rhythm.OPL2Rhythm.Set(true)

	ft2 := base
	ft2.SelectPlayer(settings.PlayerFT210)

	it := base
	it.SelectPlayer(settings.PlayerIT214)

	itOld := base
	itOld.SelectPlayer(settings.PlayerIT212)

	cubic := base
	cubic.Interpolation.Set(sampling.Cubic)
	cubic.Explicit.Interpolation = true

	sinc := base
	sinc.Interpolation.Set(sampling.SINC8LP)
	sinc.Explicit.Interpolation = true

	fixed := base
	fixed.Interpolation.Set(sampling.SINC8)
	fixed.Explicit.Interpolation = true

	headphones := base
	headphones.Mix, headphones.StereoSeparation = panning.SoftBalance, 35
	headphones.Explicit.Mix = true

	profiles := []PlaybackProfile{
		base,
		legacy.named("gotracker/legacy", "Linear fallback, OPL2, one IT subsong and classic PCM WAV headers", "legacy"),
		amiga.named("protracker-2/amiga-500", "ProTracker 2 on Amiga 500: Paula A500, raw periods and fixed LRRL stereo", "pt2", "pt2/a500", "protracker-2-amiga-500"),
		pro2.named("scream-tracker-3/sound-blaster-pro-2", "ST3.21, stereo PCM, nine AdLib channels on OPL3 and song-requested filtering", "st3/sb-pro-2", "st3/sb-pro", "st3", "scream-tracker-3/sound-blaster-pro"),
		ft2.named("fasttracker-2/dos", "FastTracker 2.10, FT2 panning and full stereo", "ft2", "ft2.10"),
		it.named("impulse-tracker/2.14", "IT 2.14, linear PCM, full stereo and one subsong", "it214", "it"),
		sinc.named("studio/sinc8lp", "Adaptive anti-aliased eight-tap PCM", "sinc", "sinc8lp", "studio/hifi"),
		headphones.named("studio/headphones", "Soft panning and 35% stereo separation", "headphones"),
	}
	if !includeUnlisted {
		return profiles
	}

	return append(profiles,
		amiga1200.named("protracker-2/amiga-1200", "ProTracker 2 on Amiga 1200: Paula A1200, raw periods and fixed LRRL stereo", "pt2/a1200", "protracker-2-amiga-1200"),
		unfiltered.named("protracker-2/unfiltered", "Unfiltered Paula, raw periods and fixed LRRL stereo", "pt2/unfiltered"),
		pro1.named("scream-tracker-3/sound-blaster-pro-1", "ST3.21, nearest PCM, dual OPL2 and song-requested Sound Blaster filtering", "st3/sb-pro-1"),
		st3A500.named("scream-tracker-3/amiga-500", "ST3.21 software mixing through A500 Paula, without AdLib", "st3/a500"),
		st3A1200.named("scream-tracker-3/amiga-1200", "ST3.21 software mixing through A1200 Paula, without AdLib", "st3/a1200"),
		sb16.named("scream-tracker-3/sound-blaster-16", "ST3.21 Sound Blaster driver, 8-bit mono DMA and nine AdLib channels on OPL3", "st3/sb16", "st3/opl3", "scream-tracker-3/opl3"),
		rhythm.named("scream-tracker-3/opl2-rhythm", "ST3.21 with OPL2 percussion and Sound Blaster filtering", "st3/rhythm"),
		itOld.named("impulse-tracker/2.12", "IT 2.12, nearest PCM, full stereo and one subsong", "it212"),
		cubic.named("studio/cubic", "Four-point cubic PCM", "cubic"),
		fixed.named("studio/sinc8", "Fixed eight-tap PCM", "sinc8"),
	)
}

func BuiltinProfile(name string) (PlaybackProfile, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, profile := range playbackProfiles(true) {
		if key == profile.Name || slices.Contains(profile.Aliases, key) {
			return profile, true
		}
	}

	family, card, ok := strings.Cut(key, "/")
	if ok && (family == "st3" || family == "scream-tracker-3") {
		platform, err := LookupTarget("platform", card, Platforms)
		if err == nil && platform.Value != settings.PlatformDefault && platform.Name() == card {
			profile := targetProfile(settings.PlayerST321, platform.Value)
			return profile.named("scream-tracker-3/"+card, "ST3.21 with native "+card+" hardware settings", "st3/"+card), true
		}
	}

	return PlaybackProfile{}, false
}

func targetProfile(player settings.Player, platform settings.Platform) PlaybackProfile {
	profile := DefaultProfile()
	profile.SelectPlayer(player)
	profile.SelectPlatform(platform)
	return profile
}

func LookupProfile(name string) (PlaybackProfile, error) {
	if profile, ok := BuiltinProfile(name); ok {
		return profile, nil
	}

	key := strings.ToLower(strings.TrimSpace(name))
	family, card, ok := strings.Cut(key, "/")
	if !ok {
		return PlaybackProfile{}, fmt.Errorf("unknown playback profile %q; run 'gotracker profiles' to list names",
			name)
	}

	player, err := LookupTarget("player", family, Players)
	if err != nil {
		return PlaybackProfile{}, err
	}

	profile := DefaultProfile()
	profile.SelectPlayer(player.Value)
	if err := profile.SelectCards(card); err != nil {
		return PlaybackProfile{}, err
	}

	return profile.named(key, player.Name()+" on "+profile.CardName()), nil
}

func (p PlaybackProfile) resetPlayback(us *settings.UserSettings) {
	us.Reset()
	us.Player = settings.PlayerOpenMPT
	us.ApplyPlayerDefaults()
	if p.legacyPCM {
		us.Resampler, us.Paula = nil, sampling.PaulaOff
	}
}

func (p PlaybackProfile) Settings() settings.UserSettings {
	var us settings.UserSettings
	p.resetPlayback(&us)
	p.apply(&us)
	p.applyIT(&us)
	return us
}

func applyOverride[T any](dest *T, source optional.Value[T]) {
	if value, set := source.Get(); set {
		*dest = value
	}
}

func (p PlaybackProfile) applyIT(us *settings.UserSettings) {
	applyOverride(&us.LongChannelOutput, p.ITLongChannelOutput)
	applyOverride(&us.EnableNewNoteActions, p.ITEnableNNA)
}

func (p PlaybackProfile) apply(us *settings.UserSettings) {
	songQuirks, songMix, songResampler := us.Quirks.Profile, us.MixProfile, us.Resampler
	us.Platform, us.Player = p.Platform, p.Player
	us.Cards, us.CardMap = p.Cards, p.CardMap
	us.ApplyPlayerDefaults()
	us.ApplyPlatformDefaults()
	applyOverride(&us.UseHardwareLimits, p.UseHardwareLimits)
	if p.Quirks != "" {
		us.Quirks.Profile.Set(string(p.Quirks))
	} else {
		us.Quirks.Profile = songQuirks
	}

	quirk := &us.Quirks
	quirk.LinearSlidesOverride = optional.Coalesce(p.LinearSlides, quirk.LinearSlidesOverride)
	quirk.PreviousPeriodUsesModifiedPeriodOverride = optional.Coalesce(p.PreviousPeriod, quirk.PreviousPeriodUsesModifiedPeriodOverride)
	quirk.PortaToNoteUsesModifiedPeriodOverride = optional.Coalesce(p.PortaPeriod, quirk.PortaToNoteUsesModifiedPeriodOverride)
	quirk.DoNotProcessEffectsOnMutedChannelsOverride = optional.Coalesce(p.SkipMutedEffects, quirk.DoNotProcessEffectsOnMutedChannelsOverride)
	quirk.FT2ExtendedZeroSpeedOverride = optional.Coalesce(p.FT2ZeroSpeed, quirk.FT2ExtendedZeroSpeedOverride)

	us.SongReverbOverride = optional.Coalesce(p.SongReverb, us.SongReverbOverride)
	applyOverride(&us.SongReverb, p.SongReverb)
	applyOverride(&us.SongReverbDepth, p.SongReverbDepth)
	applyOverride(&us.VoiceBudget.MaxPhysical, p.MaxPhysicalVoices)
	applyOverride(&us.SoftPanning, p.SoftPanning)
	applyOverride(&us.RawMODPeriods, p.RawMODPeriods)
	p.applyCard(us)
	applyOverride(&us.ITAllSubsongs, p.ITAllSubsongs)
	applyOverride(&us.SkipRowText, p.SkipRowText)
	applyOverride(&us.Transport.LegacyPPQ, p.LegacyPPQ)
	if p.Mix != panning.Default {
		us.MixProfile = p.Mix
	} else {
		us.MixProfile = songMix
	}

	if len(p.Cards) > 1 && p.Platform.IsGUS() && !p.Explicit.Interpolation {
		us.ConfigureCard = p.applyCard
		return
	}

	if mode, set := p.Interpolation.Get(); set {
		if !p.Paula.IsSet() && p.Platform.PaulaModel() == sampling.PaulaOff {
			us.Paula = sampling.PaulaOff
		}

		us.CubicInterpolation = mode == sampling.Cubic
		us.Resampler = sampling.NewResamplerOverride(mode)
	} else {
		us.Resampler = songResampler
	}

	if len(p.Cards) > 1 {
		resampler := us.Resampler
		us.ConfigureCard = func(card *settings.UserSettings) {
			p.applyCard(card)
			if p.Explicit.Interpolation {
				card.Resampler = resampler
			}
		}
	}
}

func (p PlaybackProfile) applyCard(us *settings.UserSettings) {
	applyOverride(&us.Paula, p.Paula)
	applyOverride(&us.SoundBlasterFilter, p.SoundBlasterFilter)
	applyOverride(&us.SBProStereo, p.SBProStereo)
	us.SoundBlasterFilterOverride = optional.Coalesce(p.FilterOverride, us.SoundBlasterFilterOverride)
	applyOverride(&us.SoundBlasterFilter, p.FilterOverride)
	applyOverride(&us.DualOPL2, p.DualOPL2)
	applyOverride(&us.OPL2Rhythm, p.OPL2Rhythm)
	applyOverride(&us.OpenMPTOPL3, p.OPL3)
}
