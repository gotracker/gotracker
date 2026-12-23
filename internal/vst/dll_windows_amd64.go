//go:build windows && amd64 && (jack || vst2)

package vst

import (
	"errors"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func LoadVerifiedDLL(path, fingerprint string) (windows.Handle, error) {
	if !filepath.IsAbs(path) {
		return 0, errors.New("absolute DLL path required")
	}

	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}

	guard, err := windows.CreateFile(name,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0)
	if err != nil {
		return 0, err
	}

	defer windows.CloseHandle(guard)

	if err := VerifyDLL(path, fingerprint); err != nil {
		return 0, err
	}

	return windows.LoadLibraryEx(path,
		0,
		windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_DEFAULT_DIRS)
}
