package host

import (
	"errors"
	"fmt"
	"io"
	"math"
	"sync/atomic"

	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/volume"
	"github.com/gotracker/playback/plugin"
)

type AudioRoute struct {
	Send, Return                      string
	Rate, Buffer, Delay, Offset, Tail int
	Swap, Mono, Master                bool
}

func (route AudioRoute) validate() error {
	if route.Return == "" || route.Return == route.Send {
		return errors.New("missing audio return or feedback to send")
	}

	if route.Rate != 0 && (route.Rate < 8000 || route.Rate > 192000) || route.Buffer < 0 || route.Buffer > 65536 || route.Delay < 0 || route.Delay > 1920000 || route.Offset < -1920000 || route.Offset > 1920000 || route.Tail < 0 || route.Tail > 5760000 {
		return errors.New("invalid audio rate, delay, tail or buffer")
	}

	return nil
}

type AudioPorts interface {
	ListAudio(input bool) ([]string, error)
	OpenAudio(AudioRoute, *Stream) (io.Closer, error)
}

type unavailableAudio struct{}

func (unavailableAudio) ListAudio(bool) ([]string, error) {
	return nil, errors.New("system audio routes require Windows")
}

func (unavailableAudio) OpenAudio(AudioRoute, *Stream) (io.Closer, error) {
	return nil, errors.New("system audio routes require Windows")
}

var SystemAudio AudioPorts = unavailableAudio{}

type frameQueue struct {
	frames      []mixing.StereoFrame
	read, write atomic.Uint64
}

func (queue *frameQueue) size() int { return int(queue.write.Load() - queue.read.Load()) }

func (queue *frameQueue) push(sample mixing.StereoFrame) bool {
	pos := queue.write.Load()
	if pos-queue.read.Load() >= uint64(len(queue.frames)) {
		return false
	}

	queue.frames[pos%uint64(len(queue.frames))] = sample
	queue.write.Store(pos + 1)
	return true
}

func (queue *frameQueue) pop() (mixing.StereoFrame, bool) {
	pos := queue.read.Load()
	if pos == queue.write.Load() {
		return mixing.StereoFrame{}, false
	}

	sample := queue.frames[pos%uint64(len(queue.frames))]
	queue.read.Store(pos + 1)
	return sample, true
}

type Stream struct {
	send, capture frameQueue
	discardBefore atomic.Uint64
	failed        atomic.Pointer[error]
	dropped       atomic.Int64
}

func (stream *Stream) Capture(sample mixing.StereoFrame) {
	if !stream.capture.push(sample) {
		stream.dropped.Add(1)
	}
}

func (stream *Stream) Render() mixing.StereoFrame {
	if cutoff := stream.discardBefore.Load(); stream.send.read.Load() < cutoff {
		stream.send.read.Store(cutoff)
	}

	frame, _ := stream.send.pop()
	return frame
}

func (stream *Stream) Fail(err error) {
	if err != nil {
		stream.failed.CompareAndSwap(nil, &err)
	}
}

type audioReturn struct {
	Stream
	config                  AudioRoute
	device                  io.Closer
	position                plugin.Transport
	delay                   int
	phase, sendPhase, drift float64
	last, next, previous    mixing.StereoFrame
	ready                   bool
	missing, pending        int
	underruns               int64
	bypassOnFailure         bool
	reported                bool
	report                  func(string)
}

func openAudio(ports AudioPorts, route AudioRoute, rate int, report func(string)) (*audioReturn, error) {
	if err := route.validate(); err != nil {
		return nil, err
	}

	if ports == nil {
		ports = SystemAudio
	}

	if route.Rate == 0 {
		route.Rate = rate
	}

	if route.Rate <= 0 {
		return nil, errors.New("missing audio rate")
	}

	if route.Buffer == 0 {
		route.Buffer = route.Rate / 20
	}

	route.Buffer = max(2, route.Buffer)
	stream := &audioReturn{config: route, report: report}
	capacity := max(route.Rate/2, route.Buffer*4)
	stream.send.frames = make([]mixing.StereoFrame, capacity)
	stream.capture.frames = make([]mixing.StereoFrame, capacity)
	device, err := ports.OpenAudio(route, &stream.Stream)
	if err != nil {
		return nil, err
	}

	stream.device = device
	return stream, nil
}

func (stream *audioReturn) transport(pos plugin.Transport) {
	if pos.Rate != stream.position.Rate || pos.Transition == plugin.Start || pos.Transition == plugin.Seek || pos.Transition == plugin.Resume {
		config := stream.config
		buffer := int(math.Round(float64(config.Buffer) * float64(pos.Rate) / float64(config.Rate)))
		stream.delay = max(0, config.Delay+config.Offset+buffer-int(max(0, pos.Frame-pos.AudibleFrame)))
	}

	stream.position = pos
	switch pos.Transition {
	case plugin.Seek, plugin.Pause, plugin.Stop:
		stream.discardBefore.Store(stream.send.write.Load())
		stream.capture.read.Store(stream.capture.write.Load())
		stream.ready = false
		stream.phase, stream.sendPhase, stream.drift = 0, 0, 0
		stream.previous = mixing.StereoFrame{}
		stream.missing, stream.pending = 0, 0
	}
}

func interpolate(left, right mixing.StereoFrame, fraction float64) mixing.StereoFrame {
	weight := volume.Volume(fraction)
	return mixing.StereoFrame{left[0] + (right[0]-left[0])*weight, left[1] + (right[1]-left[1])*weight}
}

func (stream *audioReturn) process(input, output []mixing.StereoFrame, rate int) {
	if rate <= 0 || stream.failed.Load() != nil {
		clear(output)
		stream.pending = 0
		return
	}

	config := stream.config
	step := float64(config.Rate) / float64(rate)
	if config.Send != "" {
		for _, sample := range input {
			for stream.sendPhase < 1 {
				value := sample
				if step != 1 {
					value = interpolate(stream.previous, sample, stream.sendPhase)
				}

				if !stream.send.push(value) {
					stream.dropped.Add(1)
				}

				stream.sendPhase += 1 / step
			}

			stream.sendPhase--
			stream.previous = sample
		}
	}

	clear(output)
	if stream.position.Playing && !stream.position.Draining {
		stream.pending = config.Tail + stream.latency()
	} else {
		stream.pending = max(0, stream.pending-len(output))
	}

	available := stream.capture.size()
	if !stream.ready && available >= config.Buffer {
		if available > config.Buffer {
			stream.capture.read.Add(uint64(available - config.Buffer))
		}

		stream.last, _ = stream.capture.pop()
		stream.next, _ = stream.capture.pop()
		stream.ready = true
	}

	if !stream.ready {
		stream.missing += len(output)
		if stream.missing > rate && !stream.reported {
			stream.Fail(fmt.Errorf("no frames from %q for one second", config.Return))
			stream.reported = true
			if stream.report != nil {
				stream.report("audio return is not delivering frames: " + config.Return)
			}
		}

		return
	}

	stream.missing = 0
	errorFrames := float64(stream.capture.size()+2-config.Buffer) - stream.phase
	stream.drift += 0.01 * (min(0.002, max(-0.002, errorFrames/float64(config.Rate))) - stream.drift)
	for index := range output {
		for stream.phase >= 1 {
			frame, ok := stream.capture.pop()
			if !ok {
				stream.underruns++
				stream.ready = false
				stream.phase = 0
				return
			}

			stream.last, stream.next = stream.next, frame
			stream.phase--
		}

		frame := interpolate(stream.last, stream.next, stream.phase)
		if config.Swap {
			frame[0], frame[1] = frame[1], frame[0]
		}

		if config.Mono {
			frame[0] = (frame[0] + frame[1]) / 2
			frame[1] = frame[0]
		}

		output[index] = frame
		stream.phase += step * (1 + stream.drift)
	}
}

func (stream *audioReturn) latency() int {
	return stream.delay
}

func (stream *audioReturn) captureError() error {
	failure := stream.failed.Load()
	if failure == nil {
		return nil
	}

	if !stream.bypassOnFailure {
		return *failure
	}

	if !stream.reported && stream.report != nil {
		stream.reported = true
		stream.report((*failure).Error())
	}

	return nil
}

func (stream *audioReturn) close() error {
	err := stream.device.Close()
	err = errors.Join(err, stream.captureError())

	if stream.report != nil && (stream.dropped.Load() > 0 || stream.underruns > 0) {
		stream.report(fmt.Sprintf("%s: %d dropped frames, %d underruns",
			stream.config.Return,
			stream.dropped.Load(),
			stream.underruns))
	}

	return err
}
