package vst

import "github.com/gotracker/playback/plugin"

type processor struct {
	*plugin.VST2
	clock  *plugin.Transport
	paused bool
}

func (proc *processor) SetTransport(position plugin.Transport) {
	if clock := proc.clock; clock != nil && clock.Frame == position.Frame {
		position.PPQ, position.Bar = clock.PPQ, clock.Bar
	}

	if position.Transition == plugin.Pause || position.Transition == plugin.Seek && !proc.paused {
		proc.VST2.Process(nil, nil, plugin.Context{Rate: position.Rate})
	}

	proc.paused = position.Transition == plugin.Pause
	proc.VST2.SetTransport(position)
}
