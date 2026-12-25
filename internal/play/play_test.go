package play

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/gotracker/gotracker/internal/host"
	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	deviceFile "github.com/gotracker/gotracker/internal/output/device/file"
	"github.com/gotracker/gotracker/internal/playlist"
	"github.com/gotracker/playback/filter"
	itFeature "github.com/gotracker/playback/format/it/feature"
	xmLayout "github.com/gotracker/playback/format/xm/layout"
	"github.com/gotracker/playback/index"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/period"
	"github.com/gotracker/playback/player/feature"
	"github.com/gotracker/playback/player/machine"
	machineSettings "github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/render"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/plugin"
	"github.com/gotracker/playback/song"
	"github.com/gotracker/playback/tracing"
)

func renderProfilePCM(t *testing.T, profile PlaybackProfile, file string, endRow int, out deviceCommon.Settings) []byte {
	t.Helper()
	out.Channels = 2
	return renderProfileWAV(t, profile, file, endRow, out)[44:]
}

func renderProfileWAV(t *testing.T, profile PlaybackProfile, file string, endRow int, out deviceCommon.Settings) []byte {
	t.Helper()
	list := playlist.New()
	entry := playlist.Song{Filepath: filepath.Join("../../test", file)}
	entry.End.Order.Set(0)
	entry.End.Row.Set(endRow)
	list.Add(entry)
	settings := Settings{Playback: profile, NumPremixBuffers: 2}
	out.Name, out.Filepath = "file", filepath.Join(t.TempDir(), "song.wav")
	out.BitsPerSample = 16
	var diagnostic bytes.Buffer
	played, err := Playlist(list, nil, &settings, &out, &DebugSettings{}, log.New(&diagnostic, "", 0))
	if err != nil || !played {
		t.Fatal(err, diagnostic.String())
	}

	wav, err := os.ReadFile(out.Filepath)
	if err != nil || len(wav) <= 44 || len(bytes.Trim(wav[44:], "\x00")) == 0 {
		t.Fatalf("%s: no audio for %s: %v",
			profile.Name,
			file,
			err)
	}

	return wav
}

func TestExportFirstSong(t *testing.T) {
	for _, ext := range []string{".wav", ".flac"} {
		t.Run(ext, func(t *testing.T) {
			if _, ok := deviceFile.GetFileDevice(ext); !ok {
				t.Skip("encoder not built")
			}

			dir := t.TempDir()
			invalid := filepath.Join(dir, "invalid.it")
			if err := os.WriteFile(invalid, []byte("not a module"), 0600); err != nil {
				t.Fatal(err)
			}

			export := func(input, dest string) error {
				list := playlist.New()
				entry := playlist.Song{Filepath: input}
				entry.End.Order.Set(0)
				entry.End.Row.Set(1)
				list.Add(entry)
				out := deviceCommon.Settings{Name: "file", Filepath: dest, Channels: 2, SamplesPerSecond: 48000, BitsPerSample: 16}
				_, err := Playlist(list, nil, &Settings{NumPremixBuffers: 2}, &out, &DebugSettings{}, log.New(io.Discard, "", 0))
				return err
			}

			previous := []byte("previous export")
			dest := filepath.Join(dir, "existing"+ext)
			if err := os.WriteFile(dest, previous, 0600); err != nil {
				t.Fatal(err)
			}

			for _, input := range []string{filepath.Join(dir, "missing.it"), invalid} {
				fresh := input + ext
				if err := export(input, fresh); err == nil {
					t.Fatal("accepted", input)
				}

				if _, err := os.Stat(fresh); !errors.Is(err, os.ErrNotExist) {
					t.Error("failed export created output", fresh, err)
				}

				if err := export(input, dest); err == nil {
					t.Fatal("accepted", input)
				}

				if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, previous) {
					t.Error("failed export changed destination", input, len(got), err)
				}
			}

			if err := export("../../test/ode_to_protracker.mod", dest); err != nil {
				t.Fatal(err)
			}

			if got, err := os.ReadFile(dest); err != nil || len(got) <= len(previous) {
				t.Fatal("successful export did not replace destination", len(got), err)
			}
		})
	}
}

func TestRackWAVOutput(t *testing.T) {
	for _, test := range []struct {
		name, song string
		channels   int
		mask       uint32
		bass       bool
	}{
		{"pt2/4*covox", "1942.mod", 4, 0x33, false},
		{"st3/2*gus", "celestial_fantasia.s3m", 6, 0x3f, false},
		{"it/2*gus+2*covox", "fq-hypno.it", 8, 0x63f, false},
		{"it/4*sb16", "fq-hypno.it", 8, 0x63f, true},
		{"pt2/covox", "1942.mod", 6, 0x3f, true},
	} {
		profile, err := LookupProfile(test.name)
		if err != nil {
			t.Fatal(err)
		}

		profile.BassFeed = test.bass
		wav := renderProfileWAV(t, profile, test.song, 8, deviceCommon.Settings{Channels: test.channels, SamplesPerSecond: 48000, StereoSeparation: 100, WAVFormatEx: true})
		order := binary.LittleEndian
		if len(wav) <= 68 || order.Uint32(wav[4:]) != uint32(len(wav)-8) || order.Uint32(wav[16:]) != 40 || order.Uint16(wav[20:]) != 0xfffe || int(order.Uint16(wav[22:])) != test.channels || order.Uint32(wav[40:]) != test.mask || string(wav[60:64]) != "data" || order.Uint32(wav[64:]) != uint32(len(wav)-68) {
			t.Fatalf("invalid extended WAV header: %s",
				test.name)
		}

		pcm := wav[68:]
		if len(pcm)%(test.channels*2) != 0 {
			t.Fatal("partial speaker frame")
		}

		var active [8]bool
		for index := 0; index < len(pcm); index += 2 {
			if order.Uint16(pcm[index:]) != 0 {
				active[index/2%test.channels] = true
			}
		}

		if !active[0] || !active[test.channels-2] || test.channels > 4 && active[3] != test.bass {
			t.Fatalf("unexpected active speakers for %s: %v",
				test.name,
				active)
		}
	}
}

func TestOPL3FileOutput(t *testing.T) {
	render := func(profile PlaybackProfile) []byte {
		t.Helper()
		return renderProfilePCM(t, profile, "adlib.s3m", 1, deviceCommon.Settings{SamplesPerSecond: 44100, StereoSeparation: 50})
	}

	mono := DefaultProfile()
	mono.OPL3.Set(false)
	legacy, stereo := render(mono), render(DefaultProfile())
	if len(legacy) != len(stereo) || bytes.Equal(legacy, stereo) {
		t.Fatal("OPL3 must change the synthesis without changing the song timing")
	}

	sb16, err := LookupProfile("st3/sb16")
	if err != nil {
		t.Fatal(err)
	}

	desktop, err := LookupProfile("openmpt")
	if err != nil {
		t.Fatal(err)
	}

	if historical := render(sb16); bytes.Equal(stereo, historical) || !bytes.Equal(stereo, render(desktop)) {
		t.Fatal("the SB16 driver must be distinct and leave desktop playback unchanged")
	}
}

func TestCrossFormatProfiles(t *testing.T) {
	for _, test := range []struct {
		file, profile, baseline string
	}{
		{"Tremor.xm", "pt2/sb16", "default/sb16"},
		{"fq-hypno.it", "st3/ess", "default/ess"},
	} {
		t.Run(test.profile, func(t *testing.T) {
			render := func(name string) []byte {
				t.Helper()
				profile, err := LookupProfile(name)
				if err != nil {
					t.Fatal(err)
				}

				return renderProfilePCM(t, profile, test.file, 8, deviceCommon.Settings{SamplesPerSecond: 48000, StereoSeparation: 100})
			}

			if bytes.Equal(render(test.profile), render(test.baseline)) {
				t.Fatalf("%s had no effect on %s compared with %s",
					test.profile,
					test.file,
					test.baseline)
			}
		})
	}
}

func TestPT2CovoxIT(t *testing.T) {
	for _, name := range []string{"pt2/covox", "pt2/sb16"} {
		profile, err := LookupProfile(name)
		if err != nil {
			t.Fatal(err)
		}

		out := deviceCommon.Settings{SamplesPerSecond: 48000, StereoSeparation: 100}
		raw := renderProfilePCM(t, profile, "fq-hypno.it", 8, out)
		unequal := 0
		for offset := 0; offset < len(raw); offset += 4 {
			if !bytes.Equal(raw[offset:offset+2], raw[offset+2:offset+4]) {
				unequal++
			}
		}

		if (unequal == 0) != (name == "pt2/covox") {
			t.Fatalf("%s: %d of %d frames have unequal channels",
				name,
				unequal,
				len(raw)/4)
		}
	}
}

func TestPT2AudioDriveModels(t *testing.T) {
	renders := make(map[machineSettings.Platform][]byte)
	for _, test := range []struct {
		name     string
		platform machineSettings.Platform
		mono     bool
	}{
		{"pt2/es488", machineSettings.PlatformES488, true},
		{"pt2/es688", machineSettings.PlatformES688, false},
		{"pt2/es1488", machineSettings.PlatformES1488, true},
		{"pt2/es1688", machineSettings.PlatformESS, false},
		{"pt2/ess", machineSettings.PlatformESS, false},
		{"pt2/es1868", machineSettings.PlatformES1868, false},
		{"pt2/es1869", machineSettings.PlatformES1869, false},
		{"pt2/solo-1", machineSettings.PlatformES1869, false},
		{"pt2/es1968", machineSettings.PlatformES1968, false},
		{"pt2/allegro", machineSettings.PlatformES1968, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			profile, err := LookupProfile(test.name)
			if err != nil || profile.Platform != test.platform {
				t.Fatalf("selected %s: %v",
					profile.Platform,
					err)
			}

			out := deviceCommon.Settings{SamplesPerSecond: 48000, StereoSeparation: 100}
			raw := renderProfilePCM(t, profile, "mothershipftw-stroberev2.xm", 16, out)
			mono := true
			for offset := 0; offset < len(raw); offset += 4 {
				if !bytes.Equal(raw[offset:offset+2], raw[offset+2:offset+4]) {
					mono = false
					break
				}
			}

			if mono != test.mono {
				t.Fatalf("unexpected mono=%t at full separation",
					mono)
			}

			if previous, ok := renders[test.platform]; ok && !bytes.Equal(previous, raw) {
				t.Fatalf("alias changed %s output",
					test.platform)
			}

			renders[test.platform] = raw
		})
	}

	clocks := []machineSettings.Platform{machineSettings.PlatformESS, machineSettings.PlatformES1868, machineSettings.PlatformES1869}
	for index, platform := range clocks {
		for _, other := range clocks[:index] {
			if bytes.Equal(renders[platform], renders[other]) {
				t.Errorf("%s and %s produced identical audio at different card clocks",
					platform,
					other)
			}
		}
	}
}

func TestPT2ESSOutputChannels(t *testing.T) {
	profile, err := LookupProfile("pt2/ess")
	if err != nil {
		t.Fatal(err)
	}

	for side := range 2 {
		queue := newRenderer(t.Context(), 1)
		queue.offline = true
		list := playlist.New()
		list.Add(playlist.Song{Filepath: "../../test/mothershipftw-stroberev2.xm"})
		channels := 0
		queue.configure = func(_ *machineSettings.UserSettings, data song.Data) error {
			channels = data.GetNumChannels()
			return nil
		}

		cfg := Settings{Playback: profile, RenderWorkers: 2}
		device := deviceCommon.Settings{Channels: 2, SamplesPerSecond: profile.SamplesPerSecond, StereoSeparation: profile.StereoSeparation}
		var audible [2]int
		err := queue.renderSongs(list, nil, &cfg, &device, func(engine machine.MachineTicker, _ *deviceCommon.Settings, out *sampler.Sampler, _ time.Duration, _ tracing.Tracer) error {
			control := engine.(interface {
				SetChannelMute(index.Channel, bool) error
			})
			for slot := range channels {
				lane := [4]int{0, 1, 1, 0}[slot%4]
				if err := control.SetChannelMute(index.Channel(slot), lane != side); err != nil {
					return err
				}
			}

			out.OnStereo = nil
			for range 64 {
				if err := engine.Tick(out); err != nil {
					return err
				}

				for _, frame := range out.Stereo.Frames {
					for lane, value := range frame {
						if value != 0 {
							audible[lane]++
						}
					}
				}
			}

			return nil
		})
		if err != nil || audible[side] == 0 || audible[1-side] != 0 {
			t.Fatalf("PT2/ESS side %d: nonzero samples %v: %v",
				side,
				audible,
				err)
		}
	}
}

func sustainedMOD(t *testing.T) string {
	t.Helper()
	const headerSize, patternSize, sampleSize = 1084, 1024, 64
	module := make([]byte, headerSize+patternSize)
	module[43], module[45], module[49] = sampleSize/2, 64, sampleSize/2
	module[950] = 1
	copy(module[1080:], "M.K.")
	copy(module[headerSize:], []byte{1, 0xac, 0x10, 0})
	module = append(module, bytes.Repeat([]byte{64}, sampleSize)...)
	path := filepath.Join(t.TempDir(), "sustained.mod")
	if err := os.WriteFile(path, module, 0600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestPlaylistFadeout(t *testing.T) {
	const rate, tickFrames, frameBytes = 8000, 160, 4
	tone := sustainedMOD(t)
	export := func(entries ...playlist.Song) []byte {
		t.Helper()
		list := playlist.New()
		for _, entry := range entries {
			list.Add(entry)
		}

		cfg := Settings{RenderWorkers: 1, NumPremixBuffers: 1}
		out := deviceCommon.Settings{Name: "file", Filepath: filepath.Join(t.TempDir(), "fade.wav"), Channels: 2, SamplesPerSecond: rate, BitsPerSample: 16, StereoSeparation: 100}
		if played, err := Playlist(list, nil, &cfg, &out, &DebugSettings{}, log.New(io.Discard, "", 0)); err != nil || !played {
			t.Fatal("playlist", played, err)
		}

		data, err := os.ReadFile(out.Filepath)
		if err != nil {
			t.Fatal(err)
		}

		return data[44:]
	}

	empty := playlist.Song{Filepath: tone}
	empty.End.Order.Set(0)
	empty.End.Row.Set(0)
	empty.Fadeout.Length.Set(12)
	if pcm := export(empty); len(pcm) != 0 {
		t.Fatalf("entry stopped before its first tick produced %d frames",
			len(pcm)/frameBytes)
	}

	for _, explicit := range []bool{false, true} {
		entry := playlist.Song{Filepath: tone}
		if explicit {
			entry.End.Order.Set(0)
			entry.End.Row.Set(4)
		}

		plain := export(entry)
		entry.Fadeout.Length.Set(0)
		if !bytes.Equal(plain, export(entry)) {
			t.Fatal("zero fade changed output")
		}

		for _, length := range []int{1, 12} {
			faded := entry
			faded.Fadeout.Length.Set(length)
			data := export(faded, entry)
			frames := length * tickFrames
			if len(data) != 2*len(plain)+frames*frameBytes || !bytes.HasPrefix(data, plain) || !bytes.HasSuffix(data, plain) {
				t.Errorf("explicit=%t length=%d: got %d frames, want two entries of %d plus %d fade frames",
					explicit,
					length,
					len(data)/frameBytes,
					len(plain)/frameBytes,
					frames)
				continue
			}

			level := int16(binary.LittleEndian.Uint16(plain[len(plain)-frameBytes:]))
			if level < 1000 {
				t.Fatal("missing sustained sample", level)
			}

			for frame := range frames {
				got := int16(binary.LittleEndian.Uint16(data[len(plain)+frame*frameBytes:]))
				want := int16(int(level) * (frames - frame - 1) / frames)
				if got < want-1 || got > want+1 || frame == frames-1 && got != 0 {
					t.Fatalf("fade frame %d: got %d, want %d",
						frame,
						got,
						want)
				}
			}
		}
	}
}

func TestLiveFadeAfterRepeat(t *testing.T) {
	const passTicks = 64 * 6
	const fadeTicks = 2
	entry := playlist.Song{Filepath: sustainedMOD(t)}
	entry.Loop.Count.Set(1)
	entry.Fadeout.Length.Set(fadeTicks)
	for _, channels := range []int{1, 2, 6} {
		list := playlist.New()
		list.Add(entry)
		queue := newRenderer(t.Context(), 1)
		cfg := &deviceCommon.Settings{Channels: channels, SamplesPerSecond: 8000, StereoSeparation: 100}
		err := queue.renderSongs(list, nil, &Settings{RenderWorkers: 1}, cfg, func(engine machine.MachineTicker, _ *deviceCommon.Settings, out *sampler.Sampler, _ time.Duration, _ tracing.Tracer) error {
			player := Player{ctx: t.Context(), m: engine, s: out, fade: queue.fade}
			var levels [2*passTicks + fadeTicks]int32
			for tick := range levels {
				if err := player.update(time.Hour); err != nil {
					t.Fatal("live tick", channels, tick, err)
				}

				buffer := <-queue.outBufs
				lane := buffer.Ints(channels, 24)[0]
				levels[tick] = lane[len(lane)-1]
				buffer.Release()
			}

			level := levels[passTicks-1]
			ending := levels[2*passTicks-1:]
			if level <= 0 || ending[0] != level || ending[1] != level/2 || ending[2] != 0 {
				t.Fatal("repeat and fade levels", channels, level, ending)
			}

			if err := player.update(time.Hour); !errors.Is(err, song.ErrStopSong) {
				t.Fatal("expected stop after fade", channels, err)
			}

			return nil
		})
		if err != nil || !queue.playedAtLeastOneEntry || queue.queued.Load() != 0 {
			t.Fatal("live playback", channels, err)
		}
	}
}

func TestSongRepeatPolicy(t *testing.T) {
	for _, test := range []struct {
		name                   string
		all, offline, file, xm bool
		loop                   playlist.Loop
		want                   int
	}{
		{name: "direct"},
		{name: "repeat song", loop: playlist.Loop{Count: playlist.NewLoopForever()}, want: -1},
		{name: "playlist count", loop: playlist.Loop{Count: playlist.NewLoopCount(2)}, want: 2},
		{name: "play once", loop: playlist.Loop{Count: playlist.NewLoopCount(0)}},
		{name: "all IT subsongs", all: true},
		{name: "IT option on XM", all: true, xm: true},
		{name: "offline", offline: true},
		{name: "file prevents repeats", file: true, loop: playlist.Loop{Count: playlist.NewLoopForever()}},
	} {
		t.Run(test.name, func(t *testing.T) {
			queue := newRenderer(t.Context(), 1)
			queue.offline = test.offline
			list := playlist.New()
			path := "../../test/fq-hypno.it"
			if test.xm {
				path = "../../test/Tremor.xm"
			}

			list.Add(playlist.Song{Filepath: path, Loop: test.loop})
			cfg := Settings{RenderWorkers: 1, Playback: DefaultProfile()}
			if test.all {
				cfg.Playback.ITAllSubsongs.Set(true)
			}

			var features []feature.Feature
			if test.file {
				features = append(features, feature.SongLoop{Count: 0})
				list.SetLooping(true)
			}

			queue.configure = func(us *machineSettings.UserSettings, _ song.Data) error {
				if queue.song != 0 || us.SongLoopCount != test.want || us.ITAllSubsongs != test.all {
					t.Fatalf("song=%d repeats=%d all=%t",
						queue.song,
						us.SongLoopCount,
						us.ITAllSubsongs)
				}

				return nil
			}

			out := deviceCommon.Settings{Channels: 2, SamplesPerSecond: 48000}
			err := queue.renderSongs(list, features, &cfg, &out, func(engine machine.MachineTicker, _ *deviceCommon.Settings, _ *sampler.Sampler, _ time.Duration, _ tracing.Tracer) error {
				if engine.CanOrderLoop() != (test.want != 0) {
					t.Fatal("machine repeat setting did not match the resolved loop count")
				}

				return nil
			})
			if err != nil || queue.song != 1 {
				t.Fatal(err, queue.song)
			}
		})
	}
}

func TestITFeaturePrecedence(t *testing.T) {
	for _, manual := range []bool{false, true} {
		queue := newRenderer(t.Context(), 1)
		queue.offline = true
		list := playlist.New()
		list.Add(playlist.Song{Filepath: "../../test/fq-hypno.it"})
		list.Add(playlist.Song{Filepath: "../../test/Tremor.xm"})
		cfg := Settings{RenderWorkers: 1, Playback: DefaultProfile()}
		if manual {
			cfg.Playback.ITEnableNNA.Set(false)
			cfg.Playback.ITLongChannelOutput.Set(false)
			cfg.Playback.SkipRowText.Set(false)
		}

		features := []feature.Feature{itFeature.LongChannelOutput{Enabled: true}, itFeature.NewNoteActions{Enabled: manual}}
		queue.configure = func(us *machineSettings.UserSettings, data song.Data) error {
			wantLong := !manual || queue.song != 0
			if us.LongChannelOutput != wantLong || us.EnableNewNoteActions != (queue.song != 0) || us.SkipRowText == manual {
				t.Fatalf("unexpected display or note settings for song %d, manual=%t",
					queue.song,
					manual)
			}

			return nil
		}

		err := queue.renderSongs(list, features, &cfg, &deviceCommon.Settings{Channels: 2, SamplesPerSecond: 44100}, func(machine.MachineTicker, *deviceCommon.Settings, *sampler.Sampler, time.Duration, tracing.Tracer) error {
			return nil
		})
		if err != nil || queue.song != 2 {
			t.Fatal("mixed-format playlist", err, queue.song)
		}
	}
}

func TestLinearSlidesBeforeLoad(t *testing.T) {
	for _, linear := range []bool{true, false} {
		queue := newRenderer(t.Context(), 1)
		list := playlist.New()
		list.Add(playlist.Song{Filepath: "../../test/Tremor.xm"})
		cfg := Settings{RenderWorkers: 1, Playback: DefaultProfile()}
		cfg.Playback.LinearSlides.Set(linear)
		loaded := errors.New("loaded")
		queue.configure = func(us *machineSettings.UserSettings, data song.Data) error {
			_, isLinear := data.(*xmLayout.Song[period.Linear])
			_, isAmiga := data.(*xmLayout.Song[period.Amiga])
			if isLinear != linear || isAmiga == linear {
				t.Fatalf("linear-slides=%t loaded %T",
					linear,
					data)
			}

			return loaded
		}
		err := queue.renderSongs(list, nil, &cfg, &deviceCommon.Settings{Channels: 2, SamplesPerSecond: 44100}, nil)
		if !errors.Is(err, loaded) {
			t.Fatal(err)
		}
	}
}

func TestRenderWorkers(t *testing.T) {
	previous := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(previous)
	for _, test := range []struct{ procs, defaultCount, maximum int }{
		{1, 1, 1},
		{2, 2, 2},
		{3, 3, 3},
		{4, 4, 4},
		{5, 4, 4},
		{6, 4, 4},
		{7, 4, 5},
		{12, 4, 10},
	} {
		runtime.GOMAXPROCS(test.procs)
		if got := DefaultRenderWorkers(); got != test.defaultCount {
			t.Fatalf("GOMAXPROCS=%d: default %d, want %d",
				test.procs,
				got,
				test.defaultCount)
		}

		for _, requested := range []int{-2, 0, 1, 2, test.defaultCount, test.maximum, 1000} {
			cfg := Settings{RenderWorkers: requested}
			want := min(max(1, requested), test.maximum)
			if requested == 0 {
				want = test.defaultCount
			}

			if got := cfg.renderWorkers(); got != want {
				t.Fatalf("GOMAXPROCS=%d requested=%d: got %d, want %d",
					test.procs,
					requested,
					got,
					want)
			}
		}
	}
}

type capturePort struct {
	opened, closed int
	stop, done     chan struct{}
	stream         *host.Stream
	closeErr       error
}

func (*capturePort) ListAudio(bool) ([]string, error) { return []string{"loop"}, nil }

func (port *capturePort) OpenAudio(route host.AudioRoute, stream *host.Stream) (io.Closer, error) {
	port.opened++
	port.stream = stream
	port.stop, port.done = make(chan struct{}), make(chan struct{})
	fill := func(count int) {
		for range count {
			stream.Capture(mixing.StereoFrame{.5, -.5})
		}
	}

	fill(route.Buffer)
	go func() {
		defer close(port.done)
		ticker := time.NewTicker(5 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-port.stop:
				return
			case <-ticker.C:
				fill(route.Rate / 200)
			}
		}
	}()
	return port, nil
}

func (port *capturePort) Close() error {
	close(port.stop)
	<-port.done
	port.closed++
	return port.closeErr
}

func TestPlaylistCaptureFailure(t *testing.T) {
	previous := host.SystemAudio
	defer func() { host.SystemAudio = previous }()
	captureErr := errors.New("capture disconnected")
	for _, test := range []struct {
		name     string
		strict   bool
		closeErr error
		wantErr  error
		songs    int
	}{
		{"bypass", false, nil, nil, 2},
		{"cleanup", false, io.ErrClosedPipe, io.ErrClosedPipe, 1},
		{"strict", true, nil, captureErr, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			port := &capturePort{closeErr: test.closeErr}
			host.SystemAudio = port
			queue := newRenderer(t.Context(), 1)
			queue.profile = &host.Profile{
				Strict: test.strict,
				Slots:  map[uint32]string{1: "synth"},
				Routes: map[string]host.Route{"synth": {Approved: true, Audio: &host.AudioRoute{Return: "loop", Master: true}}},
			}

			var diagnostics bytes.Buffer
			queue.report = func(message string) { diagnostics.WriteString(message) }
			list := playlist.New()
			list.Add(playlist.Song{Filepath: "../../test/ode_to_protracker.mod"})
			list.Add(playlist.Song{Filepath: "../../test/Tremor.xm"})
			cfg := &deviceCommon.Settings{Channels: 2, SamplesPerSecond: 48000}
			err := queue.renderSongs(list, nil, &Settings{RenderWorkers: 1}, cfg, func(machine.MachineTicker, *deviceCommon.Settings, *sampler.Sampler, time.Duration, tracing.Tracer) error {
				if queue.song == 1 {
					port.stream.Fail(captureErr)
				}

				_, err := queue.session.Ready(nil, time.Now())
				return err
			})
			if !errors.Is(err, test.wantErr) || errors.Is(err, captureErr) != test.strict || port.opened != test.songs || port.closed != test.songs {
				t.Fatal(err, port.opened, port.closed)
			}

			if !test.strict && bytes.Count(diagnostics.Bytes(), []byte(captureErr.Error())) != 1 {
				t.Fatal(diagnostics.String())
			}
		})
	}
}

func TestLiveFileCapture(t *testing.T) {
	previous := host.SystemAudio
	defer func() { host.SystemAudio = previous }()
	port := &capturePort{}
	host.SystemAudio = port
	dir := t.TempDir()
	profile := filepath.Join(dir, "routes.yaml")
	data := []byte("studio:\n  slots: {1: synth}\n  routes:\n    synth:\n      approved: true\n      audio: {return: loop, buffer: 4800, tail: 480, master: true}\n")
	if err := os.WriteFile(profile, data, 0600); err != nil {
		t.Fatal(err)
	}

	var offlineFrames int
	for _, live := range []bool{false, true} {
		list := playlist.New()
		entry := playlist.Song{Filepath: "../../test/ode_to_protracker.mod"}
		entry.End.Order.Set(0)
		entry.End.Row.Set(1)
		list.Add(entry)
		settings := Settings{Routes: profile, Profile: "studio", RecordLive: live, StrictRoutes: live, NumPremixBuffers: 2}
		cfg := deviceCommon.Settings{Name: "file", Filepath: filepath.Join(dir, "capture.wav"), Channels: 2, SamplesPerSecond: 48000, BitsPerSample: 16, StereoSeparation: 100}
		var diagnostic bytes.Buffer
		played, err := Playlist(list, nil, &settings, &cfg, &DebugSettings{}, log.New(&diagnostic, "", 0))
		if err != nil || !played {
			t.Fatal(live, err, diagnostic.String())
		}

		wav, err := os.ReadFile(cfg.Filepath)
		if err != nil || len(wav) <= 44 || int(binary.LittleEndian.Uint32(wav[40:])) != len(wav)-44 {
			t.Fatal(err, len(wav))
		}

		frames := (len(wav) - 44) / 4
		if !live {
			if port.opened != 0 || !bytes.Contains(diagnostic.Bytes(), []byte("live route disabled")) {
				t.Fatal("offline device access", port.opened, diagnostic.String())
			}

			offlineFrames = frames
			continue
		}

		if port.opened != 1 || port.closed != 1 || frames != offlineFrames+4800+480 {
			t.Fatal("capture length or lifetime", offlineFrames, frames, port.opened, port.closed, diagnostic.String())
		}

		for _, frame := range []int{0, offlineFrames, frames - 1} {
			pair := wav[44+frame*4:]
			if int16(binary.LittleEndian.Uint16(pair)) <= 0 || int16(binary.LittleEndian.Uint16(pair[2:])) >= 0 {
				t.Fatal("missing stereo capture", frame, pair[:4])
			}
		}
	}
}

func TestWorkerQueue(t *testing.T) {
	if _, ok := any((*mixing.VoiceWorkers)(nil)).(queueAwareWorkers); !ok {
		t.Skip("Playback version does not support live worker feedback")
	}

	previous := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(previous)
	for _, offline := range []bool{false, true} {
		queue := newRenderer(t.Context(), 2)
		queue.offline = offline
		reads := 0
		queue.configure = func(us *machineSettings.UserSettings, _ song.Data) error {
			queued := us.Transport.QueuedFrames
			us.Transport.QueuedFrames = func() int64 {
				reads++
				return queued()
			}
			return nil
		}

		list := playlist.New()
		list.Add(playlist.Song{Filepath: "../../test/ode_to_protracker.mod"})
		cfg := &deviceCommon.Settings{Channels: 2, SamplesPerSecond: 48000}
		err := queue.renderSongs(list, nil, &Settings{}, cfg, func(engine machine.MachineTicker, _ *deviceCommon.Settings, out *sampler.Sampler, _ time.Duration, _ tracing.Tracer) error {
			wantPeriod := 0
			if offline {
				wantPeriod = 2400
			}

			if out.RenderPeriodFrames != wantPeriod {
				t.Fatalf("offline=%t: render period %d, want %d",
					offline,
					out.RenderPeriodFrames,
					wantPeriod)
			}

			before := reads
			if err := engine.Tick(out); err != nil {
				return err
			}

			buffer := <-queue.outBufs
			row := buffer.Row
			buffer.Release()
			if (row.RowText == nil) != offline || row.Tick != 0 || row.Orders != engine.GetNumOrders() {
				t.Fatalf("offline=%t: unexpected row metadata %+v",
					offline,
					row)
			}

			if out.Workers == nil || (reads > before) == offline {
				t.Fatalf("offline=%t: pool=%t, queue reads=%d",
					offline,
					out.Workers != nil,
					reads-before)
			}

			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestQueuedPCM(t *testing.T) {
	const ticksPerSong = 24
	previous := runtime.GOMAXPROCS(4)
	defer runtime.GOMAXPROCS(previous)
	for _, channels := range []int{1, 2, 4} {
		cfg := &deviceCommon.Settings{Channels: channels, SamplesPerSecond: 48000, StereoSeparation: 65}
		var reference []byte
		var metadata []render.RowRender
		for _, settings := range []Settings{
			{DisableBlockVoices: true, RenderWorkers: 4},
			{},
			{RenderWorkers: 1},
			{RenderWorkers: DefaultRenderWorkers()},
		} {
			scalar := settings.DisableBlockVoices
			remaining := reference
			var workers *mixing.VoiceWorkers
			var stats mixing.Telemetry
			queue := newRenderer(t.Context(), 2)
			list := playlist.New()
			list.Add(playlist.Song{Filepath: "../../test/ode_to_protracker.mod"})
			list.Add(playlist.Song{Filepath: "../../test/zeta_force_level_2.xm"})
			err := queue.renderSongs(list, nil, &settings, cfg, func(engine machine.MachineTicker, cfg *deviceCommon.Settings, out *sampler.Sampler, _ time.Duration, _ tracing.Tracer) error {
				if (out.Stereo != nil) != (channels == 2) || (out.Stereo != nil && out.Stereo.DisableBlockVoices != scalar) || out.ReusePremix != (channels != 2) {
					t.Fatal("wrong CLI rendering mode")
				}

				if queue.song > 1 && workers != out.Workers {
					t.Fatal("worker pool changed between songs")
				}

				workers = out.Workers
				if (workers != nil) != (!scalar && settings.RenderWorkers != 1) {
					t.Fatalf("unexpected worker pool: scalar=%t requested=%d",
						scalar,
						settings.RenderWorkers)
				}

				if out.Stereo != nil {
					out.Stereo.Telemetry = &stats
				} else {
					out.Mixer().Telemetry = &stats
				}

				if scalar {
					referenceOut := *out
					out = &referenceOut
					out.Stereo, out.OnStereo, out.ReusePremix = nil, nil, false
					out.OnGenerate = func(data *output.PremixData) {
						metadata = append(metadata, *data.Userdata.(*render.RowRender))
						pcm := out.Mixer().Flatten(data.SamplesLen, data.Data, data.MixerVolume, sampling.Format16BitLESigned)
						reference = append(reference, pcm...)
					}
				}

				for tick := range ticksPerSong {
					if err := engine.Tick(out); err != nil {
						t.Fatal(err)
					}

					if scalar || tick%2 == 0 {
						continue
					}

					for idx := tick - 1; idx <= tick; idx++ {
						buf := <-queue.outBufs
						row, want := buf.Row, metadata[(queue.song-1)*ticksPerSong+idx]
						if row.Song != queue.song || row.Orders != engine.GetNumOrders() || row.Order != want.Order || row.Row != want.Row || row.Tick != want.Tick || (row.RowText == nil) != (want.RowText == nil) {
							t.Fatalf("metadata mismatch on tick %d",
								idx)
						}

						pcm := buf.PCM(channels, sampling.Format16BitLESigned)
						if len(pcm) == 0 || !bytes.HasPrefix(remaining, pcm) {
							t.Fatalf("%d-channel output mismatch on tick %d",
								channels,
								idx)
						}

						remaining = remaining[len(pcm):]
						buf.Release()
					}
				}

				return nil
			})
			if err != nil || !queue.playedAtLeastOneEntry || queue.song != 2 {
				t.Fatalf("playlist failed: %v",
					err)
			}
			if len(remaining) != 0 {
				t.Fatal("missing PCM")
			}

			if workers != nil && workers.Jobs(1) != nil {
				t.Fatal("playlist did not close the worker pool")
			}

			if workers != nil && stats.WorkerVoices == 0 {
				t.Fatalf("%d channels: no worker jobs, voices=%+v blocks=%d fallbacks=%v",
					channels,
					stats.Voices,
					stats.VoiceBlocks.Count(),
					stats.Fallbacks)
			}
		}
	}
}

type transportLog []plugin.Transport

type routeProbe struct {
	opened, closed int
	fail           bool
}

func (probe *routeProbe) OpenSlot(number uint32, saved *filter.SavedPlugin, mix *filter.SlotMix) (plugin.Processor, bool, error) {
	if number == 2 && probe.fail {
		return nil, true, errors.New("setup failure")
	}

	if number != 1 {
		return nil, false, nil
	}

	probe.opened++
	return probe, true, nil
}

func (probe *routeProbe) Process(input, output []mixing.StereoFrame, ctx plugin.Context) {
	copy(output, input)
}

func (probe *routeProbe) PendingFrames() int             { return 0 }
func (probe *routeProbe) SetParameter(int, float32) bool { return false }

func (probe *routeProbe) Close() error {
	probe.closed++
	return nil
}

func (log *transportLog) SetTransport(pos plugin.Transport) { *log = append(*log, pos) }

type fadePort struct {
	host.Ports
	pointers []byte
	clocks   int
}

func (port *fadePort) List(bool) ([]plugin.MIDIPort, error) {
	return []plugin.MIDIPort{{ID: 1, Name: "clock"}}, nil
}

func (port *fadePort) OpenOutput(uint32) (host.Output, error) { return port, nil }
func (port *fadePort) Close() error                           { return nil }

func (port *fadePort) Write(event plugin.MIDIEvent) error {
	switch event.Short[0] {
	case 0xf2:
		port.pointers = append(port.pointers, event.Short[1:]...)
	case 0xf8:
		port.clocks++
	}

	return nil
}

func TestFadeTransport(t *testing.T) {
	const rowsPerMeasure, ticksPerRow, ticksPerBeat = 16, 6, 24
	const boundary = rowsPerMeasure * ticksPerRow
	const fadeTicks = boundary + 12
	entry := playlist.Song{Filepath: sustainedMOD(t)}
	entry.End.Order.Set(0)
	entry.End.Row.Set(rowsPerMeasure)
	entry.Fadeout.Length.Set(fadeTicks)
	list := playlist.New()
	list.Add(entry)
	queue := newRenderer(t.Context(), 1)
	port := &fadePort{}
	session := &host.Session{Ports: port, Rate: 8000, Profile: host.Profile{
		Clock:  "leader",
		Strict: true,
		Slots:  map[uint32]string{1: "clock"},
		Routes: map[string]host.Route{"clock": {Approved: true, Timing: true, Output: "clock"}},
	}}
	var observer transportLog
	queue.configure = func(us *machineSettings.UserSettings, _ song.Data) error {
		if err := session.Configure(us); err != nil {
			return err
		}

		us.Transport.Observer = &observer
		queue.session = session
		return nil
	}

	device := &deviceCommon.Settings{Channels: 2, SamplesPerSecond: 8000}
	err := queue.renderSongs(list, nil, &Settings{RenderWorkers: 1}, device, func(engine machine.MachineTicker, _ *deviceCommon.Settings, out *sampler.Sampler, _ time.Duration, _ tracing.Tracer) error {
		player := Player{ctx: t.Context(), m: engine, s: out, fade: queue.fade}
		for range boundary + fadeTicks {
			if err := player.update(time.Hour); err != nil {
				return err
			}

			(<-queue.outBufs).Release()
		}

		return nil
	})
	if err != nil || !queue.playedAtLeastOneEntry {
		t.Fatal("routed fade", err)
	}

	if !bytes.Equal(port.pointers, []byte{0, 0, 16, 0, 32, 0}) || port.clocks != boundary+fadeTicks {
		t.Error("MIDI song positions and clock count", port.pointers, port.clocks)
	}

	if len(observer) != boundary+fadeTicks+1 || observer[len(observer)-1].Transition != plugin.End {
		t.Fatalf("expected one update per tick and End, got %d positions",
			len(observer))
	}

	for tick, pos := range observer[boundary:] {
		want := float64(boundary+tick) / ticksPerBeat
		wantBar := float64((boundary+tick)/boundary) * 4
		if pos.Bar != wantBar || pos.PPQ < want-1e-9 || pos.PPQ > want+1e-9 {
			t.Fatalf("fade tick %d: bar %g, PPQ %g, want bar %g, PPQ %g",
				tick,
				pos.Bar,
				pos.PPQ,
				wantBar,
				want)
		}
	}
}

func TestEntryTransport(t *testing.T) {
	probe := &routeProbe{}
	queue := newRenderer(t.Context(), 2)
	list := playlist.New()
	var logs [2]transportLog
	for range logs {
		list.Add(playlist.Song{Filepath: "../../test/ode_to_protracker.mod"})
	}

	queue.configure = func(us *machineSettings.UserSettings, data song.Data) error {
		if us.Transport.Observer != nil {
			t.Fatal("prior entry retained")
		}

		us.Transport.Observer = &logs[queue.song]
		us.SlotHost = probe
		return nil
	}

	err := queue.renderSongs(list, nil, &Settings{RenderWorkers: 2}, &deviceCommon.Settings{Channels: 2, SamplesPerSecond: 48000}, func(engine machine.MachineTicker, cfg *deviceCommon.Settings, out *sampler.Sampler, interval time.Duration, tracer tracing.Tracer) error {
		for range 2 {
			if err := engine.Tick(out); err != nil {
				return err
			}
		}

		for range 2 {
			(<-queue.outBufs).Release()
		}

		if queue.song == 1 {
			return errors.New("failed playback")
		}

		return nil
	})
	if err != nil || queue.queued.Load() != 0 {
		t.Fatal(err, queue.queued.Load())
	}

	if probe.opened != 2 || probe.closed != 2 {
		t.Fatal(probe)
	}

	for entry, log := range logs {
		if len(log) != 3 || log[0].Transition != plugin.Start || log[1].AudibleFrame != 0 || log[1].Frame != int64(log[0].Frames) || log[2].Transition != []plugin.Transition{plugin.Stop, plugin.End}[entry] {
			t.Fatal(log)
		}
	}
}

func TestSeekDuringDrain(t *testing.T) {
	queue := newRenderer(t.Context(), 2)
	list := playlist.New()
	list.Add(playlist.Song{Filepath: "../../test/ode_to_protracker.mod"})
	device := &deviceCommon.Settings{Channels: 2, SamplesPerSecond: 48000}
	var rendered bool
	err := queue.renderSongs(list, nil, &Settings{}, device, func(engine machine.MachineTicker, _ *deviceCommon.Settings, out *sampler.Sampler, _ time.Duration, _ tracing.Tracer) error {
		player := Player{ctx: t.Context(), m: engine, s: out, session: &host.Session{}, draining: true, drained: 123}
		player.fade = &entryFade{ticks: 12, remaining: 5, started: true, holding: true}
		if err := player.seek(-1); err == nil || !player.draining || player.drained != 123 || !player.fade.holding || player.fade.remaining != 5 {
			t.Fatal("failed seek changed the tail drain")
		}

		if err := player.seek(1); err != nil || player.draining || player.drained != 0 {
			t.Fatal("seek did not reset the tail drain", err)
		}

		if player.fade.holding || player.fade.started || player.fade.remaining != 0 || player.fade.ticks != 12 {
			t.Fatal("seek did not reset the active fade", player.fade)
		}

		if err := player.update(0); err != nil {
			t.Fatal(err)
		}

		select {
		case buffer := <-queue.outBufs:
			buffer.Release()
			rendered = true
		default:
			t.Fatal("no audio after seek")
		}

		return nil
	})
	if err != nil || !rendered {
		t.Fatal("failed to render after seek", err)
	}
}

func TestQueueCancellation(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	queue := newRenderer(ctx, 1)
	buf := queue.acquire()
	failure := errors.New("output stopped")
	player, err := NewPlayer(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}

	cancel(failure)
	if queue.acquire() != nil || !errors.Is(player.WaitUntilDone(), failure) || !errors.Is(player.enqueueAndAwaitResponse(playerOperationPlay), failure) {
		t.Fatal("device cancellation did not stop producer")
	}

	buf.Release()
}

func TestPartialHostCleanup(t *testing.T) {
	probe := &routeProbe{fail: true}
	queue := newRenderer(t.Context(), 1)
	queue.configure = func(us *machineSettings.UserSettings, data song.Data) error { us.SlotHost = probe; return nil }
	list := playlist.New()
	list.Add(playlist.Song{Filepath: "../../test/ode_to_protracker.mod"})
	err := queue.renderSongs(list, nil, &Settings{}, &deviceCommon.Settings{Channels: 2, SamplesPerSecond: 48000}, nil)
	if err == nil || probe.opened != 1 || probe.closed != 1 {
		t.Fatal(err, probe)
	}
}
