package host

import (
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hypebeast/go-osc/osc"
)

type OSCMapping struct {
	Program                 bool
	Parameter               int32
	Address, Feedback, Name string
	Args                    []int32
	Min, Max                float32
	Integer, Quantized      bool
}

type OSCConfig struct {
	Rack                 int32
	Identity             string
	Mode, Remote, Listen string
	Track, Device        string
	Query, Expect        string
	Mappings             map[int]OSCMapping
}

type controlValue struct {
	index int
	value float32
}

type remoteControl struct {
	listeners    [][]int32
	conn         *net.UDPConn
	peer         *net.UDPAddr
	mappings     map[int]OSCMapping
	buffered     []*osc.Message
	queue        chan controlValue
	done         chan struct{}
	closeOnce    sync.Once
	acknowledged atomic.Uint64
	err          error
}

func (mapping OSCMapping) message(value float32) *osc.Message {
	msg := osc.NewMessage(mapping.Address)
	for _, arg := range mapping.Args {
		msg.Append(arg)
	}

	if mapping.Min == 0 && mapping.Max == 0 {
		mapping.Max = 1
	}

	scaled := mapping.Min + min(max(value, 0), 1)*(mapping.Max-mapping.Min)
	if mapping.Integer {
		msg.Append(int32(math.Round(float64(scaled))))
	} else {
		if mapping.Quantized {
			scaled = float32(math.Round(float64(scaled)))
		}
		msg.Append(scaled)
	}

	return msg
}

func (remote *remoteControl) write(msg *osc.Message) error {
	packet, err := msg.MarshalBinary()
	if err != nil {
		return err
	}

	remote.conn.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	_, err = remote.conn.WriteToUDP(packet, remote.peer)
	return err
}

func (remote *remoteControl) bufferBundle(bundle *osc.Bundle) {
	remote.buffered = append(remote.buffered, bundle.Messages...)
	for _, nested := range bundle.Bundles {
		remote.bufferBundle(nested)
	}
}

func (remote *remoteControl) read(deadline time.Time, buffer []byte) (*osc.Message, error) {
	remote.conn.SetReadDeadline(deadline)
	for len(remote.buffered) == 0 {
		count, from, err := remote.conn.ReadFromUDP(buffer)
		if err != nil {
			return nil, err
		}

		if !from.IP.Equal(remote.peer.IP) || count == 0 {
			continue
		}

		packet, err := osc.ParsePacket(string(buffer[:count]))
		if err != nil {
			continue
		}

		switch packet := packet.(type) {
		case *osc.Message:
			return packet, nil
		case *osc.Bundle:
			remote.bufferBundle(packet)
		}
	}

	message := remote.buffered[0]
	remote.buffered = remote.buffered[1:]
	return message, nil
}

func (remote *remoteControl) query(path string, indices ...int32) ([]any, error) {
	request := osc.NewMessage(path)
	for _, index := range indices {
		request.Append(index)
	}

	if err := remote.write(request); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(time.Second)
	buffer := make([]byte, 65536)
	for {
		msg, err := remote.read(deadline, buffer)
		if err != nil {
			return nil, fmt.Errorf("OSC query %s: %w", path, err)
		}

		if msg.Address != path || len(msg.Arguments) <= len(indices) {
			continue
		}

		valid := true
		for index, expected := range indices {
			if msg.Arguments[index] != expected {
				valid = false
				break
			}
		}

		if valid {
			return msg.Arguments[len(indices):], nil
		}
	}
}

func (config OSCConfig) reaperAddress(address string) string {
	return strings.NewReplacer("{track}", config.Track, "{fx}", config.Device).Replace(address)
}

func (config OSCConfig) mapping(mapping OSCMapping) (OSCMapping, error) {
	if _, ok := oscNumber(mapping.Min); !ok {
		return mapping, errors.New("invalid minimum")
	}

	if _, ok := oscNumber(mapping.Max); !ok {
		return mapping, errors.New("invalid maximum")
	}

	if mapping.Parameter < 0 {
		return mapping, errors.New("negative OSC parameter")
	}

	switch config.Mode {
	case "carla":
		if config.Device == "" || strings.ContainsAny(config.Device, "/ ") || config.Rack < 0 || mapping.Address != "" || len(mapping.Args) != 0 {
			return mapping, errors.New("Carla requires an engine name, rack index and parameter or program mapping")
		}
		prefix := fmt.Sprintf("/%s/%d/", config.Device, config.Rack)
		if mapping.Program {
			mapping.Address = prefix + "set_program"
			mapping.Integer = true
		} else {
			mapping.Address = prefix + "set_parameter_value"
			mapping.Args = []int32{mapping.Parameter}
			mapping.Integer = false
		}

	case "reaper":
		if config.Expect == "" || config.Query == "" && config.Identity == "" {
			return mapping, errors.New("REAPER requires an FX identity feedback address and expected name")
		}

		param := strconv.Itoa(int(mapping.Parameter))
		mapping.Address = strings.ReplaceAll(config.reaperAddress(mapping.Address), "{param}", param)
		mapping.Feedback = strings.ReplaceAll(config.reaperAddress(mapping.Feedback), "{param}", param)
		mapping.Min, mapping.Max, mapping.Integer = 0, 1, false
	}

	if !strings.HasPrefix(mapping.Address, "/") || strings.ContainsAny(mapping.Address, "*?[]{}\x00 ") {
		return mapping, fmt.Errorf("invalid OSC address %q",
			mapping.Address)
	}

	return mapping, nil
}

func (remote *remoteControl) listen(start bool) error {
	path := "/live/device/stop_listen/parameter/value"
	if start {
		path = "/live/device/start_listen/parameter/value"
	}

	var err error
	for _, params := range remote.listeners {
		msg := osc.NewMessage(path, params[0], params[1], params[2])
		err = errors.Join(err, remote.write(msg))
	}

	return err
}

func findName(names []any, expected string) (int32, error) {
	selected := int32(-1)
	for index, name := range names {
		if name != expected {
			continue
		}

		if selected >= 0 {
			return -1, fmt.Errorf("duplicate OSC target %q",
				expected)
		}

		selected = int32(index)
	}

	if selected < 0 || expected == "" {
		return -1, fmt.Errorf("missing OSC target %q",
			expected)
	}

	return selected, nil
}

func oscNumber(value any) (float32, bool) {
	switch number := value.(type) {
	case float32:
		return number, !math.IsInf(float64(number), 0) && !math.IsNaN(float64(number))
	case int32:
		return float32(number), true
	case bool:
		if number {
			return 1, true
		}

		return 0, true
	}

	return 0, false
}

func (remote *remoteControl) ableton(config OSCConfig) error {
	version, err := remote.query("/live/application/get/version")
	if err != nil {
		return err
	}

	major, _ := oscNumber(version[0])
	if major < 11 {
		return errors.New("AbletonOSC requires Live 11 or later; use a MIDI mapping profile")
	}

	tracks, err := remote.query("/live/song/get/track_names")
	if err != nil {
		return err
	}

	track, err := findName(tracks, config.Track)
	if err != nil {
		return err
	}

	devices, err := remote.query("/live/track/get/devices/name", track)
	if err != nil {
		return err
	}

	device, err := findName(devices, config.Device)
	if err != nil {
		return err
	}

	var fields [4][]any
	for index, name := range []string{"name", "min", "max", "is_quantized"} {
		fields[index], err = remote.query("/live/device/get/parameters/"+name, track, device)
		if err != nil {
			return err
		}

		if len(fields[index]) != len(fields[0]) {
			return errors.New("inconsistent AbletonOSC parameter metadata")
		}
	}

	for number, mapping := range config.Mappings {
		param, err := findName(fields[0], mapping.Name)
		if err != nil {
			return err
		}

		low, okLow := oscNumber(fields[1][param])
		high, okHigh := oscNumber(fields[2][param])
		quantized, okQuant := oscNumber(fields[3][param])
		if !okLow || !okHigh || !okQuant || low >= high {
			return fmt.Errorf("invalid parameter %q",
				mapping.Name)
		}

		remote.mappings[number] = OSCMapping{
			Address:   "/live/device/set/parameter/value",
			Feedback:  "/live/device/get/parameter/value",
			Args:      []int32{track, device, param},
			Min:       low,
			Max:       high,
			Quantized: quantized != 0,
		}

		remote.listeners = append(remote.listeners, remote.mappings[number].Args)
	}

	return nil
}

func openOSC(config OSCConfig) (*remoteControl, error) {
	peer, err := net.ResolveUDPAddr("udp", config.Remote)
	if err != nil || len(peer.IP) == 0 || peer.IP.IsUnspecified() || peer.IP.IsMulticast() || peer.Port == 0 {
		return nil, errors.New("OSC requires an explicit unicast host and port")
	}

	var local *net.UDPAddr
	if config.Listen != "" {
		local, err = net.ResolveUDPAddr("udp", config.Listen)
		if err != nil {
			return nil, err
		}
	}

	conn, err := net.ListenUDP("udp", local)
	if err != nil {
		return nil, err
	}

	remote := &remoteControl{
		conn:     conn,
		peer:     peer,
		mappings: make(map[int]OSCMapping),
		queue:    make(chan controlValue, 256),
		done:     make(chan struct{}),
	}

	ready := false
	defer func() {
		if !ready {
			conn.Close()
		}
	}()
	switch config.Mode {
	case "ableton":
		if err = remote.ableton(config); err != nil {
			return nil, err
		}

	case "generic", "reaper", "carla":
		if config.Mode == "reaper" {
			config.Identity = config.reaperAddress(config.Identity)
			config.Query = config.reaperAddress(config.Query)
		}

		if config.Identity != "" {
			if config.Query != "" {
				if err := remote.write(osc.NewMessage(config.Query)); err != nil {
					return nil, err
				}
			}

			deadline := time.Now().Add(time.Second)
			buffer := make([]byte, 65536)
			for {
				msg, err := remote.read(deadline, buffer)
				if err != nil {
					return nil, fmt.Errorf("missing OSC identity %q: %w",
						config.Identity,
						err)
				}

				if msg.Address != config.Identity {
					continue
				}

				if len(msg.Arguments) == 0 || config.Expect == "" || msg.Arguments[0] != config.Expect {
					return nil, fmt.Errorf("unexpected target at %q",
						config.Identity)
				}

				break
			}
		} else if config.Query != "" {
			answer, err := remote.query(config.Query)
			if err != nil {
				return nil, err
			}

			if config.Expect == "" || answer[0] != config.Expect {
				return nil, fmt.Errorf("OSC identity mismatch: expected %q",
					config.Expect)
			}
		}

		for number, spec := range config.Mappings {
			if number < 0 {
				return nil, errors.New("negative mapped parameter")
			}

			mapping, err := config.mapping(spec)
			if err != nil {
				return nil, err
			}

			remote.mappings[number] = mapping
		}

	default:
		return nil, fmt.Errorf("unknown OSC mode %q",
			config.Mode)
	}

	if len(remote.mappings) == 0 {
		return nil, errors.New("missing OSC parameter mappings")
	}

	if err := remote.listen(true); err != nil {
		remote.listen(false)
		return nil, err
	}

	ready = true
	go remote.run()
	return remote, nil
}

func (remote *remoteControl) set(index int, value float32) bool {
	if _, ok := remote.mappings[index]; !ok {
		return false
	}

	select {
	case <-remote.done:
		return false
	default:
	}

	select {
	case remote.queue <- controlValue{index, value}:
		return true
	default:
		return false
	}
}

func (mapping OSCMapping) acknowledges(sent, feedback *osc.Message) bool {
	if feedback.Address != mapping.Feedback || len(feedback.Arguments) != len(mapping.Args)+1 {
		return false
	}

	for index, expected := range mapping.Args {
		if feedback.Arguments[index] != expected {
			return false
		}
	}

	actual, valid := oscNumber(feedback.Arguments[len(mapping.Args)])
	expected, _ := oscNumber(sent.Arguments[len(mapping.Args)])
	return valid && actual == expected
}

func (remote *remoteControl) receiveFeedback(messages chan<- *osc.Message) {
	defer close(messages)
	buffer := make([]byte, 65536)
	for {
		feedback, err := remote.read(time.Time{}, buffer)
		if err != nil {
			return
		}

		select {
		case messages <- feedback:
		default:
		}
	}
}

func (remote *remoteControl) run() {
	defer close(remote.done)
	defer remote.conn.Close()
	defer func() { remote.err = errors.Join(remote.err, remote.listen(false)) }()
	last := make(map[int]*osc.Message)
	pending := make(map[int]*osc.Message)
	var replies chan *osc.Message
	for _, mapping := range remote.mappings {
		if mapping.Feedback != "" {
			replies = make(chan *osc.Message, 256)
			go remote.receiveFeedback(replies)
			break
		}
	}

	var next time.Time
	for {
		var control controlValue
		select {
		case feedback, ok := <-replies:
			if !ok {
				replies = nil
				continue
			}

			for index, sent := range pending {
				if remote.mappings[index].acknowledges(sent, feedback) {
					delete(pending, index)
					remote.acknowledged.Add(1)
				}
			}

			continue
		case item, ok := <-remote.queue:
			if !ok {
				return
			}

			control = item
		}

		mapping := remote.mappings[control.index]
		msg := mapping.message(control.value)
		if prior := last[control.index]; prior != nil && slices.Equal(prior.Arguments, msg.Arguments) {
			continue
		}

		if wait := time.Until(next); wait > 0 {
			time.Sleep(wait)
		}

		if err := remote.write(msg); err != nil {
			remote.err = err
			return
		}

		next = time.Now().Add(time.Millisecond)
		last[control.index] = msg
		if mapping.Feedback != "" {
			pending[control.index] = msg
		}
	}
}

func (remote *remoteControl) Close() error {
	remote.closeOnce.Do(func() {
		close(remote.queue)
		<-remote.done
	})
	return remote.err
}
