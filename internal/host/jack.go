package host

import (
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"time"

	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/volume"
	"github.com/gotracker/playback/plugin"
)

type JACKConfig struct {
	Library, SHA256 string
	Send, Return    [2]string
}

func (config JACKConfig) validate(route Route) error {
	if config.Library == "" || len(config.SHA256) != 64 {
		return errors.New("JACK requires an approved library and SHA256")
	}

	if route.Input != "" && route.Output == route.Input {
		return errors.New("JACK MIDI feedback")
	}

	for _, send := range config.Send {
		if send != "" && (send == config.Return[0] || send == config.Return[1]) {
			return errors.New("JACK audio feedback")
		}
	}

	if route.Audio != nil && (config.Return[0] == "" || config.Return[1] == "" || route.Audio.Send != "" && (config.Send[0] == "" || config.Send[1] == "")) {
		return errors.New("JACK requires a stereo port pair")
	}

	return nil
}

type jackDriver interface {
	io.Closer
	ports() []string
	start(*jackClient, Route) error
	rate() int
}

var loadJACK = func(JACKConfig) (jackDriver, error) {
	return nil, errors.New("JACK support not built: requires Windows amd64 and -tags jack")
}

func JACKPorts(config JACKConfig) ([]string, error) {
	driver, err := loadJACK(config)
	if err != nil {
		return nil, err
	}

	return driver.ports(), driver.Close()
}

type jackClient struct {
	stream   *Stream
	cancel   func()
	input    Receiver
	output   chan scheduled
	next     scheduled
	rate     int
	lost     atomic.Bool
	stopped  atomic.Bool
	drained  atomic.Bool
	frames   atomic.Int32
	pending  atomic.Int32
	acked    atomic.Uint64
	inFlight int32
	sounding notes
	running  bool
}

const (
	jackAudioPorts = 4
	jackEventLimit = 2048
)

func (client *jackClient) portFailed(index int) {
	if index < jackAudioPorts {
		client.failStream()
		return
	}

	client.disconnect()
}

func (client *jackClient) disconnect() {
	client.lost.Store(true)
	client.failStream()
}

func (client *jackClient) failStream() {
	if !client.stopped.CompareAndSwap(false, true) {
		return
	}

	if client.stream != nil && client.stream.failed.Load() == nil {
		client.stream.Fail(io.ErrClosedPipe)
	}

	if client.cancel != nil {
		client.cancel()
	}
}

func (client *jackClient) handlesCleanup() bool {
	return client.stopped.Load()
}

func (client *jackClient) drainProgress() uint64 {
	return client.acked.Load()
}

func (client *jackClient) Write(event plugin.MIDIEvent) error {
	return client.writeScheduled(scheduled{when: time.Now(), event: event})
}

func (client *jackClient) writeScheduled(item scheduled) error {
	if client.lost.Load() || client.stopped.Load() {
		return io.ErrClosedPipe
	}

	client.pending.Add(1)
	select {
	case client.output <- item:
		return nil
	default:
		client.pending.Add(-1)
		return errors.New("JACK MIDI queue full")
	}
}

func (client *jackClient) Close() error {
	const (
		minimumWait = 250 * time.Millisecond
		drainMargin = 50 * time.Millisecond
	)
	timeout := minimumWait
	if client.rate > 0 {
		period := time.Duration(client.frames.Load()) * time.Second / time.Duration(client.rate)
		timeout = max(minimumWait, 2*period+drainMargin)
	}

	progress := client.drainProgress()
	deadline := time.Now().Add(timeout)
	for !client.lost.Load() && (client.stopped.Load() && !client.drained.Load() || client.pending.Load() != 0) {
		if current := client.drainProgress(); current != progress {
			progress = current
			deadline = time.Now().Add(timeout)
		} else if time.Now().After(deadline) {
			return errors.New("JACK did not drain")
		}

		time.Sleep(time.Millisecond)
	}

	if client.lost.Load() {
		return io.ErrClosedPipe
	}

	return nil
}

func (client *jackClient) OpenAudio(route AudioRoute, stream *Stream) (io.Closer, error) {
	client.stream = stream
	return client, nil
}

func (client *jackClient) ListAudio(bool) ([]string, error) { return nil, nil }

func (client *jackClient) drainFailure(write func(int, plugin.MIDIEvent) bool) {
	if !client.next.when.IsZero() {
		client.next = scheduled{}
		client.pending.Add(-1)
	}

	for range len(client.output) {
		<-client.output
		client.pending.Add(-1)
	}

	if client.drained.Load() || client.lost.Load() {
		return
	}

	send := func(event plugin.MIDIEvent) error {
		if client.inFlight >= jackEventLimit || write == nil || !write(0, event) {
			return io.ErrShortWrite
		}

		client.pending.Add(1)
		client.inFlight++
		return nil
	}
	if client.running {
		if err := send(short(0xfc, 0, 0)); err != nil {
			return
		}

		client.running = false
	}

	if err := client.sounding.drain(send); err == nil {
		client.drained.Store(true)
	}
}

func (client *jackClient) cycle(start time.Time, frames int, inputs, outputs [2][]float32, write func(int, plugin.MIDIEvent) bool) {
	client.frames.Store(int32(frames))
	if client.inFlight > 0 {
		client.acked.Add(uint64(client.inFlight))
		client.pending.Add(-client.inFlight)
		client.inFlight = 0
	}

	if client.stream != nil && client.stream.failed.Load() != nil {
		client.failStream()
	}

	if client.stopped.Load() {
		clear(outputs[0])
		clear(outputs[1])
		client.drainFailure(write)
		return
	}

	if client.stream != nil {
		for frame := range frames {
			if inputs[0] != nil {
				client.stream.Capture(mixing.StereoFrame{volume.Volume(inputs[0][frame]), volume.Volume(inputs[1][frame])})
			}

			if outputs[0] != nil {
				sample := client.stream.Render()
				outputs[0][frame] = float32(sample[0])
				outputs[1][frame] = float32(sample[1])
			}
		}
	}

	if write == nil {
		return
	}

	for range cap(client.output) {
		if client.next.when.IsZero() {
			select {
			case client.next = <-client.output:
			default:
				return
			}
		}

		offset := max(0, int(client.next.when.Sub(start)*time.Duration(client.rate)/time.Second))
		if offset >= frames || client.stopped.Load() {
			return
		}

		event := client.next.event
		if !write(offset, event) {
			client.disconnect()
			return
		}

		if event.SysEx == nil {
			client.sounding.record(event.Short)
			switch event.Short[0] {
			case 0xfa, 0xfb:
				client.running = true
			case 0xfc:
				client.running = false
			}
		}

		client.next = scheduled{}
		client.inFlight++
	}
}

func (session *Session) openJack(route Route, savedProcessor func(*endpoint) (plugin.Processor, error)) (*mappedDevice, error) {
	driver, err := loadJACK(*route.JACK)
	if err != nil {
		return nil, err
	}

	client := &jackClient{
		rate:   driver.rate(),
		output: make(chan scheduled, jackEventLimit),
	}

	if client.rate < 8000 || client.rate > 384000 {
		return nil, errors.Join(fmt.Errorf("invalid JACK rate %d", client.rate), driver.Close())
	}

	var output Output
	if route.Output != "" {
		output = client
	}

	port := newEndpoint(output)
	client.cancel = port.cancel
	if route.Input != "" {
		client.input = func(event plugin.MIDIEvent, when time.Time) {
			if !isTiming(event.Short[0]) {
				port.receive(event, when)
			}
		}
	}

	processor, err := savedProcessor(port)
	if err != nil {
		return nil, errors.Join(err, port.Close(), driver.Close())
	}

	device := &mappedDevice{
		Processor: processor,
		controls:  route.Controls,
		jack:      driver,
	}

	if route.Audio != nil {
		config := *route.Audio
		config.Rate = client.rate
		device.audio, err = openAudio(client, config, session.Rate, session.Report)
		if err != nil {
			return nil, errors.Join(err, device.Close())
		}
	}

	if err := driver.start(client, route); err != nil {
		return nil, errors.Join(err, device.Close())
	}

	return device, nil
}
