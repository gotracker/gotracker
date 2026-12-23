package vst

import "github.com/gotracker/playback/plugin"

type processor struct {
	*plugin.VST2
	paused bool
}

func (proc *processor) SetTransport(position plugin.Transport) {
	if position.Transition == plugin.Pause || position.Transition == plugin.Seek && !proc.paused {
		proc.VST2.Process(nil, nil, plugin.Context{Rate: position.Rate})
	}

	proc.paused = position.Transition == plugin.Pause
	proc.VST2.SetTransport(position)
}
