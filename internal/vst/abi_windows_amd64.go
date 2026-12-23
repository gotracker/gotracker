//go:build windows && amd64 && vst2

package vst

import (
	"errors"
	"fmt"
	"math"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type effect struct {
	Magic                                        int32
	Dispatch, Process, Set, Get                  uintptr
	Programs, Parameters, Inputs, Outputs, Flags int32
	Reserved                                     [2]uintptr
	Delay, RealQualities, OffQualities           int32
	Ratio                                        float32
	Object, User                                 uintptr
	ID, Version                                  uint32
	Replacing, DoubleReplacing                   uintptr
	Future                                       [56]byte
}

func address[Value any](ptr *Value) uintptr {
	return uintptr(unsafe.Pointer(ptr))
}

func native[Value any](address uintptr) *Value {
	return *(**Value)(unsafe.Pointer(&address))
}

func (instance *effect) dispatch(opcode, index int32, value, ptr uintptr, option float32) uintptr {
	result, _, _ := syscall.SyscallN(instance.Dispatch,
		address(instance),
		uintptr(opcode),
		uintptr(index),
		value,
		ptr,
		uintptr(math.Float32bits(option)))

	return result
}

func (instance *effect) set(index int, value float32) {
	syscall.SyscallN(instance.Set,
		address(instance),
		uintptr(index),
		uintptr(math.Float32bits(value)))
}

func (instance *effect) get(index int) float32 {
	_, result, _ := syscall.SyscallN(instance.Get, address(instance), uintptr(index))

	return math.Float32frombits(uint32(result))
}

func load(path, fingerprint string, callback uintptr) (windows.Handle, *effect, error) {
	handle, err := LoadVerifiedDLL(path, fingerprint)
	if err != nil {
		return 0, nil, err
	}

	entry, err := windows.GetProcAddress(handle, "VSTPluginMain")
	if err != nil {
		entry, err = windows.GetProcAddress(handle, "main")
	}

	if err != nil {
		windows.FreeLibrary(handle)
		return 0, nil, fmt.Errorf("missing VST2 entry: %w",
			err)
	}

	result, _, _ := syscall.SyscallN(entry, callback)
	instance := native[effect](result)
	if instance == nil || instance.Magic != 0x56737450 || instance.Dispatch == 0 {
		windows.FreeLibrary(handle)
		return 0, nil, errors.New("invalid VST2 effect")
	}

	return handle, instance, nil
}
