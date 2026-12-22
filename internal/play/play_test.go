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
	"github.com/gotracker/gotracker/internal/playlist"
	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/player/machine"
	machineSettings "github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/player/render"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/plugin"
	"github.com/gotracker/playback/song"
	"github.com/gotracker/playback/tracing"
)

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
}

func (*capturePort) ListAudio(bool) ([]string, error) { return []string{"loop"}, nil }

func (port *capturePort) OpenAudio(route host.AudioRoute, stream *host.Stream) (io.Closer, error) {
	port.opened++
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
	return nil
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
