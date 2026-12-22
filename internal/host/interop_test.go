package host

import (
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/plugin"
	"github.com/hypebeast/go-osc/osc"
)

func TestInstalledHost(t *testing.T) {
	if os.Getenv("GOTRACKER_TEST_LIVE") != "1" {
		t.Skip("requires an explicitly approved external test session")
	}

	name, version := os.Getenv("GOTRACKER_INTEROP_PROFILE"), os.Getenv("GOTRACKER_INTEROP_VERSION")
	if name == "" || version == "" {
		t.Fatal("set GOTRACKER_INTEROP_PROFILE and GOTRACKER_INTEROP_VERSION")
	}

	profiles, err := ReadProfiles(os.Getenv("GOTRACKER_INTEROP_ROUTES"))
	if err != nil {
		t.Fatal(err)
	}

	profile, ok := profiles[name]
	if !ok || profile.Clock == "follower" {
		t.Fatal("select an independent or leader profile")
	}

	testConnections(t, profile, name, version)
}

func TestVirtualHostConnections(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}

	defer server.Close()
	go func() {
		buffer := make([]byte, 512)
		for {
			count, peer, err := server.ReadFromUDP(buffer)
			if err != nil {
				return
			}

			packet, err := osc.ParsePacket(string(buffer[:count]))
			if err != nil {
				return
			}

			message := packet.(*osc.Message)
			if message.Address == "/identity" {
				message = osc.NewMessage("/track/2/fx/3/name", "Delay")
			} else if !message.Equals(osc.NewMessage("/track/2/fx/3/param/4", float32(.5))) {
				return
			}

			bundle := osc.NewBundle(time.Now())
			bundle.Append(osc.NewMessage("/track/2/fx/1/name", "Other"))
			bundle.Append(message)
			data, err := bundle.MarshalBinary()
			if err != nil {
				return
			}

			server.WriteToUDP(data, peer)
		}
	}()
	pattern := "/track/{track}/fx/{fx}/param/{param}"
	remote := &OSCConfig{
		Mode:     "reaper",
		Remote:   server.LocalAddr().String(),
		Query:    "/identity",
		Identity: "/track/{track}/fx/{fx}/name",
		Expect:   "Delay",
		Track:    "2",
		Device:   "3",
		Mappings: map[int]OSCMapping{0: {Address: pattern, Feedback: pattern, Parameter: 4}},
	}

	profile := Profile{
		Routes: map[string]Route{
			"fx": {
				Approved: true,
				OSC:      remote,
			},
		},
		Slots: map[uint32]string{
			1: "fx",
		},
	}

	testConnections(t, profile, "reaper", "simulated")

	moved := *remote
	moved.Device = "1"
	if controller, err := openOSC(moved); err == nil {
		controller.Close()
		t.Fatal("accepted a different FX at the new position")
	} else if !strings.Contains(err.Error(), `unexpected target at "/track/2/fx/1/name"`) {
		t.Fatal(err)
	}
}

func testConnections(t *testing.T, profile Profile, name, version string) {
	t.Helper()
	for _, attempt := range []string{"connect", "reconnect"} {
		t.Run(attempt, func(t *testing.T) {
			testHostConnection(t, &Session{Profile: profile}, name, version)
		})
	}
}

func testHostConnection(t *testing.T, session *Session, name, version string) {
	session.Rate = 48000
	session.Profile.Strict = true
	session.Report = func(message string) { t.Log(message) }
	route := session.Profile.Routes[session.selection(1, nil)]
	if !route.Approved || route.Plugin != nil || route.Audio != nil && route.Audio.Send != "" {
		t.Fatal("slot 1 requires an approved remote controller or synth return, without an insert send")
	}

	if route.Audio == nil && (route.OSC == nil || route.OSC.Mappings[0].Feedback == "") {
		t.Fatal("configure parameter 0 feedback or a synth audio return")
	}

	if route.Audio != nil && route.Output == "" {
		t.Fatal("a synth return requires a MIDI output for the test note")
	}

	if err := session.Configure(&settings.UserSettings{}); err != nil {
		t.Fatal(err)
	}

	defer session.Close()
	processor, _, err := session.OpenSlot(1, nil, &filter.SlotMix{})
	if err != nil {
		t.Fatal(err)
	}

	device := processor.(*mappedDevice)
	defer func() {
		device.SetTransport(plugin.Transport{Transition: plugin.End})
		if err := device.Close(); err != nil {
			t.Error(err)
		}
	}()
	const (
		frames  = 480
		noteOn  = 10
		noteOff = 85
	)

	input, output := make([]mixing.StereoFrame, frames), make([]mixing.StereoFrame, frames)
	pos := plugin.Transport{
		Playing:     true,
		Transition:  plugin.Start,
		Rate:        session.Rate,
		Frames:      frames,
		Tempo:       120,
		Numerator:   4,
		Denominator: 4,
	}

	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.Now().Add(6 * time.Second)
	signal := false
	for tick := 0; tick < 150; {
		now := <-ticker.C
		ready, err := session.Ready(nil, now)
		if err != nil || now.After(deadline) {
			t.Fatal("route readiness", err)
		}

		if !ready {
			continue
		}

		session.SetTransport(pos)
		device.SetTransport(pos)
		if tick == 0 && !device.SetParameter(0, .5) {
			t.Fatal("map parameter 0 to CC or OSC")
		}

		if route.Output != "" && tick == noteOn {
			device.SendMIDI([3]byte{0x90, 60, 64})
		}

		if route.Output != "" && tick == noteOff {
			device.SendMIDI([3]byte{0x80, 60, 0})
		}

		device.Process(input, output, plugin.Context{Rate: session.Rate})
		if device.audio != nil && hasReturnSignal(output) {
			if tick < noteOn {
				t.Fatal("audio on the return before the test note; silence unrelated inputs and tails")
			}

			signal = true
		}

		pos.Transition = plugin.Steady
		pos.Frame += frames
		pos.AudibleFrame = pos.Frame
		pos.PPQ = float64(pos.Frame) / 24000
		tick++
	}

	if device.audio != nil && !signal {
		t.Fatal("no audio on return")
	}

	if device.remote != nil && device.remote.mappings[0].Feedback != "" && device.remote.acknowledged.Load() == 0 {
		t.Fatal("missing parameter feedback")
	}

	t.Logf("profile=%q host=%q return signal=%t",
		name,
		version,
		signal)
}

func hasReturnSignal(output []mixing.StereoFrame) bool {
	for _, pair := range output {
		for _, sample := range pair {
			if sample > 0.001 || sample < -0.001 {
				return true
			}
		}
	}

	return false
}

type liveSynth struct {
	recorder
	playing atomic.Bool
	stop    <-chan struct{}
}

func (synth *liveSynth) Write(event plugin.MIDIEvent) error {
	switch event.Short {
	case [3]byte{0x91, 60, 64}:
		synth.playing.Store(true)
	case [3]byte{0x81, 60, 0}:
		synth.playing.Store(false)
	}

	return synth.recorder.Write(event)
}

func (*liveSynth) ListAudio(bool) ([]string, error) {
	return []string{"Live to GoTracker"}, nil
}

func (synth *liveSynth) OpenAudio(route AudioRoute, stream *Stream) (io.Closer, error) {
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-synth.stop:
				return
			case <-ticker.C:
				var frame mixing.StereoFrame
				if synth.playing.Load() {
					frame = mixing.StereoFrame{0.25, -0.25}
				}

				for range route.Rate / 100 {
					stream.Capture(frame)
				}
			}
		}
	}()

	return &loopback{stream: stream}, nil
}

func TestLiveMIDIProfile(t *testing.T) {
	profiles, err := ReadProfiles("../../routes.example.yaml")
	if err != nil {
		t.Fatal(err)
	}

	profile := profiles["live-midi"]
	route := profile.Routes["synth"]
	if route.Approved || route.OSC != nil || route.JACK != nil || route.Plugin != nil || route.Audio == nil || route.Audio.Return != "Live to GoTracker" {
		t.Fatal("expected an unapproved MIDI-only control route with a separate audio return")
	}

	route.Approved = true
	profile.Routes["synth"] = route
	synctest.Test(t, func(t *testing.T) {
		synth := &liveSynth{stop: t.Context().Done()}
		ports := &virtualPorts{
			ports:  []plugin.MIDIPort{{ID: 1, Name: "GoTracker to Live"}},
			output: synth,
		}

		session := &Session{Profile: profile, Ports: ports, Audio: synth}
		testHostConnection(t, session, "live-midi", "simulated")

		clocks := 0
		var messages [][3]byte
		for _, event := range synth.events {
			if event.Short[0] == 0xf8 {
				clocks++
			} else {
				messages = append(messages, event.Short)
			}
		}

		want := [][3]byte{
			{0xfa},
			{0xf2},
			{0xb1, 74, 64},
			{0x91, 60, 64},
			{0x81, 60, 0},
			{0xfc},
			{0xb1, 123, 0},
			{0xb1, 120, 0},
			{0xe1, 0, 64},
		}
		if clocks != 72 || !slices.Equal(messages, want) || synth.playing.Load() || synth.closed != 1 {
			t.Fatalf("clocks=%d messages=%x playing=%t closes=%d",
				clocks,
				messages,
				synth.playing.Load(),
				synth.closed)
		}
	})
}
