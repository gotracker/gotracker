//go:build windows && amd64 && jack

package host

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/gotracker/gotracker/internal/vst"
	"github.com/gotracker/playback/plugin"
	"golang.org/x/sys/windows"
)

type nativeJACK struct {
	module     windows.Handle
	api        map[string]uintptr
	handle, id uintptr
	local      [6]uintptr
	client     *jackClient
	stop, done chan struct{}
}

var jackClients sync.Map
var nextJack atomic.Uintptr
var jackProcess = windows.NewCallback(processJack)
var jackShutdown = windows.NewCallback(func(id uintptr) uintptr {
	if item, found := jackClients.Load(id); found {
		item.(*nativeJACK).client.disconnect()
	}

	return 0
})

func init() { loadJACK = loadNativeJACK }

func (driver *nativeJACK) call(name string, args ...uintptr) uintptr {
	result, _, _ := syscall.SyscallN(driver.api[name], args...)
	return result
}

func jackPointer[Value any](address uintptr) *Value { return *(**Value)(unsafe.Pointer(&address)) }

func loadNativeJACK(config JACKConfig) (jackDriver, error) {
	module, err := vst.LoadVerifiedDLL(config.Library, config.SHA256)
	if err != nil {
		return nil, err
	}

	driver := &nativeJACK{module: module, api: map[string]uintptr{}, id: nextJack.Add(1)}
	for _, name := range []string{"client_open", "client_close", "activate", "deactivate", "get_sample_rate", "get_ports", "free", "set_process_callback", "on_shutdown", "port_register", "port_name", "port_get_buffer", "port_connected_to", "connect", "midi_clear_buffer", "midi_event_write", "midi_get_event_count", "midi_event_get"} {
		proc, err := windows.GetProcAddress(module, "jack_"+name)
		if err != nil {
			return nil, errors.Join(err, driver.Close())
		}

		driver.api[name] = proc
	}

	name, _ := windows.BytePtrFromString("GoTracker")
	var status uint32
	driver.handle = driver.call("client_open", uintptr(unsafe.Pointer(name)), 1, uintptr(unsafe.Pointer(&status)))
	runtime.KeepAlive(name)
	if driver.handle == 0 {
		return nil, errors.Join(fmt.Errorf("JACK server unavailable: status %#x", status), driver.Close())
	}

	return driver, nil
}

func (driver *nativeJACK) rate() int { return int(driver.call("get_sample_rate", driver.handle)) }
func (driver *nativeJACK) ports() []string {
	list := driver.call("get_ports", driver.handle, 0, 0, 0)
	if list == 0 {
		return nil
	}

	defer driver.call("free", list)
	var names []string
	for index := range 65536 {
		ptr := *jackPointer[uintptr](list + uintptr(index)*8)
		if ptr == 0 {
			break
		}

		names = append(names, windows.BytePtrToString(jackPointer[byte](ptr)))
	}

	return names
}

func (driver *nativeJACK) start(client *jackClient, route Route) error {
	driver.client = client
	jackClients.Store(driver.id, driver)
	if driver.call("set_process_callback", driver.handle, jackProcess, driver.id) != 0 {
		return errors.New("cannot register JACK callback")
	}

	driver.call("on_shutdown", driver.handle, jackShutdown, driver.id)
	config := route.JACK
	peers := [6]string{config.Return[0], config.Return[1], config.Send[0], config.Send[1], route.Input, route.Output}
	if route.Audio == nil {
		clear(peers[:4])
	} else if route.Audio.Send == "" {
		clear(peers[2:4])
	}

	for index, peer := range peers {
		if peer == "" {
			continue
		}

		name, _ := windows.BytePtrFromString(fmt.Sprintf("route_%d", index))
		typeName := "32 bit float mono audio"
		if index >= jackAudioPorts {
			typeName = "8 bit raw midi"
		}

		kind, _ := windows.BytePtrFromString(typeName)
		flags := uintptr(1)
		if index == 2 || index == 3 || index == 5 {
			flags = 2
		}

		driver.local[index] = driver.call("port_register", driver.handle, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(kind)), flags, 0)
		runtime.KeepAlive(name)
		runtime.KeepAlive(kind)
		if driver.local[index] == 0 {
			return fmt.Errorf("cannot register JACK port %q",
				peer)
		}
	}

	if driver.call("activate", driver.handle) != 0 {
		return errors.New("cannot activate JACK client")
	}

	for index, peer := range peers {
		if peer == "" {
			continue
		}

		name, err := windows.BytePtrFromString(peer)
		if err != nil {
			return err
		}

		source, dest := uintptr(unsafe.Pointer(name)), driver.call("port_name", driver.local[index])
		if index == 2 || index == 3 || index == 5 {
			source, dest = dest, source
		}

		result := driver.call("connect", driver.handle, source, dest)
		runtime.KeepAlive(name)
		if result != 0 {
			return fmt.Errorf("cannot connect JACK port %q: %d",
				peer,
				result)
		}
	}

	driver.stop, driver.done = make(chan struct{}), make(chan struct{})
	go driver.monitor(peers)
	return nil
}

func (driver *nativeJACK) monitor(peers [6]string) {
	defer close(driver.done)
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-driver.stop:
			return
		case <-ticker.C:
			if driver.client.lost.Load() {
				return
			}

			if driver.rate() != driver.client.rate {
				driver.client.disconnect()
				return
			}

			for index, peer := range peers {
				if peer == "" {
					continue
				}

				name, _ := windows.BytePtrFromString(peer)
				connected := driver.call("port_connected_to", driver.local[index], uintptr(unsafe.Pointer(name)))
				runtime.KeepAlive(name)
				if connected == 0 {
					driver.client.portFailed(index)
					if driver.client.lost.Load() {
						return
					}
				}
			}
		}
	}
}

func processJack(frames, id uintptr) uintptr {
	item, found := jackClients.Load(id)
	if !found {
		return 1
	}

	driver := item.(*nativeJACK)
	client := driver.client
	if frames == 0 || frames > 1<<20 {
		client.disconnect()
		return 0
	}

	start := time.Now().Add(-time.Duration(frames) * time.Second / time.Duration(client.rate))
	var buffers [6]uintptr
	var audio [jackAudioPorts][]float32
	for index, port := range driver.local {
		if port == 0 {
			continue
		}

		buffers[index] = driver.call("port_get_buffer", port, frames)
		if buffers[index] == 0 {
			client.portFailed(index)
			continue
		}

		if index < jackAudioPorts {
			audio[index] = unsafe.Slice(jackPointer[float32](buffers[index]), frames)
		}
	}

	if output := buffers[5]; output != 0 {
		driver.call("midi_clear_buffer", output)
	}

	if client.lost.Load() {
		clear(audio[2])
		clear(audio[3])
		return 0
	}

	if input := buffers[4]; input != 0 && client.input != nil {
		for index := range min(driver.call("midi_get_event_count", input), jackEventLimit) {
			var event struct {
				Offset     uint32
				Size, Data uintptr
			}

			if driver.call("midi_event_get", uintptr(unsafe.Pointer(&event)), input, index) != 0 || event.Size == 0 || event.Size > 65536 || event.Data == 0 {
				continue
			}

			data := unsafe.Slice(jackPointer[byte](event.Data), event.Size)
			msg := plugin.MIDIEvent{Offset: int(event.Offset)}
			if data[0] == 0xf0 {
				msg.SysEx = data
			} else {
				copy(msg.Short[:], data)
			}

			client.input(msg, start.Add(time.Duration(event.Offset)*time.Second/time.Duration(client.rate)))
		}
	}

	var write func(int, plugin.MIDIEvent) bool
	if output := buffers[5]; output != 0 {
		write = func(offset int, event plugin.MIDIEvent) bool {
			data := event.SysEx
			if len(data) == 0 {
				data = event.Short[:]
				switch data[0] {
				case 0xf1, 0xf3:
					data = data[:2]
				case 0xf2:
				default:
					if data[0] >= 0xf0 {
						data = data[:1]
					} else if data[0]&0xe0 == 0xc0 {
						data = data[:2]
					}
				}
			}

			result := driver.call("midi_event_write", output, uintptr(offset), uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)))
			runtime.KeepAlive(data)
			return result == 0
		}
	}

	client.cycle(start, int(frames), [2][]float32(audio[:2]), [2][]float32(audio[2:]), write)
	return 0
}

func (driver *nativeJACK) Close() error {
	if driver.stop != nil {
		close(driver.stop)
		<-driver.done
		driver.stop = nil
	}

	if driver.handle != 0 {
		if driver.client != nil {
			driver.call("deactivate", driver.handle)
		}

		if driver.call("client_close", driver.handle) != 0 {
			return errors.New("JACK client close failed")
		}

		jackClients.Delete(driver.id)
		driver.handle = 0
	}

	if driver.module != 0 {
		if err := windows.FreeLibrary(driver.module); err != nil {
			return err
		}

		driver.module = 0
	}

	return nil
}
