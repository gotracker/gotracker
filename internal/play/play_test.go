package play

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/playlist"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/render"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/tracing"
)

func TestRenderWorkers(t *testing.T) {
	previous := runtime.GOMAXPROCS(0)
	defer runtime.GOMAXPROCS(previous)
	for _, test := range []struct{ procs, defaultCount, maximum int }{
		{1, 1, 1}, {2, 2, 2}, {3, 3, 3}, {4, 4, 4},
		{5, 4, 4}, {6, 4, 4}, {7, 4, 5}, {12, 4, 10},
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
			if got, want := cfg.renderWorkers(), min(max(1, requested), test.maximum); got != want {
				t.Fatalf("GOMAXPROCS=%d requested=%d: got %d, want %d",
					test.procs,
					requested,
					got,
					want)
			}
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
				if (workers != nil) != (!scalar && settings.RenderWorkers > 1) {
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
