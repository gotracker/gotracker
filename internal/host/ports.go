package host

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/gotracker/playback/plugin"
)

type Output interface {
	io.Closer
	Write(plugin.MIDIEvent) error
}

type Receiver func(plugin.MIDIEvent, time.Time)

type Ports interface {
	List(input bool) ([]plugin.MIDIPort, error)
	OpenInput(uint32, Receiver) (io.Closer, error)
	OpenOutput(uint32) (Output, error)
}

var SystemPorts Ports = unavailable{}

type unavailable struct{}

var errUnavailable = errors.New("MIDI ports unavailable on this platform")

func (unavailable) List(bool) ([]plugin.MIDIPort, error)          { return nil, errUnavailable }
func (unavailable) OpenInput(uint32, Receiver) (io.Closer, error) { return nil, errUnavailable }
func (unavailable) OpenOutput(uint32) (Output, error)             { return nil, errUnavailable }

func resolvePort(ports Ports, input bool, name string) (uint32, error) {
	if name == "" {
		return 0, errors.New("missing approved MIDI port name")
	}

	list, err := ports.List(input)
	if err != nil {
		return 0, err
	}

	var match *plugin.MIDIPort
	for index := range list {
		port := &list[index]
		if port.Name != name && port.FriendlyName != name {
			continue
		}

		if match != nil {
			return 0, fmt.Errorf("ambiguous MIDI port %q",
				name)
		}

		match = port
	}

	if match == nil {
		return 0, fmt.Errorf("MIDI port %q not found",
			name)
	}

	return match.ID, nil
}
