package host

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/gotracker/playback/plugin"
	"golang.org/x/sys/windows"
)

type winPorts struct{}

func init() { SystemPorts = winPorts{} }

var winmm = windows.NewLazySystemDLL("winmm.dll")

type midiAPI struct {
	count, caps, open, close, prepare, unprepare, reset *windows.LazyProc
}

func midiFunctions(prefix string) midiAPI {
	proc := func(name string) *windows.LazyProc { return winmm.NewProc(prefix + name) }
	return midiAPI{
		proc("GetNumDevs"),
		proc("GetDevCapsW"),
		proc("Open"),
		proc("Close"),
		proc("PrepareHeader"),
		proc("UnprepareHeader"),
		proc("Reset"),
	}
}

var (
	inAPI         = midiFunctions("midiIn")
	outAPI        = midiFunctions("midiOut")
	shortMsg      = winmm.NewProc("midiOutShortMsg")
	longMsg       = winmm.NewProc("midiOutLongMsg")
	addBuffer     = winmm.NewProc("midiInAddBuffer")
	startInput    = winmm.NewProc("midiInStart")
	inputs        sync.Map
	nextInput     atomic.Uintptr
	inputCallback = windows.NewCallback(receiveWinMM)
)

func mm(proc *windows.LazyProc, args ...uintptr) error {
	if err := proc.Find(); err != nil {
		return err
	}

	result, _, _ := proc.Call(args...)
	if result != 0 {
		return fmt.Errorf("%s: WinMM error %d",
			proc.Name,
			result)
	}

	return nil
}

func (winPorts) List(input bool) ([]plugin.MIDIPort, error) {
	api, size := outAPI, uintptr(84)
	if input {
		api, size = inAPI, 76
	}

	if err := api.count.Find(); err != nil {
		return nil, err
	}

	count, _, _ := api.count.Call()
	var list []plugin.MIDIPort
	for number := range count {
		var caps struct {
			ID, Version uint32
			Name        [32]uint16
			Extra       [3]uint32
		}

		result, _, _ := api.caps.Call(number, uintptr(unsafe.Pointer(&caps)), size)
		if result != 0 {
			return nil, fmt.Errorf("MIDI device %d capabilities: WinMM error %d",
				number,
				result)
		}

		list = append(list, plugin.MIDIPort{ID: uint32(number), Name: windows.UTF16ToString(caps.Name[:])})
	}

	return list, nil
}

type midiHeader struct {
	data             *byte
	length, recorded uint32
	user             uintptr
	flags            uint32
	next, reserved   uintptr
	offset           uint32
	extra            [8]uintptr
}

type longBuffer struct {
	header midiHeader
	data   []byte
	pin    runtime.Pinner
}

func (buffer *longBuffer) call(proc *windows.LazyProc, handle uintptr) error {
	return mm(proc, handle, uintptr(unsafe.Pointer(&buffer.header)), unsafe.Sizeof(buffer.header))
}

func prepareLong(api midiAPI, handle uintptr, data []byte) (*longBuffer, error) {
	buffer := &longBuffer{data: data, header: midiHeader{data: &data[0], length: uint32(len(data))}}
	buffer.pin.Pin(&buffer.header)
	buffer.pin.Pin(&data[0])
	if err := buffer.call(api.prepare, handle); err != nil {
		buffer.pin.Unpin()
		return nil, err
	}

	return buffer, nil
}

type winOutput struct{ handle uintptr }

func (winPorts) OpenOutput(id uint32) (Output, error) {
	port := &winOutput{}
	result, _, _ := outAPI.open.Call(uintptr(unsafe.Pointer(&port.handle)), uintptr(id), 0, 0, 0)
	if result != 0 {
		return nil, fmt.Errorf("open MIDI output %d: WinMM error %d",
			id,
			result)
	}

	return port, nil
}

func (port *winOutput) Write(event plugin.MIDIEvent) error {
	return port.writeCancelable(event, nil)
}

func (port *winOutput) writeCancelable(event plugin.MIDIEvent, abort <-chan struct{}) error {
	if port.handle == 0 {
		return io.ErrClosedPipe
	}

	if event.SysEx == nil {
		msg := event.Short
		return mm(shortMsg, port.handle, uintptr(msg[0])|uintptr(msg[1])<<8|uintptr(msg[2])<<16)
	}

	if len(event.SysEx) < 2 || len(event.SysEx) > 1<<24 {
		return errors.New("invalid SysEx length")
	}

	buffer, err := prepareLong(outAPI, port.handle, event.SysEx)
	if err != nil {
		return err
	}

	if err = buffer.call(longMsg, port.handle); err == nil {
		timeout := time.Now().Add(sysExTimeout(event.SysEx))
		for atomic.LoadUint32(&buffer.header.flags)&1 == 0 {
			select {
			case <-abort:
				return errors.Join(mm(outAPI.reset, port.handle), buffer.release(outAPI, port.handle))
			default:
			}

			if time.Now().After(timeout) {
				err = errors.Join(errors.New("MIDI output timed out"), mm(outAPI.reset, port.handle))
				break
			}

			time.Sleep(time.Millisecond)
		}
	}

	return errors.Join(err, buffer.release(outAPI, port.handle))
}

func (buffer *longBuffer) release(api midiAPI, handle uintptr) error {
	if err := buffer.call(api.unprepare, handle); err != nil {
		retainedBuffers.Store(buffer, true)
		return err
	}

	buffer.pin.Unpin()
	return nil
}

func (port *winOutput) Close() error {
	if port.handle == 0 {
		return nil
	}

	handle := port.handle
	port.handle = 0
	return mm(outAPI.close, handle)
}

type winMessage struct {
	when        time.Time
	kind, value uintptr
}

type winInput struct {
	handle, id   uintptr
	queue        chan winMessage
	done, closed chan struct{}
	buffers      []*longBuffer
	receive      Receiver
	overflow     atomic.Bool
}

func receiveWinMM(handle, kind, id, value, stamp uintptr) uintptr {
	if kind != 0x3c3 && kind != 0x3c4 && kind != 0x3c6 && kind != 0x3cc {
		return 0
	}

	if found, ok := inputs.Load(id); ok {
		port := found.(*winInput)
		select {
		case port.queue <- winMessage{time.Now(), kind, value}:
		default:
			port.overflow.Store(true)
		}
	}

	return 0
}

func (winPorts) OpenInput(id uint32, receive Receiver) (io.Closer, error) {
	port := &winInput{id: nextInput.Add(1), queue: make(chan winMessage, 1024), done: make(chan struct{}), closed: make(chan struct{}), receive: receive}
	inputs.Store(port.id, port)
	result, _, _ := inAPI.open.Call(uintptr(unsafe.Pointer(&port.handle)), uintptr(id), inputCallback, port.id, 0x30000)
	if result != 0 {
		inputs.Delete(port.id)
		return nil, fmt.Errorf("open MIDI input %d: WinMM error %d",
			id,
			result)
	}

	for range 4 {
		buffer, err := prepareLong(inAPI, port.handle, make([]byte, 65536))
		if err == nil {
			port.buffers = append(port.buffers, buffer)
			err = buffer.call(addBuffer, port.handle)
		}

		if err != nil {
			return nil, errors.Join(err, port.shutdown())
		}
	}

	go port.run()
	if err := mm(startInput, port.handle); err != nil {
		return nil, errors.Join(err, port.Close())
	}

	return port, nil
}

func (port *winInput) run() {
	defer close(port.closed)
	var payload []byte
	for {
		select {
		case <-port.done:
			return
		case msg := <-port.queue:
			if port.overflow.Load() {
				return
			}

			if msg.kind == 0x3c3 || msg.kind == 0x3cc {
				port.receive(short(byte(msg.value), byte(msg.value>>8), byte(msg.value>>16)), msg.when)
				continue
			}

			for _, buffer := range port.buffers {
				if uintptr(unsafe.Pointer(&buffer.header)) != msg.value {
					continue
				}

				if msg.kind == 0x3c4 && buffer.header.recorded <= buffer.header.length {
					for _, value := range buffer.data[:buffer.header.recorded] {
						if value == 0xf0 {
							payload = payload[:0]
						} else if len(payload) == 0 {
							continue
						}

						payload = append(payload, value)
						if value == 0xf7 {
							port.receive(plugin.MIDIEvent{SysEx: bytes.Clone(payload)}, msg.when)
							payload = payload[:0]
						}

						if len(payload) > 1<<24 {
							payload = nil
						}
					}
				} else {
					payload = nil
				}

				buffer.header.recorded = 0
				if buffer.call(addBuffer, port.handle) != nil {
					port.overflow.Store(true)
					return
				}
			}
		}
	}
}

func (port *winInput) Close() error {
	if port.handle == 0 {
		return nil
	}

	close(port.done)
	<-port.closed
	return port.shutdown()
}

func (port *winInput) shutdown() error {
	inputs.Delete(port.id)
	err := mm(inAPI.reset, port.handle)
	for _, buffer := range port.buffers {
		err = errors.Join(err, buffer.release(inAPI, port.handle))
	}

	err = errors.Join(err, mm(inAPI.close, port.handle))
	port.handle = 0
	if port.overflow.Load() {
		err = errors.Join(err, errors.New("MIDI input queue or buffer failure"))
	}

	return err
}
