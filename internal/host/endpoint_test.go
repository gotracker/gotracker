package host

import (
	"bytes"
	"errors"
	"testing"
	"testing/synctest"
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
	return sink.writeCancelable(event, nil)
}

func (sink *delayedOutput) writeCancelable(event plugin.MIDIEvent, abort <-chan struct{}) error {
	if len(sink.events) == 0 {
		close(sink.started)
		select {
		case <-sink.resume:
		case <-abort:
			return nil
		}
	}

	return sink.recorder.Write(event)
}

func TestEndpointScheduledShutdown(t *testing.T) {
	for _, finish := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			sink := &recorder{}
			port := newEndpoint(sink)
			port.latency = 5
			port.SetTransport(plugin.Transport{Playing: true, Rate: 48000, Frames: 32})
			start := time.Now()
			event := short(0xc0, 7, 0)
			if err := port.ProcessMIDI([]plugin.MIDIEvent{event}, 32, 48000, nil); err != nil {
				t.Fatal(err)
			}

			if finish {
				port.SetTransport(plugin.Transport{Transition: plugin.End})
			}

			if err := port.Close(); err != nil {
				t.Fatal(err)
			}

			elapsed := time.Since(start)
			if finish {
				if elapsed != 5*time.Second || len(sink.events) == 0 || sink.events[0].Short != event.Short {
					t.Fatalf("graceful close after %v: %v",
						elapsed,
						sink.events)
				}
			} else if elapsed != 0 || len(sink.events) != 0 {
				t.Fatalf("cancel after %v: %v",
					elapsed,
					sink.events)
			}
		})
	}
}

func TestEndpointDrainSysEx(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := &delayedOutput{started: make(chan struct{}), resume: make(chan struct{})}
		port := newEndpoint(sink)
		dump := make([]byte, 70000)
		dump[0], dump[len(dump)-1] = 0xf0, 0xf7
		if err := port.ProcessMIDI([]plugin.MIDIEvent{{SysEx: dump}, short(0xc0, 1, 0)}, 32, 48000, nil); err != nil {
			t.Fatal(err)
		}

		<-sink.started
		time.AfterFunc(23*time.Second, func() { close(sink.resume) })
		port.SetTransport(plugin.Transport{Transition: plugin.End})
		if err := port.Close(); err != nil {
			t.Fatal(err)
		}

		want := [][3]byte{{0xc0, 1, 0}, {0xb0, 123, 0}, {0xb0, 120, 0}, {0xe0, 0, 64}}
		if sink.closed != 1 || len(sink.events) != len(want)+1 || !bytes.Equal(sink.events[0].SysEx, dump) {
			t.Fatal("incomplete dump or shutdown", len(sink.events), sink.closed)
		}

		for index, message := range want {
			if got := sink.events[index+1].Short; got != message {
				t.Fatalf("after dump: message %d = %x, want %x",
					index,
					got,
					message)
			}
		}
	})
}

func TestEndpointCancelSysEx(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sink := &delayedOutput{started: make(chan struct{})}
		target := &destination{output: sink, channels: 1}
		port := newEndpoint(&channelOutput{destination: target, channels: 1})
		if err := port.ProcessMIDI([]plugin.MIDIEvent{{SysEx: []byte{0xf0, 0xf7}}}, 32, 48000, nil); err != nil {
			t.Fatal(err)
		}

		<-sink.started
		if err := port.Close(); err != nil || sink.closed != 1 || len(sink.events) != 0 {
			t.Fatal("active SysEx not cancelled before close", err, sink.closed)
		}
	})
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
