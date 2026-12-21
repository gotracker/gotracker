package host

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/gotracker/playback/plugin"
)

func TestLeader(t *testing.T) {
	var reference []int
	for _, size := range []int{1, 127, 512, 4096} {
		var leader clockLeader
		var clocks []int
		var statuses []byte
		pos := plugin.Transport{Rate: 44100, Tempo: 123, Playing: true, Transition: plugin.Start}
		var pointer [3]byte
		send := func(event plugin.MIDIEvent) {
			if event.Short[0] == 0xf8 {
				clocks = append(clocks, int(pos.Frame)+event.Offset)
				return
			}

			if event.Short[0] == 0xf2 {
				pointer = event.Short
			}

			statuses = append(statuses, event.Short[0])
		}

		leader.events(pos, false, send)
		for pos.Frame < 44100 {
			pos.Frames = min(size, 44100-int(pos.Frame))
			leader.events(pos, true, send)
			pos.Frame += int64(pos.Frames)
			pos.Transition = plugin.Steady
		}

		if len(clocks) != 50 || clocks[49] != int(math.Round(49*44100*2.5/123)) || reference != nil && !slices.Equal(reference, clocks) {
			t.Fatal(size, clocks)
		}

		reference = clocks
		pos.PPQ, pos.Frames, pos.Tempo = 32.25, 1, 150
		for _, change := range []plugin.Transition{plugin.Pause, plugin.Resume, plugin.Seek, plugin.Stop, plugin.End} {
			pos.Transition, pos.Playing = change, change == plugin.Resume || change == plugin.Seek
			leader.events(pos, true, send)
		}

		if !slices.Equal(statuses, []byte{0xfa, 0xf2, 0xfc, 0xfb, 0xfc, 0xf2, 0xfa, 0xfc}) || pointer != [3]byte{0xf2, 1, 1} {
			t.Fatal(statuses, pointer)
		}
	}
}

func TestClockPhase(t *testing.T) {
	var leader clockLeader
	var offsets []int
	var pointers []byte
	push := func(event plugin.MIDIEvent) {
		if event.Short[0] == 0xf8 {
			offsets = append(offsets, event.Offset)
		}

		if event.Short[0] == 0xf2 {
			pointers = append(pointers, event.Short[1])
		}
	}

	leader.events(plugin.Transport{Playing: true, Transition: plugin.Start, Rate: 48000, Tempo: 120, Frames: 250}, true, push)
	leader.events(plugin.Transport{Playing: true, Rate: 24000, Tempo: 150, Frames: 720, Bar: 4, PPQ: 4}, true, push)
	if !slices.Equal(offsets, []int{0, 300, 700}) || !slices.Equal(pointers, []byte{0, 16}) {
		t.Fatal(offsets, pointers)
	}

	now := time.Unix(120, 0)
	session := Session{clock: follower{playing: true, freeRun: true, last: now, interval: 20 * time.Millisecond}}
	session.clock.poll(now.Add(time.Second))
	session.clock.receive([3]byte{0xf8}, now.Add(1008*time.Millisecond))
	if _, bpm := session.clock.poll(now.Add(1008 * time.Millisecond)); bpm >= 125 || bpm < 122 {
		t.Fatal("abrupt reconnect", bpm)
	}

	for range 20 {
		session.SetTransport(plugin.Transport{Playing: true, Rate: 48000, Frames: 960})
	}

	if session.clock.phase != 0 {
		t.Fatal(session.clock.phase)
	}
}

func TestFollower(t *testing.T) {
	for _, free := range []bool{false, true} {
		clock := follower{freeRun: free}
		now := time.Unix(10, 0)
		clock.receive([3]byte{0xfa}, now)
		for _, delta := range []int{20, 21, 19, 40, 20} {
			now = now.Add(time.Duration(delta) * time.Millisecond)
			clock.receive([3]byte{0xf8}, now)
		}

		if playing, bpm := clock.poll(now); !playing || math.Abs(bpm-125) > 1 {
			t.Fatal(playing, bpm)
		}

		now = now.Add(time.Second)
		if playing, _ := clock.poll(now); playing != free {
			t.Fatal(clock)
		}

		clock.receive([3]byte{0xf8}, now)
		if clock.playing != free {
			t.Fatal("reconnected without Continue")
		}

		clock.receive([3]byte{0xf2, 1, 1}, now)
		clock.receive([3]byte{0xfb}, now)
		if !clock.playing || !clock.seek || clock.beat != 32.25 {
			t.Fatal(clock)
		}

		clock.receive([3]byte{0xfc}, now)
		if clock.playing {
			t.Fatal("ignored Stop")
		}
	}
}

func TestSustainedTempoDrop(t *testing.T) {
	now := time.Unix(12, 0)
	clock := follower{playing: true, last: now, interval: 20 * time.Millisecond}
	for range 60 {
		now = now.Add(40 * time.Millisecond)
		clock.receive([3]byte{0xf8}, now)
	}

	if playing, bpm := clock.poll(now); !playing || math.Abs(bpm-62.5) > 0.1 {
		t.Fatal(playing, bpm)
	}
}

func TestRelease(t *testing.T) {
	var state notes
	for _, msg := range [][3]byte{{0x93, 60, 100}, {0x93, 60, 100}, {0xb3, 64, 127}, {0x93, 61, 127}, {0x93, 61, 0}} {
		state.record(msg)
	}

	var sent [][3]byte
	for range 2 {
		state.release(func(event plugin.MIDIEvent) error { sent = append(sent, event.Short); return nil })
	}

	if !slices.Equal(sent, [][3]byte{{0xb3, 64, 0}, {0x83, 60, 0}, {0x83, 60, 0}, {0xb3, 123, 0}, {0xb3, 120, 0}, {0xe3, 0, 64}}) {
		t.Fatal(sent)
	}
}
