package host

import (
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/plugin"
)

func TestProfileTimeSignature(t *testing.T) {
	var us settings.UserSettings
	session := Session{Profile: Profile{RowsPerBeat: 3, RowsPerMeasure: 9, LegacyPPQ: true}}
	if err := session.Configure(&us); err != nil || us.Transport.RowsPerBeat != 3 || us.Transport.RowsPerMeasure != 9 || !us.Transport.LegacyPPQ {
		t.Fatal(us.Transport, err)
	}

	us.Reset()
	if us.Transport.Observer != nil || us.Transport.RowsPerBeat != 0 || us.Transport.LegacyPPQ {
		t.Fatal("profile leaked across entries")
	}

	session.Profile.RowsPerMeasure = 8
	if err := session.Configure(&us); err == nil {
		t.Fatal("accepted fractional meter")
	}
}

func TestRouteFallback(t *testing.T) {
	for _, test := range []struct {
		route Route
		want  string
	}{
		{Route{Output: "missing"}, "no approved mapping"},
		{Route{Approved: true, Output: "missing"}, "unavailable on this platform"},
		{Route{Approved: true, Audio: &AudioRoute{Return: "missing"}}, "require Windows"},
	} {
		profile := Profile{
			Routes: map[string]Route{
				"remote": test.route,
			},
			Slots: map[uint32]string{
				3: "remote",
			},
			Instruments: map[int]uint32{
				1: 3,
			},
		}

		for _, strict := range []bool{false, true} {
			profile.Strict = strict
			var report string
			session := Session{
				Profile: profile,
				Rate:    48000,
				Ports:   unavailable{},
				Audio:   unavailableAudio{},
				Report:  func(message string) { report = message },
			}

			var us settings.UserSettings
			if err := session.Configure(&us); err != nil {
				t.Fatal(err)
			}

			processor, handled, err := session.OpenSlot(3, nil, &filter.SlotMix{})
			if processor != nil || !handled || (err != nil) != strict || us.InstrumentRoutes[1] != 3 {
				t.Fatal("unavailable mapping fell back to song", strict, processor, handled, err)
			}

			if strict {
				report = err.Error()
			} else if !strings.Contains(report, "silencing instrument") {
				t.Fatal(report)
			}

			if !strings.Contains(report, `slot 3 -> "remote"`) || !strings.Contains(report, test.want) {
				t.Fatal(report)
			}
		}
	}
}

func TestOfflineIsolation(t *testing.T) {
	previous := loadJACK
	defer func() { loadJACK = previous }()
	loadJACK = func(JACKConfig) (jackDriver, error) {
		t.Fatal("loaded JACK offline")
		return nil, nil
	}

	ports := &virtualPorts{
		ports: []plugin.MIDIPort{
			{Name: "clock"},
			{Name: "port", ID: 1},
		},
		output: &recorder{},
	}

	profile := Profile{
		Clock:      "follower",
		ClockInput: "clock",
		Routes: map[string]Route{
			"device": {
				Approved: true,
				Input:    "port",
				Output:   "port",
			},
			"remote": {
				Approved: true,
				OSC: &OSCConfig{
					Mode:   "generic",
					Remote: "127.0.0.1:9000",
					Mappings: map[int]OSCMapping{
						0: {Address: "/level"}},
				},
			},
			"jack": {
				Approved: true,
				Output:   "rack",
				JACK: &JACKConfig{
					Library: "fixture",
					SHA256:  strings.Repeat("0", 64),
				},
			},
		},
		Slots: map[uint32]string{
			1: "device",
			2: "remote",
			3: "jack",
		},
	}

	var reports []string
	session := Session{
		Offline: true,
		Ports:   ports,
		Profile: profile,
		Report:  func(message string) { reports = append(reports, message) },
	}

	if err := session.Configure(&settings.UserSettings{}); err != nil {
		t.Fatal(err)
	}

	for number := range profile.Slots {
		processor, handled, err := session.OpenSlot(number, nil, &filter.SlotMix{})
		if processor != nil || !handled || err != nil {
			t.Fatal(number, processor, handled, err)
		}
	}

	if len(reports) != 4 || ports.receiver != nil || len(session.destinations) != 0 || session.input != nil {
		t.Fatal(reports, ports)
	}

	for _, message := range reports {
		if !strings.Contains(message, "disabled during offline export") {
			t.Fatal(message)
		}
	}
}

func TestProfiles(t *testing.T) {
	ports := &virtualPorts{
		ports: []plugin.MIDIPort{
			{ID: 7, Name: "cable"},
		},
	}

	profile := Profile{
		Routes: map[string]Route{
			"live": {
				Approved: true,
				Output:   "cable",
				Channel:  2,
				Controls: map[int]byte{
					3: 74,
				},
			},
			"deny": {},
		},
		Slots: map[uint32]string{
			1: "deny",
		},
		Overrides: map[uint32]string{
			1: "live",
		},
		Instruments: map[int]uint32{
			2: 1,
		},
	}

	for _, mode := range []string{"offline", "busy", "denied", "live"} {
		sink := &recorder{}
		ports.output, ports.busy = sink, mode == "busy"
		session := Session{
			Ports:   ports,
			Profile: profile,
			Offline: mode == "offline",
		}

		if mode == "denied" {
			session.Profile.Overrides = nil
		}

		session.Profile.Strict = true
		var us settings.UserSettings
		if err := session.Configure(&us); err != nil {
			t.Fatal(err)
		}

		processor, handled, err := us.SlotHost.OpenSlot(1, nil, &filter.SlotMix{})
		if !handled || (err == nil) != (mode == "live") {
			t.Fatal(mode, err)
		}

		if mode == "live" {
			processor.SetParameter(3, 0.5)
			processor.Process(make([]mixing.StereoFrame, 16), nil, plugin.Context{Rate: 48000})
			processor.(plugin.TransportReceiver).SetTransport(plugin.Transport{Transition: plugin.End})
			if err := processor.(io.Closer).Close(); err != nil || sink.events[0].Short != [3]byte{0xb1, 74, 64} {
				t.Fatal(err, sink.events)
			}
		} else if sink.closed != 0 || len(sink.events) != 0 {
			t.Fatalf("%s opened port",
				mode)
		}
	}
}

type testControl struct {
	tempo, beat float64
	transition  plugin.Transition
}

func TestSavedDeviceChannels(t *testing.T) {
	sink := &recorder{}
	ports := &virtualPorts{
		ports: []plugin.MIDIPort{
			{ID: 77, Name: "new name"},
		},
		output: sink,
	}

	session := Session{
		Ports: ports,
		Profile: Profile{
			Strict: true,
			Clock:  "leader",
			Devices: map[string]string{
				"old": "port",
			},
			Routes: map[string]Route{
				"port": {
					Approved: true,
					Output:   "new name",
					Channel:  1,
					Timing:   true,
				},
			},
		},
	}

	if err := session.Configure(&settings.UserSettings{}); err != nil {
		t.Fatal(err)
	}

	saved := &filter.SavedPlugin{Data: make([]byte, 39)}
	copy(saved.Type[:], "PtsV")
	copy(saved.Unique[:], "DIMM")
	copy(saved.Data, "fEvN")
	copy(saved.Data[36:], "old")
	for index, value := range []uint32{2, 1, 0, plugin.MIDINoDevice, 0, plugin.MIDIInternal, 3, 4} {
		binary.LittleEndian.PutUint32(saved.Data[4+index*4:], value)
	}

	internal, _, err := session.OpenSlot(1, saved, &filter.SlotMix{})
	if err != nil || internal == nil || len(session.destinations) != 0 {
		t.Fatal("internal MIDI touched hardware", err)
	}

	binary.LittleEndian.PutUint32(saved.Data[24:], 3)
	first, _, err := session.OpenSlot(1, saved, &filter.SlotMix{})
	if err != nil {
		t.Fatal(err)
	}

	second, err := session.acquireOutput(Route{Output: "new name", Channel: 2})
	if err != nil {
		t.Fatal(err)
	}

	first.(plugin.TransportReceiver).SetTransport(plugin.Transport{Playing: true, Transition: plugin.Start, Frames: 64, Rate: 48000, Tempo: 125})
	first.(plugin.EventTarget).SendEvent(short(0x97, 60, 127))
	first.Process(make([]mixing.StereoFrame, 64), nil, plugin.Context{Rate: 48000})
	first.(plugin.TransportReceiver).SetTransport(plugin.Transport{Transition: plugin.End})
	if err := first.(io.Closer).Close(); err != nil || sink.closed != 0 || len(sink.events) == 0 {
		t.Fatal(err, sink)
	}

	for _, event := range sink.events {
		if event.Short[0]&15 != 0 || isTiming(event.Short[0]) {
			t.Fatal(event)
		}
	}

	if err := second.Close(); err != nil || sink.closed != 1 {
		t.Fatal(err, sink)
	}
}

func (control *testControl) FollowTempo(value float64)               { control.tempo = value }
func (control *testControl) SeekBeat(value float64) error            { control.beat = value; return nil }
func (control *testControl) NotifyTransport(value plugin.Transition) { control.transition = value }

func TestClockSource(t *testing.T) {
	ports := &virtualPorts{ports: []plugin.MIDIPort{{ID: 7, Name: "source"}}}
	session := Session{Ports: ports, Profile: Profile{Clock: "follower", ClockInput: "source"}}
	if err := session.Configure(&settings.UserSettings{}); err != nil {
		t.Fatal(err)
	}

	control := &testControl{}
	now := time.Unix(10, 0)
	if ok, _ := session.Ready(control, now); ok {
		t.Fatal("started without clock")
	}

	ports.receiver(short(0xf2, 4, 0), now)
	ports.receiver(short(0xfb, 0, 0), now)
	ports.receiver(short(0xf8, 0, 0), now.Add(20*time.Millisecond))
	if ok, err := session.Ready(control, now.Add(20*time.Millisecond)); !ok || err != nil || control.tempo != 125 || control.beat != 1 {
		t.Fatal(ok, err, control)
	}

	if ok, _ := session.Ready(control, now.Add(time.Second)); ok || control.transition != plugin.Pause {
		t.Fatal(control)
	}

	now = now.Add(2 * time.Second)
	ports.receiver(short(0xf8, 0, 0), now)
	if ok, _ := session.Ready(control, now); ok {
		t.Fatal("pulse restarted stopped follower")
	}

	ports.receiver(short(0xfb, 0, 0), now)
	if ok, _ := session.Ready(control, now); !ok || control.transition != plugin.Resume {
		t.Fatal("continue did not resume", control)
	}

	for range cap(session.pulses) {
		ports.receiver(short(0xf8, 0, 0), now)
	}

	ports.receiver(short(0xfc, 0, 0), now)
	if ok, _ := session.Ready(control, now); ok || control.transition != plugin.Pause {
		t.Fatal("overflow swallowed Stop", control)
	}

	ports.receiver(short(0xfa, 0, 0), now)
	now = now.Add(20 * time.Millisecond)
	ports.receiver(short(0xf8, 0, 0), now)
	if ok, err := session.Ready(control, now); !ok || err != nil || control.beat != 0 || control.tempo != 125 {
		t.Fatal("restart", control, err)
	}

	session.Close()
	if ports.receiver != nil {
		t.Fatal("input leaked")
	}
}
