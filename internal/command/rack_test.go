package command

import (
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/config"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
)

func TestRackLayoutPriority(t *testing.T) {
	t.Setenv("CHANNELS", "2")
	t.Setenv("SPEAKER_LAYOUT", "5.1")
	t.Setenv("GOTRACKER_PROFILES_FILE", "")
	for flags, want := range map[string]int{"--layout=7.1": 8, "--channels=4": 4} {
		cmd := &cobra.Command{}
		options := newProfileFlags()
		output := config.NewConfig(deviceCommon.Settings{Channels: 2})
		if err := options.Overlay(config.Environment, config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := output.Overlay(config.Environment, config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := cmd.ParseFlags([]string{"--profile=pt2/4*covox", flags}); err != nil {
			t.Fatal(err)
		}

		_, out, err := resolvePlayback(cmd.Flags(), options, output)
		if err != nil || out.Channels != want {
			t.Fatalf("%s failed to override environment: %d, %v",
				flags,
				out.Channels,
				err)
		}
	}
}

func TestRackFlags(t *testing.T) {
	for _, bad := range []string{"[0]", "[3]", "[1, bad]", "1"} {
		if _, err := decodeProfiles(strings.NewReader("profiles:\n  room:\n    extends: st3/gus+sb16\n    card-map: " + bad)); err == nil {
			t.Fatalf("accepted invalid card-map %s", bad)
		}
	}
	catalog, err := decodeProfiles(strings.NewReader(`profiles:
  room:
    extends: it/2*gus+2*covox
    layout: '7.1'
    bass-feed: true
    card-map: [3, 1, 4, 2]
`))
	if err != nil {
		t.Fatal(err)
	}

	base, err := catalog.lookup("room")
	if err != nil || base.CardName() != "2*gus+2*covox" || !slices.Equal(base.CardMap, []int{3, 1, 4, 2}) {
		t.Fatal(base, err)
	}

	for flags, want := range map[string]int{
		"":                                 8,
		"--layout=5.1":                     6,
		"--channels=4":                     4,
		"--layout=headphones":              2,
		"--platform=gus+sb16 --channels=6": 6,
		"--channels=3":                     -1,
		"--layout=bad":                     -1,
		"--layout=quad --channels=2":       -1,
		"--layout=mono --bass-feed":        -1,
	} {
		cmd := &cobra.Command{}
		options := newProfileFlags()
		output := config.NewConfig(deviceCommon.Settings{Channels: 2})
		if err := options.Overlay(config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := output.Overlay(config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := cmd.ParseFlags(strings.Fields(flags)); err != nil {
			t.Fatal(err)
		}

		profile, out, err := applyPlayback(base, cmd.Flags(), options, output)
		if cmd.Flags().Changed("platform") && (profile.CardName() != "gus+sb16" || len(profile.CardMap) != 0) {
			t.Fatal("platform override retained inherited assignments")
		}

		if (err != nil) != (want < 0) || err == nil && (out.Channels != want || profile.BassFeed != (want >= 6)) {
			t.Fatalf("%q: channels %d, bass %t, error %v",
				flags,
				out.Channels,
				profile.BassFeed,
				err)
		}
	}
}
