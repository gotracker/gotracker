//go:build windows && amd64 && vst2

package vst

import (
	"runtime"
	"unsafe"

	"github.com/gotracker/playback/plugin"
)

type eventHeader struct {
	Kind, Size, Offset, Flags int32
}

type midiEvent struct {
	eventHeader
	Length, Skip int32
	Data         [4]byte
	Tail         [4]byte
}

type sysexEvent struct {
	eventHeader
	Length                  int32
	Reserved, Data, Padding uintptr
}

func (host *instance) releaseNotes(frames int, pin *runtime.Pinner) {
	events := make([]plugin.MIDIEvent, 0, 16*3)
	for channel := range byte(16) {
		for _, control := range []byte{64, 123, 120} {
			events = append(events, plugin.MIDIEvent{Short: [3]byte{0xb0 | channel, control, 0}})
		}
	}

	host.deliver(events, frames, pin)
}

func (host *instance) deliver(events []plugin.MIDIEvent, frames int, pin *runtime.Pinner) {
	list := make([]uintptr, 2, len(events)+2)
	for _, event := range events {
		if event.Offset < 0 || event.Offset >= frames {
			continue
		}

		if len(event.SysEx) > 0 {
			pin.Pin(&event.SysEx[0])
			msg := &sysexEvent{
				eventHeader: eventHeader{
					Kind:   6,
					Size:   int32(unsafe.Sizeof(sysexEvent{})),
					Offset: int32(event.Offset),
				},
				Length: int32(len(event.SysEx)),
				Data:   address(&event.SysEx[0]),
			}

			pin.Pin(msg)

			list = append(list, address(msg))
		} else {
			msg := &midiEvent{
				eventHeader: eventHeader{
					Kind:   1,
					Size:   int32(unsafe.Sizeof(midiEvent{})),
					Offset: int32(event.Offset),
				},
			}

			copy(msg.Data[:], event.Short[:])
			pin.Pin(msg)

			list = append(list, address(msg))
		}
	}

	list[0] = uintptr(len(list) - 2)
	pin.Pin(&list[0])

	host.fx.dispatch(25, 0, 0, address(&list[0]), 0)
}

func readEvents(ptr uintptr, frames int, send func(plugin.MIDIEvent)) {
	count := *native[int32](ptr)
	if count <= 0 || count > 65536 {
		return
	}

	for _, item := range unsafe.Slice(native[uintptr](ptr+16), count) {
		header := native[eventHeader](item)
		if header == nil || header.Offset < 0 || int(header.Offset) >= frames {
			continue
		}

		event := plugin.MIDIEvent{Offset: int(header.Offset)}
		switch header.Kind {
		case 1:
			if header.Size < 28 {
				continue
			}

			copy(event.Short[:], native[midiEvent](item).Data[:])

		case 6:
			if header.Size < 40 {
				continue
			}

			msg := native[sysexEvent](item)
			if msg.Length < 2 || msg.Length > 1<<24 || msg.Data == 0 {
				continue
			}

			event.SysEx = append([]byte(nil), unsafe.Slice(native[byte](msg.Data), msg.Length)...)

		default:
			continue
		}

		send(event)
	}
}
