package common

import (
	"slices"
	"sync/atomic"

	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/sampling"
	"github.com/gotracker/playback/mixing/volume"
	"github.com/gotracker/playback/output"
	"github.com/gotracker/playback/player/render"
)

type Buffer struct {
	queued     *atomic.Int64
	Row        Row
	SamplesLen int
	free       chan<- *Buffer
	frames     []mixing.StereoFrame
	speakers   []volume.Volume
	mixed      mixing.MixBuffer
	gain       volume.Volume
	pcm        []byte
	ints       [][]int32
	format     sampling.Format
	formatter  sampling.Formatter
}

func NewBuffers(count int) <-chan *Buffer {
	free := make(chan *Buffer, count)
	for range count {
		free <- &Buffer{free: free}
	}

	return free
}

func (buf *Buffer) Track(counter *atomic.Int64) {
	buf.queued = counter
	counter.Add(int64(buf.SamplesLen))
}

func (buf *Buffer) Transfer() *atomic.Int64 {
	queued := buf.queued
	buf.queued = nil
	return queued
}

func (buf *Buffer) Release() {
	if queued := buf.Transfer(); queued != nil {
		queued.Add(-int64(buf.SamplesLen))
	}

	buf.Row = Row{}
	buf.free <- buf
}

func (buf *Buffer) Stereo(row render.RowRender, bus *mixing.StereoMixer) {
	buf.speakers = buf.speakers[:0]
	buf.Row.RowRender = row
	buf.SamplesLen = len(bus.Frames)
	buf.frames, bus.Frames = bus.Frames, buf.frames[:0]
}

func (buf *Buffer) Premix(data *output.PremixData) {
	buf.speakers = buf.speakers[:0]
	buf.Row.RowRender = *data.Userdata.(*render.RowRender)
	buf.SamplesLen = data.SamplesLen
	buf.frames = buf.frames[:0]
	buf.mixed.Flatten(data.SamplesLen, data.Data)
	buf.gain = data.MixerVolume
}

func (buf *Buffer) Speakers(row render.RowRender, samples []volume.Volume, channels int) {
	buf.Row.RowRender = row
	buf.SamplesLen = len(samples) / channels
	buf.frames = buf.frames[:0]
	buf.speakers = append(buf.speakers[:0], samples...)
}

func (buf *Buffer) FadeOut(remaining, total int) {
	if buf.SamplesLen == 0 {
		return
	}

	channels := len(buf.speakers) / buf.SamplesLen
	for frame := range buf.SamplesLen {
		elapsed := float64(frame+1) / float64(buf.SamplesLen)
		gain := volume.Volume((float64(remaining) - elapsed) / float64(total))
		switch {
		case channels > 0:
			for channel := range channels {
				buf.speakers[frame*channels+channel] *= gain
			}

		case len(buf.frames) > 0:
			buf.frames[frame][0] *= gain
			buf.frames[frame][1] *= gain

		default:
			buf.mixed[frame] = buf.mixed[frame].Apply(gain)
		}
	}
}

func (buf *Buffer) PCM(channels int, format sampling.Format) []byte {
	buf.pcm = buf.pcm[:0]
	if buf.SamplesLen == 0 {
		return buf.pcm
	}

	if len(buf.frames) != 0 && channels == 2 && format == sampling.Format16BitLESigned {
		buf.pcm = mixing.StereoPCM16LE{}.MixTo(slices.Grow(buf.pcm, buf.SamplesLen*4), buf.frames)
		return buf.pcm
	}

	if buf.formatter == nil || format != buf.format {
		buf.format = format
		buf.formatter = sampling.GetFormatter(format)
	}

	if len(buf.speakers) != 0 {
		stride := buf.formatter.Size()
		size := len(buf.speakers) * stride
		buf.pcm = slices.Grow(buf.pcm, size)[:size]
		for index, sample := range buf.speakers {
			_ = buf.formatter.WriteAt(buf.pcm, int64(index*stride), sample)
		}
	} else if len(buf.frames) == 0 {
		buf.pcm = buf.mixed.AppendPCM(buf.pcm, channels, buf.gain, buf.formatter)
	} else {
		out := mixing.StereoPCMOutput{Channels: channels, Formatter: buf.formatter}
		buf.pcm = out.MixTo(buf.pcm, buf.frames)
	}

	return buf.pcm
}

func (buf *Buffer) PCM24LE(channels int) []byte {
	lanes := buf.Ints(channels, 24)
	buf.pcm = slices.Grow(buf.pcm[:0], buf.SamplesLen*channels*3)
	for frame := range buf.SamplesLen {
		for _, lane := range lanes {
			sample := lane[frame]
			buf.pcm = append(buf.pcm, byte(sample), byte(sample>>8), byte(sample>>16))
		}
	}

	return buf.pcm
}

func (buf *Buffer) Ints(channels, bits int) [][]int32 {
	buf.ints = slices.Grow(buf.ints[:0], channels)[:channels]
	for lane, samples := range buf.ints {
		buf.ints[lane] = slices.Grow(samples[:0], buf.SamplesLen)[:buf.SamplesLen]
	}

	if len(buf.speakers) != 0 {
		for lane, samples := range buf.ints {
			for index := range samples {
				samples[index] = buf.speakers[index*channels+lane].ToIntSample(bits)
			}
		}

		return buf.ints
	}

	if len(buf.frames) == 0 {
		return mixing.IntOutput{BitsPerSample: bits, Gain: buf.gain}.MixTo(buf.ints, buf.mixed)
	}

	return mixing.StereoIntOutput{BitsPerSample: bits}.MixTo(buf.ints, buf.frames)
}
