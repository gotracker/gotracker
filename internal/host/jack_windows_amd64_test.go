//go:build windows && amd64 && jack

package host

import (
	"testing"

	"golang.org/x/sys/windows"
)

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
