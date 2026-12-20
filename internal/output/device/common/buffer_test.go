package common

import (
	"bytes"
	"slices"
	"testing"

	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/mixing/volume"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/player/render"
)

func TestBufferOwnership(t *testing.T) {
	free := NewBuffers(2)
	first, second := <-free, <-free
	var bus mixing.StereoMixer
	bus.Begin(2, 1)
	bus.Frames[0] = mixing.StereoFrame{0.5, -0.25}
	want := bus.AppendPCM16LE(nil)
	first.Stereo(render.RowRender{Order: 5}, &bus)
	pcm := first.PCM(2, sampling.Format16BitLESigned)
	bus.Begin(960, 1)
	second.Stereo(render.RowRender{Order: 6}, &bus)
	second.Release()
	if <-free != second || first.Row.Order != 5 || !bytes.Equal(pcm, want) || !bytes.Equal(first.PCM(2, sampling.Format16BitLESigned), want) {
		t.Fatal("a later tick overwrote in-flight audio or metadata")
	}

	first.Release()
	if allocs := testing.AllocsPerRun(50, func() {
		bus.Begin(960, 1)
		second.Stereo(render.RowRender{}, &bus)
		second.PCM(2, sampling.Format16BitLESigned)
		second.Ints(2, 16)
	}); allocs != 0 {
		t.Fatalf("warmed device output allocated %g objects",
			allocs)
	}
}

func TestBufferConversions(t *testing.T) {
	for _, channels := range []int{1, 2, 4} {
		mix := mixing.Mixer{
			Channels: channels,
		}

		pan := volume.Matrix{
			Channels:     channels,
			StaticMatrix: volume.StaticMatrix{1, 1, 1, 1},
		}

		frames := mixing.MixBuffer{
			{
				Channels:     channels,
				StaticMatrix: volume.StaticMatrix{0.5, -0.25, 0.75, -1},
			},
		}

		row := render.RowRender{
			Order: 7,
		}

		data := output.PremixData{
			SamplesLen:  1,
			MixerVolume: 0.5,
			Userdata:    &row,
			Data: []mixing.ChannelData{
				{
					{
						Data:      frames,
						PanMatrix: pan,
						Volume:    1,
					},
				},
			},
		}

		var buf Buffer
		if channels == 2 {
			bus := mixing.StereoMixer{
				Frames: []mixing.StereoFrame{
					{0.25, -0.125},
				},
			}

			buf.Stereo(row, &bus)
		} else {
			buf.Premix(&data)
		}

		row.Order = 9
		for _, format := range []sampling.Format{sampling.Format8BitSigned, sampling.Format8BitUnsigned, sampling.Format16BitLESigned} {
			want := mix.Flatten(1, data.Data, data.MixerVolume, format)
			if buf.Row.Order != 7 || !bytes.Equal(buf.PCM(channels, format), want) {
				t.Fatalf("%d channels, format %d: metadata or PCM mismatch",
					channels,
					format)
			}
		}

		got := buf.Ints(channels, 16)
		for lane, want := range mix.FlattenToInts(channels, 1, 16, data.Data, data.MixerVolume) {
			if !slices.Equal(got[lane], want) {
				t.Fatalf("%d channels: lane %d differs",
					channels,
					lane)
			}
		}
	}
}
