package host

import (
	"errors"
	"math"

	"github.com/gotracker/playback/plugin"
)

type midiResolver struct {
	port    *endpoint
	enabled bool
	err     error
}

func (resolver *midiResolver) ResolveMIDI(config plugin.MIDIConfig) (func() (plugin.MIDIEndpoint, error), bool) {
	if math.Abs(config.Latency) > 10 {
		resolver.err = errors.New("invalid port latency")
		return nil, false
	}

	resolver.port.latency += config.Latency
	resolver.port.timing = resolver.enabled && config.SendTiming

	return func() (plugin.MIDIEndpoint, error) {
		return resolver.port, nil
	}, true
}
