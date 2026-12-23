package host

import (
	"errors"
	"io"
	"testing"
	"time"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/plugin"
)

type loopback struct {
	stream *Stream
	closed bool
}

func (loop *loopback) ListAudio(input bool) ([]string, error) { return []string{"return"}, nil }

func (loop *loopback) OpenAudio(route AudioRoute, stream *Stream) (io.Closer, error) {
	loop.stream = stream
	return loop, nil
}

func (loop *loopback) Close() error { loop.closed = true; return nil }

func TestCaptureClock(t *testing.T) {
	for _, mode := range []string{"offline", "missing", "record", "cancel"} {
		loop := &loopback{}
		profile := Profile{Strict: true, Slots: map[uint32]string{1: "live"}, Routes: map[string]Route{"live": {Approved: true, Audio: &AudioRoute{Return: "loop", Buffer: 960, Tail: 480}}}}
		session := Session{Rate: 48000, Profile: profile, Audio: loop, Offline: mode == "offline"}
		if err := session.Configure(&settings.UserSettings{}); err != nil {
			t.Fatal(err)
		}

		processor, _, err := session.OpenSlot(1, nil, &filter.SlotMix{})
		if session.Offline {
			if err == nil || loop.stream != nil {
				t.Fatal("capture opened offline")
			}

			continue
		}

		if err != nil {
			t.Fatal(err)
		}

		now := time.Unix(123, 0)
		if ready, err := session.Ready(nil, now); ready || err != nil {
			t.Fatal("pre-roll", ready, err)
		}

		if mode == "missing" {
			if _, err := session.Ready(nil, now.Add(3*time.Second)); err == nil {
				t.Fatal("missing capture not reported")
			}
		} else {
			for range 962 {
				loop.stream.Capture(mixing.StereoFrame{.25, .5})
			}

			if ready, err := session.Ready(nil, now); !ready || err != nil {
				t.Fatal(ready, err)
			}

			block := make([]mixing.StereoFrame, 480)
			position := plugin.Transport{Playing: true, Rate: 48000, Frames: 480, Transition: plugin.Start}
			for tick := range 4 {
				session.SetTransport(position)
				processor.(plugin.TransportReceiver).SetTransport(position)
				processor.Process(nil, block, plugin.Context{Rate: 48000})
				if tick == 0 && block[0][0] != .25 {
					t.Fatal("missing captured sample")
				}

				if ready, _ := session.Ready(nil, now.Add(9*time.Millisecond)); ready {
					t.Fatal("capture ran ahead")
				}

				now = now.Add(10 * time.Millisecond)
				if ready, _ := session.Ready(nil, now); !ready {
					t.Fatal("missed frame deadline")
				}

				if mode == "cancel" {
					processor.(plugin.TransportReceiver).SetTransport(plugin.Transport{Transition: plugin.Stop})
					break
				}

				position.Transition = plugin.Steady
				position.Draining = true
				for range 480 {
					loop.stream.Capture(mixing.StereoFrame{.25, .5})
				}
			}

			if processor.PendingFrames() != 0 {
				t.Fatal("did not drain", processor.PendingFrames())
			}
		}

		if err := processor.(io.Closer).Close(); !loop.closed || (err != nil) != (mode == "missing") {
			t.Fatal(mode, err)
		}
	}
}

func TestInsertInPlace(t *testing.T) {
	loop := &loopback{}
	session := Session{
		Rate:  48000,
		Audio: loop,
		Profile: Profile{
			Strict: true,
			Slots:  map[uint32]string{1: "insert"},
			Routes: map[string]Route{"insert": {Approved: true, Audio: &AudioRoute{Send: "send", Return: "loop"}}},
		},
	}

	processor, _, err := session.OpenSlot(1, nil, &filter.SlotMix{})
	if err != nil {
		t.Fatal(err)
	}

	defer processor.(io.Closer).Close()

	sample := mixing.StereoFrame{.25, -.5}
	block := []mixing.StereoFrame{sample}
	processor.Process(block, block, plugin.Context{Rate: session.Rate})
	if sent := loop.stream.Render(); sent != sample || block[0] != (mixing.StereoFrame{}) {
		t.Fatalf("sent %v, returned %v",
			sent,
			block[0])
	}

	block[0] = sample
	processor.Process(block, block, plugin.Context{})
	if block[0] != (mixing.StereoFrame{}) || loop.stream.send.size() != 0 {
		t.Fatal("invalid rate left audio in the output or send queue")
	}
}

func TestReturnImpulse(t *testing.T) {
	const buffer, trip = 64, 13
	for _, size := range []int{1, 8, 23, 48} {
		loop := &loopback{}
		stream, err := openAudio(loop, AudioRoute{Send: "send", Return: "loop", Buffer: buffer, Delay: trip}, 48000, nil)
		if err != nil {
			t.Fatal(err)
		}

		for _, change := range []plugin.Transition{plugin.Start, plugin.Seek} {
			stream.transport(plugin.Transport{Transition: change, Playing: true, Rate: 48000})
			for range buffer + 11 {
				loop.stream.Capture(mixing.StereoFrame{})
			}

			var cable [trip]mixing.StereoFrame
			input, output := make([]mixing.StereoFrame, size), make([]mixing.StereoFrame, size)
			input[0][0] = 1
			for offset := 0; offset < 2*(buffer+trip); offset += size {
				stream.process(input, output, 48000)
				clear(input)
				for index, frame := range output {
					absolute := offset + index
					if (frame[0] == 1) != (absolute == buffer+trip) || stream.latency() != buffer+trip {
						t.Fatalf("block %d transition %d frame %d: %v latency %d",
							size,
							change,
							absolute,
							frame,
							stream.latency())
					}

					loop.stream.Capture(cable[absolute%trip])
					cable[absolute%trip] = loop.stream.Render()
				}
			}
		}

		if err := stream.close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReturnDrift(t *testing.T) {
	for _, delta := range []int{-1, 1} {
		loop := &loopback{}
		stream, err := openAudio(loop, AudioRoute{Return: "loop", Buffer: 2048}, 48000, nil)
		if err != nil {
			t.Fatal(err)
		}

		stream.transport(plugin.Transport{Playing: true, Rate: 48000})
		for range 2050 {
			loop.stream.Capture(mixing.StereoFrame{})
		}

		block := make([]mixing.StereoFrame, 240)
		for tick := range 10000 {
			stream.process(nil, block, 48000)
			count := len(block)
			if tick%10 == 0 {
				count += delta
			}

			for range count {
				loop.stream.Capture(mixing.StereoFrame{})
			}
		}

		if stream.underruns != 0 || stream.dropped.Load() != 0 || stream.capture.size() < 1950 || stream.capture.size() > 2150 {
			t.Fatal(delta, stream.underruns, stream.capture.size())
		}

		stream.close()
	}
}

func TestAudioLoop(t *testing.T) {
	loop := &loopback{}
	stream, err := openAudio(loop, AudioRoute{Send: "insert", Return: "return", Buffer: 4, Rate: 24000, Delay: 5, Offset: -2, Swap: true}, 48000, nil)
	if err != nil {
		t.Fatal(err)
	}

	stream.transport(plugin.Transport{Playing: true, Rate: 48000, Frame: 10, AudibleFrame: 8})
	if stream.latency() != 9 {
		t.Fatal(stream.latency())
	}

	input, output := make([]mixing.StereoFrame, 8), make([]mixing.StereoFrame, 8)
	for index := range input {
		input[index][0] = 1
	}

	stream.process(input, output, 48000)
	if stream.send.size() != 4 {
		t.Fatal(stream.send.size())
	}

	for range 4 {
		loop.stream.Capture(loop.stream.Render())
	}

	stream.process(input, output, 48000)
	if output[2][1] < 0.99 || output[2][0] != 0 {
		t.Fatal(output)
	}

	stream.process(input, output, 48000)
	if stream.underruns == 0 {
		t.Fatal("missing underrun")
	}

	for range len(stream.capture.frames) + 1 {
		loop.stream.Capture(mixing.StereoFrame{})
	}

	if stream.dropped.Load() != 1 {
		t.Fatal("unbounded queue")
	}

	stream.transport(plugin.Transport{Transition: plugin.Seek})
	if stream.capture.size() != 0 || stream.ready || stream.drift != 0 {
		t.Fatal("stale return")
	}

	loop.stream.Fail(io.ErrUnexpectedEOF)
	if !errors.Is(stream.close(), io.ErrUnexpectedEOF) || !loop.closed {
		t.Fatal("lost device")
	}

	if _, err := openAudio(loop, AudioRoute{Send: "return", Return: "return"}, 44100, nil); err == nil {
		t.Fatal("accepted feedback")
	}
}
