package common

import (
	"bytes"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/mixing/volume"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/player/render"
)

func TestBackendFrameQueue(t *testing.T) {
	var first, second FrameQueue
	var queued, other atomic.Int64
	free := NewBuffers(1)
	buf := <-free
	buf.SamplesLen = 10
	buf.Track(&queued)
	counter := buf.Transfer()
	first.Append(nil, 2)
	first.Append(counter, 6)
	second.Append(counter, 4)
	buf.Release()
	buf = <-free
	buf.SamplesLen = 5
	buf.Track(&other)
	second.Append(buf.Transfer(), buf.SamplesLen)
	buf.Release()

	first.Advance(2)
	if queued.Load() != 10 || other.Load() != 5 {
		t.Fatal("source release or silence consumed audio")
	}

	first.Advance(6)
	first.Advance(4)
	if queued.Load() != 6 {
		t.Fatal("incorrect partial playback", queued.Load())
	}

	first.Advance(100)
	first.Reset()
	second.Advance(6)
	if queued.Load() != 0 || other.Load() != 3 {
		t.Fatal("incorrect split playback", queued.Load(), other.Load())
	}

	second.Reset()
	second.Reset()
	if queued.Load() != 0 || other.Load() != 0 {
		t.Fatal("incorrect cleanup", queued.Load(), other.Load())
	}
}

func TestSpeakerBufferOwnership(t *testing.T) {
	buf := <-NewBuffers(1)
	samples := []volume.Volume{0, 0.125, 0.25, 0.375, 0.5, 0.625, 0.75, 0.875}
	buf.Speakers(render.RowRender{Order: 3}, samples, 8)
	clear(samples)
	pcm, ints := buf.PCM(8, sampling.Format16BitLESigned), buf.Ints(8, 16)
	if len(pcm) != 16 || buf.SamplesLen != 1 || buf.Row.Order != 3 {
		t.Fatal("unexpected speaker block")
	}

	for lane := range 8 {
		if pcm[lane*2] != 0 || pcm[lane*2+1] != byte(lane*16) || ints[lane][0] != int32(lane*4096) {
			t.Fatalf("lost lane %d: %x %v",
				lane,
				pcm,
				ints)
		}
	}
}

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

func TestStereoBufferOutputLayouts(t *testing.T) {
	bus := mixing.StereoMixer{
		Frames: []mixing.StereoFrame{
			{0.25, -0.125},
			{1, -1},
			{0, 0},
		},
	}

	matrices := mixing.MixBuffer{
		{Channels: 2, StaticMatrix: volume.StaticMatrix{0.25, -0.125}},
		{Channels: 2, StaticMatrix: volume.StaticMatrix{1, -1}},
		{Channels: 2},
	}

	var buffer Buffer
	buffer.Stereo(render.RowRender{}, &bus)
	for _, channels := range []int{1, 2, 4, 1} {
		for format := sampling.Format8BitUnsigned; format <= sampling.Format64BitBEFloat; format++ {
			want := matrices.AppendPCM(nil, channels, 1, sampling.GetFormatter(format))
			if got := buffer.PCM(channels, format); !bytes.Equal(got, want) {
				t.Fatalf("%d channels, format %d: got %x, want %x",
					channels,
					format,
					got,
					want)
			}
		}

		for _, bits := range []int{8, 16, 24, 32} {
			got := buffer.Ints(channels, bits)
			for lane, want := range matrices.ToIntStream(channels, len(matrices), bits, 1) {
				if !slices.Equal(got[lane], want) {
					t.Fatalf("%d channels, %d bits, lane %d: got %v, want %v",
						channels,
						bits,
						lane,
						got[lane],
						want)
				}
			}
		}

		if allocs := testing.AllocsPerRun(50, func() {
			buffer.PCM(channels, sampling.Format64BitBEFloat)
			buffer.Ints(channels, 24)
		}); allocs != 0 {
			t.Fatalf("%d channels: warmed conversion allocated %g objects",
				channels,
				allocs)
		}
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
