package host

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/gotracker/playback/plugin"
)

type recorder struct {
	events []plugin.MIDIEvent
	closed int
	fail   bool
}

func (sink *recorder) Write(event plugin.MIDIEvent) error {
	if sink.fail {
		return errors.New("disconnected")
	}

	sink.events = append(sink.events, event)
	return nil
}

func (sink *recorder) Close() error { sink.closed++; return nil }

func TestEndpoint(t *testing.T) {
	sink := &recorder{}
	port := newEndpoint(sink)
	port.channel, port.timing = 4, true
	position := plugin.Transport{
		Rate:       48000,
		Frames:     960,
		Transition: plugin.Start,
		Tempo:      125,
		Playing:    true,
	}

	port.SetTransport(position)
	data := append([]byte{0xf0}, make([]byte, 4096)...)
	data = append(data, 0xf7)
	port.receive(plugin.MIDIEvent{SysEx: data}, time.Now())
	var incoming plugin.MIDIEvent
	if err := port.ProcessMIDI([]plugin.MIDIEvent{short(0x90, 60, 100), {SysEx: data}}, 960, 48000, func(event plugin.MIDIEvent) { incoming = event }); err != nil {
		t.Fatal(err)
	}

	data[1] = 42
	port.SetTransport(plugin.Transport{Transition: plugin.End})
	if err := port.Close(); err != nil {
		t.Fatal(err)
	}

	port.Close()
	if sink.closed != 1 || len(sink.events) != 10 || sink.events[3].Short[0] != 0x93 || !bytes.Equal(incoming.SysEx, sink.events[4].SysEx) || incoming.SysEx[1] != 0 || sink.events[5].Short[0] != 0xfc || sink.events[6].Short[0] != 0x83 {
		t.Fatal(sink.closed, len(sink.events))
	}
}

type delayedOutput struct {
	recorder
	started, resume chan struct{}
}

func (sink *delayedOutput) Write(event plugin.MIDIEvent) error {
	if len(sink.events) == 0 {
		close(sink.started)
		<-sink.resume
	}

	return sink.recorder.Write(event)
}

func TestEndpointReopen(t *testing.T) {
	sink := &delayedOutput{started: make(chan struct{}), resume: make(chan struct{})}
	port := newEndpoint(sink)
	if err := port.ProcessMIDI([]plugin.MIDIEvent{short(0x90, 60, 127), short(0x90, 61, 127)}, 32, 48000, nil); err != nil {
		t.Fatal(err)
	}

	select {
	case <-sink.started:
	case <-time.After(time.Second):
		t.Fatal("first write never started")
	}

	port.SetTransport(plugin.Transport{Transition: plugin.Pause})
	port.SetTransport(plugin.Transport{Transition: plugin.Seek})
	if err := port.ProcessMIDI([]plugin.MIDIEvent{short(0x90, 62, 127)}, 32, 48000, nil); err != nil {
		t.Fatal(err)
	}

	close(sink.resume)
	port.SetTransport(plugin.Transport{Transition: plugin.End})
	if err := port.Close(); err != nil {
		t.Fatal(err)
	}

	port = newEndpoint(sink)
	if err := port.ProcessMIDI([]plugin.MIDIEvent{short(0x90, 63, 127)}, 32, 48000, nil); err != nil {
		t.Fatal(err)
	}

	port.SetTransport(plugin.Transport{Transition: plugin.End})
	if err := port.Close(); err != nil {
		t.Fatal(err)
	}

	var keys []byte
	for _, event := range sink.events {
		if event.Short[0] == 0x90 || event.Short[0] == 0x80 {
			keys = append(keys, event.Short[1])
		}
	}

	if !bytes.Equal(keys, []byte{60, 60, 62, 62, 63, 63}) || sink.closed != 2 {
		t.Fatal(keys, sink.closed)
	}
}

func TestEndpointCancellation(t *testing.T) {
	for _, failure := range []bool{false, true} {
		sink := &recorder{fail: failure}
		port := newEndpoint(sink)
		pos := plugin.Transport{Rate: 48000, Frame: 480000, Playing: true}
		if failure {
			pos.Frame = 0
		}

		port.SetTransport(pos)
		if err := port.ProcessMIDI([]plugin.MIDIEvent{short(0x90, 60, 127)}, 64, 48000, nil); err != nil {
			t.Fatal(err)
		}

		if failure {
			port.SetTransport(plugin.Transport{Transition: plugin.End})
		} else {
			port.SetTransport(plugin.Transport{Transition: plugin.Pause})
		}

		if err := port.Close(); (err != nil) != failure || len(sink.events) != 0 || sink.closed != 1 {
			t.Fatal(err, sink)
		}
	}
}
