package play

import (
	"fmt"
	"slices"
	"strings"

	"github.com/gotracker/playback/player/machine/settings"
)

type PlaybackTarget[T ~string] struct {
	Value       T
	Aliases     []string
	Description string
}

var Platforms = []PlaybackTarget[settings.Platform]{
	{settings.PlatformDefault, nil, "Use the default audio hardware settings"},
	{settings.PlatformA500, nil, "Amiga 500: Paula, no AdLib"},
	{settings.PlatformA1200, nil, "Amiga 1200: Paula, no AdLib"},
	{settings.PlatformGUS, []string{"gravis-ultrasound", "gus-classic", "ultrasound"}, "Gravis UltraSound Classic: GF1, voice-dependent stereo PCM, no FM"},
	{settings.PlatformGUSMax, []string{"gusmax", "gravis-ultrasound-max"}, "Gravis UltraSound MAX: GF1 tracker playback, not the MAX codec; no FM"},
	{settings.PlatformGUSPnP, []string{"guspnp", "interwave", "gravis-ultrasound-pnp"}, "Gravis UltraSound Plug & Play: InterWave with sample RAM, 44.1 kHz stereo, no FM"},
	{settings.PlatformPAS, []string{"pas8", "pro-audiospectrum", "proaudiospectrum"}, "Media Vision Pro AudioSpectrum: native 8-bit stereo PCM and dual OPL2"},
	{settings.PlatformPAS16, []string{"pas-16", "pro-audiospectrum-16", "proaudiospectrum16"}, "Media Vision Pro AudioSpectrum 16: native 16-bit stereo PCM and OPL3, not SB compatibility mode"},
	{settings.PlatformSB1, []string{"sb1.0", "sb1.5", "sb-1", "sound-blaster-1"}, "Sound Blaster 1.x: 8-bit mono PCM at 21.7 kHz and OPL2"},
	{settings.PlatformSB2, []string{"sb2.0", "sb-2", "sound-blaster-2"}, "Sound Blaster 2.0: high-speed 8-bit mono PCM at 43.5 kHz and OPL2"},
	{settings.PlatformSBPro1, nil, "Sound Blaster Pro 1.0: dual OPL2, Pro stereo and song-requested PCM filtering"},
	{settings.PlatformSBPro2, []string{"sb-pro"}, "Sound Blaster Pro 2.0: OPL3, Pro stereo and song-requested PCM filtering"},
	{settings.PlatformSB16, nil, "Sound Blaster 16: OPL3, no Pro stereo or Pro PCM filter"},
	{settings.PlatformAWE32, []string{"awe-32", "sb-awe32"}, "Sound Blaster AWE32: 16-bit stereo PCM and OPL3, no EMU8000 synthesis"},
	{settings.PlatformAWE64, []string{"awe-64", "sb-awe64"}, "Sound Blaster AWE64: 16-bit stereo PCM, OPL3 approximation of CQM, no EMU8000 synthesis"},
	{settings.PlatformAdLib, []string{"ad-lib"}, "AdLib: mono OPL2 only, no digital PCM"},
	{settings.PlatformAdLibGold, []string{"adlibgold", "adlib-gold-1000"}, "AdLib Gold 1000: 12-bit stereo PCM and OPL3"},
	{settings.PlatformWSS, []string{"windows-sound-system", "ad1848"}, "Microsoft Windows Sound System: 48 kHz 16-bit stereo PCM and OPL3"},
	{settings.PlatformES488, nil, "ESS AudioDrive ES488: 12-bit mono PCM (modeled at 44.1 kHz) and external OPL2"},
	{settings.PlatformES688, nil, "ESS AudioDrive ES688: 44.1 kHz 16-bit stereo PCM and external OPL3"},
	{settings.PlatformES1488, nil, "ESS AudioDrive ES1488: assumes ES488 mono PCM, uses OPL3 for stereo ESFM"},
	{settings.PlatformESS, []string{"audiodrive", "ess-audiodrive", "es1688", "es1698", "es1788"}, "ESS AudioDrive ES1688: 44.1 kHz 16-bit stereo PCM and an OPL3 approximation of ESFM"},
	{settings.PlatformES1868, []string{"es1878", "es1887", "es1888"}, "ESS AudioDrive ES1868: 16-bit stereo PCM at about 44,191 Hz and an OPL3 approximation of ESFM"},
	{settings.PlatformES1869, []string{"es1879", "es1898", "es1938", "es1946", "solo-1", "solo1", "solo-1e", "solo1e"}, "ESS AudioDrive ES1869 / Solo-1: 48 kHz 16-bit stereo PCM and an OPL3 approximation of ESFM"},
	{settings.PlatformES1968, []string{"es1948", "es1978", "es1980", "es1983", "es1988", "es1989", "maestro", "maestro-2", "allegro"}, "ESS Maestro / Allegro: native 48 kHz 16-bit stereo PCM only, no FM"},
	{settings.PlatformCrystal, []string{"cs4232", "crystal-audio"}, "Crystal CS4232 with OPL3: 48 kHz 16-bit stereo PCM"},
	{settings.PlatformSoundscape, []string{"ensoniq-soundscape", "ensonic-soundscape", "soundscape-s2000", "s2000"}, "Ensoniq Soundscape S-2000: 48 kHz 16-bit stereo PCM; OPL2 approximation of AdLib support, no OTTO ROM"},
	{settings.PlatformCovox, []string{"speech-thing", "covox-speech-thing"}, "Covox Speech Thing: software-timed 22.05 kHz 8-bit mono PCM, no FM"},
	{settings.PlatformDisney, []string{"dss", "disney-sound-source"}, "Disney Sound Source: 7 kHz 8-bit mono PCM, no FM"},
}

var Players = []PlaybackTarget[settings.Player]{
	{settings.PlayerOpenMPT, []string{"default"}, "Song-defined mixing and adaptive PCM interpolation"},
	{settings.PlayerOpenMPT120, nil, "1.20 IT song features: sample restart on portamento"},
	{settings.PlayerOpenMPT126, nil, "1.26 IT song features: legacy multi-sample portamento"},
	{settings.PlayerOpenMPT130, nil, "1.30 IT song features: legacy combined portamento"},
	{settings.PlayerOpenMPT132, nil, "1.32 IT song features: updated combined portamento"},
	{settings.PlayerPT2, nil, "ProTracker 2: fixed LRRL stereo and raw MOD periods"},
	{settings.PlayerPT23D, []string{"pt2.1a", "pt2.3a"}, "ProTracker 2.1A/2.3A/2.3D: fixed LRRL stereo, shared PAL CIA timing and raw MOD periods"},
	{settings.PlayerST300, nil, "Scream Tracker 3.00: fast volume slides, early pitch slides and no offset recall"},
	{settings.PlayerST301, nil, "Scream Tracker 3.01: regular slides, no offset recall"},
	{settings.PlayerST303, nil, "Scream Tracker 3.03: offset recall and deferred AdLib portamento"},
	{settings.PlayerST320, nil, "Scream Tracker 3.20: GUS pan commands and channel defaults, no legacy SAx"},
	{settings.PlayerST321, []string{"st3"}, "Scream Tracker 3.21: ST3 effects and nearest-neighbor PCM (linear on GUS)"},
	{settings.PlayerFT206, []string{"ft2.04"}, "FastTracker 2.04/2.06: fractional clock and immediate volume changes"},
	{settings.PlayerFT209, []string{"ft2.08"}, "FastTracker 2.08/2.09: fractional clock and anti-click volume ramps"},
	{settings.PlayerFT210, []string{"ft2"}, "FastTracker 2.10: FT2 quirks and panning"},
	{settings.PlayerIT106, []string{"it1.06"}, "Impulse Tracker 1.06: basic volume column and no high offsets"},
	{settings.PlayerIT200, []string{"it2.00"}, "Impulse Tracker 2.00: high sample offsets, no volume swing"},
	{settings.PlayerIT204, []string{"it2.04"}, "Impulse Tracker 2.04: volume swing, no tempo slides"},
	{settings.PlayerIT207, []string{"it2.07"}, "Impulse Tracker 2.07: tempo slides and basic volume column"},
	{settings.PlayerIT210, []string{"it2.10"}, "Impulse Tracker 2.10: extended volume column, no filter macros"},
	{settings.PlayerIT212, []string{"it2.12"}, "Impulse Tracker 2.12: nearest-neighbor PCM"},
	{settings.PlayerIT214, []string{"it", "it2.14"}, "Impulse Tracker 2.14: linear PCM"},
	{settings.PlayerIT214P3, []string{"it2.14p3"}, "Impulse Tracker 2.14 patch 3: resonant filter macros"},
	{settings.PlayerIT214P5, []string{"it2.14p5"}, "Impulse Tracker 2.14 patch 5: instrument filter controls"},
}

func (target PlaybackTarget[T]) Name() string {
	if target.Value == "" {
		return "default"
	}

	return string(target.Value)
}

func LookupTarget[T ~string](kind, name string, targets []PlaybackTarget[T]) (PlaybackTarget[T], error) {
	key := strings.ToLower(strings.TrimSpace(name))
	for _, target := range targets {
		if target.Name() == key || slices.Contains(target.Aliases, key) {
			return target, nil
		}
	}

	return PlaybackTarget[T]{}, fmt.Errorf("unknown %s %q; run 'gotracker %ss' to list names",
		kind,
		name,
		kind)
}
