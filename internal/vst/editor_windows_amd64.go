//go:build windows && amd64 && vst2

package vst

import (
	"errors"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	createWindow     = user32.NewProc("CreateWindowExW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	showWindow       = user32.NewProc("ShowWindow")
	setWindowPos     = user32.NewProc("SetWindowPos")
	peekMessage      = user32.NewProc("PeekMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
	setWindowLong    = user32.NewProc("SetWindowLongPtrW")
	callWindowProc   = user32.NewProc("CallWindowProcW")
	windowProc       = windows.NewCallback(editorProc)
	editors          sync.Map
)

type editor struct {
	window, previous uintptr
	stop             chan struct{}
	done             chan struct{}
	closing          bool
}

func editorProc(window, message, wparam, lparam uintptr) uintptr {
	item, found := editors.Load(window)
	if !found {
		return 0
	}

	view := item.(*editor)
	if message == 0x10 {
		view.closing = true
		return 0
	}

	result, _, _ := callWindowProc.Call(view.previous, window, message, wparam, lparam)

	return result
}

func (view *editor) size(width, height int) {
	if width < 1 || width > 16384 || height < 1 || height > 16384 {
		return
	}

	rect := [4]int32{0, 0, int32(width), int32(height)}
	user32.NewProc("AdjustWindowRect").Call(uintptr(unsafe.Pointer(&rect)), 0xca0000, 0)
	setWindowPos.Call(view.window,
		0, 0, 0,
		uintptr(rect[2]-rect[0]),
		uintptr(rect[3]-rect[1]),
		6)
}

func (host *instance) SetEditor(open bool) error {
	if previous := host.editor; previous != nil {
		select {
		case <-previous.done:
		default:
			if open {
				return nil
			}

			close(previous.stop)
			<-previous.done
		}

		host.editor = nil
		select {
		case <-host.resize:
		default:
		}
	}

	if !open {
		return nil
	}

	if host.offline || host.fx == nil || host.fx.Flags&1 == 0 {
		return errors.New("plugin editor not available")
	}

	view := &editor{
		stop: make(chan struct{}),
		done: make(chan struct{}),
	}
	started := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		defer close(view.done)

		class, _ := windows.UTF16PtrFromString("STATIC")
		title, _ := windows.UTF16PtrFromString("GoTracker VST2")
		window, _, err := createWindow.Call(0,
			uintptr(unsafe.Pointer(class)),
			uintptr(unsafe.Pointer(title)),
			0xca0000,
			0x80000000, 0x80000000,
			640, 480,
			0, 0, 0, 0)
		if window == 0 {
			started <- err
			return
		}

		view.window = window
		editors.Store(window, view)
		defer editors.Delete(window)
		defer destroyWindow.Call(window)

		view.previous, _, err = setWindowLong.Call(window, ^uintptr(3), windowProc)
		if view.previous == 0 {
			started <- err
			return
		}

		if host.fx.dispatch(14, 0, 0, window, 0) == 0 {
			started <- errors.New("plugin refused editor")
			return
		}

		defer host.fx.dispatch(15, 0, 0, 0, 0)

		var rect uintptr
		var pin runtime.Pinner
		pin.Pin(&rect)
		host.fx.dispatch(13, 0, 0, address(&rect), 0)
		pin.Unpin()

		if rect != 0 {
			bounds := native[[4]int16](rect)
			view.size(int(bounds[3]-bounds[1]), int(bounds[2]-bounds[0]))
		}

		showWindow.Call(window, 5)
		started <- nil

		ticker := time.NewTicker(time.Second / 60)
		defer ticker.Stop()

		for !view.closing {
			select {
			case <-view.stop:
				return

			case size := <-host.resize:
				view.size(size[0], size[1])

			case <-ticker.C:
				var message [6]uintptr
				for range 128 {
					available, _, _ := peekMessage.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0, 1)
					if available == 0 {
						break
					}

					translateMessage.Call(uintptr(unsafe.Pointer(&message)))
					dispatchMessage.Call(uintptr(unsafe.Pointer(&message)))
				}

				host.fx.dispatch(19, 0, 0, 0, 0)
			}
		}
	}()

	if err := <-started; err != nil {
		<-view.done
		return err
	}

	host.editor = view

	return nil
}
