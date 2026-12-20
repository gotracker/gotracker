package play

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	deviceCommon "github.com/gotracker/gotracker/internal/output/device/common"
	"github.com/gotracker/gotracker/internal/playlist"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/render"
	"github.com/gotracker/playback/player/sampler"
	"github.com/gotracker/playback/tracing"
)

func TestQueuedPCM(t *testing.T) {
	for _, channels := range []int{1, 2, 4} {
		cfg := &deviceCommon.Settings{Channels: channels, SamplesPerSecond: 48000, StereoSeparation: 65}
		var reference []byte
		var metadata []render.RowRender
		for _, scalar := range []bool{true, false} {
			queue := newRenderer(t.Context(), 2)
			list := playlist.New()
			list.Add(playlist.Song{Filepath: "../../test/ode_to_protracker.mod"})
			err := queue.renderSongs(list, nil, &Settings{DisableBlockVoices: scalar}, cfg, func(engine machine.MachineTicker, cfg *deviceCommon.Settings, out *sampler.Sampler, _ time.Duration, _ tracing.Tracer) error {
				if (out.Stereo != nil) != (channels == 2) || (out.Stereo != nil && out.Stereo.DisableBlockVoices != scalar) || out.ReusePremix != (channels != 2) {
					t.Fatal("wrong CLI rendering mode")
				}

				if scalar {
					out.Stereo, out.OnStereo, out.ReusePremix = nil, nil, false
					out.OnGenerate = func(data *output.PremixData) {
						metadata = append(metadata, *data.Userdata.(*render.RowRender))
						pcm := out.Mixer().Flatten(data.SamplesLen, data.Data, data.MixerVolume, sampling.Format16BitLESigned)
						reference = append(reference, pcm...)
					}
				}

				for tick := range 24 {
					if err := engine.Tick(out); err != nil {
						t.Fatal(err)
					}

					if scalar || tick%2 == 0 {
						continue
					}

					for idx := tick - 1; idx <= tick; idx++ {
						buf := <-queue.outBufs
						row, want := buf.Row, metadata[idx]
						if row.Song != 1 || row.Orders != engine.GetNumOrders() || row.Order != want.Order || row.Row != want.Row || row.Tick != want.Tick || (row.RowText == nil) != (want.RowText == nil) {
							t.Fatalf("metadata mismatch on tick %d",
								idx)
						}

						pcm := buf.PCM(channels, sampling.Format16BitLESigned)
						if len(pcm) == 0 || !bytes.HasPrefix(reference, pcm) {
							t.Fatalf("%d-channel output mismatch on tick %d",
								channels,
								idx)
						}

						reference = reference[len(pcm):]
						buf.Release()
					}
				}

				return nil
			})
			if err != nil || !queue.playedAtLeastOneEntry {
				t.Fatalf("playlist failed: %v",
					err)
			}
		}

		if len(reference) != 0 {
			t.Fatal("missing PCM")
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
