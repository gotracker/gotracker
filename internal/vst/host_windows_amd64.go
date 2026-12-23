//go:build windows && amd64 && vst2

package vst

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"github.com/gotracker/playback/plugin"
	"golang.org/x/sys/windows"
)

type timeInfo struct {
	Sample, Rate, Nanos, PPQ, Tempo, Bar, CycleStart, CycleEnd  float64
	Numerator, Denominator, Offset, FrameRate, NextClock, Flags int32
}

type instance struct {
	editor                     *editor
	resize                     chan [2]int
	module                     windows.Handle
	fx                         *effect
	shell                      uint32
	info                       plugin.VST2Info
	rate, block, tail, pending int
	active, offline            bool
	releaseOnSeek              bool
	clock                      timeInfo
	pin                        runtime.Pinner
	send                       func(plugin.MIDIEvent)
	events                     []plugin.MIDIEvent
	inputs, outputs            []uintptr
}

var instances, loading sync.Map
var callback = windows.NewCallback(audioMaster)

func init() {
	instantiate = openWindows
}

func audioMaster(ptr, opcode, index, value, data, option uintptr) uintptr {
	if opcode == 1 {
		return 2400
	}

	item, found := instances.Load(ptr)
	if !found {
		item, found = loading.Load(windows.GetCurrentThreadId())
	}

	if !found {
		return 0
	}

	host := item.(*instance)
	switch opcode {
	case 2:
		if host.shell != 0 {
			return uintptr(host.shell)
		}

		if host.fx != nil {
			return uintptr(host.fx.ID)
		}

	case 7:
		return address(&host.clock)

	case 8:
		if host.send != nil && data != 0 {
			readEvents(data, host.block, host.send)
			return 1
		}

	case 15:
		if index > 0 && index < 16384 && value > 0 && value < 16384 {
			select {
			case <-host.resize:
			default:
			}

			select {
			case host.resize <- [2]int{int(index), int(value)}:
				return 1
			default:
			}
		}

	case 16:
		return uintptr(host.rate)

	case 17:
		return uintptr(host.block)

	case 23:
		if host.offline {
			return 4
		}

		return 2

	case 32, 33:
		if data != 0 {
			copy(unsafe.Slice(native[byte](data), 10), "GoTracker\x00")
			return 1
		}

	case 37:
		if data != 0 {
			switch windows.BytePtrToString(native[byte](data)) {
			case "sendVstEvents", "sendVstMidiEvent", "sendVstTimeInfo",
				"receiveVstEvents", "receiveVstMidiEvent",
				"shellCategory", "supportShell":
				return 1
			}
		}
	}

	return 0
}

func openWindows(approval Approval, rate int, offline bool) (plugin.VST2Instance, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	host := &instance{
		rate:    rate,
		block:   1024,
		offline: offline,
		shell:   approval.Shell,
		resize:  make(chan [2]int, 1),
	}
	host.pin.Pin(&host.clock)

	thread := windows.GetCurrentThreadId()
	loading.Store(thread, host)
	defer loading.Delete(thread)

	var err error
	host.module, host.fx, err = load(approval.Path, approval.SHA256, callback)
	if err != nil {
		host.pin.Unpin()
		return nil, err
	}

	fx := host.fx
	if _, used := instances.LoadOrStore(address(fx), host); used {
		host.pin.Unpin()
		windows.FreeLibrary(host.module)
		return nil, errors.New("plugin returned a shared instance")
	}

	fx.dispatch(0, 0, 0, 0, 0)
	if fx.ID != approval.ID ||
		fx.Replacing == 0 && fx.Process == 0 ||
		fx.Parameters > 0 && fx.Set == 0 ||
		min(fx.Inputs, fx.Outputs, fx.Parameters, fx.Programs) < 0 ||
		max(fx.Inputs, fx.Outputs) > 256 {
		host.Close()
		return nil, fmt.Errorf("incompatible VST2 identity or callbacks (expected %#x)",
			approval.ID)
	}

	host.info = plugin.VST2Info{
		Inputs:     int(fx.Inputs),
		Outputs:    int(fx.Outputs),
		Parameters: int(fx.Parameters),
		Programs:   int(fx.Programs),
		Instrument: fx.Flags&256 != 0 || fx.Inputs == 0,
	}

	host.inputs, host.outputs = make([]uintptr, fx.Inputs), make([]uintptr, fx.Outputs)

	fx.dispatch(10, 0, 0, 0, float32(rate))
	fx.dispatch(11, 0, uintptr(host.block), 0, 0)

	if approval.Editor {
		if err := host.SetEditor(true); err != nil {
			host.Close()
			return nil, err
		}
	}

	return host, nil
}

func (host *instance) Info() plugin.VST2Info {
	return host.info
}

func (host *instance) SetChunk(data []byte, bank bool) error {
	if len(data) == 0 {
		return nil
	}

	var pin runtime.Pinner
	pin.Pin(&data[0])
	defer pin.Unpin()

	index := int32(1)
	if bank {
		index = 0
	}

	if result := host.fx.dispatch(24, index, uintptr(len(data)), address(&data[0]), 0); int32(result) < 0 {
		return errors.New("VST2 rejected state")
	}

	return nil
}

func (host *instance) SetProgram(index int) error {
	if index < 0 || index >= host.info.Programs {
		return errors.New("invalid program")
	}

	host.fx.dispatch(2, 0, uintptr(index), 0, 0)

	return nil
}

func (host *instance) SetParameter(index int, value float32) error {
	if index < 0 || index >= host.info.Parameters {
		return errors.New("invalid parameter")
	}

	host.fx.set(index, value)

	return nil
}

func (host *instance) suspend() {
	if host.active {
		host.fx.dispatch(72, 0, 0, 0, 0)
		host.fx.dispatch(12, 0, 0, 0, 0)
		host.active = false
	}
}

func (host *instance) SetTransport(pos plugin.Transport) {
	clock := timeInfo{
		Sample:      float64(pos.Frame),
		Rate:        float64(pos.Rate),
		PPQ:         pos.PPQ,
		Tempo:       pos.Tempo,
		Bar:         pos.Bar,
		Numerator:   int32(pos.Numerator),
		Denominator: int32(pos.Denominator),
		Flags:       0x2e00,
	}

	if pos.Playing {
		clock.Flags |= 2
	}

	if pos.Transition != plugin.Steady {
		clock.Flags |= 1
	}

	host.clock = clock
	if pos.Transition == plugin.Seek {
		clear(host.events)
		host.events = host.events[:0]
		host.pending = 0
		host.releaseOnSeek = true
	}

	if !pos.Playing {
		host.suspend()
	}
}

func (host *instance) Events(messages [][3]byte) error {
	for _, message := range messages {
		host.events = append(host.events, plugin.MIDIEvent{Short: message})
	}

	return nil
}

func (host *instance) MIDIEvents(events []plugin.MIDIEvent) error {
	host.events = append(host.events, events...)

	return nil
}

func (host *instance) Process(inputs, outputs [][]float32, frames, rate int, send func([3]byte)) error {
	return host.ProcessMIDI(inputs, outputs, frames, rate, func(event plugin.MIDIEvent) {
		if event.SysEx == nil {
			send(event.Short)
		}
	})
}

func buffers(channels [][]float32, pointers []uintptr, frames int, pin *runtime.Pinner) uintptr {
	if len(channels) == 0 {
		return 0
	}

	for index, channel := range channels {
		pin.Pin(&channel[0])
		pointers[index] = address(&channel[0])
	}

	pin.Pin(&pointers[0])

	return address(&pointers[0])
}

func (host *instance) ProcessMIDI(inputs, outputs [][]float32, frames, rate int, send func(plugin.MIDIEvent)) error {
	if frames <= 0 {
		return nil
	}

	if rate <= 0 || len(inputs) != host.info.Inputs || len(outputs) != host.info.Outputs {
		return errors.New("invalid native VST2 block")
	}

	fx := host.fx
	if fx == nil || int(fx.Inputs) != len(inputs) || int(fx.Outputs) != len(outputs) ||
		fx.Replacing == 0 && fx.Process == 0 {
		return errors.New("VST2 connection or channel layout changed")
	}

	for _, channels := range [][][]float32{inputs, outputs} {
		for _, channel := range channels {
			if len(channel) < frames {
				return errors.New("short VST2 audio channel")
			}
		}
	}

	if host.rate != rate || frames > host.block {
		host.suspend()
		host.rate, host.block = rate, max(frames, host.block)
		fx.dispatch(10, 0, 0, 0, float32(rate))
		fx.dispatch(11, 0, uintptr(host.block), 0, 0)
	}

	if !host.active {
		fx.dispatch(12, 0, 1, 0, 0)
		fx.dispatch(71, 0, 0, 0, 0)
		host.active = true

		host.tail = int(int32(fx.dispatch(52, 0, 0, 0, 0)))
		if host.tail < 2 || host.tail > rate*30 {
			host.tail = 0
		}
	}

	var pin runtime.Pinner
	defer pin.Unpin()

	if host.releaseOnSeek {
		host.releaseNotes(frames, &pin)
		host.releaseOnSeek = false
	}

	host.send = send
	defer func() {
		host.send = nil
	}()

	if len(host.events) > 0 {
		host.deliver(host.events, frames, &pin)
		clear(host.events)
		host.events = host.events[:0]
		host.pending = host.tail
	} else {
		host.pending = max(0, host.pending-frames)
	}

	for _, channel := range inputs {
		for _, value := range channel {
			if value != 0 {
				host.pending = host.tail
				break
			}
		}
	}

	process := fx.Replacing
	if process == 0 {
		process = fx.Process
	}

	syscall.SyscallN(process,
		address(fx),
		buffers(inputs, host.inputs, frames, &pin),
		buffers(outputs, host.outputs, frames, &pin),
		uintptr(frames))

	return nil
}

func (host *instance) PendingFrames() int {
	return host.pending
}

func (host *instance) LatencyFrames() int {
	return max(0, int(host.fx.Delay))
}

func (host *instance) Close() error {
	if host.fx == nil {
		return nil
	}

	host.SetEditor(false)
	host.suspend()
	host.fx.dispatch(1, 0, 0, 0, 0)

	instances.Delete(address(host.fx))
	host.fx = nil
	host.pin.Unpin()

	return windows.FreeLibrary(host.module)
}
