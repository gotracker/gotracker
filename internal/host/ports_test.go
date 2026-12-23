package host

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/plugin"
)

type virtualPorts struct {
	ports                     []plugin.MIDIPort
	receiver                  Receiver
	output                    Output
	openedInput, openedOutput uint32
	busy                      bool
}

func (ports *virtualPorts) List(input bool) ([]plugin.MIDIPort, error) { return ports.ports, nil }

func (ports *virtualPorts) OpenInput(id uint32, receive Receiver) (io.Closer, error) {
	if ports.busy {
		return nil, errors.New("input busy")
	}

	ports.receiver = receive
	ports.openedInput = id
	return ports, nil
}

func (ports *virtualPorts) OpenOutput(id uint32) (Output, error) {
	if ports.busy {
		return nil, errors.New("output busy")
	}

	ports.openedOutput = id
	return ports.output, nil
}

func (ports *virtualPorts) Close() error {
	ports.receiver = nil
	return nil
}

func TestVirtualPortHotplug(t *testing.T) {
	profile := Profile{
		Strict: true,
		Slots: map[uint32]string{
			1: "synth",
		},
		Routes: map[string]Route{
			"synth": {
				Approved: true,
				Input:    "cable",
				Output:   "network",
			},
		},
	}

	ports := &virtualPorts{}
	payload := append([]byte{0xf0}, make([]byte, 70000)...)
	payload = append(payload, 0xf7)
	for _, id := range []uint32{2, 0, 7} {
		sink := &recorder{}
		ports.output = sink
		ports.ports = []plugin.MIDIPort{{ID: 1, Name: "cable"}, {ID: 2, Name: "unrelated"}}
		if id != 0 {
			ports.ports[1] = plugin.MIDIPort{ID: id, Name: "network"}
		}

		session := Session{Profile: profile, Ports: ports}
		if err := session.Configure(&settings.UserSettings{}); err != nil {
			t.Fatal(err)
		}

		processor, _, err := session.OpenSlot(1, nil, &filter.SlotMix{})
		if id == 0 {
			if err == nil || processor != nil || ports.receiver != nil || sink.closed != 0 {
				t.Fatal("fell back to reused ID", err)
			}

			continue
		}

		if err != nil || ports.openedInput != 1 || ports.openedOutput != id {
			t.Fatal(id, err)
		}

		device := processor.(*mappedDevice)
		device.SetTransport(plugin.Transport{
			Transition: plugin.Start,
			Rate:       48000,
			Playing:    true,
			Frames:     32,
			Tempo:      125,
		})
		for _, event := range []plugin.MIDIEvent{
			short(0xc1, 3, 0),
			{SysEx: payload},
			short(0xb1, 1, 127),
		} {
			ports.receiver(event, time.Now())
			device.SendEvent(event)
		}

		incoming := &midiReturn{}
		device.Process(make([]mixing.StereoFrame, 32), nil, plugin.Context{Rate: 48000, Target: incoming})
		device.SetTransport(plugin.Transport{
			Transition: plugin.End,
		})
		if err := device.Close(); err != nil || ports.receiver != nil || sink.closed != 1 {
			t.Fatal(err, ports.receiver != nil, sink.closed)
		}

		for _, events := range [][]plugin.MIDIEvent{sink.events, incoming.events} {
			if len(events) < 3 || events[0].Short[0] != 0xc1 || !bytes.Equal(events[1].SysEx, payload) || events[2].Short[0] != 0xb1 {
				t.Fatal("lost or reordered messages", id, len(events))
			}
		}
	}
}

type midiReturn struct {
	plugin.Target
	events []plugin.MIDIEvent
}

func (target *midiReturn) SendEvent(event plugin.MIDIEvent) {
	target.events = append(target.events, event)
}

func TestResolvePort(t *testing.T) {
	ports := &virtualPorts{ports: []plugin.MIDIPort{{Name: "virtual", ID: 3}, {Name: "network", ID: 1}}}
	for _, id := range []uint32{3, 6} {
		ports.ports[0].ID = id
		if got, err := resolvePort(ports, false, "virtual"); got != id || err != nil {
			t.Fatal(got, err)
		}
	}

	ports.ports[1].Name = "virtual"
	for _, name := range []string{"virtual", "network", ""} {
		if _, err := resolvePort(ports, true, name); err == nil {
			t.Fatal(name)
		}
	}
}
