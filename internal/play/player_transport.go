package play

import (
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/plugin"
)

type entryFade struct {
	ticks, remaining int
	started, holding bool
	observer         plugin.TransportReceiver
	position         plugin.Transport
}

func (fade *entryFade) SetTransport(pos plugin.Transport) {
	previous := fade.position
	if fade.holding && previous.Rate > 0 && previous.Denominator > 0 {
		const quarterNotesPerWholeNote = 4
		const barTolerance = 1e-9
		beats := float64(pos.Frame-previous.Frame) * previous.Tempo / (60 * float64(previous.Rate))
		pos.PPQ = previous.PPQ + beats
		pos.Bar = previous.Bar
		measure := float64(quarterNotesPerWholeNote*previous.Numerator) / float64(previous.Denominator)
		if measure > 0 && pos.PPQ+barTolerance >= pos.Bar+measure {
			pos.Bar += measure
			pos.PPQ = max(pos.PPQ, pos.Bar)
		}
	}

	fade.position = pos
	fade.observer.SetTransport(pos)
}

type playerTransport struct {
	machine.TransportControl
	player *Player
}

func (control playerTransport) SeekBeat(beat float64) error {
	return control.player.seek(beat)
}
