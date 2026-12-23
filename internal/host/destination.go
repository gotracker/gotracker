package host

import (
	"fmt"
	"io"
	"sync"

	"github.com/gotracker/playback/plugin"
)

type destination struct {
	mu       sync.Mutex
	output   Output
	channels uint16
	clock    bool
}

type channelOutput struct {
	destination *destination
	channels    uint16
	clock       bool
}

func (session *Session) acquireOutput(route Route) (Output, error) {
	id, err := resolvePort(session.Ports, false, route.Output)
	if err != nil {
		return nil, err
	}

	if session.destinations == nil {
		session.destinations = make(map[uint32]*destination)
	}

	target := session.destinations[id]
	if target == nil {
		target = &destination{}
		session.destinations[id] = target
	}

	target.mu.Lock()
	defer target.mu.Unlock()
	channels := uint16(0xffff)
	if route.Channel != 0 {
		channels = 1 << (route.Channel - 1)
	}

	clock := session.Profile.Clock == "leader" && route.Timing
	if target.channels&channels != 0 || clock && target.clock {
		return nil, fmt.Errorf("MIDI destination %q channel or timing already in use",
			route.Output)
	}

	if target.output == nil {
		target.output, err = session.Ports.OpenOutput(id)
		if err != nil {
			return nil, err
		}
	}

	target.channels |= channels
	target.clock = target.clock || clock
	return &channelOutput{
		destination: target,
		channels:    channels,
		clock:       clock,
	}, nil
}

func (output *channelOutput) Write(event plugin.MIDIEvent) error {
	return output.writeCancelable(event, nil)
}

func (output *channelOutput) writeCancelable(event plugin.MIDIEvent, abort <-chan struct{}) error {
	target := output.destination
	target.mu.Lock()
	defer target.mu.Unlock()
	if output.channels == 0 {
		return io.ErrClosedPipe
	}

	return writeMIDI(target.output, event, abort)
}

func (output *channelOutput) Close() error {
	target := output.destination
	target.mu.Lock()
	defer target.mu.Unlock()
	if output.channels == 0 {
		return nil
	}

	target.channels &^= output.channels
	output.channels = 0
	if output.clock {
		target.clock = false
	}

	if target.channels != 0 {
		return nil
	}

	device := target.output
	target.output = nil
	return device.Close()
}
