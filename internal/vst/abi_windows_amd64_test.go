//go:build windows && amd64 && vst2

package vst

import (
	"debug/pe"
	"encoding/binary"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func buildFixture(t *testing.T, options ...string) string {
	t.Helper()

	compiler := os.Getenv("GOTRACKER_TEST_CL")
	if compiler == "" {
		t.Skip("set GOTRACKER_TEST_CL to the x64 MSVC compiler to test the local fixture")
	}

	path := filepath.Join(t.TempDir(), "fixture.dll")
	source, err := filepath.Abs("testdata/fixture.c")
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(compiler, append(options,
		"/nologo", "/LD", "/GS-", "/O1", source,
		"/link", "/NOENTRY", "/NODEFAULTLIB", "/OUT:"+path)...)
	cmd.Dir = filepath.Dir(path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s",
			err,
			output)
	}

	return path
}

func TestWrongArchitecture(t *testing.T) {
	path := buildFixture(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	header := binary.LittleEndian.Uint32(data[0x3c:])
	binary.LittleEndian.PutUint16(data[header+4:], pe.IMAGE_FILE_MACHINE_ARM64)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}

	file, err := inspect(path)
	if err != nil || !strings.Contains(file.Problem, "matching bridge") {
		t.Fatal(file, err)
	}

	if _, err := LoadVerifiedDLL(file.Path, file.SHA256); err == nil || !strings.Contains(err.Error(), "unsupported DLL machine") {
		t.Fatal(err)
	}
}

func TestWindowsABI(t *testing.T) {
	path := buildFixture(t)
	list, err := Scan([]string{filepath.Dir(path)})
	if err != nil || len(list) != 1 {
		t.Fatal(err, list)
	}

	metadata, err := ProbeWorker(list[0].Path, list[0].SHA256)
	if err != nil || metadata.ID != 0x47544658 || metadata.Parameters != 1 {
		t.Fatal(metadata, err)
	}

	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	thread := windows.GetCurrentThreadId()

	var pin runtime.Pinner
	defer pin.Unpin()

	buffer := new([16]byte)
	pin.Pin(buffer)

	callback := windows.NewCallback(func(instance, opcode, index, value, ptr, option uintptr) uintptr {
		runtime.GC()
		if windows.GetCurrentThreadId() != thread || opcode != 1234 || index != 42 ||
			value != 55 || ptr != address(buffer) || math.Float32frombits(uint32(option)) != 0.625 {
			return 0
		}

		buffer[0] = 33
		return 71
	})

	handle, instance, err := load(list[0].Path, list[0].SHA256, callback)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.FreeLibrary(handle)

	if instance.dispatch(1000, 0, 0, 0, 0) != unsafe.Sizeof(*instance) ||
		unsafe.Offsetof(instance.Replacing) != 120 || instance.ID != 0x47544658 || instance.Replacing == 0 {
		t.Fatalf("unexpected native layout: %+v",
			instance)
	}

	instance.set(0, 0.375)
	if instance.get(0) != 0.375 || instance.dispatch(1001, 42, 55, address(buffer), 0.625) != 71 || buffer[0] != 33 {
		t.Fatal("Windows VST2 call or callback convention mismatch")
	}
}
