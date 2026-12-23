package command

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/gotracker/gotracker/internal/config"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/play"
	"github.com/gotracker/gotracker/internal/playlist"
	"github.com/gotracker/playback/mixing/panning"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/quirks"
)

func TestPlaybackTargetCommands(t *testing.T) {
	for _, test := range []struct {
		command, alias, canonical string
		names                     []string
	}{
		{"platforms", "SB-PRO", "sb-pro-2", []string{"default", "a500", "a1200", "sb-pro-1", "sb-pro-2", "sb16", "gus", "gus-max", "gus-pnp", "pas", "pas16", "sb1", "sb2", "awe32", "awe64", "adlib", "adlib-gold", "wss", "es488", "es688", "es1488", "ess", "es1868", "es1869", "es1968", "crystal", "soundscape", "covox", "disney"}},
		{"players", "ST3", "st3.21", []string{"openmpt", "pt2", "st3.21", "ft2.10", "it212", "it214"}},
	} {
		t.Run(test.command, func(t *testing.T) {
			cmd, _, err := rootCmd.Find([]string{test.command})
			if err != nil || cmd == rootCmd || cmd.Name() != test.command {
				t.Fatalf("command would fall through to song playback: %v",
					err)
			}

			var out bytes.Buffer
			cmd.SetOut(&out)
			defer cmd.SetOut(nil)
			if err := cmd.RunE(cmd, nil); err != nil {
				t.Fatal(err)
			}

			for _, name := range test.names {
				if !strings.Contains("\n"+out.String(), "\n"+name) {
					t.Fatalf("missing %s in %s",
						name,
						out.String())
				}
			}

			out.Reset()
			if err := cmd.RunE(cmd, []string{test.alias}); err != nil || !strings.HasPrefix(out.String(), test.canonical+" ") || strings.Count(out.String(), "\n") != 1 {
				t.Fatalf("unexpected alias result: %s (%v)",
					out.String(),
					err)
			}

			if err := cmd.RunE(cmd, []string{"unknown"}); err == nil {
				t.Fatal("accepted an unknown target")
			}
		})
	}
}

func TestPlayerPlatformCombinations(t *testing.T) {
	for _, player := range play.Players {
		for _, name := range append([]string{player.Name()}, player.Aliases...) {
			selected, err := play.LookupTarget("player", name, play.Players)
			if err != nil || selected.Value != player.Value {
				t.Fatalf("player %s resolved to %s: %v",
					name,
					selected.Value,
					err)
			}
		}

		cmd := &cobra.Command{}
		options := newProfileFlags()
		if err := options.Overlay(config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		for _, platform := range play.Platforms {
			if err := cmd.ParseFlags([]string{"--player", player.Name(), "--platform", platform.Name()}); err != nil {
				t.Fatal(err)
			}

			profile, _, err := resolvePlayback(cmd.Flags(), options, config.NewConfig(deviceCommon.Settings{}))
			base := profile.Settings()
			if err != nil || base.Player != player.Value || base.Platform != platform.Value {
				t.Fatalf("%s on %s selected %s on %s: %v",
					player.Name(),
					platform.Name(),
					base.Player,
					base.Platform,
					err)
			}

			name := player.Name() + "/" + platform.Name()
			combined, err := play.LookupProfile(name)
			if err != nil {
				t.Fatal(err)
			}

			if combined.Player != profile.Player || combined.Platform != profile.Platform || combined.Quirks != profile.Quirks || combined.Mix != profile.Mix || combined.Interpolation != profile.Interpolation {
				t.Fatalf("profile %s differs from separate player and platform flags: %+v vs %+v",
					name,
					combined,
					profile)
			}

			if profile.Quirks != "" {
				if _, ok := quirks.Get(profile.Quirks); !ok {
					t.Fatalf("%s selected unknown quirks %s",
						player.Name(),
						profile.Quirks)
				}
			}
		}
	}
}

func TestPlatformAliases(t *testing.T) {
	seen := make(map[string]bool)
	for _, target := range play.Platforms {
		for _, alias := range append([]string{target.Name()}, target.Aliases...) {
			got, err := play.LookupTarget("platform", strings.ToUpper(alias), play.Platforms)
			if err != nil || got.Value != target.Value || seen[alias] {
				t.Fatalf("bad platform name %q: %s, %v",
					alias,
					got.Value,
					err)
			}

			seen[alias] = true
		}

		if target.Value == settings.PlatformDefault {
			continue
		}

		profile, err := play.LookupProfile("st3/" + target.Name())
		if err != nil || profile.Settings().Platform != target.Value || profile.Player != settings.PlayerST321 {
			t.Fatalf("missing ST3 shortcut for %s: %v",
				target.Name(),
				err)
		}
	}
}

func TestProfileDispatch(t *testing.T) {
	for _, args := range [][]string{
		{"profiles", "pt2/sb16"},
		{cobra.ShellCompRequestCmd, "play", "--profile", "pt2/sb"},
		{cobra.ShellCompNoDescRequestCmd, "profiles", "pt2/sb"},
	} {
		if defaultToPlay(args) {
			t.Fatalf("%v was routed to song playback", args)
		}
	}

	if !defaultToPlay([]string{"--profile=pt2/sb16", "song.mod"}) {
		t.Fatal("direct playback was not selected")
	}
}

func TestProfilesCommand(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	if err := profilesCmd.RunE(cmd, nil); err != nil {
		t.Fatal(err)
	}

	for _, profile := range play.PlaybackProfiles() {
		if !strings.Contains(out.String(), profile.Name+" (") || !strings.Contains(out.String(), strings.Join(profile.Aliases, ", ")) {
			t.Fatalf("missing names for %s",
				profile.Name)
		}
	}

	out.Reset()
	if err := profilesCmd.RunE(cmd, []string{"default"}); err != nil {
		t.Fatal(err)
	}

	for _, setting := range []string{"interpolation: song", "interpolation-fallback: sinc8lp", "paula: a1200", "raw-mod-periods: false", "sample-rate: 48000", "stereo-separation: 100%", "it-all-subsongs: false"} {
		if !strings.Contains(out.String(), setting) {
			t.Fatalf("missing %s in default profile: %s",
				setting,
				out.String())
		}
	}

	out.Reset()
	if err := profilesCmd.RunE(cmd, []string{"st3/sb-pro-1"}); err != nil || !strings.Contains(out.String(), "dual-opl2: true") || !strings.Contains(out.String(), "opl3: false") {
		t.Fatalf("unexpected Pro 1 details: %s (%v)",
			out.String(),
			err)
	}

	out.Reset()
	if err := profilesCmd.RunE(cmd, []string{"pt2/a500"}); err != nil || !strings.HasPrefix(out.String(), "protracker-2/amiga-500 (") || !strings.Contains(out.String(), "stereo-separation: 100%") {
		t.Fatalf("unexpected alias details: %s (%v)",
			out.String(),
			err)
	}

	if err := profilesCmd.RunE(cmd, []string{"pt2/missing"}); err == nil {
		t.Fatal("unknown alias was accepted")
	}

	names, directive := completeProfile(cmd, nil, "pt2/")
	if directive != cobra.ShellCompDirectiveNoFileComp {
		t.Fatalf("unexpected completions: %v",
			names)
	}

	seen := make(map[string]bool)
	for _, entry := range names {
		name, _, _ := strings.Cut(entry, "\t")
		if seen[name] || !strings.HasPrefix(name, "pt2/") {
			t.Fatalf("duplicate or unrelated completion: %s",
				name)
		}

		seen[name] = true
	}

	for _, name := range []string{"pt2/a500", "pt2/a1200", "pt2/unfiltered", "pt2/sb16"} {
		if !seen[name] {
			t.Fatalf("missing completion %s",
				name)
		}
	}
}

func TestCustomProfiles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "profiles.yaml")
	const data = `profiles:
  custom:
    extends: parent
    aliases: [mine]
    description: My preset
    use-hardware-limits: false
    stereo-separation: 0
    wav-format-ex: false
    max-physical-voices: 0
  other:
    extends: headphones
    aliases: [parent]
    player: ft2
    platform: gus-max
    use-hardware-limits: true
    sample-rate: 44100
    max-physical-voices: 16
`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("GOTRACKER_PROFILES_FILE", path)
	t.Setenv("PLAYBACK_PROFILE", "MINE")
	resolve := func(args ...string) (play.PlaybackProfile, deviceCommon.Settings) {
		t.Helper()
		cmd := &cobra.Command{}
		options := newProfileFlags()
		output := config.NewConfig(deviceCommon.Settings{})
		if err := options.Overlay(config.Environment, config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := output.Overlay(config.Environment, config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}

		profile, out, err := resolvePlayback(cmd.Flags(), options, output)
		if err != nil {
			t.Fatal(err)
		}

		return profile, out
	}

	profile, out := resolve()
	base := profile.Settings()
	if profile.Name != "custom" || base.Player != settings.PlayerFT210 || base.Platform != settings.PlatformGUSMax || base.UseHardwareLimits || base.VoiceBudget.MaxPhysical != 0 || out.SamplesPerSecond != 44100 || out.StereoSeparation != 0 || out.WAVFormatEx {
		t.Fatalf("lost inherited or explicit YAML values: %+v, %+v",
			profile,
			out)
	}

	t.Setenv("GOTRACKER_PROFILES_FILE", path+".missing")
	t.Setenv("INTERPOLATION", "cubic")
	profile, out = resolve("--profiles-file", path, "--sample-rate=48000", "--platform=pas16")
	if profile.Settings().Resampler.Mode() != sampling.Cubic || profile.Platform != settings.PlatformPAS16 || out.SamplesPerSecond != 48000 || out.StereoSeparation != 0 {
		t.Fatal("CLI and environment did not override YAML settings")
	}

	cmd := &cobra.Command{}
	cmd.Flags().String("profiles-file", path, "")
	var text bytes.Buffer
	cmd.SetOut(&text)
	for _, args := range [][]string{nil, {"mine"}} {
		text.Reset()
		if err := profilesCmd.RunE(cmd, args); err != nil || !strings.Contains(text.String(), "custom (mine): My preset") {
			t.Fatalf("profiles %v: %v, %s",
				args,
				err,
				text.String())
		}
	}

	if !strings.Contains(text.String(), "stereo-separation: 0%") || !strings.Contains(text.String(), "platform: gus-max") {
		t.Fatal(text.String())
	}

	if names, _ := completeProfile(cmd, nil, "min"); len(names) != 1 || names[0] != "mine\tMy preset" {
		t.Fatalf("custom completions: %v",
			names)
	}

	if _, err := play.LookupProfile("mine"); err == nil {
		t.Fatal("custom name leaked into built-ins")
	}
}

func TestProfileTargetInheritance(t *testing.T) {
	catalog, err := decodeProfiles(strings.NewReader(`profiles: {
parent: {extends: st3, interpolation: cubic},
child: {extends: parent, platform: gus},
other: {extends: child, player: it212},
automatic: {extends: st3, platform: gus},
manual: {extends: it, mix-profile: original, quirks: none, paula: off, opl3: false},
switched: {extends: manual, player: ft2, platform: a500},
revised: {extends: switched, platform: sb16, opl3: true}
}`))
	if err != nil {
		t.Fatal(err)
	}

	for name, want := range map[string]sampling.Mode{"child": sampling.Cubic, "other": sampling.Cubic, "automatic": sampling.Linear} {
		profile, err := catalog.lookup(name)
		if err != nil || profile.Settings().Resampler.Mode() != want {
			t.Fatalf("%s: expected interpolation %v, got %+v: %v",
				name,
				want,
				profile,
				err)
		}
	}

	switched, err := catalog.lookup("switched")
	if err != nil || switched.Quirks != "none" || switched.Mix != panning.Original || switched.Settings().Paula != sampling.PaulaOff || !switched.OPL3.IsSet() {
		t.Fatalf("lost manual settings on target change: %+v: %v",
			switched,
			err)
	}

	revised, err := catalog.lookup("revised")
	if err != nil || !revised.Settings().OpenMPTOPL3 {
		t.Fatalf("could not override inherited FM setting: %+v: %v",
			revised,
			err)
	}
}

func TestComposedProfileInheritance(t *testing.T) {
	catalog, err := decodeProfiles(strings.NewReader(`profiles: {
retro: {extends: pt2/sb16, stereo-separation: 25},
ft2/gus: {extends: FT2.08/GUSMAX, stereo-separation: 60}
}`))
	if err != nil {
		t.Fatal(err)
	}

	retro, err := catalog.lookup("retro")
	if err != nil || retro.Player != settings.PlayerPT2 || retro.Platform != settings.PlatformSB16 || retro.StereoSeparation != 25 {
		t.Fatalf("composed parent: %+v, %v",
			retro,
			err)
	}

	custom, err := catalog.lookup("ft2/gus")
	if err != nil || custom.Player != settings.PlayerFT209 || custom.Platform != settings.PlatformGUSMax || custom.StereoSeparation != 60 {
		t.Fatalf("exact custom name or target aliases lost: %+v, %v",
			custom,
			err)
	}
}

func TestInvalidProfileFile(t *testing.T) {
	for _, input := range []string{
		"not-profiles: {}",
		"profiles: {one: null}",
		"profiles: {one: {}, one: {}}",
		"profiles: {st3: {}}",
		"profiles: {st3/gus: {}}",
		"profiles: {one: {aliases: [sinc]}}",
		"profiles: {one: {aliases: [two]}, two: {}}",
		"profiles: {one: {extends: two}, two: {extends: one}}",
		"profiles: {one: {extends: unknown}}",
		"profiles: {one: {interploation: cubic}}",
		"profiles: {one: {output-file: bad}}",
		"profiles: {one: {profiles-file: other}}",
		"profiles: {one: {player: missing}}",
		"profiles: {one: {platform: [gus]}}",
		"profiles: {one: {sample-rate: 0}}",
		"profiles: {one: {stereo-separation: 101}}",
		"profiles: {one: {dual-opl2: true, opl3: true}}",
		"profiles: {one: {interpolation: bad}}",
		"profiles: {}\n---\nprofiles: {}",
	} {
		if _, err := decodeProfiles(strings.NewReader(input)); err == nil {
			t.Fatalf("accepted invalid profile file: %s",
				input)
		}
	}
}

func TestProfileOverrides(t *testing.T) {
	resolve := func(overlays []config.Overlay, args ...string) (play.PlaybackProfile, deviceCommon.Settings) {
		t.Helper()
		cmd := &cobra.Command{Use: "play"}
		options := newProfileFlags()
		output := config.NewConfig(deviceCommon.Settings{Filepath: "mix.wav", StereoSeparation: 50, WAVFormatEx: true})
		if err := options.Overlay(overlays...).Overlay(config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := output.Overlay(overlays...).Overlay(config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}

		profile, out, err := resolvePlayback(cmd.Flags(), options, output)
		if err != nil {
			t.Fatal(err)
		}

		if out.Filepath != "mix.wav" || output.Get().OnRowOutput != nil {
			t.Fatal("profile changed the output destination")
		}

		return profile, out
	}

	profile, out := resolve(nil)
	if base := profile.Settings(); profile.Name != "default" || !base.OpenMPTOPL3 || base.ITAllSubsongs || base.Resampler.Mode() != sampling.SINC8LP || base.Resampler.OverridesMetadata() || base.Paula != sampling.PaulaA1200 || base.RawMODPeriods || !out.WAVFormatEx || out.SamplesPerSecond != 48000 || out.StereoSeparation != 100 {
		t.Fatal("unexpected playback defaults")
	}

	profile, _ = resolve(nil, "--profile=pt2/sb16")
	if base := profile.Settings(); base.Player != settings.PlayerPT2 || base.Platform != settings.PlatformSB16 || !base.RawMODPeriods || base.Paula != sampling.PaulaOff || !base.OpenMPTOPL3 {
		t.Fatal("pt2/sb16 did not combine raw MOD periods with Sound Blaster 16 output")
	}

	t.Run("composed environment profile", func(t *testing.T) {
		t.Setenv("PLAYBACK_PROFILE", "FT2.08/GUSMAX")
		selected, _ := resolve([]config.Overlay{config.Environment}, "--platform=sb16")
		if selected.Player != settings.PlayerFT209 || selected.Platform != settings.PlatformSB16 {
			t.Fatalf("unexpected environment profile with hardware override: %+v",
				selected)
		}
	})

	profile, _ = resolve(nil, "--profile=cubic")
	if base := profile.Settings(); base.Paula != sampling.PaulaOff || base.Resampler.Mode() != sampling.Cubic || !base.Resampler.OverridesMetadata() {
		t.Fatal("forced interpolation should supersede default Paula playback")
	}

	profile, _ = resolve(nil, "--profile=cubic", "--paula=a500")
	if base := profile.Settings(); base.Paula != sampling.PaulaA500 || base.Resampler.Mode() != sampling.Cubic {
		t.Fatal("explicit Paula selection should coexist with a preset interpolation mode")
	}

	profile, out = resolve(nil, "--profile=legacy")
	if base := profile.Settings(); base.OpenMPTOPL3 || base.ITAllSubsongs || base.Paula != sampling.PaulaOff || base.Resampler.Mode() != sampling.Linear || base.Resampler.OverridesMetadata() || out.WAVFormatEx || out.SamplesPerSecond != 44100 || out.StereoSeparation != 50 {
		t.Fatal("legacy defaults were not restored")
	}

	_, out = resolve(nil, "--profile=legacy", "--sample-rate=96000")
	if out.SamplesPerSecond != 96000 {
		t.Fatal("explicit sample rate lost to legacy preset")
	}

	profile, _ = resolve(nil, "--it-all-subsongs")
	if !profile.Settings().ITAllSubsongs {
		t.Fatal("explicit all-subsong playback was ignored")
	}

	profile, out = resolve(nil, "--opl3=false", "--it-all-subsongs=false", "--profile", "sinc8lp", "--cubic-interpolation=false", "--wav-format-ex=false", "-S", "0")
	if base := profile.Settings(); base.OpenMPTOPL3 || base.ITAllSubsongs || !base.Resampler.OverridesMetadata() || base.Resampler.Mode() != sampling.Linear || out.WAVFormatEx || out.StereoSeparation != 0 {
		t.Fatal("explicit false or zero was replaced by a profile default")
	}

	t.Chdir(t.TempDir())
	if err := os.WriteFile(".env", []byte("PLAYBACK_PROFILE=pt2/a500\nSTEREO_SEPARATION=50\nOPL3=false\n"), 0600); err != nil {
		t.Fatal(err)
	}

	profile, out = resolve([]config.Overlay{config.EnvFile})
	if base := profile.Settings(); base.Paula != sampling.PaulaA500 || base.OpenMPTOPL3 || out.StereoSeparation != 50 {
		t.Fatal("file settings did not override the preset")
	}

	t.Setenv("PLAYBACK_PROFILE", "legacy")
	t.Setenv("STEREO_SEPARATION", "72")
	t.Setenv("OPL3", "true")
	profile, out = resolve([]config.Overlay{config.EnvFile, config.Environment})
	if profile.Name != "gotracker/legacy" || !profile.Settings().OpenMPTOPL3 || out.StereoSeparation != 72 {
		t.Fatal("environment did not override file settings")
	}

	profile, out = resolve([]config.Overlay{config.EnvFile, config.Environment}, "--profile=pt2/a1200", "--opl3=false", "-S", "0")
	if base := profile.Settings(); base.Paula != sampling.PaulaA1200 || base.OpenMPTOPL3 || out.StereoSeparation != 0 {
		t.Fatal("command line did not override environment settings")
	}

	profile, _ = resolve(nil, "--profile=pt2/a500", "--raw-mod-periods=false", "--sound-blaster-filter", "--opl2-rhythm")
	if base := profile.Settings(); base.RawMODPeriods || !base.SoundBlasterFilter || !base.OPL2Rhythm || base.OpenMPTOPL3 {
		t.Fatal("manual overrides did not supersede profile settings")
	}

	for _, args := range [][]string{
		{"--platform=A500", "--player=ST3.21"},
		{"--profile=st3/a500"},
		{"--profile=st3/sb16", "--platform=a500"},
		{"--profile=pt2/a500", "--player=st3.21"},
	} {
		profile, _ = resolve(nil, args...)
		base := profile.Settings()
		if base.Player != settings.PlayerST321 || base.Platform != settings.PlatformA500 || base.UseHardwareLimits || base.Paula != sampling.PaulaA500 || base.RawMODPeriods || base.OpenMPTOPL3 || base.SoundBlasterFilter || base.Resampler.Mode() != sampling.Nearest {
			t.Fatalf("unexpected ST3.21 + A500 settings for %v",
				args)
		}
	}

	for _, args := range [][]string{
		{"--player=st3", "--platform=gusmax"},
		{"--profile=st3/gus-max"},
		{"--profile=st3/sb-pro-1", "--platform=gus-max"},
	} {
		profile, _ = resolve(nil, args...)
		if base := profile.Settings(); base.Platform != settings.PlatformGUSMax || base.Resampler.Mode() != sampling.Linear || base.DualOPL2 || base.OpenMPTOPL3 || base.SoundBlasterFilter || base.SBProStereo {
			t.Fatalf("GUS defaults %v: %+v",
				args,
				base)
		}
	}

	profile, _ = resolve(nil, "--profile=st3/gus", "--platform=PAS-16")
	if base := profile.Settings(); base.Platform != settings.PlatformPAS16 || !base.OpenMPTOPL3 || base.Resampler.Mode() != sampling.Nearest {
		t.Fatalf("wrong PAS16 defaults: %+v",
			base)
	}

	profile, _ = resolve(nil, "--profile=st3/gus", "--interpolation=nearest", "--use-hardware-limits")
	if base := profile.Settings(); !base.UseHardwareLimits || base.Resampler.Mode() != sampling.Nearest {
		t.Fatal("explicit GUS settings did not win")
	}

	profile, _ = resolve(nil, "--platform=ensoniq-soundscape", "--player=it")
	if base := profile.Settings(); base.Platform != settings.PlatformSoundscape || base.Player != settings.PlayerIT214 || base.OpenMPTOPL3 {
		t.Fatalf("wrong Soundscape defaults: %+v",
			base)
	}

	profile, _ = resolve(nil, "--player=st3.21", "--platform=a500", "--use-hardware-limits")
	if !profile.Settings().UseHardwareLimits {
		t.Fatal("hardware limits were ignored")
	}

	t.Run("target overlays", func(t *testing.T) {
		t.Setenv("PLATFORM", "a500")
		t.Setenv("PLAYER", "st3.21")
		t.Setenv("USE_HARDWARE_LIMITS", "true")
		inherited, _ := resolve([]config.Overlay{config.Environment}, "--profile=st3/sb16")
		if base := inherited.Settings(); base.Platform != settings.PlatformA500 || base.Player != settings.PlayerST321 || !base.UseHardwareLimits {
			t.Fatal("environment did not select the playback target")
		}

		overridden, _ := resolve([]config.Overlay{config.Environment}, "--platform=a1200", "--use-hardware-limits=false", "--interpolation=cubic")
		if base := overridden.Settings(); base.Paula != sampling.PaulaA1200 || base.Player != settings.PlayerST321 || base.UseHardwareLimits || base.Resampler.Mode() != sampling.Cubic {
			t.Fatal("explicit overrides changed the inherited player or lost the Paula output")
		}
	})
	profile, _ = resolve(nil, "--profile=st3/sb16", "--player=openmpt")
	if base := profile.Settings(); base.Player != settings.PlayerOpenMPT || base.Platform != settings.PlatformSB16 || base.Resampler.OverridesMetadata() || base.Quirks.Profile.IsSet() {
		t.Fatal("replacing the player retained ST3 settings or changed hardware")
	}

	profile, _ = resolve(nil, "--profile=st3/sb16", "--sbpro-stereo")
	if base := profile.Settings(); base.Player != settings.PlayerST321 || !base.SBProStereo || base.SoundBlasterFilter {
		t.Fatal("SB Pro stereo emulation should not force the Pro filter")
	}

	profile, _ = resolve(nil, "--profile=st3/sb16", "--st3-driver=false")
	if base := profile.Settings(); base.Player == settings.PlayerST321 || !base.OpenMPTOPL3 {
		t.Fatal("disabling the ST3 driver changed the selected hardware")
	}

	profile, _ = resolve(nil, "--profile=st3/sb-pro-1", "--dual-opl2=false")
	if base := profile.Settings(); base.DualOPL2 || base.OpenMPTOPL3 || base.OPL2Rhythm || !base.SoundBlasterFilter {
		t.Fatal("disabling dual OPL2 should leave mono OPL2 and preserve the Pro filter")
	}

	profile, _ = resolve(nil, "--profile=st3/rhythm", "--dual-opl2")
	if base := profile.Settings(); !base.DualOPL2 || base.OpenMPTOPL3 || base.OPL2Rhythm {
		t.Fatal("dual OPL2 did not override rhythm mode")
	}

	profile, _ = resolve(nil, "--profile=st3/sb-pro-1", "--opl3")
	if base := profile.Settings(); base.DualOPL2 || !base.OpenMPTOPL3 || !base.SoundBlasterFilter {
		t.Fatal("OPL3 did not override dual OPL2")
	}

	t.Setenv("OPL2_RHYTHM", "true")
	t.Setenv("OPL3", "false")
	profile, _ = resolve([]config.Overlay{config.Environment}, "--profile=st3/rhythm", "--sound-blaster-filter=false", "--opl3")
	if base := profile.Settings(); base.SoundBlasterFilter || base.OPL2Rhythm || !base.OpenMPTOPL3 {
		t.Fatal("explicit stereo synthesis did not supersede rhythm mode")
	}

	t.Setenv("OPL2_RHYTHM", "false")
	t.Setenv("DUAL_OPL2", "true")
	profile, _ = resolve([]config.Overlay{config.Environment}, "--profile=st3/sb16")
	if base := profile.Settings(); !base.DualOPL2 || base.OpenMPTOPL3 || base.OPL2Rhythm || base.SoundBlasterFilter {
		t.Fatal("environment should select dual OPL2 without changing the SB16 filter setting")
	}

	profile, _ = resolve([]config.Overlay{config.Environment}, "--opl2-rhythm")
	if base := profile.Settings(); base.DualOPL2 || base.OpenMPTOPL3 || !base.OPL2Rhythm {
		t.Fatal("explicit rhythm mode did not supersede dual OPL2 from the environment")
	}

	profile, _ = resolve(nil, "--profile=st3", "--interpolation=song", "--mix-profile=equal-power", "--quirks=song")
	if base := profile.Settings(); base.Resampler.Mode() != sampling.SINC8LP || base.Resampler.OverridesMetadata() || base.MixProfile != panning.EqualPower || base.Quirks.Profile.IsSet() {
		t.Fatal("could not restore song metadata selectively")
	}

	t.Setenv("INTERPOLATION", "nearest")
	t.Setenv("PAULA", "a1200")
	t.Setenv("MIX_PROFILE", "original")
	t.Setenv("QUIRKS", "it212")
	profile, _ = resolve([]config.Overlay{config.Environment}, "--profile=ft2")
	if base := profile.Settings(); base.Paula != sampling.PaulaA1200 || base.Resampler.Mode() != sampling.Nearest || base.MixProfile != panning.Original || profile.Quirks != quirks.ProfileIT212 {
		t.Fatal("environment modes did not override the selected preset")
	}

	profile, _ = resolve([]config.Overlay{config.Environment}, "--profile=pt2/a500", "--cubic-interpolation=false", "--mix-profile=song", "--quirks=none")
	if base := profile.Settings(); base.Paula != sampling.PaulaOff || base.Resampler.Mode() != sampling.Linear || !base.Resampler.OverridesMetadata() || base.MixProfile != panning.Default || profile.Quirks != "none" {
		t.Fatal("command line did not override environment modes")
	}

	t.Setenv("CUBIC_INTERPOLATION", "true")
	profile, _ = resolve([]config.Overlay{config.Environment}, "--interpolation=sinc8", "--paula=off")
	if base := profile.Settings(); base.Resampler.Mode() != sampling.SINC8 || base.Paula != sampling.PaulaOff {
		t.Fatal("explicit interpolation lost to an environment alias")
	}

	profile, _ = resolve(nil, "--profile=ft2", "--linear-slides=false", "--ft2-extended-zero-speed=false",
		"--previous-period-uses-modified-period", "--porta-to-note-uses-modified-period=false", "--skip-muted-effects",
		"--soft-panning", "--song-reverb", "--song-reverb-depth=13", "--max-physical-voices=4")
	base := profile.Settings()
	if !base.SongReverb || base.SongReverbDepth != 13 || base.VoiceBudget.MaxPhysical != 4 || base.MixProfile.Resolve(base.SoftPanning) != panning.SoftBalance {
		t.Fatal("manual reverb, budget or panning selection was lost")
	}

	if value, set := base.Quirks.LinearSlidesOverride.Get(); value || !set {
		t.Fatal("linear slides were not explicitly disabled")
	}

	if value, set := base.Quirks.FT2ExtendedZeroSpeedOverride.Get(); value || !set {
		t.Fatal("could not disable a tracker-specific quirk")
	}

	if value, set := base.Quirks.PortaToNoteUsesModifiedPeriodOverride.Get(); value || !set {
		t.Fatal("portamento override not applied")
	}

	previous, _ := base.Quirks.PreviousPeriodUsesModifiedPeriodOverride.Get()
	muted, _ := base.Quirks.DoNotProcessEffectsOnMutedChannelsOverride.Get()
	if !previous || !muted {
		t.Fatal("individual tracker quirks were not enabled")
	}
}

func TestPlaybackOverrideLayers(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Chdir(t.TempDir())
	if err := os.WriteFile(filepath.Join(home, ".env"), []byte("CUBIC_INTERPOLATION=true\nOPL3=true\nIT_LONG=true\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(".env", []byte("INTERPOLATION=nearest\nOPL2_RHYTHM=true\nIT_ENABLE_NNA=false\n"), 0600); err != nil {
		t.Fatal(err)
	}

	t.Setenv("PLAYBACK_PROFILE", "legacy")
	t.Setenv("SONG_REVERB", "true")
	t.Setenv("MAX_PHYSICAL_VOICES", "8")
	t.Setenv("IT_ENABLE_NNA", "true")
	cmd := &cobra.Command{Use: "play"}
	options := newProfileFlags()
	if err := options.Overlay(config.StandardOverlays...).Update(cmd); err != nil {
		t.Fatal(err)
	}

	if err := cmd.ParseFlags([]string{"--profile=studio/cubic", "--song-reverb=false", "--max-physical-voices=0"}); err != nil {
		t.Fatal(err)
	}

	profile, _, err := resolvePlayback(cmd.Flags(), options, config.NewConfig(deviceCommon.Settings{}))
	if err != nil {
		t.Fatal(err)
	}

	base := profile.Settings()
	long, fromHome := profile.ITLongChannelOutput.Get()
	if !fromHome || !long || profile.Name != "studio/cubic" || base.Resampler.Mode() != sampling.Nearest || !base.OPL2Rhythm || base.OpenMPTOPL3 {
		t.Fatal("profile selection incorrectly replaced individual environment settings")
	}

	if !base.EnableNewNoteActions || !base.SongReverbOverride.IsSet() || base.SongReverb || !profile.MaxPhysicalVoices.IsSet() || base.VoiceBudget.MaxPhysical != 0 {
		t.Fatal("environment and command line did not override earlier settings")
	}
}

func TestPlaylistLoopDefaults(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("one.yaml", []byte("version: '1.0'\nlist:\n  - file: song.it\n"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, test := range []struct {
		args           []string
		song, playlist bool
	}{
		{args: []string{"song.it"}},
		{args: []string{"-l", "song.it"}, song: true},
		{args: []string{"--loop-song", "song.it"}, song: true},
		{args: []string{"song.it", "next.xm"}},
		{args: []string{"one.yaml"}},
		{args: []string{"-L", "song.it"}, playlist: true},
	} {
		cmd := &cobra.Command{Use: "play"}
		options := config.NewConfig(playFlagCfg{})
		if err := options.Overlay(config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := cmd.ParseFlags(test.args); err != nil {
			t.Fatal(err)
		}

		list, err := getPlaylist(cmd.Flags().Args(), cmd.Flags(), options)
		if err != nil {
			t.Fatal(err)
		}

		count, set := list.GetSong(0).Loop.Count.Get()
		if list.IsLooping() != test.playlist || set != test.song || (set && count != -1) {
			t.Fatalf("unexpected repeat policy for %v: %+v",
				test.args,
				list)
		}
	}
}

func TestPlaylistExample(t *testing.T) {
	cmd := playlistExampleCmd
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	defer cmd.SetOut(nil)
	previous := playlistExampleOutputFilepath
	defer func() { playlistExampleOutputFilepath = previous }()
	playlistExampleOutputFilepath = ""
	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "examples", "playlist.yaml")
	if err := cmd.ParseFlags([]string{"--output", path}); err != nil {
		t.Fatal(err)
	}

	if err := cmd.RunE(cmd, nil); err != nil {
		t.Fatal(err)
	}

	data, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(stdout.Bytes(), data) || bytes.Contains(data, []byte("{}")) {
		t.Fatalf("example outputs: stdout %q, file %q, error %v",
			stdout.String(),
			data,
			err)
	}

	list, err := playlist.ReadYAML(bytes.NewReader(data), "")
	if err != nil {
		t.Fatal(err)
	}

	first, _ := list.GetSong(0).End.Order.Get()
	second, _ := list.GetSong(1).End.Order.Get()
	row, _ := list.GetSong(1).End.Row.Get()
	start, _ := list.GetSong(2).Start.Order.Get()
	count, _ := list.GetSong(2).Loop.Count.Get()
	if first != 15 || second != 83 || row != 56 || start != 18 || count != -1 {
		t.Fatal(stdout.String())
	}
}

func TestPlaylistErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, test := range []struct {
		name, input string
		want        []string
	}{
		{"future.yaml", "version: '2.0'\nlist: [{file: song.it}]", []string{"unsupported playlist version", "2.0", "1.0"}},
		{"invalid.YML", "version: unknown\nlist: []", []string{"invalid playlist version", "unknown"}},
		{"syntax.yml", "list: [", []string{"yaml:"}},
	} {
		if err := os.WriteFile(test.name, []byte(test.input), 0600); err != nil {
			t.Fatal(err)
		}

		_, err := getPlaylist([]string{test.name}, playCmd.Flags(), playFlags)
		if err == nil || !strings.Contains(err.Error(), test.name) {
			t.Fatalf("%s: missing playlist error: %v",
				test.name,
				err)
		}

		for _, want := range test.want {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("expected %q in %v",
					want,
					err)
			}
		}
	}
}

func TestPlaylistOverrides(t *testing.T) {
	t.Chdir(t.TempDir())
	const input = "version: '1.0'\nlist:\n  - file: song.xm\n    start: {order: 3, row: 5}\n    tempo: 6\n    bpm: 125\n    loop: {count: 2}\n"
	if err := os.WriteFile("list.yaml", []byte(input), 0600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(".env", []byte("STARTING_ROW=8\nBPM=155\n"), 0600); err != nil {
		t.Fatal(err)
	}

	options := config.NewConfig(playFlagCfg{})
	cmd := &cobra.Command{Use: "play"}
	if err := options.Overlay(config.EnvFile, config.PFlags).Update(cmd); err != nil {
		t.Fatal(err)
	}

	if err := cmd.ParseFlags([]string{"--starting-row=0", "--tempo=-1", "--loop-song=false"}); err != nil {
		t.Fatal(err)
	}

	list, err := getPlaylist([]string{"list.yaml"}, cmd.Flags(), options)
	if err != nil {
		t.Fatal(err)
	}

	entry := list.GetSong(0)
	order, _ := entry.Start.Order.Get()
	row, rowSet := entry.Start.Row.Get()
	bpm, _ := entry.BPM.Get()
	loops, loopSet := entry.Loop.Count.Get()
	if order != 3 || !rowSet || row != 0 || bpm != 155 || entry.Tempo.IsSet() || !loopSet || loops != 0 {
		t.Fatalf("unexpected playlist settings: %+v", entry)
	}
}

func TestInvalidPlaybackModes(t *testing.T) {
	for _, args := range [][]string{
		{"--player=bad"},
		{"--platform=bad"},
		{"--interpolation=bad"},
		{"--paula=bad"},
		{"--mix-profile=bad"},
		{"--quirks=bad"},
		{"--opl3", "--opl2-rhythm"},
		{"--opl3", "--dual-opl2"},
		{"--dual-opl2", "--opl2-rhythm"},
		{"--interpolation=cubic", "--cubic-interpolation=false"},
		{"--song-reverb-depth=17"},
		{"--max-physical-voices=-1"},
		{"--mix-profile=ft2", "--soft-panning"},
	} {
		cmd := &cobra.Command{Use: "play"}
		options := newProfileFlags()
		if err := options.Overlay(config.PFlags).Update(cmd); err != nil {
			t.Fatal(err)
		}

		if err := cmd.ParseFlags(args); err != nil {
			t.Fatal(err)
		}

		if _, _, err := resolvePlayback(cmd.Flags(), options, config.NewConfig(deviceCommon.Settings{})); err == nil {
			t.Fatalf("accepted invalid settings: %v",
				args)
		}
	}
}
