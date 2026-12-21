package host

import (
	"errors"
	"fmt"
	"io"
	"math"
	"time"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/player/machine"
	"github.com/gotracker/playback/player/machine/settings"
	"github.com/gotracker/playback/plugin"

	"github.com/gotracker/gotracker/internal/vst"
)

type Session struct {
	returns       []*audioReturn
	warmup        time.Time
	now           time.Time
	Audio         AudioPorts
	Rate          int
	Profile       Profile
	Ports         Ports
	Offline       bool
	Report        func(string)
	clock         follower
	input         io.Closer
	pulses        chan scheduled
	clockOverflow chan struct{}
	active        bool
	deadline      time.Time
	destinations  map[uint32]*destination
}

func (session *Session) Configure(us *settings.UserSettings) error {
	if err := session.Profile.validate(); err != nil {
		return err
	}

	if session.Ports == nil {
		session.Ports = SystemPorts
	}

	us.SlotHost, us.InstrumentRoutes = session, session.Profile.Instruments
	us.Transport.Observer = session

	if session.Profile.RowsPerBeat != 0 {
		us.Transport.RowsPerBeat = session.Profile.RowsPerBeat
	}

	if session.Profile.RowsPerMeasure != 0 {
		us.Transport.RowsPerMeasure = session.Profile.RowsPerMeasure
	}

	us.Transport.LegacyPPQ = us.Transport.LegacyPPQ || session.Profile.LegacyPPQ

	if session.Profile.Clock == "follower" && session.Offline {
		if session.Report != nil {
			session.Report("MIDI follower disabled during offline export; using song tempo")
		}

		return nil
	}

	if session.Profile.Clock == "follower" {
		id, err := resolvePort(session.Ports, true, session.Profile.ClockInput)
		if err != nil {
			return err
		}

		session.clock = follower{freeRun: session.Profile.ClockLoss == "free-run"}
		session.pulses = make(chan scheduled, 256)
		session.clockOverflow = make(chan struct{}, 1)
		session.input, err = session.Ports.OpenInput(id, func(event plugin.MIDIEvent, when time.Time) {
			if isTiming(event.Short[0]) {
				select {
				case session.pulses <- scheduled{when, event}:
				default:
					select {
					case session.clockOverflow <- struct{}{}:
					default:
					}
				}
			}
		})

		return err
	}

	return nil
}

func isTiming(status byte) bool {
	return status == 0xf2 || status == 0xf8 || status == 0xfa || status == 0xfb || status == 0xfc
}

func (session *Session) Close() error {
	if session.input == nil {
		return nil
	}

	input := session.input
	session.input = nil

	return input.Close()
}

func (session *Session) SetTransport(pos plugin.Transport) {
	if !pos.Playing {
		session.deadline = time.Time{}
		return
	}

	if pos.Rate <= 0 {
		return
	}

	if session.clock.phase != 0 && session.clock.interval > 0 {
		step := time.Duration(pos.Frames) * time.Second / time.Duration(pos.Rate) / 50
		session.clock.phase -= min(step, max(-step, session.clock.phase))
	}

	if session.deadline.IsZero() || pos.Transition != plugin.Steady {
		session.deadline = session.now
		if session.deadline.IsZero() {
			session.deadline = time.Now()
		}
	}

	session.deadline = session.deadline.Add(time.Duration(pos.Frames) * time.Second / time.Duration(pos.Rate))
}

func (session *Session) Ready(control machine.TransportControl, now time.Time) (bool, error) {
	session.now = now
	if session.Offline {
		return true, nil
	}

	if session.pulses != nil {
		for count := len(session.pulses); count > 0; count-- {
			item := <-session.pulses
			session.clock.receive(item.event.Short, item.when)
			if item.event.Short[0] == 0xfc {
				control.NotifyTransport(plugin.Pause)
				session.active = false
			}
		}

		select {
		case <-session.clockOverflow:
			session.clock = follower{freeRun: session.clock.freeRun}
			control.NotifyTransport(plugin.Pause)
			session.active = false

			if session.Report != nil {
				session.Report("MIDI clock input overflow; waiting for Start or Continue")
			}

			return false, nil

		default:
		}
	}

	for _, stream := range session.returns {
		if failure := stream.failed.Load(); failure != nil {
			if session.Profile.Strict {
				return false, *failure
			}

			continue
		}

		if !stream.ready && stream.position.Rate == 0 && stream.capture.size() < max(2, stream.config.Buffer) {
			if session.warmup.IsZero() {
				session.warmup = now.Add(2 * time.Second)
			}

			if now.Before(session.warmup) {
				return false, nil
			}

			err := fmt.Errorf("no capture from %q during pre-roll",
				stream.config.Return)
			stream.Fail(err)

			if session.Profile.Strict {
				return false, err
			}

			if session.Report != nil {
				session.Report(err.Error())
			}
		}
	}

	if session.pulses != nil {
		playing, tempo := session.clock.poll(now)
		if !playing {
			if session.active {
				control.NotifyTransport(plugin.Pause)
				session.active = false
			}

			return false, nil
		}

		if session.clock.seek {
			if err := control.SeekBeat(session.clock.beat); err != nil {
				return false, err
			}

			session.clock.seek = false
			session.deadline = time.Time{}
		} else if !session.active {
			control.NotifyTransport(plugin.Resume)
		}

		session.active = true
		control.FollowTempo(tempo)
	}

	return !now.Before(session.deadline), nil
}

func (session *Session) selection(number uint32, saved *filter.SavedPlugin) string {
	if name := session.Profile.Overrides[number]; name != "" {
		return name
	}

	if name := session.Profile.Slots[number]; name != "" {
		return name
	}

	if config, ok := plugin.SavedMIDIConfig(saved); ok {
		for _, label := range []string{config.Output.FriendlyName, config.Output.Name, config.Input.FriendlyName, config.Input.Name} {
			if name := session.Profile.Devices[label]; name != "" {
				return name
			}
		}
	}

	if saved != nil {
		return session.Profile.Plugins[string(saved.Unique[:])]
	}

	return ""
}

func (session *Session) OpenSlot(number uint32, saved *filter.SavedPlugin, mix *filter.SlotMix) (plugin.Processor, bool, error) {
	name := session.selection(number, saved)
	if name == "" && (saved == nil || string(saved.Type[:]) != "PtsV") {
		return nil, false, nil
	}

	if plugin.IsMIDIIO(saved) {
		if internal := plugin.OpenMIDIRoute(nil, saved); internal != nil {
			return internal, true, nil
		}
	} else if name == "" && saved != nil {
		if builtin := plugin.NewBuiltin(saved); builtin != nil {
			return builtin, true, nil
		}
	}

	route, found := session.Profile.Routes[name]
	var processor plugin.Processor
	var err error
	switch {
	case !found || !route.Approved:
		err = errors.New("no approved mapping")

	case route.Plugin != nil:
		processor, err = vst.Open(*route.Plugin, saved, mix, session.Rate, session.Offline)

	case session.Offline:
		err = errors.New("live route disabled during offline export")

	default:
		processor, err = session.openLive(route, saved)
		if err == nil && route.Audio != nil && route.Audio.Master {
			mix.Flags |= 1
		}
	}

	description := fmt.Sprintf("slot %d -> %q",
		number,
		name)
	if err == nil {
		description += "; " + route.Capabilities()
	}

	if err != nil {
		err = fmt.Errorf("%s: %w",
			description,
			err)
		if session.Profile.Strict {
			return nil, true, err
		}

		description = err.Error() + "; bypassing effect or silencing instrument"
	}

	if session.Report != nil {
		session.Report(description)
	}

	return processor, true, nil
}

func (session *Session) openLive(route Route, saved *filter.SavedPlugin) (plugin.Processor, error) {
	if plugin.IsMIDIIO(saved) {
		config, ok := plugin.SavedMIDIConfig(saved)
		if !ok || math.Abs(config.Latency) > 10 {
			return nil, errors.New("invalid saved MIDI configuration")
		}

		if config.Output.ID == plugin.MIDINoDevice || config.Output.ID == plugin.MIDIInternal {
			route.Output = ""
		}

		if config.Input.ID == plugin.MIDINoDevice {
			route.Input = ""
		}

		route.Timing = config.SendTiming
	}

	if route.JACK != nil {
		device, err := session.openJack(route, func(port *endpoint) (plugin.Processor, error) {
			return session.openMIDI(port, route, saved)
		})
		if err != nil {
			return nil, err
		}

		return session.completeLive(device, route)
	}

	if route.Output == "" && route.Input == "" && route.OSC == nil && route.Audio == nil {
		return nil, errors.New("no MIDI endpoint")
	}

	var output Output
	if route.Output != "" {
		var err error
		output, err = session.acquireOutput(route)
		if err != nil {
			return nil, err
		}
	}

	port := newEndpoint(output)
	if route.Input != "" {
		id, err := resolvePort(session.Ports, true, route.Input)
		if err == nil {
			port.input, err = session.Ports.OpenInput(id, func(event plugin.MIDIEvent, when time.Time) {
				if !isTiming(event.Short[0]) {
					port.receive(event, when)
				}
			})
		}

		if err != nil {
			return nil, errors.Join(err, port.Close())
		}
	}

	processor, err := session.openMIDI(port, route, saved)
	if err != nil {
		return nil, errors.Join(err, port.Close())
	}

	device := &mappedDevice{
		Processor: processor,
		controls:  route.Controls,
	}
	if route.Audio != nil {
		device.audio, err = openAudio(session.Audio, *route.Audio, session.Rate, session.Report)
		if err != nil {
			return nil, errors.Join(err, device.Close())
		}
	}

	return session.completeLive(device, route)
}

func (session *Session) openMIDI(port *endpoint, route Route, saved *filter.SavedPlugin) (plugin.Processor, error) {
	port.channel, port.latency = route.Channel, route.Latency
	if !plugin.IsMIDIIO(saved) {
		saved = nil
	}

	resolver := &midiResolver{
		port:    port,
		enabled: session.Profile.Clock == "leader" && (route.Timing || saved != nil),
	}
	processor := plugin.OpenMIDIRoute(resolver, saved)
	if processor == nil {
		return nil, errors.Join(errors.New("cannot restore MIDI device"), resolver.err, port.Close())
	}

	return processor, nil
}

func (session *Session) completeLive(device *mappedDevice, route Route) (plugin.Processor, error) {
	if route.OSC != nil {
		var err error
		device.remote, err = openOSC(*route.OSC)
		if err != nil {
			return nil, errors.Join(err, device.Close())
		}
	}

	if device.audio != nil {
		session.returns = append(session.returns, device.audio)
	}

	return device, nil
}
