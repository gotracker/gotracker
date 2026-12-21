package host

import (
	"net"
	"os"
	"testing"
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
				message.Append("Delay")
			} else if !message.Equals(osc.NewMessage("/track/2/fx/3/param/4", float32(.5))) {
				return
			}

			data, _ := message.MarshalBinary()
			server.WriteToUDP(data, peer)
		}
	}()
	pattern := "/track/{track}/fx/{fx}/param/{param}"
	remote := &OSCConfig{
		Mode:     "reaper",
		Remote:   server.LocalAddr().String(),
		Query:    "/identity",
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
}

func testConnections(t *testing.T, profile Profile, name, version string) {
	t.Helper()
	profile.Strict = true
	for attempt := range 2 {
		t.Run([]string{"connect", "reconnect"}[attempt], func(t *testing.T) {
			session := Session{Rate: 48000, Profile: profile, Report: func(message string) { t.Log(message) }}
			route := profile.Routes[session.selection(1, nil)]
			if !route.Approved || route.Plugin != nil || route.Audio != nil && route.Audio.Send != "" {
				t.Fatal("slot 1 requires an approved remote controller or synth return, without an insert send")
			}

			if route.Audio == nil && (route.OSC == nil || route.OSC.Mappings[0].Feedback == "") {
				t.Fatal("configure parameter 0 feedback or a synth audio return")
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
			const frames = 480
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

				if route.Output != "" && tick == 10 {
					device.SendMIDI([3]byte{0x90, 60, 64})
				}

				if route.Output != "" && tick == 85 {
					device.SendMIDI([3]byte{0x80, 60, 0})
				}

				device.Process(input, output, plugin.Context{Rate: session.Rate})
				for _, pair := range output {
					if tick > 10 && (pair[0] > 0.001 || pair[0] < -0.001 || pair[1] > 0.001 || pair[1] < -0.001) {
						signal = true
					}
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
		})
	}
}
