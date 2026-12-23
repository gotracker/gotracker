package play

import (
	"slices"
	"testing"

	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/player/machine/settings"
)

func TestRackHardwareDefaults(t *testing.T) {
	for _, name := range []string{"st3/gus+sb16", "st3/sb16+gus"} {
		profile, err := LookupProfile(name)
		if err != nil {
			t.Fatal(err)
		}

		for number, platform := range profile.Cards {
			card := profile.Settings().ForCard(number)
			want := sampling.Nearest
			if platform.IsGUS() {
				want = sampling.Linear
			}

			if card.Resampler.Mode() != want || card.OpenMPTOPL3 != platform.HasFM() {
				t.Fatalf("%s card %d: %v, OPL3 %t",
					name,
					number,
					card.Resampler.Mode(),
					card.OpenMPTOPL3)
			}
		}

		profile.Explicit.Interpolation = true
		profile.Interpolation.Set(sampling.Cubic)
		profile.OPL3.Set(false)
		for number := range profile.Cards {
			card := profile.Settings().ForCard(number)
			if card.Resampler.Mode() != sampling.Cubic || card.OpenMPTOPL3 {
				t.Fatalf("lost explicit overrides on %s card %d",
					name,
					number)
			}
		}
	}
}

func TestCardProfiles(t *testing.T) {
	for name, want := range map[string][]settings.Platform{
		"pt2/4*covox":      {settings.PlatformCovox, settings.PlatformCovox, settings.PlatformCovox, settings.PlatformCovox},
		"st3/2*gus":        {settings.PlatformGUS, settings.PlatformGUS},
		"it/2*gus+2*covox": {settings.PlatformGUS, settings.PlatformGUS, settings.PlatformCovox, settings.PlatformCovox},
		"st3/gus+sb16":     {settings.PlatformGUS, settings.PlatformSB16},
	} {
		profile, err := LookupProfile(name)
		if err != nil || !slices.Equal(profile.Settings().Cards, want) {
			t.Fatalf("%s: %v, %v",
				name,
				profile.Cards,
				err)
		}

		profile.SelectPlatform(settings.PlatformSB16)
		if profile.Settings().Cards != nil {
			t.Fatal("platform override retained rack")
		}
	}

	for _, invalid := range []string{"0*gus", "9*gus", "8*gus+covox", "-2*gus", "gus+", "*covox", "2*3*gus", "gus+unknown"} {
		if _, err := LookupProfile("pt2/" + invalid); err == nil {
			t.Fatalf("accepted %q",
				invalid)
		}
	}
}
