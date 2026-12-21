package host

import (
	"errors"
	"fmt"
	"io"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/mixing/volume"
	"golang.org/x/sys/windows"
)

func init() { SystemAudio = winPorts{} }

type waveAPI struct {
	count, caps, open, prepare, unprepare, queue, reset, close *windows.LazyProc
}

func waveFunctions(prefix, submit string) waveAPI {
	proc := func(name string) *windows.LazyProc { return winmm.NewProc(prefix + name) }
	return waveAPI{
		proc("GetNumDevs"),
		proc("GetDevCapsW"),
		proc("Open"),
		proc("PrepareHeader"),
		proc("UnprepareHeader"),
		proc(submit),
		proc("Reset"),
		proc("Close"),
	}
}

var captureAPI = waveFunctions("waveIn", "AddBuffer")
var renderAPI = waveFunctions("waveOut", "Write")

func (winPorts) ListAudio(input bool) ([]string, error) {
	api, size := renderAPI, uintptr(84)
	if input {
		api, size = captureAPI, 80
	}

	if err := api.count.Find(); err != nil {
		return nil, err
	}

	count, _, _ := api.count.Call()
	names := make([]string, count)
	for index := range count {
		var caps struct {
			ID, Version uint32
			Name        [32]uint16
			Extra       [3]uint32
		}

		if err := mm(api.caps, index, uintptr(unsafe.Pointer(&caps)), size); err != nil {
			return nil, err
		}

		names[index] = windows.UTF16ToString(caps.Name[:])
	}

	return names, nil
}

type waveHeader struct {
	data             *int16
	length, recorded uint32
	user             uintptr
	flags, loops     uint32
	next, reserved   uintptr
}

type waveBlock struct {
	header   waveHeader
	pcm      []int16
	pin      runtime.Pinner
	prepared bool
}

func (block *waveBlock) call(proc *windows.LazyProc, handle uintptr) error {
	return mm(proc, handle, uintptr(unsafe.Pointer(&block.header)), unsafe.Sizeof(block.header))
}

type wavePort struct {
	api    waveAPI
	handle uintptr
	input  bool
	blocks [4]waveBlock
	next   int
}

func (port *wavePort) open(name string, rate int, input bool) error {
	port.api, port.input = renderAPI, input
	if input {
		port.api = captureAPI
	}

	names, err := (winPorts{}).ListAudio(input)
	if err != nil {
		return err
	}

	selected := -1
	for index, current := range names {
		if name != current {
			continue
		}

		if selected >= 0 {
			return fmt.Errorf("ambiguous audio endpoint %q", name)
		}

		selected = index
	}

	if selected < 0 {
		return fmt.Errorf("missing audio endpoint %q", name)
	}

	format := struct {
		Tag, Channels      uint16
		Rate, Average      uint32
		Align, Bits, Extra uint16
	}{1, 2, uint32(rate), uint32(rate * 4), 4, 16, 0}
	if err := mm(port.api.open, uintptr(unsafe.Pointer(&port.handle)), uintptr(selected), uintptr(unsafe.Pointer(&format)), 0, 0, 0); err != nil {
		return err
	}

	for index := range port.blocks {
		block := &port.blocks[index]
		block.pcm = make([]int16, 2*(rate/200))
		block.header = waveHeader{data: &block.pcm[0], length: uint32(len(block.pcm) * 2)}
		block.pin.Pin(&block.pcm[0])
		block.pin.Pin(&block.header)
		if err := block.call(port.api.prepare, port.handle); err != nil {
			block.pin.Unpin()
			return err
		}

		block.prepared = true
		if err := block.call(port.api.queue, port.handle); err != nil {
			return err
		}
	}

	if input {
		return mm(winmm.NewProc("waveInStart"), port.handle)
	}

	return nil
}

func (port *wavePort) pump(stream *Stream) error {
	for range port.blocks {
		block := &port.blocks[port.next]
		if atomic.LoadUint32(&block.header.flags)&1 == 0 {
			break
		}

		if port.input {
			for frame := range min(int(block.header.recorded)/4, len(block.pcm)/2) {
				stream.Capture(mixing.StereoFrame{volume.Volume(block.pcm[frame*2]) / 32768, volume.Volume(block.pcm[frame*2+1]) / 32768})
			}

			block.header.recorded = 0
		} else {
			for frame := range len(block.pcm) / 2 {
				pair := stream.Render()
				for channel, sample := range pair {
					block.pcm[frame*2+channel] = int16(max(-32768, min(32767, sample*32768)))
				}
			}
		}

		if err := block.call(port.api.queue, port.handle); err != nil {
			return err
		}

		port.next = (port.next + 1) % len(port.blocks)
	}

	return nil
}

var retainedBuffers sync.Map

func (port *wavePort) close() error {
	if port.handle == 0 {
		return nil
	}

	err := mm(port.api.reset, port.handle)
	for index := range port.blocks {
		block := &port.blocks[index]
		if !block.prepared {
			continue
		}

		if release := block.call(port.api.unprepare, port.handle); release != nil {
			retainedBuffers.Store(block, true)
			err = errors.Join(err, release)
		} else {
			block.pin.Unpin()
		}
	}

	return errors.Join(err, mm(port.api.close, port.handle))
}

type wavePair struct {
	capture, send wavePort
	stop, done    chan struct{}
	once          sync.Once
	err           error
}

func (winPorts) OpenAudio(route AudioRoute, stream *Stream) (io.Closer, error) {
	pair := &wavePair{stop: make(chan struct{}), done: make(chan struct{})}
	if err := pair.capture.open(route.Return, route.Rate, true); err != nil {
		return nil, errors.Join(err, pair.capture.close())
	}

	if route.Send != "" {
		if err := pair.send.open(route.Send, route.Rate, false); err != nil {
			return nil, errors.Join(err, pair.capture.close(), pair.send.close())
		}
	}

	go func() {
		defer close(pair.done)
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-pair.stop:
				return
			case <-ticker.C:
				if err := pair.capture.pump(stream); err != nil {
					stream.Fail(err)
					return
				}

				if pair.send.handle != 0 {
					if err := pair.send.pump(stream); err != nil {
						stream.Fail(err)
						return
					}
				}
			}
		}
	}()
	return pair, nil
}

func (pair *wavePair) Close() error {
	pair.once.Do(func() {
		close(pair.stop)
		<-pair.done
		pair.err = errors.Join(pair.send.close(), pair.capture.close())
	})
	return pair.err
}
