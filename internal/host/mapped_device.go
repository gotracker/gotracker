package host

import (
	"errors"
	"io"
	"math"

	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/plugin"
)

type mappedDevice struct {
	clock  *plugin.Transport
	jack   io.Closer
	audio  *audioReturn
	remote *remoteControl
	plugin.Processor
	controls map[int]byte
}

func (device *mappedDevice) Close() error {
	err := device.Processor.(io.Closer).Close()
	if device.audio != nil {
		err = errors.Join(err, device.audio.close())
	}

	if device.remote != nil {
		err = errors.Join(err, device.remote.Close())
	}

	if device.jack != nil {
		err = errors.Join(err, device.jack.Close())
	}

	return err
}

func (device *mappedDevice) SetTransport(pos plugin.Transport) {
	if clock := device.clock; clock != nil && clock.Frame == pos.Frame {
		pos.PPQ, pos.Bar = clock.PPQ, clock.Bar
	}

	if device.audio != nil {
		device.audio.transport(pos)
	}

	device.Processor.(plugin.TransportReceiver).SetTransport(pos)
}

func (device *mappedDevice) Process(input, output []mixing.StereoFrame, ctx plugin.Context) {
	if device.audio == nil {
		device.Processor.Process(input, output, ctx)
		return
	}

	device.Processor.Process(input, nil, ctx)
	device.audio.process(input, output, ctx.Rate)
}

func (device *mappedDevice) PendingFrames() int {
	if device.audio != nil {
		return device.audio.pending
	}

	return device.Processor.PendingFrames()
}

func (device *mappedDevice) LatencyFrames() int {
	if device.audio != nil {
		return device.audio.latency()
	}

	return 0
}

func (device *mappedDevice) SendEvent(event plugin.MIDIEvent) {
	device.Processor.(plugin.EventTarget).SendEvent(event)
}

func (device *mappedDevice) SendMIDI(msg [3]byte) {
	device.SendEvent(plugin.MIDIEvent{Short: msg})
}

func (device *mappedDevice) SendSysEx(data []byte) {
	device.SendEvent(plugin.MIDIEvent{SysEx: data})
}

func (device *mappedDevice) HasOutput() bool {
	return device.audio != nil
}

func (device *mappedDevice) Bypassed() bool {
	if device.audio != nil && device.audio.failed.Load() != nil {
		return true
	}

	return device.Processor.(interface{ Bypassed() bool }).Bypassed()
}

func (device *mappedDevice) SetParameter(index int, value float32) bool {
	return device.SetMIDIParameter(index, value, nil)
}

func (device *mappedDevice) SetMIDIParameter(index int, value float32, variable func(byte) byte) bool {
	if device.remote != nil {
		if _, ok := device.remote.mappings[index]; ok {
			return device.remote.set(index, value)
		}
	}

	if cc, ok := device.controls[index]; ok {
		device.SendMIDI([3]byte{0xb0, cc, byte(math.Round(float64(min(max(value, 0), 1)) * 127))})
		return true
	}

	return device.Processor.(interface {
		SetMIDIParameter(int, float32, func(byte) byte) bool
	}).SetMIDIParameter(index, value, variable)
}
