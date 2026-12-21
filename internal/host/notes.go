package host

import "github.com/gotracker/playback/plugin"

type channelNotes struct {
	active        [128]uint16
	sustain, used bool
}

type notes [16]channelNotes

func (state *notes) record(message [3]byte) {
	if message[0] < 128 || message[0] >= 240 || message[1] >= 128 {
		return
	}

	channel := &state[message[0]&15]
	channel.used = true
	count := &channel.active[message[1]]
	switch message[0] & 0xf0 {
	case 0x90:
		if message[2] != 0 {
			if *count < 65535 {
				*count++
			}
			return
		}

		fallthrough
	case 0x80:
		if *count > 0 {
			*count--
		}

	case 0xb0:
		switch message[1] {
		case 64:
			channel.sustain = message[2] >= 64
		case 120, 123:
			clear(channel.active[:])
		case 121:
			channel.sustain = false
		}
	}
}

func (state *notes) release(send func(plugin.MIDIEvent) error) error {
	defer clear(state[:])
	for index, channel := range state {
		if !channel.used {
			continue
		}

		id := byte(index)
		if channel.sustain {
			if err := send(short(0xb0|id, 64, 0)); err != nil {
				return err
			}
		}

		for key, count := range channel.active {
			for range count {
				if err := send(short(0x80|id, byte(key), 0)); err != nil {
					return err
				}
			}
		}

		for _, event := range []plugin.MIDIEvent{short(0xb0|id, 123, 0), short(0xb0|id, 120, 0), short(0xe0|id, 0, 64)} {
			if err := send(event); err != nil {
				return err
			}
		}
	}

	return nil
}
