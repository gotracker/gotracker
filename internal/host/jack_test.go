package host

import (
	"net"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/plugin"
	"github.com/hypebeast/go-osc/osc"
)

type virtualJack struct {
	client *jackClient
	closed int
}

func (driver *virtualJack) Close() error    { driver.closed++; return nil }
func (driver *virtualJack) ports() []string { return []string{"left", "right"} }
func (driver *virtualJack) rate() int       { return 48000 }

func (driver *virtualJack) start(client *jackClient, route Route) error {
	driver.client = client
	return nil
}

type carlaRack struct {
	virtualJack
	stop, done chan struct{}
	notes      [][3]byte
}

func (rack *carlaRack) start(client *jackClient, route Route) error {
	rack.client = client
	rack.stop, rack.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(rack.done)
		const period = 5 * time.Millisecond
		ticker := time.NewTicker(period)
		defer ticker.Stop()

		frames := rack.rate() / 200
		inputs := [2][]float32{make([]float32, frames), make([]float32, frames)}
		write := func(offset int, event plugin.MIDIEvent) bool {
			if event.Short[0] == 0x90 || event.Short[0] == 0x80 {
				rack.notes = append(rack.notes, event.Short)
				var sample float32
				if event.Short[0] == 0x90 && event.Short[2] != 0 {
					sample = 0.25
				}

				for frame := range frames {
					inputs[0][frame], inputs[1][frame] = sample, -sample
				}
			}

			return true
		}

		for {
			select {
			case <-rack.stop:
				return
			case now := <-ticker.C:
				client.cycle(now.Add(-period), frames, inputs, [2][]float32{}, write)
			}
		}
	}()

	return nil
}

func (rack *carlaRack) Close() error {
	if rack.stop != nil {
		close(rack.stop)
		<-rack.done
		rack.stop = nil
	}

	return rack.virtualJack.Close()
}

func TestCarlaJACKProfile(t *testing.T) {
	profiles, err := ReadProfiles("../../routes.example.yaml")
	if err != nil {
		t.Fatal(err)
	}

	profile := profiles["carla"]
	route := profile.Routes["rack"]
	if route.Approved || route.JACK == nil || route.OSC == nil || route.Audio == nil || route.Output != "Carla:events-in" || route.JACK.Return != [2]string{"Carla:audio-out1", "Carla:audio-out2"} {
		t.Fatal("expected the unapproved Carla rack with named JACK MIDI and stereo ports")
	}

	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}

	defer server.Close()

	previous := loadJACK
	defer func() { loadJACK = previous }()
	var racks []*carlaRack
	loadJACK = func(config JACKConfig) (jackDriver, error) {
		rack := &carlaRack{}
		racks = append(racks, rack)
		return rack, nil
	}

	route.Approved = true
	route.OSC.Remote = server.LocalAddr().String()
	profile.Routes["rack"] = route
	for _, attempt := range []string{"connect", "reconnect"} {
		t.Run(attempt, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				session := &Session{Profile: profile}
				testHostConnection(t, session, "carla", "simulated")
				stream := session.returns[0]
				if stream.underruns != 0 || stream.dropped.Load() != 0 {
					t.Fatalf("underruns=%d dropped=%d",
						stream.underruns,
						stream.dropped.Load())
				}
			})
		})
	}

	if len(racks) != 2 {
		t.Fatalf("expected two independent rack connections, got %d",
			len(racks))
	}

	server.SetReadDeadline(time.Now().Add(time.Second))
	buffer := make([]byte, 512)
	for _, rack := range racks {
		if rack.closed != 1 || !slices.Equal(rack.notes, [][3]byte{{0x90, 60, 64}, {0x80, 60, 0}}) {
			t.Fatalf("JACK notes=%x closes=%d",
				rack.notes,
				rack.closed)
		}

		count, _, err := server.ReadFromUDP(buffer)
		if err != nil {
			t.Fatal(err)
		}

		packet, err := osc.ParsePacket(string(buffer[:count]))
		message, ok := packet.(*osc.Message)
		want := osc.NewMessage("/Carla/0/set_parameter_value", int32(3), float32(.5))
		if err != nil || !ok || !want.Equals(message) {
			t.Fatal("unexpected Carla command", packet, err)
		}
	}
}

func TestJACKReconnect(t *testing.T) {
	previous := loadJACK
	defer func() { loadJACK = previous }()
	var backend *virtualJack
	loadJACK = func(config JACKConfig) (jackDriver, error) {
		backend = &virtualJack{}
		return backend, nil
	}

	config := &JACKConfig{
		Library: "fixture",
		SHA256:  strings.Repeat("0", 64),
		Return:  [2]string{"left", "right"},
		Send:    [2]string{"left", "bus"},
	}

	route := Route{
		Approved: true,
		JACK:     config,
		Audio: &AudioRoute{
			Return: "synth",
			Send:   "bus",
			Buffer: 4,
		},
	}

	if config.validate(route) == nil {
		t.Fatal("accepted feedback loop")
	}

	config.Send[0] = "other"
	if err := config.validate(route); err != nil {
		t.Fatal(err)
	}

	for attempt := range 2 {
		session := Session{
			Rate: 44100,
			Profile: Profile{
				Strict: true,
				Routes: map[string]Route{"jack": route},
				Slots:  map[uint32]string{1: "jack"},
			},
		}

		processor, _, err := session.OpenSlot(1, nil, &filter.SlotMix{})
		if err != nil {
			t.Fatal(err)
		}

		client := backend.client
		if client.rate != 48000 || client.lost.Load() {
			t.Fatal("stale client")
		}

		client.stream.send.push(mixing.StereoFrame{0.25, 0.5})
		channels := [2][]float32{make([]float32, 8), make([]float32, 8)}
		channels[0][0] = 0.75
		client.cycle(time.Now(), 8, channels, channels, nil)
		frame, ok := client.stream.capture.pop()
		if !ok || frame[0] != 0.75 || channels[0][0] != 0.25 {
			t.Fatal(frame, channels)
		}

		if attempt == 0 {
			client.disconnect()
			if _, err := session.Ready(nil, time.Now()); err == nil {
				t.Fatal("ignored graph loss")
			}
		}

		err = processor.(*mappedDevice).Close()
		if (err != nil) != (attempt == 0) || backend.closed != 1 {
			t.Fatal(err, backend.closed)
		}
	}
}

func TestJACKAudioLossReleasesNote(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &jackClient{rate: 48000, stream: &Stream{}, output: make(chan scheduled, 8)}
		port := newEndpoint(client)
		client.cancel = port.cancel
		if err := port.enqueue(delivery{batch: []scheduled{{when: time.Now(), event: short(0x91, 60, 64)}}}); err != nil {
			t.Fatal(err)
		}

		var messages [][3]byte
		write := func(offset int, event plugin.MIDIEvent) bool {
			messages = append(messages, event.Short)
			return true
		}

		synctest.Wait()
		client.cycle(time.Now(), 1, [2][]float32{}, [2][]float32{}, write)
		client.portFailed(3)
		synctest.Wait()
		outputs := [2][]float32{{1}, nil}
		client.cycle(time.Now(), 1, [2][]float32{}, outputs, write)
		client.cycle(time.Now(), 1, [2][]float32{}, outputs, write)
		if err := port.Close(); err != nil {
			t.Fatal(err)
		}

		want := [][3]byte{{0x91, 60, 64}, {0x81, 60, 0}, {0xb1, 123, 0}, {0xb1, 120, 0}, {0xe1, 0, 64}}
		if !slices.Equal(messages, want) || client.stream.failed.Load() == nil || client.lost.Load() || outputs[0][0] != 0 {
			t.Fatal("audio failure should mute audio and drain only MIDI cleanup", messages, outputs)
		}
	})
}

func TestJACKPortFailure(t *testing.T) {
	for index := range 6 {
		client := &jackClient{stream: &Stream{}}
		client.portFailed(index)
		if client.stream.failed.Load() == nil || client.lost.Load() != (index >= 4) {
			t.Fatalf("unexpected failure state for JACK port %d", index)
		}
	}
}

func TestJACKFailureWithBacklog(t *testing.T) {
	for _, source := range []string{"client", "stream"} {
		t.Run(source, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client := &jackClient{rate: 48000, stream: &Stream{}, output: make(chan scheduled, 4)}
				port := newEndpoint(client)
				client.cancel = port.cancel
				defer func() {
					port.cancel()
					<-port.done
				}()

				var messages [][3]byte
				write := func(offset int, event plugin.MIDIEvent) bool {
					messages = append(messages, event.Short)
					return true
				}
				queue := func(event plugin.MIDIEvent) {
					t.Helper()
					if err := port.enqueue(delivery{batch: []scheduled{{when: time.Now(), event: event}}}); err != nil {
						t.Fatal(err)
					}
					synctest.Wait()
				}

				var audio [2][]float32
				queue(short(0x91, 60, 64))
				client.cycle(time.Now(), 1, audio, audio, write)
				queue(short(0x81, 60, 0))
				client.cycle(time.Now().Add(-time.Millisecond), 1, audio, audio, write)
				for key := range cap(client.output) {
					queue(short(0x92, 64+byte(key), 64))
				}
				if client.next.when.IsZero() || len(client.output) != cap(client.output) {
					t.Fatal("expected a held event and a full queue")
				}

				if source == "stream" {
					client.stream.Fail(net.ErrClosed)
				} else {
					client.failStream()
				}
				synctest.Wait()
				outputs := [2][]float32{{1}, {-1}}
				for range 3 {
					client.cycle(time.Now(), 1, audio, outputs, write)
					synctest.Wait()
				}

				want := [][3]byte{{0x91, 60, 64}, {0x81, 60, 0}, {0xb1, 123, 0}, {0xb1, 120, 0}, {0xe1, 0, 64}}
				if !slices.Equal(messages, want) || outputs[0][0] != 0 || outputs[1][0] != 0 || client.pending.Load() != 0 {
					t.Errorf("failed stream: messages=%x audio=%v pending=%d",
						messages,
						outputs,
						client.pending.Load())
				}

				select {
				case <-port.abort:
				default:
					t.Fatal("failed stream did not cancel MIDI delivery")
				}

				if err := client.Write(short(0x91, 62, 64)); err == nil {
					t.Fatal("accepted a new note after stream failure")
				}

				if err := port.Close(); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestJACKFailureCleanupBackpressure(t *testing.T) {
	client := &jackClient{rate: 48000, stream: &Stream{}, output: make(chan scheduled, 8)}
	for _, event := range []plugin.MIDIEvent{short(0xfa, 0, 0), short(0xb3, 64, 127), short(0x93, 60, 100), short(0x93, 60, 100)} {
		if err := client.Write(event); err != nil {
			t.Fatal(err)
		}
	}

	var audio [2][]float32
	client.cycle(time.Now(), 1, audio, audio, func(int, plugin.MIDIEvent) bool { return true })
	client.failStream()
	want := [][3]byte{{0xfc}, {0xb3, 64, 0}, {0x83, 60, 0}, {0x83, 60, 0}, {0xb3, 123, 0}, {0xb3, 120, 0}, {0xe3, 0, 64}}
	var messages [][3]byte
	for index := range want {
		client.cycle(time.Now(), 1, audio, audio, func(offset int, event plugin.MIDIEvent) bool {
			if len(messages) > index {
				return false
			}

			messages = append(messages, event.Short)
			return true
		})
		if client.lost.Load() || client.pending.Load() != 1 || !slices.Equal(messages, want[:index+1]) {
			t.Fatalf("cleanup block %d: lost=%t pending=%d messages=%x",
				index,
				client.lost.Load(),
				client.pending.Load(),
				messages)
		}
	}

	client.cycle(time.Now(), 1, audio, audio, nil)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestJACKDeliveryTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &jackClient{rate: 48000, output: make(chan scheduled, 8)}
		port := newEndpoint(client)
		defer port.Close()

		start := time.Now().Add(-4 * time.Millisecond)
		clock := short(0xf8, 0, 0)
		err := port.enqueue(delivery{batch: []scheduled{
			{when: start.Add(time.Millisecond), event: clock},
			{when: start.Add(3 * time.Millisecond), event: clock},
		}})
		if err != nil {
			t.Fatal(err)
		}

		synctest.Wait()
		var offsets []int
		var channels [2][]float32
		client.cycle(start, 192, channels, channels, func(offset int, event plugin.MIDIEvent) bool {
			offsets = append(offsets, offset)
			return true
		})
		if !slices.Equal(offsets, []int{48, 144}) {
			t.Fatalf("late worker changed JACK event offsets: %v",
				offsets)
		}
	})
}

func TestJACKCloseHeldEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &jackClient{rate: 48000, output: make(chan scheduled, 1)}
		start := time.Now()
		off := short(0x80, 60, 0)
		if err := client.writeScheduled(scheduled{start.Add(5 * time.Millisecond), off}); err != nil {
			t.Fatal(err)
		}

		if client.Write(off) == nil {
			t.Fatal("expected a full queue")
		}

		var channels [2][]float32
		var sent [][3]byte
		write := func(offset int, event plugin.MIDIEvent) bool {
			sent = append(sent, event.Short)
			return true
		}

		client.cycle(start, 96, channels, channels, write)
		closed := make(chan error, 1)
		go func() { closed <- client.Close() }()
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatal("closed before note-off", err)
		default:
		}

		client.cycle(start.Add(4*time.Millisecond), 96, channels, channels, write)
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatal("closed before JACK delivered the note-off block", err)
		default:
		}

		client.cycle(start.Add(6*time.Millisecond), 96, channels, channels, write)
		if err := <-closed; err != nil || !slices.Equal(sent, [][3]byte{off.Short}) {
			t.Fatal(err, sent)
		}
	})
}

func TestJACKCloseStalled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			rate   = 48000
			frames = 2400
			period = frames * time.Second / rate
		)
		client := &jackClient{rate: rate, stream: &Stream{}, output: make(chan scheduled, 1)}
		if err := client.Write(short(0x90, 60, 64)); err != nil {
			t.Fatal(err)
		}

		var audio [2][]float32
		client.cycle(time.Now(), frames, audio, audio, func(int, plugin.MIDIEvent) bool { return true })
		client.failStream()
		closed := make(chan error, 1)
		go func() { closed <- client.Close() }()
		ticker := time.NewTicker(period)
		defer ticker.Stop()
		for range 10 {
			select {
			case err := <-closed:
				if err == nil || client.lost.Load() {
					t.Fatal("stalled cleanup should time out without a disconnect", err)
				}
				return
			case now := <-ticker.C:
				client.cycle(now.Add(-period), frames, audio, audio, func(int, plugin.MIDIEvent) bool { return false })
			}
		}

		client.disconnect()
		<-closed
		t.Fatal("empty callbacks kept the drain alive")
	})
}

func TestJACKCloseMultiBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			rate   = 48000
			frames = 8192
			period = frames * time.Second / rate
			held   = 16
			resets = 3
		)
		client := &jackClient{rate: rate, stream: &Stream{}, output: make(chan scheduled, held)}
		port := newEndpoint(client)
		client.cancel = port.cancel
		defer func() {
			port.cancel()
			<-port.done
		}()
		var audio [2][]float32
		for key := range held {
			if err := client.Write(short(0x90, byte(key), 64)); err != nil {
				t.Fatal(err)
			}
		}
		client.cycle(time.Now(), frames, audio, audio, func(int, plugin.MIDIEvent) bool { return true })
		client.failStream()
		closed := make(chan error, 1)
		go func() { closed <- port.Close() }()
		ticker := time.NewTicker(period)
		defer ticker.Stop()
		sent := 0
		for block := range held + resets + 1 {
			now := <-ticker.C
			select {
			case err := <-closed:
				t.Fatalf("closed after %d cleanup events before final acknowledgement: %v",
					sent,
					err)
			default:
			}

			client.cycle(now.Add(-period), frames, audio, audio, func(int, plugin.MIDIEvent) bool {
				if sent > block {
					return false
				}

				sent++
				return true
			})
		}

		if err := <-closed; err != nil || sent != held+resets {
			t.Fatalf("cleanup sent %d events: %v",
				sent,
				err)
		}
	})
}

func TestJACKCloseLargeBlock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const (
			rate   = 48000
			frames = 8192
			period = frames * time.Second / rate
		)
		client := &jackClient{rate: rate, output: make(chan scheduled, 1)}
		var audio [2][]float32
		client.cycle(time.Now().Add(-period), frames, audio, audio, nil)
		if err := client.Write(short(0x80, 60, 0)); err != nil {
			t.Fatal(err)
		}

		closed := make(chan error, 1)
		go func() { closed <- client.Close() }()
		ticker := time.NewTicker(period)
		defer ticker.Stop()
		for range 2 {
			now := <-ticker.C
			select {
			case err := <-closed:
				t.Fatalf("closed before the delivery acknowledgement: %v", err)
			default:
			}

			client.cycle(now.Add(-period), frames, audio, audio, func(int, plugin.MIDIEvent) bool { return true })
		}

		if err := <-closed; err != nil {
			t.Fatal(err)
		}
	})
}

func TestJACKCycle(t *testing.T) {
	client := jackClient{
		rate:   48000,
		output: make(chan scheduled, 8),
	}

	now := time.Unix(0, 0)
	if err := client.writeScheduled(scheduled{now.Add(time.Millisecond), short(0x90, 60, 127)}); err != nil {
		t.Fatal(err)
	}

	if err := client.writeScheduled(scheduled{now.Add(3 * time.Millisecond), short(0x80, 60, 0)}); err != nil {
		t.Fatal(err)
	}

	var offsets []int
	write := func(offset int, event plugin.MIDIEvent) bool {
		offsets = append(offsets, offset)
		return true
	}

	var channels [2][]float32
	client.cycle(now, 96, channels, channels, write)
	client.cycle(now.Add(2*time.Millisecond), 192, channels, channels, write)
	if len(offsets) != 2 || offsets[0] != 48 || offsets[1] != 48 {
		t.Fatal(offsets)
	}

	client.lost.Store(true)
	if client.Write(short(0x90, 60, 127)) == nil {
		t.Fatal("ignored server loss")
	}
}
