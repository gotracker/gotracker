//go:build windows && amd64 && vst2

package vst

import (
	"errors"
	"runtime"

	"golang.org/x/sys/windows"
)

func init() { probe = probeWindows }

var probeCallback = windows.NewCallback(func(instance, opcode, index, value, ptr, option uintptr) uintptr {
	switch opcode {
	case 1:
		return 2400
	case 16:
		return 44100
	case 17:
		return 1024
	}

	return 0
})

func probeWindows(candidate Candidate) (Metadata, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	handle, instance, err := load(candidate.Path, candidate.SHA256, probeCallback)
	if err != nil {
		return Metadata{}, err
	}

	defer windows.FreeLibrary(handle)
	instance.dispatch(0, 0, 0, 0, 0)
	defer instance.dispatch(1, 0, 0, 0, 0)
	result := Metadata{
		Candidate:  candidate,
		ID:         instance.ID,
		Inputs:     instance.Inputs,
		Outputs:    instance.Outputs,
		Parameters: instance.Parameters,
		Editor:     instance.Flags&1 != 0,
		Instrument: instance.Flags&256 != 0,
	}

	if instance.dispatch(35, 0, 0, 0, 0) == 10 {
		result.Children = make(map[uint32]string)
		for range 4096 {
			name := new([256]byte)
			var pin runtime.Pinner
			pin.Pin(name)
			child := uint32(instance.dispatch(70, 0, 0, address(name), 0))
			pin.Unpin()
			if child == 0 {
				return result, nil
			}

			if _, exists := result.Children[child]; exists {
				return Metadata{}, errors.New("duplicate VST shell child")
			}

			result.Children[child] = windows.ByteSliceToString(name[:])
		}

		return Metadata{}, errors.New("unbounded VST shell inventory")
	}

	return result, nil
}
