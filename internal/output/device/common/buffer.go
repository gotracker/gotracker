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

type Row struct {
	render.RowRender
	Song   int
	Orders int
}

type Buffer struct {
	queued     *atomic.Int64
	Row        Row
	SamplesLen int
	free       chan<- *Buffer
	frames     []mixing.StereoFrame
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
	buf.Row.RowRender = row
	buf.SamplesLen = len(bus.Frames)
	buf.frames, bus.Frames = bus.Frames, buf.frames[:0]
}

func (buf *Buffer) Premix(data *output.PremixData) {
	buf.Row.RowRender = *data.Userdata.(*render.RowRender)
	buf.SamplesLen = data.SamplesLen
	buf.frames = buf.frames[:0]
	buf.mixed.Flatten(data.SamplesLen, data.Data)
	buf.gain = data.MixerVolume
}

func (buf *Buffer) PCM(channels int, format sampling.Format) []byte {
	buf.pcm = buf.pcm[:0]
	if buf.SamplesLen == 0 {
		return buf.pcm
	}

	if len(buf.frames) != 0 && format == sampling.Format16BitLESigned {
		bus := mixing.StereoMixer{Frames: buf.frames}
		buf.pcm = bus.AppendPCM16LE(slices.Grow(buf.pcm, buf.SamplesLen*4))
		return buf.pcm
	}

	if buf.formatter == nil || format != buf.format {
		buf.format = format
		buf.formatter = sampling.GetFormatter(format)
	}

	if len(buf.frames) == 0 {
		buf.pcm = buf.mixed.AppendPCM(buf.pcm, channels, buf.gain, buf.formatter)
		return buf.pcm
	}

	stride := buf.formatter.Size()
	size := buf.SamplesLen * 2 * stride
	buf.pcm = slices.Grow(buf.pcm, size)[:size]
	for idx, pair := range buf.frames {
		for lane, value := range pair {
			_ = buf.formatter.WriteAt(buf.pcm, int64((2*idx+lane)*stride), value)
		}
	}

	return buf.pcm
}

func (buf *Buffer) Ints(channels, bits int) [][]int32 {
	buf.ints = slices.Grow(buf.ints[:0], channels)[:channels]
	for lane, samples := range buf.ints {
		buf.ints[lane] = slices.Grow(samples[:0], buf.SamplesLen)[:buf.SamplesLen]
	}

	if len(buf.frames) == 0 {
		buf.mixed.WriteInts(buf.ints, bits, buf.gain)
	} else {
		for idx, pair := range buf.frames {
			buf.ints[0][idx] = pair[0].ToIntSample(bits)
			buf.ints[1][idx] = pair[1].ToIntSample(bits)
		}
	}

	return buf.ints
}
