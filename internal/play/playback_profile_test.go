package play

import (
	"regexp"
	"testing"

	"github.com/gotracker/playback/mixing/panning"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/quirks"
)

func TestPlaybackProfileNames(t *testing.T) {
	valid := regexp.MustCompile(`^[a-z0-9]+([./-][a-z0-9]+)*$`)
	seen := make(map[string]bool)
	for _, profile := range PlaybackProfiles() {
		if profile.Quirks != "" {
			if _, ok := quirks.Get(profile.Quirks); !ok {
				t.Fatalf("%s: unknown quirks %s",
					profile.Name,
					profile.Quirks)
			}
		}

		for _, name := range append([]string{profile.Name}, profile.Aliases...) {
			if seen[name] || !valid.MatchString(name) {
				t.Fatalf("duplicate or invalid profile name %q",
					name)
			}

			seen[name] = true
			got, err := LookupProfile(name)
			if err != nil || got.Name != profile.Name {
				t.Fatalf("%q resolved to %q: %v",
					name,
					got.Name,
					err)
			}
		}
	}

	for _, invalid := range []string{"", "unknown", "pt2/../a500"} {
		if _, err := LookupProfile(invalid); err == nil {
			t.Fatalf("accepted %q",
				invalid)
		}
	}

	if len(PlaybackProfiles()) != 8 {
		t.Fatalf("unexpected built-in menu size: %d", len(PlaybackProfiles()))
	}

	for _, name := range []string{"openmpt", "legacy", "pt2", "st3", "ft2", "it", "sinc", "headphones"} {
		if !seen[name] {
			t.Fatalf("missing preset %s",
				name)
		}
	}
}

func TestPlaybackProfileSettings(t *testing.T) {
	var us settings.UserSettings
	apply := func(name string) {
		t.Helper()
		profile, err := LookupProfile(name)
		if err != nil {
			t.Fatal(err)
		}

		us = profile.Settings()
	}

	apply("PT2/A500")
	if us.Paula != sampling.PaulaA500 || !us.RawMODPeriods {
		t.Fatal("missing Amiga 500 playback settings")
	}

	apply("pt2/a1200")
	if us.Paula != sampling.PaulaA1200 || !us.RawMODPeriods {
		t.Fatal("missing Amiga 1200 playback settings")
	}

	for _, test := range []struct {
		alias, card                string
		dual, opl3, rhythm, filter bool
	}{
		{"st3/sb-pro-1", "sound-blaster-pro-1", true, false, false, true},
		{"st3/sb-pro-2", "sound-blaster-pro-2", false, true, false, true},
		{"st3/sb-pro", "sound-blaster-pro-2", false, true, false, true},
		{"st3", "sound-blaster-pro-2", false, true, false, true},
		{"scream-tracker-3/sound-blaster-pro", "sound-blaster-pro-2", false, true, false, true},
		{"st3/sb16", "sound-blaster-16", false, true, false, false},
		{"st3/opl3", "sound-blaster-16", false, true, false, false},
		{"scream-tracker-3/opl3", "sound-blaster-16", false, true, false, false},
		{"st3/rhythm", "opl2-rhythm", false, false, true, true},
	} {
		profile, err := LookupProfile(test.alias)
		if err != nil || profile.Name != "scream-tracker-3/"+test.card || profile.Quirks != quirks.ProfileST321 {
			t.Fatalf("%s selected %s: %v",
				test.alias,
				profile.Name,
				err)
		}

		base := profile.Settings()
		if (base.Player == settings.PlayerST321) != (test.card != "opl2-rhythm") || (base.Platform == settings.PlatformSB16) != (test.card == "sound-blaster-16") {
			t.Fatalf("unexpected player or platform selection for %s",
				test.alias)
		}

		if base.DualOPL2 != test.dual || base.OpenMPTOPL3 != test.opl3 || base.OPL2Rhythm != test.rhythm || base.SoundBlasterFilter != test.filter || base.SoundBlasterFilterOverride.IsSet() || base.Resampler.Mode() != sampling.Nearest {
			t.Fatalf("unexpected Sound Blaster settings for %s",
				test.alias)
		}
	}

	apply("openmpt")
	if us.Player != settings.PlayerOpenMPT || us.Platform != settings.PlatformDefault || !us.OpenMPTOPL3 || us.Resampler.Mode() != sampling.SINC8LP || us.Resampler.OverridesMetadata() {
		t.Fatal("the desktop profile must not select the ST3 Sound Blaster driver")
	}

	apply("ft2")
	if us.MixProfile != panning.CompatibleFT2 {
		t.Fatal("missing FT2 pan law")
	}

	apply("sinc8lp")
	if us.Resampler.Mode() != sampling.SINC8LP {
		t.Fatal("missing adaptive resampler")
	}

	apply("default")
	if us.Paula != sampling.PaulaA1200 || us.RawMODPeriods || us.Resampler.Mode() != sampling.SINC8LP || us.Resampler.OverridesMetadata() || us.CubicInterpolation || us.Quirks.Profile.IsSet() || us.MixProfile != panning.Default || !us.OpenMPTOPL3 || us.ITAllSubsongs || !us.EnableNewNoteActions {
		t.Fatal("default should honor song data and play only the selected IT subsong")
	}
}

func TestStudioProfileTargets(t *testing.T) {
	for name, mode := range map[string]sampling.Mode{"cubic": sampling.Cubic, "sinc": sampling.SINC8LP, "sinc8": sampling.SINC8} {
		profile, err := LookupProfile(name)
		if err != nil {
			t.Fatal(err)
		}

		if err := profile.SelectCards("gus"); err != nil {
			t.Fatal(err)
		}

		if got := profile.Settings(); !got.Platform.IsGUS() || got.Resampler.Mode() != mode || !got.Resampler.OverridesMetadata() {
			t.Fatalf("%s on GUS: got interpolation %v, want %v",
				name,
				got.Resampler.Mode(),
				mode)
		}
	}

	profile, err := LookupProfile("headphones")
	if err != nil {
		t.Fatal(err)
	}

	profile.SelectPlayer(settings.PlayerFT210)
	if got := profile.Settings(); got.Player != settings.PlayerFT210 || got.MixProfile != panning.SoftBalance || profile.StereoSeparation != 35 {
		t.Fatal("FT2 replaced headphones mix",
			got.MixProfile,
			profile.StereoSeparation)
	}
}

func TestSongBeforeProfile(t *testing.T) {
	var us settings.UserSettings
	for _, name := range []string{"default", "headphones", "it214"} {
		profile, err := LookupProfile(name)
		if err != nil {
			t.Fatal(err)
		}

		profile.resetPlayback(&us)
		if us.ITAllSubsongs || !us.OpenMPTOPL3 || us.Resampler.Mode() != sampling.SINC8LP || us.Resampler.OverridesMetadata() || us.Paula != sampling.PaulaA1200 || us.RawMODPeriods {
			t.Fatal("expected fresh GoTracker defaults before each song")
		}

		us.OpenMPTOPL3 = false
		us.ITAllSubsongs = true
		us.RawMODPeriods = true
		us.Resampler = sampling.NewResampler(sampling.Cubic)
		us.MixProfile = panning.Original
		profile.apply(&us)
		if us.OpenMPTOPL3 || !us.RawMODPeriods {
			t.Fatalf("%s changed unrelated song settings",
				name)
		}

		if name == "it214" {
			if !us.Resampler.OverridesMetadata() || us.Resampler.Mode() != sampling.Linear || us.ITAllSubsongs {
				t.Fatal("IT preset did not explicitly select linear interpolation and one subsong")
			}
		} else if !us.ITAllSubsongs || us.Resampler.Mode() != sampling.Cubic || (name == "default" && us.MixProfile != panning.Original) || (name == "headphones" && us.MixProfile != panning.SoftBalance) {
			t.Fatalf("%s did not retain song defaults outside its own overrides",
				name)
		}
	}
}
