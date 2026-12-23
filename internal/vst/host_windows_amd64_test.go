//go:build windows && amd64 && vst2

package vst

import (
	"bytes"
	"io"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/gotracker/playback/filter"
	"github.com/gotracker/playback/mixing"
	"github.com/gotracker/playback/plugin"
	"golang.org/x/sys/windows"
)

type eventSink struct {
	plugin.Target
	events []plugin.MIDIEvent
}

func (sink *eventSink) SendEvent(event plugin.MIDIEvent) {
	sink.events = append(sink.events, event)
}

func TestNativeEditorLifecycle(t *testing.T) {
	if os.Getenv("GOTRACKER_TEST_EDITOR") != "1" {
		t.Skip("set GOTRACKER_TEST_EDITOR=1 to exercise native windows")
	}

	file, err := inspect(buildFixture(t, "/DINSTRUMENT"))
	if err != nil {
		t.Fatal(err)
	}

	approval := Approval{
		Path:   file.Path,
		SHA256: file.SHA256,
		ID:     0x47544658,
		Editor: true,
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	for entry := range 2 {
		opened, err := openWindows(approval, 48000, false)
		if err != nil {
			t.Fatal(err)
		}

		host := opened.(*instance)
		defer host.Close()

		view := host.editor
		thread, _, _ := user32.NewProc("GetWindowThreadProcessId").Call(view.window, 0)
		if thread == 0 || uint32(thread) == windows.GetCurrentThreadId() {
			t.Fatal("editor is not on its own thread", thread)
		}

		getRect := user32.NewProc("GetClientRect")
		deadline := time.Now().Add(2 * time.Second)
		for {
			var bounds [4]int32
			ok, _, err := getRect.Call(view.window, uintptr(unsafe.Pointer(&bounds)))
			if ok == 0 || time.Now().After(deadline) {
				t.Fatal("editor resize", bounds, err)
			}

			if bounds[2] == 320 && bounds[3] == 240 {
				break
			}

			runtime.Gosched()
		}

		host.SetTransport(plugin.Transport{
			Tempo:   125,
			Playing: true,
			Rate:    48000,
		})
		host.Events([][3]byte{{0x90, 60, 100}})

		output := [][]float32{make([]float32, 32)}
		for _, gain := range []float32{.125, .75} {
			if err := host.SetParameter(0, gain); err != nil {
				t.Fatal(err)
			}

			if err := host.ProcessMIDI(nil, output, 32, 48000, nil); err != nil || output[0][0] != gain {
				t.Fatal("automation while editor open", output, err)
			}
		}

		if entry == 0 {
			user32.NewProc("PostMessageW").Call(view.window, 0x10, 0, 0)
			select {
			case <-view.done:
			case <-time.After(2 * time.Second):
				t.Fatal("window close message not handled")
			}
		}

		if err := host.Close(); err != nil {
			t.Fatal(err)
		}

		if _, found := editors.Load(view.window); found || host.editor != nil || host.fx != nil {
			t.Fatal("editor outlived plugin", entry)
		}
	}
}

func TestNativeInstrument(t *testing.T) {
	file, err := inspect(buildFixture(t, "/DINSTRUMENT"))
	if err != nil {
		t.Fatal(err)
	}

	approval := Approval{
		Path:   file.Path,
		SHA256: file.SHA256,
		ID:     0x47544658,
	}
	instrument, err := Open(approval, nil, &filter.SlotMix{}, 48000, false)
	if err != nil {
		t.Fatal(err)
	}

	adapter := instrument.(*processor)
	defer adapter.Close()

	if os.Getenv("GOTRACKER_TEST_EDITOR") == "1" {
		for _, open := range []bool{true, false, true} {
			if !adapter.SetEditor(open) {
				t.Fatal("editor transition", open)
			}
		}
	}

	adapter.SetTransport(plugin.Transport{
		Tempo:   125,
		Playing: true,
		Rate:    48000,
	})

	block := make([]mixing.StereoFrame, 32)
	for index, status := range []byte{0x90, 0x80} {
		adapter.SendMIDI([3]byte{status, 60, 100})
		adapter.Process(block, block, plugin.Context{Rate: 48000})
		if (block[0][0] != 0) != (index == 0) || adapter.PendingFrames() != 32 {
			t.Fatal(block[0], adapter.PendingFrames())
		}
	}

	adapter.Process(block, block, plugin.Context{Rate: 48000})
	if adapter.PendingFrames() != 0 {
		t.Fatal("tail never drained")
	}

	for _, held := range []bool{true, false} {
		adapter.SendMIDI([3]byte{0x90, 60, 100})
		if held {
			adapter.Process(block, block, plugin.Context{Rate: 48000})
			if block[0][0] == 0 {
				t.Fatal("note did not start before seek")
			}
		}

		adapter.SetTransport(plugin.Transport{Transition: plugin.Seek, Playing: true, Rate: 48000, Tempo: 125})
		clear(block)
		adapter.Process(block, block, plugin.Context{Rate: 48000})
		for _, frame := range block {
			if frame != (mixing.StereoFrame{}) {
				t.Errorf("note survived seek to silent row (held=%t): %v",
					held,
					frame)
				break
			}
		}

		adapter.SendMIDI([3]byte{0x80, 60, 0})
		adapter.Process(block, block, plugin.Context{Rate: 48000})
	}

	adapter.SendMIDI([3]byte{0x90, 60, 100})
	adapter.SetTransport(plugin.Transport{Transition: plugin.Pause, Rate: 48000})
	destination := [3]byte{0x90, 65, 100}
	adapter.SendMIDI(destination)
	adapter.SetTransport(plugin.Transport{Transition: plugin.Seek, Playing: true, Rate: 48000, Tempo: 125})
	sink := &eventSink{}
	adapter.Process(block, block, plugin.Context{Rate: 48000, Target: sink})
	if block[0][0] == 0 || len(sink.events) != 1 || sink.events[0].Short != destination {
		t.Fatal("expected only the destination note after seek", block[0], sink.events)
	}
}

func TestNativeShellAndProxy(t *testing.T) {
	shell, err := inspect(buildFixture(t, "/DSHELL"))
	if err != nil {
		t.Fatal(err)
	}

	meta, err := ProbeWorker(shell.Path, shell.SHA256)
	if err != nil || meta.Children[17] != "A" {
		t.Fatal(meta, err)
	}

	child, err := Open(Approval{
		Path:   shell.Path,
		SHA256: shell.SHA256,
		ID:     17,
		Shell:  17,
	}, nil, &filter.SlotMix{}, 48000, false)
	if err != nil {
		t.Fatal(err)
	}

	if child.(*processor).SetEditor(true) {
		t.Fatal("editorless child")
	}

	child.(io.Closer).Close()

	file, err := inspect(buildFixture(t, "/DPROXY"))
	if err != nil {
		t.Fatal(err)
	}

	approval := Approval{
		Path:   file.Path,
		SHA256: file.SHA256,
		ID:     0x47544658,
		Proxy:  true,
	}

	saved := &filter.SavedPlugin{
		Program: -1,
		Data:    []byte("fEvNbad"),
	}
	copy(saved.Type[:], "PtsV")
	copy(saved.Unique[:], "XFTG")

	if _, err := Open(approval, saved, &filter.SlotMix{}, 48000, false); err == nil {
		t.Fatal("incompatible proxy state")
	}

	saved.Data = []byte{'f', 'E', 'v', 'N', 0, 0, 0, 63}
	proxy, err := Open(approval, saved, &filter.SlotMix{}, 48000, false)
	if err != nil {
		t.Fatal(err)
	}

	adapter := proxy.(*processor)
	adapter.SetTransport(plugin.Transport{
		Tempo:   125,
		Playing: true,
		Rate:    48000,
	})
	adapter.SendMIDI([3]byte{0x90, 60, 127})
	adapter.SetParameter(0, .25)

	sink := &eventSink{}
	input, output := []mixing.StereoFrame{{1, 1}}, make([]mixing.StereoFrame, 1)
	adapter.Process(input, output, plugin.Context{Target: sink, Rate: 48000})
	if len(sink.events) != 1 || output[0][0] != .25 {
		t.Fatal(output, sink.events)
	}

	adapter.Process(input, output, plugin.Context{Target: sink, Rate: 48000})
	if !adapter.Bypassed() || output[0] != input[0] {
		t.Fatal("disconnected proxy did not bypass")
	}

	if err := adapter.Close(); err != nil {
		t.Fatal(err)
	}

	if err := os.Remove(file.Path); err != nil {
		t.Fatal(err)
	}

	if _, err := Open(approval, saved, &filter.SlotMix{}, 48000, false); err == nil {
		t.Fatal("missing proxy")
	}
}

func TestNativeEffect(t *testing.T) {
	file, err := inspect(buildFixture(t))
	if err != nil {
		t.Fatal(err)
	}

	approval := Approval{
		Path:    file.Path,
		SHA256:  file.SHA256,
		ID:      0x47544658,
		Offline: true,
	}

	saved := &filter.SavedPlugin{
		Program: -1,
		Data:    []byte{'f', 'E', 'v', 'N', 0, 0, 0, 63},
	}
	copy(saved.Type[:], "PtsV")
	copy(saved.Unique[:], "XFTG")

	processor, err := Open(approval, saved, &filter.SlotMix{}, 44100, true)
	if err != nil {
		t.Fatal(err)
	}
	defer processor.(io.Closer).Close()

	sink := &eventSink{}
	for index, size := range []int{128, 2048} {
		input, output := make([]mixing.StereoFrame, size), make([]mixing.StereoFrame, size)
		input[0] = mixing.StereoFrame{1, 1}
		if index == 1 && !processor.SetParameter(0, 0.25) {
			t.Fatal("parameter")
		}

		processor.(plugin.TransportReceiver).SetTransport(plugin.Transport{
			Tempo:   125,
			Playing: true,
			Rate:    48000,
		})
		processor.(plugin.EventTarget).SendEvent(plugin.MIDIEvent{
			Offset: 4,
			Short:  [3]byte{0x90, 60, 127},
		})
		processor.(plugin.EventTarget).SendEvent(plugin.MIDIEvent{
			Offset: 8,
			SysEx:  []byte{0xf0, 1, 0xf7},
		})

		processor.Process(input, output, plugin.Context{Target: sink, Rate: 48000})
		if output[0][0] != []mixing.StereoFrame{{.5, .5}, {.25, .25}}[index][0] || output[0][1] != output[0][0] {
			t.Fatal(output[0])
		}
	}

	if len(sink.events) != 4 || sink.events[0].Offset != 4 || sink.events[1].Offset != 8 ||
		!bytes.Equal(sink.events[1].SysEx, []byte{0xf0, 1, 0xf7}) {
		t.Fatal(sink.events)
	}

	approval.ID++
	if _, err := Open(approval, saved, &filter.SlotMix{}, 48000, false); err == nil {
		t.Fatal("wrong ID approved")
	}
}
