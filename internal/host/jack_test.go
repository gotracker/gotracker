package host

import (
	"strings"
	"testing"
	"time"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/plugin"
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

func TestJACKCycle(t *testing.T) {
	client := jackClient{
		rate:   48000,
		output: make(chan scheduled, 8),
	}

	now := time.Unix(0, 0)
	client.output <- scheduled{now.Add(time.Millisecond), short(0x90, 60, 127)}
	client.output <- scheduled{now.Add(3 * time.Millisecond), short(0x80, 60, 0)}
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
