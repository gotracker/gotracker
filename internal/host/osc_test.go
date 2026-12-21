package host

import (
	"net"
	"testing"
	"time"

	"github.com/hypebeast/go-osc/osc"
)

func TestAbletonDiscovery(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}

	defer server.Close()
	config := OSCConfig{
		Mode:   "ableton",
		Track:  "Bass",
		Device: "Synth",
		Remote: server.LocalAddr().String(),
		Mappings: map[int]OSCMapping{
			0: {
				Name: "Gain",
			},
		},
	}

	if _, err := openOSC(config); err == nil {
		t.Fatal("accepted missing script")
	}

	buffer := make([]byte, 512)
	if _, _, err := server.ReadFromUDP(buffer); err != nil {
		t.Fatal(err)
	}

	go func() {
		_, peer, err := server.ReadFromUDP(buffer)
		if err != nil {
			return
		}

		data, _ := osc.NewMessage("/live/application/get/version", int32(10), int32(1)).MarshalBinary()
		server.WriteToUDP(data, peer)
	}()
	if _, err := openOSC(config); err == nil {
		t.Fatal("accepted Live 10 Remote Script")
	}

	for index, names := range [][]any{{"Synth", "FX"}, {"FX", "Synth"}} {
		if found, err := findName(names, "Synth"); err != nil || found != int32(index) {
			t.Fatal(found, err)
		}
	}

	if _, err := findName([]any{"Synth", "Synth"}, "Synth"); err == nil {
		t.Fatal("ambiguous device")
	}

	if err := (Profile{Routes: map[string]Route{"live": {OSC: &config, Controls: map[int]byte{0: 74}}}}).validate(); err == nil {
		t.Fatal("double automation")
	}
}

func TestOSCFeedbackAndReconnect(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}

	defer server.Close()
	mapping := OSCMapping{
		Address:  "/set",
		Feedback: "/feedback",
		Args:     []int32{4},
		Min:      -4,
		Max:      4,
	}

	sent := mapping.message(.75)
	for index, reply := range []*osc.Message{
		osc.NewMessage("/feedback", int32(4), float32(2)),
		osc.NewMessage("/feedback", int32(4), float32(1)),
		osc.NewMessage("/feedback", int32(2), float32(2)),
		osc.NewMessage("/other", int32(4), float32(2)),
		osc.NewMessage("/feedback", int32(4)),
	} {
		if mapping.acknowledges(sent, reply) != (index == 0) {
			t.Fatal("unexpected acknowledgement", reply)
		}
	}

	config := OSCConfig{
		Mode:   "generic",
		Remote: server.LocalAddr().String(),
		Mappings: map[int]OSCMapping{
			0: mapping,
		},
	}

	buffer := make([]byte, 512)
	for attempt := range 2 {
		client, err := openOSC(config)
		if err != nil {
			t.Fatal(err)
		}

		defer client.Close()
		start := time.Now()
		for index := range 9 {
			for range 2 {
				if !client.set(0, float32(index)/8) {
					t.Fatal("queue full")
				}
			}
		}

		server.SetReadDeadline(start.Add(2 * time.Second))
		for index := range 9 {
			count, peer, err := server.ReadFromUDP(buffer)
			if err != nil {
				t.Fatal(err)
			}

			packet, err := osc.ParsePacket(string(buffer[:count]))
			if err != nil || !packet.(*osc.Message).Equals(osc.NewMessage("/set", int32(4), float32(index-4))) {
				t.Fatal(attempt, index, packet, err)
			}

			for _, value := range []int{index - 5, index - 4} {
				reply, _ := osc.NewMessage("/feedback", int32(4), float32(value)).MarshalBinary()
				server.WriteToUDP(reply, peer)
			}
		}

		if elapsed := time.Since(start); elapsed < 8*time.Millisecond {
			t.Fatal("automation burst", elapsed)
		}

		for client.acknowledged.Load() == 0 {
			if time.Since(start) > 2*time.Second {
				t.Fatal("no matching feedback received")
			}

			time.Sleep(time.Millisecond)
		}

		if err := client.Close(); err != nil || client.set(0, 0) {
			t.Fatal("shutdown", err)
		}
	}
}

func TestCarlaRemap(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}

	defer server.Close()
	config := OSCConfig{
		Mode:   "carla",
		Device: "Carla",
		Remote: server.LocalAddr().String(),
		Mappings: map[int]OSCMapping{
			0: {Parameter: 5},
			1: {Program: true, Max: 8},
		},
	}

	buffer := make([]byte, 512)
	for _, rack := range []int32{2, 5} {
		config.Rack = rack
		client, err := openOSC(config)
		if err != nil {
			t.Fatal(err)
		}

		client.set(0, .25)
		client.set(1, .5)
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}

		prefix := "/Carla/2/"
		if rack == 5 {
			prefix = "/Carla/5/"
		}

		server.SetReadDeadline(time.Now().Add(time.Second))
		for _, expected := range []*osc.Message{osc.NewMessage(prefix+"set_parameter_value", int32(5), float32(.25)), osc.NewMessage(prefix+"set_program", int32(4))} {
			count, _, err := server.ReadFromUDP(buffer)
			if err != nil {
				t.Fatal(err)
			}

			packet, err := osc.ParsePacket(string(buffer[:count]))
			if err != nil || !packet.(*osc.Message).Equals(expected) {
				t.Fatal(packet, err)
			}
		}
	}
}

func TestOSCProfiles(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}

	defer server.Close()
	packets := make(chan *osc.Message, 16)
	go func() {
		buffer := make([]byte, 4096)
		for {
			count, addr, err := server.ReadFromUDP(buffer)
			if err != nil {
				return
			}

			packet, err := osc.ParsePacket(string(buffer[:count]))
			if err != nil {
				return
			}

			msg := packet.(*osc.Message)
			switch msg.Address {
			case "/identity":
				msg.Append("Delay")
			case "/live/application/get/version":
				msg.Append(int32(11))
			case "/live/device/start_listen/parameter/value", "/live/device/stop_listen/parameter/value":
				continue
			case "/live/song/get/track_names":
				msg.Append("Other")
				msg.Append("Track")
			case "/live/track/get/devices/name":
				msg.Append("FX")
			case "/live/device/get/parameters/name":
				msg.Append("Gain")
				msg.Append("Pan")
			case "/live/device/get/parameters/min":
				msg.Append(float32(0))
				msg.Append(float32(-1))
			case "/live/device/get/parameters/max":
				msg.Append(float32(7))
				msg.Append(float32(1))
			case "/live/device/get/parameters/is_quantized":
				msg.Append(int32(1))
				msg.Append(int32(0))
			default:
				packets <- msg
			}

			data, _ := msg.MarshalBinary()
			server.WriteToUDP(data, addr)
		}
	}()
	for _, mode := range []string{"generic", "reaper", "carla", "ableton"} {
		config := OSCConfig{Mode: mode, Track: "Track", Device: "FX", Remote: server.LocalAddr().String(), Query: "/identity", Expect: "Delay", Mappings: map[int]OSCMapping{0: {Name: "Gain", Address: "/fx/gain", Feedback: "/fx/gain", Min: -10, Max: 10}}}
		if mode == "carla" {
			config.Device = "Carla"
			config.Rack = 2
			config.Mappings[0] = OSCMapping{
				Parameter: 5,
			}
		}

		if mode == "reaper" {
			config.Track = "1"
			config.Device = "2"
			config.Identity = "/identity"
			config.Mappings[0] = OSCMapping{
				Parameter: 5,
				Address:   "/track/{track}/fx/{fx}/param/{param}/value",
			}
		}

		if mode == "ableton" {
			config.Mappings[1] = OSCMapping{Name: "Pan"}
		}

		client, err := openOSC(config)
		if err != nil {
			t.Fatal(err)
		}

		if mode == "ableton" {
			pan := client.mappings[1]
			if !pan.message(0.625).Equals(osc.NewMessage("/live/device/set/parameter/value", int32(1), int32(0), int32(1), float32(0.25))) ||
				!pan.acknowledges(pan.message(0.625), osc.NewMessage("/live/device/get/parameter/value", int32(1), int32(0), int32(1), float32(0.25))) {
				t.Fatal(pan)
			}
		}

		client.set(0, 0.5)
		client.set(0, 0.5)
		if err := client.Close(); err != nil {
			t.Fatal(err)
		}

		select {
		case msg := <-packets:
			if mode == "ableton" {
				if !msg.Equals(osc.NewMessage("/live/device/set/parameter/value", int32(1), int32(0), int32(0), float32(4))) {
					t.Fatal(msg)
				}
			} else if mode == "carla" {
				if !msg.Equals(osc.NewMessage("/Carla/2/set_parameter_value", int32(5), float32(0.5))) {
					t.Fatal(msg)
				}
			} else if mode == "reaper" {
				if !msg.Equals(osc.NewMessage("/track/1/fx/2/param/5/value", float32(0.5))) {
					t.Fatal(msg)
				}
			} else if !msg.Equals(osc.NewMessage("/fx/gain", float32(0))) {
				t.Fatal(msg)
			}

		case <-time.After(time.Second):
			t.Fatal("no automation")
		}
	}

	carla := OSCConfig{
		Mode:   "carla",
		Device: "Carla",
		Rack:   3,
	}

	program, err := carla.mapping(OSCMapping{Program: true, Max: 8})
	if err != nil || !program.message(0.5).Equals(osc.NewMessage("/Carla/3/set_program", int32(4))) {
		t.Fatal(err, program)
	}

	if _, err := carla.mapping(OSCMapping{Address: "/unsupported"}); err == nil {
		t.Fatal("unsupported Carla command")
	}

	if _, err := openOSC(OSCConfig{Mode: "reaper", Remote: server.LocalAddr().String(), Query: "/identity", Expect: "moved"}); err == nil {
		t.Fatal("accepted wrong FX")
	}
}
