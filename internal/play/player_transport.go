package play

import "github.com/gotracker/playback/player/machine"

type playerTransport struct {
	machine.TransportControl
	player *Player
}

func (control playerTransport) SeekBeat(beat float64) error {
	return control.player.seek(beat)
}
