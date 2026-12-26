//go:build windows && amd64 && jack

package host

import (
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/sys/windows"
)

func TestNativeJACKMonitorAfterAudioLoss(t *testing.T) {
	for name, lossAt := range map[string]int{"simultaneous": 1, "later": 2} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				const rate = 48000
				var midiChecks int
				driver := &nativeJACK{
					client: &jackClient{rate: rate},
					local:  [6]uintptr{0: 1, 5: 2},
					stop:   make(chan struct{}),
					done:   make(chan struct{}),
					api: map[string]uintptr{
						"get_sample_rate": windows.NewCallback(func(uintptr) uintptr { return rate }),
						"port_connected_to": windows.NewCallback(func(port, peer uintptr) uintptr {
							if port == 2 {
								midiChecks++
								if midiChecks < lossAt {
									return 1
								}
							}

							return 0
						}),
					},
				}
				go driver.monitor([6]string{0: "audio:out", 5: "midi:in"})
				defer driver.Close()

				for scan := 1; scan <= lossAt; scan++ {
					time.Sleep(250 * time.Millisecond)
					synctest.Wait()
					if !driver.client.stopped.Load() || midiChecks != scan || driver.client.lost.Load() != (scan == lossAt) {
						t.Fatalf("scan %d: MIDI checks=%d stopped=%t lost=%t",
							scan,
							midiChecks,
							driver.client.stopped.Load(),
							driver.client.lost.Load())
					}
				}
			})
		})
	}
}

func TestNativeJACKCloseRetry(t *testing.T) {
	module, err := windows.LoadLibraryEx("kernel32.dll", 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		t.Fatal(err)
	}

	const handle = 42
	var attempts int
	driver := &nativeJACK{
		module: module,
		handle: handle,
		id:     nextJack.Add(1),
		client: &jackClient{},
		api: map[string]uintptr{
			"deactivate": windows.NewCallback(func(uintptr) uintptr { return 0 }),
			"client_close": windows.NewCallback(func(client uintptr) uintptr {
				attempts++
				if attempts == 1 || client != handle {
					return 1
				}

				return 0
			}),
		},
	}
	jackClients.Store(driver.id, driver)
	defer func() {
		jackClients.Delete(driver.id)
		if driver.module != 0 {
			windows.FreeLibrary(driver.module)
		}
	}()

	if err := driver.Close(); err == nil {
		t.Fatal("ignored failed JACK client close")
	}

	if registered, _ := jackClients.Load(driver.id); registered != driver || driver.handle != handle || driver.module != module {
		t.Fatal("failed close discarded the JACK client or its library")
	}

	for range 2 {
		if err := driver.Close(); err != nil {
			t.Fatal(err)
		}
	}

	if _, registered := jackClients.Load(driver.id); registered || driver.handle != 0 || driver.module != 0 || attempts != 2 {
		t.Fatal("retry did not close the JACK client exactly once")
	}
}
